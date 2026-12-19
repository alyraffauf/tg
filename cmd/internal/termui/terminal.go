package termui

import (
	"context"
	"errors"
	"fmt"
	"image/color"
	"io"
	"maps"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode"

	"charm.land/lipgloss/v2"
	xterm "github.com/charmbracelet/x/term"
	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/base16"
)

const (
	ThemeDefault = "default"
	ThemeBase16  = "base16"
)

type colorMode string

const (
	ColorAuto   colorMode = "auto"
	ColorAlways colorMode = "always"
	ColorNever  colorMode = "never"
)

type hyperlinksMode string

const (
	HyperlinksAuto   hyperlinksMode = "auto"
	HyperlinksAlways hyperlinksMode = "always"
	HyperlinksNever  hyperlinksMode = "never"
)

type graphicsMode string

const (
	GraphicsAuto   graphicsMode = "auto"
	graphicsKitty  graphicsMode = "kitty"
	graphicsStatic graphicsMode = "static"
	GraphicsNone   graphicsMode = "none"
)

type StyleColor struct {
	Set       bool
	isDefault bool
	Color     color.Color
}

type StyleSpec struct {
	Fg            StyleColor
	bg            StyleColor
	bold          *bool
	dim           *bool
	italic        *bool
	underline     *bool
	reverse       *bool
	strikethrough *bool
}

