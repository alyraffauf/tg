package cli

import (
	"context"
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

type repoEditService interface {
	cwdTargetResolver
	EditRepo(context.Context, app.Target, app.EditRepoInput) (*app.RepoEditResult, error)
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

func newRepoEditCommand(service repoEditService) *cobra.Command {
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
			if err := preflightWriteTemplate(cmd, slotChanged); err != nil {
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
			var target app.Target
			if len(args) == 1 {
				target, err = app.ParseTarget(args[0])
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
			setTemplateMeta(cmd, templateMeta{repo: target.String(), writeKind: "repository", writeAction: "edited"})
			return outputStatus(cmd, result, func(result *app.RepoEditResult) {
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Updated repository %s\n", result.URI)
			})
		},
	}
	flags.bind(command)
	return command
}
