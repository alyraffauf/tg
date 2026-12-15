package cli

import (
	"fmt"
	"io"
	"strconv"

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

func newPRViewCommand(service *app.Service) *cobra.Command {
	var repository string
	var showComments bool
	var showChecks bool

	command := &cobra.Command{
		Use:   "view <record-key>",
		Short: "View a pull request",
		Long: `View a pull request by its record key, the last part of its at:// URI.

Without --repo, tg uses the origin remote in the current directory.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			target, err := resolveTargetFlag(ctx, repository, service)
			if err != nil {
				return err
			}
			view, err := service.ViewPull(ctx, target, args[0], app.ViewOptions{
				Comments: showComments,
				Checks:   showChecks,
			})
			if err != nil {
				return err
			}
			return output(cmd, view, func(view *app.ViewResult) {
				out := cmd.OutOrStdout()
				branch := view.SourceBranch + " → " + view.TargetBranch
				round := strconv.Itoa(view.RoundCount)
				if view.Head != "" {
					round += fmt.Sprintf(" (head %.7s)", view.Head)
				}
				plainFields := []detailField{
					{"Title", view.Title},
					{"Status", view.State},
					{"Author", view.Author.Handle},
					{"Created", localTimestamp(view.CreatedAt)},
					{"Branch", branch},
					{"Round", round},
				}
				if labels := labelNames(view.Labels); labels != "" {
					plainFields = append(plainFields, detailField{"Labels", labels})
				}
				renderDetailDocument(out, detailDocument{
					title:      view.Title,
					identifier: "#" + view.Rkey,
					state:      view.State,
					meta:       []string{view.Author.Handle, localTimestamp(view.CreatedAt)},
					fields: []detailField{
						{"Branch", branch},
						{"Round", round},
					},
					labels:      view.Labels,
					body:        view.Body,
					plainFields: plainFields,
				})
				if len(view.Rounds) > 1 {
					renderPatchRounds(out, view.Rounds)
				}
				if showChecks {
					renderPullChecksSection(out, view.Pipelines)
				}
				if showComments {
					renderTicketComments(out, view.Comments)
				}
			})
		},
	}
	command.Flags().StringVarP(&repository, "repo", "R", "", "Target repository as handle/repo")
	command.Flags().BoolVarP(&showComments, "comments", "c", false, "Show comments on the pull request")
	command.Flags().BoolVar(&showChecks, "checks", false, "Show CI pipelines for the pull request")
	return command
}

func renderPatchRounds(writer io.Writer, rounds []app.PatchRound) {
	caps := detectTerminalCaps(writer)
	if caps.interactive {
		theme := newTheme(caps)
		_ = writeStyledWithCaps(writer, caps, "\n"+theme.heading.Render(fmt.Sprintf("Rounds (%d)", len(rounds)))+"\n")
	} else {
		_, _ = fmt.Fprintf(writer, "\nRounds (%d):\n", len(rounds))
	}
	header := []string{"ROUND", "BASE", "HEAD", "BRANCH", "CREATED"}
	rows := make([][]string, 0, len(rounds))
	for i, round := range rounds {
		rows = append(rows, []string{
			strconv.Itoa(i + 1),
			shortCommit(round.Base),
			shortCommit(round.Head),
			round.SourceBranch,
			shortDate(round.CreatedAt),
		})
	}
	if caps.interactive {
		renderTerminalTable(writer, header, rows, newTheme(caps))
		return
	}
	renderPlainTable(writer, header, rows)
}

func renderPullChecksSection(writer io.Writer, pipelines []app.Pipeline) {
	caps := detectTerminalCaps(writer)
	if caps.interactive {
		theme := newTheme(caps)
		suffix := "\n"
		if len(pipelines) == 0 {
			suffix = "\n\n"
		}
		_ = writeStyledWithCaps(writer, caps, "\n"+theme.heading.Render("Checks")+suffix)
	} else {
		_, _ = fmt.Fprintln(writer, "\nChecks:")
	}
	renderPipelineList(writer, pipelines)
}
