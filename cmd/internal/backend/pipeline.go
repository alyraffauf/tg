package backend

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/bluesky-social/indigo/atproto/atclient"
	lexutil "github.com/bluesky-social/indigo/lex/util"

	"github.com/alyraffauf/tg/cmd/internal/gitutil"
	"github.com/alyraffauf/tg/knot"
	"github.com/alyraffauf/tg/spindle"
	"github.com/alyraffauf/tg/tangled"
)

const MaxPipelinePages = 100

func (s *Client) pipelineReadClient(ctx context.Context, target Target, method string) (PipelineClient, string, error) {
	repo, err := s.ResolveRepo(ctx, target)
	if err != nil {
		return nil, "", err
	}
	spindleHost, repoDID, err := s.PipelineRepoTarget(ctx, target, repo)
	if err != nil {
		return nil, "", err
	}
	client, err := s.PipelineReadClientForRepo(ctx, repo, spindleHost, repoDID, method)
	if err != nil {
		return nil, "", err
	}
	return client, repoDID, nil
}

func (s *Client) PipelineReadClientForRepo(ctx context.Context, repo *tangled.Repo, spindleHost, repoDID, method string) (PipelineClient, error) {
	if !repo.IsPrivate() {
		client, err := s.Spindle.New(spindleHost)
		if err != nil {
			return nil, fmt.Errorf("connect to pipeline spindle: %w", err)
		}
		return client, nil
	}
	pds, _, err := s.AuthenticatedPDS(ctx)
	if err != nil {
		return nil, err
	}
	token, err := s.spindleTokenForRepo(ctx, repo, pds, spindleHost, repoDID, method)
	if err != nil {
		return nil, err
	}
	client, err := s.Spindle.NewWithToken(spindleHost, token)
	if err != nil {
		return nil, fmt.Errorf("connect to pipeline spindle: %w", err)
	}
	return client, nil
}

func FetchOwnedPipeline(ctx context.Context, client PipelineClient, target Target, repoDID, pipelineID string) (*spindle.Pipeline, error) {
	pipeline, err := client.GetPipeline(ctx, pipelineID, repoDID)
	if err != nil {
		return nil, err
	}
	if pipeline == nil {
		return nil, fmt.Errorf("pipeline %q returned an empty response", pipelineID)
	}
	if pipeline.Repo == "" || pipeline.Repo != repoDID {
		return nil, fmt.Errorf("pipeline %q does not belong to repository %q", pipelineID, target.String())
	}
	return pipeline, nil
}

func (s *Client) PipelineTarget(ctx context.Context, target Target) (string, string, error) {
	repo, err := s.ResolveRepo(ctx, target)
	if err != nil {
		return "", "", err
	}
	return s.PipelineRepoTarget(ctx, target, repo)
}

func (s *Client) PipelineRepoTarget(ctx context.Context, target Target, repo *tangled.Repo) (string, string, error) {
	spindleHost := StringValue(repo.Value.Spindle)
	if strings.HasPrefix(spindleHost, "did:") {
		ident, err := s.Resolver.ResolveDID(ctx, spindleHost)
		if err != nil {
			return "", "", fmt.Errorf("resolve spindle DID: %w", err)
		}
		service := ident.Services["tangled_spindle"]
		if service.Type != "TangledSpindle" || service.URL == "" {
			return "", "", errors.New("spindle DID has no TangledSpindle service")
		}
		spindleHost = service.URL
	}

	if spindleHost == "" {
		return "", "", fmt.Errorf("pipelines are not configured for repository %q", target.String())
	}
	repoDID := StringValue(repo.Value.RepoDid)
	if repoDID == "" {
		return "", "", fmt.Errorf("repository %q has no repository DID", target.String())
	}
	return spindleHost, repoDID, nil
}

func PipelineItems(pipelines []spindle.Pipeline) []Pipeline {
	items := make([]Pipeline, 0, len(pipelines))
	for _, pipeline := range pipelines {
		items = append(items, PipelineItem(pipeline))
	}
	return items
}

func PipelineItem(pipeline spindle.Pipeline) Pipeline {
	workflows := make([]PipelineWorkflow, 0, len(pipeline.Workflows))
	for _, workflow := range pipeline.Workflows {
		workflows = append(workflows, PipelineWorkflow{
			ID: workflow.ID, Name: workflow.Name, Status: workflow.Status, Error: workflow.Error,
			StartedAt: workflow.StartedAt, FinishedAt: workflow.FinishedAt,
		})
	}
	return Pipeline{
		ID: pipeline.ID, Commit: pipeline.Commit, CreatedAt: pipeline.CreatedAt,
		Repo: pipeline.Repo, SourceRepo: pipeline.SourceRepo, Trigger: pipeline.Trigger, Workflows: workflows,
	}
}

func (s *Client) SpindleToken(ctx context.Context, target Target, pds PDSClient, host, repoDID, method string) (string, error) {
	repo, err := s.ResolveVerifiedRepo(ctx, target)
	if err != nil {
		return "", err
	}
	return s.spindleTokenForRepo(ctx, repo, pds, host, repoDID, method)
}

func (s *Client) spindleTokenForRepo(ctx context.Context, repo *tangled.Repo, pds PDSClient, host, repoDID, method string) (string, error) {
	audience := StringValue(repo.Value.Spindle)
	if !strings.HasPrefix(audience, "did:") {
		var err error
		audience, err = spindle.ServiceDID(host)
		if err != nil {
			return "", err
		}
	}
	capabilities, err := s.Knot.NewPublic(repo.Value.Knot).DescribeKnot(ctx)
	if err != nil {
		return "", err
	}
	if slices.Contains(capabilities.Capabilities, "knot-repo-token-mint") {
		token, err := pds.GetServiceAuth(ctx, repoDID, "org.tangled.repo.mintToken")
		if err != nil {
			return "", err
		}
		var out struct {
			Token string `json:"token"`
		}
		if err := s.Knot.New(repo.Value.Knot, token).Procedure(ctx, "org.tangled.repo.mintToken", map[string]any{"repo": repoDID, "aud": audience, "lxm": method, "exp": time.Now().Unix() + 55}, &out); err != nil {
			return "", err
		}
		if out.Token == "" {
			return "", errors.New("knot returned an empty repository token")
		}
		return out.Token, nil
	}
	if repo.IsPrivate() {
		return "", fmt.Errorf("knot %q does not support repository token minting required for private spindle access", repo.Value.Knot)
	}
	return pds.GetServiceAuth(ctx, audience, method)
}

// ApprovePipeline releases the workflows waiting for approval in a pipeline.
func (s *Client) ApprovePipeline(ctx context.Context, target Target, pipelineID string) (*PipelineApproveResult, error) {
	if strings.TrimSpace(pipelineID) == "" {
		return nil, errors.New("pipeline ID is required")
	}
	client, repoDID, err := s.authenticatedPipelineClient(ctx, target, "org.tangled.ci.approvePipeline")
	if err != nil {
		return nil, err
	}
	if err := client.ApprovePipeline(ctx, spindle.ApprovePipelineInput{Repo: repoDID, Pipeline: pipelineID}); err != nil {
		return nil, err
	}
	return &PipelineApproveResult{Pipeline: pipelineID, ApprovalRequested: true}, nil
}

// PipelineRetryOptions configures workflow selection for RetryPipeline.
type PipelineRetryOptions struct {
	// Failed reruns only workflows in failed, timeout, or cancelled status.
	Failed bool
}

// RetryPipeline creates a new pipeline from the original run's stored specification.
func (s *Client) RetryPipeline(ctx context.Context, target Target, pipelineID string, workflows []string, opts ...PipelineRetryOptions) (*PipelineRetryResult, error) {
	pipelineID = strings.TrimSpace(pipelineID)
	if pipelineID == "" {
		return nil, errors.New("pipeline ID is required")
	}
	var options PipelineRetryOptions
	if len(opts) > 0 {
		options = opts[0]
	}
	if options.Failed && len(workflows) > 0 {
		return nil, errors.New("--failed cannot be combined with --workflow")
	}
	repo, err := s.ResolveRepo(ctx, target)
	if err != nil {
		return nil, err
	}
	host, repoDID, err := s.PipelineRepoTarget(ctx, target, repo)
	if err != nil {
		return nil, err
	}
	verified := false
	if options.Failed {
		if repo.IsPrivate() {
			if err = s.VerifyRepositoryClaim(ctx, repo); err != nil {
				return nil, err
			}
			verified = true
		}
		workflows, err = s.failedPipelineWorkflows(ctx, target, repo, host, repoDID, pipelineID)
		if err != nil {
			return nil, err
		}
	}
	client, err := s.authenticatedPipelineClientForRepo(ctx, repo, host, repoDID, "org.tangled.ci.retryPipeline", verified)
	if err != nil {
		return nil, err
	}
	response, err := client.RetryPipeline(ctx, spindle.RetryPipelineInput{Repo: repoDID, Pipeline: pipelineID, Workflows: workflows})
	if err != nil {
		return nil, err
	}
	return &PipelineRetryResult{Pipeline: response.Pipeline, OriginalPipeline: pipelineID, Workflows: workflows}, nil
}

