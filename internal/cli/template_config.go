package cli

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/pelletier/go-toml/v2"

	"github.com/alyraffauf/tg/internal/template"
)

type templateFormatDef struct {
	Color *bool
	Slots map[string]string
}

type templateConfig struct {
	Default string
	Formats map[string]templateFormatDef
	Aliases map[string]string
	Colors  map[string]template.StyleSpec
	LoadErr error
}

func (c templateConfig) hasNamedFormat(name string) bool {
	if name == "default" || name == "markdown" {
		return true
	}
	_, ok := c.Formats[name]
	return ok
}

func (c templateConfig) formatNames() []string {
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

func (c templateConfig) hasUserOverrideForSlot(formatName string, slot, headerSlot slotKey) bool {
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
func loadTemplateConfigFromTable(raw configTable) (templateConfig, error) {
	cfg := templateConfig{
		Default: "default",
		Formats: make(map[string]templateFormatDef),
		Aliases: make(map[string]string),
		Colors:  make(map[string]template.StyleSpec),
	}
	if err := parseTemplateTable(raw, &cfg); err != nil {
		return templateConfig{}, err
	}
	return cfg, nil
}

// loadTemplateConfig parses [ui], [templates], [template-aliases], and [colors]
// directly from a TOML config file (preserving exact key case and punctuation)
// and validates every template slot, alias, and color specification.
func loadTemplateConfig(configFile string) (templateConfig, error) {
	cfg := templateConfig{
		Default: "default",
		Formats: make(map[string]templateFormatDef),
		Aliases: make(map[string]string),
		Colors:  make(map[string]template.StyleSpec),
	}
	if configFile != "" {
		data, err := os.ReadFile(configFile) //nolint:gosec // user-selected config file path
		if err != nil {
			return templateConfig{}, fmt.Errorf("read config %q: %w", configFile, err)
		}
		if err := parseTemplateTOML(data, &cfg); err != nil {
			return templateConfig{}, err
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
func parseTemplateTOML(data []byte, cfg *templateConfig) error {
	var raw map[string]any
	if err := toml.Unmarshal(data, &raw); err != nil {
		return fmt.Errorf("parse config TOML: %w", err)
	}
	return parseTemplateTable(configTable(raw), cfg)
}

func parseTemplateTable(raw configTable, cfg *templateConfig) error {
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

func parseUITemplateSection(raw configValue, cfg *templateConfig) error {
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

func parseTemplatesSection(raw configValue, cfg *templateConfig) error {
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

func parseFormatTable(name string, sub configTable) (templateFormatDef, error) {
	def := templateFormatDef{Slots: make(map[string]string)}
	for key, val := range sub {
		if key == "color" {
			b, ok := val.(bool)
			if !ok {
				return templateFormatDef{}, fmt.Errorf("invalid config templates.%s.color: expected boolean, got %T", name, val)
			}
			def.Color = &b
			continue
		}
		if !isValidTemplateKey(key) {
			return templateFormatDef{}, fmt.Errorf("unknown template key templates.%s.%s (valid keys: %s)", name, key, strings.Join(validTemplateKeys(), ", "))
		}
		s, ok := val.(string)
		if !ok {
			return templateFormatDef{}, fmt.Errorf("invalid config templates.%s.%s: expected string, got %T", name, key, val)
		}
		def.Slots[key] = s
	}
	return def, nil
}

func parseAliasesSection(raw configValue, cfg *templateConfig) error {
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

func parseColorsSection(raw configValue, cfg *templateConfig) error {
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
