package termui

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/pelletier/go-toml/v2"
	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/cmd/internal/app"
	"github.com/alyraffauf/tg/cmd/internal/backend"
	"github.com/alyraffauf/tg/internal/base16"
	"github.com/alyraffauf/tg/internal/template"
)

var ConfigKeys = []string{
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
	"ui.theme",
	"verbose",
	"via",
	"web-url",
	"write.backoff",
	"write.on-attest-failure",
	"write.retries",
	"write.retry-delay",
}

func NewConfigCommand(service *app.Service, cfg *ResolvedConfig) *cobra.Command {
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
		newConfigThemesCommand(service, cfg),
	)
	return command
}

func newConfigListCommand(service *app.Service, cfg *ResolvedConfig) *cobra.Command {
	var includeDefaults bool
	var showOrigin bool

	command := &cobra.Command{
		Use:               "list [key]",
		Aliases:           []string{"ls"},
		Short:             "List effective configuration settings",
		Long:              "List configured settings. Pass --include-defaults to include built-in defaults and --show-origin to show where each value came from.",
		Args:              cobra.MaximumNArgs(1),
		ValidArgsFunction: CompleteConfigKeyArg,
		RunE: func(cmd *cobra.Command, args []string) error {
			resolved, err := ensureResolvedConfig(cmd, service, cfg)
			if err != nil {
				return err
			}
			var filter string
			if len(args) == 1 {
				filter = args[0]
			}
			result, err := resolved.List(filter, includeDefaults)
			if err != nil {
				return err
			}
			return OutputWithMarkdown(cmd, result, func(w io.Writer, res *backend.ConfigListResult) error {
				return renderConfigListMarkdown(w, res.Items, showOrigin)
			}, func(res *backend.ConfigListResult) {
				renderConfigList(cmd.OutOrStdout(), res.Items, showOrigin, includeDefaults)
			})
		},
	}
	command.Flags().BoolVar(&includeDefaults, "include-defaults", false, "Include settings using their built-in defaults")
	command.Flags().BoolVar(&showOrigin, "show-origin", false, "Show where each setting came from")
	return command
}

func newConfigGetCommand(service *app.Service, cfg *ResolvedConfig) *cobra.Command {
	return &cobra.Command{
		Use:               "get <key>",
		Short:             "Print the effective value of a configuration setting",
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: CompleteConfigKeyArg,
		RunE: func(cmd *cobra.Command, args []string) error {
			resolved, err := ensureResolvedConfig(cmd, service, cfg)
			if err != nil {
				return err
			}
			setting, err := resolved.Get(args[0])
			if err != nil {
				return err
			}
			return Output(cmd, setting, func(item backend.ConfigSetting) {
				_, _ = fmt.Fprintln(cmd.OutOrStdout(), item.Value)
			})
		},
	}
}

func newConfigPathCommand(cfg *ResolvedConfig) *cobra.Command {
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
			return Output(cmd, &pathResult, func(result *backend.ConfigPathResult) {
				_, _ = fmt.Fprintln(cmd.OutOrStdout(), result.Path)
			})
		},
	}
}

func ensureResolvedConfig(cmd *cobra.Command, service *app.Service, cfg *ResolvedConfig) (ResolvedConfig, error) {
	if cfg != nil && len(cfg.entries) > 0 {
		return *cfg, nil
	}
	resolved, err := LoadResolvedConfig(FlagSettingsFromFlagSet(cmd.Flags()))
	if err != nil {
		return ResolvedConfig{}, err
	}
	if !resolved.Settings.AccountExplicit && service != nil {
		if pinned := service.ApplyPinnedAccount(cmd.Context()); pinned != "" {
			resolved.ApplyPinnedAccount(pinned)
		}
	}
	return resolved, nil
}

func resolveConfigPathForCommand(cmd *cobra.Command, cfg *ResolvedConfig) (backend.ConfigPathResult, error) {
	if cfg != nil && (cfg.Path.Path != "" || cfg.PathErr != nil) {
		return cfg.Path, cfg.PathErr
	}
	return InspectConfigPath(FlagSettingsFromFlagSet(cmd.Flags()))
}

// NewService applies the resolved configuration and the checkout's pinned
// account to a fresh set of clients for a single operation.
func (c *ResolvedConfig) NewService(ctx context.Context, opts backend.Options) (*app.Service, error) {
	opts.RequestTimeout = c.Settings.RequestTimeout
	opts.Quiet = c.Settings.Quiet
	service := app.NewWithOptions(c.Settings.Appview, opts)
	if err := c.configure(ctx, service); err != nil {
		return nil, err
	}
	return service, nil
}

func (c *ResolvedConfig) configure(ctx context.Context, service *app.Service) error {
	cfg := c.Settings
	if cfg.AccountExplicit {
		service.SetAccount(cfg.Account)
	} else if pinned := service.ApplyPinnedAccount(ctx); pinned != "" {
		c.ApplyPinnedAccount(pinned)
	} else if cfg.Account != "" {
		service.SetAccount(cfg.Account)
	}
	service.SetActAs(cfg.ActAs)
	if err := service.SetReadAuth(cfg.ReadAuth); err != nil {
		return err
	}
	if err := service.SetFosterKnot(cfg.FosterKnot); err != nil {
		return err
	}
	if err := service.SetJetstream(cfg.Jetstream); err != nil {
		return err
	}
	if err := service.SetReadVia(cfg.Via); err != nil {
		return err
	}
	if err := service.SetWebURL(cfg.WebURL); err != nil {
		return err
	}
	return service.SetWritePolicy(cfg.Write)
}

func (c *ResolvedConfig) List(filter string, includeDefaults bool) (*backend.ConfigListResult, error) {
	items, err := filterConfigSettings(c.entries, filter, includeDefaults)
	if err != nil {
		return nil, err
	}
	return &backend.ConfigListResult{ConfigPath: c.Path.Path, Items: items}, nil
}

func (c *ResolvedConfig) Get(key string) (backend.ConfigSetting, error) {
	return findConfigSetting(c.entries, key)
}

