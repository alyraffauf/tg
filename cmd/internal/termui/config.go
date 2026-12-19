package termui

import (
	"errors"
	"fmt"
	"maps"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/spf13/viper"

	"github.com/alyraffauf/tg/cmd/internal/backend"
	"github.com/alyraffauf/tg/internal/base16"
)

const (
	DefaultAppview   = "https://api.tangled.org"
	configName       = "config"
	configType       = "toml"
	configFilesEnv   = "TG_CONFIG_FILES"
	configItemsEnv   = "TG_CONFIG_ITEMS"
	configFileFlag   = "--config-file"
	configOverrideFl = "--config-set"
)

const (
	configRankStandardEnv = iota + 1
	configRankPrimaryFile
	configRankEnv
	configRankEnvFiles
	configRankFlagFiles
	configRankEnvOverrides
	configRankFlagOverrides
	configRankFlag
)

// configTable holds arbitrary decoded TOML configuration tables.
//
//nolint:forbidigo // TOML configuration tables store arbitrary dynamic values across layers
type configTable map[string]any

// configValue is an arbitrary decoded TOML configuration value.
//
//nolint:forbidigo // TOML configuration entries store arbitrary dynamic values across layers
type configValue any

type configOrigin struct {
	source string
	origin string
	rank   int
}

// Settings holds resolved CLI configuration values in increasing precedence:
// defaults, standard environment variables (PAGER, VISUAL, EDITOR), primary
// config file (--config / TG_CONFIG / XDG config.toml), checkout Git config
// (tangled.user for account pinning), TG_* environment variables, layered
// config files (TG_CONFIG_FILES then --config-file), per-command key=value
// overrides (TG_CONFIG_ITEMS then --config-set), and dedicated command-line
// flags.
type Settings struct {
	FosterKnot      string
	Via             string
	Jetstream       string
	Appview         string
	WebURL          string
	Account         string
	AccountExplicit bool
	ActAs           string
	ReadAuth        string
	Anonymous       bool
	Quiet           bool
	Verbose         int
	Debug           bool
	Log             string
	Knot            string
	SSHPort         string
	Protocol        string
	RequestTimeout  time.Duration
	UI              TerminalConfig
	Values          configTable
	Write           backend.WritePolicy
	Templates       TemplateConfig
	UISettings      UISettings
}

type FlagSettings struct {
	// UIEnv overrides process UI settings for an embedded client.
	UIEnv              map[string]string
	WorkingDirectory   string
	FosterKnot         string
	FosterKnotSet      bool
	Via                string
	ViaSet             bool
	Jetstream          string
	JetstreamSet       bool
	ConfigPath         string
	ConfigFiles        []string
	ConfigOverrides    []string
	Appview            string
	WebURL             string
	Account            string
	ActAs              string
	ActAsSet           bool
	ReadAuth           string
	ReadAuthSet        bool
	Anonymous          bool
	AnonymousSet       bool
	Quiet              bool
	QuietSet           bool
	Verbose            int
	VerboseSet         bool
	Debug              bool
	DebugSet           bool
	RequestTimeout     time.Duration
	RequestTimeoutSet  bool
	WriteRetries       int
	WriteRetriesSet    bool
	WriteBackoff       string
	WriteBackoffSet    bool
	WriteRetryDelay    time.Duration
	WriteRetryDelaySet bool
	OnAttestFailure    string
	OnAttestFailureSet bool
	Color              string
	ColorSet           bool
	Hyperlinks         string
	HyperlinksSet      bool
	Graphics           string
	GraphicsSet        bool
	Theme              string
	ThemeSet           bool
	Template           string
	TemplateSet        bool
	JSONOutput         bool
	MarkdownOutput     bool
	Pager              string
	PagerSet           bool
	DiffPager          string
	DiffPagerSet       bool
	NoPager            bool
	NoPagerSet         bool
	Editor             string
	EditorSet          bool
	Interactive        string
	InteractiveSet     bool
	NonInteractive     bool
	NonInteractiveSet  bool
	StructuredOutput   bool
	SkipConfigLoad     bool
	ConfigSet          bool
	AppviewSet         bool
	WebURLSet          bool
	AccountSet         bool
}

type resolvedConfigPath struct {
	result backend.ConfigPathResult
	err    error
}

type ResolvedConfig struct {
	Settings Settings
	entries  []backend.ConfigSetting
	Path     backend.ConfigPathResult
	PathErr  error
}

var envKeyMappings = []struct {
	env string
	key string
}{
	{env: "TG_APPVIEW", key: "appview"},
	{env: "TG_WEB_URL", key: "web-url"},
	{env: "TG_FOSTER_KNOT", key: "foster-knot"},
	{env: "TG_VIA", key: "via"},
	{env: "TG_ACT_AS", key: "act-as"},
	{env: "TG_READ_AUTH", key: "read-auth"},
	{env: "TG_ANONYMOUS", key: "anonymous"},
	{env: "TG_QUIET", key: "quiet"},
	{env: "TG_DEBUG", key: "debug"},
	{env: "TG_KNOT", key: "knot"},
	{env: "TG_SSH_PORT", key: "ssh-port"},
	{env: "TG_PROTOCOL", key: "protocol"},
	{env: "TG_REQUEST_TIMEOUT", key: "request-timeout"},
}

var uiEnvKeyMappings = []struct {
	env  string
	path []string
}{
	{env: "TG_UI_COLOR", path: []string{"ui", "color"}},
	{env: "TG_COLOR", path: []string{"ui", "color"}},
	{env: "TG_UI_HYPERLINKS", path: []string{"ui", "hyperlinks"}},
	{env: "TG_HYPERLINKS", path: []string{"ui", "hyperlinks"}},
	{env: "TG_UI_GRAPHICS", path: []string{"ui", "graphics"}},
	{env: "TG_GRAPHICS", path: []string{"ui", "graphics"}},
	{env: "TG_UI_THEME", path: []string{"ui", "theme"}},
	{env: "TG_THEME", path: []string{"ui", "theme"}},
}

func LoadConfig(flags FlagSettings) (Settings, error) {
	resolved, err := LoadResolvedConfig(flags)
	if err != nil {
		return Settings{}, err
	}
	return resolved.Settings, nil
}

func LoadResolvedConfig(flags FlagSettings) (ResolvedConfig, error) {
	merged := defaultConfigTable()
	uiValues := standardEnvUIValues()
	origins := make(map[string]configOrigin, len(knownConfigKeys)+len(knownWriteKeys)+len(knownUIKeys)+4)
	recordStandardEnvUIOrigins(origins)

	primaryPath, err := applyPrimaryConfigLayer(merged, &uiValues, origins, flags)
	if err != nil {
		return ResolvedConfig{}, err
	}
	accountExplicit, err := applyLayeredSources(merged, &uiValues, origins, flags)
	if err != nil {
		return ResolvedConfig{}, err
	}
	resolved, err := resolveSettings(merged, uiValues, origins, flags, accountExplicit, shouldDeferColorErrors(flags))
	if err != nil {
		return ResolvedConfig{}, err
	}
	if flags.TemplateSet {
		resolved.Templates.Default = flags.Template
		origins["ui.template"] = configOrigin{source: backend.ConfigSourceFlag, origin: "--template", rank: configRankFlag}
	}
	if orig, ok := origins["ui.template"]; !ok || orig.source == "" {
		if fallback, ok := origins["template"]; ok && fallback.source != "" {
			origins["ui.template"] = fallback
		}
	}
	return ResolvedConfig{
		Settings: resolved,
		entries:  buildConfigEntries(resolved, origins),
		Path:     primaryPath.result,
		PathErr:  primaryPath.err,
	}, nil
}

func shouldDeferColorErrors(flags FlagSettings) bool {
	if flags.JSONOutput || flags.MarkdownOutput {
		return true
	}
	return flags.TemplateSet && (flags.Template == "json" || flags.Template == "markdown")
}

func applyLayeredSources(merged configTable, uiValues *configFileUIValues, origins map[string]configOrigin, flags FlagSettings) (bool, error) {
	accountExplicit := applyEnvLayer(merged, uiValues, origins)
	for key, value := range flags.UIEnv {
		applyOverrideUIValue(uiValues, []string{key}, value)
		origins[key] = configOrigin{source: backend.ConfigSourceEnv, origin: "TG_" + strings.ToUpper(strings.ReplaceAll(key, "-", "_")), rank: configRankEnv}
	}
	if setAccount, err := applyAdditionalConfigFiles(merged, uiValues, origins, flags.WorkingDirectory, SplitConfigFileList(os.Getenv(configFilesEnv)), configFilesEnv, configRankEnvFiles); err != nil {
		return false, err
	} else if setAccount {
		accountExplicit = true
	}
	if setAccount, err := applyAdditionalConfigFiles(merged, uiValues, origins, flags.WorkingDirectory, flags.ConfigFiles, configFileFlag, configRankFlagFiles); err != nil {
		return false, err
	} else if setAccount {
		accountExplicit = true
	}
	if setAccount, err := applyConfigOverrides(merged, uiValues, origins, SplitConfigOverrideLines(os.Getenv(configItemsEnv)), configItemsEnv, backend.ConfigSourceEnv, configRankEnvOverrides); err != nil {
		return false, err
	} else if setAccount {
		accountExplicit = true
	}
	if setAccount, err := applyConfigOverrides(merged, uiValues, origins, flags.ConfigOverrides, configOverrideFl, backend.ConfigSourceFlag, configRankFlagOverrides); err != nil {
		return false, err
	} else if setAccount {
		accountExplicit = true
	}
	if applyFlagLayer(merged, origins, flags) {
		accountExplicit = true
	}
	return accountExplicit, nil
}

