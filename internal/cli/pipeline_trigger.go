package cli

import (
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

func newPipelineTriggerCommand(service *app.Service) *cobra.Command {
	var repository string
	var ref string
	var workflows []string
	var rawInputs []string

	command := &cobra.Command{
		Use:   "trigger <revision>",
		Short: "Trigger pipelines for a Git or jj revision",
		Long: `Trigger pipelines for a commit, branch, or jj bookmark/revset.

A full commit SHA works outside a checkout. tg resolves other revisions
(including HEAD, branches, tags, jj bookmarks, @, @-, and change IDs) in the
current Git or jj checkout. Use --ref to pass an explicit branch or tag ref
(such as main or refs/tags/v1) and -i/--input KEY=VALUE to pass repeatable
workflow inputs exposed as TANGLED_INPUT_<KEY>. Without --repo, tg detects the
remote from the current checkout.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := preflightDynamicTemplate(cmd, &app.PipelineTriggerResult{}); err != nil {
				return err
			}
			if cmd.Flags().Changed("ref") && strings.TrimSpace(ref) == "" {
				return errors.New("ref cannot be empty")
			}
			inputs, err := app.ParsePipelineTriggerInputs(rawInputs)
			if err != nil {
				return err
			}
			target, err := resolveTargetFlag(cmd.Context(), repository, service)
			if err != nil {
				return err
			}
			result, err := service.TriggerPipeline(cmd.Context(), target, args[0], workflows, app.PipelineTriggerOptions{
				Ref:    ref,
				Inputs: inputs,
			})
			if err != nil {
				return err
			}
			return outputStatus(cmd, result, func(result *app.PipelineTriggerResult) {
				renderPipelineTrigger(cmd.OutOrStdout(), result)
			})
		},
	}
	command.Flags().StringVarP(&repository, "repo", "R", "", "Target repository as handle/repo")
	command.Flags().StringVar(&ref, "ref", "", "Ref the commit came from, such as main or refs/tags/v1")
	command.Flags().StringSliceVarP(&workflows, "workflow", "w", nil, "Workflow to trigger (repeatable)")
	command.Flags().StringArrayVarP(&rawInputs, "input", "i", nil, "Workflow input as KEY=VALUE, exposed as TANGLED_INPUT_<KEY> (repeatable)")
	return command
}

func renderPipelineTrigger(writer io.Writer, result *app.PipelineTriggerResult) {
	if len(result.Pipelines) == 0 {
		_, _ = fmt.Fprintln(writer, "No pipelines were scheduled.")
	}
	for _, pipeline := range result.Pipelines {
		_, _ = fmt.Fprintf(writer, "Triggered pipeline %s.\n", pipeline)
	}
	if result.Message != "" {
		_, _ = fmt.Fprintln(writer, result.Message)
	}
}
