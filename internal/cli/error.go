package cli

import (
	"errors"
	"fmt"
	"io"

	"github.com/alyraffauf/tg/internal/app"
)

const (
	exitCodeError   = 1
	exitCodeTimeout = 8
)

// ExitCode maps a CLI execution error to its process exit status.
func ExitCode(err error) int {
	if err == nil {
		return 0
	}
	if errors.Is(err, app.ErrStreamTimeout) {
		return exitCodeTimeout
	}
	return exitCodeError
}

// renderError writes a concise error heading followed by the actionable error.
// Piped output and NO_COLOR terminals stay free of ANSI escape sequences.
func renderError(writer io.Writer, err error) {
	theme := themeFor(writer)
	if !theme.caps.colorEnabled {
		_, _ = fmt.Fprintf(writer, "Error: %s\n", err)
		return
	}

	_ = writeStyledWithCaps(writer, theme.caps, fmt.Sprintf("%s %s\n", theme.error.Render("✗ Error:"), err))
}