func (c *ResolvedConfig) ApplyPinnedAccount(pinned string) {
	if pinned == "" {
		return
	}
	for i := range c.entries {
		if c.entries[i].Key == "account" {
			c.entries[i] = newConfigSetting("account", pinned, "", backend.ConfigSourceGit, "tangled.user")
			return
		}
	}
}

var writeEnvKeyMappings = []struct {
	env string
	key string
}{
	{env: "TG_WRITE_RETRIES", key: "retries"},
	{env: "TG_WRITE_BACKOFF", key: "backoff"},
	{env: "TG_WRITE_RETRY_DELAY", key: "retry-delay"},
	{env: "TG_WRITE_ON_ATTEST_FAILURE", key: "on-attest-failure"},
}

func defaultWriteTable() configTable {
	return configTable{
		"retries":           backend.DefaultWriteAttempts,
		"backoff":           string(backend.DefaultWriteBackoff),
		"retry-delay":       backend.DefaultWriteRetryDelay.String(),
		"on-attest-failure": string(backend.DefaultOnAttestFailure),
	}
}

func defaultConfigTable() configTable {
	return configTable{
		"appview":         DefaultAppview,
		"web-url":         backend.DefaultWebURL,
		"foster-knot":     "",
		"via":             "bobbin",
		"jetstream":       backend.DefaultJetstream,
		"account":         "",
		"act-as":          "",
		"read-auth":       "viewer",
		"anonymous":       false,
		"quiet":           false,
		"verbose":         0,
		"debug":           false,
		"log":             "",
		"knot":            "",
		"ssh-port":        "22",
		"protocol":        "ssh",
		"request-timeout": backend.DefaultRequestTimeout.String(),
		"write":           defaultWriteTable(),
		"ui": configTable{
			"color":      string(ColorAuto),
			"hyperlinks": string(HyperlinksAuto),
			"graphics":   string(GraphicsAuto),
			"theme":      ThemeDefault,
		},
	}
}

var knownConfigSections = map[string]struct{}{
	"ui":     {},
	"colors": {},
	"base16": {},
}

var knownConfigKeys = map[string]struct{}{
	"appview":         {},
	"web-url":         {},
	"foster-knot":     {},
	"via":             {},
	"jetstream":       {},
	"account":         {},
	"act-as":          {},
	"read-auth":       {},
	"anonymous":       {},
	"quiet":           {},
	"verbose":         {},
	"debug":           {},
	"log":             {},
	"knot":            {},
	"ssh-port":        {},
	"protocol":        {},
	"request-timeout": {},
}

var knownWriteKeys = map[string]struct{}{
	"retries":           {},
	"backoff":           {},
	"retry-delay":       {},
	"on-attest-failure": {},
}

var knownUIKeys = map[string]struct{}{
	"color":      {},
	"hyperlinks": {},
	"graphics":   {},
	"template":   {},
	"theme":      {},
}

func knownSectionKeys(section string) map[string]struct{} {
	switch section {
	case "write":
		return knownWriteKeys
	case "ui":
		return knownUIKeys
	default:
		return nil
	}
}

func applyPrimaryConfigLayer(merged configTable, uiValues *configFileUIValues, origins map[string]configOrigin, flags FlagSettings) (resolvedConfigPath, error) {
	pathResult, explicitConfig, pathErr := resolveConfigFile(flags)
	if explicitConfig {
		if pathErr != nil {
			return resolvedConfigPath{err: pathErr}, fmt.Errorf("read config %q: %w", flags.ConfigPath, pathErr)
		}
		table, err := readConfigFile(configFilename(flags.WorkingDirectory, pathResult.Path))
		if err != nil {
			return resolvedConfigPath{}, fmt.Errorf("read config %q: %w", pathResult.Path, err)
		}
		applyTableUIValues(uiValues, table)
		recordTableUIOrigins(origins, table, backend.ConfigSourceConfig, pathResult.Path, configRankPrimaryFile)
		normalized := normalizeKnownTopLevelKeys(table)
		mergeConfigTable(merged, normalized)
		recordTableOrigins(origins, normalized, backend.ConfigSourceConfig, pathResult.Path, configRankPrimaryFile)
		pathResult.Exists = true
		return resolvedConfigPath{result: pathResult}, nil
	}
	for _, dir := range configSearchDirs() {
		for _, filename := range []string{configName + "." + configType, configName} {
			candidate := filepath.Join(dir, filename)
			table, err := readConfigFile(candidate)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return resolvedConfigPath{}, fmt.Errorf("read config %q: %w", candidate, err)
			}
			applyTableUIValues(uiValues, table)
			recordTableUIOrigins(origins, table, backend.ConfigSourceConfig, candidate, configRankPrimaryFile)
			normalized := normalizeKnownTopLevelKeys(table)
			mergeConfigTable(merged, normalized)
			recordTableOrigins(origins, normalized, backend.ConfigSourceConfig, candidate, configRankPrimaryFile)
			pathResult.Path = candidate
			pathResult.Exists = true
			return resolvedConfigPath{result: pathResult}, nil
		}
	}
	return resolvedConfigPath{result: pathResult, err: pathErr}, nil
}

// InspectConfigPath resolves the active primary config file path and checks
// whether it exists on disk without parsing settings or accessing Git.
func InspectConfigPath(flags FlagSettings) (backend.ConfigPathResult, error) {
	pathResult, explicitConfig, err := resolveConfigFile(flags)
	if err != nil {
		return backend.ConfigPathResult{}, err
	}
	if explicitConfig {
		info, statErr := os.Stat(pathResult.Path)
		pathResult.Exists = statErr == nil && !info.IsDir()
		return pathResult, nil
	}
	for _, dir := range configSearchDirs() {
		for _, filename := range []string{configName + "." + configType, configName} {
			candidate := filepath.Join(dir, filename)
			info, statErr := os.Stat(candidate)
			if statErr == nil && !info.IsDir() {
				pathResult.Path = candidate
				pathResult.Exists = true
				return pathResult, nil
			}
		}
	}
	return pathResult, nil
}

func configFilename(dir, path string) string {
	if dir != "" && !filepath.IsAbs(path) {
		// Let the filesystem resolve .. after following any symlinks,
		// just as opening path from the checkout would.
		return dir + string(filepath.Separator) + path
	}
	return path
}

func resolveConfigFile(flags FlagSettings) (pathResult backend.ConfigPathResult, explicit bool, pathErr error) {
	if flags.ConfigSet || flags.ConfigPath != "" {
		if strings.TrimSpace(flags.ConfigPath) == "" {
			return backend.ConfigPathResult{}, true, errors.New("path must not be empty")
		}
		return backend.ConfigPathResult{
			Path:   flags.ConfigPath,
			Source: backend.ConfigSourceFlag,
			Origin: "--config",
		}, true, nil
	}
	if envPath := os.Getenv("TG_CONFIG"); envPath != "" {
		return backend.ConfigPathResult{
			Path:   envPath,
			Source: backend.ConfigSourceEnv,
			Origin: "TG_CONFIG",
		}, true, nil
	}
	defaultPath, err := defaultConfigPath()
	return backend.ConfigPathResult{
		Path:   defaultPath,
		Source: backend.ConfigSourceDefault,
	}, false, err
}

func defaultConfigPath() (string, error) {
	if xdg := os.Getenv("XDG_CONFIG_HOME"); xdg != "" {
		return filepath.Join(xdg, "tg", configName+"."+configType), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("locate home directory: %w", err)
	}
	return filepath.Join(home, ".config", "tg", configName+"."+configType), nil
}

func tracksSectionKeyOrigin(section, subKey string, value configValue) bool {
	if section == "ui" && subKey == "template" {
		s, ok := value.(string)
		return ok && s != ""
	}
	return true
}

func recordTableOrigins(origins map[string]configOrigin, table configTable, source, origin string, rank int) {
	entry := configOrigin{source: source, origin: origin, rank: rank}
	for key, value := range table {
		if _, known := knownConfigKeys[key]; known {
			origins[key] = entry
			continue
		}
		if key == "template" {
			if s, ok := value.(string); ok && s != "" {
				origins["template"] = entry
			}
			continue
		}
		if key == "base16" {
			origins["base16"] = entry
			continue
		}
		recordSectionTableOrigins(origins, key, value, entry)
	}
}

