package cli

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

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
		newRepoCollaboratorsAddCommand(service, &repoFlag),
		newRepoCollaboratorsRemoveCommand(service, &repoFlag),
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

func newRepoCollaboratorsAddCommand(service *app.Service, repoFlag *string) *cobra.Command {
	return &cobra.Command{
		Use:   "add <handle|did> [handle/repo | repo-did]",
		Short: "Add a repository collaborator",
		Long: `Grant collaborator access to an account on a repository you own.

The account can be a handle (with or without a leading @) or a DID. Without a
repository, tg uses the origin remote in the current directory.`,
		Args:              cobra.RangeArgs(1, 2),
		ValidArgsFunction: completeHandleArgAt(service, 0),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := preflightDynamicTemplate(cmd, &app.CollaboratorChangeResult{}); err != nil {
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
			return outputStatus(cmd, result, func(res *app.CollaboratorChangeResult) {
				renderCollaboratorChange(cmd.OutOrStdout(), res)
			})
		},
	}
}

func newRepoCollaboratorsRemoveCommand(service *app.Service, repoFlag *string) *cobra.Command {
	return &cobra.Command{
		Use:     "remove <handle|did> [handle/repo | repo-did]",
		Aliases: []string{"rm"},
		Short:   "Remove a repository collaborator",
		Long: `Revoke collaborator access from an account on a repository you own.

The account can be a handle (with or without a leading @) or a DID. Without a
repository, tg uses the origin remote in the current directory.`,
		Args:              cobra.RangeArgs(1, 2),
		ValidArgsFunction: completeHandleArgAt(service, 0),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := preflightDynamicTemplate(cmd, &app.CollaboratorChangeResult{}); err != nil {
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
			return outputStatus(cmd, result, func(res *app.CollaboratorChangeResult) {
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
	return outputWithMarkdownPaged(cmd, result, func(w io.Writer, res *app.CollaboratorListResult) error {
		err := renderCollaboratorListMarkdown(w, res.Items)
		renderCommandRecordWarnings(cmd, res.Warnings)
		return err
	}, func(res *app.CollaboratorListResult) {
		out := cmd.OutOrStdout()
		avatars := loadAvatarsForWriter(ctx, service, out, collaboratorAvatarDIDs(res.Items))
		avatars.transmit(out)
		renderCollaboratorListWithAvatars(out, res.Items, avatars)
		renderCommandRecordWarnings(cmd, res.Warnings)
	})
}

func resolveTargetOrFlag(ctx context.Context, cmd *cobra.Command, repoFlag string, args []string, service *app.Service) (app.Target, error) {
	repoChanged := cmd.Flags().Changed("repo")
	if repoChanged && len(args) > 0 {
		return app.Target{}, errors.New("specify the repository with either --repo or a positional argument, not both")
	}
	if repoChanged {
		return app.ParseTarget(repoFlag)
	}
	return resolveTarget(ctx, args, service)
}

func renderCollaboratorChange(writer io.Writer, result *app.CollaboratorChangeResult) {
	subject := sanitizeTerminalText(result.Subject.DID)
	if result.Subject.Handle != "" && result.Subject.Handle != result.Subject.DID {
		subject = fmt.Sprintf("%s (%s)", sanitizeTerminalText(result.Subject.Handle), sanitizeTerminalText(result.Subject.DID))
	}
	repo := sanitizeTerminalText(result.Repo)
	if result.Action == "removed" {
		_, _ = fmt.Fprintf(writer, "Removed collaborator %s from %s\n", subject, repo)
		return
	}
	_, _ = fmt.Fprintf(writer, "Added collaborator %s to %s\n", subject, repo)
}

func collaboratorAvatarDIDs(items []app.Collaborator) []string {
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

func renderCollaboratorListWithAvatars(writer io.Writer, items []app.Collaborator, avatars *avatarSet) {
	header := []string{"COLLABORATOR", "ADDED BY", "EFFECTIVE", "VERIFIED"}
	if len(items) == 0 {
		renderTable(writer, header, nil, "No collaborators found.")
		return
	}
	caps := detectTerminalCaps(writer)
	if !caps.richLayout() {
		rows := make([][]string, 0, len(items))
		for _, item := range items {
			verified := ""
			if item.VerifiedAt != "" {
				verified = shortDate(item.VerifiedAt)
			}
			rows = append(rows, []string{
				item.Subject.Handle,
				item.AddedBy.Handle,
				shortDate(item.EffectiveSince),
				verified,
			})
		}
		renderPlainTable(writer, header, rows)
		return
	}

	theme := newTheme(caps)
	rows := make([][]string, 0, len(items))
	useAvatars := avatars != nil
	for _, item := range items {
		verified := "—"
		if item.VerifiedAt != "" {
			verified = "✓ " + shortDate(item.VerifiedAt)
		}
		subject := sanitizeTerminalText(item.Subject.Handle)
		addedBy := sanitizeTerminalText(item.AddedBy.Handle)
		if useAvatars {
			subject = avatars.prefix(item.Subject.DID, theme.bold.Render(subject))
			addedBy = avatars.prefix(item.AddedBy.DID, theme.muted.Render(addedBy))
		}
		rows = append(rows, []string{
			subject,
			addedBy,
			shortDate(item.EffectiveSince),
			verified,
		})
	}
	opts := ruledTableOptions{}
	if useAvatars {
		opts.preStyled = []bool{true, true}
	}
	out := formatRuledTable(header, rows, theme, opts)
	out += theme.renderSummaryFooter(pluralCount(len(items), "collaborator", "collaborators"))
	_ = writeStyledWithCaps(writer, caps, out)
}
