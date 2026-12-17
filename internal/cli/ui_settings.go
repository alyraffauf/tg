package cli

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"unicode"

	"github.com/spf13/cobra"
)

type interactiveMode string

const (
	interactiveAuto   interactiveMode = "auto"
	interactiveAlways interactiveMode = "always"
	interactiveNever  interactiveMode = "never"
)

// programSpec represents an executable name and its parsed arguments.
type programSpec struct {
	Name string
	Args []string
}

func (p programSpec) isEmpty() bool {
	return p.Name == ""
}

func (p programSpec) String() string {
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

func (p programSpec) commandContext(ctx context.Context, extraArgs ...string) *exec.Cmd {
	args := make([]string, 0, len(p.Args)+len(extraArgs))
	args = append(args, p.Args...)
	args = append(args, extraArgs...)
	//nolint:gosec // executes user-configured pager or editor command directly without a shell
	return exec.CommandContext(ctx, p.Name, args...)
}

type pagerConfig struct {
	Program  programSpec
	Disabled bool
}

func (p pagerConfig) Enabled() bool {
	return !p.Disabled && !p.Program.isEmpty()
}

func defaultPagerConfig() pagerConfig {
	return pagerConfig{
		Program: programSpec{
			Name: "less",
			Args: []string{"-FRX"},
		},
	}
}

func disabledPagerConfig() pagerConfig {
	return pagerConfig{Disabled: true}
}

type uiSettings struct {
	Pager             pagerConfig
	DiffPager         pagerConfig
	DiffPagerExplicit bool
	Editor            programSpec
	EditorExplicit    bool
	Interactive       interactiveMode
}

type uiSettingsContextKey struct{}

func withUISettings(ctx context.Context, ui uiSettings) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, uiSettingsContextKey{}, ui)
}

func uiSettingsFromCommand(cmd *cobra.Command) uiSettings {
	if cmd != nil && cmd.Context() != nil {
		if ui, ok := cmd.Context().Value(uiSettingsContextKey{}).(uiSettings); ok {
			return ui
		}
	}
	ui, err := resolveUISettings(configFileUIValues{}, flagSettingsFromCommand(cmd))
	if err != nil {
		return uiSettings{
			Pager:       defaultPagerConfig(),
			DiffPager:   defaultPagerConfig(),
			Interactive: interactiveAuto,
		}
	}
	return ui
}