func recordSectionTableOrigins(origins map[string]configOrigin, section string, value configValue, entry configOrigin) {
	sectionKeys := knownSectionKeys(section)
	if sectionKeys == nil {
		return
	}
	nested, ok := asConfigTable(value)
	if !ok {
		return
	}
	for subKey, subVal := range nested {
		if _, known := sectionKeys[subKey]; known && tracksSectionKeyOrigin(section, subKey, subVal) {
			origins[section+"."+subKey] = entry
		}
	}
}

func recordStandardEnvUIOrigins(origins map[string]configOrigin) {
	if _, ok := LookupEnv("PAGER"); ok {
		origins["pager"] = configOrigin{source: backend.ConfigSourceEnv, origin: "PAGER", rank: configRankStandardEnv}
	}
	if value, ok := LookupEnv("VISUAL"); ok && strings.TrimSpace(value) != "" {
		origins["editor"] = configOrigin{source: backend.ConfigSourceEnv, origin: "VISUAL", rank: configRankStandardEnv}
	} else if value, ok := LookupEnv("EDITOR"); ok && strings.TrimSpace(value) != "" {
		origins["editor"] = configOrigin{source: backend.ConfigSourceEnv, origin: "EDITOR", rank: configRankStandardEnv}
	}
}

func recordTGEnvUIOrigins(origins map[string]configOrigin) {
	if _, ok := LookupEnv("TG_PAGER"); ok {
		origins["pager"] = configOrigin{source: backend.ConfigSourceEnv, origin: "TG_PAGER", rank: configRankEnv}
	}
	if _, ok := LookupEnv("TG_DIFF_PAGER"); ok {
		origins["diff-pager"] = configOrigin{source: backend.ConfigSourceEnv, origin: "TG_DIFF_PAGER", rank: configRankEnv}
	}
	if value, ok := LookupEnv("TG_EDITOR"); ok && strings.TrimSpace(value) != "" {
		origins["editor"] = configOrigin{source: backend.ConfigSourceEnv, origin: "TG_EDITOR", rank: configRankEnv}
	}
	if value, ok := LookupEnv("TG_INTERACTIVE"); ok && strings.TrimSpace(value) != "" {
		origins["interactive"] = configOrigin{source: backend.ConfigSourceEnv, origin: "TG_INTERACTIVE", rank: configRankEnv}
	}
}

func recordTableUIOrigins(origins map[string]configOrigin, table configTable, source, origin string, rank int) {
	entry := configOrigin{source: source, origin: origin, rank: rank}
	for _, key := range []string{"pager", "diff-pager", "editor", "interactive"} {
		if _, ok := lookupTableUIValue(table, key); ok {
			origins[key] = entry
		}
	}
}

func recordOverrideUIOrigin(origins map[string]configOrigin, path []string, originSource, source string, rank int) {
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
	case "pager", "diff-pager", "editor", "interactive":
		origins[key] = configOrigin{source: originSource, origin: source, rank: rank}
	}
}

func applyEnvLayer(merged configTable, uiValues *configFileUIValues, origins map[string]configOrigin) bool {
	for _, mapping := range envKeyMappings {
		if value := os.Getenv(mapping.env); value != "" {
			merged[mapping.key] = value
			origins[mapping.key] = configOrigin{source: backend.ConfigSourceEnv, origin: mapping.env, rank: configRankEnv}
		}
	}
	if value, present := os.LookupEnv("TG_VERBOSE"); present {
		merged["verbose"] = value
		origins["verbose"] = configOrigin{source: backend.ConfigSourceEnv, origin: "TG_VERBOSE", rank: configRankEnv}
	}
	if value, present := os.LookupEnv("TG_LOG"); present {
		merged["log"] = value
		origins["log"] = configOrigin{source: backend.ConfigSourceEnv, origin: "TG_LOG", rank: configRankEnv}
	}
	if value, present := os.LookupEnv("TG_JETSTREAM"); present {
		merged["jetstream"] = value
		origins["jetstream"] = configOrigin{source: backend.ConfigSourceEnv, origin: "TG_JETSTREAM", rank: configRankEnv}
	}
	applyNestedEnvLayer(merged, uiValues, origins)
	if value, present := os.LookupEnv("TG_ACCOUNT"); present && strings.TrimSpace(value) != "" {
		merged["account"] = value
		origins["account"] = configOrigin{source: backend.ConfigSourceEnv, origin: "TG_ACCOUNT", rank: configRankEnv}
		return true
	}
	return false
}

func applyNestedEnvLayer(merged configTable, uiValues *configFileUIValues, origins map[string]configOrigin) {
	for _, mapping := range writeEnvKeyMappings {
		if value := os.Getenv(mapping.env); value != "" {
			setConfigPath(merged, []string{"write", mapping.key}, value)
			origins["write."+mapping.key] = configOrigin{source: backend.ConfigSourceEnv, origin: mapping.env, rank: configRankEnv}
		}
	}
	for _, mapping := range uiEnvKeyMappings {
		if value, ok := LookupEnv(mapping.env); ok && value != "" {
			setConfigPath(merged, mapping.path, value)
			origins[mapping.path[0]+"."+mapping.path[1]] = configOrigin{source: backend.ConfigSourceEnv, origin: mapping.env, rank: configRankEnv}
		}
	}
	applyTGEnvUIValues(uiValues)
	recordTGEnvUIOrigins(origins)
	if value, present := os.LookupEnv("TG_TEMPLATE"); present && strings.TrimSpace(value) != "" {
		merged["template"] = value
		setConfigPath(merged, []string{"ui", "template"}, value)
		origins["ui.template"] = configOrigin{source: backend.ConfigSourceEnv, origin: "TG_TEMPLATE", rank: configRankEnv}
	}
	if value, present := os.LookupEnv("TG_UI_TEMPLATE"); present && strings.TrimSpace(value) != "" {
		setConfigPath(merged, []string{"ui", "template"}, value)
		origins["ui.template"] = configOrigin{source: backend.ConfigSourceEnv, origin: "TG_UI_TEMPLATE", rank: configRankEnv}
	}
}

func applyAdditionalConfigFiles(merged configTable, uiValues *configFileUIValues, origins map[string]configOrigin, dir string, paths []string, source string, rank int) (bool, error) {
	var accountExplicit bool
	for _, path := range paths {
		if path == "" {
			return false, fmt.Errorf("read config file %q (%s): path must not be empty", path, source)
		}
		table, err := readConfigFile(configFilename(dir, path))
		if err != nil {
			return false, fmt.Errorf("read config file %q (%s): %w", path, source, err)
		}
		applyTableUIValues(uiValues, table)
		recordTableUIOrigins(origins, table, backend.ConfigSourceConfig, path, rank)
		normalized := normalizeKnownTopLevelKeys(table)
		if _, hasAccount := normalized["account"]; hasAccount {
			accountExplicit = true
		}
		mergeConfigTable(merged, normalized)
		recordTableOrigins(origins, normalized, backend.ConfigSourceConfig, path, rank)
	}
	return accountExplicit, nil
}

func applyConfigOverrides(merged configTable, uiValues *configFileUIValues, origins map[string]configOrigin, items []string, source, originSource string, rank int) (bool, error) {
	var accountExplicit bool
	for _, item := range items {
		path, value, err := parseConfigOverride(item)
		if err != nil {
			return false, fmt.Errorf("invalid config override %q (%s): %w", item, source, err)
		}
		applyOverrideUIValue(uiValues, path, value)
		recordOverrideUIOrigin(origins, path, originSource, source, rank)
		var setsAccount bool
		path, value, setsAccount = normalizeConfigOverride(path, value)
		if setsAccount {
			accountExplicit = true
		}
		if !applyBase16ConfigOverride(merged, path, value) {
			setConfigPath(merged, path, value)
		}
		recordOverrideOrigin(origins, path, value, originSource, source, rank)
	}
	return accountExplicit, nil
}

func recordOverrideOrigin(origins map[string]configOrigin, path []string, value configValue, originSource, source string, rank int) {
	entry := configOrigin{source: originSource, origin: source, rank: rank}
	if len(path) > 0 && path[0] == "base16" {
		origins["base16"] = entry
		return
	}
	switch len(path) {
	case 1:
		if _, known := knownConfigKeys[path[0]]; known {
			origins[path[0]] = entry
			return
		}
		if path[0] == "template" {
			if s, ok := value.(string); ok && s != "" {
				origins["template"] = entry
			}
			return
		}
		recordSectionOverrideOrigins(origins, path[0], value, entry)
	case 2:
		sectionKeys := knownSectionKeys(path[0])
		if sectionKeys == nil {
			return
		}
		if _, known := sectionKeys[path[1]]; !known {
			return
		}
		if tracksSectionKeyOrigin(path[0], path[1], value) {
			origins[path[0]+"."+path[1]] = entry
		} else {
			delete(origins, path[0]+"."+path[1])
		}
	}
}

