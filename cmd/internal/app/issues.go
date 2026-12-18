package app

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/bluesky-social/indigo/atproto/syntax"

	"github.com/alyraffauf/tg/cmd/internal/backend"
	"github.com/alyraffauf/tg/tangled"
)

// CreateIssueInput configures issue creation with optional labels, media attachments, and assignees.
type CreateIssueInput struct {
	Target      backend.Target
	Title       string
	Body        string
	ImageDir    string
	Attachments []string
	Labels      []string
	Assignees   []string
}

func (s *Service) CreateIssue(ctx context.Context, t backend.Target, title, body string, imageDirs ...string) (*backend.CreatedRecordResult, error) {
	imageDir := ""
	if len(imageDirs) > 0 {
		imageDir = imageDirs[0]
	}
	return s.CreateIssueWithInput(ctx, CreateIssueInput{
		Target:   t,
		Title:    title,
		Body:     body,
		ImageDir: imageDir,
	})
}

// CreateIssueWithInput creates an issue with optional media attachments and assignees.
func (s *Service) CreateIssueWithInput(ctx context.Context, in CreateIssueInput) (*backend.CreatedRecordResult, error) {
	if strings.TrimSpace(in.Title) == "" {
		return nil, errors.New("title must not be empty")
	}
	assignees, err := s.resolveAssignees(ctx, in.Assignees)
	if err != nil {
		return nil, err
	}
	repo, err := s.ResolveRepo(ctx, in.Target)
	if err != nil {
		return nil, err
	}
	labelTokens, err := s.ResolveCreateTicketLabels(ctx, backend.StringValue(repo.Value.RepoDid), in.Labels)
	if err != nil {
		return nil, err
	}
	record := TicketRecord(in.Title, in.Body, "")
	record.TangledLabels = labelTokens
	record.Assignees = assignees
	record.Body, err = s.UploadMarkdownMedia(ctx, repo, record.Body, MarkdownMediaOptions{
		ImageDir:    in.ImageDir,
		Attachments: in.Attachments,
		AutoImages:  true,
	})
	if err != nil {
		return nil, err
	}
	receipt, warnings, err := s.socialProcedure(ctx, repo, "com.atproto.repo.createRecord", map[string]any{"collection": tangled.IssueCollection, "record": record})
	if err != nil {
		return nil, err
	}
	return &backend.CreatedRecordResult{URI: receipt.URI, CID: receipt.CID, Rkey: backend.ExtractRKey(receipt.URI), Warnings: warnings}, nil
}

// DeleteIssue permanently deletes an issue record from its repository's Knot.
// An optional expectedCID rejects the deletion if the issue changed since that CID.
func (s *Service) DeleteIssue(ctx context.Context, t backend.Target, rkey string, expectedCID ...string) (*backend.TicketDeleteResult, error) {
	return s.deleteTicket(ctx, ticketDeleteInput{
		ExpectedCID: firstCID(expectedCID),
		Target:      t,
		Rkey:        rkey,
		Pull:        false,
	})
}

// EditIssue edits a ticket's title, body, attachments, or labels. Nil text fields stay unchanged.
func (s *Service) EditIssue(ctx context.Context, input EditTicketInput) (*backend.UpdatedRecordResult, error) {
	return s.editTicket(ctx, ticketEditInput{
		ExpectedCID: input.ExpectedCID,
		Target:      input.Target,
		Rkey:        input.Rkey,
		Title:       input.Title,
		Body:        input.Body,
		ImageDir:    input.ImageDir,
		Attachments: input.Attachments,
		Labels:      input.Labels,
		Pull:        false,
	})
}

// EditTicketInput configures an issue or pull request edit.
type EditTicketInput struct {
	Target      backend.Target
	Rkey        string
	Title       *string
	Body        *string
	ImageDir    string
	Attachments []string
	Labels      backend.LabelEditInput
	ExpectedCID string
}

