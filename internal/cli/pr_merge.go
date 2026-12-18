package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode"

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

type pullMergeService interface {
	cwdTargetResolver
	MergePull(context.Context, app.MergePullInput) (*app.MergePullResult, error)
}

func newPRMergeCommand(service pullMergeService) *cobra.Command {
	var repository, message, authorRaw string
	var mergeFlag, squashFlag, rebaseFlag bool

	command := &cobra.Command{
		Use:   "merge <record-key|url|at-uri>",
		Short: "Merge a pull request",
		Long:  "Merge a pull request into its target branch. Accepts a record key, Tangled web URL, or at:// URI. Creates a merge commit by default; pass --squash or --rebase to choose another strategy.",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := preflightWriteTemplate(cmd, slotChanged); err != nil {
				return err
			}
			style, msg, author, err := parseMergeOptions(cmd, mergeFlag, squashFlag, rebaseFlag, message, authorRaw)
			if err != nil {
				return err
			}
			ctx := cmd.Context()
			target, rkey, err := resolveTicketFlag(ctx, repository, args[0], app.TicketKindPull, service)
			if err != nil {
				return err
			}
			result, err := service.MergePull(ctx, app.MergePullInput{
				Target:  target,
				Rkey:    rkey,
				Style:   style,
				Message: msg,
				Author:  author,
			})
			if err != nil {
				return err
			}
			setTemplateMeta(cmd, templateMeta{repo: target.String(), isPull: true, writeKind: "pull request", writeAction: "merged"})
			return outputStatus(cmd, result, func(result *app.MergePullResult) {
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Pull request %s merged\n", result.Rkey)
			})
		},
	}
	command.Flags().StringVarP(&repository, "repo", "R", "", "Target repository as handle/repo")
	command.Flags().BoolVar(&mergeFlag, "merge", false, "Create a merge commit (default)")
	command.Flags().BoolVar(&squashFlag, "squash", false, "Squash commits into one commit")
	command.Flags().BoolVar(&rebaseFlag, "rebase", false, "Rebase commits onto the target branch")
	command.Flags().StringVarP(&message, "message", "m", "", "Commit message for merge or squash commits; pass - to read from stdin (default: Merge pull request #<rkey> and the PR title)")
	command.Flags().StringVar(&authorRaw, "author", "", `Author for merge or squash commits in "Name <email>" format (default: the knot's committer)`)
	return command
}

func parseMergeOptions(cmd *cobra.Command, mergeFlag, squashFlag, rebaseFlag bool, message, authorRaw string) (app.MergeStyle, string, *app.MergeAuthor, error) {
	style, err := selectedMergeStyle(mergeFlag, squashFlag, rebaseFlag)
	if err != nil {
		return "", "", nil, err
	}
	if style == app.MergeStyleRebase {
		if cmd.Flags().Changed("message") {
			return "", "", nil, errors.New("--message cannot be used with --rebase")
		}
		if cmd.Flags().Changed("author") {
			return "", "", nil, errors.New("--author cannot be used with --rebase")
		}
		return style, "", nil, nil
	}
	if cmd.Flags().Changed("message") && message == "-" {
		message, err = readMergeMessageStdin(cmd.InOrStdin())
		if err != nil {
			return "", "", nil, err
		}
	}
	var author *app.MergeAuthor
	if cmd.Flags().Changed("author") {
		author, err = app.ParseMergeAuthor(authorRaw)
		if err != nil {
			return "", "", nil, err
		}
	}
	return style, message, author, nil
}

func selectedMergeStyle(mergeFlag, squashFlag, rebaseFlag bool) (app.MergeStyle, error) {
	selected := 0
	style := app.MergeStyleMerge
	if mergeFlag {
		selected++
		style = app.MergeStyleMerge
	}
	if squashFlag {
		selected++
		style = app.MergeStyleSquash
	}
	if rebaseFlag {
		selected++
		style = app.MergeStyleRebase
	}
	if selected > 1 {
		return "", errors.New("--merge, --squash, and --rebase cannot be used together")
	}
	return style, nil
}

func readMergeMessageStdin(reader io.Reader) (string, error) {
	data, err := io.ReadAll(io.LimitReader(reader, app.MaxMergeCommitMessageBytes+1))
	if err != nil {
		return "", fmt.Errorf("read merge message from stdin: %w", err)
	}
	if len(data) > app.MaxMergeCommitMessageBytes {
		return "", fmt.Errorf("commit message exceeds %d bytes", app.MaxMergeCommitMessageBytes)
	}
	return strings.TrimRightFunc(string(data), unicode.IsSpace), nil
}
