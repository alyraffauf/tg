package cli

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

type pullUpdateService interface {
	cwdTargetResolver
	UpdatePullRound(context.Context, app.UpdatePullRoundInput) (*app.PRUpdateResult, error)
}

type prUpdateOptions struct {
	base             string
	head             string
	repository       string
	sourceRepository string
	sourceBranch     string
	after            string
}

func newPRUpdateCommand(service pullUpdateService) *cobra.Command {
	var opts prUpdateOptions

	command := &cobra.Command{
		Use:   "update <record-key>",
		Short: "Submit a new round for a pull request",
		Long: `Submit a new immutable patch round for an open pull request.

Push the commits first; tg does not push automatically.

By default, --head uses the published tip of the source branch and --base
computes the merge base with the pull request's target branch. Override either
with a full 40- or 64-character commit hash or a revision in the current Git
checkout (such as HEAD or HEAD~1).

Use --source-branch to set the branch containing the head commit (default: the
latest round's source branch unless --source-repo is changed). Use --after to
perform a client-side pre-submit snapshot check requiring the latest observed
patch version to match a 0-based decimal index (0 is the first patch,
roundCount - 1 is the latest).`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runPRUpdate(cmd, service, opts, args[0])
		},
	}
	command.Flags().StringVarP(&opts.repository, "repo", "R", "", "Target repository as handle/repo")
	command.Flags().StringVar(&opts.sourceRepository, "source-repo", "", "Source repository as handle/repo (default: latest round's source repo)")
	command.Flags().StringVar(&opts.sourceBranch, "source-branch", "", "Branch containing the head commit (default: latest round's source branch)")
	command.Flags().StringVarP(&opts.head, "head", "H", "", "Head commit hash or local revision (default: published tip of the source branch)")
	command.Flags().StringVarP(&opts.base, "base", "B", "", "Base commit hash or local revision (default: merge base with target branch)")
	command.Flags().StringVar(&opts.after, "after", "", "Only update if the latest observed patch version matches this 0-based decimal index")
	return command
}

func runPRUpdate(cmd *cobra.Command, service pullUpdateService, opts prUpdateOptions, rkey string) error {
	if err := validatePRUpdateTextFlags(cmd, opts); err != nil {
		return err
	}
	after, hasAfter, err := parsePRUpdateAfter(cmd, opts.after)
	if err != nil {
		return err
	}
	var afterVersion *int
	if hasAfter {
		afterVersion = &after
	}
	repoDir, err := getwd()
	if err != nil {
		return err
	}
	target, err := resolveTargetFlag(cmd.Context(), opts.repository, service)
	if err != nil {
		return err
	}
	var source *app.Target
	if parsedSource, ok, parseErr := parseOptionalTarget(opts.sourceRepository); parseErr != nil {
		return parseErr
	} else if ok {
		source = &parsedSource
	}
	result, err := service.UpdatePullRound(cmd.Context(), app.UpdatePullRoundInput{
		Target:       target,
		Source:       source,
		SourceBranch: opts.sourceBranch,
		Head:         opts.head,
		Base:         opts.base,
		After:        afterVersion,
		RepoDir:      repoDir,
		Rkey:         rkey,
	})
	if err != nil {
		return err
	}
	return output(cmd, result, func(*app.PRUpdateResult) {})
}

func validatePRUpdateTextFlags(cmd *cobra.Command, opts prUpdateOptions) error {
	if cmd.Flags().Changed("head") && strings.TrimSpace(opts.head) == "" {
		return errors.New("--head must not be empty")
	}
	if cmd.Flags().Changed("base") && strings.TrimSpace(opts.base) == "" {
		return errors.New("--base must not be empty")
	}
	if cmd.Flags().Changed("source-branch") && strings.TrimSpace(opts.sourceBranch) == "" {
		return errors.New("--source-branch must not be empty")
	}
	return nil
}