// ListOptions filters and limits issue and pull-request listings.
type ListOptions struct {
	Author string
	State  string
	Limit  int64
	Order  string
	// Labels keeps items carrying every named label. Entries match repository
	// label definitions by exact name, key, or definition AT-URI.
	Labels []string
	// Query runs full-text/faceted Bobbin search (org.tangled.search.query).
	Query string
	// Since and Until restrict matches by creation timestamp (RFC 3339 or YYYY-MM-DD).
	Since string
	Until string
	// Sort selects result ordering: "created" (default) or "relevance".
	Sort string
}

func (options ListOptions) usesSearch() bool {
	return strings.TrimSpace(options.Query) != "" ||
		strings.TrimSpace(options.Author) != "" ||
		len(options.Labels) > 0 ||
		strings.TrimSpace(options.Since) != "" ||
		strings.TrimSpace(options.Until) != "" ||
		options.Sort == "relevance"
}

// ListIssues lists issues in the target repository.
func (s *Service) ListIssues(ctx context.Context, t backend.Target, options ListOptions) (*backend.ItemListResult, error) {
	listOptions, err := s.IssueListOptions(ctx, options)
	if err != nil {
		return nil, err
	}
	return s.listTickets(ctx, t, options, listOptions, false)
}

func (s *Service) listTickets(ctx context.Context, t backend.Target, options ListOptions, listOptions tangled.ListOpts, pull bool) (*backend.ItemListResult, error) {
	since, until, err := normalizeTicketTimeRange(options.Since, options.Until)
	if err != nil {
		return nil, err
	}
	repoDid, err := s.RepoDID(ctx, t)
	if err != nil {
		return nil, err
	}

	var catalog backend.LabelCatalog
	var warnings []backend.RecordWarning
	searchOptions := options
	if len(options.Labels) > 0 {
		catalog, err = s.LoadCompleteLabelCatalog(ctx, repoDid)
		if err != nil {
			return nil, fmt.Errorf("read label definitions for %q: %w", t.Repo, err)
		}
		searchOptions.Labels, err = catalog.ResolveSearchLabels(options.Labels)
		if err != nil {
			return nil, err
		}
	}

	list, err := s.fetchTicketList(ctx, t, repoDid, searchOptions, listOptions, since, until, pull)
	if err != nil {
		return nil, fmt.Errorf("list %s for %q: %w", TicketKindPlural(pull), t.Repo, err)
	}
	if len(options.Labels) == 0 {
		catalog, warnings = s.loadFallbackDisplayLabelCatalog(ctx, repoDid, list.Items, pull)
	}
	warnings = append(warnings, backend.RecordWarnings(list.Warnings)...)

	items, itemWarnings := s.BuildItems(ctx, list.Items, pull, catalog)
	var stateCounts *backend.TicketStateCounts
	if list.StateCounts != nil {
		stateCounts = &backend.TicketStateCounts{
			Open:      list.StateCounts.Open,
			Closed:    list.StateCounts.Closed,
			Completed: list.StateCounts.Completed,
		}
	}
	return &backend.ItemListResult{
		Items:       items,
		Total:       list.Total,
		StateCounts: stateCounts,
		Warnings:    append(warnings, itemWarnings...),
	}, nil
}

func (s *Service) fetchTicketList(
	ctx context.Context,
	t backend.Target,
	repoDid string,
	options ListOptions,
	listOptions tangled.ListOpts,
	since, until string,
	pull bool,
) (*tangled.List, error) {
	switch {
	case s.ReadVia == "knot":
		if options.usesSearch() {
			return nil, errors.New("ticket search requires Bobbin (omit --via knot)")
		}
		return s.ListTicketsDirectViaKnot(ctx, t, listOptions, pull)
	case options.usesSearch():
		searchOpts := tangled.TicketSearchOpts{
			Query:    strings.TrimSpace(options.Query),
			State:    listOptions.State,
			Author:   listOptions.Author,
			Labels:   options.Labels,
			Since:    since,
			Until:    until,
			Order:    listOptions.Order,
			Limit:    backend.DefaultListLimit,
			MaxItems: listOptions.MaxItems,
		}
		if options.Sort == "relevance" {
			searchOpts.Sort = "relevance"
		}
		return s.Appview.SearchTickets(ctx, repoDid, searchOpts, pull)
	default:
		return s.listAppviewTickets(ctx, repoDid, listOptions, pull)
	}
}

