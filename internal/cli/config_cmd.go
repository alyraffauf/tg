package cli

import (
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

var configKeys = []string{
	"account",
	"act-as",
	"anonymous",
	"appview",
	"debug",
	"diff-pager",
	"editor",
	"foster-knot",
	"interactive",
	"jetstream",
	"knot",
	"log",
	"pager",
	"protocol",
	"quiet",
	"read-auth",
	"request-timeout",
	"ssh-port",
	"ui.color",
	"ui.graphics",
	"ui.hyperlinks",
	"ui.template",
	"verbose",
	"via",
	"web-url",
	"write.backoff",
	"write.on-attest-failure",
	"write.retries",
	"write.retry-delay",
}

func newConfigCommand(service *app.Service, cfg *resolvedConfig) *cobra.Command {
	command := &cobra.Command{
		Use:   "config",
		Short: "Inspect configuration settings and output templates",
		Long: `Inspect tg configuration settings, defaults, origins, file paths, and output templates.

Settings resolve in increasing precedence: built-in defaults, the primary config
file ($XDG_CONFIG_HOME/tg/config.toml, or --config / TG_CONFIG), per-checkout
Git tangled.user (for account), TG_* environment variables, layered config files
(TG_CONFIG_FILES then --config-file), per-command overrides (TG_CONFIG_ITEMS
then --config-set), and dedicated command-line flags.`,
	}
	command.AddCommand(
		newConfigListCommand(service, cfg),
		newConfigGetCommand(service, cfg),
		newConfigPathCommand(cfg),
		newConfigTemplatesCommand(),
	)
	return command
}

func newConfigListCommand(service *app.Service, cfg *resolvedConfig) *cobra.Command {
	var includeDefaults bool
	var showOrigin bool

	command := &cobra.Command{
		Use:               "list [key]",
		Aliases:           []string{"ls"},
		Short:             "List effective configuration settings",
		Long:              "List configured settings. Pass --include-defaults to include built-in defaults and --show-origin to show where each value came from.",
		Args:              cobra.MaximumNArgs(1),
		ValidArgsFunction: completeConfigKeyArg,
		RunE: func(cmd *cobra.Command, args []string) error {
			resolved, err := ensureResolvedConfig(cmd, service, cfg)
			if err != nil {
				return err
			}
			var filter string
			if len(args) == 1 {
				filter = args[0]
			}
			items, err := filterConfigSettings(resolved.entries, filter, includeDefaults)
			if err != nil {
				return err
			}
			result := &app.ConfigListResult{
				ConfigPath: resolved.path.Path,
				Items:      items,
			}
			return outputWithMarkdown(cmd, result, func(w io.Writer, res *app.ConfigListResult) error {
				return renderConfigListMarkdown(w, res.Items, showOrigin)
			}, func(res *app.ConfigListResult) {
				renderConfigList(cmd.OutOrStdout(), res.Items, showOrigin, includeDefaults)
			})
		},
	}
	command.Flags().BoolVar(&includeDefaults, "include-defaults", false, "Include settings using their built-in defaults")
	command.Flags().BoolVar(&showOrigin, "show-origin", false, "Show where each setting came from")
	return command
}

func newConfigGetCommand(service *app.Service, cfg *resolvedConfig) *cobra.Command {
	return &cobra.Command{
		Use:               "get <key>",
		Short:             "Print the effective value of a configuration setting",
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: completeConfigKeyArg,
		RunE: func(cmd *cobra.Command, args []string) error {
			resolved, err := ensureResolvedConfig(cmd, service, cfg)
			if err != nil {
				return err
			}
			setting, err := findConfigSetting(resolved.entries, args[0])
			if err != nil {
				return err
			}
			return output(cmd, setting, func(item app.ConfigSetting) {
				_, _ = fmt.Fprintln(cmd.OutOrStdout(), item.Value)
			})
		},
	}
}

func newConfigPathCommand(cfg *resolvedConfig) *cobra.Command {
	return &cobra.Command{
		Use:   "path",
		Short: "Print the path to the configuration file",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			pathResult, err := resolveConfigPathForCommand(cmd, cfg)
			if err != nil {
				return err
			}
			if pathResult.Path == "" {
				return errors.New("could not determine config file path")
			}
			return output(cmd, &pathResult, func(result *app.ConfigPathResult) {
				_, _ = fmt.Fprintln(cmd.OutOrStdout(), result.Path)
			})
		},
	}
}