func (s StyleSpec) apply(base lipgloss.Style) lipgloss.Style {
	style := base
	if s.Fg.Set {
		if s.Fg.isDefault {
			style = style.UnsetForeground()
		} else {
			style = style.Foreground(s.Fg.Color)
		}
	}
	if s.bg.Set {
		if s.bg.isDefault {
			style = style.UnsetBackground()
		} else {
			style = style.Background(s.bg.Color)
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

type TerminalConfig struct {
	Color      colorMode
	Hyperlinks hyperlinksMode
	Graphics   graphicsMode
	Theme      string
	Base16     *base16.Palette
	Colors     map[string]StyleSpec
}

func DefaultTerminalConfig() TerminalConfig {
	return TerminalConfig{
		Color:      ColorAuto,
		Hyperlinks: HyperlinksAuto,
		Graphics:   GraphicsAuto,
		Theme:      ThemeDefault,
	}
}

var (
	terminalConfigMu     sync.RWMutex
	activeTerminalConfig = DefaultTerminalConfig()
)

func GetTerminalConfig() TerminalConfig {
	terminalConfigMu.RLock()
	defer terminalConfigMu.RUnlock()
	return activeTerminalConfig
}

func SetTerminalConfig(cfg TerminalConfig) TerminalConfig {
	if cfg.Color == "" {
		cfg.Color = ColorAuto
	}
	if cfg.Hyperlinks == "" {
		cfg.Hyperlinks = HyperlinksAuto
	}
	if cfg.Graphics == "" {
		cfg.Graphics = GraphicsAuto
	}
	if cfg.Theme == "" {
		cfg.Theme = ThemeDefault
	}
	if cfg.Base16 != nil {
		cloned := *cfg.Base16
		cfg.Base16 = &cloned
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

func ParseColorMode(raw string) (colorMode, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", string(ColorAuto):
		return ColorAuto, nil
	case string(ColorAlways):
		return ColorAlways, nil
	case string(ColorNever):
		return ColorNever, nil
	default:
		return "", fmt.Errorf("invalid ui.color %q: expected auto, always, or never", raw)
	}
}

func parseHyperlinksMode(raw string) (hyperlinksMode, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", string(HyperlinksAuto):
		return HyperlinksAuto, nil
	case string(HyperlinksAlways):
		return HyperlinksAlways, nil
	case string(HyperlinksNever):
		return HyperlinksNever, nil
	default:
		return "", fmt.Errorf("invalid ui.hyperlinks %q: expected auto, always, or never", raw)
	}
}

func parseGraphicsMode(raw string) (graphicsMode, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", string(GraphicsAuto):
		return GraphicsAuto, nil
	case string(graphicsKitty):
		return graphicsKitty, nil
	case string(graphicsStatic):
		return graphicsStatic, nil
	case string(GraphicsNone):
		return GraphicsNone, nil
	default:
		return "", fmt.Errorf("invalid ui.graphics %q: expected auto, kitty, static, or none", raw)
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
func parseColorOverrides(raw map[string]any, b16 *base16.Palette) (map[string]StyleSpec, error) {
	if len(raw) == 0 {
		return map[string]StyleSpec{}, nil
	}
	keys := make([]string, 0, len(raw))
	for k := range raw {
		keys = append(keys, k)
	}
	slices.Sort(keys)

	resolved := make(map[string]StyleSpec, len(raw))
	for _, key := range keys {
		normalized := normalizeStyleKey(key)
		if normalized == "" {
			return nil, fmt.Errorf("invalid style key colors.%q: key must not be empty", key)
		}
		spec, err := parseStyleSpec(key, raw[key], b16)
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
func parseStyleSpec(key string, raw any, b16 *base16.Palette) (StyleSpec, error) {
	if value, ok := raw.(string); ok {
		fg, err := parseConfigColorWithPalette(value, b16)
		if err != nil {
			return StyleSpec{}, fmt.Errorf("invalid color for colors.%q: %w", key, err)
		}
		return StyleSpec{Fg: fg}, nil
	}
	if table, ok := asConfigTable(raw); ok {
		return parseStyleTable(key, table, b16)
	}
	return StyleSpec{}, fmt.Errorf("invalid style for colors.%q: expected a color string or style table", key)
}

//nolint:forbidigo // Viper exposes untyped table entries for [colors] style tables
func parseStyleTable(key string, table map[string]any, b16 *base16.Palette) (StyleSpec, error) {
	var spec StyleSpec
	fields := make([]string, 0, len(table))
	for field := range table {
		fields = append(fields, field)
	}
	slices.Sort(fields)

	for _, field := range fields {
		if err := applyStyleTableField(&spec, key, field, table[field], b16); err != nil {
			return StyleSpec{}, err
		}
	}
	return spec, nil
}

//nolint:forbidigo // Viper exposes untyped style table field values
func applyStyleTableField(spec *StyleSpec, key, field string, rawValue any, b16 *base16.Palette) error {
	name := strings.ToLower(strings.TrimSpace(field))
	switch name {
	case "fg":
		parsed, err := parseColorField(key, "fg", rawValue, b16)
		if err != nil {
			return err
		}
		spec.Fg = parsed
		return nil
	case "bg":
		parsed, err := parseColorField(key, "bg", rawValue, b16)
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
func parseColorField(key, field string, raw any, b16 *base16.Palette) (StyleColor, error) {
	str, ok := raw.(string)
	if !ok {
		return StyleColor{}, fmt.Errorf("invalid %s for colors.%q: expected a color string", field, key)
	}
	parsed, err := parseConfigColorWithPalette(str, b16)
	if err != nil {
		return StyleColor{}, fmt.Errorf("invalid %s for colors.%q: %w", field, key, err)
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

func parseConfigColor(raw string) (StyleColor, error) {
	return parseConfigColorWithPalette(raw, nil)
}

func parseConfigColorWithPalette(raw string, b16 *base16.Palette) (StyleColor, error) {
	trimmed := strings.TrimSpace(raw)
	lower := strings.ToLower(trimmed)
	if lower == "default" {
		return StyleColor{Set: true, isDefault: true}, nil
	}
	if _, ok := base16.SlotIndex(lower); ok {
		if b16 == nil {
			return StyleColor{}, fmt.Errorf("%q requires a base16 theme", raw)
		}
		c, _ := b16.Slot(lower)
		return StyleColor{Set: true, Color: c}, nil
	}
	if strings.HasPrefix(trimmed, "#") {
		rgba, ok := parseHexColor(trimmed)
		if !ok {
			return StyleColor{}, fmt.Errorf("%q is not a valid color", raw)
		}
		return StyleColor{Set: true, Color: rgba}, nil
	}
	if num, ok := strings.CutPrefix(lower, "ansi-color-"); ok {
		index, err := strconv.Atoi(num)
		if err != nil || index < 0 || index > 255 {
			return StyleColor{}, fmt.Errorf("%q is not a valid color", raw)
		}
		return StyleColor{Set: true, Color: lipgloss.Color(strconv.Itoa(index))}, nil
	}
	if named, ok := parseNamedANSIColor(lower); ok {
		return StyleColor{Set: true, Color: named}, nil
	}
	return StyleColor{}, fmt.Errorf("%q is not a valid color", raw)
}

var NamedANSIColors = map[string]color.Color{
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
	c, ok := NamedANSIColors[strings.Join(strings.Fields(name), " ")]
	return c, ok
}

type interactiveMode string

const (
	InteractiveAuto   interactiveMode = "auto"
	InteractiveAlways interactiveMode = "always"
	InteractiveNever  interactiveMode = "never"
)

// ProgramSpec represents an executable name and its parsed arguments.
type ProgramSpec struct {
	Name string
	Args []string
}

func (p ProgramSpec) IsEmpty() bool {
	return p.Name == ""
}

func (p ProgramSpec) String() string {
	if p.Name == "" {
		return ""
	}
	parts := make([]string, 0, 1+len(p.Args))
	parts = append(parts, formatShellWord(p.Name))
	for _, arg := range p.Args {
		parts = append(parts, formatShellWord(arg))
	}
	return strings.Join(parts, " ")
}

func (p ProgramSpec) CommandContext(ctx context.Context, extraArgs ...string) *exec.Cmd {
	args := make([]string, 0, len(p.Args)+len(extraArgs))
	args = append(args, p.Args...)
	args = append(args, extraArgs...)
	//nolint:gosec // executes user-configured pager or editor command directly without a shell
	return exec.CommandContext(ctx, p.Name, args...)
}

type PagerConfig struct {
	implicit bool
	Program  ProgramSpec
	Disabled bool
}

func (p PagerConfig) Enabled() bool {
	return !p.Disabled && !p.Program.IsEmpty()
}

func defaultPagerConfig() PagerConfig {
	return PagerConfig{
		implicit: true,
		Program: ProgramSpec{
			Name: "less",
			Args: []string{"-FRX"},
		},
	}
}

func DisabledPagerConfig() PagerConfig {
	return PagerConfig{Disabled: true}
}

type UISettings struct {
	Pager             PagerConfig
	DiffPager         PagerConfig
	DiffPagerExplicit bool
	Editor            ProgramSpec
	EditorExplicit    bool
	Interactive       interactiveMode
}

type uiSettingsContextKey struct{}

func WithUISettings(ctx context.Context, ui UISettings) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, uiSettingsContextKey{}, ui)
}

func UISettingsFromCommand(cmd *cobra.Command) UISettings {
	if cmd != nil && cmd.Context() != nil {
		if ui, ok := cmd.Context().Value(uiSettingsContextKey{}).(UISettings); ok {
			return ui
		}
	}
	ui, err := resolveUISettings(configFileUIValues{}, flagSettingsFromCommand(cmd))
	if err != nil {
		return UISettings{
			Pager:       defaultPagerConfig(),
			DiffPager:   defaultPagerConfig(),
			Interactive: InteractiveAuto,
		}
	}
	return ui
}

func flagSettingsFromCommand(cmd *cobra.Command) FlagSettings {
	if cmd == nil {
		return FlagSettings{}
	}
	flags := cmd.Flags()
	var resolved FlagSettings
	if flag := flags.Lookup("pager"); flag != nil && flag.Changed {
		resolved.Pager, _ = flags.GetString("pager")
		resolved.PagerSet = true
	}
	if flag := flags.Lookup("diff-pager"); flag != nil && flag.Changed {
		resolved.DiffPager, _ = flags.GetString("diff-pager")
		resolved.DiffPagerSet = true
	}
	if flag := flags.Lookup("no-pager"); flag != nil && flag.Changed {
		resolved.NoPager, _ = flags.GetBool("no-pager")
		resolved.NoPagerSet = true
	}
	if flag := flags.Lookup("editor"); flag != nil && flag.Changed {
		resolved.Editor, _ = flags.GetString("editor")
		resolved.EditorSet = true
	}
	if flag := flags.Lookup("interactive"); flag != nil && flag.Changed {
		resolved.Interactive, _ = flags.GetString("interactive")
		resolved.InteractiveSet = true
	}
	if flag := flags.Lookup("non-interactive"); flag != nil && flag.Changed {
		resolved.NonInteractive, _ = flags.GetBool("non-interactive")
		resolved.NonInteractiveSet = true
	}
	return resolved
}

type ConfigRawValue struct {
	//nolint:forbidigo // holds raw Viper TOML value (bool, string, or []any) until typed parsing
	value any
	set   bool
}

type configFileUIValues struct {
	pager       ConfigRawValue
	diffPager   ConfigRawValue
	editor      ConfigRawValue
	interactive ConfigRawValue
}

func standardEnvUIValues() configFileUIValues {
	var ui configFileUIValues
	if value, ok := LookupEnv("PAGER"); ok {
		ui.pager = ConfigRawValue{value: value, set: true}
	}
	if value, ok := LookupEnv("VISUAL"); ok && strings.TrimSpace(value) != "" {
		ui.editor = ConfigRawValue{value: value, set: true}
	} else if value, ok := LookupEnv("EDITOR"); ok && strings.TrimSpace(value) != "" {
		ui.editor = ConfigRawValue{value: value, set: true}
	}
	return ui
}

func applyTGEnvUIValues(ui *configFileUIValues) {
	if value, ok := LookupEnv("TG_PAGER"); ok {
		ui.pager = ConfigRawValue{value: value, set: true}
	}
	if value, ok := LookupEnv("TG_DIFF_PAGER"); ok {
		ui.diffPager = ConfigRawValue{value: value, set: true}
	}
	if value, ok := LookupEnv("TG_EDITOR"); ok && strings.TrimSpace(value) != "" {
		ui.editor = ConfigRawValue{value: value, set: true}
	}
	if value, ok := LookupEnv("TG_INTERACTIVE"); ok && strings.TrimSpace(value) != "" {
		ui.interactive = ConfigRawValue{value: value, set: true}
	}
}

func applyTableUIValues(ui *configFileUIValues, table configTable) {
	if v, ok := lookupTableUIValue(table, "pager"); ok {
		ui.pager = ConfigRawValue{value: v, set: true}
	}
	if v, ok := lookupTableUIValue(table, "diff-pager"); ok {
		ui.diffPager = ConfigRawValue{value: v, set: true}
	}
	if v, ok := lookupTableUIValue(table, "editor"); ok {
		ui.editor = ConfigRawValue{value: v, set: true}
	}
	if v, ok := lookupTableUIValue(table, "interactive"); ok {
		ui.interactive = ConfigRawValue{value: v, set: true}
	}
}

func lookupTableUIValue(table configTable, key string) (configValue, bool) {
	if v, ok := lookupTableKeyCaseInsensitive(table, key); ok {
		return v, true
	}
	if uiRaw, ok := lookupTableKeyCaseInsensitive(table, "ui"); ok {
		if uiTable, isTable := asConfigTable(uiRaw); isTable {
			return lookupTableKeyCaseInsensitive(uiTable, key)
		}
	}
	return nil, false
}

func lookupTableKeyCaseInsensitive(table configTable, key string) (configValue, bool) {
	if v, ok := table[key]; ok {
		return v, true
	}
	for k, v := range table {
		if strings.EqualFold(k, key) {
			return v, true
		}
	}
	return nil, false
}

func applyOverrideUIValue(ui *configFileUIValues, path []string, value configValue) {
	var key string
	switch len(path) {
	case 1:
		key = strings.ToLower(path[0])
	case 2:
		if !strings.EqualFold(path[0], "ui") {
			return
		}
		key = strings.ToLower(path[1])
	default:
		return
	}
	switch key {
	case "pager":
		ui.pager = ConfigRawValue{value: value, set: true}
	case "diff-pager":
		ui.diffPager = ConfigRawValue{value: value, set: true}
	case "editor":
		ui.editor = ConfigRawValue{value: value, set: true}
	case "interactive":
		ui.interactive = ConfigRawValue{value: value, set: true}
	}
}

func resolveUISettings(fileValues configFileUIValues, flags FlagSettings) (UISettings, error) {
	layered := standardEnvUIValues()
	if fileValues.pager.set {
		layered.pager = fileValues.pager
	}
	if fileValues.diffPager.set {
		layered.diffPager = fileValues.diffPager
	}
	if fileValues.editor.set {
		layered.editor = fileValues.editor
	}
	if fileValues.interactive.set {
		layered.interactive = fileValues.interactive
	}
	applyTGEnvUIValues(&layered)
	return resolveUISettingsLayered(layered, flags)
}

func resolveUISettingsLayered(values configFileUIValues, flags FlagSettings) (UISettings, error) {
	var pager, diffPager PagerConfig
	var diffPagerExplicit bool
	if flags.NoPager {
		pager = DisabledPagerConfig()
		diffPager = DisabledPagerConfig()
	} else {
		var err error
		pager, err = resolvePagerSetting(values.pager, flags)
		if err != nil {
			return UISettings{}, err
		}
		diffPager, err = resolveDiffPagerSetting(pager, values.diffPager, flags)
		if err != nil {
			return UISettings{}, err
		}
		diffPagerExplicit = values.diffPager.set || flags.DiffPagerSet
	}

	editorSpec, editorExplicit, err := ResolveEditorSetting(values.editor, flags)
	if err != nil {
		return UISettings{}, err
	}

	interactive, err := resolveInteractiveSetting(values.interactive, flags)
	if err != nil {
		return UISettings{}, err
	}

	return UISettings{
		Pager:             pager,
		DiffPager:         diffPager,
		DiffPagerExplicit: diffPagerExplicit,
		Editor:            editorSpec,
		EditorExplicit:    editorExplicit,
		Interactive:       interactive,
	}, nil
}

func resolvePagerSetting(raw ConfigRawValue, flags FlagSettings) (PagerConfig, error) {
	if flags.PagerSet {
		raw = ConfigRawValue{value: flags.Pager, set: true}
	}
	if !raw.set {
		return defaultPagerConfig(), nil
	}
	return parsePagerValue(raw.value, "pager")
}

func resolveDiffPagerSetting(inherited PagerConfig, raw ConfigRawValue, flags FlagSettings) (PagerConfig, error) {
	if flags.DiffPagerSet {
		raw = ConfigRawValue{value: flags.DiffPager, set: true}
	}
	if !raw.set {
		return inherited, nil
	}
	return parsePagerValue(raw.value, "diff-pager")
}

func ResolveEditorSetting(raw ConfigRawValue, flags FlagSettings) (ProgramSpec, bool, error) {
	if flags.EditorSet {
		raw = ConfigRawValue{value: flags.Editor, set: true}
	}
	if !raw.set {
		return ProgramSpec{}, false, nil
	}
	spec, err := ParseEditorValue(raw.value)
	if err != nil {
		return ProgramSpec{}, false, err
	}
	return spec, true, nil
}

func resolveInteractiveSetting(raw ConfigRawValue, flags FlagSettings) (interactiveMode, error) {
	if flags.NonInteractive {
		if flags.InteractiveSet {
			parsed, err := parseInteractiveMode(flags.Interactive)
			if err != nil {
				return "", err
			}
			if parsed != InteractiveNever {
				return "", errors.New("--interactive and --non-interactive cannot be used together")
			}
		}
		return InteractiveNever, nil
	}
	if flags.InteractiveSet {
		raw = ConfigRawValue{value: flags.Interactive, set: true}
	}
	if !raw.set {
		return InteractiveAuto, nil
	}
	return parseInteractiveMode(raw.value)
}

//nolint:forbidigo // accepts raw Viper TOML value (bool, string, []string, or []any)
func parsePagerValue(raw any, name string) (PagerConfig, error) {
	switch value := raw.(type) {
	case bool:
		if !value {
			return DisabledPagerConfig(), nil
		}
		return defaultPagerConfig(), nil
	case string:
		trimmed := strings.TrimSpace(value)
		switch strings.ToLower(trimmed) {
		case "", "false":
			return DisabledPagerConfig(), nil
		case "true":
			return defaultPagerConfig(), nil
		}
		words, err := splitCommandLine(value)
		if err != nil {
			return PagerConfig{}, fmt.Errorf("invalid %s %q: %w", name, value, err)
		}
		return pagerFromWords(words, name)
	case []string:
		return pagerFromSlice(value, name)
	case []any:
		words, err := anySliceToStrings(value, name)
		if err != nil {
			return PagerConfig{}, err
		}
		return pagerFromSlice(words, name)
	default:
		return PagerConfig{}, fmt.Errorf("invalid %s %v: expected a boolean, command string, or string list", name, raw)
	}
}

func pagerFromSlice(words []string, name string) (PagerConfig, error) {
	if len(words) == 0 {
		return DisabledPagerConfig(), nil
	}
	if strings.TrimSpace(words[0]) == "" {
		return PagerConfig{}, fmt.Errorf("invalid %s: command name must not be empty", name)
	}
	return pagerFromWords(words, name)
}

func pagerFromWords(words []string, name string) (PagerConfig, error) {
	if len(words) == 0 {
		return DisabledPagerConfig(), nil
	}
	if strings.TrimSpace(words[0]) == "" {
		return PagerConfig{}, fmt.Errorf("invalid %s: command name must not be empty", name)
	}
	if words[0] == "cat" && len(words) == 1 {
		return DisabledPagerConfig(), nil
	}
	return PagerConfig{
		Program: ProgramSpec{
			Name: words[0],
			Args: words[1:],
		},
	}, nil
}

//nolint:forbidigo // accepts raw Viper TOML value (string, []string, or []any)
func ParseEditorValue(raw any) (ProgramSpec, error) {
	switch value := raw.(type) {
	case string:
		words, err := splitCommandLine(value)
		if err != nil {
			return ProgramSpec{}, fmt.Errorf("invalid editor %q: %w", value, err)
		}
		if len(words) == 0 || strings.TrimSpace(words[0]) == "" {
			return ProgramSpec{}, errors.New("invalid editor: command must not be empty")
		}
		return ProgramSpec{Name: words[0], Args: words[1:]}, nil
	case []string:
		if len(value) == 0 || strings.TrimSpace(value[0]) == "" {
			return ProgramSpec{}, errors.New("invalid editor: command must not be empty")
		}
		return ProgramSpec{Name: value[0], Args: append([]string(nil), value[1:]...)}, nil
	case []any:
		words, err := anySliceToStrings(value, "editor")
		if err != nil {
			return ProgramSpec{}, err
		}
		if len(words) == 0 || strings.TrimSpace(words[0]) == "" {
			return ProgramSpec{}, errors.New("invalid editor: command must not be empty")
		}
		return ProgramSpec{Name: words[0], Args: words[1:]}, nil
	default:
		return ProgramSpec{}, fmt.Errorf("invalid editor %v: expected a command string or string list", raw)
	}
}

//nolint:forbidigo // converts Viper TOML []any array into []string with type validation
func anySliceToStrings(items []any, name string) ([]string, error) {
	words := make([]string, 0, len(items))
	for _, item := range items {
		str, ok := item.(string)
		if !ok {
			return nil, fmt.Errorf("invalid %s: expected string list element, got %T", name, item)
		}
		words = append(words, str)
	}
	return words, nil
}

//nolint:forbidigo // accepts raw Viper TOML value for interactive mode validation
func parseInteractiveMode(raw any) (interactiveMode, error) {
	value, ok := raw.(string)
	if !ok {
		return "", fmt.Errorf("invalid interactive mode %v: expected auto, always, or never", raw)
	}
	switch strings.ToLower(strings.TrimSpace(value)) {
	case string(InteractiveAuto):
		return InteractiveAuto, nil
	case string(InteractiveAlways):
		return InteractiveAlways, nil
	case string(InteractiveNever):
		return InteractiveNever, nil
	default:
		return "", fmt.Errorf("invalid interactive mode %q: expected auto, always, or never", value)
	}
}

// splitCommandLine splits a POSIX-style command string into argv words,
// handling single quotes, double quotes, and backslash escapes without a shell.
func splitCommandLine(input string) ([]string, error) {
	var state commandLineSplitter
	for _, r := range input {
		state.consume(r)
	}
	return state.finish()
}

type commandLineSplitter struct {
	words    []string
	current  strings.Builder
	inWord   bool
	inSingle bool
	inDouble bool
	escaped  bool
}

func (s *commandLineSplitter) consume(r rune) {
	switch {
	case s.escaped:
		s.consumeEscaped(r)
	case s.inSingle:
		s.consumeSingle(r)
	case s.inDouble:
		s.consumeDouble(r)
	default:
		s.consumeUnquoted(r)
	}
}

func (s *commandLineSplitter) consumeEscaped(r rune) {
	if s.inDouble && r != '"' && r != '\\' && r != '$' && r != '`' && r != '\n' {
		s.current.WriteByte('\\')
	}
	if !s.inDouble || r != '\n' {
		s.current.WriteRune(r)
	}
	s.inWord = true
	s.escaped = false
}

func (s *commandLineSplitter) consumeSingle(r rune) {
	if r == '\'' {
		s.inSingle = false
		return
	}
	s.current.WriteRune(r)
}

func (s *commandLineSplitter) consumeDouble(r rune) {
	switch r {
	case '"':
		s.inDouble = false
	case '\\':
		s.escaped = true
	default:
		s.current.WriteRune(r)
	}
}

func (s *commandLineSplitter) consumeUnquoted(r rune) {
	switch {
	case r == '\\':
		s.escaped = true
		s.inWord = true
	case r == '\'':
		s.inSingle = true
		s.inWord = true
	case r == '"':
		s.inDouble = true
		s.inWord = true
	case unicode.IsSpace(r):
		if s.inWord {
			s.words = append(s.words, s.current.String())
			s.current.Reset()
			s.inWord = false
		}
	default:
		s.current.WriteRune(r)
		s.inWord = true
	}
}

func (s *commandLineSplitter) finish() ([]string, error) {
	switch {
	case s.escaped:
		return nil, errors.New("trailing backslash")
	case s.inSingle:
		return nil, errors.New("unclosed single quote")
	case s.inDouble:
		return nil, errors.New("unclosed double quote")
	}
	if s.inWord {
		s.words = append(s.words, s.current.String())
	}
	return s.words, nil
}

func formatShellWord(word string) string {
	if word == "" {
		return "''"
	}
	needsQuote := false
	for _, r := range word {
		if unicode.IsSpace(r) || strings.ContainsRune("'\"\\$&;|<>()[]*?`", r) {
			needsQuote = true
			break
		}
	}
	if !needsQuote {
		return word
	}
	return "'" + strings.ReplaceAll(word, "'", `'\''`) + "'"
}

func isDumbTerm() bool {
	termName, ok := LookupEnv("TERM")
	if !ok || strings.TrimSpace(termName) == "" {
		return true
	}
	return strings.EqualFold(strings.TrimSpace(termName), "dumb")
}

func CanPrompt(cmd *cobra.Command) bool {
	ui := UISettingsFromCommand(cmd)
	switch ui.Interactive {
	case InteractiveAlways:
		return true
	case InteractiveNever:
		return false
	case InteractiveAuto:
		if cmd == nil {
			return false
		}
		return IsTerminalInput(cmd.InOrStdin()) && IsTerminalWriter(cmd.ErrOrStderr())
	default:
		return false
	}
}

func checkInteractiveEditor(cmd *cobra.Command) error {
	ui := UISettingsFromCommand(cmd)
	switch ui.Interactive {
	case InteractiveAlways:
		return nil
	case InteractiveNever:
		return errors.New("cannot open editor in non-interactive mode")
	case InteractiveAuto:
		if cmd == nil || !IsTerminalInput(cmd.InOrStdin()) || !IsTerminalWriter(cmd.ErrOrStderr()) {
			return errors.New("cannot open editor without a terminal")
		}
		if isDumbTerm() && !ui.EditorExplicit {
			return errors.New("cannot open editor with TERM=dumb (set editor, VISUAL, or EDITOR)")
		}
		return nil
	default:
		return errors.New("cannot open editor in non-interactive mode")
	}
}

func RequireInteractiveEditor(cmd *cobra.Command, hint string) error {
	err := checkInteractiveEditor(cmd)
	if err == nil {
		return nil
	}
	return fmt.Errorf("%w; %s", err, hint)
}

var IsTerminalInput = func(input io.Reader) bool {
	file, ok := input.(*os.File)
	return ok && xterm.IsTerminal(file.Fd())
}
