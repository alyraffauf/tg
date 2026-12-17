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
		Use:   "update [record-key|url|at-uri]",
		Short: "Submit a new round for a pull request",
		Long: `Submit a new immutable patch round for an open pull request.

Accepts a record key, Tangled web URL, or at:// URI. Push the commits first; tg
does not push automatically.

Without a record key, tg infers the open pull request for the current Git
branch and push repository (pass --source-repo to override fork detection).

By default, --head uses the published tip of the source branch and --base
computes the merge base with the pull request's target branch. Override either
with a full 40- or 64-character commit hash or a revision in the current Git
or jj checkout (such as HEAD, HEAD~1, @-, or a jj bookmark).

Use --source-branch to set the branch containing the head commit (default: the
latest round's source branch unless --source-repo is changed). Use --after to
perform a client-side pre-submit snapshot check requiring the latest observed
patch version to match a 0-based decimal index (0 is the first patch,
roundCount - 1 is the latest).`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var rkey string
			if len(args) == 1 {
				if strings.TrimSpace(args[0]) == "" {
					return errors.New("pull request record key must not be empty")
				}
				rkey = args[0]
			}
			return runPRUpdate(cmd, service, opts, rkey)
		},
	}
	command.Flags().StringVarP(&opts.repository, "repo", "R", "", "Target repository as handle/repo")
	command.Flags().StringVar(&opts.sourceRepository, "source-repo", "", "Source repository as handle/repo (default: latest round's source repo)")
	command.Flags().StringVar(&opts.sourceBranch, "source-branch", "", "Branch or jj bookmark containing the head commit (default: latest round's source branch)")
	command.Flags().StringVarP(&opts.head, "head", "H", "", "Head commit hash or local Git/jj revision (default: published tip of the source branch)")
	command.Flags().StringVarP(&opts.base, "base", "B", "", "Base commit hash or local Git/jj revision (default: merge base with target branch)")
	command.Flags().StringVar(&opts.after, "after", "", "Only update if the latest observed patch version matches this 0-based decimal index")
	return command
}

func runPRUpdate(cmd *cobra.Command, service pullUpdateService, opts prUpdateOptions, rkey string) error {
	if err := preflightWriteTemplate(cmd, slotChanged); err != nil {
		return err
	}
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
	target, resolvedRkey, err := resolveOptionalPullTarget(cmd.Context(), opts.repository, rkey, service)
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
		Rkey:         resolvedRkey,
	})
	if err != nil {
		return err
	}
	setTemplateMeta(cmd, templateMeta{repo: target.String(), isPull: true, writeKind: "pull request", writeAction: "updated"})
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
	ViewPull(context.Context, app.Target, string, ...app.ViewOptions) (*app.ViewResult, error)
	EditPull(context.Context, app.EditTicketInput) (*app.UpdatedRecordResult, error)
}

func newPREditCommand(service pullEditService) *cobra.Command {
	var titleText, bodyText, repository, expectedCID string
	var attachments []string
	var labels app.LabelEditInput

	command := &cobra.Command{
		Use:   "edit <record-key|url|at-uri>",
		Short: "Edit a pull request",
		Long: `Edit a pull request's title, body, attachments, or labels. Accepts a record key,
Tangled web URL, or at:// URI. Labels match repository definitions by exact
name, key, or definition AT-URI.

Use --clear-labels to remove all labels, or combine it with --add-label to
replace them.

When none of --title, --body, --attach, --add-label, or --remove-label are
supplied, tg opens your configured editor on the current title and body. Set
--non-interactive or TG_INTERACTIVE=never to disable opening an editor.

Attach local images (maximum 1,000,000 bytes each) or MP4 videos (maximum
5,000,000 bytes each) with repeatable --attach/-a flags. Attached files may be
referenced with ![alt](file) in the Markdown body; unreferenced attachments are
appended to the end of the body. Local Markdown images in --body are also
uploaded automatically.

Non-clear label edits also drop references to deleted definitions and report a
warning.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := preflightWriteTemplate(cmd, slotChanged); err != nil {
				return err
			}
			var title, body *string
			if cmd.Flags().Changed("title") {
				title = &titleText
			}
			if cmd.Flags().Changed("body") {
				body = &bodyText
			}
			if labels.ClearLabels && len(labels.RemoveLabels) > 0 {
				return errors.New("cannot combine --clear-labels with --remove-label")
			}
			if title == nil && body == nil && len(attachments) == 0 && !labels.ClearLabels && len(labels.AddLabels) == 0 && len(labels.RemoveLabels) == 0 {
				return editTicketInEditor(cmd, "pull request", app.TicketKindPull, "tg-pull-request-*.md", repository, args[0], expectedCID, service, service.ViewPull, service.EditPull)
			}
			target, rkey, err := resolveTicketFlag(cmd.Context(), repository, args[0], app.TicketKindPull, service)
			if err != nil {
				return err
			}
			result, err := service.EditPull(cmd.Context(), app.EditTicketInput{
				Target:      target,
				Rkey:        rkey,
				Title:       title,
				Body:        body,
				Attachments: attachments,
				Labels:      labels,
				ExpectedCID: expectedCID,
			})
			if err != nil {
				return err
			}
			setTemplateMeta(cmd, templateMeta{repo: target.String(), isPull: true, writeKind: "pull request", writeAction: "edited"})
			return output(cmd, result, func(*app.UpdatedRecordResult) {})
		},
	}
	command.Flags().StringArrayVarP(&attachments, "attach", "a", nil, "Attach an image or MP4 video file (repeatable)")
	command.Flags().StringArrayVar(&labels.AddLabels, "add-label", nil, "Label name or key to add (repeatable)")
	command.Flags().StringArrayVar(&labels.RemoveLabels, "remove-label", nil, "Label name or key to remove (repeatable)")
	command.Flags().BoolVar(&labels.ClearLabels, "clear-labels", false, "Remove all existing labels before applying --add-label")
	command.Flags().StringVar(&expectedCID, "expected-cid", "", "Reject changes unless this record CID is current")
	command.Flags().StringVarP(&repository, "repo", "R", "", "Target repository as handle/repo")
	command.Flags().StringVarP(&titleText, "title", "t", "", "New title")
	command.Flags().StringVarP(&bodyText, "body", "b", "", "New body")
	return command
}

func newPRStateCommand(service *app.Service, use, status string) *cobra.Command {
	var repository, expectedCID string

	command := &cobra.Command{
		Use:   use + " <record-key|url|at-uri>",
		Short: use + " a pull request",
		Long:  use + " a pull request identified by record key, Tangled web URL, or at:// URI.",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := preflightWriteTemplate(cmd, slotChanged); err != nil {
				return err
			}
			ctx := cmd.Context()
			target, rkey, err := resolveTicketFlag(ctx, repository, args[0], app.TicketKindPull, service)
			if err != nil {
				return err
			}
			result, err := service.SetPullState(ctx, target, rkey, status, expectedCID)
			if err != nil {
				return fmt.Errorf("%s pull request: %w", use, err)
			}
			setTemplateMeta(cmd, templateMeta{repo: target.String(), isPull: true, writeKind: "pull request", writeAction: ticketStateAction(use, status)})
			return outputStatus(cmd, result, func(result *app.StateResult) {
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Pull request %s %s\n", result.Rkey, result.State)
			})
		},
	}
	command.Flags().StringVar(&expectedCID, "expected-cid", "", "Reject changes unless this record CID is current")
	command.Flags().StringVarP(&repository, "repo", "R", "", "Target repository as handle/repo")
	return command
}