func (s *Client) failedPipelineWorkflows(ctx context.Context, target Target, repo *tangled.Repo, host, repoDID, pipelineID string) ([]string, error) {
	readClient, err := s.PipelineReadClientForRepo(ctx, repo, host, repoDID, "org.tangled.ci.getPipeline")
	if err != nil {
		return nil, err
	}
	pipeline, err := FetchOwnedPipeline(ctx, readClient, target, repoDID, pipelineID)
	if err != nil {
		return nil, err
	}
	workflows, err := selectFailedWorkflows(pipeline.Workflows)
	if err != nil {
		return nil, err
	}
	if len(workflows) == 0 {
		return nil, fmt.Errorf("pipeline %q has no failed, timed out, or cancelled workflows", pipelineID)
	}
	return workflows, nil
}

func selectFailedWorkflows(workflows []spindle.Workflow) ([]string, error) {
	selected := make([]string, 0, len(workflows))
	seen := make(map[string]bool, len(workflows))
	for _, workflow := range workflows {
		switch workflow.Status {
		case "failed", "timeout", "cancelled":
		default:
			continue
		}
		if strings.TrimSpace(workflow.ID) == "" {
			return nil, errors.New("failed workflow has no ID")
		}
		if seen[workflow.ID] {
			continue
		}
		seen[workflow.ID] = true
		selected = append(selected, workflow.ID)
	}
	return selected, nil
}

func (s *Client) authenticatedPipelineClient(ctx context.Context, target Target, method string) (PipelineClient, string, error) {
	repo, err := s.ResolveRepo(ctx, target)
	if err != nil {
		return nil, "", err
	}
	host, repoDID, err := s.PipelineRepoTarget(ctx, target, repo)
	if err != nil {
		return nil, "", err
	}
	client, err := s.authenticatedPipelineClientForRepo(ctx, repo, host, repoDID, method, false)
	if err != nil {
		return nil, "", err
	}
	return client, repoDID, nil
}

func (s *Client) authenticatedPipelineClientForRepo(ctx context.Context, repo *tangled.Repo, host, repoDID, method string, verified bool) (PipelineClient, error) {
	pds, _, err := s.AuthenticatedPDS(ctx)
	if err != nil {
		return nil, err
	}
	if !verified {
		if err = s.VerifyRepositoryClaim(ctx, repo); err != nil {
			return nil, err
		}
	}
	token, err := s.spindleTokenForRepo(ctx, repo, pds, host, repoDID, method)
	if err != nil {
		return nil, err
	}
	client, err := s.Spindle.NewWithToken(host, token)
	if err != nil {
		return nil, fmt.Errorf("connect to pipeline spindle: %w", err)
	}
	return client, nil
}

// CancelPipeline cancels every workflow in a pipeline, or only the selected workflows.
func (s *Client) CancelPipeline(ctx context.Context, target Target, pipelineID string, workflows []string) (*PipelineCancelResult, error) {
	repo, err := s.ResolveRepo(ctx, target)
	if err != nil {
		return nil, err
	}
	spindleHost, repoDID, err := s.PipelineRepoTarget(ctx, target, repo)
	if err != nil {
		return nil, err
	}
	client, err := s.PipelineReadClientForRepo(ctx, repo, spindleHost, repoDID, "org.tangled.ci.getPipeline")
	if err != nil {
		return nil, err
	}
	pipeline, err := FetchOwnedPipeline(ctx, client, target, repoDID, pipelineID)
	if err != nil {
		return nil, err
	}
	if err = validateSelectedWorkflows(pipeline.Workflows, workflows); err != nil {
		return nil, err
	}
	cancellableWorkflows := selectCancellableWorkflows(pipeline.Workflows, workflows)
	if len(cancellableWorkflows) == 0 {
		return &PipelineCancelResult{Pipeline: pipelineID}, nil
	}

	pds, _, err := s.AuthenticatedPDS(ctx)
	if err != nil {
		return nil, err
	}
	token, err := s.SpindleToken(ctx, target, pds, spindleHost, repoDID, "org.tangled.ci.cancelPipeline")
	if err != nil {
		return nil, err
	}
	authenticatedClient, err := s.Spindle.NewWithToken(spindleHost, token)
	if err != nil {
		return nil, fmt.Errorf("connect to pipeline spindle: %w", err)
	}
	workflowsForRequest := cancellableWorkflows
	if len(workflows) == 0 {
		workflowsForRequest = nil
	}
	if err := authenticatedClient.CancelPipeline(ctx, spindle.CancelPipelineInput{
		Pipeline: pipelineID, Repo: repoDID, Workflows: workflowsForRequest,
	}); err != nil {
		return nil, err
	}
	return &PipelineCancelResult{Pipeline: pipelineID, Workflows: cancellableWorkflows, CancellationRequested: true}, nil
}

func validateSelectedWorkflows(workflows []spindle.Workflow, selected []string) error {
	if len(selected) == 0 {
		return nil
	}
	byName := make(map[string]string, len(workflows))
	for _, workflow := range workflows {
		byName[workflow.Name] = workflow.Status
	}
	for _, name := range selected {
		status, found := byName[name]
		if !found {
			return fmt.Errorf("workflow %q was not found in the pipeline", name)
		}
		if status != "pending" && status != "running" && status != "blocked" {
			return fmt.Errorf("workflow %q is already finished with status %q", name, status)
		}
	}
	return nil
}

func selectCancellableWorkflows(workflows []spindle.Workflow, selected []string) []string {
	selectedWorkflows := make(map[string]bool, len(selected))
	for _, workflow := range selected {
		selectedWorkflows[workflow] = true
	}

	cancellable := make([]string, 0, len(workflows))
	for _, workflow := range workflows {
		if workflow.Status != "pending" && workflow.Status != "running" && workflow.Status != "blocked" {
			continue
		}
		if len(selectedWorkflows) == 0 || selectedWorkflows[workflow.Name] {
			cancellable = append(cancellable, workflow.Name)
		}
	}
	return cancellable
}

const commitBatchSize = 25

// PipelineListOptions filters and limits pipeline listings.
type PipelineListOptions struct {
	Commits     []string
	Revisions   []string
	UseLocalGit bool
	Triggers    []string
	Limit       int
}

// ListPipelines returns pipelines for a repository, optionally filtered by
// commits, revisions, triggers, or result limit.
func (s *Client) ListPipelines(ctx context.Context, target Target, opts ...PipelineListOptions) ([]Pipeline, error) {
	var options PipelineListOptions
	if len(opts) > 0 {
		options = opts[0]
	}
	if options.Limit < 0 {
		return nil, errors.New("pipeline limit must be positive")
	}
	triggers, err := normalizePipelineTriggers(options.Triggers)
	if err != nil {
		return nil, err
	}
	commits, err := normalizeCommitFilters(options.Commits)
	if err != nil {
		return nil, err
	}
	revisions, err := normalizeRevisionFilters(options.Revisions)
	if err != nil {
		return nil, err
	}
	repo, err := s.ResolveRepo(ctx, target)
	if err != nil {
		return nil, err
	}
	spindleHost, repoDID, err := s.PipelineRepoTarget(ctx, target, repo)
	if err != nil {
		return nil, err
	}
	if len(revisions) > 0 {
		var resolved []string
		resolved, err = s.resolvePipelineListRevisions(ctx, target, repo, repoDID, revisions, options.UseLocalGit)
		if err != nil {
			return nil, err
		}
		commits = appendUniqueCommits(commits, resolved)
	}
	client, err := s.PipelineReadClientForRepo(ctx, repo, spindleHost, repoDID, "org.tangled.ci.queryPipelines")
	if err != nil {
		return nil, err
	}
	if len(commits) > commitBatchSize {
		return listPipelineCommitBatches(ctx, client, repoDID, commits, triggers, options.Limit)
	}
	return listPipelinePagesWithOptions(ctx, client, spindle.QueryPipelinesInput{
		Repo:     repoDID,
		Commits:  commits,
		Triggers: triggers,
	}, options.Limit)
}

func ListPipelinePages(ctx context.Context, client PipelineClient, repoDID string) ([]Pipeline, error) {
	return listPipelinePagesWithOptions(ctx, client, spindle.QueryPipelinesInput{Repo: repoDID}, 0)
}