func recordSectionOverrideOrigins(origins map[string]configOrigin, section string, value configValue, entry configOrigin) {
	sectionKeys := knownSectionKeys(section)
	if sectionKeys == nil {
		return
	}
	nested, ok := asConfigTable(value)
	if !ok {
		return
	}
	for subKey := range sectionKeys {
		if subVal, exists := nested[subKey]; exists && tracksSectionKeyOrigin(section, subKey, subVal) {
			origins[section+"."+subKey] = entry
		} else {
			delete(origins, section+"."+subKey)
		}
	}
}

func normalizeConfigOverride(path []string, value configValue) ([]string, configValue, bool) {
	if len(path) == 0 {
		return path, value, false
	}
	lower := strings.ToLower(path[0])
	if _, known := knownConfigKeys[lower]; known {
		path[0] = lower
	} else if lower == "write" {
		value = normalizeWriteOverride(path, value)
	} else if _, section := knownConfigSections[lower]; section {
		path[0] = lower
		switch lower {
		case "ui":
			if len(path) > 1 {
				path[1] = strings.ToLower(path[1])
			} else {
				value = normalizeUISectionValue(value)
			}
		case "base16":
			path, value = normalizeBase16Override(path, value)
		}
	}
	return path, value, path[0] == "account"
}

func canonicalBase16Key(key string) string {
	return strings.ToLower(strings.TrimSpace(key))
}

func normalizeBase16Override(path []string, value configValue) ([]string, configValue) {
	for i := 1; i < len(path); i++ {
		path[i] = canonicalBase16Key(path[i])
	}
	if len(path) == 1 {
		return path, normalizeBase16SectionValue(value)
	}
	return path, value
}

func applyBase16ConfigOverride(merged configTable, path []string, value configValue) bool {
	if len(path) == 0 || path[0] != "base16" {
		return false
	}
	if len(path) == 2 && path[1] == "palette" {
		nested, ok := asConfigTable(value)
		if !ok {
			return false
		}
		b16 := ensureConfigSubtable(merged, "base16")
		b16["palette"] = nil
		for slot, entry := range normalizeBase16PaletteTable(nested) {
			b16[slot] = cloneConfigValue(entry)
		}
		return true
	}
	if len(path) == 3 && path[1] == "palette" {
		if _, isSlot := base16.SlotIndex(path[2]); isSlot {
			b16 := ensureConfigSubtable(merged, "base16")
			b16["palette"] = nil
			b16[path[2]] = cloneConfigValue(value)
			return true
		}
	}
	return false
}

func ensureConfigSubtable(table configTable, key string) configTable {
	if existing, ok := asConfigTable(table[key]); ok {
		return existing
	}
	created := make(configTable)
	table[key] = created
	return created
}

func normalizeWriteOverride(path []string, value configValue) configValue {
	path[0] = "write"
	if len(path) >= 2 {
		sub := strings.ToLower(path[1])
		if _, known := knownWriteKeys[sub]; known {
			path[1] = sub
		}
		return value
	}
	if nested, ok := asConfigTable(value); ok {
		return normalizeKnownTableKeys(nested, knownWriteKeys)
	}
	return value
}

func normalizeKnownTopLevelKeys(table configTable) configTable {
	normalized := make(configTable, len(table))
	for key, value := range table {
		lower := strings.ToLower(key)
		if lower == "write" {
			if nested, ok := asConfigTable(value); ok {
				value = normalizeKnownTableKeys(nested, knownWriteKeys)
			}
			if key == lower {
				normalized[lower] = value
			} else if _, exists := normalized[lower]; !exists {
				normalized[lower] = value
			}
			continue
		}
		if _, known := knownConfigKeys[lower]; known {
			assignNormalizedKey(normalized, key, lower, value)
			continue
		}
		if _, section := knownConfigSections[lower]; section {
			switch lower {
			case "ui":
				value = normalizeUISectionValue(value)
			case "base16":
				value = normalizeBase16SectionValue(value)
			}
			assignNormalizedKey(normalized, key, lower, value)
			continue
		}
		normalized[key] = value
	}
	return normalized
}

func normalizeKnownTableKeys(table configTable, known map[string]struct{}) configTable {
	normalized := make(configTable, len(table))
	for key, value := range table {
		lower := strings.ToLower(key)
		if _, ok := known[lower]; ok {
			assignNormalizedKey(normalized, key, lower, value)
			continue
		}
		normalized[key] = value
	}
	return normalized
}

func assignNormalizedKey(dst configTable, rawKey, lowerKey string, value configValue) {
	if rawKey == lowerKey {
		dst[lowerKey] = value
	} else if _, exists := dst[lowerKey]; !exists {
		dst[lowerKey] = value
	}
}

func normalizeUISectionValue(value configValue) configValue {
	uiTable, ok := asConfigTable(value)
	if !ok {
		return value
	}
	normalized := make(configTable, len(uiTable))
	for key, entry := range uiTable {
		lower := strings.ToLower(key)
		assignNormalizedKey(normalized, key, lower, entry)
	}
	return normalized
}

func normalizeBase16SectionValue(value configValue) configValue {
	tbl, ok := asConfigTable(value)
	if !ok {
		return value
	}
	normalized := make(configTable, len(tbl))
	var paletteTbl configTable
	var hasValidPalette bool
	var hasInvalidPalette bool
	var rawPalette configValue
	for key, entry := range tbl {
		lower := canonicalBase16Key(key)
		if lower == "palette" {
			if nested, isTable := asConfigTable(entry); isTable {
				paletteTbl = nested
				hasValidPalette = true
			} else if entry != nil {
				hasInvalidPalette = true
				rawPalette = entry
			}
			continue
		}
		assignNormalizedKey(normalized, key, lower, entry)
	}
	if hasInvalidPalette {
		normalized["palette"] = rawPalette
	} else if hasValidPalette {
		// Clear any lower-priority invalid `palette = ...` value when this layer defines [base16.palette].
		normalized["palette"] = nil
	}
	maps.Copy(normalized, normalizeBase16PaletteTable(paletteTbl))
	return normalized
}

func normalizeBase16PaletteTable(paletteTbl configTable) configTable {
	slots := make(configTable, len(paletteTbl))
	for key, entry := range paletteTbl {
		lower := canonicalBase16Key(key)
		if _, isSlot := base16.SlotIndex(lower); !isSlot {
			continue
		}
		assignNormalizedKey(slots, key, lower, entry)
	}
	return slots
}

func applyFlagLayer(merged configTable, origins map[string]configOrigin, flags FlagSettings) bool {
	setFlag := func(key string, value configValue) {
		merged[key] = value
		origins[key] = configOrigin{source: backend.ConfigSourceFlag, origin: "--" + key, rank: configRankFlag}
	}
	if flags.FosterKnotSet {
		setFlag("foster-knot", flags.FosterKnot)
	}
	if flags.ViaSet {
		setFlag("via", flags.Via)
	}
	if flags.JetstreamSet {
		setFlag("jetstream", flags.Jetstream)
	}
	if flags.AppviewSet {
		setFlag("appview", flags.Appview)
	}
	if flags.WebURLSet {
		setFlag("web-url", flags.WebURL)
	}
	if flags.AccountSet {
		setFlag("account", flags.Account)
	}
	if flags.ActAsSet {
		setFlag("act-as", flags.ActAs)
	}
	if flags.ReadAuthSet {
		setFlag("read-auth", flags.ReadAuth)
	}
	if flags.AnonymousSet {
		setFlag("anonymous", flags.Anonymous)
	}
	if flags.RequestTimeoutSet {
		setFlag("request-timeout", flags.RequestTimeout)
	}
	applyLoggingFlagLayer(merged, origins, flags)
	applyWriteFlagLayer(merged, origins, flags)
	applyUIFlagLayer(merged, origins, flags)
	return flags.AccountSet
}

func applyLoggingFlagLayer(merged configTable, origins map[string]configOrigin, flags FlagSettings) {
	setFlag := func(key string, value configValue) {
		merged[key] = value
		origins[key] = configOrigin{source: backend.ConfigSourceFlag, origin: "--" + key, rank: configRankFlag}
	}
	if flags.QuietSet {
		setFlag("quiet", flags.Quiet)
	}
	if flags.VerboseSet {
		setFlag("verbose", flags.Verbose)
	}
	if flags.DebugSet {
		setFlag("debug", flags.Debug)
	}
}

func applyWriteFlagLayer(merged configTable, origins map[string]configOrigin, flags FlagSettings) {
	setWriteFlag := func(subKey, flagName string, value configValue) {
		setConfigPath(merged, []string{"write", subKey}, value)
		origins["write."+subKey] = configOrigin{source: backend.ConfigSourceFlag, origin: flagName, rank: configRankFlag}
	}
	if flags.WriteRetriesSet {
		setWriteFlag("retries", "--write-retries", flags.WriteRetries)
	}
	if flags.WriteBackoffSet {
		setWriteFlag("backoff", "--write-backoff", flags.WriteBackoff)
	}
	if flags.WriteRetryDelaySet {
		setWriteFlag("retry-delay", "--write-retry-delay", flags.WriteRetryDelay)
	}
	if flags.OnAttestFailureSet {
		setWriteFlag("on-attest-failure", "--on-attest-failure", flags.OnAttestFailure)
	}
}

