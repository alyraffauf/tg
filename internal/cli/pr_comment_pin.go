package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

type pullCommentPinService interface {
	cwdTargetResolver
	PinPullComment(context.Context, app.PinPullCommentInput) (*app.UpdatedRecordResult, error)
}

func newPRCommentPinCommand(service pullCommentPinService) *cobra.Command {
	var repository, revision, expectedCID string
	var unpin bool

	command := &cobra.Command{
		Use:   "comment-pin <comment-rkey>",
		Short: "Pin, move, or unpin a pull request comment's commit",
		Long: `Pin a pull request comment to a commit, move its pin to another commit, or remove its pin.

Pass the comment's record key or its at:// URI. Supply --revision with a full 40- or 64-character commit SHA or a revision in the local checkout, or pass --unpin to remove the pin.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := preflightWriteTemplate(cmd, slotChanged); err != nil {
				return err
			}
			ctx := cmd.Context()
			trimmedRevision := strings.TrimSpace(revision)
			if !unpin && trimmedRevision == "" {
				return errors.New("provide --revision or --unpin")
			}
			commentRef := strings.TrimSpace(args[0])
			var target app.Target
			var err error
			if repository != "" || !strings.HasPrefix(commentRef, "at://") {
				target, err = resolveTargetFlag(ctx, repository, service)
				if err != nil {
					return err
				}
			}
			result, err := service.PinPullComment(ctx, app.PinPullCommentInput{
				Target:      target,
				Comment:     commentRef,
				Revision:    trimmedRevision,
				Unpin:       unpin,
				RepoDir:     revisionRepoDir(trimmedRevision),
				ExpectedCID: expectedCID,
			})
			if err != nil {
				return err
			}
			action := "pinned"
			if unpin {
				action = "unpinned"
			}
			setTemplateMeta(cmd, templateMeta{repo: target.String(), isPull: true, writeKind: "comment", writeAction: action})
			return outputStatus(cmd, result, func(result *app.UpdatedRecordResult) {
				if unpin {
					_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Unpinned comment %s\n", result.Rkey)
					return
				}
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Pinned comment %s\n", result.Rkey)
			})
		},
	}
	command.Flags().StringVarP(&repository, "repo", "R", "", "Target repository as handle/repo")
	command.Flags().StringVarP(&revision, "revision", "r", "", "Pin comment to a commit (full 40- or 64-character SHA or local Git revision)")
	command.Flags().BoolVar(&unpin, "unpin", false, "Remove the comment's commit pin")
	command.Flags().StringVar(&expectedCID, "expected-cid", "", "Reject changes unless this record CID is current")
	command.MarkFlagsMutuallyExclusive("revision", "unpin")
	return command
}

func validateExplicitRevision(cmd *cobra.Command, revision string) error {
	if cmd.Flags().Changed("revision") && strings.TrimSpace(revision) == "" {
		return errors.New("--revision must not be empty")
	}
	return nil
}

func revisionRepoDir(revision string) string {
	if strings.TrimSpace(revision) == "" {
		return ""
	}
	dir, err := getwd()
	if err != nil {
		return ""
	}
	return dir
}