func (s *Service) loadFallbackDisplayLabelCatalog(
	ctx context.Context,
	repoDid string,
	items []tangled.ListItem,
	pull bool,
) (backend.LabelCatalog, []backend.RecordWarning) {
	for _, item := range items {
		ticket, err := backend.DecodeTicket(item.Value, pull)
		if err == nil && len(backend.AppliedLabelKeys(ticket.TangledLabels)) > 0 {
			return s.LoadDisplayLabelCatalog(ctx, repoDid)
		}
	}
	return backend.NewLabelCatalog(repoDid, nil), nil
}

func (s *Service) listAppviewTickets(ctx context.Context, repoDid string, listOptions tangled.ListOpts, pull bool) (*tangled.List, error) {
	if pull {
		return s.Appview.ListPulls(ctx, repoDid, listOptions)
	}
	return s.Appview.ListIssues(ctx, repoDid, listOptions)
}

func TicketKindPlural(pull bool) string {
	if pull {
		return "PRs"
	}
	return "issues"
}

func (s *Service) IssueListOptions(ctx context.Context, options ListOptions) (tangled.ListOpts, error) {
	return s.appviewListOptions(ctx, options, "issue", "open", "closed", "completed")
}

func (s *Service) PullListOptions(ctx context.Context, options ListOptions) (tangled.ListOpts, error) {
	return s.appviewListOptions(ctx, options, "pull request", "open", "closed", "merged")
}

func (s *Service) appviewListOptions(ctx context.Context, options ListOptions, resource string, states ...string) (tangled.ListOpts, error) {
	if options.Limit < 0 {
		return tangled.ListOpts{}, fmt.Errorf("%s list limit must be positive", resource)
	}
	if options.State != "" && !isAllowedValue(options.State, states) {
		return tangled.ListOpts{}, fmt.Errorf("invalid %s state %q", resource, options.State)
	}
	if options.Order != "" && !isAllowedValue(options.Order, []string{"asc", "desc"}) {
		return tangled.ListOpts{}, fmt.Errorf("invalid list order %q", options.Order)
	}
	if options.Sort != "" && !isAllowedValue(options.Sort, []string{"created", "relevance"}) {
		return tangled.ListOpts{}, fmt.Errorf("invalid sort mode %q (valid: created, relevance)", options.Sort)
	}
	if options.Sort == "relevance" && options.Order != "" {
		return tangled.ListOpts{}, errors.New("cannot combine --sort relevance with --order")
	}

	author, err := s.resolveAuthorFilter(ctx, options.Author)
	if err != nil {
		return tangled.ListOpts{}, err
	}
	return tangled.ListOpts{
		Author:   author,
		State:    options.State,
		Limit:    backend.DefaultListLimit,
		MaxItems: options.Limit,
		Order:    options.Order,
	}, nil
}

func normalizeTicketTimeRange(rawSince, rawUntil string) (since, until string, err error) {
	var sinceTime, untilTime time.Time
	if strings.TrimSpace(rawSince) != "" {
		sinceTime, since, err = parseTicketTimestamp(rawSince, false)
		if err != nil {
			return "", "", fmt.Errorf("invalid --since timestamp %q: %w", rawSince, err)
		}
	}
	if strings.TrimSpace(rawUntil) != "" {
		untilTime, until, err = parseTicketTimestamp(rawUntil, true)
		if err != nil {
			return "", "", fmt.Errorf("invalid --until timestamp %q: %w", rawUntil, err)
		}
	}
	if since != "" && until != "" && sinceTime.After(untilTime) {
		return "", "", errors.New("--since must not be after --until")
	}
	return since, until, nil
}