func parsePRUpdateAfter(cmd *cobra.Command, raw string) (int, bool, error) {
	if !cmd.Flags().Changed("after") {
		return 0, false, nil
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.HasPrefix(trimmed, "+") {
		return 0, false, fmt.Errorf("invalid --after value %q: must be a non-negative base-10 integer", raw)
	}
	value, err := strconv.Atoi(trimmed)
	if err != nil {
		return 0, false, fmt.Errorf("invalid --after value %q: must be a non-negative base-10 integer", raw)
	}
	if value < 0 {
		return 0, false, errors.New("--after must be 0 or greater")
	}
	return value, true, nil
}

func newPRCloseCommand(service *app.Service) *cobra.Command {
	return newPRStateCommand(service, "close", "closed")
}

func newPRReopenCommand(service *app.Service) *cobra.Command {
	return newPRStateCommand(service, "reopen", "open")
}

type pullEditService interface {
	cwdTargetResolver
	EditPull(context.Context, app.EditTicketInput) (*app.UpdatedRecordResult, error)
}

func newPREditCommand(service pullEditService) *cobra.Command {
	var titleText, bodyText, repository, expectedCID string
	var labels app.LabelEditInput

	command := &cobra.Command{
		Use:   "edit <record-key>",
		Short: "Edit a pull request",
		Long:  "Edit a pull request's title, body, or labels. Label names must match exactly one repository definition.\n\nLabel edits also drop references to deleted definitions and report a warning.",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var title, body *string
			if cmd.Flags().Changed("title") {
				title = &titleText
			}
			if cmd.Flags().Changed("body") {
				body = &bodyText
			}
			if title == nil && body == nil && len(labels.AddLabels) == 0 && len(labels.RemoveLabels) == 0 {
				return errors.New("provide --title, --body, --add-label or --remove-label")
			}
			target, err := resolveTargetFlag(cmd.Context(), repository, service)
			if err != nil {
				return err
			}
			result, err := service.EditPull(cmd.Context(), app.EditTicketInput{Target: target, Rkey: args[0], Title: title, Body: body, Labels: labels, ExpectedCID: expectedCID})
			if err != nil {
				return err
			}
			return output(cmd, result, func(*app.UpdatedRecordResult) {})
		},
	}
	command.Flags().StringArrayVar(&labels.AddLabels, "add-label", nil, "Exact label name to add (repeatable)")
	command.Flags().StringArrayVar(&labels.RemoveLabels, "remove-label", nil, "Exact label name to remove (repeatable)")
	command.Flags().StringVar(&expectedCID, "expected-cid", "", "Reject changes unless this record CID is current")
	command.Flags().StringVarP(&repository, "repo", "R", "", "Target repository as handle/repo")
	command.Flags().StringVarP(&titleText, "title", "t", "", "New title")
	command.Flags().StringVarP(&bodyText, "body", "b", "", "New body")
	return command
}

func newPRMergeCommand(service *app.Service) *cobra.Command {
	var repository string

	command := &cobra.Command{
		Use:   "merge <record-key>",
		Short: "Merge a pull request",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			target, err := resolveTargetFlag(ctx, repository, service)
			if err != nil {
				return err
			}
			result, err := service.MergePull(ctx, target, args[0])
			if err != nil {
				return err
			}
			return output(cmd, result, func(result *app.MergePullResult) {
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Pull request %s merged\n", result.Rkey)
			})
		},
	}
	command.Flags().StringVarP(&repository, "repo", "R", "", "Target repository as handle/repo")
	return command
}

func newPRStateCommand(service *app.Service, use, status string) *cobra.Command {
	var repository, expectedCID string

	command := &cobra.Command{
		Use:   use + " <record-key>",
		Short: use + " a pull request",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			target, err := resolveTargetFlag(ctx, repository, service)
			if err != nil {
				return err
			}
			result, err := service.SetPullState(ctx, target, args[0], status, expectedCID)
			if err != nil {
				return fmt.Errorf("%s pull request: %w", use, err)
			}
			return output(cmd, result, func(result *app.StateResult) {
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Pull request %s %s\n", result.Rkey, result.State)
			})
		},
	}
	command.Flags().StringVar(&expectedCID, "expected-cid", "", "Reject changes unless this record CID is current")
	command.Flags().StringVarP(&repository, "repo", "R", "", "Target repository as handle/repo")
	return command
}
