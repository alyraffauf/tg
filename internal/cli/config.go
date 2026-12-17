package cli

import (
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/viper"

	"github.com/alyraffauf/tg/internal/app"
)

const (
	defaultAppview   = "https://api.tangled.org"
	configName       = "config"
	configType       = "toml"
	configFilesEnv   = "TG_CONFIG_FILES"
	configItemsEnv   = "TG_CONFIG_ITEMS"
	configFileFlag   = "--config-file"
	configOverrideFl = "--config-set"
)

// configTable holds arbitrary decoded TOML configuration tables.
//
//nolint:forbidigo // TOML configuration tables store arbitrary dynamic values across layers
type configTable map[string]any

// configValue is an arbitrary decoded TOML configuration value.
//
//nolint:forbidigo // TOML configuration entries store arbitrary dynamic values across layers
type configValue any

// settings holds resolved CLI configuration values in increasing precedence:
// defaults, standard environment variables (PAGER, VISUAL, EDITOR), primary
// config file (--config / TG_CONFIG / XDG config.toml), checkout Git config
// (tangled.user for account pinning), TG_* environment variables, layered
// config files (TG_CONFIG_FILES then --config-file), per-command key=value
// overrides (TG_CONFIG_ITEMS then --config-set), and dedicated command-line
// flags.
type settings struct {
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
	UI              terminalConfig
	Values          configTable
	Write           app.WritePolicy
	Templates       templateConfig
	UISettings      uiSettings
}

type flagSettings struct {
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
	ConfigSet          bool
	AppviewSet         bool
	WebURLSet          bool
	AccountSet         bool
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
}

func loadConfig(flags flagSettings) (settings, error) {
	merged := defaultConfigTable()
	uiValues := standardEnvUIValues()

	if err := applyPrimaryConfigLayer(merged, &uiValues, flags); err != nil {
		return settings{}, err
	}
	accountExplicit := applyEnvLayer(merged, &uiValues)
	if setAccount, err := applyAdditionalConfigFiles(merged, &uiValues, splitConfigFileList(os.Getenv(configFilesEnv)), configFilesEnv); err != nil {
		return settings{}, err
	} else if setAccount {
		accountExplicit = true
	}
	if setAccount, err := applyAdditionalConfigFiles(merged, &uiValues, flags.ConfigFiles, configFileFlag); err != nil {
		return settings{}, err
	} else if setAccount {
		accountExplicit = true
	}
	if setAccount, err := applyConfigOverrides(merged, &uiValues, splitConfigOverrideLines(os.Getenv(configItemsEnv)), configItemsEnv); err != nil {
		return settings{}, err
	} else if setAccount {
		accountExplicit = true
	}
	if setAccount, err := applyConfigOverrides(merged, &uiValues, flags.ConfigOverrides, configOverrideFl); err != nil {
		return settings{}, err
	} else if setAccount {
		accountExplicit = true
	}
	if applyFlagLayer(merged, flags) {
		accountExplicit = true
	}

	resolved, err := resolveSettings(merged, uiValues, flags, accountExplicit, shouldDeferColorErrors(flags))
	if err != nil {
		return settings{}, err
	}
	if flags.TemplateSet {
		resolved.Templates.Default = flags.Template
	}
	return resolved, nil
}

func shouldDeferColorErrors(flags flagSettings) bool {
	if flags.JSONOutput || flags.MarkdownOutput {
		return true
	}
	return flags.TemplateSet && (flags.Template == "json" || flags.Template == "markdown")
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
		"retries":           app.DefaultWriteAttempts,
		"backoff":           string(app.DefaultWriteBackoff),
		"retry-delay":       app.DefaultWriteRetryDelay.String(),
		"on-attest-failure": string(app.DefaultOnAttestFailure),
	}
}

func defaultConfigTable() configTable {
	return configTable{
		"appview":         defaultAppview,
		"web-url":         app.DefaultWebURL,
		"foster-knot":     "",
		"via":             "bobbin",
		"jetstream":       app.DefaultJetstream,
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
		"request-timeout": app.DefaultRequestTimeout.String(),
		"write":           defaultWriteTable(),
		"ui": configTable{
			"color":      string(colorAuto),
			"hyperlinks": string(hyperlinksAuto),
			"graphics":   string(graphicsAuto),
		},
	}
}

