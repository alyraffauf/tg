package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

type reactionService interface {
	CreateReaction(context.Context, app.Target, app.CreateReactionInput) (*app.ReactionCreateResult, error)
	DeleteReaction(context.Context, app.Target, app.DeleteReactionInput) (*app.ReactionDeleteResult, error)
	TargetFromCWD(context.Context) (app.Target, error)
}

func newReactionCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "reaction",
		Short: "React to issues, pull requests, and comments",
	}
}

func reactionHelpTable() string {
	var b strings.Builder
	b.WriteString("Supported reactions (pass an emoji or its name):\n")
	for _, opt := range app.SupportedReactions() {
		fmt.Fprintf(&b, "  %s  %s\n", opt.Emoji, opt.Name)
	}
	return strings.TrimRight(b.String(), "\n")
}

func newReactionCreateCommand(service reactionService) *cobra.Command {
	var onTicket, onComment, repository string

	command := &cobra.Command{
		Use:   "create <reaction>",
		Short: "Add an emoji reaction to a ticket or comment",
		Long: "Add an emoji reaction to an issue, pull request, or comment.\n\n" +
			"Use --on for an issue or pull request, and --on-comment for a comment.\n\n" +
			reactionHelpTable(),
		Example: "  tg reaction create rocket --on 42\n" +
			"  tg reaction create 👍 --on-comment 3mzcomment222\n" +
			"  tg reaction create heart --on at://did:plc:example/org.tangled.track.ticket/42",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := preflightDynamicTemplate(cmd, &app.ReactionCreateResult{}); err != nil {
				return err
			}
			ctx := cmd.Context()
			if err := validateExplicitTargetFlags(cmd, onTicket, onComment); err != nil {
				return err
			}
			subjectArg := onTicket
			if subjectArg == "" {
				subjectArg = onComment
			}
			target, err := resolveReactionTarget(ctx, repository, subjectArg, service)
			if err != nil {
				return err
			}
			result, err := service.CreateReaction(ctx, target, app.CreateReactionInput{
				Reaction: args[0],
				Ticket:   onTicket,
				Comment:  onComment,
			})
			if err != nil {
				return err
			}
			return output(cmd, result, func(result *app.ReactionCreateResult) {
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Added reaction %s (%s)\n", result.Reaction, result.URI)
			})
		},
	}
	command.Flags().StringVar(&onTicket, "on", "", "Issue or pull request to react to (record key, Tangled URL, or at:// URI)")
	command.Flags().StringVar(&onComment, "on-comment", "", "Comment to react to (record key, at:// URI, or Tangled URL ending in #comment-<rkey>)")
	command.Flags().StringVarP(&repository, "repo", "R", "", "Target repository as handle/repo or repository DID")
	command.MarkFlagsMutuallyExclusive("on", "on-comment")
	command.MarkFlagsOneRequired("on", "on-comment")
	return command
}

func newReactionDeleteCommand(service reactionService) *cobra.Command {
	var onTicket, onComment, repository string

	command := &cobra.Command{
		Use:     "delete <reaction>",
		Aliases: []string{"rm"},
		Short:   "Remove an emoji reaction",
		Long: "Remove an emoji reaction from an issue, pull request, or comment.\n\n" +
			"Pass a reaction record key or at:// URI to delete it directly, or pass an emoji/name together with --on or --on-comment to remove your matching reaction from that ticket or comment.",
		Example: "  tg reaction delete 3n4vbmtwbkkuy\n" +
			"  tg reaction rm at://did:plc:example/org.tangled.feed.reaction/3n4vbmtwbkkuy\n" +
			"  tg reaction delete rocket --on 42\n" +
			"  tg reaction rm 👍 --on-comment 3mzcomment222",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := preflightDynamicTemplate(cmd, &app.ReactionDeleteResult{}); err != nil {
				return err
			}
			ctx := cmd.Context()
			if err := validateExplicitTargetFlags(cmd, onTicket, onComment); err != nil {
				return err
			}
			impliedArg := args[0]
			if onTicket != "" {
				impliedArg = onTicket
			} else if onComment != "" {
				impliedArg = onComment
			}
			target, err := resolveReactionTarget(ctx, repository, impliedArg, service)
			if err != nil {
				return err
			}
			result, err := service.DeleteReaction(ctx, target, app.DeleteReactionInput{
				Reaction: args[0],
				Ticket:   onTicket,
				Comment:  onComment,
			})
			if err != nil {
				return err
			}
			return output(cmd, result, func(result *app.ReactionDeleteResult) {
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Deleted reaction %s\n", result.URI)
			})
		},
	}
	command.Flags().StringVar(&onTicket, "on", "", "Issue or pull request to remove your reaction from (record key, Tangled URL, or at:// URI)")
	command.Flags().StringVar(&onComment, "on-comment", "", "Comment to remove your reaction from (record key, at:// URI, or Tangled URL ending in #comment-<rkey>)")
	command.Flags().StringVarP(&repository, "repo", "R", "", "Target repository as handle/repo or repository DID")
	command.MarkFlagsMutuallyExclusive("on", "on-comment")
	return command
}

func validateExplicitTargetFlags(cmd *cobra.Command, onTicket, onComment string) error {
	if cmd.Flags().Changed("on") && strings.TrimSpace(onTicket) == "" {
		return errors.New("--on must not be empty")
	}
	if cmd.Flags().Changed("on-comment") && strings.TrimSpace(onComment) == "" {
		return errors.New("--on-comment must not be empty")
	}
	return nil
}

func resolveReactionTarget(ctx context.Context, repoFlag, refArg string, service cwdTargetResolver) (app.Target, error) {
	if repoFlag != "" {
		return app.ParseTarget(repoFlag)
	}
	if app.ReactionTargetImpliesRepo(refArg) {
		return app.Target{}, nil
	}
	return service.TargetFromCWD(ctx)
}