func filterConfigSettings(entries []backend.ConfigSetting, filter string, includeDefaults bool) ([]backend.ConfigSetting, error) {
	normalized := strings.ToLower(strings.TrimSpace(filter))
	matchedAny := normalized == ""
	items := make([]backend.ConfigSetting, 0, len(entries))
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

func findConfigSetting(entries []backend.ConfigSetting, key string) (backend.ConfigSetting, error) {
	normalized := strings.ToLower(strings.TrimSpace(key))
	for _, entry := range entries {
		if entry.Key == normalized {
			return entry, nil
		}
	}
	return backend.ConfigSetting{}, fmt.Errorf("unknown config key %q", key)
}

func configKeyMatches(key, filter string) bool {
	return key == filter || strings.HasPrefix(key, filter+".")
}

func formatConfigOrigin(item backend.ConfigSetting) string {
	switch item.Source {
	case backend.ConfigSourceConfig:
		return "config:" + item.Origin
	case backend.ConfigSourceGit:
		return "git:" + item.Origin
	case backend.ConfigSourceEnv:
		return "env:" + item.Origin
	case backend.ConfigSourceFlag:
		return "flag:" + item.Origin
	default:
		return backend.ConfigSourceDefault
	}
}

func renderConfigList(writer io.Writer, items []backend.ConfigSetting, showOrigin, includeDefaults bool) {
	header := []string{"KEY", "VALUE"}
	if showOrigin {
		header = append(header, "ORIGIN")
	}
	rows := make([][]string, 0, len(items))
	for _, item := range items {
		row := []string{item.Key, TerminalCommentText(item.Value)}
		if showOrigin {
			row = append(row, TerminalCommentText(formatConfigOrigin(item)))
		}
		rows = append(rows, row)
	}
	emptyMessage := "No configured settings (use --include-defaults to show defaults)."
	if includeDefaults {
		emptyMessage = "No matching settings."
	}
	RenderTable(writer, header, rows, emptyMessage)
}

func CompleteConfigKeyArg(_ *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	if len(args) > 0 {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	prefix := strings.ToLower(toComplete)
	matches := make([]string, 0, len(ConfigKeys))
	for _, key := range ConfigKeys {
		if strings.HasPrefix(key, prefix) {
			matches = append(matches, key)
		}
	}
	return matches, cobra.ShellCompDirectiveNoFileComp
}

const templateOperatorsSummary = "++ (concatenate), || && ! (logic), == != < <= > >=, + - * / %"

func newConfigTemplatesCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "templates",
		Short: "Describe the template slots, aliases, types, functions, and methods",
		Long: `Describe the template system for -T/--template and [templates.*] in config.toml.

Lists built-in and configured named templates, template slots, display templates,
[template-aliases], available object types and fields, built-in functions, methods,
operators, and color label rules.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg := TemplateRuntimeFromContext(cmd.Context()).Config
			docs := buildTemplateDocs(cfg)
			return OutputWithMarkdown(cmd, docs, renderTemplateDocsMarkdown, func(result *backend.TemplateDocsResult) {
				renderTemplateDocsHuman(cmd.OutOrStdout(), result)
			})
		},
	}
}

func buildTemplateDocs(cfg TemplateConfig) *backend.TemplateDocsResult {
	active := cfg.Default
	if active == "" {
		active = "default"
	}
	return &backend.TemplateDocsResult{
		ActiveTemplate: active,
		NamedTemplates: collectNamedTemplateDocs(cfg),
		Slots:          collectSlotDocs(templateSlotCatalog),
		Displays:       collectSlotDocs(templateDisplayCatalog),
		Aliases:        collectAliasDocs(cfg),
		Types:          collectTypeDocs(tgTemplateSchema()),
		Functions:      collectEntryDocs(template.FunctionDocs()),
		Methods:        collectMethodDocs(template.MethodDocs()),
		Operators:      templateOperatorsSummary,
	}
}

func collectNamedTemplateDocs(cfg TemplateConfig) []backend.NamedTemplateDoc {
	out := make([]backend.NamedTemplateDoc, 0, 3+len(cfg.Formats))
	for _, builtin := range []string{"default", "json", "markdown"} {
		doc := backend.NamedTemplateDoc{Name: builtin, Source: "built-in"}
		if def, ok := cfg.Formats[builtin]; ok {
			doc.Source = "built-in (customized)"
			doc.Color = def.Color
			doc.Slots = sortedMapKeys(def.Slots)
		}
		out = append(out, doc)
	}
	userNames := make([]string, 0, len(cfg.Formats))
	for name := range cfg.Formats {
		if name == "default" || name == "json" || name == "markdown" {
			continue
		}
		userNames = append(userNames, name)
	}
	slices.Sort(userNames)
	for _, name := range userNames {
		def := cfg.Formats[name]
		out = append(out, backend.NamedTemplateDoc{
			Name:   name,
			Source: "config",
			Color:  def.Color,
			Slots:  sortedMapKeys(def.Slots),
		})
	}
	return out
}

func sortedMapKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

func collectSlotDocs(catalog []templateSlotMeta) []backend.TemplateSlotDoc {
	out := make([]backend.TemplateSlotDoc, len(catalog))
	for i, item := range catalog {
		out[i] = backend.TemplateSlotDoc{Key: item.Key, SelfType: item.SelfType, Doc: item.Doc}
	}
	return out
}

func collectAliasDocs(cfg TemplateConfig) []backend.TemplateAliasDoc {
	byDecl := make(map[string]backend.TemplateAliasDoc)
	for _, a := range template.DefaultAliases() {
		byDecl[a.Declaration] = backend.TemplateAliasDoc{
			Declaration: a.Declaration,
			Definition:  a.Definition,
			Doc:         a.Doc,
			Source:      "built-in",
		}
	}
	for decl, def := range cfg.Aliases {
		existing := byDecl[decl]
		byDecl[decl] = backend.TemplateAliasDoc{
			Declaration: decl,
			Definition:  def,
			Doc:         existing.Doc,
			Source:      "config",
		}
	}
	out := make([]backend.TemplateAliasDoc, 0, len(byDecl))
	for _, doc := range byDecl {
		out = append(out, doc)
	}
	slices.SortFunc(out, func(a, b backend.TemplateAliasDoc) int {
		return strings.Compare(a.Declaration, b.Declaration)
	})
	return out
}

func collectTypeDocs(schema *template.Schema) []backend.TemplateTypeDoc {
	types := schema.Types()
	out := make([]backend.TemplateTypeDoc, len(types))
	for i, obj := range types {
		fields := make([]backend.TemplateFieldDoc, len(obj.Fields))
		for j, f := range obj.Fields {
			fields[j] = backend.TemplateFieldDoc{
				Name: f.Name,
				Type: f.Type.String(),
				Doc:  f.Doc,
			}
		}
		out[i] = backend.TemplateTypeDoc{
			Name:    obj.Name,
			Doc:     obj.Doc,
			Display: obj.Display,
			Fields:  fields,
		}
	}
	return out
}

func collectEntryDocs(entries []template.DocEntry) []backend.TemplateEntryDoc {
	out := make([]backend.TemplateEntryDoc, len(entries))
	for i, e := range entries {
		out[i] = backend.TemplateEntryDoc{Signature: e.Signature, Doc: e.Doc}
	}
	return out
}

func collectMethodDocs(groups []template.MethodGroup) []backend.TemplateMethodGroupDoc {
	out := make([]backend.TemplateMethodGroupDoc, len(groups))
	for i, g := range groups {
		out[i] = backend.TemplateMethodGroupDoc{
			Type:    g.TypeName,
			Methods: collectEntryDocs(g.Methods),
		}
	}
	return out
}

type alignedDocRow struct {
	left  string
	right string
}

func writeAlignedDocRows(out *strings.Builder, rows []alignedDocRow, indent string) {
	width := 0
	for _, r := range rows {
		width = max(width, len([]rune(r.left)))
	}
	for _, r := range rows {
		if r.right == "" {
			fmt.Fprintf(out, "%s%s\n", indent, r.left)
			continue
		}
		pad := max(width-len([]rune(r.left)), 0)
		fmt.Fprintf(out, "%s%s%s  %s\n", indent, r.left, strings.Repeat(" ", pad), r.right)
	}
}

func renderTemplateDocsHuman(writer io.Writer, docs *backend.TemplateDocsResult) {
	var out strings.Builder
	fmt.Fprintf(&out, "Active template (ui.template): %s\n\n", docs.ActiveTemplate)

	out.WriteString("Named templates (pass via -T/--template or set ui.template):\n")
	namedRows := make([]alignedDocRow, len(docs.NamedTemplates))
	for i, nt := range docs.NamedTemplates {
		detail := nt.Source
		if len(nt.Slots) > 0 {
			detail += " (defines: " + strings.Join(nt.Slots, ", ") + ")"
		}
		namedRows[i] = alignedDocRow{left: nt.Name, right: detail}
	}
	writeAlignedDocRows(&out, namedRows, "  ")

	out.WriteString("\nTemplates in a [templates.NAME] table, and the type of `self` in each:\n")
	slotRows := make([]alignedDocRow, len(docs.Slots))
	for i, s := range docs.Slots {
		slotRows[i] = alignedDocRow{left: fmt.Sprintf("%s (%s)", s.Key, s.SelfType), right: s.Doc}
	}
	writeAlignedDocRows(&out, slotRows, "  ")

	out.WriteString("\nDisplay templates in [templates.NAME] (control how values render by type):\n")
	dispRows := make([]alignedDocRow, len(docs.Displays))
	for i, d := range docs.Displays {
		dispRows[i] = alignedDocRow{left: fmt.Sprintf("%s (%s)", d.Key, d.SelfType), right: d.Doc}
	}
	writeAlignedDocRows(&out, dispRows, "  ")

	out.WriteString("\nTemplate aliases ([template-aliases]):\n")
	aliasRows := make([]alignedDocRow, len(docs.Aliases))
	for i, a := range docs.Aliases {
		right := fmt.Sprintf("= %s [%s]", a.Definition, a.Source)
		if a.Doc != "" {
			right += " — " + a.Doc
		}
		aliasRows[i] = alignedDocRow{left: a.Declaration, right: right}
	}
	writeAlignedDocRows(&out, aliasRows, "  ")

	out.WriteString("\nTypes; the fields of `self` are also keywords, so `title` means `self.title()`:\n")
	for _, ty := range docs.Types {
		fmt.Fprintf(&out, "  %s: %s\n", ty.Name, ty.Doc)
		rows := make([]alignedDocRow, len(ty.Fields))
		for i, f := range ty.Fields {
			rows[i] = alignedDocRow{left: fmt.Sprintf("%s(): %s", f.Name, f.Type), right: f.Doc}
		}
		writeAlignedDocRows(&out, rows, "    ")
	}

	out.WriteString("\nFunctions:\n")
	fnRows := make([]alignedDocRow, len(docs.Functions))
	for i, fn := range docs.Functions {
		fnRows[i] = alignedDocRow{left: fn.Signature, right: fn.Doc}
	}
	writeAlignedDocRows(&out, fnRows, "  ")

	out.WriteString("\nMethods:\n")
	for _, group := range docs.Methods {
		fmt.Fprintf(&out, "  %s\n", group.Type)
		rows := make([]alignedDocRow, len(group.Methods))
		for i, m := range group.Methods {
			rows[i] = alignedDocRow{left: m.Signature, right: m.Doc}
		}
		writeAlignedDocRows(&out, rows, "    ")
	}

	fmt.Fprintf(&out, "\nOperators: %s.\n", docs.Operators)
	out.WriteString("Strings are \"double quoted\" with escapes, or 'single quoted' and raw.\n")
	out.WriteString("Keywords: `self`, and in ticket views `show_comments` (with -c) and `show_checks` (with --checks).\n")
	out.WriteString("Colors: label(\"name\", x) plus a [colors] table; values are labelled with their\n")
	out.WriteString("field and type, such as `state open`, `id`, `account`, `label`, `title`.\n")
	out.WriteString("When a Base16 theme is active (`ui.theme` or `[base16]`), `base00`-`base0F` tokens work in `[colors]`.\n")
	_, _ = io.WriteString(writer, out.String())
}

func newConfigThemesCommand(service *app.Service, cfg *ResolvedConfig) *cobra.Command {
	return &cobra.Command{
		Use:   "themes",
		Short: "List built-in and custom Base16 color themes",
		Long: `List the active terminal theme, built-in Base16 presets, and custom Base16 scheme
files discovered under $XDG_CONFIG_HOME/tg/themes (or ~/.config/tg/themes).

Select a theme with ui.theme in config.toml, TG_THEME / TG_UI_THEME, --theme,
or by defining an inline [base16] table in config.toml.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			resolved, err := ensureResolvedConfig(cmd, service, cfg)
			if err != nil {
				return err
			}
			result := buildThemeListResult(resolved.Settings)
			return OutputWithMarkdown(cmd, result, renderThemeListMarkdown, func(res *backend.ThemeListResult) {
				renderThemeListHuman(cmd.OutOrStdout(), res)
			})
		},
	}
}