func applyUIFlagLayer(merged configTable, origins map[string]configOrigin, flags FlagSettings) {
	setUIFlag := func(subKey, flagName string, value configValue) {
		setConfigPath(merged, []string{"ui", subKey}, value)
		origins["ui."+subKey] = configOrigin{source: backend.ConfigSourceFlag, origin: flagName, rank: configRankFlag}
	}
	if flags.ColorSet {
		setUIFlag("color", "--color", flags.Color)
	}
	if flags.HyperlinksSet {
		setUIFlag("hyperlinks", "--hyperlinks", flags.Hyperlinks)
	}
	if flags.GraphicsSet {
		setUIFlag("graphics", "--graphics", flags.Graphics)
	}
	if flags.ThemeSet {
		setUIFlag("theme", "--theme", flags.Theme)
	}
	applyUISettingsFlagOrigins(origins, flags)
}

func applyUISettingsFlagOrigins(origins map[string]configOrigin, flags FlagSettings) {
	if flags.NoPager {
		noPager := configOrigin{source: backend.ConfigSourceFlag, origin: "--no-pager", rank: configRankFlag}
		origins["pager"] = noPager
		origins["diff-pager"] = noPager
	} else {
		if flags.PagerSet {
			origins["pager"] = configOrigin{source: backend.ConfigSourceFlag, origin: "--pager", rank: configRankFlag}
		}
		if flags.DiffPagerSet {
			origins["diff-pager"] = configOrigin{source: backend.ConfigSourceFlag, origin: "--diff-pager", rank: configRankFlag}
		}
	}
	if flags.EditorSet {
		origins["editor"] = configOrigin{source: backend.ConfigSourceFlag, origin: "--editor", rank: configRankFlag}
	}
	if flags.NonInteractive {
		origins["interactive"] = configOrigin{source: backend.ConfigSourceFlag, origin: "--non-interactive", rank: configRankFlag}
	} else if flags.InteractiveSet {
		origins["interactive"] = configOrigin{source: backend.ConfigSourceFlag, origin: "--interactive", rank: configRankFlag}
	}
}

func resolveSettings(merged configTable, uiValues configFileUIValues, origins map[string]configOrigin, flags FlagSettings, accountExplicit, deferColorErrors bool) (Settings, error) {
	requestTimeout, err := resolveRequestTimeout(merged["request-timeout"])
	if err != nil {
		return Settings{}, err
	}
	verbose, err := resolveVerboseValue(merged["verbose"])
	if err != nil {
		return Settings{}, err
	}
	writePolicy, err := resolveWritePolicy(merged["write"])
	if err != nil {
		return Settings{}, err
	}
	uiConfig, err := resolveTerminalConfig(merged, origins, flags.WorkingDirectory, deferColorErrors)
	if err != nil {
		return Settings{}, err
	}
	ui, err := resolveUISettingsLayered(uiValues, flags)
	if err != nil {
		return Settings{}, err
	}
	v := viper.NewWithOptions(viper.KeyDelimiter("\x00"))
	for key := range knownConfigKeys {
		if key == "request-timeout" || key == "verbose" {
			continue
		}
		value := merged[key]
		if isCompositeConfigValue(value) {
			return Settings{}, fmt.Errorf("invalid %s: expected a scalar value", key)
		}
		v.Set(key, value)
	}
	logFilter := v.GetString("log")
	if err := backend.ValidateLogFilter(logFilter); err != nil {
		return Settings{}, err
	}
	templates, tplErr := loadTemplateConfigFromTable(merged, uiConfig.Base16)
	if tplErr != nil {
		// Defer template config errors so --json and --markdown callers (including MCP)
		// continue to work even if a user's [templates], [template-aliases], or [colors]
		// table has an error.
		templates = TemplateConfig{Default: "default", LoadErr: tplErr}
		delete(origins, "ui.template")
		delete(origins, "template")
	}
	resolved := Settings{
		Appview:         v.GetString("appview"),
		WebURL:          v.GetString("web-url"),
		FosterKnot:      v.GetString("foster-knot"),
		Via:             v.GetString("via"),
		Jetstream:       v.GetString("jetstream"),
		Account:         v.GetString("account"),
		AccountExplicit: accountExplicit,
		ActAs:           v.GetString("act-as"),
		ReadAuth:        v.GetString("read-auth"),
		Anonymous:       v.GetBool("anonymous"),
		Quiet:           v.GetBool("quiet"),
		Verbose:         verbose,
		Debug:           v.GetBool("debug"),
		Log:             logFilter,
		Knot:            v.GetString("knot"),
		SSHPort:         v.GetString("ssh-port"),
		Protocol:        v.GetString("protocol"),
		RequestTimeout:  requestTimeout,
		UI:              uiConfig,
		Values:          merged,
		Write:           writePolicy,
		Templates:       templates,
		UISettings:      ui,
	}
	finalizeResolvedSettings(&resolved, origins)
	return resolved, nil
}

func finalizeResolvedSettings(resolved *Settings, origins map[string]configOrigin) {
	anonOrigin := origins["anonymous"]
	readAuthOrigin := origins["read-auth"]
	if resolved.Anonymous && anonOrigin.rank >= readAuthOrigin.rank {
		resolved.ReadAuth = "none"
		origins["read-auth"] = anonOrigin
	}
	if strings.TrimSpace(resolved.ReadAuth) == "" {
		resolved.ReadAuth = "viewer"
	}
	if strings.TrimSpace(resolved.Via) == "" {
		resolved.Via = "bobbin"
	}
}

func resolveTerminalConfig(merged configTable, origins map[string]configOrigin, workingDir string, deferColorErrors bool) (TerminalConfig, error) {
	uiTable, ok := asConfigTable(merged["ui"])
	if !ok {
		return TerminalConfig{}, fmt.Errorf("invalid ui section %v: expected a TOML table", merged["ui"])
	}
	colorRaw, err := resolveUIStringValue(uiTable, "color", string(ColorAuto))
	if err != nil {
		return TerminalConfig{}, err
	}
	colorVal, err := ParseColorMode(colorRaw)
	if err != nil {
		return TerminalConfig{}, err
	}
	hyperlinksRaw, err := resolveUIStringValue(uiTable, "hyperlinks", string(HyperlinksAuto))
	if err != nil {
		return TerminalConfig{}, err
	}
	hyperlinksVal, err := parseHyperlinksMode(hyperlinksRaw)
	if err != nil {
		return TerminalConfig{}, err
	}
	graphicsRaw, err := resolveUIStringValue(uiTable, "graphics", string(GraphicsAuto))
	if err != nil {
		return TerminalConfig{}, err
	}
	graphicsVal, err := parseGraphicsMode(graphicsRaw)
	if err != nil {
		return TerminalConfig{}, err
	}
	themeName, b16, err := resolveThemeSetting(uiTable, origins, merged["base16"], workingDir, deferColorErrors)
	if err != nil {
		return TerminalConfig{}, err
	}
	colors, err := resolveColorOverrides(merged, b16)
	if err != nil {
		if !deferColorErrors {
			return TerminalConfig{}, err
		}
		colors = map[string]StyleSpec{}
	}
	return TerminalConfig{
		Color:      colorVal,
		Hyperlinks: hyperlinksVal,
		Graphics:   graphicsVal,
		Theme:      themeName,
		Base16:     b16,
		Colors:     colors,
	}, nil
}

func resolveThemeSetting(uiTable configTable, origins map[string]configOrigin, inlineRaw configValue, workingDir string, deferColorErrors bool) (string, *base16.Palette, error) {
	themeRaw, err := resolveUIStringValue(uiTable, "theme", ThemeDefault)
	if err != nil {
		if deferColorErrors {
			return ThemeDefault, nil, nil
		}
		return "", nil, err
	}
	themeOrigin, hasThemeOrigin := origins["ui.theme"]
	themeExplicit := hasThemeOrigin && themeOrigin.source != ""
	themeName, b16, err := resolveBase16Theme(themeRaw, themeExplicit, inlineRaw, workingDir)
	if err != nil {
		if deferColorErrors {
			return ThemeDefault, nil, nil
		}
		return "", nil, err
	}
	if !themeExplicit && b16 != nil {
		if b16Origin, ok := origins["base16"]; ok && b16Origin.source != "" {
			origins["ui.theme"] = b16Origin
		}
	}
	return themeName, b16, nil
}

func resolveUIStringValue(uiTable configTable, key, defaultVal string) (string, error) {
	raw, exists := uiTable[key]
	if !exists || raw == nil {
		return defaultVal, nil
	}
	str, ok := raw.(string)
	if !ok {
		return "", fmt.Errorf("invalid ui.%s %v: expected a string", key, raw)
	}
	return str, nil
}

