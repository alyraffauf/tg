package cli

import (
	"fmt"
	"image/color"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"

	"charm.land/lipgloss/v2"
)

type colorMode string

const (
	colorAuto   colorMode = "auto"
	colorAlways colorMode = "always"
	colorNever  colorMode = "never"
)

type hyperlinksMode string

const (
	hyperlinksAuto   hyperlinksMode = "auto"
	hyperlinksAlways hyperlinksMode = "always"
	hyperlinksNever  hyperlinksMode = "never"
)

type graphicsMode string

const (
	graphicsAuto  graphicsMode = "auto"
	graphicsKitty graphicsMode = "kitty"
	graphicsNone  graphicsMode = "none"
)

type styleColor struct {
	set       bool
	isDefault bool
	color     color.Color
}

type styleSpec struct {
	fg            styleColor
	bg            styleColor
	bold          *bool
	dim           *bool
	italic        *bool
	underline     *bool
	reverse       *bool
	strikethrough *bool
}

func (s styleSpec) apply(base lipgloss.Style) lipgloss.Style {
	style := base
	if s.fg.set {
		if s.fg.isDefault {
			style = style.UnsetForeground()
		} else {
			style = style.Foreground(s.fg.color)
		}
	}
	if s.bg.set {
		if s.bg.isDefault {
			style = style.UnsetBackground()
		} else {
			style = style.Background(s.bg.color)
		}
	}
	if s.bold != nil {
		style = style.Bold(*s.bold)
	}
	if s.dim != nil {
		style = style.Faint(*s.dim)
	}
	if s.italic != nil {
		style = style.Italic(*s.italic)
	}
	if s.underline != nil {
		style = style.Underline(*s.underline)
	}
	if s.reverse != nil {
		style = style.Reverse(*s.reverse)
	}
	if s.strikethrough != nil {
		style = style.Strikethrough(*s.strikethrough)
	}
	return style
}

type terminalConfig struct {
	Color      colorMode
	Hyperlinks hyperlinksMode
	Graphics   graphicsMode
	Colors     map[string]styleSpec
}

func defaultTerminalConfig() terminalConfig {
	return terminalConfig{
		Color:      colorAuto,
		Hyperlinks: hyperlinksAuto,
		Graphics:   graphicsAuto,
	}
}

var (
	terminalConfigMu     sync.RWMutex
	activeTerminalConfig = defaultTerminalConfig()
)

func getTerminalConfig() terminalConfig {
	terminalConfigMu.RLock()
	defer terminalConfigMu.RUnlock()
	return activeTerminalConfig
}

func setTerminalConfig(cfg terminalConfig) terminalConfig {
	if cfg.Color == "" {
		cfg.Color = colorAuto
	}
	if cfg.Hyperlinks == "" {
		cfg.Hyperlinks = hyperlinksAuto
	}
	if cfg.Graphics == "" {
		cfg.Graphics = graphicsAuto
	}
	if cfg.Colors != nil {
		cfg.Colors = maps.Clone(cfg.Colors)
	}
	terminalConfigMu.Lock()
	prev := activeTerminalConfig
	activeTerminalConfig = cfg
	terminalConfigMu.Unlock()
	return prev
}

func parseColorMode(raw string) (colorMode, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", string(colorAuto):
		return colorAuto, nil
	case string(colorAlways):
		return colorAlways, nil
	case string(colorNever):
		return colorNever, nil
	default:
		return "", fmt.Errorf("invalid ui.color %q: expected auto, always, or never", raw)
	}
}

func parseHyperlinksMode(raw string) (hyperlinksMode, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", string(hyperlinksAuto):
		return hyperlinksAuto, nil
	case string(hyperlinksAlways):
		return hyperlinksAlways, nil
	case string(hyperlinksNever):
		return hyperlinksNever, nil
	default:
		return "", fmt.Errorf("invalid ui.hyperlinks %q: expected auto, always, or never", raw)
	}
}

func parseGraphicsMode(raw string) (graphicsMode, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", string(graphicsAuto):
		return graphicsAuto, nil
	case string(graphicsKitty):
		return graphicsKitty, nil
	case string(graphicsNone):
		return graphicsNone, nil
	default:
		return "", fmt.Errorf("invalid ui.graphics %q: expected auto, kitty, or none", raw)
	}
}

var supportedStyleKeys = map[string]struct{}{
	"heading":          {},
	"title":            {},
	"bold":             {},
	"identifier":       {},
	"id":               {},
	"muted":            {},
	"punct":            {},
	"subtle":           {},
	"rest":             {},
	"rule":             {},
	"accent":           {},
	"prefix":           {},
	"active":           {},
	"warning":          {},
	"warning heading":  {},
	"error":            {},
	"error heading":    {},
	"link":             {},
	"hyperlink":        {},
	"directory":        {},
	"commit":           {},
	"commit-hash":      {},
	"symlink":          {},
	"submodule":        {},
	"state open":       {},
	"state closed":     {},
	"state merged":     {},
	"state draft":      {},
	"status success":   {},
	"status failed":    {},
	"status timeout":   {},
	"status running":   {},
	"status pending":   {},
	"status blocked":   {},
	"status cancelled": {},
	"json key":         {},
	"json string":      {},
	"json number":      {},
	"json bool":        {},
	"json null":        {},
	"json punct":       {},
	"diff header":      {},
	"diff hunk":        {},
	"diff added":       {},
	"diff removed":     {},
}

func normalizeStyleKey(raw string) string {
	return strings.Join(strings.Fields(strings.ToLower(raw)), " ")
}