func buildThemeListResult(settings Settings) *backend.ThemeListResult {
	active := settings.UI.Theme
	if active == "" {
		active = ThemeDefault
	}
	if active == ThemeDefault && settings.UI.Base16 != nil {
		active = ThemeBase16
	}

	themesDir := ""
	if dirs := themeSearchDirs(); len(dirs) > 0 {
		themesDir = dirs[0]
	}

	items := []backend.ThemeInfo{
		{
			Slug:    ThemeDefault,
			Name:    "Default (adaptive light/dark)",
			Variant: "adaptive",
			Source:  "built-in",
		},
	}
	if inlineItem, ok := inlineBase16ThemeInfo(settings.Values["base16"]); ok {
		items = append(items, inlineItem)
	}
	dirs := themeSearchDirs()
	items = append(items, collectUserAndBuiltinThemes(base16.DiscoverInDirs(dirs), base16.ShadowedSlugsInDirs(dirs))...)

	return &backend.ThemeListResult{
		ActiveTheme: active,
		ThemesDir:   themesDir,
		Items:       items,
	}
}

func inlineBase16ThemeInfo(raw configValue) (backend.ThemeInfo, bool) {
	if raw == nil {
		return backend.ThemeInfo{}, false
	}
	palette, err := parseInlineBase16Palette(raw)
	if err != nil {
		return backend.ThemeInfo{}, false
	}
	name := palette.Name
	if name == "" {
		name = "Inline [base16]"
	}
	return backend.ThemeInfo{
		Slug:    ThemeBase16,
		Name:    name,
		Variant: palette.EffectiveVariant(),
		Source:  "config",
		Author:  palette.Author,
		Palette: palette.HexSlice(),
	}, true
}