func resolveColorOverrides(merged configTable, b16 *base16.Palette) (map[string]StyleSpec, error) {
	raw, exists := merged["colors"]
	if !exists || raw == nil {
		return map[string]StyleSpec{}, nil
	}
	table, ok := asConfigTable(raw)
	if !ok {
		return nil, fmt.Errorf("invalid colors section %v: expected a TOML table", raw)
	}
	return parseColorOverrides(table, b16)
}

func resolveVerboseValue(raw configValue) (int, error) {
	switch value := raw.(type) {
	case nil:
		return 0, nil
	case int:
		return validateVerboseInt(value)
	case int64:
		return validateVerboseInt(int(value))
	case uint64:
		if value > 100 {
			return 100, nil
		}
		return int(value), nil
	case bool:
		if value {
			return 1, nil
		}
		return 0, nil
	case string:
		return parseVerboseString(value)
	default:
		return 0, fmt.Errorf("invalid verbose %v: expected a non-negative integer (0-3) or boolean", raw)
	}
}

func parseVerboseString(raw string) (int, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0, nil
	}
	if parsed, err := strconv.Atoi(trimmed); err == nil {
		return validateVerboseInt(parsed)
	}
	if parsedBool, err := strconv.ParseBool(trimmed); err == nil {
		if parsedBool {
			return 1, nil
		}
		return 0, nil
	}
	return 0, fmt.Errorf("invalid verbose %q: expected a non-negative integer (0-3) or boolean", raw)
}

func validateVerboseInt(v int) (int, error) {
	if v < 0 {
		return 0, fmt.Errorf("invalid verbose %d: must be zero or greater", v)
	}
	return v, nil
}

func formatPagerSettingValue(cfg PagerConfig) string {
	if cfg.Disabled {
		return "false"
	}
	return cfg.Program.String()
}

func buildConfigEntries(resolved Settings, origins map[string]configOrigin) []backend.ConfigSetting {
	makeEntry := func(key, value, def string) backend.ConfigSetting {
		orig, ok := origins[key]
		if !ok || orig.source == "" {
			return newConfigSetting(key, value, def, backend.ConfigSourceDefault, "")
		}
		return newConfigSetting(key, value, def, orig.source, orig.origin)
	}
	effectiveTemplate := resolved.Templates.Default
	if effectiveTemplate == "" {
		effectiveTemplate = "default"
	}
	diffPagerValue := ""
	if resolved.UISettings.DiffPagerExplicit || (resolved.UISettings.DiffPager.Disabled && origins["diff-pager"].origin == "--no-pager") {
		diffPagerValue = formatPagerSettingValue(resolved.UISettings.DiffPager)
	}
	editorValue := ""
	if resolved.UISettings.EditorExplicit {
		editorValue = resolved.UISettings.Editor.String()
	}
	return []backend.ConfigSetting{
		makeEntry("account", resolved.Account, ""),
		makeEntry("act-as", resolved.ActAs, ""),
		makeEntry("anonymous", strconv.FormatBool(resolved.Anonymous), "false"),
		makeEntry("appview", resolved.Appview, DefaultAppview),
		makeEntry("debug", strconv.FormatBool(resolved.Debug), "false"),
		makeEntry("diff-pager", diffPagerValue, ""),
		makeEntry("editor", editorValue, ""),
		makeEntry("foster-knot", resolved.FosterKnot, ""),
		makeEntry("interactive", string(resolved.UISettings.Interactive), string(InteractiveAuto)),
		makeEntry("jetstream", resolved.Jetstream, backend.DefaultJetstream),
		makeEntry("knot", resolved.Knot, ""),
		makeEntry("log", resolved.Log, ""),
		makeEntry("pager", formatPagerSettingValue(resolved.UISettings.Pager), defaultPagerConfig().Program.String()),
		makeEntry("protocol", resolved.Protocol, "ssh"),
		makeEntry("quiet", strconv.FormatBool(resolved.Quiet), "false"),
		makeEntry("read-auth", resolved.ReadAuth, "viewer"),
		makeEntry("request-timeout", resolved.RequestTimeout.String(), backend.DefaultRequestTimeout.String()),
		makeEntry("ssh-port", resolved.SSHPort, "22"),
		makeEntry("ui.color", string(resolved.UI.Color), string(ColorAuto)),
		makeEntry("ui.graphics", string(resolved.UI.Graphics), string(GraphicsAuto)),
		makeEntry("ui.hyperlinks", string(resolved.UI.Hyperlinks), string(HyperlinksAuto)),
		makeEntry("ui.template", effectiveTemplate, "default"),
		makeEntry("ui.theme", resolved.UI.Theme, ThemeDefault),
		makeEntry("verbose", strconv.Itoa(resolved.Verbose), "0"),
		makeEntry("via", resolved.Via, "bobbin"),
		makeEntry("web-url", resolved.WebURL, backend.DefaultWebURL),
		makeEntry("write.backoff", string(resolved.Write.Backoff), string(backend.DefaultWriteBackoff)),
		makeEntry("write.on-attest-failure", string(resolved.Write.OnAttestFailure), string(backend.DefaultOnAttestFailure)),
		makeEntry("write.retries", strconv.Itoa(resolved.Write.Attempts), strconv.Itoa(backend.DefaultWriteAttempts)),
		makeEntry("write.retry-delay", resolved.Write.RetryDelay.String(), backend.DefaultWriteRetryDelay.String()),
	}
}

func newConfigSetting(key, value, def, source, origin string) backend.ConfigSetting {
	return backend.ConfigSetting{
		Key:       key,
		Value:     value,
		Default:   def,
		IsDefault: source == backend.ConfigSourceDefault,
		Source:    source,
		Origin:    origin,
	}
}

func isCompositeConfigValue(value configValue) bool {
	if _, ok := asConfigTable(value); ok {
		return true
	}
	//nolint:forbidigo // TOML decoder represents arrays as []any
	_, isSlice := value.([]any)
	return isSlice
}

func resolveRequestTimeout(raw configValue) (time.Duration, error) {
	switch value := raw.(type) {
	case time.Duration:
		if value <= 0 {
			return 0, fmt.Errorf("invalid request-timeout %q: must be greater than zero", value)
		}
		return value, nil
	case string:
		trimmed := strings.TrimSpace(value)
		if trimmed == "" {
			return backend.DefaultRequestTimeout, nil
		}
		d, err := time.ParseDuration(trimmed)
		if err != nil {
			return 0, fmt.Errorf("invalid request-timeout %q: %w", value, err)
		}
		if d <= 0 {
			return 0, fmt.Errorf("invalid request-timeout %q: must be greater than zero", value)
		}
		return d, nil
	default:
		return 0, fmt.Errorf("invalid request-timeout %v: expected a duration string such as \"60s\"", raw)
	}
}

func resolveWritePolicy(raw configValue) (backend.WritePolicy, error) {
	table, ok := asConfigTable(raw)
	if !ok {
		return backend.WritePolicy{}, fmt.Errorf("invalid write %v: expected a table", raw)
	}
	defaults := defaultWriteTable()
	writeVal := func(key string) configValue {
		if value, exists := table[key]; exists {
			return value
		}
		return defaults[key]
	}
	retries, err := resolveWriteRetries(writeVal("retries"))
	if err != nil {
		return backend.WritePolicy{}, err
	}
	backoff, err := resolveWriteBackoff(writeVal("backoff"))
	if err != nil {
		return backend.WritePolicy{}, err
	}
	retryDelay, err := resolveWriteRetryDelay(writeVal("retry-delay"))
	if err != nil {
		return backend.WritePolicy{}, err
	}
	onAttestFailure, err := resolveOnAttestFailure(writeVal("on-attest-failure"))
	if err != nil {
		return backend.WritePolicy{}, err
	}
	policy := backend.DefaultWritePolicy()
	policy.Attempts = retries
	policy.Backoff = backoff
	policy.RetryDelay = retryDelay
	policy.OnAttestFailure = onAttestFailure
	if err := backend.ValidateWritePolicy(policy); err != nil {
		return backend.WritePolicy{}, err
	}
	return policy, nil
}

func resolveWriteRetries(raw configValue) (int, error) {
	switch value := raw.(type) {
	case int:
		return value, nil
	case int64:
		if value < math.MinInt || value > math.MaxInt {
			return 0, fmt.Errorf("invalid write.retries %d: out of range", value)
		}
		return int(value), nil
	case uint64:
		if value > math.MaxInt {
			return 0, fmt.Errorf("invalid write.retries %d: out of range", value)
		}
		return int(value), nil
	case string:
		parsed, err := strconv.Atoi(strings.TrimSpace(value))
		if err != nil {
			return 0, fmt.Errorf("invalid write.retries %q: expected an integer between 1 and %d", value, backend.MaxWriteAttempts)
		}
		return parsed, nil
	default:
		return 0, fmt.Errorf("invalid write.retries %v: expected an integer between 1 and %d", raw, backend.MaxWriteAttempts)
	}
}

func resolveWriteBackoff(raw configValue) (backend.BackoffStrategy, error) {
	value, ok := raw.(string)
	if !ok {
		return "", fmt.Errorf("invalid write.backoff %v: expected \"none\", \"constant\", or \"exponential\"", raw)
	}
	return backend.ParseBackoffStrategy(value)
}

