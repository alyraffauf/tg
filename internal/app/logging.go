package app

import (
	"io"
	"log/slog"

	"github.com/alyraffauf/tg/internal/logutil"
)

// LevelTrace is tg's trace diagnostic log level (more detailed than slog.LevelDebug).
const LevelTrace = logutil.LevelTrace

// LogConfig controls graduated diagnostic logging and TG_LOG filtering.
type LogConfig = logutil.Config

// Loggers bundles component-scoped redacting loggers for tg and Indigo.
type Loggers = logutil.Loggers

// ConfigureLogging builds component-scoped redacting loggers writing to out.
func ConfigureLogging(out io.Writer, cfg LogConfig) (*Loggers, error) {
	return logutil.New(out, cfg)
}

// ValidateLogFilter validates a TG_LOG filter string without allocating loggers.
func ValidateLogFilter(raw string) error {
	_, err := logutil.ParseFilter(raw)
	return err
}

// NewDefaultErrorLogger returns a redacting ERROR-level logger for startup defaults.
func NewDefaultErrorLogger(out io.Writer) *slog.Logger {
	return logutil.NewDefaultErrorLogger(out)
}