func collectUserAndBuiltinThemes(userThemes []base16.DiscoveredTheme, shadowed map[string]struct{}) []backend.ThemeInfo {
	presets := base16.BuiltinPresets()
	items := make([]backend.ThemeInfo, 0, len(userThemes)+len(presets))
	seen := make(map[string]struct{}, len(userThemes)+len(presets))

	for _, ut := range userThemes {
		if !isSelectableThemeName(ut.Slug) {
			continue
		}
		key := strings.ToLower(ut.Slug)
		source := "user"
		if _, shadows := base16.LookupPreset(ut.Slug); shadows {
			source = "user (overrides built-in)"
		}
		items = append(items, backend.ThemeInfo{
			Slug:    ut.Slug,
			Name:    ut.Palette.Name,
			Variant: ut.Palette.EffectiveVariant(),
			Source:  source,
			Author:  ut.Palette.Author,
			Path:    ut.Path,
			Palette: ut.Palette.HexSlice(),
		})
		seen[key] = struct{}{}
	}

	for _, preset := range presets {
		key := strings.ToLower(preset.Slug)
		if _, exists := seen[key]; exists {
			continue
		}
		if _, masked := shadowed[key]; masked {
			continue
		}
		items = append(items, backend.ThemeInfo{
			Slug:    preset.Slug,
			Name:    preset.Name,
			Variant: preset.EffectiveVariant(),
			Source:  "built-in",
			Author:  preset.Author,
			Palette: preset.HexSlice(),
		})
	}
	return items
}

func renderThemeSwatches(hexes []string, width int) string {
	if len(hexes) < 16 {
		return ""
	}
	// Some presets share every accent and differ only in their background.
	slots := []int{0x08, 0x09, 0x0A, 0x0B, 0x0C, 0x0D, 0x0E, 0x0F, 0x05, 0x00}
	if width < 2*len(slots)-1 {
		slots = []int{0x08, 0x0B, 0x0D, 0x00}
	}
	var samples []string
	for _, slot := range slots {
		c, ok := parseHexColor(hexes[slot])
		if !ok {
			return ""
		}
		samples = append(samples, lipgloss.NewStyle().Foreground(c).Render("■"))
	}
	return strings.Join(samples, " ")
}

func themeSourceNote(source string) string {
	switch source {
	case "config":
		return "inline"
	case "user":
		return "user"
	case "user (overrides built-in)":
		return "override"
	default:
		return ""
	}
}

func themeLabel(item backend.ThemeInfo, active bool, theme UITheme, width int) string {
	marker, style := "  ", theme.Title
	if active {
		marker, style = theme.Active.Render("✓")+" ", theme.Heading
	}
	label := style.Render(SanitizeTerminalText(item.Slug))
	if note := themeSourceNote(item.Source); note != "" {
		label += "  " + theme.Muted.Render(note)
	}
	return marker + wrapDetailValue(label, max(1, width-2), "  ")
}

func formatThemeTable(result *backend.ThemeListResult, theme UITheme) string {
	width := theme.Caps.Width
	if width <= 0 {
		width = DefaultTerminalWidth
	}
	header := []string{"  THEME", "VARIANT"}
	opts := RuledTableOptions{PreStyled: []bool{true, true, true}}
	rows := make([][]string, 0, len(result.Items))
	wrapped := false
	for _, item := range result.Items {
		label := themeLabel(item, strings.EqualFold(item.Slug, result.ActiveTheme), theme, width)
		wrapped = wrapped || strings.Contains(label, "\n")
		rows = append(rows, []string{label, theme.Muted.Render(SanitizeTerminalText(item.Variant))})
	}

	widths := MeasureTableColumnWidths(header, rows, opts)
	required := TotalColumnsWidth(widths)
	if wrapped || required > width {
		return formatNarrowThemeTable(rows, theme, width, widths[1])
	}
	previewWidth := width - required - listColumnGap
	switch {
	case previewWidth >= len("PREVIEW") && theme.Caps.ColorEnabled:
		header = append(header, "PREVIEW")
		for i, item := range result.Items {
			rows[i] = append(rows[i], renderThemeSwatches(item.Palette, previewWidth))
		}
	case previewWidth >= len("NAME") && !theme.Caps.ColorEnabled:
		header = append(header, "NAME")
		for i, item := range result.Items {
			rows[i] = append(rows[i], TruncateDisplayWidth(SanitizeTerminalText(item.Name), previewWidth))
		}
	}
	return FormatRuledTable(header, rows, theme, opts)
}

// Only move the variant down for rows whose slug would otherwise be clipped.
func formatNarrowThemeTable(rows [][]string, theme UITheme, width, variantWidth int) string {
	variantStart := width - variantWidth
	header := "  THEME"
	if variantStart >= len(header)+listColumnGap {
		header = padCellRight(header, variantStart) + "VARIANT"
	} else {
		variantStart = 2
	}
	for i, row := range rows {
		label, variant := row[0], row[1]
		if !strings.Contains(label, "\n") && lipgloss.Width(label)+listColumnGap <= variantStart {
			label = padCellRight(label, variantStart)
		} else {
			label += "\n" + strings.Repeat(" ", variantStart)
		}
		rows[i] = []string{label + wrapTextHard(variant, max(1, width-variantStart))}
	}
	return FormatRuledTable([]string{header}, rows, theme, RuledTableOptions{PreStyled: []bool{true}})
}

