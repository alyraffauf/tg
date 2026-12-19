package commands

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/bluesky-social/indigo/atproto/syntax"
	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/cmd/internal/app"
	"github.com/alyraffauf/tg/cmd/internal/backend"
	"github.com/alyraffauf/tg/cmd/internal/termui"
)

func NewRepoCommand(service *app.Service, knot, sshPort, protocol string) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "repo",
		Short: "Work with repositories",
	}
	cmd.AddCommand(
		newRepoViewCommand(service),
		newRepoCloneCommand(service, protocol),
		NewRepoCreateCommand(service.CreateRepo, knot, sshPort, protocol),
		newRepoListCommand(service),
		newRepoSearchCommand(service),
		NewRepoEditCommand(service),
		newRepoSetDefaultCommand(service),
		newRepoSetDefaultBranchCommand(service),
		newRepoDeleteCommand(service),
		NewRepoForkCommand(service),
		newRepoCollaboratorsCommand(service),
		newRepoPermissionsCommand(service),
		newRepoTreeCommand(service),
		newRepoBlobCommand(service),
		newRepoCommitsCommand(service),
		newRepoBranchesCommand(service),
		newRepoArchiveCommand(service),
	)
	return cmd
}

func newRepoCloneCommand(service *app.Service, defaultProtocol string) *cobra.Command {
	return &cobra.Command{
		Use:   "clone <repo | handle/repo | repo-did> [directory]",
		Short: "Clone a repository",
		Long: `Clone a Tangled repository into a local directory.

The destination defaults to the repository name. Pass a directory to choose a
different destination.

When you pass only a repository name, tg uses your account as the owner. This
form requires login.

You can clone a public repository by handle/repo or repository DID without
signing in. For a private repository, sign in with an account that has access.
tg connects directly to the repository's Knot.`,
		Args: cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := termui.PreflightDynamicTemplate(cmd, &backend.RepoCloneResult{}); err != nil {
				return err
			}
			ctx := cmd.Context()
			input := app.CloneRepoInput{Protocol: defaultProtocol}
			if _, err := syntax.ParseDID(args[0]); err == nil {
				input.RepoDID = args[0]
			} else {
				target, err := termui.ResolveCloneTarget(ctx, args[0], service)
				if err != nil {
					return err
				}
				input.Handle = target.Handle
				input.Repo = target.Repo
			}
			if len(args) == 2 {
				input.Destination = args[1]
			}

			result, err := service.CloneRepo(ctx, input)
			if err != nil {
				return fmt.Errorf("clone %q: %w", args[0], err)
			}
			return termui.OutputStatus(cmd, result, func(clone *backend.RepoCloneResult) {
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Cloned %s/%s into %s\n", clone.Handle, clone.Repo, clone.Destination)
				for _, warning := range clone.Warnings {
					_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "warning: %s\n", warning)
				}
			})
		},
	}
}

func newRepoCollaboratorsCommand(service *app.Service) *cobra.Command {
	var repoFlag string
	command := &cobra.Command{
		Use:     "collaborators [handle/repo | repo-did]",
		Aliases: []string{"collaborator", "collab"},
		Short:   "Manage repository collaborators",
		Long: `List, add, or remove collaborator grants on a repository.

Running without a subcommand lists collaborators. Without a repository, tg uses
the origin remote in the current directory.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runRepoCollaboratorsList(cmd, service, repoFlag, args)
		},
	}
	command.PersistentFlags().StringVarP(&repoFlag, "repo", "R", "", "Target repository as handle/repo or repo DID")
	command.AddCommand(
		newRepoCollaboratorsListCommand(service, &repoFlag),
		NewRepoCollaboratorsAddCommand(service, &repoFlag),
		NewRepoCollaboratorsRemoveCommand(service, &repoFlag),
	)
	return command
}

func newRepoCollaboratorsListCommand(service *app.Service, repoFlag *string) *cobra.Command {
	return &cobra.Command{
		Use:     "list [handle/repo | repo-did]",
		Aliases: []string{"ls"},
		Short:   "List repository collaborators",
		Long: `List collaborator grants on a repository.

The repository owner is not included in the list. Without a repository, tg uses
the origin remote in the current directory.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runRepoCollaboratorsList(cmd, service, *repoFlag, args)
		},
	}
}

func NewRepoCollaboratorsAddCommand(service *app.Service, repoFlag *string) *cobra.Command {
	return &cobra.Command{
		Use:   "add <handle|did> [handle/repo | repo-did]",
		Short: "Add a repository collaborator",
		Long: `Grant collaborator access to an account on a repository you own.

The account can be a handle (with or without a leading @) or a DID. Without a
repository, tg uses the origin remote in the current directory.`,
		Args:              cobra.RangeArgs(1, 2),
		ValidArgsFunction: termui.CompleteHandleArgAt(service, 0),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := termui.PreflightDynamicTemplate(cmd, &backend.CollaboratorChangeResult{}); err != nil {
				return err
			}
			ctx := cmd.Context()
			target, err := resolveTargetOrFlag(ctx, cmd, *repoFlag, args[1:], service)
			if err != nil {
				return err
			}
			result, err := service.AddCollaborator(ctx, target, args[0])
			if err != nil {
				return err
			}
			return termui.OutputStatus(cmd, result, func(res *backend.CollaboratorChangeResult) {
				renderCollaboratorChange(cmd.OutOrStdout(), res)
			})
		},
	}
}

func NewRepoCollaboratorsRemoveCommand(service *app.Service, repoFlag *string) *cobra.Command {
	return &cobra.Command{
		Use:     "remove <handle|did> [handle/repo | repo-did]",
		Aliases: []string{"rm"},
		Short:   "Remove a repository collaborator",
		Long: `Revoke collaborator access from an account on a repository you own.

The account can be a handle (with or without a leading @) or a DID. Without a
repository, tg uses the origin remote in the current directory.`,
		Args:              cobra.RangeArgs(1, 2),
		ValidArgsFunction: termui.CompleteHandleArgAt(service, 0),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := termui.PreflightDynamicTemplate(cmd, &backend.CollaboratorChangeResult{}); err != nil {
				return err
			}
			ctx := cmd.Context()
			target, err := resolveTargetOrFlag(ctx, cmd, *repoFlag, args[1:], service)
			if err != nil {
				return err
			}
			result, err := service.RemoveCollaborator(ctx, target, args[0])
			if err != nil {
				return err
			}
			return termui.OutputStatus(cmd, result, func(res *backend.CollaboratorChangeResult) {
				renderCollaboratorChange(cmd.OutOrStdout(), res)
			})
		},
	}
}

func runRepoCollaboratorsList(cmd *cobra.Command, service *app.Service, repoFlag string, args []string) error {
	ctx := cmd.Context()
	target, err := resolveTargetOrFlag(ctx, cmd, repoFlag, args, service)
	if err != nil {
		return err
	}
	result, err := service.ListCollaborators(ctx, target)
	if err != nil {
		return err
	}
	return termui.OutputWithMarkdownPaged(cmd, result, func(w io.Writer, res *backend.CollaboratorListResult) error {
		err := termui.RenderCollaboratorListMarkdown(w, res.Items)
		termui.RenderCommandRecordWarnings(cmd, res.Warnings)
		return err
	}, func(res *backend.CollaboratorListResult) {
		out := cmd.OutOrStdout()
		termui.RenderWithAvatars(ctx, out, service, collaboratorAvatarDIDs(res.Items), func(avatars *termui.AvatarSet) {
			renderCollaboratorListWithAvatars(out, res.Items, avatars)
		})
		termui.RenderCommandRecordWarnings(cmd, res.Warnings)
	})
}

func resolveTargetOrFlag(ctx context.Context, cmd *cobra.Command, repoFlag string, args []string, service *app.Service) (backend.Target, error) {
	repoChanged := cmd.Flags().Changed("repo")
	if repoChanged && len(args) > 0 {
		return backend.Target{}, errors.New("specify the repository with either --repo or a positional argument, not both")
	}
	if repoChanged {
		return backend.ParseTarget(repoFlag)
	}
	return termui.ResolveTarget(ctx, args, service)
}

func renderCollaboratorChange(writer io.Writer, result *backend.CollaboratorChangeResult) {
	subject := termui.SanitizeTerminalText(result.Subject.DID)
	if result.Subject.Handle != "" && result.Subject.Handle != result.Subject.DID {
		subject = fmt.Sprintf("%s (%s)", termui.SanitizeTerminalText(result.Subject.Handle), termui.SanitizeTerminalText(result.Subject.DID))
	}
	repo := termui.SanitizeTerminalText(result.Repo)
	if result.Action == "removed" {
		_, _ = fmt.Fprintf(writer, "Removed collaborator %s from %s\n", subject, repo)
		return
	}
	_, _ = fmt.Fprintf(writer, "Added collaborator %s to %s\n", subject, repo)
}

