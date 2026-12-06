package cli

import (
	"encoding/json"
	"fmt"
	"io"

	"github.com/alyraffauf/tg/internal/app"
	"github.com/spf13/cobra"
)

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

// output dispatches structured data to JSON (when --json is set) or to a
// human-readable renderer.
func output[T any](cmd *cobra.Command, data T, human func(T)) error {
	if jsonOutput, _ := cmd.Flags().GetBool("json"); jsonOutput {
		enc := json.NewEncoder(cmd.OutOrStdout())
		enc.SetIndent("", "  ")
		return enc.Encode(data)
	}
	if result, ok := any(data).(interface{ MutationWarnings() []string }); ok {
		renderWarnings(cmd.ErrOrStderr(), result.MutationWarnings())
	}
	human(data)
	return nil
}

func outputRecordUpdate(cmd *cobra.Command, rkey string) error {
	return output(cmd, app.UpdatedRecordResult{Rkey: rkey}, func(app.UpdatedRecordResult) {})
}
