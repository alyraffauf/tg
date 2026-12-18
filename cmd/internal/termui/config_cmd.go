package termui

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/pelletier/go-toml/v2"
	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/cmd/internal/app"
	"github.com/alyraffauf/tg/cmd/internal/backend"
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
	_, _ = io.WriteString(writer, out.String())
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
func loadTemplateConfigFromTable(raw configTable) (TemplateConfig, error) {
	cfg := TemplateConfig{
		Default: "default",
		Formats: make(map[string]TemplateFormatDef),
		Aliases: make(map[string]string),
		Colors:  make(map[string]template.StyleSpec),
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
	return parseTemplateTable(configTable(raw), cfg)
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
		spec, err := parseTemplateStyleSpec(key, val)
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

func parseTemplateStyleSpec(key string, val configValue) (template.StyleSpec, error) {
	if s, ok := val.(string); ok {
		return template.StyleSpec{FG: s}, nil
	}
	tbl, ok := asConfigTable(val)
	if !ok {
		return template.StyleSpec{}, fmt.Errorf("invalid color for colors.%q: expected string or table, got %T", key, val)
	}
	var spec template.StyleSpec
	for field, fval := range tbl {
		if err := applyTemplateStyleField(key, field, fval, &spec); err != nil {
			return template.StyleSpec{}, err
		}
	}
	return spec, nil
}

func applyTemplateStyleField(colorKey, field string, val configValue, spec *template.StyleSpec) error {
	switch strings.ToLower(strings.TrimSpace(field)) {
	case "fg":
		s, ok := val.(string)
		if !ok {
			return fmt.Errorf("invalid color for colors.%q.fg: expected string", colorKey)
		}
		spec.FG = s
	case "bg":
		s, ok := val.(string)
		if !ok {
			return fmt.Errorf("invalid color for colors.%q.bg: expected string", colorKey)
		}
		spec.BG = s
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