func collaboratorAvatarDIDs(items []backend.Collaborator) []string {
	dids := make([]string, 0, len(items)*2)
	for _, item := range items {
		if item.Subject.DID != "" {
			dids = append(dids, item.Subject.DID)
		}
		if item.AddedBy.DID != "" {
			dids = append(dids, item.AddedBy.DID)
		}
	}
	return dids
}

func renderCollaboratorListWithAvatars(writer io.Writer, items []backend.Collaborator, avatars *termui.AvatarSet) {
	header := []string{"COLLABORATOR", "ADDED BY", "EFFECTIVE", "VERIFIED"}
	if len(items) == 0 {
		termui.RenderTable(writer, header, nil, "No collaborators found.")
		return
	}
	caps := termui.DetectTerminalCaps(writer)
	if !caps.RichLayout() {
		rows := make([][]string, 0, len(items))
		for _, item := range items {
			verified := ""
			if item.VerifiedAt != "" {
				verified = termui.ShortDate(item.VerifiedAt)
			}
			rows = append(rows, []string{
				item.Subject.Handle,
				item.AddedBy.Handle,
				termui.ShortDate(item.EffectiveSince),
				verified,
			})
		}
		termui.RenderPlainTable(writer, header, rows)
		return
	}

	theme := termui.NewTheme(caps)
	rows := make([][]string, 0, len(items))
	useAvatars := avatars != nil
	for _, item := range items {
		verified := "—"
		if item.VerifiedAt != "" {
			verified = "✓ " + termui.ShortDate(item.VerifiedAt)
		}
		subject := termui.SanitizeTerminalText(termui.AuthorDisplay(item.Subject))
		addedBy := termui.SanitizeTerminalText(termui.AuthorDisplay(item.AddedBy))
		if useAvatars {
			subject = avatars.Prefix(item.Subject.DID, theme.Bold.Render(subject))
			addedBy = avatars.Prefix(item.AddedBy.DID, theme.Title.Render(addedBy))
		}
		rows = append(rows, []string{
			subject,
			addedBy,
			termui.ShortDate(item.EffectiveSince),
			verified,
		})
	}
	opts := termui.RuledTableOptions{}
	if useAvatars {
		opts.PreStyled = []bool{true, true}
	}
	out := termui.FormatRuledTable(header, rows, theme, opts)
	out += theme.RenderSummaryFooter(pluralCount(len(items), "collaborator", "collaborators"))
	_ = termui.WriteStyledWithCaps(writer, caps, out)
}

func NewRepoCreateCommand(createRepo func(context.Context, app.CreateRepoInput) (*backend.RepoCreateResult, error), defaultKnot, defaultSSHPort, defaultProtocol string) *cobra.Command {
	var description, website, knotHost, spindleHost, defaultBranch, pushPath, remote, sshPort, policy string
	var topics []string
	var clone, private bool

	command := &cobra.Command{
		Use:   "create <name>",
		Short: "Create a repository",
		Long: `Create a repository on Tangled.

By default, tg uses ` + backend.DefaultKnot + `. Use --knot to choose a Knot.

Use --private to create a private repository on a Knot that supports private
repositories.

Use --clone to clone the new repository. Use --push=<path> to push an existing
local repository and set its current branch as the default branch.

Run "tg auth login" first.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := termui.PreflightWriteTemplate(cmd, termui.SlotCreated); err != nil {
				return err
			}
			ctx := cmd.Context()
			if cmd.Flags().Changed("website") && strings.TrimSpace(website) == "" {
				return errors.New("website URI must not be empty")
			}
			parsedSSHPort, err := app.ParseRepoCreateSSHPort(sshPort, knotHost, defaultProtocol, clone, pushPath)
			if err != nil {
				return err
			}
			result, err := createRepo(ctx, app.CreateRepoInput{
				ContributionPolicy: policy, KnotHost: knotHost, Spindle: spindleHost, DefaultBranch: defaultBranch, SSHPort: parsedSSHPort, Name: args[0], Description: description, Website: website, Topics: topics,
				Private: private, Clone: clone, CloneProtocol: defaultProtocol, PushPath: pushPath, RemoteName: remote,
			})
			if result != nil {
				if outputErr := termui.Output(cmd, result, func(repo *backend.RepoCreateResult) { renderRepoCreate(cmd, repo) }); outputErr != nil {
					return errors.Join(err, outputErr)
				}
			}
			return err
		},
	}
	command.Flags().StringVar(&policy, "contribution-policy", "", "Who may contribute: anyone, members or collaborators (default: knot policy)")
	command.Flags().StringVar(&description, "description", "", "Repository description")
	command.Flags().StringVar(&website, "website", "", "Repository website URL")
	command.Flags().StringArrayVar(&topics, "topic", nil, "Repository topic (repeatable)")
	command.Flags().StringVar(&knotHost, "knot", defaultKnot, "Knot host")
	command.Flags().StringVar(&spindleHost, "spindle", "", "Spindle hostname or DID for CI")
	command.Flags().StringVar(&defaultBranch, "default-branch", "", "Default branch name for the new repository")
	command.Flags().BoolVar(&private, "private", false, "Create a private repository")
	command.Flags().StringVar(&sshPort, "ssh-port", defaultSSHPort, "SSH port for an explicitly selected Knot")
	command.Flags().BoolVar(&clone, "clone", false, "Clone the new repository")
	command.Flags().StringVar(&pushPath, "push", "", "Push the repository at this path, such as .")
	command.Flags().StringVar(&remote, "remote", "origin", "Remote name to use with --push")
	return command
}

func renderRepoCreate(cmd *cobra.Command, repo *backend.RepoCreateResult) {
	if !repo.Declared && repo.RepoDID != "" {
		if repo.Private {
			_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "Could not confirm setup for private repository %s/%s. Check repository DID %s before retrying.\n", repo.Handle, repo.Name, repo.RepoDID)
		} else {
			_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "Repository %s has no confirmed owner declaration; inspect it before retrying\n", repo.RepoDID)
		}
		return
	}
	if termui.IsQuiet(cmd) {
		return
	}
	if repo.Private {
		_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Created private repository %s/%s\n", repo.Handle, repo.Name)
	} else {
		_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Created repository %s/%s\n", repo.Handle, repo.Name)
	}
	if repo.Cloned {
		_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Cloned into %s\n", repo.Name)
	}
	if repo.Pushed {
		_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Pushed to %s\n", repo.Name)
	}
	if repo.DefaultBranch != "" {
		_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "Set default branch to %s\n", repo.DefaultBranch)
	}
}

func newRepoDeleteCommand(service *app.Service) *cobra.Command {
	var confirm bool

	command := &cobra.Command{
		Use:   "delete [handle/repo]",
		Short: "Delete a repository",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := termui.PreflightWriteTemplate(cmd, termui.SlotDeleted); err != nil {
				return err
			}
			if !confirm {
				return errors.New("pass --yes to confirm deletion")
			}
			ctx := cmd.Context()
			target, err := termui.ResolveTarget(ctx, args, service)
			if err != nil {
				return err
			}
			result, err := service.DeleteRepo(ctx, target)
			if err != nil {
				return err
			}
			termui.SetTemplateMeta(cmd, termui.TemplateMeta{Repo: target.String(), WriteKind: "repository", WriteAction: "deleted"})
			return termui.OutputStatus(cmd, result, func(result *backend.RepoDeleteResult) {
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Deleted repository %s\n", result.URI)
			})
		},
	}
	command.Flags().BoolVar(&confirm, "yes", false, "Confirm permanent repository deletion")
	return command
}

type repoEditService interface {
	termui.CwdTargetResolver
	EditRepo(context.Context, backend.Target, app.EditRepoInput) (*backend.RepoEditResult, error)
}

type repoEditFlags struct {
	description  string
	website      string
	spindle      string
	policy       string
	visibility   string
	topics       []string
	addTopics    []string
	removeTopics []string
	addLabels    []string
	removeLabels []string
	noTopics     bool
}

func (f *repoEditFlags) bind(command *cobra.Command) {
	command.Flags().StringVar(&f.policy, "contribution-policy", "", "Who may contribute: anyone, members or collaborators")
	command.Flags().StringVarP(&f.description, "description", "d", "", "Repository description")
	command.Flags().StringVar(&f.website, "website", "", "Repository website")
	command.Flags().StringVar(&f.spindle, "spindle", "", "Spindle host for CI pipelines")
	command.Flags().StringVar(&f.visibility, "visibility", "", "Repository visibility: public (permanent; sets contribution policy to anyone unless --contribution-policy is set)")
	command.Flags().StringArrayVar(&f.topics, "topic", nil, "Replace all repository topics (repeatable)")
	command.Flags().BoolVar(&f.noTopics, "no-topics", false, "Remove all repository topics")
	command.Flags().StringArrayVar(&f.addTopics, "add-topic", nil, "Repository topic to add (repeatable)")
	command.Flags().StringArrayVar(&f.removeTopics, "remove-topic", nil, "Repository topic to remove (repeatable)")
	command.Flags().StringSliceVar(&f.addLabels, "add-label", nil, "Repository topic to add (alias for --add-topic)")
	command.Flags().StringSliceVar(&f.removeLabels, "remove-label", nil, "Repository topic to remove (alias for --remove-topic)")

	for _, other := range []string{"add-topic", "remove-topic", "add-label", "remove-label"} {
		command.MarkFlagsMutuallyExclusive("topic", other)
	}
}

func (f *repoEditFlags) buildInput(cmd *cobra.Command) (app.EditRepoInput, bool, error) {
	topicChanged := cmd.Flags().Changed("topic")
	combinedAdd := append(append([]string(nil), f.addTopics...), f.addLabels...)
	combinedRemove := append(append([]string(nil), f.removeTopics...), f.removeLabels...)
	if f.noTopics && (topicChanged || len(combinedAdd) > 0 || len(combinedRemove) > 0) {
		return app.EditRepoInput{}, false, errors.New("cannot combine --no-topics with --topic, --add-topic, --remove-topic, --add-label, or --remove-label")
	}
	in := app.EditRepoInput{AddLabels: combinedAdd, RemoveLabels: combinedRemove}
	hasUpdate := topicChanged || f.noTopics || len(combinedAdd) > 0 || len(combinedRemove) > 0

	if cmd.Flags().Changed("contribution-policy") {
		in.ContributionPolicy = &f.policy
		hasUpdate = true
	}
	if cmd.Flags().Changed("description") {
		in.Description = &f.description
		hasUpdate = true
	}
	if cmd.Flags().Changed("website") {
		in.Website = &f.website
		hasUpdate = true
	}
	if cmd.Flags().Changed("spindle") {
		in.Spindle = &f.spindle
		hasUpdate = true
	}
	if cmd.Flags().Changed("visibility") {
		in.Visibility = &f.visibility
		hasUpdate = true
	}
	switch {
	case f.noTopics:
		empty := []string{}
		in.Topics = &empty
	case topicChanged:
		replaced := append([]string(nil), f.topics...)
		in.Topics = &replaced
	}
	return in, hasUpdate, nil
}

func NewRepoEditCommand(service repoEditService) *cobra.Command {
	var flags repoEditFlags

	command := &cobra.Command{
		Use:   "edit [handle/repo]",
		Short: "Edit a repository",
		Long: `Edit metadata, visibility, or topics on a repository you own.

Use --topic (repeatable) to replace all topics, --no-topics to remove all
topics, or --add-topic/--remove-topic (--add-label/--remove-label) to update
topics incrementally.

Publishing a private repository is permanent. By default, publishing lets anyone
contribute. Set --contribution-policy to choose a different policy.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := termui.PreflightWriteTemplate(cmd, termui.SlotChanged); err != nil {
				return err
			}
			in, hasUpdate, err := flags.buildInput(cmd)
			if err != nil {
				return err
			}
			if !hasUpdate {
				return errors.New("provide a repository field to update")
			}
			ctx := cmd.Context()
			var target backend.Target
			if len(args) == 1 {
				target, err = backend.ParseTarget(args[0])
			} else {
				target, err = service.TargetFromCWD(ctx)
			}
			if err != nil {
				return err
			}
			result, err := service.EditRepo(ctx, target, in)
			if err != nil {
				return err
			}
			termui.SetTemplateMeta(cmd, termui.TemplateMeta{Repo: target.String(), WriteKind: "repository", WriteAction: "edited"})
			return termui.OutputStatus(cmd, result, func(result *backend.RepoEditResult) {
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Updated repository %s\n", result.URI)
			})
		},
	}
	flags.bind(command)
	return command
}