var knownConfigSections = map[string]struct{}{
	"ui":     {},
	"colors": {},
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

func applyPrimaryConfigLayer(merged configTable, uiValues *configFileUIValues, flags flagSettings) error {
	configPath := flags.ConfigPath
	explicitConfig := flags.ConfigSet || configPath != ""
	if !explicitConfig {
		configPath = os.Getenv("TG_CONFIG")
		explicitConfig = configPath != ""
	}
	if explicitConfig {
		if configPath == "" {
			return fmt.Errorf("read config %q: path must not be empty", configPath)
		}
		table, err := readConfigFile(configPath)
		if err != nil {
			return fmt.Errorf("read config %q: %w", configPath, err)
		}
		applyTableUIValues(uiValues, table)
		mergeConfigTable(merged, normalizeKnownTopLevelKeys(table))
		return nil
	}
	for _, dir := range configSearchDirs() {
		for _, filename := range []string{configName + "." + configType, configName} {
			candidate := filepath.Join(dir, filename)
			table, err := readConfigFile(candidate)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return fmt.Errorf("read config %q: %w", candidate, err)
			}
			applyTableUIValues(uiValues, table)
			mergeConfigTable(merged, normalizeKnownTopLevelKeys(table))
			return nil
		}
	}
	return nil
}

func applyEnvLayer(merged configTable, uiValues *configFileUIValues) bool {
	for _, mapping := range envKeyMappings {
		if value := os.Getenv(mapping.env); value != "" {
			merged[mapping.key] = value
		}
	}
	if value, present := os.LookupEnv("TG_VERBOSE"); present {
		merged["verbose"] = value
	}
	if value, present := os.LookupEnv("TG_LOG"); present {
		merged["log"] = value
	}
	if value, present := os.LookupEnv("TG_JETSTREAM"); present {
		merged["jetstream"] = value
	}
	applyNestedEnvLayer(merged, uiValues)
	if value, present := os.LookupEnv("TG_ACCOUNT"); present && strings.TrimSpace(value) != "" {
		merged["account"] = value
		return true
	}
	return false
}

func applyNestedEnvLayer(merged configTable, uiValues *configFileUIValues) {
	for _, mapping := range writeEnvKeyMappings {
		if value := os.Getenv(mapping.env); value != "" {
			setConfigPath(merged, []string{"write", mapping.key}, value)
		}
	}
	for _, mapping := range uiEnvKeyMappings {
		if value, ok := lookupEnv(mapping.env); ok && value != "" {
			setConfigPath(merged, mapping.path, value)
		}
	}
	applyTGEnvUIValues(uiValues)
	if value, present := os.LookupEnv("TG_TEMPLATE"); present && strings.TrimSpace(value) != "" {
		merged["template"] = value
		setConfigPath(merged, []string{"ui", "template"}, value)
	}
	if value, present := os.LookupEnv("TG_UI_TEMPLATE"); present && strings.TrimSpace(value) != "" {
		setConfigPath(merged, []string{"ui", "template"}, value)
	}
}

func applyAdditionalConfigFiles(merged configTable, uiValues *configFileUIValues, paths []string, source string) (bool, error) {
	var accountExplicit bool
	for _, path := range paths {
		if path == "" {
			return false, fmt.Errorf("read config file %q (%s): path must not be empty", path, source)
		}
		table, err := readConfigFile(path)
		if err != nil {
			return false, fmt.Errorf("read config file %q (%s): %w", path, source, err)
		}
		applyTableUIValues(uiValues, table)
		normalized := normalizeKnownTopLevelKeys(table)
		if _, hasAccount := normalized["account"]; hasAccount {
			accountExplicit = true
		}
		mergeConfigTable(merged, normalized)
	}
	return accountExplicit, nil
}

func applyConfigOverrides(merged configTable, uiValues *configFileUIValues, items []string, source string) (bool, error) {
	var accountExplicit bool
	for _, item := range items {
		path, value, err := parseConfigOverride(item)
		if err != nil {
			return false, fmt.Errorf("invalid config override %q (%s): %w", item, source, err)
		}
		applyOverrideUIValue(uiValues, path, value)
		var setsAccount bool
		value, setsAccount = normalizeConfigOverride(path, value)
		if setsAccount {
			accountExplicit = true
		}
		setConfigPath(merged, path, value)
	}
	return accountExplicit, nil
}

