package app

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/alyraffauf/tg/tangled"
)

const pullPipelineCommitBatchSize = 25

// ViewOptions controls optional detail sections fetched by ViewIssue and ViewPull.
type ViewOptions struct {
	Comments bool
	Checks   bool
	// RepoDir is the local Git repository directory used by ViewPull when rkey
	// is omitted to infer the current branch's open pull request.
	RepoDir string
	// Source optionally identifies the source repository when ViewPull infers a
	// fork pull request without an explicit rkey.
	Source *Target
}

func (s *Service) ViewIssue(ctx context.Context, t Target, rkey string, opts ...ViewOptions) (*ViewResult, error) {
	var options ViewOptions
	if len(opts) > 0 {
		options = opts[0]
	}
	return s.viewTicket(ctx, t, rkey, false, options)
}

func (s *Service) viewTicket(ctx context.Context, t Target, rkey string, pull bool, options ViewOptions) (*ViewResult, error) {
	if err := s.validateDirectViewOptions(pull, options); err != nil {
		return nil, err
	}
	repo, err := s.resolveRepo(ctx, t)
	if err != nil {
		return nil, err
	}
	return s.viewResolvedTicket(ctx, t, repo, rkey, pull, options)
}

func (s *Service) viewResolvedTicket(ctx context.Context, t Target, repo *tangled.Repo, rkey string, pull bool, options ViewOptions) (*ViewResult, error) {
	item, ticket, err := s.readTicket(ctx, repo, rkey, pull)
	if err != nil {
		return nil, err
	}
	state := normalizeViewTicketState(ticket.State, pull)
	var patches []tangled.Patch
	var patchMeta pullViewPatchSummary
	if pull {
		patches, patchMeta, err = s.loadPullViewPatches(ctx, repo, item.URI)
		if err != nil {
			return nil, err
		}
	}
	body := ""
	if ticket.Body != nil {
		body = ticket.Body.Text
	}
	labels, warnings := s.viewTicketLabels(ctx, stringValue(repo.Value.RepoDid), ticket.TangledLabels)
	result := &ViewResult{
		URI: item.URI, CID: item.CID, Rkey: rkey, Title: ticket.Title.Text, Body: body,
		State: state, Author: s.resolveAuthor(ctx, item.Author), CreatedAt: ticket.CreatedAt,
		TargetBranch: ticket.TargetBranch, SourceBranch: patchMeta.sourceBranch, Base: patchMeta.base, Head: patchMeta.head,
		RoundCID: patchMeta.roundCID, RoundCount: len(patches), Rounds: patchMeta.rounds, Labels: labels,
		Assignees: s.resolveAuthors(ctx, ticket.Assignees), Warnings: warnings,
	}
	if options.Comments {
		comments, err := s.loadTicketComments(ctx, item.URI)
		if err != nil {
			return nil, fmt.Errorf("list comments: %w", err)
		}
		result.Comments = comments
	}
	if pull && options.Checks {
		pipelines, err := s.loadPullPipelines(ctx, t, repo, item.URI, patches, false)
		if err != nil {
			return nil, fmt.Errorf("list pull request pipelines: %w", err)
		}
		result.Pipelines = pipelines
	}
	return result, nil
}

type pullViewPatchSummary struct {
	sourceBranch string
	base         string
	head         string
	roundCID     string
	rounds       []PatchRound
}

func (s *Service) validateDirectViewOptions(pull bool, options ViewOptions) error {
	if s.readVia != "knot" {
		return nil
	}
	if options.Comments {
		return errors.New("ticket comments require Bobbin (omit --via knot)")
	}
	if pull && options.Checks {
		return errors.New("pull request checks require Bobbin (omit --via knot)")
	}
	return nil
}

func normalizeViewTicketState(state string, pull bool) string {
	if pull && state == "completed" {
		return "merged"
	}
	return state
}

func (s *Service) loadPullPatches(ctx context.Context, repo *tangled.Repo, ticketURI string) ([]tangled.Patch, error) {
	if s.readVia == "knot" {
		return s.listKnotPatches(ctx, repo, ticketURI)
	}
	return s.appview.ListPatches(ctx, ticketURI)
}

func (s *Service) loadPullViewPatches(ctx context.Context, repo *tangled.Repo, ticketURI string) ([]tangled.Patch, pullViewPatchSummary, error) {
	patches, err := s.loadPullPatches(ctx, repo, ticketURI)
	if err != nil {
		return nil, pullViewPatchSummary{}, err
	}
	summary := pullViewPatchSummary{rounds: s.buildPatchRounds(ctx, patches)}
	if len(patches) > 0 {
		latest := patches[len(patches)-1]
		summary.base = latest.Value.Base.OID
		summary.head = latest.Value.Head.OID
		summary.roundCID = latest.CID
		if latest.Value.Source != nil {
			summary.sourceBranch = latest.Value.Source.Branch
		}
	}
	return patches, summary, nil
}

func (s *Service) viewTicketLabels(ctx context.Context, repoDID string, tokens []tangled.LabelToken) ([]Label, []string) {
	if s.readVia == "knot" {
		return []Label{}, nil
	}
	return s.ticketLabels(ctx, repoDID, tokens)
}