func listPipelinePagesWithOptions(ctx context.Context, client PipelineClient, base spindle.QueryPipelinesInput, maxItems int) ([]Pipeline, error) {
	var pipelines []Pipeline
	cursor := ""
	seenCursors := make(map[string]bool)
	for range MaxPipelinePages {
		input := base
		input.Cursor = cursor
		if maxItems > 0 {
			remaining := maxItems - len(pipelines)
			if remaining <= 0 {
				return pipelines, nil
			}
			if input.Limit <= 0 || remaining < input.Limit {
				input.Limit = remaining
			}
		}
		response, err := client.QueryPipelinesWithOptions(ctx, input)
		if err != nil {
			return nil, err
		}
		pipelines = append(pipelines, PipelineItems(response.Pipelines)...)
		if maxItems > 0 && len(pipelines) >= maxItems {
			return pipelines[:maxItems], nil
		}
		if response.Cursor == "" {
			return pipelines, nil
		}
		if seenCursors[response.Cursor] {
			return nil, fmt.Errorf("pipeline pagination repeated cursor %q", response.Cursor)
		}
		seenCursors[response.Cursor] = true
		cursor = response.Cursor
	}
	return nil, fmt.Errorf("exceeded %d pipeline pages without reaching the end of the list", MaxPipelinePages)
}

func listPipelineCommitBatches(ctx context.Context, client PipelineClient, repoDID string, commits, triggers []string, maxItems int) ([]Pipeline, error) {
	var all []Pipeline
	for start := 0; start < len(commits); start += commitBatchSize {
		end := min(start+commitBatchSize, len(commits))
		batch, err := listPipelinePagesWithOptions(ctx, client, spindle.QueryPipelinesInput{
			Repo:     repoDID,
			Commits:  commits[start:end],
			Triggers: triggers,
		}, maxItems)
		if err != nil {
			return nil, err
		}
		all = append(all, batch...)
	}
	slices.SortStableFunc(all, comparePipelinesNewestFirst)
	if maxItems > 0 && len(all) > maxItems {
		all = all[:maxItems]
	}
	return all, nil
}

func comparePipelinesNewestFirst(a, b Pipeline) int {
	aTime, aErr := time.Parse(time.RFC3339Nano, a.CreatedAt)
	bTime, bErr := time.Parse(time.RFC3339Nano, b.CreatedAt)
	switch {
	case aErr == nil && bErr == nil:
		if cmp := bTime.Compare(aTime); cmp != 0 {
			return cmp
		}
	case aErr == nil:
		return -1
	case bErr == nil:
		return 1
	}
	if a.CreatedAt > b.CreatedAt {
		return -1
	}
	if a.CreatedAt < b.CreatedAt {
		return 1
	}
	return 0
}

func normalizePipelineTriggers(triggers []string) ([]string, error) {
	if len(triggers) == 0 {
		return nil, nil
	}
	seen := make(map[string]bool, len(triggers))
	normalized := make([]string, 0, len(triggers))
	for _, raw := range triggers {
		value := strings.TrimSpace(raw)
		switch value {
		case "push", "org.tangled.event.push":
			value = "org.tangled.event.push"
		case "pr", "pull", "pull-request", "org.tangled.event.pullRequest":
			value = "org.tangled.event.pullRequest"
		case "manual", "org.tangled.ci.trigger.manual":
			value = "org.tangled.ci.trigger.manual"
		case "schedule", "org.tangled.ci.trigger.schedule":
			value = "org.tangled.ci.trigger.schedule"
		default:
			return nil, fmt.Errorf("invalid pipeline trigger %q (valid: push, pr, manual, schedule, or full NSID)", raw)
		}
		if !seen[value] {
			seen[value] = true
			normalized = append(normalized, value)
		}
	}
	return normalized, nil
}

func normalizeCommitFilters(commits []string) ([]string, error) {
	if len(commits) == 0 {
		return nil, nil
	}
	seen := make(map[string]bool, len(commits))
	normalized := make([]string, 0, len(commits))
	for _, raw := range commits {
		commit := strings.ToLower(strings.TrimSpace(raw))
		if !isHexCommit(commit) {
			return nil, fmt.Errorf("invalid commit SHA %q (expected 40- or 64-character hex)", raw)
		}
		if !seen[commit] {
			seen[commit] = true
			normalized = append(normalized, commit)
		}
	}
	return normalized, nil
}

func normalizeRevisionFilters(revisions []string) ([]string, error) {
	if len(revisions) == 0 {
		return nil, nil
	}
	normalized := make([]string, 0, len(revisions))
	for _, raw := range revisions {
		rev := strings.TrimSpace(raw)
		if rev == "" {
			return nil, errors.New("revision filter cannot be empty")
		}
		normalized = append(normalized, rev)
	}
	return normalized, nil
}

func (s *Client) resolvePipelineListRevisions(ctx context.Context, target Target, repo *tangled.Repo, repoDID string, revisions []string, useLocalGit bool) ([]string, error) {
	var (
		remoteRefs *knot.GitRefs
		remoteErr  error
		remoteDone bool
	)
	loadRemoteRefs := func() (*knot.GitRefs, error) {
		if remoteDone {
			return remoteRefs, remoteErr
		}
		remoteDone = true
		reader, err := s.KnotReader(ctx, repo)
		if err != nil {
			remoteErr = err
			return nil, err
		}
		remoteRefs, remoteErr = reader.GetGitRefs(ctx, repoDID)
		return remoteRefs, remoteErr
	}

	resolved := make([]string, 0, len(revisions))
	for _, rev := range revisions {
		commit, err := s.resolveSinglePipelineRevision(ctx, target, repo, repoDID, rev, useLocalGit, loadRemoteRefs)
		if err != nil {
			return nil, err
		}
		resolved = append(resolved, commit)
	}
	return resolved, nil
}

func (s *Client) resolveSinglePipelineRevision(ctx context.Context, target Target, repo *tangled.Repo, repoDID, rev string, useLocalGit bool, loadRemoteRefs func() (*knot.GitRefs, error)) (string, error) {
	if lower := strings.ToLower(rev); isHexCommit(lower) {
		return lower, nil
	}
	if useLocalGit {
		return s.resolveLocalOrRemoteRevision(ctx, target, repo, repoDID, rev, loadRemoteRefs)
	}
	return s.resolveRemoteRevision(ctx, target, repo, repoDID, rev, loadRemoteRefs)
}

func (s *Client) resolveLocalOrRemoteRevision(ctx context.Context, target Target, repo *tangled.Repo, repoDID, rev string, loadRemoteRefs func() (*knot.GitRefs, error)) (string, error) {
	commit, localErr := s.Git.ResolveCommit(ctx, "", rev)
	if localErr == nil {
		return normalizeResolvedCommit(rev, commit)
	}
	refs, refsErr := loadRemoteRefs()
	if refsErr != nil {
		return "", fmt.Errorf("resolve revision %q locally (%w) or remotely for %s: %w", rev, localErr, target.String(), refsErr)
	}
	remoteCommit, found, lookupErr := s.resolveRemoteGitRevisionCommit(ctx, target, repo, repoDID, refs, rev)
	if lookupErr != nil {
		return "", lookupErr
	}
	if found {
		return normalizeResolvedCommit(rev, remoteCommit)
	}
	return "", fmt.Errorf("resolve revision %q: %w", rev, localErr)
}

func (s *Client) resolveRemoteRevision(ctx context.Context, target Target, repo *tangled.Repo, repoDID, rev string, loadRemoteRefs func() (*knot.GitRefs, error)) (string, error) {
	refs, refsErr := loadRemoteRefs()
	if refsErr != nil {
		return "", fmt.Errorf("resolve revision %q for %s: %w", rev, target.String(), refsErr)
	}
	remoteCommit, found, lookupErr := s.resolveRemoteGitRevisionCommit(ctx, target, repo, repoDID, refs, rev)
	if lookupErr != nil {
		return "", lookupErr
	}
	if !found {
		return "", fmt.Errorf("revision %q not found in remote refs for %s (pass a full commit SHA or run inside a checkout)", rev, target.String())
	}
	return normalizeResolvedCommit(rev, remoteCommit)
}

type remoteGitRefMatch struct {
	oid     string
	fullRef string
	isTag   bool
}

func (s *Client) resolveRemoteGitRevisionCommit(ctx context.Context, target Target, repo *tangled.Repo, repoDID string, refs *knot.GitRefs, rev string) (string, bool, error) {
	match, found, err := lookupRemoteGitRef(refs, rev, target)
	if err != nil || !found {
		return "", found, err
	}
	if !match.isTag {
		return match.oid, true, nil
	}
	peeled, err := s.peelRemoteTag(ctx, target, repo, repoDID, rev, match.fullRef)
	if err != nil {
		return "", false, err
	}
	return peeled, true, nil
}