type repoForkService interface {
	ForkRepoWithOptions(ctx context.Context, in app.ForkRepoInput) (*backend.RepoForkResult, error)
}

func NewRepoForkCommand(service repoForkService) *cobra.Command {
	var knotHost string
	var private bool
	command := &cobra.Command{
		Use:   "fork <handle/repo> [name]",
		Short: "Fork a repository",
		Args:  cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := termui.PreflightWriteTemplate(cmd, termui.SlotCreated); err != nil {
				return err
			}
			ctx := cmd.Context()
			source, err := backend.ParseTarget(args[0])
			if err != nil {
				return err
			}
			name := source.Repo
			if len(args) == 2 {
				name = args[1]
			}
			result, err := service.ForkRepoWithOptions(ctx, app.ForkRepoInput{
				Source: source, Name: name, KnotHost: knotHost, Private: private,
			})
			// A failed fork can leave a repository behind; report it before the error.
			if result != nil {
				if outputErr := termui.Output(cmd, result, func(fork *backend.RepoForkResult) { renderRepoFork(cmd, source, fork) }); outputErr != nil {
					return errors.Join(err, outputErr)
				}
			}
			return err
		},
	}
	command.Flags().StringVar(&knotHost, "knot", "", "Knot host (default: source repository's Knot)")
	command.Flags().BoolVar(&private, "private", false, "Make the fork private. Forks of private repositories are always private.")
	return command
}

func renderRepoFork(cmd *cobra.Command, source backend.Target, fork *backend.RepoForkResult) {
	if !fork.Declared && fork.RepoDID != "" {
		if fork.Private {
			_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "Could not confirm setup for private repository %s/%s. Check repository DID %s before retrying.\n", fork.Handle, fork.Name, fork.RepoDID)
		} else {
			_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "Repository %s has no confirmed owner declaration; inspect it before retrying\n", fork.RepoDID)
		}
		return
	}
	if termui.IsQuiet(cmd) {
		return
	}
	if fork.Private {
		_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Forked %s as private repository %s/%s\n", source, fork.Handle, fork.Name)
	} else {
		_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Forked %s as %s/%s\n", source, fork.Handle, fork.Name)
	}
	if fork.ImportStatus != "" {
		_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Import: %s\n", fork.ImportStatus)
	}
}

func newRepoListCommand(service *app.Service) *cobra.Command {
	return &cobra.Command{
		Use:   "list [handle]",
		Short: "List an account's repositories",
		Long: `List repositories owned by a Tangled account.

Without a handle, tg lists repositories owned by your account.`,
		Args:              cobra.MaximumNArgs(1),
		ValidArgsFunction: termui.CompleteHandleArgAt(service, 0),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			handle, err := termui.ResolveHandleOrSelf(ctx, args, service)
			if err != nil {
				return err
			}
			result, err := service.ListRepos(ctx, handle)
			if err != nil {
				return err
			}
			return termui.OutputWithMarkdownPaged(cmd, result, func(w io.Writer, result *backend.RepoListResult) error {
				err := termui.RenderRepoListMarkdown(w, result.Items, false)
				termui.RenderCommandRecordWarnings(cmd, result.Warnings)
				return err
			}, func(result *backend.RepoListResult) {
				renderRepoList(cmd.OutOrStdout(), result.Items)
				termui.RenderCommandRecordWarnings(cmd, result.Warnings)
			})
		},
	}
}

func renderRepoList(writer io.Writer, items []backend.RepoItem) {
	renderRepoTable(writer, items, false)
}

func repoDisplayName(repo *backend.RepoItem) string {
	name := termui.SanitizeTerminalText(repo.Name)
	owner := termui.SanitizeTerminalText(repo.Author)
	if owner == "" || name == "" || strings.HasPrefix(name, owner+"/") {
		return name
	}
	return owner + "/" + name
}

func renderRepoTable(writer io.Writer, items []backend.RepoItem, includeStars bool) {
	header := []string{"NAME", "DESCRIPTION", "KNOT", "CREATED"}
	if includeStars {
		header[3] = "STARS"
	}
	if len(items) == 0 {
		termui.RenderTable(writer, header, nil, "No repositories found.")
		return
	}
	caps := termui.DetectTerminalCaps(writer)
	if !caps.RichLayout() {
		rows := repoRows(items, includeStars)
		if includeStars {
			for i, repo := range items {
				rows[i][0] = repo.Author + "/" + repo.Name
			}
		}
		termui.RenderPlainTable(writer, header, rows, 0, 2, 1, 3)
		return
	}

	theme := termui.NewTheme(caps)
	rows := make([][]string, 0, len(items))
	for _, repo := range items {
		name := theme.Heading.Render(repoDisplayName(&repo))
		if repo.Private {
			name += "  " + theme.RenderPill("private", theme.DraftColor)
		}
		last := termui.ShortDate(repo.CreatedAt)
		if includeStars {
			if repo.Stars > 0 {
				last = theme.CommitHash.Render("★ " + strconv.FormatInt(repo.Stars, 10))
			} else {
				last = theme.Subtle.Render("☆ 0")
			}
		}
		rows = append(rows, []string{
			name,
			termui.SanitizeTerminalText(repo.Description),
			termui.SanitizeTerminalText(repo.Knot),
			last,
		})
	}

	out := termui.FormatRuledTable(header, rows, theme, termui.RuledTableOptions{
		RightAlign:  []bool{false, false, false, includeStars},
		FlexColumns: []int{1, 0, 2},
		PreStyled:   []bool{true, false, false, includeStars},
	})
	out += theme.RenderSummaryFooter(pluralCount(len(items), "repository", "repositories"))
	_ = termui.WriteStyledWithCaps(writer, caps, out)
}