func (s *Service) buildPatchRounds(ctx context.Context, patches []tangled.Patch) []PatchRound {
	if len(patches) == 0 {
		return nil
	}
	rounds := make([]PatchRound, 0, len(patches))
	for _, patch := range patches {
		round := PatchRound{
			Rkey:      extractRKey(patch.URI),
			URI:       patch.URI,
			CID:       patch.CID,
			Base:      patch.Value.Base.OID,
			Head:      patch.Value.Head.OID,
			CreatedAt: patch.Value.CreatedAt,
		}
		if patch.Value.Source != nil {
			round.SourceRepo = patch.Value.Source.Repo
			round.SourceBranch = patch.Value.Source.Branch
		}
		if patch.Value.Editor != "" {
			editor := s.resolveAuthor(ctx, patch.Value.Editor)
			round.Editor = &editor
		}
		rounds = append(rounds, round)
	}
	return rounds
}

func (s *Service) loadTicketComments(ctx context.Context, subjectURI string) ([]Comment, error) {
	raw, err := s.appview.ListComments(ctx, subjectURI)
	if err != nil {
		return nil, err
	}
	comments := make([]Comment, 0, len(raw))
	for _, item := range raw {
		authorDID := item.Editor
		if authorDID == "" {
			authorDID = extractDID(item.URI)
		}
		replyTo := ""
		if item.ReplyTo != nil {
			replyTo = item.ReplyTo.URI
		}
		comments = append(comments, Comment{
			Rkey:      extractRKey(item.URI),
			URI:       item.URI,
			CID:       item.CID,
			Author:    s.resolveAuthor(ctx, authorDID),
			Body:      item.Body.Text,
			ReplyTo:   replyTo,
			Commit:    decodeCommentCommitEmbed(item.Embed),
			CreatedAt: item.CreatedAt,
		})
	}
	return comments, nil
}

func (s *Service) loadPullPipelines(ctx context.Context, target Target, repo *tangled.Repo, ticketURI string, patches []tangled.Patch, latestOnly bool) ([]Pipeline, error) {
	if stringValue(repo.Value.Spindle) == "" || len(patches) == 0 {
		return []Pipeline{}, nil
	}
	spindleHost, repoDID, err := s.pipelineRepoTarget(ctx, target, repo)
	if err != nil {
		return nil, err
	}
	heads := patchHeadCommits(patches, latestOnly)
	if len(heads) == 0 {
		return []Pipeline{}, nil
	}
	client, err := s.pipelineReadClientForRepo(ctx, repo, spindleHost, repoDID, "org.tangled.ci.queryPipelines")
	if err != nil {
		return nil, err
	}
	triggers := []string{"org.tangled.event.pullRequest"}
	pipelines := make([]Pipeline, 0)
	for start := 0; start < len(heads); start += pullPipelineCommitBatchSize {
		end := min(start+pullPipelineCommitBatchSize, len(heads))
		batch, err := queryPullPipelineBatch(ctx, client, repoDID, heads[start:end], triggers)
		if err != nil {
			return nil, err
		}
		pipelines = appendMatchingPullPipelines(pipelines, batch, ticketURI)
	}
	slices.SortStableFunc(pipelines, comparePullPipelinesNewestFirst)
	if latestOnly && len(pipelines) > 1 {
		pipelines = pipelines[:1]
	}
	return pipelines, nil
}

func comparePullPipelinesNewestFirst(a, b Pipeline) int {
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

func patchHeadCommits(patches []tangled.Patch, latestOnly bool) []string {
	selected := patches
	if latestOnly && len(patches) > 0 {
		selected = patches[len(patches)-1:]
	}
	heads := make([]string, 0, len(selected))
	seen := make(map[string]bool, len(selected))
	for _, patch := range selected {
		head := patch.Value.Head.OID
		if head != "" && !seen[head] {
			seen[head] = true
			heads = append(heads, head)
		}
	}
	return heads
}

func appendMatchingPullPipelines(dst, batch []Pipeline, ticketURI string) []Pipeline {
	for _, p := range batch {
		pullURI, ok := p.Trigger["pull"].(string)
		if !ok || pullURI == "" || ticketURI == "" || pullURI != ticketURI {
			continue
		}
		dst = append(dst, p)
	}
	return dst
}

func queryPullPipelineBatch(ctx context.Context, client pipelineClient, repoDID string, commits, triggers []string) ([]Pipeline, error) {
	var all []Pipeline
	cursor := ""
	seenCursors := make(map[string]bool)
	for range maxPipelinePages {
		response, err := client.QueryPipelinesByCommits(ctx, repoDID, commits, triggers, cursor)
		if err != nil {
			return nil, err
		}
		all = append(all, pipelineItems(response.Pipelines)...)
		if response.Cursor == "" {
			return all, nil
		}
		if seenCursors[response.Cursor] {
			return nil, fmt.Errorf("pipeline pagination repeated cursor %q", response.Cursor)
		}
		seenCursors[response.Cursor] = true
		cursor = response.Cursor
	}
	return nil, fmt.Errorf("exceeded %d pipeline pages without reaching the end of the list", maxPipelinePages)
}

// ticketLabels names a ticket's applied labels. Definitions are only read when
// the ticket has labels.
func (s *Service) ticketLabels(ctx context.Context, repoDID string, tokens []tangled.LabelToken) ([]Label, []string) {
	if len(appliedLabelKeys(tokens)) == 0 {
		return []Label{}, nil
	}
	catalog, catalogWarnings := s.loadDisplayLabelCatalog(ctx, repoDID)
	labels, unresolvedKeys := catalog.appliedLabels(tokens)
	var warnings []string
	for _, warning := range catalogWarnings {
		warnings = append(warnings, formatRecordWarning(warning))
	}
	if len(unresolvedKeys) > 0 {
		warnings = append(warnings, unresolvedLabelMessage(unresolvedKeys))
	}
	return labels, warnings
}

func formatRecordWarning(warning RecordWarning) string {
	if warning.URI == "" {
		return warning.Error
	}
	return warning.URI + ": " + warning.Error
}
