package logutil

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
)

func TestGraduatedVerbosityLevels(t *testing.T) {
	tests := []struct {
		name       string
		cfg        Config
		wantApp    slog.Level
		wantHTTP   slog.Level
		wantIndigo slog.Level
	}{
		{
			name:       "default error only",
			cfg:        Config{},
			wantApp:    slog.LevelError,
			wantHTTP:   slog.LevelError,
			wantIndigo: slog.LevelError,
		},
		{
			name:       "verbose 1",
			cfg:        Config{Verbosity: 1},
			wantApp:    slog.LevelDebug,
			wantHTTP:   slog.LevelInfo,
			wantIndigo: slog.LevelInfo,
		},
		{
			name:       "verbose 2",
			cfg:        Config{Verbosity: 2},
			wantApp:    LevelTrace,
			wantHTTP:   slog.LevelDebug,
			wantIndigo: slog.LevelDebug,
		},
		{
			name:       "debug flag acts as verbose 2",
			cfg:        Config{Debug: true},
			wantApp:    LevelTrace,
			wantHTTP:   slog.LevelDebug,
			wantIndigo: slog.LevelDebug,
		},
		{
			name:       "debug plus verbose 3 uses trace everywhere",
			cfg:        Config{Verbosity: 3, Debug: true},
			wantApp:    LevelTrace,
			wantHTTP:   LevelTrace,
			wantIndigo: LevelTrace,
		},
		{
			name:       "TG_LOG standalone per-component",
			cfg:        Config{Filter: "app=debug,http=trace,indigo=warn"},
			wantApp:    slog.LevelDebug,
			wantHTTP:   LevelTrace,
			wantIndigo: slog.LevelWarn,
		},
		{
			name:       "TG_LOG global level with override",
			cfg:        Config{Filter: "info,http=trace,sdk=off"},
			wantApp:    slog.LevelInfo,
			wantHTTP:   LevelTrace,
			wantIndigo: LevelOff,
		},
		{
			name:       "TG_LOG tg group applies to tg subcomponents and http",
			cfg:        Config{Filter: "tg=debug"},
			wantApp:    slog.LevelDebug,
			wantHTTP:   slog.LevelDebug,
			wantIndigo: slog.LevelError,
		},
		{
			name:       "verbose takes precedence over TG_LOG",
			cfg:        Config{Verbosity: 1, Filter: "error"},
			wantApp:    slog.LevelDebug,
			wantHTTP:   slog.LevelInfo,
			wantIndigo: slog.LevelInfo,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var buf bytes.Buffer
			loggers, err := New(&buf, tt.cfg)
			if err != nil {
				t.Fatalf("New() error = %v", err)
			}
			if got := loggers.Level("app"); got != tt.wantApp {
				t.Errorf("app level = %v, want %v", got, tt.wantApp)
			}
			if got := loggers.Level("http"); got != tt.wantHTTP {
				t.Errorf("http level = %v, want %v", got, tt.wantHTTP)
			}
			if got := loggers.Level("indigo"); got != tt.wantIndigo {
				t.Errorf("indigo level = %v, want %v", got, tt.wantIndigo)
			}
		})
	}
}

func TestParseFilterRejectsInvalidDirectives(t *testing.T) {
	for _, raw := range []string{
		"loud",
		"bogus=debug",
		"app=verbose",
		"http=debug,unknown=trace",
	} {
		t.Run(raw, func(t *testing.T) {
			if _, err := ParseFilter(raw); err == nil {
				t.Fatalf("ParseFilter(%q) succeeded, want error", raw)
			}
		})
	}
}

func TestTraceLevelFormatsAsTRACE(t *testing.T) {
	var buf bytes.Buffer
	loggers, err := New(&buf, Config{Verbosity: 2})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	loggers.App.Log(t.Context(), LevelTrace, "detailed trace event")
	got := buf.String()
	if !strings.Contains(got, "level=TRACE") {
		t.Fatalf("expected level=TRACE in output, got %q", got)
	}
	if !strings.Contains(got, "component=app") {
		t.Fatalf("expected component=app in output, got %q", got)
	}
}

func TestOffLevelSuppressesErrors(t *testing.T) {
	var buf bytes.Buffer
	loggers, err := New(&buf, Config{Filter: "off"})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	loggers.App.Error("should be suppressed")
	loggers.Default.Error("also suppressed")
	if buf.Len() != 0 {
		t.Fatalf("expected empty output with off filter, got %q", buf.String())
	}
}