func repoRows(items []backend.RepoItem, includeStars bool) [][]string {
	rows := make([][]string, 0, len(items))
	for _, repo := range items {
		name := repo.Name
		if repo.Private {
			name += " [private]"
		}
		row := []string{name, repo.Description, repo.Knot}
		if includeStars {
			row = append(row, strconv.FormatInt(repo.Stars, 10))
		} else {
			row = append(row, termui.ShortDate(repo.CreatedAt))
		}
		rows = append(rows, row)
	}
	return rows
}

func newRepoPermissionsCommand(service *app.Service) *cobra.Command {
	return &cobra.Command{
		Use:   "permissions [handle/repo | repo-did]",
		Short: "Check your permissions on a repository",
		Long: `Inspect your advisory role and permissions (owner, collaborator, reader, or
anonymous) on a repository.

Without a repository, tg uses the origin remote in the current directory.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			target, err := termui.ResolveTarget(ctx, args, service)
			if err != nil {
				return err
			}
			result, err := service.RepoPermissions(ctx, target)
			if err != nil {
				return err
			}
			return termui.OutputPaged(cmd, result, func(perms *backend.RepoPermissionsResult) {
				renderRepoPermissions(cmd.OutOrStdout(), perms)
			})
		},
	}
}

func renderRepoPermissions(writer io.Writer, perms *backend.RepoPermissionsResult) {
	plainFields := []termui.DetailField{
		{Label: "Repo DID", Value: perms.RepoDID},
	}
	if perms.Viewer != "" {
		plainFields = append(plainFields, termui.DetailField{Label: "Viewer", Value: perms.Viewer})
	}
	plainFields = append(plainFields,
		termui.DetailField{Label: "Role", Value: perms.Role},
		termui.DetailField{Label: "Can Push", Value: strconv.FormatBool(perms.CanPush)},
		termui.DetailField{Label: "Can Contribute", Value: termui.FormatOptionalBool(perms.CanContribute)},
	)
	if perms.ContributionPolicy != "" {
		plainFields = append(plainFields, termui.DetailField{Label: "Policy", Value: perms.ContributionPolicy})
	}

	theme := termui.ThemeFor(writer)
	fields := []termui.DetailField{
		{Label: "Repo DID", Value: theme.Muted.Render(termui.SanitizeTerminalText(perms.RepoDID))},
		{Label: "Can Push", Value: renderPermissionBool(theme, &perms.CanPush)},
		{Label: "Can Contribute", Value: renderPermissionBool(theme, perms.CanContribute)},
	}
	if perms.ContributionPolicy != "" {
		fields = append(fields, termui.DetailField{Label: "Policy", Value: termui.SanitizeTerminalText(perms.ContributionPolicy)})
	}
	var meta []string
	if perms.Viewer != "" {
		meta = append(meta, termui.SanitizeTerminalText(perms.Viewer))
	}
	termui.RenderDetailDocument(writer, termui.DetailDocument{
		Title:       "Repository Permissions",
		State:       perms.Role,
		Meta:        meta,
		Fields:      fields,
		PlainFields: plainFields,
	})
}

func renderPermissionBool(theme termui.UITheme, value *bool) string {
	if value == nil {
		return theme.Muted.Render("unknown")
	}
	if *value {
		return theme.Active.Render("✓ yes")
	}
	return theme.Muted.Render("✗ no")
}

func newRepoSearchCommand(service *app.Service) *cobra.Command {
	var limit int64
	command := &cobra.Command{
		Use:   "search <query>",
		Short: "Search repositories",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			result, err := service.SearchRepos(cmd.Context(), args[0], limit)
			if err != nil {
				return err
			}
			return termui.OutputWithMarkdownPaged(cmd, result, func(w io.Writer, result *backend.RepoListResult) error {
				err := termui.RenderRepoListMarkdown(w, result.Items, true)
				termui.RenderCommandRecordWarnings(cmd, result.Warnings)
				return err
			}, func(result *backend.RepoListResult) {
				renderRepoTable(cmd.OutOrStdout(), result.Items, true)
				termui.RenderCommandRecordWarnings(cmd, result.Warnings)
			})
		},
	}
	command.Flags().Int64VarP(&limit, "limit", "n", 50, "Maximum number of results")
	return command
}

type defaultRemoteService interface {
	InspectDefaultRemote(context.Context) (*backend.RepoDefaultRemoteResult, error)
	SetDefaultRemote(context.Context, string) (*backend.RepoDefaultRemoteResult, error)
	UnsetDefaultRemote(context.Context) (*backend.RepoDefaultRemoteResult, error)
}

func newRepoSetDefaultCommand(service *app.Service) *cobra.Command {
	var svc defaultRemoteService
	if service != nil {
		svc = service
	}
	return NewRepoSetDefaultCommandWith(svc)
}

func NewRepoSetDefaultCommandWith(service defaultRemoteService) *cobra.Command {
	var unset bool

	command := &cobra.Command{
		Use:   "set-default [remote]",
		Short: "Choose which Git remote to use in this checkout",
		Long: `Persist, inspect, or unset the preferred Git remote used to detect the
Tangled repository in the current checkout.

The selection is stored in local Git config (.git/config, shared across linked
worktrees) as remote.<name>.tangled-resolved, matching the official tangled CLI.
Without arguments, tg shows the active preference and candidate Tangled remotes
in this checkout.`,
		Args: cobra.MaximumNArgs(1),
		ValidArgsFunction: func(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
			if unset {
				return nil, cobra.ShellCompDirectiveNoFileComp
			}
			return completeDefaultRemoteArg(cmd.Context(), service, args, toComplete)
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := termui.PreflightDynamicTemplate(cmd, &backend.RepoDefaultRemoteResult{}); err != nil {
				return err
			}
			if unset && len(args) > 0 {
				return errors.New("cannot specify both a remote name and --unset")
			}
			ctx := cmd.Context()
			var (
				result *backend.RepoDefaultRemoteResult
				err    error
			)
			switch {
			case unset:
				result, err = service.UnsetDefaultRemote(ctx)
			case len(args) == 1:
				result, err = service.SetDefaultRemote(ctx, args[0])
			default:
				result, err = service.InspectDefaultRemote(ctx)
			}
			if err != nil {
				return err
			}
			if unset || len(args) == 1 {
				return termui.OutputStatus(cmd, result, func(res *backend.RepoDefaultRemoteResult) {
					renderRepoDefaultRemote(cmd.OutOrStdout(), res)
				})
			}
			return termui.Output(cmd, result, func(res *backend.RepoDefaultRemoteResult) {
				renderRepoDefaultRemote(cmd.OutOrStdout(), res)
			})
		},
	}
	command.Flags().BoolVar(&unset, "unset", false, "Unset the persisted preferred Git remote")
	return command
}

func completeDefaultRemoteArg(ctx context.Context, service defaultRemoteService, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	if service == nil || len(args) > 0 {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	result, err := service.InspectDefaultRemote(ctx)
	if err != nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	completions := make([]string, 0, len(result.Candidates))
	for _, candidate := range result.Candidates {
		if toComplete != "" && !strings.HasPrefix(candidate.Remote, toComplete) {
			continue
		}
		if candidate.Target != "" {
			completions = append(completions, candidate.Remote+"\t"+candidate.Target)
			continue
		}
		completions = append(completions, candidate.Remote)
	}
	return completions, cobra.ShellCompDirectiveNoFileComp
}

func renderRepoDefaultRemote(writer io.Writer, result *backend.RepoDefaultRemoteResult) {
	switch result.Action {
	case app.DefaultRemoteActionSet:
		remote := termui.SanitizeTerminalText(result.Remote)
		target := termui.SanitizeTerminalText(result.Target)
		if target != "" {
			_, _ = fmt.Fprintf(writer, "Set preferred Git remote to %s (%s)\n", remote, target)
			return
		}
		_, _ = fmt.Fprintf(writer, "Set preferred Git remote to %s\n", remote)
	case app.DefaultRemoteActionUnset:
		switch len(result.Cleared) {
		case 0:
			_, _ = fmt.Fprintln(writer, "No preferred Git remote was set.")
		case 1:
			_, _ = fmt.Fprintf(writer, "Unset preferred Git remote %s\n", termui.SanitizeTerminalText(result.Cleared[0]))
		default:
			sanitized := make([]string, len(result.Cleared))
			for i, name := range result.Cleared {
				sanitized[i] = termui.SanitizeTerminalText(name)
			}
			_, _ = fmt.Fprintf(writer, "Unset preferred Git remotes: %s\n", strings.Join(sanitized, ", "))
		}
	default:
		header := []string{"REMOTE", "DEFAULT", "REPOSITORY", "HOST"}
		rows := make([][]string, 0, len(result.Candidates))
		for _, candidate := range result.Candidates {
			preferred := ""
			if candidate.Preferred {
				preferred = "✓"
			}
			rows = append(rows, []string{
				termui.SanitizeTerminalText(candidate.Remote),
				preferred,
				termui.SanitizeTerminalText(candidate.Target),
				termui.SanitizeTerminalText(candidate.Host),
			})
		}
		termui.RenderTableWithPlainOrder(writer, header, rows, "No Git remotes point to a Tangled repository.", 1, 0, 2, 3)
	}
}

func newRepoSetDefaultBranchCommand(service *app.Service) *cobra.Command {
	return &cobra.Command{
		Use:   "set-default-branch <branch> [handle/repo]",
		Short: "Set a repository's default branch",
		Args:  cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := termui.PreflightWriteTemplate(cmd, termui.SlotChanged); err != nil {
				return err
			}
			ctx := cmd.Context()
			branch := args[0]
			target, err := termui.ResolveTarget(ctx, args[1:], service)
			if err != nil {
				return err
			}
			result, err := service.SetRepoDefaultBranch(ctx, target, branch)
			if err != nil {
				return err
			}
			termui.SetTemplateMeta(cmd, termui.TemplateMeta{Repo: target.String(), WriteKind: "repository", WriteAction: "updated"})
			return termui.OutputStatus(cmd, result, func(result *backend.RepoDefaultBranchResult) {
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Set default branch for %s to %s\n", result.URI, result.Branch)
			})
		},
	}
}

type repoViewService interface {
	RepoWebURL(handle, name string) string
	ViewRepo(context.Context, backend.Target) (*backend.RepoItem, error)
	PipelineStatus(context.Context, backend.Target, ...backend.PipelineStatusOptions) (*backend.PipelineStatusResult, error)
	RepoReadme(context.Context, backend.Target) (string, error)
	RepoReadmeImage(context.Context, string, string) ([]byte, error)
	ResolveRepoWebURL(context.Context, backend.Target) (string, error)
}

func newRepoViewCommand(service repoViewService) *cobra.Command {
	var openWeb bool

	command := &cobra.Command{
		Use:   "view <handle/repo | repo-did>",
		Short: "View a repository",
		Long:  `View a repository and its latest pipeline status, when available. Pass --web to open the repository in your browser instead of printing it.`,
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if openWeb {
				if err := rejectWebOutputConflict(cmd); err != nil {
					return err
				}
			}
			ctx := cmd.Context()
			target, err := backend.ParseTarget(args[0])
			if err != nil {
				return err
			}
			if openWeb {
				targetURL, urlErr := service.ResolveRepoWebURL(ctx, target)
				if urlErr != nil {
					return urlErr
				}
				return openInBrowser(cmd, targetURL)
			}
			item, err := service.ViewRepo(ctx, target)
			if err != nil {
				return err
			}
			if status, statusErr := service.PipelineStatus(ctx, target); statusErr == nil {
				item.Pipeline = status.Pipeline
			} else {
				termui.RenderCommandWarning(cmd, fmt.Sprintf("pipeline status unavailable: %v", statusErr))
			}
			meta := termui.TemplateMeta{Repo: target.String()}
			if termui.TemplateUsesField(cmd, termui.SlotRepoView, "Repo", "readme") {
				meta.Readme = loadRepoReadme(ctx, service, target, cmd.ErrOrStderr())
			}
			termui.SetTemplateMeta(cmd, meta)
			return termui.OutputWithMarkdownPaged(cmd, item, func(w io.Writer, item *backend.RepoItem) error {
				readme := loadRepoReadme(ctx, service, target, termui.CommandWarningWriter(cmd))
				return termui.RenderRepoViewMarkdown(w, item, readme)
			}, func(item *backend.RepoItem) {
				readme := loadRepoReadme(ctx, service, target, termui.CommandWarningWriter(cmd))
				imageCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
				defer cancel()
				renderRepoViewDetail(cmd.OutOrStdout(), item, readme, repoViewURL(service, item), func(path string) ([]byte, error) {
					return service.RepoReadmeImage(imageCtx, item.RepoDid, path)
				})
			})
		},
	}
	command.Flags().BoolVarP(&openWeb, "web", "w", false, "Open the repository in your browser")
	return command
}

func loadRepoReadme(ctx context.Context, service repoViewService, target backend.Target, errOut io.Writer) string {
	readme, err := service.RepoReadme(ctx, target)
	if err != nil {
		termui.RenderWarning(errOut, fmt.Sprintf("readme unavailable: %v", err))
	}
	return readme
}

// ViewRepo has already resolved the owner, even for a bare repository DID.
func repoViewURL(service repoViewService, item *backend.RepoItem) string {
	name := strings.TrimPrefix(item.Name, item.Author+"/")
	if item.Author == "" || name == "" {
		return ""
	}
	return service.RepoWebURL(item.Author, name)
}

func renderRepoViewDetail(out io.Writer, item *backend.RepoItem, readme, webURL string, loadImage termui.ImageLoader) {
	theme := termui.ThemeFor(out)
	plainFields := []termui.DetailField{
		{Label: "Name", Value: item.Name},
		{Label: "Description", Value: item.Description},
		{Label: "URI", Value: item.URI},
		{Label: "Knot", Value: item.Knot},
		{Label: "Created", Value: termui.LocalTimestamp(item.CreatedAt)},
	}
	location := termui.DetailField{Label: "URI", Value: termui.SanitizeTerminalText(item.URI)}
	if webURL != "" {
		location = termui.DetailField{Label: "URL", Value: termui.RenderHyperlink(theme, webURL)}
	}
	fields := []termui.DetailField{
		{Label: "Knot", Value: item.Knot},
		location,
		{Label: "Created", Value: termui.LocalTimestamp(item.CreatedAt)},
	}
	if item.Private {
		plainFields = append(plainFields, termui.DetailField{Label: "Visibility", Value: "private"})
		fields = append(fields, termui.DetailField{Label: "Visibility", Value: "private"})
	}
	if item.Website != "" {
		website := termui.RenderHyperlink(theme, termui.SanitizeTerminalText(item.Website))
		plainFields = append(plainFields, termui.DetailField{Label: "Website", Value: website})
		fields = append(fields, termui.DetailField{Label: "Website", Value: website})
	}
	if item.Spindle != "" {
		plainFields = append(plainFields, termui.DetailField{Label: "Spindle", Value: item.Spindle})
		fields = append(fields, termui.DetailField{Label: "Spindle", Value: item.Spindle})
	}
	if item.ContributionPolicy != "" {
		plainFields = append(plainFields, termui.DetailField{Label: "Contributions", Value: item.ContributionPolicy})
		fields = append(fields, termui.DetailField{Label: "Contributions", Value: item.ContributionPolicy})
	}
	if len(item.Topics) > 0 {
		topics := strings.Join(item.Topics, ", ")
		plainFields = append(plainFields, termui.DetailField{Label: "Topics", Value: topics})
		fields = append(fields, termui.DetailField{Label: "Topics", Value: topics})
	}
	if source := termui.FormatRepoSource(item.Source); source != "" {
		styledSource := termui.SanitizeTerminalText(source)
		if termui.LinkableURL(styledSource) {
			styledSource = termui.RenderHyperlink(theme, styledSource)
		}
		plainFields = append(plainFields, termui.DetailField{Label: "Source", Value: styledSource})
		fields = append(fields, termui.DetailField{Label: "Source", Value: styledSource})
	}
	if labels := termui.LabelNames(item.Labels); labels != "" {
		plainFields = append(plainFields, termui.DetailField{Label: "Labels", Value: labels})
	}
	if item.RepoDid != "" {
		plainFields = append(plainFields, termui.DetailField{Label: "Repo DID", Value: item.RepoDid})
		fields = append(fields, termui.DetailField{Label: "Repo DID", Value: item.RepoDid})
	}
	if item.Pipeline != nil {
		summary := pipelineStatusSummary(out, item.Pipeline.Workflows)
		plainFields = append(plainFields, termui.DetailField{Label: "Pipeline", Value: summary})
		fields = append(fields, termui.DetailField{Label: "Pipeline", Value: summary})
	}
	termui.RenderDetailDocument(out, termui.DetailDocument{
		Title:       repoDisplayName(item),
		Subtitle:    item.Description,
		Fields:      fields,
		Labels:      item.Labels,
		Body:        readme,
		LoadImage:   loadImage,
		PlainFields: plainFields,
	})
}

func NewArtifactCommand(service *app.Service) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "artifact",
		Short: "Manage release artifacts",
		Long: `List, upload, and delete release artifacts attached to repository tags.

An artifact is a file attached to a git tag's commit. The repository's knot
stores both the blob and its org.tangled.repo.artifact record.`,
	}
	cmd.AddCommand(
		newArtifactListCommand(service),
		newArtifactUploadCommand(service),
		newArtifactDeleteCommand(service),
	)
	return cmd
}

type artifactDeleteService interface {
	DeleteArtifact(context.Context, backend.Target, app.ArtifactDeleteOptions) (*backend.ArtifactDeleteResult, error)
	TargetFromCWD(context.Context) (backend.Target, error)
}

func newArtifactDeleteCommand(service artifactDeleteService) *cobra.Command {
	var tag string
	var repository string

	command := &cobra.Command{
		Use:     "delete <artifact>",
		Aliases: []string{"rm"},
		Short:   "Delete a release artifact",
		Long: `Delete a release artifact by its record key, AT URI, or filename on a tag.

Without --tag, <artifact> is the artifact's record key (from "tg artifact list")
or its full at:// URI. With --tag, <artifact> is the artifact's name on that tag.`,
		Example: `  tg artifact delete --tag v1.2.0 tg-linux.tar.gz
  tg artifact delete 3mzcmrxt3wqeh
  tg artifact delete at://did:plc:example/org.tangled.repo.artifact/3mzcmrxt3wqeh`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			var target backend.Target
			var err error
			switch {
			case repository != "":
				target, err = termui.ResolveTargetFlag(ctx, repository, service)
			case strings.TrimSpace(tag) == "" && strings.HasPrefix(strings.TrimSpace(args[0]), "at://"):
				target = backend.Target{}
			default:
				target, err = service.TargetFromCWD(ctx)
			}
			if err != nil {
				return err
			}
			result, err := service.DeleteArtifact(ctx, target, app.ArtifactDeleteOptions{
				Artifact: args[0],
				Tag:      tag,
			})
			if err != nil {
				return err
			}
			return termui.Output(cmd, result, func(result *backend.ArtifactDeleteResult) {
				if result.Name != "" && result.Tag != "" {
					_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Deleted artifact %s from %s (%s)\n", result.Name, result.Tag, result.Rkey)
					return
				}
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Deleted artifact %s\n", result.Rkey)
			})
		},
	}

	command.Flags().StringVar(&tag, "tag", "", "Look up the artifact by name on this tag")
	command.Flags().StringVarP(&repository, "repo", "R", "", "Target repository as handle/repo or repo DID")
	return command
}

