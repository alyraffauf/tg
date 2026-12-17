package cli

import (
	"context"
	"fmt"
	"io"
	"strings"
	"unicode"

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

type issueViewService interface {
	TargetFromCWD(context.Context) (app.Target, error)
	ViewIssue(context.Context, app.Target, string, ...app.ViewOptions) (*app.ViewResult, error)
	IssueWebURL(context.Context, app.Target, string) (string, error)
}

func newIssueViewCommand(service issueViewService) *cobra.Command {
	var repository string
	var showComments bool
	var openWeb bool

	command := &cobra.Command{
		Use:   "view <record-key|url|at-uri>",
		Short: "View an issue",
		Long: `View an issue by its record key, Tangled web URL, or at:// URI.

When a URL or at:// URI is given, tg resolves the repository from it and
rejects conflicting --repo values. Without --repo or a repository-qualified
reference, tg uses the origin remote in the current directory. Pass --web to
open the issue in your browser instead of printing it. To open an individual
comment in your browser, use "tg browse --comment <record-key | at://...>".`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if openWeb {
				if err := rejectWebOutputConflict(cmd); err != nil {
					return err
				}
			}
			ctx := cmd.Context()
			target, rkey, err := resolveTicketFlag(ctx, repository, args[0], app.TicketKindIssue, service)
			if err != nil {
				return err
			}
			if openWeb {
				targetURL, urlErr := service.IssueWebURL(ctx, target, rkey)
				if urlErr != nil {
					return urlErr
				}
				return openInBrowser(cmd, targetURL)
			}
			setTemplateMeta(cmd, templateMeta{repo: target.String(), showComments: showComments})
			fetchComments := showComments ||
				templateUsesField(cmd, slotTicketView, "Ticket", "comments") ||
				templateUsesField(cmd, slotTicketView, "Ticket", "comment_count")
			view, err := service.ViewIssue(ctx, target, rkey, app.ViewOptions{Comments: fetchComments})
			if err != nil {
				return err
			}
			return outputPaged(cmd, view, func(view *app.ViewResult) {
				out := cmd.OutOrStdout()
				fetcher, _ := service.(avatarFetcher)
				avatars := loadAvatarsForWriter(ctx, fetcher, out, ticketViewAvatarDIDs(view, showComments))
				avatars.transmit(out)
				renderIssueView(out, view, avatars, showComments)
			})
		},
	}
	command.Flags().StringVarP(&repository, "repo", "R", "", "Target repository as handle/repo")
	command.Flags().BoolVarP(&showComments, "comments", "c", false, "Show comments on the issue")
	command.Flags().BoolVarP(&openWeb, "web", "w", false, "Open the issue in your browser")
	return command
}

func renderIssueView(out io.Writer, view *app.ViewResult, avatars *avatarSet, showComments bool) {
	theme := themeFor(out)
	plainFields := []detailField{
		{"Title", view.Title},
		{"Status", view.State},
		{"Author", view.Author.Handle},
		{"Created", localTimestamp(view.CreatedAt)},
	}
	var fields []detailField
	if assignees := assigneeNames(view.Assignees); assignees != "" {
		plainFields = append(plainFields, detailField{"Assignees", assignees})
		fields = append(fields, detailField{"Assignees", assignees})
	}
	if labels := labelNames(view.Labels); labels != "" {
		plainFields = append(plainFields, detailField{"Labels", labels})
	}
	authorMeta := view.Author.Handle
	if avatars.has(view.Author.DID) {
		authorMeta = avatars.prefix(view.Author.DID, theme.muted.Render(sanitizeTerminalText(view.Author.Handle)))
	}
	renderDetailDocument(out, detailDocument{
		title:       view.Title,
		identifier:  "#" + view.Rkey,
		state:       view.State,
		meta:        []string{authorMeta, localTimestamp(view.CreatedAt)},
		fields:      fields,
		labels:      view.Labels,
		body:        view.Body,
		plainFields: plainFields,
	})
	if showComments {
		renderTicketCommentsWithAvatars(out, view.Comments, avatars)
	}
}

func ticketViewAvatarDIDs(view *app.ViewResult, includeComments bool) []string {
	dids := make([]string, 0, 1+len(view.Comments))
	if view.Author.DID != "" {
		dids = append(dids, view.Author.DID)
	}
	if includeComments {
		for _, comment := range view.Comments {
			if comment.Author.DID != "" {
				dids = append(dids, comment.Author.DID)
			}
		}
	}
	return dids
}

func renderTicketComments(writer io.Writer, comments []app.Comment) {
	renderTicketCommentsWithAvatars(writer, comments, nil)
}

func renderTicketCommentsWithAvatars(writer io.Writer, comments []app.Comment, avatars *avatarSet) {
	caps := detectTerminalCaps(writer)
	if len(comments) == 0 {
		_, _ = fmt.Fprintln(writer, "\nNo comments.")
		return
	}
	theme := newTheme(caps)
	width := caps.width
	if width <= 0 {
		width = defaultTerminalWidth
	}
	if caps.richLayout() {
		_ = writeStyledWithCaps(writer, caps, "\n"+theme.heading.Render(fmt.Sprintf("Comments (%d)", len(comments)))+"\n")
	} else {
		_, _ = fmt.Fprintf(writer, "\nComments (%d):\n", len(comments))
	}
	for _, comment := range comments {
		header := terminalCommentText(fmt.Sprintf("%s · %s · %s", comment.Author.Handle, localTimestamp(comment.CreatedAt), comment.Rkey))
		if comment.ReplyTo != "" {
			header += " (reply to " + terminalCommentText(shortRecordKey(comment.ReplyTo)) + ")"
		}
		if comment.Commit != nil && comment.Commit.OID != "" {
			header += " (pinned to " + terminalCommentText(shortCommit(comment.Commit.OID)) + ")"
		}
		if caps.richLayout() {
			styledHeader := avatars.prefix(comment.Author.DID, theme.muted.Render(header))
			_ = writeStyledWithCaps(writer, caps, "\n"+theme.renderRule(width)+"\n"+styledHeader+"\n\n")
		} else {
			_, _ = fmt.Fprintf(writer, "\n--- %s ---\n", header)
		}
		renderMarkdownWithCaps(writer, terminalCommentText(comment.Body), caps)
	}
}

func terminalCommentText(text string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return -1
		}
		return r
	}, text)
}

func shortRecordKey(uri string) string {
	if _, after, ok := strings.CutLast(uri, "/"); ok {
		return after
	}
	return uri
}