func (s *Client) peelRemoteTag(ctx context.Context, target Target, repo *tangled.Repo, repoDID, rev, fullRef string) (string, error) {
	if s.ReadVia == "knot" {
		reader, err := s.KnotReaderForHost(ctx, repo.Value.Knot, repoDID, repo.IsPrivate(), "org.tangled.git.listCommits")
		if err != nil {
			return "", fmt.Errorf("resolve tag %q to a commit for %s: %w", rev, target.String(), err)
		}
		list, err := reader.ListCommits(ctx, repoDID, fullRef, "", 1)
		if err != nil {
			return "", fmt.Errorf("resolve tag %q to a commit for %s: %w", rev, target.String(), err)
		}
		if list == nil || len(list.Commits) == 0 || list.Commits[0].EffectiveOID() == "" {
			return "", fmt.Errorf("tag %q in %s did not resolve to a commit", rev, target.String())
		}
		return list.Commits[0].EffectiveOID(), nil
	}
	commit, err := s.Appview.GetRef(ctx, repoDID, fullRef)
	if err != nil {
		return "", fmt.Errorf("resolve tag %q to a commit for %s: %w", rev, target.String(), err)
	}
	return commit, nil
}

func lookupRemoteGitRef(refs *knot.GitRefs, rev string, target Target) (remoteGitRefMatch, bool, error) {
	if refs == nil {
		return remoteGitRefMatch{}, false, nil
	}
	if rev == "HEAD" {
		if refs.DefaultBranch == "" {
			return remoteGitRefMatch{}, false, fmt.Errorf("revision %q could not be resolved for %s: repository has no default branch", rev, target.String())
		}
		hash, ok := refs.BranchHash(refs.DefaultBranch)
		if !ok {
			return remoteGitRefMatch{}, false, fmt.Errorf("revision %q could not be resolved for %s: default branch %q has no commits", rev, target.String(), refs.DefaultBranch)
		}
		return remoteGitRefMatch{oid: hash, fullRef: "refs/heads/" + refs.DefaultBranch}, true, nil
	}
	if strings.HasPrefix(rev, "refs/") {
		hash, ok := refs.Refs[rev]
		if !ok || hash == "" {
			return remoteGitRefMatch{}, false, nil
		}
		return remoteGitRefMatch{oid: hash, fullRef: rev, isTag: strings.HasPrefix(rev, "refs/tags/")}, true, nil
	}
	branchHash, hasBranch := refs.BranchHash(rev)
	tagRef := "refs/tags/" + rev
	tagHash, hasTag := refs.Refs[tagRef]
	hasTag = hasTag && tagHash != ""
	if hasBranch && hasTag {
		return remoteGitRefMatch{}, false, fmt.Errorf("revision %q is ambiguous in %s (matches both refs/heads/%s and refs/tags/%s); pass the full ref name", rev, target.String(), rev, rev)
	}
	if hasBranch {
		return remoteGitRefMatch{oid: branchHash, fullRef: "refs/heads/" + rev}, true, nil
	}
	if hasTag {
		return remoteGitRefMatch{oid: tagHash, fullRef: tagRef, isTag: true}, true, nil
	}
	return remoteGitRefMatch{}, false, nil
}

func normalizeResolvedCommit(rev, raw string) (string, error) {
	commit := strings.ToLower(strings.TrimSpace(raw))
	if !isHexCommit(commit) {
		return "", fmt.Errorf("revision %q resolved to invalid commit SHA %q", rev, raw)
	}
	return commit, nil
}

func appendUniqueCommits(base, extra []string) []string {
	seen := make(map[string]bool, len(base)+len(extra))
	merged := make([]string, 0, len(base)+len(extra))
	for _, commit := range base {
		if !seen[commit] {
			seen[commit] = true
			merged = append(merged, commit)
		}
	}
	for _, commit := range extra {
		if !seen[commit] {
			seen[commit] = true
			merged = append(merged, commit)
		}
	}
	return merged
}

func isHexCommit(value string) bool {
	if len(value) != 40 && len(value) != 64 {
		return false
	}
	for i := range len(value) {
		ch := value[i]
		if (ch < '0' || ch > '9') && (ch < 'a' || ch > 'f') {
			return false
		}
	}
	return true
}

// PipelineLogsOptions configures pipeline log streaming.
type PipelineLogsOptions struct {
	// CheckStatus refreshes the pipeline's final workflow statuses after the
	// log stream finishes and reports whether all selected workflows succeeded.
	CheckStatus bool
}

// PipelineLogsResult summarizes the final state of a pipeline after its log
// stream finishes when CheckStatus is enabled.
type PipelineLogsResult struct {
	Pipeline  *Pipeline
	Succeeded bool
}

// PipelineLogs streams log events from a pipeline. A non-empty workflows list
// filters to the named workflows.
func (s *Client) PipelineLogs(ctx context.Context, target Target, pipelineID string, workflows []string, onEvent func(PipelineLogEvent) error, opts ...PipelineLogsOptions) (PipelineLogsResult, error) {
	var options PipelineLogsOptions
	if len(opts) > 0 {
		options = opts[0]
	}
	repo, err := s.ResolveRepo(ctx, target)
	if err != nil {
		return PipelineLogsResult{}, err
	}
	spindleHost, repoDID, err := s.PipelineRepoTarget(ctx, target, repo)
	if err != nil {
		return PipelineLogsResult{}, err
	}
	client, err := s.PipelineReadClientForRepo(ctx, repo, spindleHost, repoDID, "org.tangled.ci.getPipeline")
	if err != nil {
		return PipelineLogsResult{}, err
	}
	pipeline, err := FetchOwnedPipeline(ctx, client, target, repoDID, pipelineID)
	if err != nil {
		return PipelineLogsResult{}, err
	}
	resolvedWorkflows := resolvePipelineWorkflowNames(pipeline.Workflows, workflows)
	subscribeOpts := spindle.SubscribeLogsOptions{
		Repo:      repoDID,
		Workflows: resolvedWorkflows,
		Live:      pipelineHasUnfinishedWorkflow(pipeline.Workflows),
	}
	if repo.IsPrivate() {
		subscribeOpts.TokenForAttempt = func(attemptCtx context.Context) (string, error) {
			pds, _, authErr := s.AuthenticatedPDS(attemptCtx)
			if authErr != nil {
				return "", authErr
			}
			return s.spindleTokenForRepo(attemptCtx, repo, pds, spindleHost, repoDID, "org.tangled.ci.subscribePipelineLogs")
		}
	}
	if err = client.SubscribePipelineLogsWithOptions(ctx, pipelineID, subscribeOpts, func(event spindle.PipelineLogEvent) error {
		return onEvent(PipelineLogEvent{
			Type:    event.Type,
			Control: convertControl(event.Control),
			Data:    convertData(event.Data),
		})
	}); err != nil {
		return PipelineLogsResult{}, err
	}
	if !options.CheckStatus {
		return PipelineLogsResult{}, nil
	}
	statusClient, err := s.PipelineReadClientForRepo(ctx, repo, spindleHost, repoDID, "org.tangled.ci.getPipeline")
	if err != nil {
		return PipelineLogsResult{}, err
	}
	finalPipeline, err := FetchOwnedPipeline(ctx, statusClient, target, repoDID, pipelineID)
	if err != nil {
		return PipelineLogsResult{}, err
	}
	item := PipelineItem(*finalPipeline)
	return PipelineLogsResult{
		Pipeline:  &item,
		Succeeded: pipelineWorkflowsSucceeded(item.Workflows, resolvedWorkflows),
	}, nil
}

// resolvePipelineWorkflowNames maps requested workflow selectors onto the
// workflow names Spindle expects for org.tangled.ci.subscribePipelineLogs.
// Exact workflow Name matches take precedence; an ID match translates to that
// workflow's Name when present so log streaming and exit-status checks agree.
func resolvePipelineWorkflowNames(workflows []spindle.Workflow, selected []string) []string {
	if len(selected) == 0 {
		return nil
	}
	hasName := make(map[string]bool, len(workflows))
	nameByID := make(map[string]string, len(workflows))
	for _, workflow := range workflows {
		if workflow.Name != "" {
			hasName[workflow.Name] = true
		}
		if workflow.ID != "" && workflow.Name != "" {
			nameByID[workflow.ID] = workflow.Name
		}
	}
	resolved := make([]string, 0, len(selected))
	for _, selector := range selected {
		if hasName[selector] {
			resolved = append(resolved, selector)
			continue
		}
		if name, ok := nameByID[selector]; ok {
			resolved = append(resolved, name)
			continue
		}
		resolved = append(resolved, selector)
	}
	return resolved
}

func pipelineHasUnfinishedWorkflow(workflows []spindle.Workflow) bool {
	for _, workflow := range workflows {
		if workflow.Status == "pending" || workflow.Status == "blocked" || workflow.Status == "running" {
			return true
		}
	}
	return false
}

