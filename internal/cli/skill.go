package cli

import (
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

func newSkillCommand(service *app.Service) *cobra.Command {
	command := &cobra.Command{
		Use:     "skill",
		Short:   "Print the agent skill for this version of tg",
		Long:    "Print the agent skill for this version of tg.\n\nThe skill teaches coding agents how to use tg. It ships inside the binary, so it always matches the version you have installed.",
		Example: "  tg skill show\n  tg skill path",
	}
	command.AddCommand(
		newSkillShowCommand(service),
		newSkillPathCommand(service),
	)
	return command
}

func newSkillShowCommand(service *app.Service) *cobra.Command {
	return &cobra.Command{
		Use:   "show",
		Short: "Print the skill",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			result := service.SkillShow(version)
			var writeErr error
			if err := output(cmd, result, func(r *app.SkillShowResult) {
				_, writeErr = io.WriteString(cmd.OutOrStdout(), r.Content)
			}); err != nil {
				return err
			}
			if writeErr != nil {
				return fmt.Errorf("write skill: %w", writeErr)
			}
			return nil
		},
	}
}

func newSkillPathCommand(service *app.Service) *cobra.Command {
	return &cobra.Command{
		Use:   "path",
		Short: "Print the path to a copy of the skill on disk",
		Long:  "Print the path to a copy of the skill on disk.\n\nEach run writes the skill for this version of tg to the file, so the path always holds the current skill. Point your agent at the path, or link to it, and it gets the new skill when you upgrade.",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			result, err := service.SkillPath(version)
			if err != nil {
				return err
			}
			var writeErr error
			if err := output(cmd, result, func(r *app.SkillPathResult) {
				_, writeErr = fmt.Fprintln(cmd.OutOrStdout(), r.Path)
			}); err != nil {
				return err
			}
			if writeErr != nil {
				return fmt.Errorf("write skill path: %w", writeErr)
			}
			return nil
		},
	}
}