type artifactListService interface {
	ListArtifacts(context.Context, backend.Target, app.ArtifactListOptions) (*backend.ArtifactListResult, error)
	TargetFromCWD(context.Context) (backend.Target, error)
}

func newArtifactListCommand(service artifactListService) *cobra.Command {
	var tag string
	var limit int64
	var order string
	var repository string

	command := &cobra.Command{
		Use:     "list [handle/repo | repo-did]",
		Aliases: []string{"ls"},
		Short:   "List release artifacts",
		Long: `List release artifacts for a repository, or only those attached to one tag.

Without a repository argument or --repo flag, tg detects the repository from
Git remotes in the current directory.`,
		Example: `  tg artifact list
  tg artifact list --tag v1.2.0
  tg artifact list aly.gg/tg --limit 10 --order oldest`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if cmd.Flags().Changed("limit") && (limit <= 0 || limit > 1000) {
				return errors.New("artifact list limit must be between 1 and 1000")
			}
			if len(args) > 0 && repository != "" {
				return errors.New("cannot specify both a positional repository and --repo")
			}
			ctx := cmd.Context()
			var target backend.Target
			var err error
			if len(args) == 1 {
				target, err = backend.ParseTarget(args[0])
			} else {
				target, err = termui.ResolveTargetFlag(ctx, repository, service)
			}
			if err != nil {
				return err
			}
			result, err := service.ListArtifacts(ctx, target, app.ArtifactListOptions{
				Tag:   tag,
				Limit: limit,
				Order: order,
			})
			if err != nil {
				return err
			}
			emptyMessage := artifactListEmptyMessage(tag)
			return termui.OutputWithMarkdown(cmd, result, func(w io.Writer, result *backend.ArtifactListResult) error {
				err := termui.RenderArtifactListMarkdown(w, result.Items, emptyMessage)
				termui.RenderRecordWarnings(cmd.ErrOrStderr(), result.Warnings)
				return err
			}, func(result *backend.ArtifactListResult) {
				renderArtifactList(cmd.OutOrStdout(), result.Items, emptyMessage)
				termui.RenderRecordWarnings(cmd.ErrOrStderr(), result.Warnings)
			})
		},
	}

	command.Flags().StringVar(&tag, "tag", "", "Only list artifacts attached to this tag")
	command.Flags().Int64VarP(&limit, "limit", "L", 0, "Maximum number of artifacts to return (1-1000)")
	command.Flags().StringVar(&order, "order", "", "Sort order: desc (newest) or asc (oldest)")
	command.Flags().StringVarP(&repository, "repo", "R", "", "Target repository as handle/repo or repo DID")
	return command
}