func parseTicketTimestamp(raw string, endOfDay bool) (time.Time, string, error) {
	trimmed := strings.TrimSpace(raw)
	if parsed, err := time.Parse(time.RFC3339Nano, trimmed); err == nil {
		return parsed, parsed.UTC().Format(time.RFC3339Nano), nil
	}
	if parsed, err := time.Parse("2006-01-02", trimmed); err == nil {
		if endOfDay {
			parsed = parsed.Add(24*time.Hour - time.Nanosecond)
		}
		return parsed, parsed.UTC().Format(time.RFC3339Nano), nil
	}
	return time.Time{}, "", errors.New("expected RFC 3339 timestamp or YYYY-MM-DD date")
}

func (s *Service) resolveAuthorFilter(ctx context.Context, author string) (string, error) {
	if author == "" || strings.HasPrefix(author, "did:") {
		return author, nil
	}
	identity, err := s.Resolver.ResolveHandle(ctx, author)
	if err != nil {
		return "", fmt.Errorf("resolve author %q: %w", author, err)
	}
	return identity.DID.String(), nil
}

func isAllowedValue(value string, allowed []string) bool {
	return slices.Contains(allowed, value)
}

func (s *Service) SetIssueState(ctx context.Context, t backend.Target, rkey, state string, expectedCID ...string) (*backend.StateResult, error) {
	if state != "open" && state != "closed" && state != "completed" {
		return nil, fmt.Errorf("unsupported state %q", state)
	}
	result, err := s.editTicket(ctx, ticketEditInput{ExpectedCID: firstCID(expectedCID), Target: t, Rkey: rkey, State: state, Pull: false})
	if err != nil {
		return nil, err
	}
	return &backend.StateResult{Rkey: rkey, State: state, URI: result.URI, CID: result.CID, Warnings: result.Warnings}, nil
}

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
	Source *backend.Target
}

func (s *Service) ViewIssue(ctx context.Context, t backend.Target, rkey string, opts ...ViewOptions) (*backend.ViewResult, error) {
	var options ViewOptions
	if len(opts) > 0 {
		options = opts[0]
	}
	return s.viewTicket(ctx, t, rkey, false, options)
}

func (s *Service) viewTicket(ctx context.Context, t backend.Target, rkey string, pull bool, options ViewOptions) (*backend.ViewResult, error) {
	if err := s.validateDirectViewOptions(pull, options); err != nil {
		return nil, err
	}
	repo, err := s.ResolveRepo(ctx, t)
	if err != nil {
		return nil, err
	}
	return s.viewResolvedTicket(ctx, t, repo, rkey, pull, options)
}