func flagSettingsFromCommand(cmd *cobra.Command) flagSettings {
	if cmd == nil {
		return flagSettings{}
	}
	flags := cmd.Flags()
	var resolved flagSettings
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

type configRawValue struct {
	//nolint:forbidigo // holds raw Viper TOML value (bool, string, or []any) until typed parsing
	value any
	set   bool
}

type configFileUIValues struct {
	pager       configRawValue
	diffPager   configRawValue
	editor      configRawValue
	interactive configRawValue
}

func standardEnvUIValues() configFileUIValues {
	var ui configFileUIValues
	if value, ok := lookupEnv("PAGER"); ok {
		ui.pager = configRawValue{value: value, set: true}
	}
	if value, ok := lookupEnv("VISUAL"); ok && strings.TrimSpace(value) != "" {
		ui.editor = configRawValue{value: value, set: true}
	} else if value, ok := lookupEnv("EDITOR"); ok && strings.TrimSpace(value) != "" {
		ui.editor = configRawValue{value: value, set: true}
	}
	return ui
}

func applyTGEnvUIValues(ui *configFileUIValues) {
	if value, ok := lookupEnv("TG_PAGER"); ok {
		ui.pager = configRawValue{value: value, set: true}
	}
	if value, ok := lookupEnv("TG_DIFF_PAGER"); ok {
		ui.diffPager = configRawValue{value: value, set: true}
	}
	if value, ok := lookupEnv("TG_EDITOR"); ok && strings.TrimSpace(value) != "" {
		ui.editor = configRawValue{value: value, set: true}
	}
	if value, ok := lookupEnv("TG_INTERACTIVE"); ok && strings.TrimSpace(value) != "" {
		ui.interactive = configRawValue{value: value, set: true}
	}
}

func applyTableUIValues(ui *configFileUIValues, table configTable) {
	if v, ok := lookupTableUIValue(table, "pager"); ok {
		ui.pager = configRawValue{value: v, set: true}
	}
	if v, ok := lookupTableUIValue(table, "diff-pager"); ok {
		ui.diffPager = configRawValue{value: v, set: true}
	}
	if v, ok := lookupTableUIValue(table, "editor"); ok {
		ui.editor = configRawValue{value: v, set: true}
	}
	if v, ok := lookupTableUIValue(table, "interactive"); ok {
		ui.interactive = configRawValue{value: v, set: true}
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
		ui.pager = configRawValue{value: value, set: true}
	case "diff-pager":
		ui.diffPager = configRawValue{value: value, set: true}
	case "editor":
		ui.editor = configRawValue{value: value, set: true}
	case "interactive":
		ui.interactive = configRawValue{value: value, set: true}
	}
}

func resolveUISettings(fileValues configFileUIValues, flags flagSettings) (uiSettings, error) {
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

func resolveUISettingsLayered(values configFileUIValues, flags flagSettings) (uiSettings, error) {
	var pager, diffPager pagerConfig
	var diffPagerExplicit bool
	if flags.NoPager {
		pager = disabledPagerConfig()
		diffPager = disabledPagerConfig()
	} else {
		var err error
		pager, err = resolvePagerSetting(values.pager, flags)
		if err != nil {
			return uiSettings{}, err
		}
		diffPager, err = resolveDiffPagerSetting(pager, values.diffPager, flags)
		if err != nil {
			return uiSettings{}, err
		}
		diffPagerExplicit = values.diffPager.set || flags.DiffPagerSet
	}

	editorSpec, editorExplicit, err := resolveEditorSetting(values.editor, flags)
	if err != nil {
		return uiSettings{}, err
	}

	interactive, err := resolveInteractiveSetting(values.interactive, flags)
	if err != nil {
		return uiSettings{}, err
	}

	return uiSettings{
		Pager:             pager,
		DiffPager:         diffPager,
		DiffPagerExplicit: diffPagerExplicit,
		Editor:            editorSpec,
		EditorExplicit:    editorExplicit,
		Interactive:       interactive,
	}, nil
}

func resolvePagerSetting(raw configRawValue, flags flagSettings) (pagerConfig, error) {
	if flags.PagerSet {
		raw = configRawValue{value: flags.Pager, set: true}
	}
	if !raw.set {
		return defaultPagerConfig(), nil
	}
	return parsePagerValue(raw.value, "pager")
}

func resolveDiffPagerSetting(inherited pagerConfig, raw configRawValue, flags flagSettings) (pagerConfig, error) {
	if flags.DiffPagerSet {
		raw = configRawValue{value: flags.DiffPager, set: true}
	}
	if !raw.set {
		return inherited, nil
	}
	return parsePagerValue(raw.value, "diff-pager")
}

func resolveEditorSetting(raw configRawValue, flags flagSettings) (programSpec, bool, error) {
	if flags.EditorSet {
		raw = configRawValue{value: flags.Editor, set: true}
	}
	if !raw.set {
		return programSpec{}, false, nil
	}
	spec, err := parseEditorValue(raw.value)
	if err != nil {
		return programSpec{}, false, err
	}
	return spec, true, nil
}

func resolveInteractiveSetting(raw configRawValue, flags flagSettings) (interactiveMode, error) {
	if flags.NonInteractive {
		if flags.InteractiveSet {
			parsed, err := parseInteractiveMode(flags.Interactive)
			if err != nil {
				return "", err
			}
			if parsed != interactiveNever {
				return "", errors.New("--interactive and --non-interactive cannot be used together")
			}
		}
		return interactiveNever, nil
	}
	if flags.InteractiveSet {
		raw = configRawValue{value: flags.Interactive, set: true}
	}
	if !raw.set {
		return interactiveAuto, nil
	}
	return parseInteractiveMode(raw.value)
}

//nolint:forbidigo // accepts raw Viper TOML value (bool, string, []string, or []any)
func parsePagerValue(raw any, name string) (pagerConfig, error) {
	switch value := raw.(type) {
	case bool:
		if !value {
			return disabledPagerConfig(), nil
		}
		return defaultPagerConfig(), nil
	case string:
		trimmed := strings.TrimSpace(value)
		switch strings.ToLower(trimmed) {
		case "", "false":
			return disabledPagerConfig(), nil
		case "true":
			return defaultPagerConfig(), nil
		}
		words, err := splitCommandLine(value)
		if err != nil {
			return pagerConfig{}, fmt.Errorf("invalid %s %q: %w", name, value, err)
		}
		return pagerFromWords(words, name)
	case []string:
		return pagerFromSlice(value, name)
	case []any:
		words, err := anySliceToStrings(value, name)
		if err != nil {
			return pagerConfig{}, err
		}
		return pagerFromSlice(words, name)
	default:
		return pagerConfig{}, fmt.Errorf("invalid %s %v: expected a boolean, command string, or string list", name, raw)
	}
}

func pagerFromSlice(words []string, name string) (pagerConfig, error) {
	if len(words) == 0 {
		return disabledPagerConfig(), nil
	}
	if strings.TrimSpace(words[0]) == "" {
		return pagerConfig{}, fmt.Errorf("invalid %s: command name must not be empty", name)
	}
	return pagerFromWords(words, name)
}

func pagerFromWords(words []string, name string) (pagerConfig, error) {
	if len(words) == 0 {
		return disabledPagerConfig(), nil
	}
	if strings.TrimSpace(words[0]) == "" {
		return pagerConfig{}, fmt.Errorf("invalid %s: command name must not be empty", name)
	}
	if words[0] == "cat" && len(words) == 1 {
		return disabledPagerConfig(), nil
	}
	return pagerConfig{
		Program: programSpec{
			Name: words[0],
			Args: words[1:],
		},
	}, nil
}

//nolint:forbidigo // accepts raw Viper TOML value (string, []string, or []any)
func parseEditorValue(raw any) (programSpec, error) {
	switch value := raw.(type) {
	case string:
		words, err := splitCommandLine(value)
		if err != nil {
			return programSpec{}, fmt.Errorf("invalid editor %q: %w", value, err)
		}
		if len(words) == 0 || strings.TrimSpace(words[0]) == "" {
			return programSpec{}, errors.New("invalid editor: command must not be empty")
		}
		return programSpec{Name: words[0], Args: words[1:]}, nil
	case []string:
		if len(value) == 0 || strings.TrimSpace(value[0]) == "" {
			return programSpec{}, errors.New("invalid editor: command must not be empty")
		}
		return programSpec{Name: value[0], Args: append([]string(nil), value[1:]...)}, nil
	case []any:
		words, err := anySliceToStrings(value, "editor")
		if err != nil {
			return programSpec{}, err
		}
		if len(words) == 0 || strings.TrimSpace(words[0]) == "" {
			return programSpec{}, errors.New("invalid editor: command must not be empty")
		}
		return programSpec{Name: words[0], Args: words[1:]}, nil
	default:
		return programSpec{}, fmt.Errorf("invalid editor %v: expected a command string or string list", raw)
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
	case string(interactiveAuto):
		return interactiveAuto, nil
	case string(interactiveAlways):
		return interactiveAlways, nil
	case string(interactiveNever):
		return interactiveNever, nil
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
	termName, ok := lookupEnv("TERM")
	if !ok || strings.TrimSpace(termName) == "" {
		return true
	}
	return strings.EqualFold(strings.TrimSpace(termName), "dumb")
}

func canPrompt(cmd *cobra.Command) bool {
	ui := uiSettingsFromCommand(cmd)
	switch ui.Interactive {
	case interactiveAlways:
		return true
	case interactiveNever:
		return false
	case interactiveAuto:
		if cmd == nil {
			return false
		}
		return isTerminalInput(cmd.InOrStdin()) && isTerminalWriter(cmd.ErrOrStderr())
	default:
		return false
	}
}

func checkInteractiveEditor(cmd *cobra.Command) error {
	ui := uiSettingsFromCommand(cmd)
	switch ui.Interactive {
	case interactiveAlways:
		return nil
	case interactiveNever:
		return errors.New("cannot open editor in non-interactive mode")
	case interactiveAuto:
		if cmd == nil || !isTerminalInput(cmd.InOrStdin()) || !isTerminalWriter(cmd.ErrOrStderr()) {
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

func requireInteractiveEditor(cmd *cobra.Command, hint string) error {
	err := checkInteractiveEditor(cmd)
	if err == nil {
		return nil
	}
	return fmt.Errorf("%w; %s", err, hint)
}