func artifactListEmptyMessage(tag string) string {
	trimmed := strings.TrimPrefix(strings.TrimSpace(tag), "refs/tags/")
	if trimmed != "" {
		return fmt.Sprintf("No artifacts found for tag %s.", trimmed)
	}
	return "No artifacts found."
}

func renderArtifactList(writer io.Writer, items []backend.Artifact, emptyMessage string) {
	rows := make([][]string, 0, len(items))
	for _, item := range items {
		rows = append(rows, []string{
			item.Rkey,
			item.Name,
			termui.AuthorDisplay(item.Author),
			termui.ArtifactTagDisplay(item.Tags),
			termui.ShortCommit(item.Commit),
			termui.FormatByteSize(item.Size),
			termui.ShortDate(item.CreatedAt),
		})
	}
	header := []string{"ID", "NAME", "AUTHOR", "TAG", "COMMIT", "SIZE", "CREATED"}
	termui.RenderTableWithPlainOrder(writer, header, rows, emptyMessage, 0, 1, 3, 4, 5, 2, 6)
}

type artifactUploadService interface {
	UploadArtifacts(context.Context, backend.Target, app.ArtifactUploadOptions) (*backend.ArtifactUploadResult, error)
	TargetFromCWD(context.Context) (backend.Target, error)
}

func newArtifactUploadCommand(service artifactUploadService) *cobra.Command {
	var tag string
	var name string
	var repository string

	command := &cobra.Command{
		Use:   "upload <file>...",
		Short: "Upload release artifacts to a tag",
		Long: `Upload one or more local files to a repository's knot and attach them to a tag.

Each file must be a non-empty regular file of at most 50 MiB (52,428,800 bytes).
If a file fails, the upload stops immediately and reports any artifacts already
uploaded. Use --name to override the artifact filename when uploading a single
file.`,
		Example: `  tg artifact upload --tag v1.2.0 dist/tg-linux.tar.gz dist/tg-linux.tar.gz.sha256
  tg artifact upload --tag v1.2.0 --name tg-v1.2.0.tar.gz dist/build.tar.gz`,
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			target, err := termui.ResolveTargetFlag(ctx, repository, service)
			if err != nil {
				return err
			}
			result, err := service.UploadArtifacts(ctx, target, app.ArtifactUploadOptions{
				Tag:   tag,
				Name:  name,
				Files: args,
			})
			// A multi-file upload can fail after earlier files succeeded; emit
			// completed receipts before returning the error.
			if result != nil && (err == nil || len(result.Items) > 0) {
				if outputErr := termui.Output(cmd, result, func(result *backend.ArtifactUploadResult) {
					renderArtifactUpload(cmd.OutOrStdout(), result)
				}); outputErr != nil {
					return errors.Join(err, outputErr)
				}
			}
			return err
		},
	}

	command.Flags().StringVar(&tag, "tag", "", "Tag to attach the uploaded file(s) to (required)")
	command.Flags().StringVar(&name, "name", "", "Override the artifact name (only valid with a single file)")
	command.Flags().StringVarP(&repository, "repo", "R", "", "Target repository as handle/repo or repo DID")
	_ = command.MarkFlagRequired("tag")
	return command
}

