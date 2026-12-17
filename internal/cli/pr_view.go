package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

type prViewService interface {
	cwdTargetResolver
	ViewPull(context.Context, app.Target, string, ...app.ViewOptions) (*app.ViewResult, error)
	PullWebURL(context.Context, app.Target, string, ...app.ViewOptions) (string, error)
}

func newPRViewCommand(service prViewService) *cobra.Command {
	var repository, sourceRepository string
	var showComments bool
	var showChecks bool
	var openWeb bool

	command := &cobra.Command{
		Use:   "view [record-key|url|at-uri]",
		Short: "View a pull request",
		Long: `View a pull request by its record key, Tangled web URL, or at:// URI.

Without a record key, tg infers the open pull request for the current Git
branch and checkout repository (or --source-repo for forks). When a URL or
at:// URI is given, tg resolves the repository from it and rejects conflicting
--repo values. Without --repo or a repository-qualified reference, tg uses the
origin remote in the current directory. Pass --web to open the pull request in
your browser instead of printing it. To open an individual comment in your
browser, use "tg browse --comment <record-key | at://...>".`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runPRView(cmd, args, service, prViewFlags{
				repository:       repository,
				sourceRepository: sourceRepository,
				showComments:     showComments,
				showChecks:       showChecks,
				openWeb:          openWeb,
			})
		},
	}
	command.Flags().StringVarP(&repository, "repo", "R", "", "Target repository as handle/repo")
	command.Flags().StringVar(&sourceRepository, "source-repo", "", "Source repository as handle/repo when inferring a fork pull request")
	command.Flags().BoolVarP(&showComments, "comments", "c", false, "Show comments on the pull request")
	command.Flags().BoolVar(&showChecks, "checks", false, "Show CI pipelines for the pull request")
	command.Flags().BoolVarP(&openWeb, "web", "w", false, "Open the pull request in your browser")
	return command
}

type prViewFlags struct {
	repository       string
	sourceRepository string
	showComments     bool
	showChecks       bool
	openWeb          bool
}

func runPRView(cmd *cobra.Command, args []string, service prViewService, flags prViewFlags) error {
	if flags.openWeb {
		if err := rejectWebOutputConflict(cmd); err != nil {
			return err
		}
	}
	ctx := cmd.Context()
	rkey, repoDir, err := optionalPullRecordKey(args)
	if err != nil {
		return err
	}
	source, err := parseOptionalViewSource(rkey, flags.sourceRepository)
	if err != nil {
		return err
	}
	target, resolvedRkey, err := resolveOptionalPullTarget(ctx, flags.repository, rkey, service)
	if err != nil {
		return err
	}
	if flags.openWeb {
		targetURL, urlErr := service.PullWebURL(ctx, target, resolvedRkey, app.ViewOptions{
			RepoDir: repoDir,
			Source:  source,
		})
		if urlErr != nil {
			return urlErr
		}
		return openInBrowser(cmd, targetURL)
	}
	setTemplateMeta(cmd, templateMeta{repo: target.String(), isPull: true, showComments: flags.showComments, showChecks: flags.showChecks})
	fetchComments := flags.showComments ||
		templateUsesField(cmd, slotTicketView, "Ticket", "comments") ||
		templateUsesField(cmd, slotTicketView, "Ticket", "comment_count")
	fetchChecks := flags.showChecks || templateUsesField(cmd, slotTicketView, "Ticket", "pipelines")
	view, err := service.ViewPull(ctx, target, resolvedRkey, app.ViewOptions{
		Comments: fetchComments,
		Checks:   fetchChecks,
		RepoDir:  repoDir,
		Source:   source,
	})
	if err != nil {
		return err
	}
	return outputPaged(cmd, view, func(view *app.ViewResult) {
		out := cmd.OutOrStdout()
		fetcher, _ := service.(avatarFetcher)
		avatars := loadAvatarsForWriter(ctx, fetcher, out, ticketViewAvatarDIDs(view, flags.showComments))
		avatars.transmit(out)
		renderPRView(out, view, avatars, flags.showChecks, flags.showComments)
	})
}

func renderPRView(out io.Writer, view *app.ViewResult, avatars *avatarSet, showChecks, showComments bool) {
	theme := themeFor(out)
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
	fields := []detailField{
		{"Branch", branch},
		{"Round", round},
	}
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
	if len(view.Rounds) > 1 {
		renderPatchRounds(out, view.Rounds)
	}
	if showChecks {
		renderPullChecksSection(out, view.Pipelines)
	}
	if showComments {
		renderTicketCommentsWithAvatars(out, view.Comments, avatars)
	}
}

func optionalPullRecordKey(args []string) (rkey, repoDir string, err error) {
	if len(args) == 1 {
		if strings.TrimSpace(args[0]) == "" {
			return "", "", errors.New("pull request record key must not be empty")
		}
		return args[0], "", nil
	}
	repoDir, err = getwd()
	if err != nil {
		return "", "", err
	}
	return "", repoDir, nil
}

func parseOptionalViewSource(rkey, sourceRepository string) (*app.Target, error) {
	parsedSource, ok, err := parseOptionalTarget(sourceRepository)
	if err != nil || !ok {
		return nil, err
	}
	if rkey != "" {
		return nil, errors.New("--source-repo is only used when omitting the pull request record key")
	}
	return &parsedSource, nil
}

func renderPatchRounds(writer io.Writer, rounds []app.PatchRound) {
	caps := detectTerminalCaps(writer)
	if caps.richLayout() {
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
	if caps.richLayout() {
		renderTerminalTable(writer, header, rows, newTheme(caps))
		return
	}
	renderPlainTable(writer, header, rows)
}

func renderPullChecksSection(writer io.Writer, pipelines []app.Pipeline) {
	caps := detectTerminalCaps(writer)
	if caps.richLayout() {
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