func convertControl(c *spindle.PipelineLogControl) *PipelineLogControl {
	if c == nil {
		return nil
	}
	return &PipelineLogControl{
		Outcome: c.Outcome,
		Kind:    c.Kind, Step: c.Step, Time: c.Time, Status: c.Status,
		Content: c.Content, Workflow: c.Workflow, Command: c.Command,
	}
}

func convertData(d *spindle.PipelineLogData) *PipelineLogData {
	if d == nil {
		return nil
	}
	return &PipelineLogData{
		Step: d.Step, Time: d.Time, Stream: d.Stream,
		Content: d.Content, Workflow: d.Workflow,
	}
}

// SpindleInfoOptions configures spindle inspection policy.
type SpindleInfoOptions struct {
	// PublicOnly restricts probes to HTTPS endpoints on public IP addresses
	// without following redirects, unless explicitly approved in
	// TG_SPINDLE_ALLOW_PRIVATE.
	PublicOnly bool
}

// SpindleInfo describes the spindle configured for a repository (or an explicit
// spindle hostname/DID) and probes its health endpoint.
func (s *Client) SpindleInfo(ctx context.Context, target *Target, host string, opts ...SpindleInfoOptions) (*SpindleInfoResult, error) {
	var options SpindleInfoOptions
	if len(opts) > 0 {
		options = opts[0]
	}
	resolvedHost, err := s.resolveSpindleHost(ctx, target, host)
	if err != nil {
		return nil, err
	}
	client, err := s.spindleInfoClient(resolvedHost, options.PublicOnly)
	if err != nil {
		return nil, err
	}
	description, descErr := client.DescribeSpindle(ctx)
	health, healthErr := client.Health(ctx)
	if descErr != nil && healthErr != nil {
		return nil, fmt.Errorf("inspect spindle %q: %w", resolvedHost, descErr)
	}
	result := &SpindleInfoResult{
		Host:         resolvedHost,
		Capabilities: []string{},
	}
	if description != nil {
		result.DID = description.DID
		result.Version = description.Version
		if len(description.Capabilities) > 0 {
			result.Capabilities = description.Capabilities
		}
		if description.Contact != nil {
			result.ContactEmail = description.Contact.Email
		}
		if description.Links != nil {
			result.PrivacyPolicy = description.Links.PrivacyPolicy
			result.TermsOfService = description.Links.TermsOfService
		}
	}
	if health != nil {
		result.Healthy = true
		result.HealthStatus = health.Status
		result.HealthLatencyMs = health.LatencyMs
	} else if healthErr != nil {
		result.HealthError = healthErr.Error()
	}
	return result, nil
}

func (s *Client) spindleInfoClient(resolvedHost string, publicOnly bool) (PipelineClient, error) {
	if publicOnly && !isApprovedPrivateSpindle(resolvedHost, os.Getenv("TG_SPINDLE_ALLOW_PRIVATE")) {
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(resolvedHost)), "http://") {
			return nil, fmt.Errorf("restricted spindle probe requires https (approve %q in TG_SPINDLE_ALLOW_PRIVATE to allow private endpoints)", resolvedHost)
		}
		client, err := s.Spindle.NewPublicOnly(resolvedHost)
		if err != nil {
			return nil, fmt.Errorf("connect to spindle: %w", err)
		}
		return client, nil
	}
	client, err := s.Spindle.New(resolvedHost)
	if err != nil {
		return nil, fmt.Errorf("connect to spindle: %w", err)
	}
	return client, nil
}

func isApprovedPrivateSpindle(resolvedHost, allowlist string) bool {
	if strings.TrimSpace(allowlist) == "" {
		return false
	}
	targetScheme, targetHost, ok := normalizeSpindleOrigin(resolvedHost)
	if !ok {
		return false
	}
	for entry := range strings.SplitSeq(allowlist, ",") {
		trimmed := strings.TrimSpace(entry)
		if trimmed == "" {
			continue
		}
		hasScheme := strings.Contains(trimmed, "://")
		entryScheme, entryHost, entryOK := normalizeSpindleOrigin(trimmed)
		if !entryOK {
			continue
		}
		if hasScheme {
			if targetScheme == entryScheme && targetHost == entryHost {
				return true
			}
			continue
		}
		if targetHost == entryHost {
			return true
		}
	}
	return false
}

func normalizeSpindleOrigin(raw string) (scheme, host string, ok bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", "", false
	}
	if !strings.Contains(trimmed, "://") {
		trimmed = "https://" + trimmed
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Host == "" {
		return "", "", false
	}
	return strings.ToLower(u.Scheme), strings.ToLower(u.Host), true
}

func (s *Client) resolveSpindleHost(ctx context.Context, target *Target, host string) (string, error) {
	raw := strings.TrimSpace(host)
	if raw == "" {
		if target == nil {
			return "", errors.New("spindle host or repository target is required")
		}
		resolved, _, err := s.PipelineTarget(ctx, *target)
		return resolved, err
	}
	if strings.HasPrefix(raw, "did:") {
		ident, err := s.Resolver.ResolveDID(ctx, raw)
		if err != nil {
			return "", fmt.Errorf("resolve spindle DID: %w", err)
		}
		service := ident.Services["tangled_spindle"]
		if service.Type != "TangledSpindle" || service.URL == "" {
			return "", errors.New("spindle DID has no TangledSpindle service")
		}
		return service.URL, nil
	}
	return raw, nil
}

var errNoBranchPipeline = errors.New("no branch pipeline found")

// PipelineStatusOptions configures which branch PipelineStatus inspects.
type PipelineStatusOptions struct {
	Branch           string
	UseCurrentBranch bool
}

// PipelineStatus returns the most recent pipeline for a repository branch.
// When Branch is empty and UseCurrentBranch is true, tg checks the current
// Git branch or nearest jj bookmark above the repository's default branch,
// falling back to the repository's default branch if none is found.
func (s *Client) PipelineStatus(ctx context.Context, target Target, opts ...PipelineStatusOptions) (*PipelineStatusResult, error) {
	var options PipelineStatusOptions
	if len(opts) > 0 {
		options = opts[0]
	}
	explicitBranchName, err := normalizeBranchOption(options.Branch)
	if err != nil {
		return nil, err
	}
	repo, err := s.ResolveRepo(ctx, target)
	if err != nil {
		return nil, err
	}
	spindleHost, repoDID, err := s.PipelineRepoTarget(ctx, target, repo)
	if err != nil {
		return nil, err
	}
	reader, err := s.KnotReader(ctx, repo)
	if err != nil {
		return nil, err
	}
	refs, err := reader.GetGitRefs(ctx, repoDID)
	if err != nil {
		return nil, err
	}
	requestedBranch, explicitBranch, isJJ, err := s.requestedStatusBranch(ctx, options, explicitBranchName, refs.DefaultBranch)
	if err != nil {
		return nil, err
	}
	branchName, branchHash, usedDefaultFallback, err := selectStatusBranch(target, refs, requestedBranch, explicitBranch, isJJ)
	if err != nil {
		return nil, err
	}
	client, err := s.PipelineReadClientForRepo(ctx, repo, spindleHost, repoDID, "org.tangled.ci.queryPipelines")
	if err != nil {
		return nil, err
	}
	pipeline, err := findBranchPipeline(ctx, client, repoDID, branchName, branchHash)
	if errors.Is(err, errNoBranchPipeline) {
		return nil, missingBranchPipelineError(target, branchName, usedDefaultFallback)
	}
	if err != nil {
		return nil, err
	}
	return &PipelineStatusResult{
		Branch:      branchName,
		Commit:      pipeline.Commit,
		Pipeline:    pipeline,
		HasFailures: pipelineHasFailures(*pipeline),
		Succeeded:   pipelineSucceeded(pipeline.Workflows),
	}, nil
}

func (s *Client) requestedStatusBranch(ctx context.Context, options PipelineStatusOptions, explicitBranchName, defaultBranch string) (branch string, explicit, isJJ bool, err error) {
	if explicitBranchName != "" {
		return explicitBranchName, true, false, nil
	}
	if !options.UseCurrentBranch {
		return "", false, false, nil
	}
	if kind, kindErr := s.Git.RepoKind(ctx, ""); kindErr == nil && kind == gitutil.RepoKindJJ {
		candidates, candErr := s.Git.CandidateBranches(ctx, "", defaultBranch)
		if candErr != nil {
			return "", false, true, fmt.Errorf("detect current branch or bookmark: %w", candErr)
		}
		if len(candidates) == 0 || candidates[0] == defaultBranch {
			return "", false, true, nil
		}
		return strings.TrimSpace(candidates[0]), false, true, nil
	}
	if current, branchErr := s.Git.CurrentBranch(ctx, ""); branchErr == nil {
		return strings.TrimSpace(current), false, false, nil
	}
	return "", false, false, nil
}

