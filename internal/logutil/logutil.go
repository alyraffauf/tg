// Package logutil provides graduated structured logging and secret redaction for tg.
package logutil

import (
	"fmt"
	"io"
	"log/slog"
	"strings"
)

const (
	// LevelTrace is more detailed than slog.LevelDebug (used for -vv/-vvv traces).
	LevelTrace = slog.LevelDebug - 4
	// LevelOff suppresses all log records, including errors.
	LevelOff = slog.LevelError + 4
)

// Config controls graduated verbosity and component log filtering.
type Config struct {
	Verbosity int
	Debug     bool
	Filter    string
}

// Loggers bundles component-scoped structured loggers backed by a shared
// redacting handler writing to a single diagnostic sink (stderr).
type Loggers struct {
	Default *slog.Logger
	CLI     *slog.Logger
	App     *slog.Logger
	ATProto *slog.Logger
	Tangled *slog.Logger
	Knot    *slog.Logger
	Spindle *slog.Logger
	Git     *slog.Logger
	HTTP    *slog.Logger

	levels map[string]slog.Level
}

// FilterSpec holds parsed component and default levels from TG_LOG.
type FilterSpec struct {
	hasDefault   bool
	defaultLevel slog.Level
	components   map[string]slog.Level
}

var validComponents = map[string]string{
	"tg":      "tg",
	"cli":     "cli",
	"app":     "app",
	"atproto": "atproto",
	"tangled": "tangled",
	"knot":    "knot",
	"spindle": "spindle",
	"git":     "git",
	"gitutil": "git",
	"http":    "http",
	"indigo":  "indigo",
	"sdk":     "indigo",
}

var tgSubcomponents = []string{
	"cli",
	"app",
	"atproto",
	"tangled",
	"knot",
	"spindle",
	"git",
}

// ParseFilter parses a TG_LOG directive string such as "debug" or
// "app=debug,http=trace,indigo=warn".
func ParseFilter(raw string) (FilterSpec, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return FilterSpec{}, nil
	}
	spec := FilterSpec{
		components: make(map[string]slog.Level),
	}
	for token := range strings.SplitSeq(trimmed, ",") {
		part := strings.TrimSpace(token)
		if part == "" {
			continue
		}
		target, levelStr, hasTarget := strings.Cut(part, "=")
		if !hasTarget {
			level, err := parseLevel(part)
			if err != nil {
				return FilterSpec{}, fmt.Errorf("invalid log filter %q: %w", raw, err)
			}
			spec.hasDefault = true
			spec.defaultLevel = level
			continue
		}
		componentKey := strings.ToLower(strings.TrimSpace(target))
		canonical, ok := validComponents[componentKey]
		if !ok {
			return FilterSpec{}, fmt.Errorf("invalid log filter %q: unknown component %q (expected tg, cli, app, atproto, tangled, knot, spindle, git, http, or indigo)", raw, strings.TrimSpace(target))
		}
		level, err := parseLevel(levelStr)
		if err != nil {
			return FilterSpec{}, fmt.Errorf("invalid log filter %q: %w", raw, err)
		}
		spec.components[canonical] = level
	}
	return spec, nil
}

func parseLevel(raw string) (slog.Level, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "trace":
		return LevelTrace, nil
	case "debug":
		return slog.LevelDebug, nil
	case "info":
		return slog.LevelInfo, nil
	case "warn", "warning":
		return slog.LevelWarn, nil
	case "error":
		return slog.LevelError, nil
	case "off", "none":
		return LevelOff, nil
	default:
		return slog.LevelError, fmt.Errorf("unknown log level %q (expected trace, debug, info, warn, error, or off)", strings.TrimSpace(raw))
	}
}

// EffectiveVerbosity combines Verbosity and Debug (--debug ensures at least level 2).
func (c Config) EffectiveVerbosity() int {
	v := max(c.Verbosity, 0)
	if c.Debug && v < 2 {
		v = 2
	}
	return v
}

// New builds component-scoped redacting loggers writing to out.
//
// Graduated levels mirror the official tangled CLI:
//   - level 0 (default): ERROR everywhere (or TG_LOG filter if set)
//   - level 1 (--verbose): INFO for indigo/http, DEBUG for tg components
//   - level 2 (--verbose=2 / --debug): DEBUG for indigo/http, TRACE for tg components
//   - level 3+ (--verbose=3): TRACE everywhere (including redacted HTTP body previews)
//
// When both Filter (TG_LOG) and verbosity > 0 are set, the graduated verbosity
// levels take precedence for tg, http, and indigo.
func New(out io.Writer, cfg Config) (*Loggers, error) {
	if out == nil {
		out = io.Discard
	}
	spec, err := ParseFilter(cfg.Filter)
	if err != nil {
		return nil, err
	}
	levels := resolveLevels(spec, cfg.EffectiveVerbosity())

	newLogger := func(component string, addComponentAttr bool) *slog.Logger {
		lvl := levels[component]
		handler := NewRedactingHandler(out, lvl)
		logger := slog.New(handler)
		if addComponentAttr {
			logger = logger.With("component", component)
		}
		return logger
	}

	return &Loggers{
		Default: newLogger("indigo", false),
		CLI:     newLogger("cli", true),
		App:     newLogger("app", true),
		ATProto: newLogger("atproto", true),
		Tangled: newLogger("tangled", true),
		Knot:    newLogger("knot", true),
		Spindle: newLogger("spindle", true),
		Git:     newLogger("git", true),
		HTTP:    newLogger("http", true),
		levels:  levels,
	}, nil
}

func resolveLevels(spec FilterSpec, verbosity int) map[string]slog.Level {
	base := slog.LevelError
	if spec.hasDefault {
		base = spec.defaultLevel
	}
	levels := make(map[string]slog.Level, len(tgSubcomponents)+2)
	for _, name := range tgSubcomponents {
		levels[name] = base
	}
	levels["http"] = base
	levels["indigo"] = base

	if tgLevel, ok := spec.components["tg"]; ok {
		for _, name := range tgSubcomponents {
			levels[name] = tgLevel
		}
		levels["http"] = tgLevel
	}
	for name, level := range spec.components {
		if name == "tg" {
			continue
		}
		levels[name] = level
	}

	if verbosity <= 0 {
		return levels
	}

	var tgLevel, httpLevel, indigoLevel slog.Level
	switch verbosity {
	case 1:
		tgLevel = slog.LevelDebug
		httpLevel = slog.LevelInfo
		indigoLevel = slog.LevelInfo
	case 2:
		tgLevel = LevelTrace
		httpLevel = slog.LevelDebug
		indigoLevel = slog.LevelDebug
	default:
		tgLevel = LevelTrace
		httpLevel = LevelTrace
		indigoLevel = LevelTrace
	}

	for _, name := range tgSubcomponents {
		levels[name] = tgLevel
	}
	levels["http"] = httpLevel
	levels["indigo"] = indigoLevel
	return levels
}

// Level returns the configured slog.Level for a component.
func (l *Loggers) Level(component string) slog.Level {
	if l == nil {
		return slog.LevelError
	}
	canonical := validComponents[strings.ToLower(strings.TrimSpace(component))]
	if canonical == "" || canonical == "tg" {
		canonical = "app"
	}
	if lvl, ok := l.levels[canonical]; ok {
		return lvl
	}
	return slog.LevelError
}

// NewDefaultErrorLogger returns a redacting ERROR-level logger writing to out.
func NewDefaultErrorLogger(out io.Writer) *slog.Logger {
	if out == nil {
		out = io.Discard
	}
	return slog.New(NewRedactingHandler(out, slog.LevelError))
}
