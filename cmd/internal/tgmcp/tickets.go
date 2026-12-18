package tgmcp

import (
	"context"
	"strings"
	"time"

	"github.com/alyraffauf/tg/cmd/internal/app"
	"github.com/alyraffauf/tg/cmd/internal/backend"
	"github.com/alyraffauf/tg/cmd/internal/termui"
)

func (c *call) listOptions() app.ListOptions {
	return app.ListOptions{
		Author: strings.TrimPrefix(c.str("author"), "@"), State: c.str("state"), Labels: c.list("labels"),
		Limit: c.integer("limit"), Order: c.str("order"), Query: c.str("query"), Since: c.str("since"), Until: c.str("until"), Sort: c.str("sort"),
	}
}

func (c *call) assignment(target backend.Target, key string) app.AssignTicketInput {
	return app.AssignTicketInput{
		Target: target, Rkey: key, ExpectedCID: c.str("expected_cid"),
		Assignees: app.AssigneeEditInput{Add: c.list("add"), Remove: c.list("remove"), Clear: c.enabled("clear")},
	}
}

func (c *call) ticketEdit(target backend.Target, key string) app.EditTicketInput {
	return app.EditTicketInput{
		Target: target, Rkey: key, ExpectedCID: c.str("expected_cid"),
		Title: c.optional("title"), Body: c.optional("body"), Attachments: c.list("attachments"),
		Labels: backend.LabelEditInput{AddLabels: c.list("add_labels"), RemoveLabels: c.list("remove_labels"), ClearLabels: c.enabled("clear_labels")},
	}
}

func (c *call) commentBody() string {
	if strings.TrimSpace(c.str("body")) == "" {
		return ""
	}
	return c.str("body")
}

func (c *call) workingDirectory() string {
	if dir := c.str("working_directory"); dir != "" {
		return dir
	}
	dir, _ := termui.Getwd()
	return dir
}

func (c *call) watchInput(target backend.Target, key string) backend.PullWatchInput {
	// Reserve time for the journal commit and for serializing the batch.
	timeout := max(time.Duration(min(c.seconds(), c.timeout.Seconds()*0.6)*float64(time.Second)), time.Nanosecond)
	return backend.PullWatchInput{
		Target: target, Rkey: key, Cursor: c.str("cursor"), Timeout: timeout, Interval: 5 * time.Second,
		MaxEvents: c.number("max_events"), MaxBytes: c.number("max_bytes"),
	}
}

func (c *call) listIssues(ctx context.Context) (*backend.ItemListResult, error) {
	return c.service.ListIssues(ctx, c.repo, c.listOptions())
}

func (c *call) viewIssue(ctx context.Context) (*backend.ViewResult, error) {
	target, key, err := c.ticket(ctx, backend.TicketKindIssue)
	if err != nil {
		return nil, err
	}
	return c.service.ViewIssue(ctx, target, key, app.ViewOptions{Comments: c.enabled("comments")})
}

func (c *call) createIssue(ctx context.Context) (*backend.CreatedRecordResult, error) {
	return c.service.CreateIssueWithInput(ctx, app.CreateIssueInput{
		Target: c.repo, Title: c.str("title"), Body: c.str("body"), Attachments: c.list("attachments"), Labels: c.list("labels"), Assignees: c.list("assignees"),
	})
}

func (c *call) assignIssue(ctx context.Context) (*backend.AssignResult, error) {
	target, key, err := c.ticket(ctx, backend.TicketKindIssue)
	if err != nil {
		return nil, err
	}
	return c.service.AssignIssue(ctx, c.assignment(target, key))
}

func (c *call) editIssue(ctx context.Context) (*backend.UpdatedRecordResult, error) {
	target, key, err := c.ticket(ctx, backend.TicketKindIssue)
	if err != nil {
		return nil, err
	}
	return c.service.EditIssue(ctx, c.ticketEdit(target, key))
}

func (c *call) commentOnIssue(ctx context.Context) (*backend.CreatedRecordResult, error) {
	target, key, err := c.ticket(ctx, backend.TicketKindIssue)
	if err != nil {
		return nil, err
	}
	return c.service.CommentIssue(ctx, target, key, c.commentBody(), app.CommentOptions{ReplyTo: c.str("reply_to"), Attachments: c.list("attachments")})
}

func (c *call) closeIssue(ctx context.Context) (*backend.StateResult, error) {
	target, key, err := c.ticket(ctx, backend.TicketKindIssue)
	if err != nil {
		return nil, err
	}
	return c.service.SetIssueState(ctx, target, key, "closed", c.str("expected_cid"))
}