func selectStatusBranch(target Target, refs *knot.GitRefs, requestedBranch string, explicitBranch, isJJ bool) (branchName, branchHash string, usedDefaultFallback bool, err error) {
	if requestedBranch == "" {
		branchName = refs.DefaultBranch
		if branchName == "" {
			return "", "", true, fmt.Errorf("repository %s has no default branch", target.String())
		}
		hash, found := refs.BranchHash(branchName)
		if !found {
			return "", "", true, fmt.Errorf("default branch %q has no head commit in %s", branchName, target.String())
		}
		return branchName, hash, true, nil
	}
	branchName = requestedBranch
	hash, found := refs.BranchHash(branchName)
	if !found {
		if explicitBranch {
			return "", "", false, fmt.Errorf("branch %q not found in %s", branchName, target.String())
		}
		if isJJ {
			return "", "", false, fmt.Errorf("bookmark %q not found in %s; run `jj git push --bookmark %s` or pass --branch", branchName, target.String(), branchName)
		}
		return "", "", false, fmt.Errorf("branch %q not found in %s; push the branch first or pass --branch", branchName, target.String())
	}
	return branchName, hash, false, nil
}

func missingBranchPipelineError(target Target, branchName string, usedDefaultFallback bool) error {
	if !usedDefaultFallback {
		return fmt.Errorf("no pipeline found for the latest %s commit on branch %q", target.String(), branchName)
	}
	if branchName != "" {
		return fmt.Errorf("no pipeline found for the latest %s commit on the default branch (%s)", target.String(), branchName)
	}
	return fmt.Errorf("no pipeline found for the latest %s commit on the default branch", target.String())
}

func normalizeBranchOption(raw string) (string, error) {
	if raw == "" {
		return "", nil
	}
	trimmed := strings.TrimSpace(raw)
	trimmed = strings.TrimPrefix(trimmed, "refs/heads/")
	if trimmed == "" {
		return "", fmt.Errorf("invalid branch name %q", raw)
	}
	return trimmed, nil
}

// PipelineStatuses returns the latest pipeline status for each requested commit
// that has at least one pipeline, batching commits in chunks of 25.
func (s *Client) PipelineStatuses(ctx context.Context, target Target, commits []string) (*PipelineStatusesResult, error) {
	normalized, err := normalizeCommitFilters(commits)
	if err != nil {
		return nil, err
	}
	if len(normalized) == 0 {
		return nil, errors.New("at least one commit SHA is required")
	}
	client, repoDID, err := s.pipelineReadClient(ctx, target, "org.tangled.ci.queryPipelines")
	if err != nil {
		return nil, err
	}
	pipelines, err := listPipelineCommitBatches(ctx, client, repoDID, normalized, nil, 0)
	if err != nil {
		return nil, err
	}
	latestByCommit := make(map[string]Pipeline, len(normalized))
	for _, pipeline := range pipelines {
		key := strings.ToLower(pipeline.Commit)
		existing, found := latestByCommit[key]
		if !found || comparePipelinesNewestFirst(pipeline, existing) < 0 {
			latestByCommit[key] = pipeline
		}
	}
	items := make([]PipelineCommitStatus, 0, len(latestByCommit))
	hasFailures := false
	allSucceeded := len(normalized) > 0
	for _, commit := range normalized {
		pipeline, found := latestByCommit[commit]
		if !found {
			allSucceeded = false
			continue
		}
		copyPipeline := pipeline
		if pipelineHasFailures(copyPipeline) {
			hasFailures = true
		}
		if !pipelineSucceeded(copyPipeline.Workflows) {
			allSucceeded = false
		}
		items = append(items, PipelineCommitStatus{
			Commit:   commit,
			State:    pipelineAggregateState(copyPipeline.Workflows),
			Pipeline: &copyPipeline,
		})
	}
	return &PipelineStatusesResult{Items: items, HasFailures: hasFailures, Succeeded: allSucceeded}, nil
}

func findBranchPipeline(ctx context.Context, client PipelineClient, repoDID, branchName, branchHash string) (*Pipeline, error) {
	cursor := ""
	seenCursors := make(map[string]bool)
	commits := []string{strings.ToLower(branchHash)}
	for range MaxPipelinePages {
		response, err := client.QueryPipelinesWithOptions(ctx, spindle.QueryPipelinesInput{
			Repo:    repoDID,
			Cursor:  cursor,
			Commits: commits,
		})
		if err != nil {
			return nil, err
		}
		if pipeline := latestBranchPipeline(PipelineItems(response.Pipelines), branchHash); pipeline != nil {
			return pipeline, nil
		}
		if response.Cursor == "" {
			return nil, errNoBranchPipeline
		}
		if seenCursors[response.Cursor] {
			return nil, fmt.Errorf("pipeline pagination repeated cursor %q", response.Cursor)
		}
		seenCursors[response.Cursor] = true
		cursor = response.Cursor
	}
	return nil, fmt.Errorf("exceeded %d pipeline pages while searching for branch %q", MaxPipelinePages, branchName)
}

func latestBranchPipeline(pipelines []Pipeline, branchHash string) *Pipeline {
	for index := range pipelines {
		pipeline := &pipelines[index]
		if strings.EqualFold(pipeline.Commit, branchHash) {
			return pipeline
		}
	}
	return nil
}

func pipelineHasFailures(pipeline Pipeline) bool {
	for _, workflow := range pipeline.Workflows {
		if workflow.Status == "failed" || workflow.Status == "timeout" {
			return true
		}
	}
	return false
}

// pipelineSucceeded reports whether a pipeline has at least one workflow and
// every workflow ended with status "success".
func pipelineSucceeded(workflows []PipelineWorkflow) bool {
	if len(workflows) == 0 {
		return false
	}
	for _, workflow := range workflows {
		if workflow.Status != "success" {
			return false
		}
	}
	return true
}

// pipelineWorkflowsSucceeded reports whether all workflows (or every selected
// workflow when selected is non-empty) ended with status "success".
func pipelineWorkflowsSucceeded(workflows []PipelineWorkflow, selected []string) bool {
	if len(selected) == 0 {
		return pipelineSucceeded(workflows)
	}
	for _, selector := range selected {
		if !workflowSelectorSucceeded(workflows, selector) {
			return false
		}
	}
	return true
}

func workflowSelectorSucceeded(workflows []PipelineWorkflow, selector string) bool {
	if selector == "" {
		return false
	}
	if matched, ok := workflowStatusByField(workflows, selector, false); matched {
		return ok
	}
	matched, ok := workflowStatusByField(workflows, selector, true)
	return matched && ok
}

func workflowStatusByField(workflows []PipelineWorkflow, selector string, byID bool) (matched, succeeded bool) {
	succeeded = true
	for _, workflow := range workflows {
		value := workflow.Name
		if byID {
			value = workflow.ID
		}
		if value != selector {
			continue
		}
		matched = true
		if workflow.Status != "success" {
			succeeded = false
		}
	}
	return matched, succeeded
}

// pipelineAggregateState derives a single pipeline state from its workflows,
// treating any unfinished workflow as unfinished even if another has failed.
func pipelineAggregateState(workflows []PipelineWorkflow) string {
	statuses := make(map[string]bool, len(workflows))
	for _, workflow := range workflows {
		statuses[workflow.Status] = true
	}
	switch {
	case statuses["running"]:
		return "running"
	case statuses["pending"]:
		return "pending"
	case statuses["blocked"]:
		return "blocked"
	case statuses["failed"] || statuses["timeout"]:
		return "failed"
	case statuses["cancelled"]:
		return "cancelled"
	case len(workflows) > 0:
		return "success"
	default:
		return "pending"
	}
}

// ParsePipelineTriggerInput parses a KEY=VALUE workflow input pair.
func ParsePipelineTriggerInput(raw string) (PipelineTriggerInput, error) {
	key, value, ok := strings.Cut(raw, "=")
	if !ok {
		return PipelineTriggerInput{}, errors.New("invalid workflow input: expected KEY=VALUE")
	}
	if err := validatePipelineTriggerInput(PipelineTriggerInput{Key: key, Value: value}); err != nil {
		return PipelineTriggerInput{}, fmt.Errorf("invalid workflow input %q: %w", key, err)
	}
	return PipelineTriggerInput{Key: key, Value: value}, nil
}

// ParsePipelineTriggerInputs parses repeatable KEY=VALUE workflow input pairs.
func ParsePipelineTriggerInputs(raw []string) ([]PipelineTriggerInput, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	inputs := make([]PipelineTriggerInput, 0, len(raw))
	for _, item := range raw {
		parsed, err := ParsePipelineTriggerInput(item)
		if err != nil {
			return nil, err
		}
		inputs = append(inputs, parsed)
	}
	return inputs, nil
}

