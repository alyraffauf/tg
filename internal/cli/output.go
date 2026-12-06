package cli

import (
	"errors"
	"fmt"
	"io"

	"github.com/alyraffauf/tg/internal/app"
	"github.com/spf13/cobra"
)

var errConflictingOutputFormats = errors.New("--json and --markdown cannot be used together")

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
func output[T any](cmd *cobra.Command, data T, human func(T)) error {
	return outputWithMarkdown(cmd, data, nil, human)
}

func outputRecordUpdate(cmd *cobra.Command, rkey string) error {
	return output(cmd, app.UpdatedRecordResult{Rkey: rkey}, func(app.UpdatedRecordResult) {})
}
