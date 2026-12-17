package cli

import (
	"fmt"
	"io"
	"strings"
	"unicode"

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

func newIssueViewCommand(service *app.Service) *cobra.Command {
	var repository string
	var showComments bool

	command := &cobra.Command{
		Use:   "view <record-key>",
		Short: "View an issue",
		Long: `View an issue by its record key, the last part of its at:// URI.

Without --repo, tg uses the origin remote in the current directory.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			target, err := resolveTargetFlag(ctx, repository, service)
			if err != nil {
				return err
			}
			view, err := service.ViewIssue(ctx, target, args[0], app.ViewOptions{Comments: showComments})
			if err != nil {
				return err
			}
			return output(cmd, view, func(view *app.ViewResult) {
				out := cmd.OutOrStdout()
				plainFields := []detailField{
					{"Title", view.Title},
					{"Status", view.State},
					{"Author", view.Author.Handle},
					{"Created", localTimestamp(view.CreatedAt)},
				}
				if labels := labelNames(view.Labels); labels != "" {
					plainFields = append(plainFields, detailField{"Labels", labels})
				}
				renderDetailDocument(out, detailDocument{
					title:       view.Title,
					identifier:  "#" + view.Rkey,
					state:       view.State,
					meta:        []string{view.Author.Handle, localTimestamp(view.CreatedAt)},
					labels:      view.Labels,
					body:        view.Body,
					plainFields: plainFields,
				})
				if showComments {
					renderTicketComments(out, view.Comments)
				}
			})
		},
	}
	command.Flags().StringVarP(&repository, "repo", "R", "", "Target repository as handle/repo")
	command.Flags().BoolVarP(&showComments, "comments", "c", false, "Show comments on the issue")
	return command
}

func renderTicketComments(writer io.Writer, comments []app.Comment) {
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
	if caps.interactive {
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
		if caps.interactive {
			_ = writeStyledWithCaps(writer, caps, "\n"+theme.renderRule(width)+"\n"+theme.muted.Render(header)+"\n\n")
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