func renderThemeListHuman(writer io.Writer, result *backend.ThemeListResult) {
	caps := DetectTerminalCaps(writer)
	active := SanitizeTerminalText(result.ActiveTheme)
	themesDir := SanitizeTerminalText(result.ThemesDir)

	if caps.RichLayout() {
		theme := NewTheme(caps)
		out := formatThemeTable(result, theme)
		// An explicitly selected file need not be in the discovery directories.
		if isThemeFilePath(result.ActiveTheme) {
			out += "\n" + theme.Active.Render("✓") + " " + wrapDetailValue(theme.Title.Render(active), caps.Width-2, "  ") + "\n"
		}
		footer := "Themes dir: " + themesDir
		hasFiles := slices.ContainsFunc(result.Items, func(item backend.ThemeInfo) bool { return item.Path != "" })
		if hasFiles && themesDir != "" && (caps.Width <= 0 || lipgloss.Width(footer) <= caps.Width) {
			out += "\n" + theme.Muted.Render(footer) + "\n"
		}
		_ = WriteStyledWithCaps(writer, caps, out)
		return
	}

	_, _ = fmt.Fprintf(writer, "Active theme: %s\n", active)
	if themesDir != "" {
		_, _ = fmt.Fprintf(writer, "Themes dir: %s\n", themesDir)
	}
	_, _ = fmt.Fprintln(writer)
	rows := make([][]string, 0, len(result.Items))
	for _, item := range result.Items {
		rows = append(rows, []string{
			SanitizeTerminalText(item.Slug),
			SanitizeTerminalText(item.Variant),
			SanitizeTerminalText(item.Source),
			SanitizeTerminalText(item.Name),
		})
	}
	RenderPlainTable(writer, []string{"THEME", "VARIANT", "SOURCE", "NAME"}, rows)
}

func renderThemeListMarkdown(writer io.Writer, result *backend.ThemeListResult) error {
	var out strings.Builder
	out.WriteString("# Themes\n\n")
	fmt.Fprintf(&out, "- **Active theme:** %s\n", MarkdownCode(SanitizeTerminalText(result.ActiveTheme)))
	if result.ThemesDir != "" {
		fmt.Fprintf(&out, "- **Themes directory:** %s\n", MarkdownCode(SanitizeTerminalText(result.ThemesDir)))
	}
	out.WriteByte('\n')
	rows := make([][]string, 0, len(result.Items))
	for _, item := range result.Items {
		rows = append(rows, []string{
			markdownCodeTableCell(SanitizeTerminalText(item.Slug)),
			escapeMarkdownTableProse(SanitizeTerminalText(item.Variant)),
			escapeMarkdownTableProse(SanitizeTerminalText(item.Source)),
			escapeMarkdownTableProse(SanitizeTerminalText(item.Name)),
		})
	}
	if err := renderMarkdownRawTable(&out, []string{"Theme", "Variant", "Source", "Name"}, rows); err != nil {
		return err
	}
	_, err := io.WriteString(writer, out.String())
	return err
}

func renderTemplateDocsMarkdown(writer io.Writer, docs *backend.TemplateDocsResult) error {
	var out strings.Builder
	out.WriteString("# Output Templates\n\n")
	fmt.Fprintf(&out, "- **Active template:** %s\n\n", MarkdownCode(docs.ActiveTemplate))

	for _, writeSection := range []func(*strings.Builder, *backend.TemplateDocsResult) error{
		writeTemplateDocsMarkdownHeaderSections,
		writeTemplateDocsMarkdownTypes,
		writeTemplateDocsMarkdownFunctionsAndMethods,
	} {
		if err := writeSection(&out, docs); err != nil {
			return err
		}
	}

	fmt.Fprintf(&out, "\n## Operators and Syntax\n\n- **Operators:** %s\n", EscapeMarkdownInline(docs.Operators))
	out.WriteString("- **Strings:** double-quoted with escapes or single-quoted raw strings.\n")
	out.WriteString("- **Keywords:** `self`, plus `show_comments` and `show_checks` in ticket views.\n")
	out.WriteString("- **Colors:** `label(\"name\", x)` plus a `[colors]` table in `config.toml`.\n")
	_, err := io.WriteString(writer, out.String())
	return err
}

func writeTemplateDocsMarkdownHeaderSections(out *strings.Builder, docs *backend.TemplateDocsResult) error {
	out.WriteString("## Named Templates\n\n")
	namedRows := make([][]string, len(docs.NamedTemplates))
	for i, nt := range docs.NamedTemplates {
		namedRows[i] = []string{
			markdownCodeTableCell(nt.Name),
			escapeMarkdownTableProse(nt.Source),
			joinMarkdownCodeList(nt.Slots),
		}
	}
	if err := renderMarkdownRawTable(out, []string{"Name", "Source", "Defined Keys"}, namedRows); err != nil {
		return err
	}

	out.WriteString("\n## Template Slots\n\n")
	slotRows := make([][]string, len(docs.Slots))
	for i, s := range docs.Slots {
		slotRows[i] = []string{markdownCodeTableCell(s.Key), markdownCodeTableCell(s.SelfType), escapeMarkdownTableProse(s.Doc)}
	}
	if err := renderMarkdownRawTable(out, []string{"Slot", "self Type", "Description"}, slotRows); err != nil {
		return err
	}

	out.WriteString("\n## Display Templates\n\n")
	dispRows := make([][]string, len(docs.Displays))
	for i, d := range docs.Displays {
		dispRows[i] = []string{markdownCodeTableCell(d.Key), markdownCodeTableCell(d.SelfType), escapeMarkdownTableProse(d.Doc)}
	}
	if err := renderMarkdownRawTable(out, []string{"Display", "self Type", "Description"}, dispRows); err != nil {
		return err
	}

	out.WriteString("\n## Aliases\n\n")
	aliasRows := make([][]string, len(docs.Aliases))
	for i, a := range docs.Aliases {
		aliasRows[i] = []string{
			markdownCodeTableCell(a.Declaration),
			markdownCodeTableCell(a.Definition),
			escapeMarkdownTableProse(a.Source),
		}
	}
	return renderMarkdownRawTable(out, []string{"Alias", "Definition", "Source"}, aliasRows)
}

func writeTemplateDocsMarkdownTypes(out *strings.Builder, docs *backend.TemplateDocsResult) error {
	out.WriteString("\n## Types\n")
	for _, ty := range docs.Types {
		fmt.Fprintf(out, "\n### %s\n\n%s\n\n", EscapeMarkdownInline(ty.Name), EscapeMarkdownInline(ty.Doc))
		if len(ty.Fields) == 0 {
			continue
		}
		rows := make([][]string, len(ty.Fields))
		for i, f := range ty.Fields {
			rows[i] = []string{markdownCodeTableCell(f.Name + "()"), markdownCodeTableCell(f.Type), escapeMarkdownTableProse(f.Doc)}
		}
		if err := renderMarkdownRawTable(out, []string{"Field", "Type", "Description"}, rows); err != nil {
			return err
		}
	}
	return nil
}

