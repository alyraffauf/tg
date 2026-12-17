package cli

import (
	"context"
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

type pullCreateService interface {
	CreatePull(context.Context, app.CreatePullInput) (*app.PRCreateResult, error)
	TargetFromCWD(context.Context) (app.Target, error)
}

type prCreateOptions struct {
	title            string
	bodyText         string
	bodyFile         string
	fill             bool
	attachments      []string
	base             string
	head             string
	labels           []string
	repository       string
	sourceRepository string
	assignees        []string
}

func newPRCreateCommand(service pullCreateService) *cobra.Command {
	var opts prCreateOptions
	searcher, _ := service.(handleSearcher)

	command := &cobra.Command{
		Use:   "create",
		Short: "Create a pull request from the current branch or jj bookmark",
		Long: `Create a pull request from the current Git or jj repository.

In a Git checkout, the current branch is the source branch. In a jj workspace,
tg detects the local bookmark on @ or its ancestors above the target branch
(disambiguating stacked bookmarks by skipping ones that already have open pull
requests). The origin remote and its default branch are the target. For a fork,
set --repo, --source-repo, and --base. Push the source branch or bookmark first;
tg submits published commits without pushing. The base selects the target branch
by name (including jj bookmark@remote syntax). tg uses its published tip; fetch
the target remote first so that commit is available locally.

Use --fill to populate the title and body from the last commit on the source
branch. Explicit --title, --body, or --body-file flags override the filled
values.

Without title, body, or --fill flags, tg opens your configured editor (editor
config, TG_EDITOR, VISUAL, or EDITOR). Write the title on the first line, leave
the second line blank, and write the body below it. Set --non-interactive or
TG_INTERACTIVE=never to disable opening an editor.

Pass --label (repeatable) to apply repository labels by exact name, key, or
definition AT-URI.

Use --assign with a handle, DID, or "me" (repeatable) to assign accounts at
creation time. Only the repository owner and collaborators can set assignees.

Attach local images (maximum 1,000,000 bytes each) or MP4 videos (maximum
5,000,000 bytes each) with repeatable --attach/-a flags. Attached files may be
referenced with ![alt](file) in bodies supplied via --body, --body-file, or
$EDITOR; unreferenced attachments and attachments paired with --fill are
appended to the end of the body.

Local Markdown images are also uploaded automatically (maximum 1,000,000 bytes
each) when the body is supplied via --body, --body-file, or the editor. Image
paths are relative to the body file, or the current directory when using --body
or the editor. Commit messages adopted via --fill are not scanned for local
files, and remote image URLs are left unchanged.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runPRCreate(cmd, service, opts)
		},
	}
	command.Flags().StringVarP(&opts.title, "title", "t", "", "Pull request title")
	command.Flags().StringVarP(&opts.bodyText, "body", "b", "", "Pull request body")
	command.Flags().StringVarP(&opts.bodyFile, "body-file", "F", "", "Read pull request body from file")
	command.MarkFlagsMutuallyExclusive("body", "body-file")
	command.Flags().BoolVar(&opts.fill, "fill", false, "Populate title and body from the last commit")
	command.Flags().StringArrayVarP(&opts.attachments, "attach", "a", nil, "Attach an image or MP4 video file (repeatable)")
	command.Flags().StringVarP(&opts.base, "base", "B", "", "Local or remote-tracking branch/bookmark selecting the target branch (supports bookmark@remote in jj); uses its published tip (required for forks)")
	command.Flags().StringVarP(&opts.head, "head", "H", "", "Source branch or jj bookmark (default: current branch or nearest jj bookmark)")
	command.Flags().StringArrayVar(&opts.labels, "label", nil, "Label name or key to apply (repeatable)")
	command.Flags().StringVarP(&opts.repository, "repo", "R", "", "Target repository as handle/repo")
	command.Flags().StringVar(&opts.sourceRepository, "source-repo", "", "Source repository as handle/repo")
	command.Flags().StringArrayVar(&opts.assignees, "assign", nil, "Assign account by handle, DID, or me (repeatable)")
	_ = command.RegisterFlagCompletionFunc("assign", completeAssigneeFlagWith(searcher))
	return command
}

func runPRCreate(cmd *cobra.Command, service pullCreateService, opts prCreateOptions) error {
	if err := preflightWriteTemplate(cmd, slotCreated); err != nil {
		return err
	}
	ctx := cmd.Context()
	body, titleChanged, bodyChanged, openEditor, err := resolvePRCreateBody(cmd, opts)
	if err != nil {
		return err
	}
	repoDir, err := getwd()
	if err != nil {
		return err
	}
	target, err := resolveTargetFlag(ctx, opts.repository, service)
	if err != nil {
		return err
	}
	var source *app.Target
	if parsedSource, ok, parseErr := parseOptionalTarget(opts.sourceRepository); parseErr != nil {
		return parseErr
	} else if ok {
		source = &parsedSource
	}

	title := opts.title
	var draftPath string
	if openEditor {
		draft, canceled, draftErr := editPRCreateDraft(cmd)
		if canceled || draftErr != nil {
			return draftErr
		}
		title, body, draftPath = draft.Title, draft.Body, draft.Path
	}

	result, createErr := service.CreatePull(ctx, app.CreatePullInput{
		RepoDir:     repoDir,
		ImageDir:    bodyImageDir(opts.bodyFile),
		Attachments: opts.attachments,
		Title:       title,
		TitleSet:    titleChanged,
		Body:        body,
		BodySet:     bodyChanged,
		Fill:        opts.fill,
		Base:        opts.base,
		Head:        opts.head,
		Labels:      opts.labels,
		Target:      target,
		Source:      source,
		Assignees:   opts.assignees,
	})
	setTemplateMeta(cmd, templateMeta{repo: target.String(), isPull: true, writeKind: "pull request", writeAction: "created"})
	return finishPRCreate(cmd, result, draftPath, createErr)
}

func resolvePRCreateBody(cmd *cobra.Command, opts prCreateOptions) (string, bool, bool, bool, error) {
	body, err := commandBody(opts.bodyText, opts.bodyFile)
	if err != nil {
		return "", false, false, false, err
	}
	titleChanged := cmd.Flags().Changed("title")
	bodyChanged := cmd.Flags().Changed("body") || cmd.Flags().Changed("body-file")
	openEditor := !titleChanged && !bodyChanged && !opts.fill
	if !titleChanged && !opts.fill && !openEditor {
		return "", false, false, false, errors.New("provide --title or --fill when --body or --body-file is used")
	}
	if openEditor {
		if err = requireInteractiveEditor(cmd, "provide --title (and optionally --body or --body-file)"); err != nil {
			return "", false, false, false, err
		}
	}
	return body, titleChanged, bodyChanged, openEditor, nil
}

func parseOptionalTarget(repository string) (app.Target, bool, error) {
	if repository == "" {
		return app.Target{}, false, nil
	}
	parsed, err := app.ParseTarget(repository)
	if err != nil {
		return app.Target{}, false, err
	}
	return parsed, true, nil
}

func editPRCreateDraft(cmd *cobra.Command) (titledDraft, bool, error) {
	ui := uiSettingsFromCommand(cmd)
	draft, err := editTitledDraftWithEditor(cmd.Context(), ui.Editor, "pull request", "tg-pull-request-*.md", titledDraftTemplate, cmd.InOrStdin(), editorOutputWriter(cmd), cmd.ErrOrStderr())
	if errors.Is(err, errTitledDraftCanceled) {
		if !isQuiet(cmd) {
			_, _ = fmt.Fprintln(cmd.ErrOrStderr(), "Pull request creation canceled.")
		}
		return titledDraft{}, true, nil
	}
	if err != nil {
		return titledDraft{}, false, err
	}
	return draft, false, nil
}

func finishPRCreate(cmd *cobra.Command, result *app.PRCreateResult, draftPath string, createErr error) error {
	// A failed submission can leave a ticket behind; report it before the error.
	if result != nil {
		if outputErr := output(cmd, result, func(created *app.PRCreateResult) { renderPullCreate(cmd, created) }); outputErr != nil {
			return errors.Join(createErr, outputErr)
		}
	}
	if createErr != nil {
		if draftPath != "" {
			return fmt.Errorf("%w; draft saved to %s", createErr, draftPath)
		}
		return createErr
	}
	if draftPath != "" {
		removeTitledDraft(draftPath, "pull request", commandWarningWriter(cmd))
	}
	return nil
}

func renderPullCreate(cmd *cobra.Command, created *app.PRCreateResult) {
	switch created.PatchStatus {
	case app.PatchRejected:
		_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "Created ticket %s, but its patch was rejected; remove or reuse the ticket before retrying\n", created.URI)
	case app.PatchUnknown:
		_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "Created ticket %s, but its patch may not have been saved; inspect it before retrying\n", created.URI)
	default:
		if !isQuiet(cmd) {
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Created pull request %s (%s -> %s)\n", created.URI, created.Head, created.Base)
		}
	}
}
