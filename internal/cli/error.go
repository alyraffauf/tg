package cli

import (
	"fmt"
	"io"
)

// renderError writes a concise error heading followed by the actionable error.
// Piped output and NO_COLOR terminals stay free of ANSI escape sequences.
func renderError(writer io.Writer, err error) {
	theme := themeFor(writer)
	if !theme.caps.colorEnabled {
		_, _ = fmt.Fprintf(writer, "Error: %s\n", err)
		return
	}

	writeStyled(writer, fmt.Sprintf("%s %s\n", theme.error.Render("✗ Error:"), err))
}