func renderArtifactUpload(writer io.Writer, result *backend.ArtifactUploadResult) {
	for _, item := range result.Items {
		if item.DownloadURL != "" {
			_, _ = fmt.Fprintf(writer, "Uploaded %s (%s) to %s: %s\n", item.Name, termui.FormatByteSize(item.Size), item.Tag, item.DownloadURL)
		} else {
			_, _ = fmt.Fprintf(writer, "Uploaded %s (%s) to %s (%s)\n", item.Name, termui.FormatByteSize(item.Size), item.Tag, item.Rkey)
		}
	}
}

func newRepoTreeCommand(service *app.Service) *cobra.Command {
	var ref string
	var path string
	command := &cobra.Command{
		Use:   "tree [handle/repo | repo-did]",
		Short: "Browse a remote repository directory tree",
		Long:  "List files and directories at a ref and path without cloning. Supports both Bobbin (default) and direct Knot (--via knot) reads.",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			target, err := termui.ResolveTarget(cmd.Context(), args, service)
			if err != nil {
				return err
			}
			result, err := service.RepoTree(cmd.Context(), target, ref, path)
			if err != nil {
				return err
			}
			return termui.OutputPaged(cmd, result, func(tree *backend.GitTreeResult) {
				renderGitTreeWithTarget(cmd.OutOrStdout(), tree, target.String())
			})
		},
	}
	command.Flags().StringVar(&ref, "ref", "HEAD", "Git ref (branch, tag, or commit OID)")
	command.Flags().StringVar(&path, "path", "", "Subdirectory path within the repository")
	return command
}

func newRepoBlobCommand(service *app.Service) *cobra.Command {
	var ref string
	command := &cobra.Command{
		Use:     "blob <path> [handle/repo | repo-did]",
		Aliases: []string{"cat"},
		Short:   "Read a file from a remote repository",
		Long:    "Fetch a file's contents from Bobbin without cloning. Prints raw file bytes in default mode, or structured JSON/Markdown with --json or --markdown.",
		Args:    cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			target, err := termui.ResolveTarget(cmd.Context(), args[1:], service)
			if err != nil {
				return err
			}
			result, err := service.RepoBlob(cmd.Context(), target, ref, args[0])
			if err != nil {
				return err
			}
			mode, err := termui.ResolveOutputMode(cmd)
			if err != nil {
				return err
			}
			if mode.Kind == termui.OutputHuman {
				_, err = cmd.OutOrStdout().Write(result.Raw)
				return err
			}
			return termui.Output(cmd, result, func(blob *backend.GitBlobResult) {
				_, _ = cmd.OutOrStdout().Write(blob.Raw)
			})
		},
	}
	command.Flags().StringVar(&ref, "ref", "HEAD", "Git ref (branch, tag, or commit OID)")
	return command
}

func newRepoCommitsCommand(service *app.Service) *cobra.Command {
	var ref string
	var path string
	var limit int
	command := &cobra.Command{
		Use:   "commits [handle/repo | repo-did]",
		Short: "List remote repository commits",
		Long:  "List commits reachable from a ref without cloning, including Jujutsu change-id headers when present. Supports both Bobbin and --via knot.",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if limit < 1 || limit > 100 {
				return errors.New("commits limit must be between 1 and 100")
			}
			target, err := termui.ResolveTarget(cmd.Context(), args, service)
			if err != nil {
				return err
			}
			result, err := service.RepoCommits(cmd.Context(), target, ref, path, limit)
			if err != nil {
				return err
			}
			return termui.OutputPaged(cmd, result, func(list *backend.GitCommitListResult) {
				renderGitCommitsWithTarget(cmd.OutOrStdout(), list, target.String())
			})
		},
	}
	command.Flags().StringVar(&ref, "ref", "HEAD", "Git ref (branch, tag, or commit OID)")
	command.Flags().StringVar(&path, "path", "", "Only list commits touching this path")
	command.Flags().IntVar(&limit, "limit", 20, "Maximum number of commits to return (1-100)")
	return command
}

func newRepoBranchesCommand(service *app.Service) *cobra.Command {
	var limit int
	command := &cobra.Command{
		Use:   "branches [handle/repo | repo-did]",
		Short: "List remote repository branches",
		Long:  "List branches and head commit OIDs without cloning. Supports both Bobbin and --via knot.",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if limit < 1 || limit > 100 {
				return errors.New("branches limit must be between 1 and 100")
			}
			target, err := termui.ResolveTarget(cmd.Context(), args, service)
			if err != nil {
				return err
			}
			result, err := service.RepoBranches(cmd.Context(), target, limit)
			if err != nil {
				return err
			}
			return termui.OutputPaged(cmd, result, func(list *backend.GitBranchListResult) {
				renderGitBranchesWithTarget(cmd.OutOrStdout(), list, target.String())
			})
		},
	}
	command.Flags().IntVar(&limit, "limit", 50, "Maximum number of branches to return (1-100)")
	return command
}

func newRepoArchiveCommand(service *app.Service) *cobra.Command {
	var ref string
	var format string
	var prefix string
	var outputPath string
	command := &cobra.Command{
		Use:   "archive [handle/repo | repo-did]",
		Short: "Download a repository archive without cloning",
		Long:  "Stream a tar.gz or zip archive for any branch, tag, or commit from Bobbin or directly from the Knot (--via knot). Pass --output - to write raw archive bytes to stdout.",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			target, err := termui.ResolveTarget(cmd.Context(), args, service)
			if err != nil {
				return err
			}
			opts := backend.GitArchiveOptions{Ref: ref, Format: format, Prefix: prefix}
			if outputPath == "-" {
				mode, modeErr := termui.ResolveOutputMode(cmd)
				if modeErr != nil {
					return modeErr
				}
				if mode.Kind != termui.OutputHuman {
					return errors.New("--output - writes raw archive bytes to stdout and cannot be combined with --json, --markdown, or --template")
				}
				_, err = service.RepoArchive(cmd.Context(), target, opts, cmd.OutOrStdout())
				return err
			}
			result, err := downloadArchiveToFile(cmd, service, target, opts, outputPath)
			if err != nil {
				return err
			}
			return termui.OutputStatus(cmd, result, func(res *backend.GitArchiveResult) {
				renderGitArchive(cmd.OutOrStdout(), res)
			})
		},
	}
	command.Flags().StringVar(&ref, "ref", "HEAD", "Git ref (branch, tag, or commit OID)")
	command.Flags().StringVar(&format, "format", "tar.gz", "Archive format: tar.gz or zip")
	command.Flags().StringVar(&prefix, "prefix", "", "Directory prefix inside the archive")
	command.Flags().StringVarP(&outputPath, "output", "o", "", "Output file path (or - for stdout)")
	return command
}