//nolint:forbidigo // Viper exposes untyped config maps for [colors]
func parseColorOverrides(raw map[string]any) (map[string]styleSpec, error) {
	if len(raw) == 0 {
		return map[string]styleSpec{}, nil
	}
	keys := make([]string, 0, len(raw))
	for k := range raw {
		keys = append(keys, k)
	}
	slices.Sort(keys)

	resolved := make(map[string]styleSpec, len(raw))
	for _, key := range keys {
		normalized := normalizeStyleKey(key)
		if normalized == "" {
			return nil, fmt.Errorf("invalid style key colors.%q: key must not be empty", key)
		}
		spec, err := parseStyleSpec(key, raw[key])
		if err != nil {
			return nil, err
		}
		if _, ok := supportedStyleKeys[normalized]; ok {
			resolved[normalized] = spec
		}
	}
	return resolved, nil
}

//nolint:forbidigo // TOML config tables expose untyped values for [colors] entries
func parseStyleSpec(key string, raw any) (styleSpec, error) {
	if value, ok := raw.(string); ok {
		fg, err := parseConfigColor(value)
		if err != nil {
			return styleSpec{}, fmt.Errorf("invalid color for colors.%q: %w", key, err)
		}
		return styleSpec{fg: fg}, nil
	}
	if table, ok := asConfigTable(raw); ok {
		return parseStyleTable(key, table)
	}
	return styleSpec{}, fmt.Errorf("invalid style for colors.%q: expected a color string or style table", key)
}

//nolint:forbidigo // Viper exposes untyped table entries for [colors] style tables
func parseStyleTable(key string, table map[string]any) (styleSpec, error) {
	var spec styleSpec
	fields := make([]string, 0, len(table))
	for field := range table {
		fields = append(fields, field)
	}
	slices.Sort(fields)

	for _, field := range fields {
		if err := applyStyleTableField(&spec, key, field, table[field]); err != nil {
			return styleSpec{}, err
		}
	}
	return spec, nil
}

//nolint:forbidigo // Viper exposes untyped style table field values
func applyStyleTableField(spec *styleSpec, key, field string, rawValue any) error {
	name := strings.ToLower(strings.TrimSpace(field))
	switch name {
	case "fg":
		parsed, err := parseColorField(key, "fg", rawValue)
		if err != nil {
			return err
		}
		spec.fg = parsed
		return nil
	case "bg":
		parsed, err := parseColorField(key, "bg", rawValue)
		if err != nil {
			return err
		}
		spec.bg = parsed
		return nil
	}
	boolTargets := map[string]**bool{
		"bold":          &spec.bold,
		"dim":           &spec.dim,
		"italic":        &spec.italic,
		"underline":     &spec.underline,
		"reverse":       &spec.reverse,
		"strikethrough": &spec.strikethrough,
	}
	target, ok := boolTargets[name]
	if !ok {
		return fmt.Errorf("unknown style attribute %q in colors.%q", field, key)
	}
	val, err := parseBoolField(key, name, rawValue)
	if err != nil {
		return err
	}
	*target = val
	return nil
}

//nolint:forbidigo // Viper exposes untyped style table field values
func parseColorField(key, field string, raw any) (styleColor, error) {
	str, ok := raw.(string)
	if !ok {
		return styleColor{}, fmt.Errorf("invalid %s for colors.%q: expected a color string", field, key)
	}
	parsed, err := parseConfigColor(str)
	if err != nil {
		return styleColor{}, fmt.Errorf("invalid %s for colors.%q: %w", field, key, err)
	}
	return parsed, nil
}

//nolint:forbidigo // Viper exposes untyped style table field values
func parseBoolField(key, field string, raw any) (*bool, error) {
	val, ok := raw.(bool)
	if !ok {
		return nil, fmt.Errorf("invalid %s for colors.%q: expected a boolean", field, key)
	}
	return &val, nil
}

func parseConfigColor(raw string) (styleColor, error) {
	trimmed := strings.TrimSpace(raw)
	lower := strings.ToLower(trimmed)
	if lower == "default" {
		return styleColor{set: true, isDefault: true}, nil
	}
	if strings.HasPrefix(trimmed, "#") {
		rgba, ok := parseHexColor(trimmed)
		if !ok {
			return styleColor{}, fmt.Errorf("%q is not a valid color", raw)
		}
		return styleColor{set: true, color: rgba}, nil
	}
	if num, ok := strings.CutPrefix(lower, "ansi-color-"); ok {
		index, err := strconv.Atoi(num)
		if err != nil || index < 0 || index > 255 {
			return styleColor{}, fmt.Errorf("%q is not a valid color", raw)
		}
		return styleColor{set: true, color: lipgloss.Color(strconv.Itoa(index))}, nil
	}
	if named, ok := parseNamedANSIColor(lower); ok {
		return styleColor{set: true, color: named}, nil
	}
	return styleColor{}, fmt.Errorf("%q is not a valid color", raw)
}

var namedANSIColors = map[string]color.Color{
	"black":          lipgloss.Black,
	"red":            lipgloss.Red,
	"green":          lipgloss.Green,
	"yellow":         lipgloss.Yellow,
	"blue":           lipgloss.Blue,
	"magenta":        lipgloss.Magenta,
	"cyan":           lipgloss.Cyan,
	"white":          lipgloss.White,
	"bright black":   lipgloss.BrightBlack,
	"bright red":     lipgloss.BrightRed,
	"bright green":   lipgloss.BrightGreen,
	"bright yellow":  lipgloss.BrightYellow,
	"bright blue":    lipgloss.BrightBlue,
	"bright magenta": lipgloss.BrightMagenta,
	"bright cyan":    lipgloss.BrightCyan,
	"bright white":   lipgloss.BrightWhite,
}

func parseNamedANSIColor(name string) (color.Color, bool) {
	c, ok := namedANSIColors[strings.Join(strings.Fields(name), " ")]
	return c, ok
}