// TriggerPipeline starts a manual pipeline for revision. A full commit SHA can be
// used without a local Git checkout; other revisions are resolved locally.
func (s *Client) TriggerPipeline(ctx context.Context, target Target, revision string, workflows []string, opts ...PipelineTriggerOptions) (*PipelineTriggerResult, error) {
	explicitRef, inputs, err := normalizePipelineTriggerOptions(opts)
	if err != nil {
		return nil, err
	}
	commit, ref, err := s.ResolvePipelineRevision(ctx, revision)
	if err != nil {
		return nil, err
	}
	pds, _, err := s.AuthenticatedPDS(ctx)
	if err != nil {
		return nil, err
	}
	repo, err := s.ResolveVerifiedRepo(ctx, target)
	if err != nil {
		return nil, err
	}
	spindleHost, repoDID, err := s.PipelineRepoTarget(ctx, target, repo)
	if err != nil {
		return nil, err
	}
	if explicitRef != "" {
		ref, err = s.resolveManualTriggerRef(ctx, repo, repoDID, explicitRef)
		if err != nil {
			return nil, err
		}
	}
	token, err := s.spindleTokenForRepo(ctx, repo, pds, spindleHost, repoDID, "org.tangled.event.notifyEvent")
	if err != nil {
		return nil, err
	}
	client, err := s.Spindle.NewWithToken(spindleHost, token)
	if err != nil {
		return nil, fmt.Errorf("connect to pipeline spindle: %w", err)
	}
	response, err := client.TriggerPipeline(ctx, spindle.TriggerPipelineInput{
		Repo: repoDID,
		Event: spindle.ManualTrigger{
			LexiconTypeID: "org.tangled.ci.trigger.manual",
			Repo:          repoDID,
			SHA:           commit,
			Ref:           ref,
			Workflows:     workflows,
			Inputs:        toSpindleManualInputs(inputs),
		},
	})
	if err != nil {
		return nil, err
	}
	result := &PipelineTriggerResult{
		Pipelines: response.Pipelines,
		Message:   response.Message,
		Commit:    commit,
		Ref:       ref,
		Workflows: workflows,
		Inputs:    inputs,
	}
	if len(response.Pipelines) > 0 {
		// Preserve the existing JSON field for callers expecting a single pipeline.
		result.Pipeline = response.Pipelines[0]
	}
	return result, nil
}

func normalizePipelineTriggerOptions(opts []PipelineTriggerOptions) (string, []PipelineTriggerInput, error) {
	if len(opts) == 0 {
		return "", nil, nil
	}
	explicitRef, err := normalizeExplicitPipelineRef(opts[0].Ref)
	if err != nil {
		return "", nil, err
	}
	inputs, err := normalizePipelineTriggerInputs(opts[0].Inputs)
	if err != nil {
		return "", nil, err
	}
	return explicitRef, inputs, nil
}

func toSpindleManualInputs(inputs []PipelineTriggerInput) []spindle.ManualTriggerInput {
	if len(inputs) == 0 {
		return nil
	}
	out := make([]spindle.ManualTriggerInput, 0, len(inputs))
	for _, input := range inputs {
		out = append(out, spindle.ManualTriggerInput{
			Key:   input.Key,
			Value: input.Value,
		})
	}
	return out
}

func normalizeExplicitPipelineRef(raw string) (string, error) {
	if raw == "" {
		return "", nil
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", errors.New("ref cannot be empty")
	}
	if hasDisallowedRefRune(trimmed) || strings.HasPrefix(trimmed, "/") || strings.HasSuffix(trimmed, "/") {
		return "", fmt.Errorf("invalid ref %q", raw)
	}
	return trimmed, nil
}

func hasDisallowedRefRune(value string) bool {
	return strings.IndexFunc(value, func(r rune) bool {
		return unicode.IsSpace(r) || r == '\x00'
	}) >= 0
}

func normalizePipelineTriggerInputs(inputs []PipelineTriggerInput) ([]PipelineTriggerInput, error) {
	if len(inputs) == 0 {
		return nil, nil
	}
	normalized := make([]PipelineTriggerInput, 0, len(inputs))
	for _, input := range inputs {
		if err := validatePipelineTriggerInput(input); err != nil {
			return nil, fmt.Errorf("invalid workflow input %q: %w", input.Key, err)
		}
		normalized = append(normalized, input)
	}
	return normalized, nil
}

func validatePipelineTriggerInput(input PipelineTriggerInput) error {
	if input.Key == "" || strings.TrimSpace(input.Key) == "" {
		return errors.New("key cannot be empty")
	}
	if strings.IndexFunc(input.Key, func(r rune) bool {
		return unicode.IsSpace(r) || r == '\x00' || r == '='
	}) >= 0 {
		return errors.New("key cannot contain whitespace, '=', or NUL bytes")
	}
	if strings.ContainsRune(input.Value, '\x00') {
		return errors.New("value cannot contain NUL bytes")
	}
	return nil
}

func (s *Client) resolveManualTriggerRef(ctx context.Context, repo *tangled.Repo, repoDID, explicitRef string) (string, error) {
	if strings.HasPrefix(explicitRef, "refs/") {
		return explicitRef, nil
	}
	branchRef := "refs/heads/" + explicitRef
	tagRef := "refs/tags/" + explicitRef
	if repo == nil || repo.Value.Knot == "" || repoDID == "" {
		return "", fmt.Errorf("cannot resolve short ref %q without repository knot metadata; pass a full ref such as %s or %s", explicitRef, branchRef, tagRef)
	}
	refNames, err := s.loadRepoRefNames(ctx, repo, repoDID)
	if err != nil {
		return "", fmt.Errorf("resolve short ref %q (pass a full ref such as %s or %s to skip lookup): %w", explicitRef, branchRef, tagRef, err)
	}
	if refNames[tagRef] {
		return tagRef, nil
	}
	return branchRef, nil
}

func (s *Client) loadRepoRefNames(ctx context.Context, repo *tangled.Repo, repoDID string) (map[string]bool, error) {
	reader, err := s.KnotReader(ctx, repo)
	if err != nil {
		return nil, err
	}
	record, err := reader.GetRecord(ctx, repoDID, "org.tangled.git.refs", "self")
	if err != nil {
		return nil, err
	}
	if record == nil {
		return nil, errors.New("git refs record was empty")
	}
	data, err := json.Marshal(record.Value)
	if err != nil {
		return nil, err
	}
	var snapshot struct {
		Refs lexutil.LexBytes `json:"refs"`
	}
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return nil, fmt.Errorf("decode git refs snapshot: %w", err)
	}
	if snapshot.Refs == nil {
		return nil, errors.New("git refs record omitted its refs bytes")
	}
	names := make(map[string]bool)
	for line := range strings.SplitSeq(string(snapshot.Refs), "\n") {
		_, name, found := strings.Cut(line, " ")
		if found {
			trimmed := strings.TrimSpace(name)
			if trimmed != "" {
				names[trimmed] = true
			}
		}
	}
	return names, nil
}

func (s *Client) ResolvePipelineRevision(ctx context.Context, revision string) (commit, ref string, err error) {
	if IsFullCommitSHA(revision) {
		return revision, "", nil
	}
	commit, err = s.Git.ResolveCommit(ctx, "", revision)
	if err != nil {
		return "", "", err
	}
	if kind, kindErr := s.Git.RepoKind(ctx, ""); kindErr == nil && kind == gitutil.RepoKindJJ {
		return commit, s.resolveJJPipelineRef(ctx, revision, commit), nil
	}
	if revision == "HEAD" {
		if branch, branchErr := s.Git.CurrentBranch(ctx, ""); branchErr == nil {
			return commit, "refs/heads/" + branch, nil
		}
		return commit, "", nil
	}
	return commit, revision, nil
}

func (s *Client) resolveJJPipelineRef(ctx context.Context, revision, commit string) string {
	if revision == "HEAD" || revision == "@" || revision == "@-" {
		candidates, err := s.Git.CandidateBranches(ctx, "", "")
		if err != nil || len(candidates) == 0 {
			return ""
		}
		var matched []string
		for _, candidate := range candidates {
			tip, tipErr := s.Git.ResolveCommit(ctx, "", candidate)
			if tipErr != nil {
				continue
			}
			if strings.EqualFold(tip, commit) {
				matched = append(matched, candidate)
			}
		}
		if len(matched) == 1 {
			return "refs/heads/" + matched[0]
		}
		return ""
	}
	if base, err := s.Git.ResolvePullBase(ctx, "", revision); err == nil && strings.EqualFold(base.Revision, commit) {
		if strings.HasPrefix(revision, "refs/heads/") || base.Branch == revision {
			return "refs/heads/" + base.Branch
		}
	}
	return ""
}

func IsFullCommitSHA(revision string) bool {
	if len(revision) != 40 && len(revision) != 64 {
		return false
	}
	return strings.Trim(revision, "0123456789abcdefABCDEF") == ""
}