func ensureResolvedConfig(cmd *cobra.Command, service *app.Service, cfg *resolvedConfig) (resolvedConfig, error) {
	if cfg != nil && len(cfg.entries) > 0 {
		return *cfg, nil
	}
	resolved, err := loadResolvedConfig(flagSettingsFromFlagSet(cmd.Flags()))
	if err != nil {
		return resolvedConfig{}, err
	}
	if !resolved.settings.AccountExplicit && service != nil {
		if pinned := service.ApplyPinnedAccount(cmd.Context()); pinned != "" {
			resolved.applyPinnedAccount(pinned)
		}
	}
	return resolved, nil
}

func resolveConfigPathForCommand(cmd *cobra.Command, cfg *resolvedConfig) (app.ConfigPathResult, error) {
	if cfg != nil && (cfg.path.Path != "" || cfg.pathErr != nil) {
		return cfg.path, cfg.pathErr
	}
	return inspectConfigPath(flagSettingsFromFlagSet(cmd.Flags()))
}

func filterConfigSettings(entries []app.ConfigSetting, filter string, includeDefaults bool) ([]app.ConfigSetting, error) {
	normalized := strings.ToLower(strings.TrimSpace(filter))
	matchedAny := normalized == ""
	items := make([]app.ConfigSetting, 0, len(entries))
	for _, entry := range entries {
		if normalized != "" && !configKeyMatches(entry.Key, normalized) {
			continue
		}
		matchedAny = true
		if !includeDefaults && entry.IsDefault {
			continue
		}
		items = append(items, entry)
	}
	if !matchedAny {
		return nil, fmt.Errorf("unknown config key %q", filter)
	}
	return items, nil
}

func findConfigSetting(entries []app.ConfigSetting, key string) (app.ConfigSetting, error) {
	normalized := strings.ToLower(strings.TrimSpace(key))
	for _, entry := range entries {
		if entry.Key == normalized {
			return entry, nil
		}
	}
	return app.ConfigSetting{}, fmt.Errorf("unknown config key %q", key)
}

func configKeyMatches(key, filter string) bool {
	return key == filter || strings.HasPrefix(key, filter+".")
}

func formatConfigOrigin(item app.ConfigSetting) string {
	switch item.Source {
	case app.ConfigSourceConfig:
		return "config:" + item.Origin
	case app.ConfigSourceGit:
		return "git:" + item.Origin
	case app.ConfigSourceEnv:
		return "env:" + item.Origin
	case app.ConfigSourceFlag:
		return "flag:" + item.Origin
	default:
		return app.ConfigSourceDefault
	}
}

func renderConfigList(writer io.Writer, items []app.ConfigSetting, showOrigin, includeDefaults bool) {
	header := []string{"KEY", "VALUE"}
	if showOrigin {
		header = append(header, "ORIGIN")
	}
	rows := make([][]string, 0, len(items))
	for _, item := range items {
		row := []string{item.Key, terminalCommentText(item.Value)}
		if showOrigin {
			row = append(row, terminalCommentText(formatConfigOrigin(item)))
		}
		rows = append(rows, row)
	}
	emptyMessage := "No configured settings (use --include-defaults to show defaults)."
	if includeDefaults {
		emptyMessage = "No matching settings."
	}
	renderTable(writer, header, rows, emptyMessage)
}

func completeConfigKeyArg(_ *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	if len(args) > 0 {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	prefix := strings.ToLower(toComplete)
	matches := make([]string, 0, len(configKeys))
	for _, key := range configKeys {
		if strings.HasPrefix(key, prefix) {
			matches = append(matches, key)
		}
	}
	return matches, cobra.ShellCompDirectiveNoFileComp
}