func (s *Service) viewResolvedTicket(ctx context.Context, t backend.Target, repo *tangled.Repo, rkey string, pull bool, options ViewOptions) (*backend.ViewResult, error) {
	item, ticket, err := s.ReadTicket(ctx, repo, rkey, pull)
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
	labels, warnings := s.viewTicketLabels(ctx, backend.StringValue(repo.Value.RepoDid), ticket.TangledLabels)
	result := &backend.ViewResult{
		URI: item.URI, CID: item.CID, Rkey: rkey, Title: ticket.Title.Text, Body: body,
		State: state, Author: s.ResolveAuthor(ctx, item.Author), CreatedAt: ticket.CreatedAt,
		TargetBranch: ticket.TargetBranch, SourceBranch: patchMeta.sourceBranch, Base: patchMeta.base, Head: patchMeta.head,
		RoundCID: patchMeta.roundCID, RoundCount: len(patches), Rounds: patchMeta.rounds, Labels: labels,
		Assignees: s.ResolveAuthors(ctx, ticket.Assignees), Warnings: warnings,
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
	rounds       []backend.PatchRound
}

func (s *Service) validateDirectViewOptions(pull bool, options ViewOptions) error {
	if s.ReadVia != "knot" {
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
	if s.ReadVia == "knot" {
		return s.ListKnotPatches(ctx, repo, ticketURI)
	}
	return s.Appview.ListPatches(ctx, ticketURI)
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

func (s *Service) viewTicketLabels(ctx context.Context, repoDID string, tokens []tangled.LabelToken) ([]backend.Label, []string) {
	if s.ReadVia == "knot" {
		return []backend.Label{}, nil
	}
	return s.ticketLabels(ctx, repoDID, tokens)
}

func (s *Service) buildPatchRounds(ctx context.Context, patches []tangled.Patch) []backend.PatchRound {
	if len(patches) == 0 {
		return nil
	}
	rounds := make([]backend.PatchRound, 0, len(patches))
	for _, patch := range patches {
		round := backend.PatchRound{
			Rkey:      backend.ExtractRKey(patch.URI),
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
			editor := s.ResolveAuthor(ctx, patch.Value.Editor)
			round.Editor = &editor
		}
		rounds = append(rounds, round)
	}
	return rounds
}

func (s *Service) loadTicketComments(ctx context.Context, subjectURI string) ([]backend.Comment, error) {
	raw, err := s.Appview.ListComments(ctx, subjectURI)
	if err != nil {
		return nil, err
	}
	comments := make([]backend.Comment, 0, len(raw))
	for _, item := range raw {
		authorDID := item.Editor
		if authorDID == "" {
			authorDID = backend.ExtractDID(item.URI)
		}
		replyTo := ""
		if item.ReplyTo != nil {
			replyTo = item.ReplyTo.URI
		}
		comments = append(comments, backend.Comment{
			Rkey:      backend.ExtractRKey(item.URI),
			URI:       item.URI,
			CID:       item.CID,
			Author:    s.ResolveAuthor(ctx, authorDID),
			Body:      item.Body.Text,
			ReplyTo:   replyTo,
			Commit:    decodeCommentCommitEmbed(item.Embed),
			CreatedAt: item.CreatedAt,
		})
	}
	return comments, nil
}

func (s *Service) loadPullPipelines(ctx context.Context, target backend.Target, repo *tangled.Repo, ticketURI string, patches []tangled.Patch, latestOnly bool) ([]backend.Pipeline, error) {
	if backend.StringValue(repo.Value.Spindle) == "" || len(patches) == 0 {
		return []backend.Pipeline{}, nil
	}
	spindleHost, repoDID, err := s.PipelineRepoTarget(ctx, target, repo)
	if err != nil {
		return nil, err
	}
	heads := patchHeadCommits(patches, latestOnly)
	if len(heads) == 0 {
		return []backend.Pipeline{}, nil
	}
	client, err := s.PipelineReadClientForRepo(ctx, repo, spindleHost, repoDID, "org.tangled.ci.queryPipelines")
	if err != nil {
		return nil, err
	}
	triggers := []string{"org.tangled.event.pullRequest"}
	pipelines := make([]backend.Pipeline, 0)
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

func comparePullPipelinesNewestFirst(a, b backend.Pipeline) int {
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

func appendMatchingPullPipelines(dst, batch []backend.Pipeline, ticketURI string) []backend.Pipeline {
	for _, p := range batch {
		pullURI, ok := p.Trigger["pull"].(string)
		if !ok || pullURI == "" || ticketURI == "" || pullURI != ticketURI {
			continue
		}
		dst = append(dst, p)
	}
	return dst
}

func queryPullPipelineBatch(ctx context.Context, client backend.PipelineClient, repoDID string, commits, triggers []string) ([]backend.Pipeline, error) {
	var all []backend.Pipeline
	cursor := ""
	seenCursors := make(map[string]bool)
	for range backend.MaxPipelinePages {
		response, err := client.QueryPipelinesByCommits(ctx, repoDID, commits, triggers, cursor)
		if err != nil {
			return nil, err
		}
		all = append(all, backend.PipelineItems(response.Pipelines)...)
		if response.Cursor == "" {
			return all, nil
		}
		if seenCursors[response.Cursor] {
			return nil, fmt.Errorf("pipeline pagination repeated cursor %q", response.Cursor)
		}
		seenCursors[response.Cursor] = true
		cursor = response.Cursor
	}
	return nil, fmt.Errorf("exceeded %d pipeline pages without reaching the end of the list", backend.MaxPipelinePages)
}

// ticketLabels names a ticket's applied labels. Definitions are only read when
// the ticket has labels.
func (s *Service) ticketLabels(ctx context.Context, repoDID string, tokens []tangled.LabelToken) ([]backend.Label, []string) {
	if len(backend.AppliedLabelKeys(tokens)) == 0 {
		return []backend.Label{}, nil
	}
	catalog, catalogWarnings := s.LoadDisplayLabelCatalog(ctx, repoDID)
	labels, unresolvedKeys := catalog.AppliedLabels(tokens)
	var warnings []string
	for _, warning := range catalogWarnings {
		warnings = append(warnings, formatRecordWarning(warning))
	}
	if len(unresolvedKeys) > 0 {
		warnings = append(warnings, backend.UnresolvedLabelMessage(unresolvedKeys))
	}
	return labels, warnings
}

func formatRecordWarning(warning backend.RecordWarning) string {
	if warning.URI == "" {
		return warning.Error
	}
	return warning.URI + ": " + warning.Error
}

// ListPulls lists pull requests in the target repository.
func (s *Service) ListPulls(ctx context.Context, t backend.Target, options ListOptions) (*backend.ItemListResult, error) {
	listOptions, err := s.PullListOptions(ctx, options)
	if err != nil {
		return nil, err
	}
	return s.listTickets(ctx, t, options, listOptions, true)
}

func (s *Service) ViewPull(ctx context.Context, t backend.Target, rkey string, opts ...ViewOptions) (*backend.ViewResult, error) {
	var options ViewOptions
	if len(opts) > 0 {
		options = opts[0]
	}
	if err := s.validateDirectViewOptions(true, options); err != nil {
		return nil, err
	}
	repo, err := s.ResolveRepo(ctx, t)
	if err != nil {
		return nil, err
	}
	if rkey == "" {
		inferred, inferErr := s.inferCurrentBranchPull(ctx, t, repo, options.Source, options.RepoDir)
		if inferErr != nil {
			return nil, inferErr
		}
		rkey = inferred.rkey
	}
	return s.viewResolvedTicket(ctx, t, repo, rkey, true, options)
}

// PullPipelines lists CI pipelines triggered for a pull request's patch rounds.
// When latestOnly is true, only the latest pipeline for the newest patch round
// is returned.
func (s *Service) PullPipelines(ctx context.Context, t backend.Target, rkey string, latestOnly bool) ([]backend.Pipeline, error) {
	repo, err := s.ResolveRepo(ctx, t)
	if err != nil {
		return nil, err
	}
	item, _, err := s.ReadTicket(ctx, repo, rkey, true)
	if err != nil {
		return nil, err
	}
	patches, err := s.Appview.ListPatches(ctx, item.URI)
	if err != nil {
		return nil, err
	}
	return s.loadPullPipelines(ctx, t, repo, item.URI, patches, latestOnly)
}

const assignDisplayLookupTimeout = 2 * time.Second

// AssigneeEditInput configures assignee changes on an issue or pull request.
// Entries in Add and Remove may be handles (with or without leading "@"),
// DIDs, or "me" (the active authenticated account).
type AssigneeEditInput struct {
	Add    []string
	Remove []string
	Clear  bool
}

func (input AssigneeEditInput) isEmpty() bool {
	return !input.Clear && len(input.Add) == 0 && len(input.Remove) == 0
}

// AssignTicketInput configures assigning, unassigning, or clearing assignees
// on an issue or pull request.
type AssignTicketInput struct {
	Target      backend.Target
	Rkey        string
	Assignees   AssigneeEditInput
	ExpectedCID string
}

var (
	// ErrInvalidAssignee means an assignee selector is empty or not a valid DID.
	ErrInvalidAssignee = errors.New("invalid assignee")
	// ErrConflictingAssigneeFlags means an edit combines --clear with --remove.
	ErrConflictingAssigneeFlags = errors.New("cannot combine --clear with --remove")
)

// AssignIssue assigns, unassigns, or clears assignees on an issue.
func (s *Service) AssignIssue(ctx context.Context, input AssignTicketInput) (*backend.AssignResult, error) {
	return s.assignTicket(ctx, input, false)
}

// AssignPull assigns, unassigns, or clears assignees on a pull request.
func (s *Service) AssignPull(ctx context.Context, input AssignTicketInput) (*backend.AssignResult, error) {
	return s.assignTicket(ctx, input, true)
}

func (s *Service) assignTicket(ctx context.Context, input AssignTicketInput, pull bool) (*backend.AssignResult, error) {
	if input.Assignees.isEmpty() {
		return nil, errors.New("provide at least one assignee, --remove, or --clear")
	}
	if input.Assignees.Clear && len(input.Assignees.Remove) > 0 {
		return nil, ErrConflictingAssigneeFlags
	}
	addDIDs, removeDIDs, knownHandles, err := s.resolveAssigneeEdit(ctx, input.Assignees)
	if err != nil {
		return nil, err
	}
	repo, err := s.resolveNativeSocialRepo(ctx, input.Target)
	if err != nil {
		return nil, err
	}
	record, swapCID, err := s.loadTicketRecordForMutation(ctx, repo, input.Rkey, input.ExpectedCID, pull)
	if err != nil {
		return nil, err
	}
	finalDIDs, changed := applyAssigneeEdit(record, input.Assignees.Clear, addDIDs, removeDIDs)
	if !changed {
		uri := "at://" + backend.StringValue(repo.Value.RepoDid) + "/" + tangled.IssueCollection + "/" + input.Rkey
		return &backend.AssignResult{
			Rkey:      input.Rkey,
			URI:       uri,
			CID:       swapCID,
			Assignees: s.resolveAuthorsBounded(ctx, finalDIDs, knownHandles),
		}, nil
	}
	if legacyTitle, ok := record["title"].(string); ok {
		record["title"] = tangled.Markdown{Type: "org.tangled.markup.markdown#inline", Text: legacyTitle}
	}
	backend.NormalizeTicketLabelTokens(record)
	receipt, warnings, err := s.socialProcedure(ctx, repo, "com.atproto.repo.putRecord", map[string]any{
		"collection": tangled.IssueCollection,
		"rkey":       input.Rkey,
		"swapRecord": swapCID,
		"record":     record,
	})
	if err != nil {
		return nil, err
	}
	return &backend.AssignResult{
		Rkey:      input.Rkey,
		URI:       receipt.URI,
		CID:       receipt.CID,
		Assignees: s.resolveAuthorsBounded(ctx, finalDIDs, knownHandles),
		Warnings:  warnings,
	}, nil
}

func (s *Service) resolveAssigneeEdit(ctx context.Context, input AssigneeEditInput) (addDIDs, removeDIDs []string, knownHandles map[string]string, err error) {
	var selfDID string
	knownHandles = make(map[string]string)
	addDIDs, err = s.resolveAssigneesWithSelf(ctx, input.Add, &selfDID, knownHandles)
	if err != nil {
		return nil, nil, nil, err
	}
	removeDIDs, err = s.resolveAssigneesWithSelf(ctx, input.Remove, &selfDID, knownHandles)
	if err != nil {
		return nil, nil, nil, err
	}
	return addDIDs, removeDIDs, knownHandles, nil
}

func (s *Service) resolveAssignees(ctx context.Context, raw []string) ([]string, error) {
	var selfDID string
	return s.resolveAssigneesWithSelf(ctx, raw, &selfDID, nil)
}

func (s *Service) resolveAssigneesWithSelf(ctx context.Context, raw []string, selfDID *string, knownHandles map[string]string) ([]string, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	resolved := make([]string, 0, len(raw))
	for _, item := range raw {
		did, handle, err := s.resolveAssignee(ctx, item, selfDID)
		if err != nil {
			return nil, err
		}
		if knownHandles != nil && handle != "" {
			knownHandles[did] = handle
		}
		if !slices.Contains(resolved, did) {
			resolved = append(resolved, did)
		}
	}
	return resolved, nil
}

func (s *Service) resolveAssignee(ctx context.Context, raw string, selfDID *string) (did, handle string, err error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", "", fmt.Errorf("%w: specify a handle, DID, or \"me\"", ErrInvalidAssignee)
	}
	if trimmed == "me" {
		if *selfDID == "" {
			current, currentErr := s.Sessions.CurrentDID(ctx)
			if currentErr != nil {
				return "", "", currentErr
			}
			if _, parseErr := syntax.ParseDID(current); parseErr != nil {
				return "", "", fmt.Errorf("%w %q: %w", ErrInvalidAssignee, current, parseErr)
			}
			*selfDID = current
		}
		return *selfDID, "", nil
	}
	if strings.HasPrefix(trimmed, "did:") {
		if _, parseErr := syntax.ParseDID(trimmed); parseErr != nil {
			return "", "", fmt.Errorf("%w %q: %w", ErrInvalidAssignee, trimmed, parseErr)
		}
		return trimmed, "", nil
	}
	cleanHandle := strings.TrimPrefix(trimmed, "@")
	if cleanHandle == "" {
		return "", "", fmt.Errorf("%w %q: specify a handle, DID, or \"me\"", ErrInvalidAssignee, raw)
	}
	ident, err := s.Resolver.ResolveHandle(ctx, cleanHandle)
	if err != nil {
		return "", "", fmt.Errorf("resolve assignee %q: %w", trimmed, err)
	}
	resolvedHandle := ""
	if !ident.Handle.IsInvalidHandle() {
		resolvedHandle = ident.Handle.String()
	}
	return ident.DID.String(), resolvedHandle, nil
}

// applyAssigneeEdit updates a raw ticket record's assignees in place.
// Additions are applied before removals (matching Tangled 0.1.0), duplicates
// are collapsed preserving order, and the field is omitted when empty. It
// reports the resulting DID list and whether the stored value changed.
func applyAssigneeEdit(record map[string]any, clearAssignees bool, addDIDs, removeDIDs []string) ([]string, bool) {
	existing, hadNonString := existingAssigneeDIDs(record["assignees"])

	var updated []string
	if clearAssignees {
		updated = append([]string(nil), addDIDs...)
	} else {
		updated = make([]string, 0, len(existing)+len(addDIDs))
		for _, did := range existing {
			if slices.Contains(removeDIDs, did) || slices.Contains(updated, did) {
				continue
			}
			updated = append(updated, did)
		}
		for _, did := range addDIDs {
			if slices.Contains(removeDIDs, did) || slices.Contains(updated, did) {
				continue
			}
			updated = append(updated, did)
		}
	}
	changed := hadNonString || !slices.Equal(existing, updated)

	if len(updated) == 0 {
		delete(record, "assignees")
	} else {
		stored := make([]any, len(updated))
		for i, did := range updated {
			stored[i] = did
		}
		record["assignees"] = stored
	}
	return updated, changed
}

func existingAssigneeDIDs(raw any) ([]string, bool) {
	switch values := raw.(type) {
	case nil:
		return nil, false
	case []string:
		return append([]string(nil), values...), false
	case []any:
		dids := make([]string, 0, len(values))
		hadNonString := false
		for _, value := range values {
			did, ok := value.(string)
			if !ok || did == "" {
				hadNonString = true
				continue
			}
			dids = append(dids, did)
		}
		return dids, hadNonString
	default:
		return nil, true
	}
}

// resolveAuthorsBounded resolves display handles for an already-completed write
// under a short shared deadline, falling back to DIDs so slow identity lookups
// never mask or time out a saved mutation.
func (s *Service) resolveAuthorsBounded(ctx context.Context, dids []string, knownHandles map[string]string) []backend.Author {
	authors := make([]backend.Author, 0, len(dids))
	timeout := min(assignDisplayLookupTimeout, s.RequestTimeout())
	lookupCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	for _, did := range dids {
		if did == "" {
			continue
		}
		if handle := knownHandles[did]; handle != "" {
			authors = append(authors, backend.Author{DID: did, Handle: handle})
			continue
		}
		if lookupCtx.Err() != nil {
			authors = append(authors, backend.Author{DID: did, Handle: did})
			continue
		}
		authors = append(authors, s.ResolveAuthor(lookupCtx, did))
	}
	return authors
}