// ViewPipeline fetches a pipeline by its spindle-local ID.
func (s *Client) ViewPipeline(ctx context.Context, target Target, pipelineID string) (*Pipeline, error) {
	client, repoDID, err := s.pipelineReadClient(ctx, target, "org.tangled.ci.getPipeline")
	if err != nil {
		return nil, err
	}
	pipeline, err := FetchOwnedPipeline(ctx, client, target, repoDID, pipelineID)
	if err != nil {
		return nil, err
	}
	item := PipelineItem(*pipeline)
	return &item, nil
}

const (
	// MaxSecretKeyBytes matches Tangled's org.tangled.secret.* lexicon limit.
	MaxSecretKeyBytes = 50
	// MaxSecretValueBytes matches Tangled's org.tangled.secret.addSecret lexicon limit.
	MaxSecretValueBytes = 4096
)

// ValidateSecretKey checks that key matches Tangled spindle's environment
// variable identifier rules (1..50 bytes, ^[a-zA-Z_][a-zA-Z0-9_]*$).
func ValidateSecretKey(key string) error {
	if key == "" {
		return errors.New("secret key cannot be empty")
	}
	if len(key) > MaxSecretKeyBytes {
		return fmt.Errorf("secret key exceeds maximum length of %d bytes", MaxSecretKeyBytes)
	}
	for i := range len(key) {
		ch := key[i]
		isLetter := (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z')
		isDigit := ch >= '0' && ch <= '9'
		if i == 0 {
			if !isLetter && ch != '_' {
				return fmt.Errorf("invalid secret key %q: must start with an ASCII letter or underscore and contain only ASCII letters, digits, and underscores", key)
			}
			continue
		}
		if !isLetter && !isDigit && ch != '_' {
			return fmt.Errorf("invalid secret key %q: must start with an ASCII letter or underscore and contain only ASCII letters, digits, and underscores", key)
		}
	}
	return nil
}

// ValidateSecretValue checks that value is non-empty valid UTF-8 within
// Tangled's secret value byte limit. Errors never echo the value.
func ValidateSecretValue(value string) error {
	if value == "" {
		return errors.New("secret value cannot be empty")
	}
	if !utf8.ValidString(value) {
		return errors.New("secret value must be valid UTF-8")
	}
	if len(value) > MaxSecretValueBytes {
		return fmt.Errorf("secret value exceeds maximum length of %d bytes", MaxSecretValueBytes)
	}
	return nil
}

// ListSecrets lists the CI pipeline secret metadata for a repository.
// Values are write-only on the spindle and are never returned.
func (s *Client) ListSecrets(ctx context.Context, target Target) (*SecretListResult, error) {
	client, repoDID, err := s.authenticatedSecretClient(ctx, target, "org.tangled.secret.listSecrets")
	if err != nil {
		return nil, err
	}
	output, err := client.ListSecrets(ctx, repoDID)
	if err != nil {
		return nil, err
	}
	if output == nil {
		return &SecretListResult{Items: []SecretItem{}}, nil
	}
	items := make([]SecretItem, 0, len(output.Secrets))
	for _, secret := range output.Secrets {
		items = append(items, SecretItem{
			Key:       secret.Key,
			CreatedAt: secret.CreatedAt,
			CreatedBy: s.ResolveAuthor(ctx, secret.CreatedBy),
		})
	}
	return &SecretListResult{Items: items}, nil
}

// AddSecret adds a write-only CI pipeline secret to a repository's spindle.
func (s *Client) AddSecret(ctx context.Context, target Target, key, value string) (*SecretAddResult, error) {
	if err := ValidateSecretKey(key); err != nil {
		return nil, err
	}
	if err := ValidateSecretValue(value); err != nil {
		return nil, err
	}
	client, repoDID, err := s.authenticatedSecretClient(ctx, target, "org.tangled.secret.addSecret")
	if err != nil {
		return nil, err
	}
	if err := client.AddSecret(ctx, spindle.AddSecretInput{
		Repo:  repoDID,
		Key:   key,
		Value: value,
	}); err != nil {
		if apiErr, ok := errors.AsType[*atclient.APIError](err); ok && apiErr.Name == "SecretAlreadyExists" {
			return nil, fmt.Errorf("secret %q already exists; delete it and add it again to update: %w", key, err)
		}
		return nil, err
	}
	return &SecretAddResult{Key: key, Added: true}, nil
}

// DeleteSecret removes a CI pipeline secret from a repository's spindle.
func (s *Client) DeleteSecret(ctx context.Context, target Target, key string) (*SecretDeleteResult, error) {
	if err := ValidateSecretKey(key); err != nil {
		return nil, err
	}
	client, repoDID, err := s.authenticatedSecretClient(ctx, target, "org.tangled.secret.removeSecret")
	if err != nil {
		return nil, err
	}
	if err := client.RemoveSecret(ctx, spindle.RemoveSecretInput{
		Repo: repoDID,
		Key:  key,
	}); err != nil {
		return nil, err
	}
	return &SecretDeleteResult{Key: key, Deleted: true}, nil
}

// authenticatedSecretClient resolves the repository's authoritative Knot
// manifest so Bobbin cannot redirect secret requests to another spindle.
func (s *Client) authenticatedSecretClient(ctx context.Context, target Target, method string) (PipelineClient, string, error) {
	repo, err := s.resolveAuthoritativeSecretRepo(ctx, target)
	if err != nil {
		return nil, "", err
	}
	host, repoDID, err := s.PipelineRepoTarget(ctx, target, repo)
	if err != nil {
		return nil, "", err
	}
	pds, _, err := s.AuthenticatedPDS(ctx)
	if err != nil {
		return nil, "", err
	}
	token, err := s.secretSpindleTokenForRepo(ctx, repo, pds, host, repoDID, method)
	if err != nil {
		return nil, "", err
	}
	client, err := s.Spindle.NewWithToken(host, token)
	if err != nil {
		return nil, "", fmt.Errorf("connect to pipeline spindle: %w", err)
	}
	return client, repoDID, nil
}

func (s *Client) resolveAuthoritativeSecretRepo(ctx context.Context, target Target) (*tangled.Repo, error) {
	if s.ReadVia == "knot" || target.RepoDID != "" {
		return s.ResolveRepoDirectViaKnot(ctx, target)
	}
	repo, err := s.ResolveVerifiedRepo(ctx, target)
	if err != nil {
		return nil, err
	}
	repoDID := StringValue(repo.Value.RepoDid)
	if repoDID == "" {
		return nil, fmt.Errorf("repository %q has no repository DID", target.String())
	}
	authRepo, err := s.ResolveRepoDirectViaKnot(ctx, Target{RepoDID: repoDID})
	if err != nil {
		return nil, err
	}
	if authRepo.OwnerDID != repo.OwnerDID {
		return nil, errors.New("repository manifest owner does not match verified declaration")
	}
	return authRepo, nil
}

func (s *Client) secretSpindleTokenForRepo(ctx context.Context, repo *tangled.Repo, pds PDSClient, host, repoDID, method string) (string, error) {
	audience := StringValue(repo.Value.Spindle)
	if !strings.HasPrefix(audience, "did:") {
		var err error
		audience, err = spindle.ServiceDID(host)
		if err != nil {
			return "", err
		}
	}
	capabilities, err := s.Knot.NewPublic(repo.Value.Knot).DescribeKnot(ctx)
	if err != nil {
		return "", err
	}
	if slices.Contains(capabilities.Capabilities, "knot-repo-token-mint") {
		token, authErr := pds.GetServiceAuth(ctx, repoDID, "org.tangled.repo.mintToken")
		if authErr != nil {
			return "", authErr
		}
		var out struct {
			Token string `json:"token"`
		}
		if mintErr := s.Knot.New(repo.Value.Knot, token).Procedure(ctx, "org.tangled.repo.mintToken", map[string]any{"repo": repoDID, "aud": audience, "lxm": method, "exp": time.Now().Unix() + 55}, &out); mintErr != nil {
			return "", mintErr
		}
		if out.Token == "" {
			return "", errors.New("knot returned an empty repository token")
		}
		return out.Token, nil
	}
	if repo.IsPrivate() {
		return "", fmt.Errorf("knot %q does not support repository token minting required for private spindle access", repo.Value.Knot)
	}
	hasScope, isOAuth, err := s.Sessions.OAuthSessionHasScope(ctx, "rpc:"+method+"?aud=*")
	if err != nil {
		return "", fmt.Errorf("check OAuth permission for %s: %w", method, err)
	}
	if isOAuth && !hasScope {
		return "", fmt.Errorf("your OAuth session does not authorize %s on knots without token minting; run \"tg auth login\" again", method)
	}
	return pds.GetServiceAuth(ctx, audience, method)
}
