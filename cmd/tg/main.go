package main

import (
	"log/slog"
	"os"

	"github.com/alyraffauf/tg/cmd/internal/backend"
	"github.com/alyraffauf/tg/cmd/internal/cli"
	"github.com/alyraffauf/tg/cmd/internal/termui"
)

func main() {
	// Indigo logs retried DPoP-nonce challenges at WARN; suppress by default
	// with a redacting ERROR-level handler until cli.Execute configures logging.
	slog.SetDefault(backend.NewDefaultErrorLogger(os.Stderr))

	if err := cli.Execute(); err != nil {
		os.Exit(termui.ExitCode(err))
	}
}