func normalizeConfigOverride(path []string, value configValue) (configValue, bool) {
	if len(path) == 0 {
		return value, false
	}
	lower := strings.ToLower(path[0])
	if _, known := knownConfigKeys[lower]; known {
		path[0] = lower
	} else if lower == "write" {
		value = normalizeWriteOverride(path, value)
	} else if _, section := knownConfigSections[lower]; section {
		path[0] = lower
		if lower == "ui" && len(path) > 1 {
			path[1] = strings.ToLower(path[1])
		}
	}
	return value, path[0] == "account"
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
			if lower == "ui" {
				value = normalizeUISectionValue(value)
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

func applyFlagLayer(merged configTable, flags flagSettings) bool {
	if flags.FosterKnotSet {
		merged["foster-knot"] = flags.FosterKnot
	}
	if flags.ViaSet {
		merged["via"] = flags.Via
	}
	if flags.JetstreamSet {
		merged["jetstream"] = flags.Jetstream
	}
	if flags.AppviewSet {
		merged["appview"] = flags.Appview
	}
	if flags.WebURLSet {
		merged["web-url"] = flags.WebURL
	}
	if flags.AccountSet {
		merged["account"] = flags.Account
	}
	if flags.ActAsSet {
		merged["act-as"] = flags.ActAs
	}
	if flags.ReadAuthSet {
		merged["read-auth"] = flags.ReadAuth
	}
	if flags.AnonymousSet {
		merged["anonymous"] = flags.Anonymous
	}
	if flags.RequestTimeoutSet {
		merged["request-timeout"] = flags.RequestTimeout
	}
	applyLoggingFlagLayer(merged, flags)
	applyWriteFlagLayer(merged, flags)
	applyUIFlagLayer(merged, flags)
	return flags.AccountSet
}

func applyLoggingFlagLayer(merged configTable, flags flagSettings) {
	if flags.QuietSet {
		merged["quiet"] = flags.Quiet
	}
	if flags.VerboseSet {
		merged["verbose"] = flags.Verbose
	}
	if flags.DebugSet {
		merged["debug"] = flags.Debug
	}
}

func applyWriteFlagLayer(merged configTable, flags flagSettings) {
	if flags.WriteRetriesSet {
		setConfigPath(merged, []string{"write", "retries"}, flags.WriteRetries)
	}
	if flags.WriteBackoffSet {
		setConfigPath(merged, []string{"write", "backoff"}, flags.WriteBackoff)
	}
	if flags.WriteRetryDelaySet {
		setConfigPath(merged, []string{"write", "retry-delay"}, flags.WriteRetryDelay)
	}
	if flags.OnAttestFailureSet {
		setConfigPath(merged, []string{"write", "on-attest-failure"}, flags.OnAttestFailure)
	}
}

func applyUIFlagLayer(merged configTable, flags flagSettings) {
	if flags.ColorSet {
		setConfigPath(merged, []string{"ui", "color"}, flags.Color)
	}
	if flags.HyperlinksSet {
		setConfigPath(merged, []string{"ui", "hyperlinks"}, flags.Hyperlinks)
	}
	if flags.GraphicsSet {
		setConfigPath(merged, []string{"ui", "graphics"}, flags.Graphics)
	}
}

func resolveSettings(merged configTable, uiValues configFileUIValues, flags flagSettings, accountExplicit, deferColorErrors bool) (settings, error) {
	requestTimeout, err := resolveRequestTimeout(merged["request-timeout"])
	if err != nil {
		return settings{}, err
	}
	verbose, err := resolveVerboseValue(merged["verbose"])
	if err != nil {
		return settings{}, err
	}
	writePolicy, err := resolveWritePolicy(merged["write"])
	if err != nil {
		return settings{}, err
	}
	uiConfig, err := resolveTerminalConfig(merged, deferColorErrors)
	if err != nil {
		return settings{}, err
	}
	ui, err := resolveUISettingsLayered(uiValues, flags)
	if err != nil {
		return settings{}, err
	}
	v := viper.NewWithOptions(viper.KeyDelimiter("\x00"))
	for key := range knownConfigKeys {
		if key == "request-timeout" || key == "verbose" {
			continue
		}
		value := merged[key]
		if isCompositeConfigValue(value) {
			return settings{}, fmt.Errorf("invalid %s: expected a scalar value", key)
		}
		v.Set(key, value)
	}
	logFilter := v.GetString("log")
	if err := app.ValidateLogFilter(logFilter); err != nil {
		return settings{}, err
	}
	templates, tplErr := loadTemplateConfigFromTable(merged)
	if tplErr != nil {
		// Defer template config errors so --json and --markdown callers (including MCP)
		// continue to work even if a user's [templates], [template-aliases], or [colors]
		// table has an error.
		templates = templateConfig{Default: "default", LoadErr: tplErr}
	}
	resolved := settings{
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
	if resolved.Anonymous {
		resolved.ReadAuth = "none"
	}
	return resolved, nil
}

func resolveTerminalConfig(merged configTable, deferColorErrors bool) (terminalConfig, error) {
	uiTable, ok := asConfigTable(merged["ui"])
	if !ok {
		return terminalConfig{}, fmt.Errorf("invalid ui section %v: expected a TOML table", merged["ui"])
	}
	colorRaw, err := resolveUIStringValue(uiTable, "color")
	if err != nil {
		return terminalConfig{}, err
	}
	colorVal, err := parseColorMode(colorRaw)
	if err != nil {
		return terminalConfig{}, err
	}
	hyperlinksRaw, err := resolveUIStringValue(uiTable, "hyperlinks")
	if err != nil {
		return terminalConfig{}, err
	}
	hyperlinksVal, err := parseHyperlinksMode(hyperlinksRaw)
	if err != nil {
		return terminalConfig{}, err
	}
	graphicsRaw, err := resolveUIStringValue(uiTable, "graphics")
	if err != nil {
		return terminalConfig{}, err
	}
	graphicsVal, err := parseGraphicsMode(graphicsRaw)
	if err != nil {
		return terminalConfig{}, err
	}
	colors, err := resolveColorOverrides(merged)
	if err != nil {
		if !deferColorErrors {
			return terminalConfig{}, err
		}
		colors = map[string]styleSpec{}
	}
	return terminalConfig{
		Color:      colorVal,
		Hyperlinks: hyperlinksVal,
		Graphics:   graphicsVal,
		Colors:     colors,
	}, nil
}

func resolveUIStringValue(uiTable configTable, key string) (string, error) {
	raw, exists := uiTable[key]
	if !exists || raw == nil {
		return string(colorAuto), nil
	}
	str, ok := raw.(string)
	if !ok {
		return "", fmt.Errorf("invalid ui.%s %v: expected a string", key, raw)
	}
	return str, nil
}

func resolveColorOverrides(merged configTable) (map[string]styleSpec, error) {
	raw, exists := merged["colors"]
	if !exists || raw == nil {
		return map[string]styleSpec{}, nil
	}
	table, ok := asConfigTable(raw)
	if !ok {
		return nil, fmt.Errorf("invalid colors section %v: expected a TOML table", raw)
	}
	return parseColorOverrides(table)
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
			return app.DefaultRequestTimeout, nil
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

func resolveWritePolicy(raw configValue) (app.WritePolicy, error) {
	table, ok := asConfigTable(raw)
	if !ok {
		return app.WritePolicy{}, fmt.Errorf("invalid write %v: expected a table", raw)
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
		return app.WritePolicy{}, err
	}
	backoff, err := resolveWriteBackoff(writeVal("backoff"))
	if err != nil {
		return app.WritePolicy{}, err
	}
	retryDelay, err := resolveWriteRetryDelay(writeVal("retry-delay"))
	if err != nil {
		return app.WritePolicy{}, err
	}
	onAttestFailure, err := resolveOnAttestFailure(writeVal("on-attest-failure"))
	if err != nil {
		return app.WritePolicy{}, err
	}
	policy := app.DefaultWritePolicy()
	policy.Attempts = retries
	policy.Backoff = backoff
	policy.RetryDelay = retryDelay
	policy.OnAttestFailure = onAttestFailure
	if err := app.ValidateWritePolicy(policy); err != nil {
		return app.WritePolicy{}, err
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
			return 0, fmt.Errorf("invalid write.retries %q: expected an integer between 1 and %d", value, app.MaxWriteAttempts)
		}
		return parsed, nil
	default:
		return 0, fmt.Errorf("invalid write.retries %v: expected an integer between 1 and %d", raw, app.MaxWriteAttempts)
	}
}

func resolveWriteBackoff(raw configValue) (app.BackoffStrategy, error) {
	value, ok := raw.(string)
	if !ok {
		return "", fmt.Errorf("invalid write.backoff %v: expected \"none\", \"constant\", or \"exponential\"", raw)
	}
	return app.ParseBackoffStrategy(value)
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

func resolveOnAttestFailure(raw configValue) (app.OnAttestFailure, error) {
	value, ok := raw.(string)
	if !ok {
		return "", fmt.Errorf("invalid write.on-attest-failure %v: expected \"defer\", \"rollback\", or \"keep\"", raw)
	}
	return app.ParseOnAttestFailure(value)
}

func splitConfigFileList(raw string) []string {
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

func splitConfigOverrideLines(raw string) []string {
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