func writeTemplateDocsMarkdownFunctionsAndMethods(out *strings.Builder, docs *backend.TemplateDocsResult) error {
	out.WriteString("\n## Functions\n\n")
	fnRows := make([][]string, len(docs.Functions))
	for i, fn := range docs.Functions {
		fnRows[i] = []string{markdownCodeTableCell(fn.Signature), escapeMarkdownTableProse(fn.Doc)}
	}
	if err := renderMarkdownRawTable(out, []string{"Function", "Description"}, fnRows); err != nil {
		return err
	}

	out.WriteString("\n## Methods\n")
	for _, group := range docs.Methods {
		fmt.Fprintf(out, "\n### %s\n\n", EscapeMarkdownInline(group.Type))
		rows := make([][]string, len(group.Methods))
		for i, m := range group.Methods {
			rows[i] = []string{markdownCodeTableCell(m.Signature), escapeMarkdownTableProse(m.Doc)}
		}
		if err := renderMarkdownRawTable(out, []string{"Method", "Description"}, rows); err != nil {
			return err
		}
	}
	return nil
}

func NewCompletionCommand(_ *app.Service) *cobra.Command {
	return &cobra.Command{
		Use:       "completion [bash|zsh|fish|powershell]",
		Short:     "Generate a shell completion script",
		Args:      cobra.ExactArgs(1),
		ValidArgs: []string{"bash", "zsh", "fish", "powershell"},
		RunE: func(cmd *cobra.Command, args []string) error {
			switch args[0] {
			case "bash":
				return cmd.Root().GenBashCompletion(cmd.OutOrStdout())
			case "zsh":
				return cmd.Root().GenZshCompletion(cmd.OutOrStdout())
			case "fish":
				return cmd.Root().GenFishCompletion(cmd.OutOrStdout(), true)
			case "powershell":
				return cmd.Root().GenPowerShellCompletion(cmd.OutOrStdout())
			default:
				return fmt.Errorf("unsupported shell %q", args[0])
			}
		},
	}
}

type TemplateFormatDef struct {
	Color *bool
	Slots map[string]string
}

type TemplateConfig struct {
	Default string
	Formats map[string]TemplateFormatDef
	Aliases map[string]string
	Colors  map[string]template.StyleSpec
	Base16  *base16.Palette
	LoadErr error
}

func (c TemplateConfig) hasNamedFormat(name string) bool {
	if name == "default" || name == "markdown" {
		return true
	}
	_, ok := c.Formats[name]
	return ok
}