func resolveWriteRetryDelay(raw configValue) (time.Duration, error) {
	switch value := raw.(type) {
	case time.Duration:
		return value, nil
	case int:
		return parseMillisDuration(int64(value))
	case int64:
		return parseMillisDuration(value)
	case uint64:
		if value > math.MaxInt64 {
			return 0, fmt.Errorf("invalid write.retry-delay %d: out of range", value)
		}
		return parseMillisDuration(int64(value))
	case string:
		trimmed := strings.TrimSpace(value)
		if trimmed == "" {
			return 0, fmt.Errorf("invalid write.retry-delay %q: expected a duration such as \"250ms\" or integer milliseconds", value)
		}
		if ms, err := strconv.ParseInt(trimmed, 10, 64); err == nil {
			return parseMillisDuration(ms)
		}
		parsed, err := time.ParseDuration(trimmed)
		if err != nil {
			return 0, fmt.Errorf("invalid write.retry-delay %q: %w", value, err)
		}
		return parsed, nil
	default:
		return 0, fmt.Errorf("invalid write.retry-delay %v: expected a duration such as \"250ms\" or integer milliseconds", raw)
	}
}

func parseMillisDuration(ms int64) (time.Duration, error) {
	const maxMillis = math.MaxInt64 / int64(time.Millisecond)
	if ms < 0 || ms > maxMillis {
		return 0, fmt.Errorf("invalid write.retry-delay %d: out of range", ms)
	}
	return time.Duration(ms) * time.Millisecond, nil
}

func resolveOnAttestFailure(raw configValue) (backend.OnAttestFailure, error) {
	value, ok := raw.(string)
	if !ok {
		return "", fmt.Errorf("invalid write.on-attest-failure %v: expected \"defer\", \"rollback\", or \"keep\"", raw)
	}
	return backend.ParseOnAttestFailure(value)
}

func SplitConfigFileList(raw string) []string {
	if raw == "" {
		return nil
	}
	var paths []string
	for _, path := range filepath.SplitList(raw) {
		if path != "" {
			paths = append(paths, path)
		}
	}
	return paths
}

