package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/viper"

	"github.com/alyraffauf/tg/internal/app"
)

const (
	defaultAppview = "https://api.tangled.org"
	configName     = "config"
	configType     = "toml"
)

// config resolves values with the following precedence (highest to lowest):
// command-line flags, environment variables prefixed TG_, config file, defaults.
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
	Knot            string
	SSHPort         string
	Protocol        string
	RequestTimeout  time.Duration
}

type flagSettings struct {
	FosterKnot        string
	FosterKnotSet     bool
	Via               string
	ViaSet            bool
	Jetstream         string
	JetstreamSet      bool
	ConfigPath        string
	Appview           string
	WebURL            string
	Account           string
	ActAs             string
	ActAsSet          bool
	ReadAuth          string
	ReadAuthSet       bool
	Anonymous         bool
	AnonymousSet      bool
	RequestTimeout    time.Duration
	RequestTimeoutSet bool
	StructuredOutput  bool
	ConfigSet         bool
	AppviewSet        bool
	WebURLSet         bool
	AccountSet        bool
}

func loadConfig(flags flagSettings) (settings, error) {
	config := viper.NewWithOptions(viper.KeyDelimiter("."))
	configPath := flags.ConfigPath
	explicitConfig := flags.ConfigSet
	if !explicitConfig && configPath == "" {
		configPath = os.Getenv("TG_CONFIG")
		explicitConfig = configPath != ""
	}
	config.SetConfigName(configName)
	config.SetConfigType(configType)

	if configPath != "" {
		config.SetConfigFile(configPath)
	} else {
		for _, dir := range configSearchDirs() {
			config.AddConfigPath(dir)
		}
	}

	config.SetEnvPrefix("TG")
	config.SetEnvKeyReplacer(strings.NewReplacer(".", "_", "-", "_"))
	config.AutomaticEnv()
	config.SetDefault("appview", defaultAppview)
	config.SetDefault("web-url", app.DefaultWebURL)
	config.SetDefault("foster-knot", "")
	config.SetDefault("via", "bobbin")
	config.SetDefault("jetstream", app.DefaultJetstream)
	config.SetDefault("account", "")
	config.SetDefault("act-as", "")
	config.SetDefault("read-auth", "viewer")
	config.SetDefault("anonymous", false)
	config.SetDefault("knot", "")
	config.SetDefault("ssh-port", "22")
	config.SetDefault("protocol", "ssh")
	config.SetDefault("request-timeout", app.DefaultRequestTimeout.String())

	if err := config.ReadInConfig(); err != nil {
		if _, notFound := errors.AsType[viper.ConfigFileNotFoundError](err); !notFound {
			return settings{}, fmt.Errorf("read config: %w", err)
		}
		if explicitConfig {
			return settings{}, fmt.Errorf("read config %q: %w", configPath, err)
		}
	}
	requestTimeout, err := resolveRequestTimeout(config, flags)
	if err != nil {
		return settings{}, err
	}
	resolved := settings{
		Appview:        config.GetString("appview"),
		WebURL:         config.GetString("web-url"),
		FosterKnot:     config.GetString("foster-knot"),
		Via:            config.GetString("via"),
		Jetstream:      config.GetString("jetstream"),
		Account:        config.GetString("account"),
		ActAs:          config.GetString("act-as"),
		ReadAuth:       config.GetString("read-auth"),
		Anonymous:      config.GetBool("anonymous"),
		Knot:           config.GetString("knot"),
		SSHPort:        config.GetString("ssh-port"),
		Protocol:       config.GetString("protocol"),
		RequestTimeout: requestTimeout,
	}
	if value, present := os.LookupEnv("TG_JETSTREAM"); present {
		resolved.Jetstream = value
	}
	if value, present := os.LookupEnv("TG_ACCOUNT"); present && strings.TrimSpace(value) != "" {
		resolved.Account = value
		resolved.AccountExplicit = true
	}
	return applyFlagSettings(resolved, flags), nil
}

func resolveRequestTimeout(config *viper.Viper, flags flagSettings) (time.Duration, error) {
	if flags.RequestTimeoutSet {
		if flags.RequestTimeout <= 0 {
			return 0, fmt.Errorf("invalid request-timeout %q: must be greater than zero", flags.RequestTimeout)
		}
		return flags.RequestTimeout, nil
	}
	raw := config.Get("request-timeout")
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

func applyFlagSettings(resolved settings, flags flagSettings) settings {
	if flags.FosterKnotSet {
		resolved.FosterKnot = flags.FosterKnot
	}
	if flags.ViaSet {
		resolved.Via = flags.Via
	}
	if flags.JetstreamSet {
		resolved.Jetstream = flags.Jetstream
	}
	if flags.AppviewSet {
		resolved.Appview = flags.Appview
	}
	if flags.WebURLSet {
		resolved.WebURL = flags.WebURL
	}
	if flags.AccountSet {
		resolved.Account = flags.Account
		resolved.AccountExplicit = true
	}
	if flags.ActAsSet {
		resolved.ActAs = flags.ActAs
	}
	if flags.ReadAuthSet {
		resolved.ReadAuth = flags.ReadAuth
	}
	if flags.AnonymousSet {
		resolved.Anonymous = flags.Anonymous
	}
	if resolved.Anonymous {
		resolved.ReadAuth = "none"
	}
	return resolved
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