func (c TemplateConfig) formatNames() []string {
	seen := map[string]bool{"default": true, "json": true, "markdown": true}
	names := []string{"default", "json", "markdown"}
	for name := range c.Formats {
		if !seen[name] {
			seen[name] = true
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names
}

func (c TemplateConfig) hasUserOverrideForSlot(formatName string, slot, headerSlot slotKey) bool {
	def, ok := c.Formats[formatName]
	if !ok {
		return false
	}
	if _, ok := def.Slots[string(slot)]; ok {
		return true
	}
	if headerSlot != "" {
		if _, ok := def.Slots[string(headerSlot)]; ok {
			return true
		}
	}
	for _, disp := range templateDisplayKeys {
		if _, ok := def.Slots[disp]; ok {
			return true
		}
	}
	return false
}

// loadTemplateConfigFromTable parses [ui], [templates], [template-aliases], and
// [colors] from a merged layered configuration table and validates every
// template slot, alias, and color specification.
func loadTemplateConfigFromTable(raw configTable, b16 *base16.Palette) (TemplateConfig, error) {
	cfg := TemplateConfig{
		Default: "default",
		Formats: make(map[string]TemplateFormatDef),
		Aliases: make(map[string]string),
		Colors:  make(map[string]template.StyleSpec),
		Base16:  b16,
	}
	if err := parseTemplateTable(raw, &cfg); err != nil {
		return TemplateConfig{}, err
	}
	return cfg, nil
}

// LoadTemplateConfig parses [ui], [templates], [template-aliases], and [colors]
// directly from a TOML config file (preserving exact key case and punctuation)
// and validates every template slot, alias, and color specification.
func LoadTemplateConfig(configFile string) (TemplateConfig, error) {
	cfg := TemplateConfig{
		Default: "default",
		Formats: make(map[string]TemplateFormatDef),
		Aliases: make(map[string]string),
		Colors:  make(map[string]template.StyleSpec),
	}
	if configFile != "" {
		data, err := os.ReadFile(configFile) //nolint:gosec // user-selected config file path
		if err != nil {
			return TemplateConfig{}, fmt.Errorf("read config %q: %w", configFile, err)
		}
		if err := parseTemplateTOML(data, &cfg); err != nil {
			return TemplateConfig{}, err
		}
	} else if b16, err := resolveStandaloneTemplateBase16(configTable{}); err != nil {
		return TemplateConfig{}, err
	} else {
		cfg.Base16 = b16
	}
	if envTpl, ok := os.LookupEnv("TG_TEMPLATE"); ok && strings.TrimSpace(envTpl) != "" {
		cfg.Default = envTpl
	}
	if envUITpl, ok := os.LookupEnv("TG_UI_TEMPLATE"); ok && strings.TrimSpace(envUITpl) != "" {
		cfg.Default = envUITpl
	}
	return cfg, nil
}

//nolint:forbidigo // TOML document decoding uses map[string]any for dynamic table keys
func parseTemplateTOML(data []byte, cfg *TemplateConfig) error {
	var raw map[string]any
	if err := toml.Unmarshal(data, &raw); err != nil {
		return fmt.Errorf("parse config TOML: %w", err)
	}
	table := normalizeKnownTopLevelKeys(configTable(raw))
	if cfg.Base16 == nil {
		b16, err := resolveStandaloneTemplateBase16(table)
		if err != nil {
			return err
		}
		cfg.Base16 = b16
	}
	return parseTemplateTable(table, cfg)
}

func resolveStandaloneTemplateBase16(table configTable) (*base16.Palette, error) {
	themeName := ""
	themeExplicit := false
	if envTheme, ok := LookupEnv("TG_UI_THEME"); ok && envTheme != "" {
		themeName = envTheme
		themeExplicit = true
	}
	if envTheme, ok := LookupEnv("TG_THEME"); ok && envTheme != "" {
		themeName = envTheme
		themeExplicit = true
	}
	if !themeExplicit {
		if uiRaw, ok := table["ui"]; ok {
			if uiTbl, isTable := asConfigTable(uiRaw); isTable {
				if rawTheme, exists := uiTbl["theme"]; exists {
					str, ok := rawTheme.(string)
					if !ok {
						return nil, fmt.Errorf("invalid config ui.theme: expected string, got %T", rawTheme)
					}
					themeName = str
					themeExplicit = true
				}
			}
		}
	}
	_, b16, err := resolveBase16Theme(themeName, themeExplicit, table["base16"], "")
	return b16, err
}

func parseTemplateTable(raw configTable, cfg *TemplateConfig) error {
	if topTpl, ok := raw["template"]; ok {
		s, ok := topTpl.(string)
		if !ok {
			return fmt.Errorf("invalid config template: expected string, got %T", topTpl)
		}
		if s != "" {
			cfg.Default = s
		}
	}
	if uiRaw, ok := raw["ui"]; ok {
		if err := parseUITemplateSection(uiRaw, cfg); err != nil {
			return err
		}
	}
	if templatesRaw, ok := raw["templates"]; ok {
		if err := parseTemplatesSection(templatesRaw, cfg); err != nil {
			return err
		}
	}
	if aliasesRaw, ok := raw["template-aliases"]; ok {
		if err := parseAliasesSection(aliasesRaw, cfg); err != nil {
			return err
		}
	}
	if colorsRaw, ok := raw["colors"]; ok {
		if err := parseColorsSection(colorsRaw, cfg); err != nil {
			return err
		}
	}
	return nil
}

func parseUITemplateSection(raw configValue, cfg *TemplateConfig) error {
	tbl, ok := asConfigTable(raw)
	if !ok {
		return fmt.Errorf("invalid config [ui]: expected table, got %T", raw)
	}
	if val, ok := tbl["template"]; ok {
		s, ok := val.(string)
		if !ok {
			return fmt.Errorf("invalid config ui.template: expected string, got %T", val)
		}
		if s != "" {
			cfg.Default = s
		}
	}
	return nil
}

func parseTemplatesSection(raw configValue, cfg *TemplateConfig) error {
	tbl, ok := asConfigTable(raw)
	if !ok {
		return fmt.Errorf("invalid config [templates]: expected table, got %T", raw)
	}
	for name, entry := range tbl {
		if name == "json" {
			return errors.New(`"json" is a built-in template and cannot be redefined in [templates]`)
		}
		sub, ok := asConfigTable(entry)
		if !ok {
			return fmt.Errorf("invalid config [templates.%s]: expected table, got %T", name, entry)
		}
		def, err := parseFormatTable(name, sub)
		if err != nil {
			return err
		}
		cfg.Formats[name] = def
	}
	return nil
}

func parseFormatTable(name string, sub configTable) (TemplateFormatDef, error) {
	def := TemplateFormatDef{Slots: make(map[string]string)}
	for key, val := range sub {
		if key == "color" {
			b, ok := val.(bool)
			if !ok {
				return TemplateFormatDef{}, fmt.Errorf("invalid config templates.%s.color: expected boolean, got %T", name, val)
			}
			def.Color = &b
			continue
		}
		if !isValidTemplateKey(key) {
			return TemplateFormatDef{}, fmt.Errorf("unknown template key templates.%s.%s (valid keys: %s)", name, key, strings.Join(validTemplateKeys(), ", "))
		}
		s, ok := val.(string)
		if !ok {
			return TemplateFormatDef{}, fmt.Errorf("invalid config templates.%s.%s: expected string, got %T", name, key, val)
		}
		def.Slots[key] = s
	}
	return def, nil
}

func parseAliasesSection(raw configValue, cfg *TemplateConfig) error {
	tbl, ok := asConfigTable(raw)
	if !ok {
		return fmt.Errorf("invalid config [template-aliases]: expected table, got %T", raw)
	}
	validator := template.NewAliasMap()
	for decl, val := range tbl {
		def, ok := val.(string)
		if !ok {
			return fmt.Errorf("invalid config template-aliases.%q: expected string, got %T", decl, val)
		}
		if err := validator.Insert(decl, def); err != nil {
			return err
		}
		cfg.Aliases[decl] = def
	}
	return nil
}

func parseColorsSection(raw configValue, cfg *TemplateConfig) error {
	tbl, ok := asConfigTable(raw)
	if !ok {
		return fmt.Errorf("invalid config [colors]: expected table, got %T", raw)
	}
	pal := template.NewPalette()
	for key, val := range tbl {
		if strings.TrimSpace(key) == "" {
			return fmt.Errorf("invalid style key colors.%q: key must not be empty", key)
		}
		spec, err := parseTemplateStyleSpec(key, val, cfg.Base16)
		if err != nil {
			return err
		}
		if err := pal.AddRule(key, spec); err != nil {
			return fmt.Errorf("invalid color for colors.%q: %w", key, err)
		}
		cfg.Colors[key] = spec
	}
	return nil
}

func parseTemplateStyleSpec(key string, val configValue, b16 *base16.Palette) (template.StyleSpec, error) {
	if s, ok := val.(string); ok {
		resolved, err := base16.ResolveColorToken(s, b16)
		if err != nil {
			return template.StyleSpec{}, fmt.Errorf("invalid color for colors.%q: %w", key, err)
		}
		return template.StyleSpec{FG: resolved}, nil
	}
	tbl, ok := asConfigTable(val)
	if !ok {
		return template.StyleSpec{}, fmt.Errorf("invalid color for colors.%q: expected string or table, got %T", key, val)
	}
	var spec template.StyleSpec
	for field, fval := range tbl {
		if err := applyTemplateStyleField(key, field, fval, b16, &spec); err != nil {
			return template.StyleSpec{}, err
		}
	}
	return spec, nil
}

func applyTemplateStyleField(colorKey, field string, val configValue, b16 *base16.Palette, spec *template.StyleSpec) error {
	switch strings.ToLower(strings.TrimSpace(field)) {
	case "fg":
		s, ok := val.(string)
		if !ok {
			return fmt.Errorf("invalid color for colors.%q.fg: expected string", colorKey)
		}
		resolved, err := base16.ResolveColorToken(s, b16)
		if err != nil {
			return fmt.Errorf("invalid color for colors.%q.fg: %w", colorKey, err)
		}
		spec.FG = resolved
	case "bg":
		s, ok := val.(string)
		if !ok {
			return fmt.Errorf("invalid color for colors.%q.bg: expected string", colorKey)
		}
		resolved, err := base16.ResolveColorToken(s, b16)
		if err != nil {
			return fmt.Errorf("invalid color for colors.%q.bg: %w", colorKey, err)
		}
		spec.BG = resolved
	case "bold", "dim", "italic", "underline", "reverse", "strikethrough":
		b, ok := val.(bool)
		if !ok {
			return fmt.Errorf("invalid color for colors.%q.%s: expected boolean", colorKey, field)
		}
		assignTemplateStyleBool(strings.ToLower(strings.TrimSpace(field)), b, spec)
	default:
		return fmt.Errorf("unknown style field colors.%q.%s", colorKey, field)
	}
	return nil
}

func assignTemplateStyleBool(field string, b bool, spec *template.StyleSpec) {
	switch field {
	case "bold":
		spec.Bold = &b
	case "dim":
		spec.Dim = &b
	case "italic":
		spec.Italic = &b
	case "underline":
		spec.Underline = &b
	case "reverse":
		spec.Reverse = &b
	case "strikethrough":
		spec.Strikethrough = &b
	}
}

func themeSearchDirs() []string {
	cfgDirs := configSearchDirs()
	dirs := make([]string, 0, len(cfgDirs))
	for _, dir := range cfgDirs {
		dirs = append(dirs, filepath.Join(dir, "themes"))
	}
	return dirs
}

func isThemeFilePath(raw string) bool {
	if strings.ContainsAny(raw, `/\`) || strings.HasPrefix(raw, "~") || strings.HasPrefix(raw, ".") {
		return true
	}
	switch strings.ToLower(filepath.Ext(raw)) {
	case ".yaml", ".yml", ".toml":
		return true
	default:
		return false
	}
}

func expandThemePath(raw, workingDir string) (string, error) {
	expanded := raw
	if raw == "~" || strings.HasPrefix(raw, "~/") || strings.HasPrefix(raw, `~\`) {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("expand theme path %q: %w", raw, err)
		}
		if raw == "~" {
			expanded = home
		} else {
			expanded = filepath.Join(home, raw[2:])
		}
	}
	return configFilename(workingDir, expanded), nil
}

func isSelectableThemeName(slug string) bool {
	trimmed := strings.TrimSpace(slug)
	if trimmed == "" || trimmed != slug {
		return false
	}
	switch strings.ToLower(trimmed) {
	case ThemeDefault, ThemeBase16:
		return false
	}
	return !isThemeFilePath(trimmed)
}

func resolveBase16Theme(themeName string, themeExplicit bool, inlineRaw configValue, workingDir string) (string, *base16.Palette, error) {
	if !themeExplicit {
		if inlineRaw == nil {
			return ThemeDefault, nil, nil
		}
		palette, err := parseInlineBase16Palette(inlineRaw)
		if err != nil {
			return "", nil, err
		}
		return ThemeBase16, palette, nil
	}
	return resolveExplicitBase16Theme(strings.TrimSpace(themeName), inlineRaw, workingDir)
}

func parseInlineBase16Palette(inlineRaw configValue) (*base16.Palette, error) {
	table, ok := asConfigTable(inlineRaw)
	if !ok {
		return nil, fmt.Errorf("invalid base16 section %v: expected a TOML table", inlineRaw)
	}
	input, err := extractBase16SchemeInput(table)
	if err != nil {
		return nil, err
	}
	return base16.FromInput(input, "[base16]")
}

func extractBase16SchemeInput(table configTable) (base16.SchemeInput, error) {
	input := base16.SchemeInput{Colors: make(map[string]string, 16)}
	var paletteSub configTable
	for _, key := range sortedConfigTableKeys(table) {
		lower := strings.ToLower(strings.TrimSpace(key))
		raw := table[key]
		if handled, err := applyInlineBase16Meta(&input, lower, raw); handled {
			if err != nil {
				return base16.SchemeInput{}, err
			}
			continue
		}
		if lower == "palette" {
			if raw == nil {
				continue
			}
			nested, ok := asConfigTable(raw)
			if !ok {
				return base16.SchemeInput{}, errors.New("invalid [base16].palette: expected a table")
			}
			paletteSub = nested
			continue
		}
		if err := applyInlineBase16Slot(input.Colors, key, raw); err != nil {
			return base16.SchemeInput{}, err
		}
	}
	if err := applyInlineBase16PaletteTable(input.Colors, paletteSub); err != nil {
		return base16.SchemeInput{}, err
	}
	return input, nil
}

func sortedConfigTableKeys(table configTable) []string {
	keys := make([]string, 0, len(table))
	for k := range table {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

func applyInlineBase16PaletteTable(colors map[string]string, paletteSub configTable) error {
	for _, key := range sortedConfigTableKeys(paletteSub) {
		if err := applyInlineBase16Slot(colors, key, paletteSub[key]); err != nil {
			return err
		}
	}
	return nil
}

func applyInlineBase16Meta(input *base16.SchemeInput, lower string, raw configValue) (bool, error) {
	var dst *string
	switch lower {
	case "system":
		dst = &input.System
	case "name":
		dst = &input.Name
	case "scheme":
		dst = &input.Scheme
	case "author":
		dst = &input.Author
	case "slug":
		dst = &input.Slug
	case "variant":
		dst = &input.Variant
	default:
		return false, nil
	}
	str, ok := raw.(string)
	if !ok {
		return true, fmt.Errorf("invalid [base16].%s: expected a string", lower)
	}
	*dst = str
	return true, nil
}

func applyInlineBase16Slot(colors map[string]string, key string, raw configValue) error {
	if _, ok := base16.SlotIndex(key); !ok {
		return nil
	}
	str, ok := raw.(string)
	if !ok {
		return fmt.Errorf("invalid [base16].%s: expected a hex color string", key)
	}
	colors[strings.ToLower(strings.TrimSpace(key))] = str
	return nil
}

func resolveExplicitBase16Theme(trimmed string, inlineRaw configValue, workingDir string) (string, *base16.Palette, error) {
	switch strings.ToLower(trimmed) {
	case "", ThemeDefault:
		return ThemeDefault, nil, nil
	case ThemeBase16:
		if inlineRaw == nil {
			return "", nil, errors.New(`ui.theme "base16" requires a [base16] color table in config`)
		}
		palette, err := parseInlineBase16Palette(inlineRaw)
		if err != nil {
			return "", nil, err
		}
		return ThemeBase16, palette, nil
	}
	if isThemeFilePath(trimmed) {
		resolvedPath, err := expandThemePath(trimmed, workingDir)
		if err != nil {
			return "", nil, err
		}
		palette, err := base16.LoadFile(resolvedPath)
		if err != nil {
			return "", nil, err
		}
		return trimmed, palette, nil
	}
	if path, ok := base16.FindInDirs(themeSearchDirs(), trimmed); ok {
		palette, err := base16.LoadFile(path)
		if err != nil {
			return "", nil, err
		}
		return trimmed, palette, nil
	}
	if preset, ok := base16.LookupPreset(trimmed); ok {
		return preset.Slug, &preset, nil
	}
	return "", nil, fmt.Errorf("unknown ui.theme %q (use %q, %q, a theme from \"tg config themes\", or a Base16 YAML/TOML file path)", trimmed, ThemeDefault, ThemeBase16)
}