func (c *call) completeIssue(ctx context.Context) (*backend.StateResult, error) {
	target, key, err := c.ticket(ctx, backend.TicketKindIssue)
	if err != nil {
		return nil, err
	}
	return c.service.SetIssueState(ctx, target, key, "completed", c.str("expected_cid"))
}

func (c *call) reopenIssue(ctx context.Context) (*backend.StateResult, error) {
	target, key, err := c.ticket(ctx, backend.TicketKindIssue)
	if err != nil {
		return nil, err
	}
	return c.service.SetIssueState(ctx, target, key, "open", c.str("expected_cid"))
}

func (c *call) deleteIssue(ctx context.Context) (*backend.TicketDeleteResult, error) {
	target, key, err := c.ticket(ctx, backend.TicketKindIssue)
	if err != nil {
		return nil, err
	}
	return c.service.DeleteIssue(ctx, target, key, c.str("expected_cid"))
}

func (c *call) listPullRequests(ctx context.Context) (*backend.ItemListResult, error) {
	return c.service.ListPulls(ctx, c.repo, c.listOptions())
}

func (c *call) viewPullRequest(ctx context.Context) (*backend.ViewResult, error) {
	target, key, err := termui.ResolveOptionalPullTarget(ctx, c.str("repo"), c.str("rkey"), c.service)
	if err != nil {
		return nil, err
	}
	return c.service.ViewPull(ctx, target, key, app.ViewOptions{Comments: c.enabled("comments"), Checks: c.enabled("checks"), RepoDir: c.str("working_directory"), Source: c.source})
}

func (c *call) diffPullRequest(ctx context.Context) (*backend.PullDiffResult, error) {
	target, key, err := c.ticket(ctx, backend.TicketKindPull)
	if err != nil {
		return nil, err
	}
	patch, err := c.service.PullPatch(ctx, target, key)
	if err != nil {
		return nil, err
	}
	return &backend.PullDiffResult{Patch: string(patch.Patch)}, nil
}

func (c *call) editPullRequest(ctx context.Context) (*backend.UpdatedRecordResult, error) {
	target, key, err := c.ticket(ctx, backend.TicketKindPull)
	if err != nil {
		return nil, err
	}
	return c.service.EditPull(ctx, c.ticketEdit(target, key))
}

func (c *call) assignPullRequest(ctx context.Context) (*backend.AssignResult, error) {
	target, key, err := c.ticket(ctx, backend.TicketKindPull)
	if err != nil {
		return nil, err
	}
	return c.service.AssignPull(ctx, c.assignment(target, key))
}

func (c *call) commentOnPullRequest(ctx context.Context) (*backend.CreatedRecordResult, error) {
	target, key, err := c.ticket(ctx, backend.TicketKindPull)
	if err != nil {
		return nil, err
	}
	return c.service.CommentPull(ctx, target, key, c.commentBody(), app.CommentOptions{
		ReplyTo: c.str("reply_to"), Attachments: c.list("attachments"), Revision: c.str("commit"), RepoDir: c.workingDirectory(),
	})
}

func (c *call) pinPullRequestComment(ctx context.Context) (*backend.UpdatedRecordResult, error) {
	return c.service.PinPullComment(ctx, app.PinPullCommentInput{
		Target: c.repo, Comment: c.str("rkey"), Revision: c.str("commit"), Unpin: c.enabled("unpin"),
		RepoDir: c.workingDirectory(), ExpectedCID: c.str("expected_cid"),
	})
}

func (c *call) closePullRequest(ctx context.Context) (*backend.StateResult, error) {
	target, key, err := c.ticket(ctx, backend.TicketKindPull)
	if err != nil {
		return nil, err
	}
	return c.service.SetPullState(ctx, target, key, "closed", c.str("expected_cid"))
}

func (c *call) reopenPullRequest(ctx context.Context) (*backend.StateResult, error) {
	target, key, err := c.ticket(ctx, backend.TicketKindPull)
	if err != nil {
		return nil, err
	}
	return c.service.SetPullState(ctx, target, key, "open", c.str("expected_cid"))
}

func (c *call) markPullRequestMerged(ctx context.Context) (*backend.StateResult, error) {
	target, key, err := c.ticket(ctx, backend.TicketKindPull)
	if err != nil {
		return nil, err
	}
	return c.service.MarkPullMerged(ctx, app.MarkPullMergedInput{Target: target, Rkey: key, ExpectedCID: c.str("expected_cid")})
}

