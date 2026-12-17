package cli

import (
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
	"github.com/alyraffauf/tg/internal/template"
)

const templateOperatorsSummary = "++ (concatenate), || && ! (logic), == != < <= > >=, + - * / %"

func newConfigCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "config",
		Short: "Inspect configuration and output templates",
		Long:  `Inspect tg configuration, custom output templates, aliases, and template types.`,
	}
}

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
			cfg := templateRuntimeFromContext(cmd.Context()).config
			docs := buildTemplateDocs(cfg)
			return outputWithMarkdown(cmd, docs, renderTemplateDocsMarkdown, func(result *app.TemplateDocsResult) {
				renderTemplateDocsHuman(cmd.OutOrStdout(), result)
			})
		},
	}
}

func buildTemplateDocs(cfg templateConfig) *app.TemplateDocsResult {
	active := cfg.Default
	if active == "" {
		active = "default"
	}
	return &app.TemplateDocsResult{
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

func collectNamedTemplateDocs(cfg templateConfig) []app.NamedTemplateDoc {
	out := make([]app.NamedTemplateDoc, 0, 3+len(cfg.Formats))
	for _, builtin := range []string{"default", "json", "markdown"} {
		doc := app.NamedTemplateDoc{Name: builtin, Source: "built-in"}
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
		out = append(out, app.NamedTemplateDoc{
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

func collectSlotDocs(catalog []templateSlotMeta) []app.TemplateSlotDoc {
	out := make([]app.TemplateSlotDoc, len(catalog))
	for i, item := range catalog {
		out[i] = app.TemplateSlotDoc{Key: item.Key, SelfType: item.SelfType, Doc: item.Doc}
	}
	return out
}

func collectAliasDocs(cfg templateConfig) []app.TemplateAliasDoc {
	byDecl := make(map[string]app.TemplateAliasDoc)
	for _, a := range template.DefaultAliases() {
		byDecl[a.Declaration] = app.TemplateAliasDoc{
			Declaration: a.Declaration,
			Definition:  a.Definition,
			Doc:         a.Doc,
			Source:      "built-in",
		}
	}
	for decl, def := range cfg.Aliases {
		existing := byDecl[decl]
		byDecl[decl] = app.TemplateAliasDoc{
			Declaration: decl,
			Definition:  def,
			Doc:         existing.Doc,
			Source:      "config",
		}
	}
	out := make([]app.TemplateAliasDoc, 0, len(byDecl))
	for _, doc := range byDecl {
		out = append(out, doc)
	}
	slices.SortFunc(out, func(a, b app.TemplateAliasDoc) int {
		return strings.Compare(a.Declaration, b.Declaration)
	})
	return out
}

func collectTypeDocs(schema *template.Schema) []app.TemplateTypeDoc {
	types := schema.Types()
	out := make([]app.TemplateTypeDoc, len(types))
	for i, obj := range types {
		fields := make([]app.TemplateFieldDoc, len(obj.Fields))
		for j, f := range obj.Fields {
			fields[j] = app.TemplateFieldDoc{
				Name: f.Name,
				Type: f.Type.String(),
				Doc:  f.Doc,
			}
		}
		out[i] = app.TemplateTypeDoc{
			Name:    obj.Name,
			Doc:     obj.Doc,
			Display: obj.Display,
			Fields:  fields,
		}
	}
	return out
}

func collectEntryDocs(entries []template.DocEntry) []app.TemplateEntryDoc {
	out := make([]app.TemplateEntryDoc, len(entries))
	for i, e := range entries {
		out[i] = app.TemplateEntryDoc{Signature: e.Signature, Doc: e.Doc}
	}
	return out
}

func collectMethodDocs(groups []template.MethodGroup) []app.TemplateMethodGroupDoc {
	out := make([]app.TemplateMethodGroupDoc, len(groups))
	for i, g := range groups {
		out[i] = app.TemplateMethodGroupDoc{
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

func renderTemplateDocsHuman(writer io.Writer, docs *app.TemplateDocsResult) {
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

func renderTemplateDocsMarkdown(writer io.Writer, docs *app.TemplateDocsResult) error {
	var out strings.Builder
	out.WriteString("# Output Templates\n\n")
	fmt.Fprintf(&out, "- **Active template:** %s\n\n", markdownCode(docs.ActiveTemplate))

	for _, writeSection := range []func(*strings.Builder, *app.TemplateDocsResult) error{
		writeTemplateDocsMarkdownHeaderSections,
		writeTemplateDocsMarkdownTypes,
		writeTemplateDocsMarkdownFunctionsAndMethods,
	} {
		if err := writeSection(&out, docs); err != nil {
			return err
		}
	}

	fmt.Fprintf(&out, "\n## Operators and Syntax\n\n- **Operators:** %s\n", escapeMarkdownInline(docs.Operators))
	out.WriteString("- **Strings:** double-quoted with escapes or single-quoted raw strings.\n")
	out.WriteString("- **Keywords:** `self`, plus `show_comments` and `show_checks` in ticket views.\n")
	out.WriteString("- **Colors:** `label(\"name\", x)` plus a `[colors]` table in `config.toml`.\n")
	_, err := io.WriteString(writer, out.String())
	return err
}

func writeTemplateDocsMarkdownHeaderSections(out *strings.Builder, docs *app.TemplateDocsResult) error {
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

func writeTemplateDocsMarkdownTypes(out *strings.Builder, docs *app.TemplateDocsResult) error {
	out.WriteString("\n## Types\n")
	for _, ty := range docs.Types {
		fmt.Fprintf(out, "\n### %s\n\n%s\n\n", escapeMarkdownInline(ty.Name), escapeMarkdownInline(ty.Doc))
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

func writeTemplateDocsMarkdownFunctionsAndMethods(out *strings.Builder, docs *app.TemplateDocsResult) error {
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
		fmt.Fprintf(out, "\n### %s\n\n", escapeMarkdownInline(group.Type))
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
