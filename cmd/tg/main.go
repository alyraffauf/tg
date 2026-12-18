package main

import (
	"log/slog"
	"os"

	"github.com/alyraffauf/tg/internal/app"
	"github.com/alyraffauf/tg/internal/cli"
)

func main() {
	// Indigo logs retried DPoP-nonce challenges at WARN; suppress by default
	// with a redacting ERROR-level handler until cli.Execute configures logging.
	slog.SetDefault(app.NewDefaultErrorLogger(os.Stderr))

	if err := cli.Execute(); err != nil {
		os.Exit(cli.ExitCode(err))
	}
}
