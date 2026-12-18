package cli

import (
	"errors"
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

var errConflictingOutputFormats = errors.New("--json and --markdown cannot be used together")

func isQuiet(cmd *cobra.Command) bool {
	if cmd == nil {
		return false
	}
	quiet, _ := cmd.Flags().GetBool("quiet")
	return quiet
}

func commandWarningWriter(cmd *cobra.Command) io.Writer {
	if isQuiet(cmd) {
		return io.Discard
	}
	return cmd.ErrOrStderr()
}

func printCommandNotice(cmd *cobra.Command, message string) {
	if isQuiet(cmd) {
		return
	}
	_, _ = fmt.Fprintln(cmd.ErrOrStderr(), message)
}

func renderCommandWarning(cmd *cobra.Command, message string) {
	if isQuiet(cmd) {
		return
	}
	renderWarning(cmd.ErrOrStderr(), message)
}

func renderCommandRecordWarnings(cmd *cobra.Command, warnings []app.RecordWarning) {
	if isQuiet(cmd) {
		return
	}
	renderRecordWarnings(cmd.ErrOrStderr(), warnings)
}

func renderWarning(writer io.Writer, message string) {
	renderWarnings(writer, []string{message})
}

func renderWarnings(writer io.Writer, warnings []string) {
	if len(warnings) == 0 {
		return
	}
	theme := themeFor(writer)
	prefix := "warning:"
	if theme.caps.colorEnabled {
		prefix = theme.warning.Render(prefix)
	}
	for _, warning := range warnings {
		_ = writeStyledWithCaps(writer, theme.caps, fmt.Sprintf("%s %s\n", prefix, warning))
	}
}

func renderRecordWarnings(writer io.Writer, warnings []app.RecordWarning) {
	if len(warnings) == 0 {
		return
	}
	messages := make([]string, 0, len(warnings))
	for _, warning := range warnings {
		if warning.URI == "" {
			messages = append(messages, warning.Error)
			continue
		}
		messages = append(messages, fmt.Sprintf("%s: %s", warning.URI, warning.Error))
	}
	renderWarnings(writer, messages)
}

// output dispatches structured data to JSON (when --json is set), raw Markdown
// (when --markdown is set), or a human-readable renderer.
//
//nolint:forbidigo // generic output boundary forwards domain values to JSON/Markdown/human renderers
func output[T any](cmd *cobra.Command, data T, human func(T)) error {
	return outputWithMarkdown(cmd, data, nil, human)
}

// outputStatus dispatches structured data like output, suppressing the human
// status confirmation renderer when --quiet is active.
//
//nolint:forbidigo // generic output boundary forwards domain values to JSON/Markdown/human renderers
func outputStatus[T any](cmd *cobra.Command, data T, human func(T)) error {
	return outputWithMarkdown(cmd, data, nil, func(value T) {
		if isQuiet(cmd) {
			return
		}
		human(value)
	})
}