func downloadArchiveToFile(
	cmd *cobra.Command,
	service *app.Service,
	target backend.Target,
	opts backend.GitArchiveOptions,
	outputPath string,
) (*backend.GitArchiveResult, error) {
	destPath := strings.TrimSpace(outputPath)
	destDir := "."
	if destPath != "" {
		destDir = filepath.Dir(destPath)
	}
	tmp, err := os.CreateTemp(destDir, ".tg-archive-*")
	if err != nil {
		return nil, fmt.Errorf("create temporary archive file: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	result, err := service.RepoArchive(cmd.Context(), target, opts, tmp)
	if closeErr := tmp.Close(); err == nil && closeErr != nil {
		err = closeErr
	}
	if err != nil {
		return nil, err
	}
	if destPath == "" {
		destPath = result.Prefix + "." + result.Format
		if err := os.Link(tmpPath, destPath); err != nil {
			return nil, fmt.Errorf("publish archive to %q: %w", destPath, err)
		}
		result.Output = destPath
		return result, nil
	}
	if err := os.Rename(tmpPath, destPath); err != nil {
		return nil, fmt.Errorf("move archive to %q: %w", destPath, err)
	}
	cleanup = false
	result.Output = destPath
	return result, nil
}

func renderGitCommits(writer io.Writer, list *backend.GitCommitListResult) {
	renderGitCommitsWithTarget(writer, list, "")
}

func renderGitCommitsWithTarget(writer io.Writer, list *backend.GitCommitListResult, displayRepo string) {
	caps := termui.DetectTerminalCaps(writer)
	if !caps.RichLayout() {
		renderPlainGitCommits(writer, list)
		return
	}

	theme := termui.NewTheme(caps)
	var out strings.Builder
	headerBar := formatGitRepoHeader(displayRepo, list.Repo, list.Path, list.Ref, list.Source, theme, caps.Width)
	if len(list.Commits) == 0 {
		if headerBar != "" {
			out.WriteString(headerBar)
			out.WriteString("\n\n")
		}
		out.WriteString(theme.Muted.Render("No commits found."))
		out.WriteByte('\n')
		_ = termui.WriteStyledWithCaps(writer, caps, out.String())
		return
	}
	if headerBar != "" {
		out.WriteString(headerBar)
		out.WriteByte('\n')
	}

	hasChangeID := gitCommitsHaveChangeID(list.Commits)
	header := []string{"COMMIT", "SUBJECT", "AUTHOR", "DATE"}
	rightAlign := []bool{false, false, false, true}
	flexCols := []int{1, 2}
	if hasChangeID {
		header = []string{"COMMIT", "CHANGE", "SUBJECT", "AUTHOR", "DATE"}
		rightAlign = []bool{false, false, false, false, true}
		flexCols = []int{2, 3}
	}

	rows := make([][]string, 0, len(list.Commits))
	for _, c := range list.Commits {
		date := termui.RelativeTime(c.Author.When)
		if date == "" {
			date = "—"
		}
		if hasChangeID {
			changeID := termui.SanitizeTerminalText(c.ChangeID)
			if changeID == "" {
				changeID = "—"
			}
			rows = append(rows, []string{
				termui.ShortCommit(termui.SanitizeTerminalText(c.OID)),
				changeID,
				termui.SanitizeTerminalText(c.Subject),
				termui.SanitizeTerminalText(c.Author.Name),
				date,
			})
			continue
		}
		rows = append(rows, []string{
			termui.ShortCommit(termui.SanitizeTerminalText(c.OID)),
			termui.SanitizeTerminalText(c.Subject),
			termui.SanitizeTerminalText(c.Author.Name),
			date,
		})
	}

	out.WriteString(termui.FormatRuledTable(header, rows, theme, termui.RuledTableOptions{
		RightAlign:  rightAlign,
		FlexColumns: flexCols,
	}))
	out.WriteString(theme.RenderSummaryFooter(pluralCount(len(list.Commits), "commit", "commits")))
	_ = termui.WriteStyledWithCaps(writer, caps, out.String())
}

func renderPlainGitCommits(writer io.Writer, list *backend.GitCommitListResult) {
	if len(list.Commits) == 0 {
		_, _ = fmt.Fprintln(writer, "No commits found.")
		return
	}
	hasChangeID := gitCommitsHaveChangeID(list.Commits)
	rows := make([][]string, 0, len(list.Commits))
	for _, c := range list.Commits {
		if hasChangeID {
			rows = append(rows, []string{
				shortGitOID(c.OID),
				termui.TerminalCommentText(c.ChangeID),
				termui.TerminalCommentText(c.Author.Name),
				termui.TerminalCommentText(termui.LocalTimestamp(c.Author.When)),
				termui.TerminalCommentText(c.Subject),
			})
			continue
		}
		rows = append(rows, []string{
			shortGitOID(c.OID),
			termui.TerminalCommentText(c.Author.Name),
			termui.TerminalCommentText(termui.LocalTimestamp(c.Author.When)),
			termui.TerminalCommentText(c.Subject),
		})
	}
	if hasChangeID {
		termui.RenderPlainTable(writer, []string{"COMMIT", "CHANGE", "AUTHOR", "DATE", "SUBJECT"}, rows)
		return
	}
	termui.RenderPlainTable(writer, []string{"COMMIT", "AUTHOR", "DATE", "SUBJECT"}, rows)
}

func gitCommitsHaveChangeID(commits []backend.GitCommit) bool {
	for _, c := range commits {
		if c.ChangeID != "" {
			return true
		}
	}
	return false
}

func renderGitBranches(writer io.Writer, list *backend.GitBranchListResult) {
	renderGitBranchesWithTarget(writer, list, "")
}

func renderGitBranchesWithTarget(writer io.Writer, list *backend.GitBranchListResult, displayRepo string) {
	caps := termui.DetectTerminalCaps(writer)
	if !caps.RichLayout() {
		renderPlainGitBranches(writer, list)
		return
	}

	theme := termui.NewTheme(caps)
	var out strings.Builder
	headerBar := formatGitRepoHeader(displayRepo, list.Repo, "", "", list.Source, theme, caps.Width)
	if len(list.Branches) == 0 {
		if headerBar != "" {
			out.WriteString(headerBar)
			out.WriteString("\n\n")
		}
		out.WriteString(theme.Muted.Render("No branches found."))
		out.WriteByte('\n')
		_ = termui.WriteStyledWithCaps(writer, caps, out.String())
		return
	}
	if headerBar != "" {
		out.WriteString(headerBar)
		out.WriteByte('\n')
	}

	rows := make([][]string, 0, len(list.Branches))
	for _, b := range list.Branches {
		name := termui.SanitizeTerminalText(b.Name)
		branchCell := theme.Subtle.Render("○") + " " + theme.Title.Render(name)
		if b.Default {
			dot := "●"
			if theme.Caps.ColorEnabled {
				dot = lipgloss.NewStyle().Foreground(theme.OpenColor).Render(dot)
			}
			branchCell = dot + " " + theme.Heading.Render(name) + "  " + theme.RenderPill("default", theme.OpenColor)
		}
		committed := termui.RelativeTime(b.CommittedAt)
		if committed == "" {
			committed = "—"
		}
		rows = append(rows, []string{
			branchCell,
			termui.ShortCommit(termui.SanitizeTerminalText(b.Head)),
			committed,
		})
	}

	out.WriteString(termui.FormatRuledTable([]string{"BRANCH", "HEAD", "COMMITTED"}, rows, theme, termui.RuledTableOptions{
		RightAlign:  []bool{false, false, true},
		FlexColumns: []int{0},
		PreStyled:   []bool{true, false, false},
	}))
	out.WriteString(theme.RenderSummaryFooter(pluralCount(len(list.Branches), "branch", "branches")))
	_ = termui.WriteStyledWithCaps(writer, caps, out.String())
}

func renderPlainGitBranches(writer io.Writer, list *backend.GitBranchListResult) {
	if len(list.Branches) == 0 {
		_, _ = fmt.Fprintln(writer, "No branches found.")
		return
	}
	rows := make([][]string, 0, len(list.Branches))
	for _, b := range list.Branches {
		name := termui.TerminalCommentText(b.Name)
		if b.Default {
			name += " *"
		}
		rows = append(rows, []string{
			name,
			shortGitOID(b.Head),
			termui.TerminalCommentText(termui.LocalTimestamp(b.CommittedAt)),
		})
	}
	termui.RenderPlainTable(writer, []string{"BRANCH", "HEAD", "COMMITTED"}, rows)
}

func formatGitRepoHeader(displayRepo, repoDID, path, ref, source string, theme termui.UITheme, maxWidth int) string {
	repoLabel := termui.SanitizeTerminalText(displayRepo)
	if repoLabel == "" {
		repoLabel = termui.SanitizeTerminalText(repoDID)
	}
	cleanPath := termui.SanitizeTerminalText(path)

	var title string
	switch {
	case repoLabel != "" && cleanPath != "":
		title = theme.Muted.Render(repoLabel) + theme.Subtle.Render("/") + theme.Heading.Render(cleanPath)
	case cleanPath != "":
		title = theme.Heading.Render(cleanPath)
	case repoLabel != "":
		title = theme.Heading.Render(repoLabel)
	}

	badge := theme.RenderRefPill(termui.SanitizeTerminalText(ref))
	var meta []string
	if strings.EqualFold(source, "knot") {
		meta = append(meta, "via knot")
	}
	return theme.RenderHeaderBar(title, badge, meta, maxWidth)
}

func renderGitArchive(writer io.Writer, res *backend.GitArchiveResult) {
	plainFields := []termui.DetailField{
		{Label: "Output", Value: termui.TerminalCommentText(res.Output)},
		{Label: "Format", Value: termui.TerminalCommentText(res.Format)},
		{Label: "Ref", Value: termui.TerminalCommentText(res.Ref)},
		{Label: "Prefix", Value: termui.TerminalCommentText(res.Prefix)},
		{Label: "Source", Value: termui.TerminalCommentText(res.Source)},
		{Label: "Bytes", Value: strconv.FormatInt(res.Bytes, 10)},
	}
	sizeValue := fmt.Sprintf("%s (%d bytes)", termui.FormatByteSize(res.Bytes), res.Bytes)
	termui.RenderDetailDocument(writer, termui.DetailDocument{
		Title:      termui.TerminalCommentText(res.Output),
		Identifier: termui.TerminalCommentText(res.Ref),
		Meta:       []string{termui.TerminalCommentText(res.Format), sizeValue, "via " + termui.TerminalCommentText(res.Source)},
		Fields: []termui.DetailField{
			{Label: "Prefix", Value: termui.TerminalCommentText(res.Prefix)},
		},
		PlainFields: plainFields,
	})
}

func shortGitOID(oid string) string {
	trimmed := termui.TerminalCommentText(oid)
	if len(trimmed) > 12 {
		return trimmed[:12]
	}
	return trimmed
}