func SplitConfigOverrideLines(raw string) []string {
	if raw == "" {
		return nil
	}
	var items []string
	for line := range strings.SplitSeq(raw, "\n") {
		line = strings.TrimSuffix(line, "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		items = append(items, line)
	}
	return items
}

func parseConfigOverride(item string) ([]string, configValue, error) {
	for index := range len(item) {
		if item[index] != '=' {
			continue
		}
		path, ok := parseConfigKeyPath(strings.TrimSpace(item[:index]))
		if !ok {
			continue
		}
		return path, parseConfigOverrideValue(item[index+1:]), nil
	}
	return nil, nil, errors.New("expected KEY=VALUE")
}

func parseConfigKeyPath(name string) ([]string, bool) {
	if name == "" || strings.ContainsAny(name, "\r\n") {
		return nil, false
	}
	first, ok := extractSentinelPath(name, 0)
	if !ok {
		return nil, false
	}
	second, ok := extractSentinelPath(name, 1)
	if !ok || !slices.Equal(first, second) {
		return nil, false
	}
	return first, true
}

func extractSentinelPath(name string, sentinel int64) ([]string, bool) {
	table, err := decodeTOML([]byte(fmt.Sprintf("%s = %d\n", name, sentinel)))
	if err != nil {
		return nil, false
	}
	var path []string
	current := table
	for {
		if len(current) != 1 {
			return nil, false
		}
		var key string
		var next configValue
		for k, v := range current {
			key, next = k, v
		}
		path = append(path, key)
		if nested, ok := asConfigTable(next); ok {
			current = nested
			continue
		}
		value, ok := next.(int64)
		return path, ok && value == sentinel
	}
}

func parseConfigOverrideValue(raw string) configValue {
	if raw == "" {
		return ""
	}
	trimmed := strings.TrimSpace(raw)
	if strings.ContainsAny(trimmed, "\r\n") &&
		!strings.HasPrefix(trimmed, `"""`) &&
		!strings.HasPrefix(trimmed, `'''`) &&
		!strings.HasPrefix(trimmed, "[") {
		return raw
	}
	table, err := decodeTOML([]byte("value = " + raw + "\n"))
	if err == nil && len(table) == 1 {
		if value, ok := table["value"]; ok {
			return value
		}
	}
	return raw
}

func readConfigFile(path string) (configTable, error) {
	//nolint:gosec // config file path is explicitly selected by the user or XDG config search
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return decodeTOML(data)
}

func decodeTOML(data []byte) (configTable, error) {
	decoder, err := viper.NewCodecRegistry().Decoder(configType)
	if err != nil {
		return nil, err
	}
	//nolint:forbidigo // viper.Decoder.Decode requires map[string]any
	raw := map[string]any{}
	if err := decoder.Decode(data, raw); err != nil {
		return nil, err
	}
	return configTable(raw), nil
}

func asConfigTable(value configValue) (configTable, bool) {
	switch typed := value.(type) {
	case configTable:
		return typed, true
	//nolint:forbidigo // TOML decoder produces map[string]any for nested tables
	case map[string]any:
		return configTable(typed), true
	default:
		return nil, false
	}
}

func mergeConfigTable(dst, src configTable) {
	for key, value := range src {
		if incoming, ok := asConfigTable(value); ok {
			if existing, ok := asConfigTable(dst[key]); ok {
				mergeConfigTable(existing, incoming)
				continue
			}
			cloned := make(configTable, len(incoming))
			mergeConfigTable(cloned, incoming)
			dst[key] = cloned
			continue
		}
		dst[key] = cloneConfigValue(value)
	}
}

func setConfigPath(table configTable, path []string, value configValue) {
	if len(path) == 0 {
		return
	}
	current := table
	for _, segment := range path[:len(path)-1] {
		next, ok := asConfigTable(current[segment])
		if !ok {
			next = make(configTable)
			current[segment] = next
		}
		current = next
	}
	current[path[len(path)-1]] = cloneConfigValue(value)
}

func cloneConfigValue(value configValue) configValue {
	if nested, ok := asConfigTable(value); ok {
		cloned := make(configTable, len(nested))
		mergeConfigTable(cloned, nested)
		return cloned
	}
	//nolint:forbidigo // TOML decoder produces []any for arrays
	if items, ok := value.([]any); ok {
		//nolint:forbidigo // preserve decoded TOML array representation
		cloned := make([]any, len(items))
		for i, item := range items {
			cloned[i] = cloneConfigValue(item)
		}
		return cloned
	}
	return value
}

func configSearchDirs() []string {
	var dirs []string
	if xdg := os.Getenv("XDG_CONFIG_HOME"); xdg != "" {
		dirs = append(dirs, filepath.Join(xdg, "tg"))
	} else if home, err := os.UserHomeDir(); err == nil {
		dirs = append(dirs, filepath.Join(home, ".config", "tg"))
	}
	return dirs
}

const (
	// OAuthCallbackHost is the loopback address the OAuth callback server
	// binds. The port is allocated dynamically per login (RFC 8252), not pinned
	// here, to avoid clashes with other local services.
	OAuthCallbackHost = "127.0.0.1"
	OAuthCallbackPath = "/callback"

	// Version is the CLI version reported by --version and the man page
	// header. It is bumped by `just release` at tag time; on master between
	// releases it reads as the last released version.
	Version = "0.14.0"
)

func FlagSettingsFromFlagSet(flags *pflag.FlagSet) FlagSettings {
	config, _ := flags.GetString("config")
	configFiles, _ := flags.GetStringArray("config-file")
	configOverrides, _ := flags.GetStringArray("config-set")
	appview, _ := flags.GetString("appview")
	webURL, _ := flags.GetString("web-url")
	account, _ := flags.GetString("account")
	actAs, _ := flags.GetString("act-as")
	readAuth, _ := flags.GetString("read-auth")
	anonymous, _ := flags.GetBool("anonymous")
	quiet, _ := flags.GetBool("quiet")
	verbose, _ := flags.GetCount("verbose")
	debug, _ := flags.GetBool("debug")
	foster, _ := flags.GetString("foster-knot")
	via, _ := flags.GetString("via")
	jetstream, _ := flags.GetString("jetstream")
	requestTimeout, _ := flags.GetDuration("request-timeout")
	writeRetries, _ := flags.GetInt("write-retries")
	writeBackoff, _ := flags.GetString("write-backoff")
	writeRetryDelay, _ := flags.GetDuration("write-retry-delay")
	onAttestFailure, _ := flags.GetString("on-attest-failure")
	colorFlag, _ := flags.GetString("color")
	hyperlinksFlag, _ := flags.GetString("hyperlinks")
	graphicsFlag, _ := flags.GetString("graphics")
	themeFlag, _ := flags.GetString("theme")
	pager, _ := flags.GetString("pager")
	diffPager, _ := flags.GetString("diff-pager")
	noPager, _ := flags.GetBool("no-pager")
	editorCmd, _ := flags.GetString("editor")
	interactive, _ := flags.GetString("interactive")
	nonInteractive, _ := flags.GetBool("non-interactive")
	jsonOutput, _ := flags.GetBool("json")
	markdownOutput, _ := flags.GetBool("markdown")
	templateFlag, _ := flags.GetString("template")
	templateSet := flags.Changed("template")
	return FlagSettings{
		ConfigPath:      config,
		ConfigSet:       flags.Changed("config"),
		ConfigFiles:     configFiles,
		ConfigOverrides: configOverrides,
		Appview:         appview, AppviewSet: flags.Changed("appview"),
		WebURL: webURL, WebURLSet: flags.Changed("web-url"),
		Account: account, AccountSet: flags.Changed("account"),
		ActAs: actAs, ActAsSet: flags.Changed("act-as"),
		ReadAuth: readAuth, ReadAuthSet: flags.Changed("read-auth"),
		Anonymous: anonymous, AnonymousSet: flags.Changed("anonymous"),
		Quiet: quiet, QuietSet: flags.Changed("quiet"),
		Verbose: verbose, VerboseSet: flags.Changed("verbose"),
		Debug: debug, DebugSet: flags.Changed("debug"),
		FosterKnot: foster, FosterKnotSet: flags.Changed("foster-knot"),
		Via: via, ViaSet: flags.Changed("via"),
		Jetstream: jetstream, JetstreamSet: flags.Changed("jetstream"),
		RequestTimeout: requestTimeout, RequestTimeoutSet: flags.Changed("request-timeout"),
		WriteRetries: writeRetries, WriteRetriesSet: flags.Changed("write-retries"),
		WriteBackoff: writeBackoff, WriteBackoffSet: flags.Changed("write-backoff"),
		WriteRetryDelay: writeRetryDelay, WriteRetryDelaySet: flags.Changed("write-retry-delay"),
		OnAttestFailure: onAttestFailure, OnAttestFailureSet: flags.Changed("on-attest-failure"),
		Color: colorFlag, ColorSet: flags.Changed("color"),
		Hyperlinks: hyperlinksFlag, HyperlinksSet: flags.Changed("hyperlinks"),
		Graphics: graphicsFlag, GraphicsSet: flags.Changed("graphics"),
		Theme: themeFlag, ThemeSet: flags.Changed("theme"),
		Template: templateFlag, TemplateSet: templateSet,
		JSONOutput:     jsonOutput,
		MarkdownOutput: markdownOutput,
		Pager:          pager, PagerSet: flags.Changed("pager"),
		DiffPager: diffPager, DiffPagerSet: flags.Changed("diff-pager"),
		NoPager: noPager, NoPagerSet: flags.Changed("no-pager"),
		Editor: editorCmd, EditorSet: flags.Changed("editor"),
		Interactive: interactive, InteractiveSet: flags.Changed("interactive"),
		NonInteractive: nonInteractive, NonInteractiveSet: flags.Changed("non-interactive"),
		StructuredOutput: jsonOutput || markdownOutput || (templateSet && templateFlag != "default"),
	}
}

func ConfigureRoot(rootCmd *cobra.Command) {
	ConfigureRootWithDefaults(rootCmd, false)
}

func ConfigureRootWithDefaults(rootCmd *cobra.Command, defaultQuiet bool) {
	rootCmd.PersistentFlags().String("config", "", "Config file (default: $XDG_CONFIG_HOME/tg/config.toml)")
	rootCmd.PersistentFlags().StringArray("config-file", nil, "Read additional config from a TOML file, layered after the primary config (repeatable)")
	rootCmd.PersistentFlags().StringArray("config-set", nil, "Set a config option for this command as KEY=VALUE (repeatable)")
	rootCmd.PersistentFlags().Bool("json", false, "Print JSON output")
	rootCmd.PersistentFlags().Bool("markdown", false, "Print raw Markdown output (for data commands)")
	rootCmd.PersistentFlags().StringP("template", "T", "", `Output template: default, json, markdown, a named template from [templates], or a template expression (see "tg config templates")`)
	rootCmd.PersistentFlags().Bool("quiet", defaultQuiet, "Silence status messages, warnings, and hints")
	rootCmd.PersistentFlags().Count("verbose", "Print redacted diagnostic logs to stderr; repeat or pass =1..3 for more detail")
	rootCmd.PersistentFlags().Bool("debug", false, "Enable debug diagnostic logs on stderr (shorthand for --verbose=2)")
	rootCmd.PersistentFlags().String("foster-knot", "", "Foster knot origin for legacy social history reads")
	rootCmd.PersistentFlags().String("via", "bobbin", "Repository read source: bobbin (default) or knot (direct repo DID reads without Bobbin)")
	rootCmd.PersistentFlags().String("jetstream", backend.DefaultJetstream, "Jetstream WebSocket URL for live public PR watch (empty to poll)")
	rootCmd.PersistentFlags().String("appview", DefaultAppview, "Appview URL")
	rootCmd.PersistentFlags().String("web-url", backend.DefaultWebURL, "Base URL for generated web links")
	rootCmd.PersistentFlags().String("account", "", "Account handle or DID")
	rootCmd.PersistentFlags().String("act-as", "", "Organization handle or DID to act on behalf of for this command")
	rootCmd.PersistentFlags().String("read-auth", "viewer", "Bobbin read auth mode: viewer, proxied, signed, or none")
	rootCmd.PersistentFlags().Bool("anonymous", false, "Read Bobbin publicly without viewer authentication (shorthand for --read-auth none)")
	rootCmd.PersistentFlags().Duration("request-timeout", backend.DefaultRequestTimeout, "Timeout for network requests and identity resolution")
	rootCmd.PersistentFlags().Int("write-retries", backend.DefaultWriteAttempts, "Maximum attempts per write step (1 disables retries; max 10)")
	rootCmd.PersistentFlags().String("write-backoff", string(backend.DefaultWriteBackoff), "Retry backoff strategy for writes: none, constant, or exponential")
	rootCmd.PersistentFlags().Duration("write-retry-delay", backend.DefaultWriteRetryDelay, "Initial delay before retrying a write (e.g. 250ms)")
	rootCmd.PersistentFlags().String("on-attest-failure", string(backend.DefaultOnAttestFailure), "Action when write attestation fails after retries: defer, rollback, or keep")
	rootCmd.PersistentFlags().String("color", string(ColorAuto), "When to colorize output: auto, always, or never")
	rootCmd.PersistentFlags().String("hyperlinks", string(HyperlinksAuto), "When to emit OSC 8 terminal hyperlinks: auto, always, or never")
	rootCmd.PersistentFlags().String("graphics", string(GraphicsAuto), "Terminal graphics for avatars and README images: auto, kitty, static, or none")
	rootCmd.PersistentFlags().String("theme", ThemeDefault, `Color theme: default, base16, a built-in/custom Base16 name, or a YAML/TOML scheme path (see "tg config themes")`)
	rootCmd.PersistentFlags().String("pager", "", "Pager command for terminal output (false, cat, or empty to disable)")
	rootCmd.PersistentFlags().String("diff-pager", "", "Pager command for diff output (defaults to pager)")
	rootCmd.PersistentFlags().Bool("no-pager", false, "Disable output paging (overrides pager and diff-pager)")
	rootCmd.PersistentFlags().String("editor", "", "Editor command for composing drafts")
	rootCmd.PersistentFlags().String("interactive", "auto", "Interactive mode: auto, always, or never")
	rootCmd.PersistentFlags().Bool("non-interactive", false, "Disable interactive prompts and editor launches (shorthand for --interactive never)")
}

func CompleteStaticValues(values ...string) func(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective) {
	return func(_ *cobra.Command, _ []string, toComplete string) ([]string, cobra.ShellCompDirective) {
		var matches []string
		for _, value := range values {
			if strings.HasPrefix(value, toComplete) {
				matches = append(matches, value)
			}
		}
		return matches, cobra.ShellCompDirectiveNoFileComp
	}
}

func CompleteThemeFlag(_ *cobra.Command, _ []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	prefix := strings.ToLower(toComplete)
	seen := make(map[string]struct{})
	dirs := themeSearchDirs()
	shadowed := base16.ShadowedSlugsInDirs(dirs)
	candidates := []string{ThemeDefault, ThemeBase16}
	for _, userTheme := range base16.DiscoverInDirs(dirs) {
		if !isSelectableThemeName(userTheme.Slug) || SanitizeTerminalText(userTheme.Slug) != userTheme.Slug {
			continue
		}
		candidates = append(candidates, userTheme.Slug)
	}
	for _, preset := range base16.BuiltinPresets() {
		if _, masked := shadowed[strings.ToLower(preset.Slug)]; masked {
			continue
		}
		candidates = append(candidates, preset.Slug)
	}
	var matches []string
	for _, name := range candidates {
		key := strings.ToLower(name)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		if strings.HasPrefix(key, prefix) {
			matches = append(matches, name)
		}
	}
	return matches, cobra.ShellCompDirectiveDefault
}