func (c *call) mergePullRequest(ctx context.Context) (*backend.MergePullResult, error) {
	target, key, err := c.ticket(ctx, backend.TicketKindPull)
	if err != nil {
		return nil, err
	}
	input := app.MergePullInput{Target: target, Rkey: key, Style: app.MergeStyle(c.str("style")), Message: c.str("message")}
	if c.has("author") {
		input.Author, err = app.ParseMergeAuthor(c.str("author"))
		if err != nil {
			return nil, err
		}
	}
	return c.service.MergePull(ctx, input)
}

func (c *call) deletePullRequest(ctx context.Context) (*backend.TicketDeleteResult, error) {
	target, key, err := c.ticket(ctx, backend.TicketKindPull)
	if err != nil {
		return nil, err
	}
	return c.service.DeletePull(ctx, app.DeletePullInput{Target: target, Rkey: key, ExpectedCID: c.str("expected_cid"), Force: c.enabled("force")})
}

func (c *call) viewComment(ctx context.Context) (*backend.CommentViewResult, error) {
	return c.service.ViewComment(ctx, c.repo, c.str("rkey"))
}

func (c *call) editComment(ctx context.Context) (*backend.UpdatedRecordResult, error) {
	return c.service.EditComment(ctx, app.EditCommentInput{
		Target: c.repo, Comment: c.str("rkey"), ExpectedCID: c.str("expected_cid"), Body: c.optional("body"),
		Attachments: c.list("attachments"), ExplicitAttachmentsOnly: true,
		Revision: c.str("revision"), Unpin: c.enabled("unpin"), RepoDir: c.workingDirectory(),
	})
}

func (c *call) deleteComment(ctx context.Context) (*backend.CommentDeleteResult, error) {
	return c.service.DeleteComment(ctx, app.DeleteCommentInput{Target: c.repo, Comment: c.str("rkey"), ExpectedCID: c.str("expected_cid")})
}

func (c *call) createPullRequest(ctx context.Context) (*backend.PRCreateResult, error) {
	return c.service.CreatePull(ctx, app.CreatePullInput{
		Target: c.repo, Source: c.source, RepoDir: c.str("working_directory"), ImageDir: c.str("working_directory"),
		Title: c.str("title"), TitleSet: c.has("title"), Body: c.str("body"), BodySet: c.has("body"), Fill: c.enabled("fill"),
		Base: c.str("base"), Head: c.str("head"), Labels: c.list("labels"), Assignees: c.list("assignees"), Attachments: c.list("attachments"),
	})
}

func (c *call) updatePullRequest(ctx context.Context) (*backend.PRUpdateResult, error) {
	target, key, err := termui.ResolveOptionalPullTarget(ctx, c.str("repo"), c.str("rkey"), c.service)
	if err != nil {
		return nil, err
	}
	input := app.UpdatePullRoundInput{
		Target: target, Rkey: key, Source: c.source, SourceBranch: c.str("source_branch"), Base: c.str("base"), Head: c.str("head"), RepoDir: c.workingDirectory(),
	}
	if c.has("after") {
		input.After = new(c.number("after"))
	}
	return c.service.UpdatePullRound(ctx, input)
}

func (c *call) checkoutPullRequest(ctx context.Context) (*backend.PRCheckoutResult, error) {
	target, key, err := c.service.ResolveOptionalTicketRef(ctx, c.str("repo"), c.str("rkey"), backend.TicketKindPull)
	if err != nil {
		return nil, err
	}
	return c.service.CheckoutPull(ctx, app.CheckoutPullInput{Target: target, Rkey: key, Branch: c.str("branch"), Force: c.enabled("force"), RepoDir: c.str("working_directory")})
}

func (c *call) watchPullRequest(ctx context.Context) (*backend.PullWatchResult, error) {
	target, key, err := c.ticket(ctx, backend.TicketKindPull)
	if err != nil {
		return nil, err
	}
	return c.service.WatchPullBatch(ctx, c.watchInput(target, key))
}

func (c *call) createReaction(ctx context.Context) (*backend.ReactionCreateResult, error) {
	return c.service.CreateReaction(ctx, c.repo, app.CreateReactionInput{Reaction: c.str("reaction"), Ticket: c.str("ticket"), Comment: c.str("comment")})
}

func (c *call) deleteReaction(ctx context.Context) (*backend.ReactionDeleteResult, error) {
	return c.service.DeleteReaction(ctx, c.repo, app.DeleteReactionInput{Reaction: c.str("reaction"), Ticket: c.str("ticket"), Comment: c.str("comment")})
}
