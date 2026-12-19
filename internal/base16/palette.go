// Package base16 parses, discovers, and maps Base16 (and Base24) color schemes.
package base16

import (
	"fmt"
	"image/color"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"charm.land/glamour/v2/ansi"
	"github.com/pelletier/go-toml/v2"
	"go.yaml.in/yaml/v3"

	"github.com/alyraffauf/tg/internal/template"
)

const maxThemeFileBytes = 1 << 20

var slotLabels = [16]string{
	"base00", "base01", "base02", "base03",
	"base04", "base05", "base06", "base07",
	"base08", "base09", "base0A", "base0B",
	"base0C", "base0D", "base0E", "base0F",
}

// Palette holds a 16-color Base16 scheme (base00 through base0F).
type Palette struct {
	Slug    string
	Name    string
	Author  string
	Variant string // "dark" or "light"
	Colors  [16]color.RGBA
}

// DiscoveredTheme represents a valid Base16 scheme file found in a themes directory.
type DiscoveredTheme struct {
	Slug    string
	Path    string
	Palette *Palette
}

// Color returns the color at Base16 slot index (0x00..0x0F).
func (p Palette) Color(index int) color.RGBA {
	return p.Colors[index]
}

// Hex returns the lowercase #rrggbb hex string for slot index (0x00..0x0F).
func (p Palette) Hex(index int) string {
	c := p.Colors[index]
	return fmt.Sprintf("#%02x%02x%02x", c.R, c.G, c.B)
}

// HexSlice returns all 16 palette colors as #rrggbb strings in slot order.
func (p Palette) HexSlice() []string {
	hexes := make([]string, 16)
	for i := range 16 {
		hexes[i] = p.Hex(i)
	}
	return hexes
}

// Slot resolves a Base16 token name such as "base0D" or "base0d".
func (p Palette) Slot(name string) (color.RGBA, bool) {
	idx, ok := SlotIndex(name)
	if !ok {
		return color.RGBA{}, false
	}
	return p.Colors[idx], true
}

// SlotHex resolves a Base16 token name to its #rrggbb hex string.
func (p Palette) SlotHex(name string) (string, bool) {
	idx, ok := SlotIndex(name)
	if !ok {
		return "", false
	}
	return p.Hex(idx), true
}

// IsDark reports whether the palette uses a dark background.
func (p Palette) IsDark() bool {
	switch strings.ToLower(strings.TrimSpace(p.Variant)) {
	case "dark":
		return true
	case "light":
		return false
	default:
		return relativeLuminance(p.Colors[0]) < 0.30
	}
}

// EffectiveVariant returns "dark" or "light".
func (p Palette) EffectiveVariant() string {
	if p.IsDark() {
		return "dark"
	}
	return "light"
}

// SlotIndex parses a Base16 slot name ("base00".."base0F", case-insensitive).
func SlotIndex(raw string) (int, bool) {
	lower := strings.ToLower(strings.TrimSpace(raw))
	suffix, ok := strings.CutPrefix(lower, "base0")
	if !ok || len(suffix) != 1 {
		return 0, false
	}
	val, err := strconv.ParseUint(suffix, 16, 8)
	if err != nil || val > 0x0f {
		return 0, false
	}
	return int(val), true
}

// ResolveColorToken resolves a base00..base0F token to its #rrggbb hex string,
// returning an error if a Base16 token is used without an active palette.
func ResolveColorToken(raw string, p *Palette) (string, error) {
	if raw == "" {
		return "", nil
	}
	if _, ok := SlotIndex(raw); ok {
		if p == nil {
			return "", fmt.Errorf("%q requires a base16 theme", raw)
		}
		hex, _ := p.SlotHex(raw)
		return hex, nil
	}
	return raw, nil
}

// ContrastRatio computes the WCAG 2.1 contrast ratio between two colors (1.0..21.0).
func ContrastRatio(a, b color.Color) float64 {
	lumA := relativeLuminance(a)
	lumB := relativeLuminance(b)
	if lumA < lumB {
		lumA, lumB = lumB, lumA
	}
	return (lumA + 0.05) / (lumB + 0.05)
}

// BestContrastColor picks the highest-contrast readable foreground color for bg.
// Palette candidates are preferred when one achieves at least 4.5:1 contrast;
// otherwise neutral black/white fallbacks are also evaluated.
func BestContrastColor(bg color.Color, paletteCandidates ...color.Color) color.Color {
	const targetRatio = 4.5
	fallbacks := []color.Color{
		color.RGBA{R: 0x00, G: 0x00, B: 0x00, A: 0xff},
		color.RGBA{R: 0xff, G: 0xff, B: 0xff, A: 0xff},
	}

	best := bestCandidate(bg, paletteCandidates)
	if best != nil && ContrastRatio(best, bg) >= targetRatio {
		return best
	}
	bestFallback := bestCandidate(bg, fallbacks)
	if best == nil || ContrastRatio(bestFallback, bg) > ContrastRatio(best, bg) {
		return bestFallback
	}
	return best
}

func bestCandidate(bg color.Color, candidates []color.Color) color.Color {
	var best color.Color
	bestRatio := 0.0
	for _, c := range candidates {
		if c == nil {
			continue
		}
		if ratio := ContrastRatio(c, bg); ratio > bestRatio {
			bestRatio = ratio
			best = c
		}
	}
	return best
}

// BadgeContrastColors selects high-contrast dark and light text colors derived from p.
func BadgeContrastColors(p *Palette) (darkText, lightText color.Color) {
	darkText = color.RGBA{R: 0x0d, G: 0x11, B: 0x17, A: 0xff}
	lightText = color.RGBA{R: 0xff, G: 0xff, B: 0xff, A: 0xff}

	bgLum := relativeLuminance(p.Colors[0x00])
	fgLum := relativeLuminance(p.Colors[0x05])
	hiLum := relativeLuminance(p.Colors[0x07])

	switch {
	case bgLum < 0.15:
		darkText = p.Colors[0x00]
	case fgLum < 0.15:
		darkText = p.Colors[0x05]
	case hiLum < 0.15:
		darkText = p.Colors[0x07]
	}

	switch {
	case bgLum > 0.70:
		lightText = p.Colors[0x00]
	case hiLum > 0.70:
		lightText = p.Colors[0x07]
	case fgLum > 0.70:
		lightText = p.Colors[0x05]
	}
	return darkText, lightText
}

type schemeMeta struct {
	system  string
	name    string
	scheme  string
	author  string
	slug    string
	variant string
}

func validateSystem(system, source string) error {
	switch strings.ToLower(strings.TrimSpace(system)) {
	case "", "base16", "base24":
		return nil
	default:
		return fmt.Errorf("invalid %s: unsupported theme system %q (expected base16 or base24)", source, system)
	}
}

func normalizeVariant(variant, source string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(variant)) {
	case "":
		return "", nil
	case "dark":
		return "dark", nil
	case "light":
		return "light", nil
	default:
		return "", fmt.Errorf("invalid %s: unsupported variant %q (expected dark or light)", source, variant)
	}
}

func finalizePalette(meta schemeMeta, slots [16]color.RGBA, seen [16]bool, source string) (*Palette, error) {
	if err := validateSystem(meta.system, source); err != nil {
		return nil, err
	}
	variant, err := normalizeVariant(meta.variant, source)
	if err != nil {
		return nil, err
	}
	var missing []string
	for i, ok := range seen {
		if !ok {
			missing = append(missing, slotLabels[i])
		}
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("invalid %s: missing required colors: %s", source, strings.Join(missing, ", "))
	}
	name := strings.TrimSpace(meta.name)
	if name == "" {
		name = strings.TrimSpace(meta.scheme)
	}
	palette := &Palette{
		Slug:    strings.TrimSpace(meta.slug),
		Name:    name,
		Author:  strings.TrimSpace(meta.author),
		Variant: variant,
		Colors:  slots,
	}
	if palette.Variant == "" {
		palette.Variant = palette.EffectiveVariant()
	}
	return palette, nil
}

func assignSlot(slots *[16]color.RGBA, seen *[16]bool, idx int, raw, source string) error {
	parsed, ok := parseHexColor(raw)
	if !ok {
		return fmt.Errorf("invalid %s.%s %q: expected a hex color such as \"#1e1e2e\"", source, slotLabels[idx], raw)
	}
	slots[idx] = parsed
	seen[idx] = true
	return nil
}

// ParseYAML parses a Base16 (or Base24) YAML scheme in either tinted-theming
// spec 0.11 format (nested palette map) or legacy flat base00..base0F format.
func ParseYAML(data []byte, source string) (*Palette, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("parse %s: %w", source, err)
	}
	if doc.Kind == 0 || len(doc.Content) == 0 {
		return nil, fmt.Errorf("invalid %s: empty YAML document", source)
	}
	root := doc.Content[0]
	if root.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("invalid %s: expected a YAML mapping", source)
	}

	var meta schemeMeta
	var slots [16]color.RGBA
	var seen [16]bool

	paletteNode, err := parseYAMLRoot(root, &meta, &slots, &seen, source)
	if err != nil {
		return nil, err
	}
	if paletteNode != nil {
		if err := parseYAMLPaletteNode(paletteNode, &slots, &seen, source); err != nil {
			return nil, err
		}
	}
	return finalizePalette(meta, slots, seen, source)
}

func parseYAMLRoot(root *yaml.Node, meta *schemeMeta, slots *[16]color.RGBA, seen *[16]bool, source string) (*yaml.Node, error) {
	var paletteNode *yaml.Node
	for i := 0; i+1 < len(root.Content); i += 2 {
		key := strings.TrimSpace(root.Content[i].Value)
		val := root.Content[i+1]
		lower := strings.ToLower(key)
		if applyYAMLMeta(meta, lower, val) {
			continue
		}
		if lower == "palette" {
			if val.Kind != yaml.MappingNode {
				return nil, fmt.Errorf("invalid %s: palette must be a YAML mapping", source)
			}
			paletteNode = val
			continue
		}
		if err := applyYAMLSlot(slots, seen, key, val, source); err != nil {
			return nil, err
		}
	}
	return paletteNode, nil
}

func applyYAMLMeta(meta *schemeMeta, lower string, val *yaml.Node) bool {
	var dst *string
	switch lower {
	case "system":
		dst = &meta.system
	case "name":
		dst = &meta.name
	case "scheme":
		dst = &meta.scheme
	case "author":
		dst = &meta.author
	case "slug":
		dst = &meta.slug
	case "variant":
		dst = &meta.variant
	default:
		return false
	}
	if val.Kind == yaml.ScalarNode {
		*dst = val.Value
	}
	return true
}

func parseYAMLPaletteNode(node *yaml.Node, slots *[16]color.RGBA, seen *[16]bool, source string) error {
	for i := 0; i+1 < len(node.Content); i += 2 {
		key := strings.TrimSpace(node.Content[i].Value)
		if err := applyYAMLSlot(slots, seen, key, node.Content[i+1], source); err != nil {
			return err
		}
	}
	return nil
}

func applyYAMLSlot(slots *[16]color.RGBA, seen *[16]bool, key string, val *yaml.Node, source string) error {
	idx, ok := SlotIndex(key)
	if !ok {
		return nil
	}
	if val.Kind != yaml.ScalarNode {
		return fmt.Errorf("invalid %s.%s: expected a hex color string", source, slotLabels[idx])
	}
	return assignSlot(slots, seen, idx, val.Value, source)
}

// ParseMap parses a Base16 palette from a decoded TOML/config map.
func ParseMap(table map[string]any, source string) (*Palette, error) {
	if nested, ok := lookupCaseInsensitive(table, "base16"); ok {
		if inner, isMap := nested.(map[string]any); isMap {
			return ParseMap(inner, source)
		}
	}

	var meta schemeMeta
	var slots [16]color.RGBA
	var seen [16]bool

	paletteMap, err := parseMapRoot(table, &meta, &slots, &seen, source)
	if err != nil {
		return nil, err
	}
	if paletteMap != nil {
		if err := applySlotMap(&slots, &seen, paletteMap, source); err != nil {
			return nil, err
		}
	}
	return finalizePalette(meta, slots, seen, source)
}

func parseMapRoot(table map[string]any, meta *schemeMeta, slots *[16]color.RGBA, seen *[16]bool, source string) (map[string]any, error) {
	keys := sortedKeys(table)
	var paletteMap map[string]any
	for _, key := range keys {
		raw := table[key]
		lower := strings.ToLower(strings.TrimSpace(key))
		if handled, err := applyMapMeta(meta, lower, raw, source); handled {
			if err != nil {
				return nil, err
			}
			continue
		}
		if lower == "palette" {
			nested, ok := raw.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("invalid %s.palette: expected a table", source)
			}
			paletteMap = nested
			continue
		}
		if err := applyMapSlot(slots, seen, key, raw, source); err != nil {
			return nil, err
		}
	}
	return paletteMap, nil
}

func applyMapMeta(meta *schemeMeta, lower string, raw any, source string) (bool, error) {
	var dst *string
	switch lower {
	case "system":
		dst = &meta.system
	case "name":
		dst = &meta.name
	case "scheme":
		dst = &meta.scheme
	case "author":
		dst = &meta.author
	case "slug":
		dst = &meta.slug
	case "variant":
		dst = &meta.variant
	default:
		return false, nil
	}
	str, ok := raw.(string)
	if !ok {
		return true, fmt.Errorf("invalid %s.%s: expected a string", source, lower)
	}
	*dst = str
	return true, nil
}

func applySlotMap(slots *[16]color.RGBA, seen *[16]bool, table map[string]any, source string) error {
	for _, key := range sortedKeys(table) {
		if err := applyMapSlot(slots, seen, key, table[key], source); err != nil {
			return err
		}
	}
	return nil
}

func applyMapSlot(slots *[16]color.RGBA, seen *[16]bool, key string, raw any, source string) error {
	idx, ok := SlotIndex(key)
	if !ok {
		return nil
	}
	str, ok := raw.(string)
	if !ok {
		return fmt.Errorf("invalid %s.%s: expected a hex color string", source, slotLabels[idx])
	}
	return assignSlot(slots, seen, idx, str, source)
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

func lookupCaseInsensitive(m map[string]any, key string) (any, bool) {
	if v, ok := m[key]; ok {
		return v, true
	}
	for k, v := range m {
		if strings.EqualFold(k, key) {
			return v, true
		}
	}
	return nil, false
}

// SchemeInput holds typed Base16 metadata and color slots extracted from config.
type SchemeInput struct {
	System  string
	Name    string
	Scheme  string
	Author  string
	Slug    string
	Variant string
	Colors  map[string]string
}

// FromInput validates and builds a Palette from a typed SchemeInput.
func FromInput(input SchemeInput, source string) (*Palette, error) {
	meta := schemeMeta{
		system:  input.System,
		name:    input.Name,
		scheme:  input.Scheme,
		author:  input.Author,
		slug:    input.Slug,
		variant: input.Variant,
	}
	var slots [16]color.RGBA
	var seen [16]bool
	keys := make([]string, 0, len(input.Colors))
	for k := range input.Colors {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, key := range keys {
		idx, ok := SlotIndex(key)
		if !ok {
			continue
		}
		if err := assignSlot(&slots, &seen, idx, input.Colors[key], source); err != nil {
			return nil, err
		}
	}
	return finalizePalette(meta, slots, seen, source)
}

func readRegularThemeFile(path string) ([]byte, error) {
	file, err := openRegularFileNoBlock(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, maxThemeFileBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxThemeFileBytes {
		return nil, fmt.Errorf("file exceeds %d bytes", maxThemeFileBytes)
	}
	return data, nil
}

// LoadFile reads and parses a Base16 YAML or TOML scheme file from disk.
func LoadFile(path string) (*Palette, error) {
	data, err := readRegularThemeFile(path)
	if err != nil {
		return nil, fmt.Errorf("read theme %q: %w", path, err)
	}

	source := fmt.Sprintf("theme %q", path)
	var palette *Palette
	if strings.EqualFold(filepath.Ext(path), ".toml") {
		var raw map[string]any
		if decErr := toml.Unmarshal(data, &raw); decErr != nil {
			return nil, fmt.Errorf("parse %s: %w", source, decErr)
		}
		palette, err = ParseMap(raw, source)
	} else {
		palette, err = ParseYAML(data, source)
	}
	if err != nil {
		return nil, err
	}

	stem := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	if palette.Slug == "" {
		palette.Slug = stem
	}
	if palette.Name == "" {
		palette.Name = stem
	}
	return palette, nil
}

var themeFileExtensions = []string{".yaml", ".yml", ".toml"}

type themeFileCandidate struct {
	slug     string
	path     string
	extRank  int
	fileName string
}

func themeExtensionRank(ext string) int {
	return slices.Index(themeFileExtensions, strings.ToLower(ext))
}

func collectDirThemeCandidates(dir string) []themeFileCandidate {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	bestByKey := make(map[string]themeFileCandidate)
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		ext := filepath.Ext(entry.Name())
		rank := themeExtensionRank(ext)
		if rank < 0 {
			continue
		}
		stem := strings.TrimSuffix(entry.Name(), ext)
		key := strings.ToLower(stem)
		cand := themeFileCandidate{
			slug:     stem,
			path:     filepath.Join(dir, entry.Name()),
			extRank:  rank,
			fileName: entry.Name(),
		}
		if prev, exists := bestByKey[key]; !exists || isBetterThemeCandidate(cand, prev) {
			bestByKey[key] = cand
		}
	}
	out := make([]themeFileCandidate, 0, len(bestByKey))
	for _, cand := range bestByKey {
		out = append(out, cand)
	}
	slices.SortFunc(out, func(a, b themeFileCandidate) int {
		return strings.Compare(strings.ToLower(a.slug), strings.ToLower(b.slug))
	})
	return out
}

func isBetterThemeCandidate(a, b themeFileCandidate) bool {
	if a.extRank != b.extRank {
		return a.extRank < b.extRank
	}
	return a.fileName < b.fileName
}

// FindInDirs searches dirs for a theme file matching name using the same
// extension priority (.yaml, .yml, .toml) as DiscoverInDirs.
func FindInDirs(dirs []string, name string) (string, bool) {
	target := strings.ToLower(strings.TrimSpace(name))
	if target == "" {
		return "", false
	}
	for _, dir := range dirs {
		for _, cand := range collectDirThemeCandidates(dir) {
			if strings.EqualFold(cand.slug, target) {
				return cand.path, true
			}
		}
	}
	return "", false
}

// ShadowedSlugsInDirs returns the lowercase slugs of all candidate theme files
// present in dirs (whether valid or invalid), matching FindInDirs precedence.
func ShadowedSlugsInDirs(dirs []string) map[string]struct{} {
	shadowed := make(map[string]struct{})
	for _, dir := range dirs {
		for _, cand := range collectDirThemeCandidates(dir) {
			shadowed[strings.ToLower(cand.slug)] = struct{}{}
		}
	}
	return shadowed
}

// DiscoverInDirs loads all valid YAML and TOML Base16 theme files from dirs
// using the same candidate precedence as FindInDirs.
func DiscoverInDirs(dirs []string) []DiscoveredTheme {
	seen := make(map[string]struct{})
	var found []DiscoveredTheme
	for _, dir := range dirs {
		for _, cand := range collectDirThemeCandidates(dir) {
			key := strings.ToLower(cand.slug)
			if _, exists := seen[key]; exists {
				continue
			}
			// Reserve this stem before validation so an invalid higher-priority
			// file masks lower-priority files just like FindInDirs does.
			seen[key] = struct{}{}
			palette, err := LoadFile(cand.path)
			if err != nil {
				continue
			}
			found = append(found, DiscoveredTheme{
				Slug:    cand.slug,
				Path:    cand.path,
				Palette: palette,
			})
		}
	}
	slices.SortFunc(found, func(a, b DiscoveredTheme) int {
		return strings.Compare(strings.ToLower(a.Slug), strings.ToLower(b.Slug))
	})
	return found
}

// GlamourStyle builds a Glamour Markdown StyleConfig mapped from p.
func GlamourStyle(p *Palette) ansi.StyleConfig {
	str := func(s string) *string { return &s }
	hex := func(idx int) *string {
		h := p.Hex(idx)
		return &h
	}
	boolPtr := func(b bool) *bool { return &b }
	uintPtr := func(u uint) *uint { return &u }

	return ansi.StyleConfig{
		Document: ansi.StyleBlock{
			StylePrimitive: ansi.StylePrimitive{
				BlockPrefix: "\n",
				BlockSuffix: "\n",
				Color:       hex(0x05),
			},
			Margin: uintPtr(2),
		},
		BlockQuote: ansi.StyleBlock{
			StylePrimitive: ansi.StylePrimitive{Color: hex(0x04)},
			Indent:         uintPtr(1),
			IndentToken:    str("│ "),
		},
		List: ansi.StyleList{
			StyleBlock: ansi.StyleBlock{
				StylePrimitive: ansi.StylePrimitive{Color: hex(0x05)},
			},
			LevelIndent: 2,
		},
		Heading: ansi.StyleBlock{
			StylePrimitive: ansi.StylePrimitive{
				BlockSuffix: "\n",
				Color:       hex(0x0D),
				Bold:        boolPtr(true),
			},
		},
		H1: ansi.StyleBlock{StylePrimitive: ansi.StylePrimitive{Prefix: "# ", Color: hex(0x0D), Bold: boolPtr(true)}},
		H2: ansi.StyleBlock{StylePrimitive: ansi.StylePrimitive{Prefix: "## ", Color: hex(0x0E), Bold: boolPtr(true)}},
		H3: ansi.StyleBlock{StylePrimitive: ansi.StylePrimitive{Prefix: "### ", Color: hex(0x0C), Bold: boolPtr(true)}},
		H4: ansi.StyleBlock{StylePrimitive: ansi.StylePrimitive{Prefix: "#### ", Color: hex(0x0B), Bold: boolPtr(true)}},
		H5: ansi.StyleBlock{StylePrimitive: ansi.StylePrimitive{Prefix: "##### ", Color: hex(0x0A), Bold: boolPtr(true)}},
		H6: ansi.StyleBlock{StylePrimitive: ansi.StylePrimitive{Prefix: "###### ", Color: hex(0x09), Bold: boolPtr(true)}},
		Strikethrough: ansi.StylePrimitive{
			CrossedOut: boolPtr(true),
		},
		Emph:   ansi.StylePrimitive{Italic: boolPtr(true)},
		Strong: ansi.StylePrimitive{Bold: boolPtr(true)},
		HorizontalRule: ansi.StylePrimitive{
			Color:  hex(0x03),
			Format: "\n--------\n",
		},
		Item: ansi.StylePrimitive{BlockPrefix: "• "},
		Enumeration: ansi.StylePrimitive{
			BlockPrefix: ". ",
			Color:       hex(0x0D),
		},
		Task: ansi.StyleTask{
			Ticked:   "[✓] ",
			Unticked: "[ ] ",
		},
		Link:     ansi.StylePrimitive{Color: hex(0x0D), Underline: boolPtr(true)},
		LinkText: ansi.StylePrimitive{Color: hex(0x0C), Bold: boolPtr(true)},
		Image:    ansi.StylePrimitive{Color: hex(0x0D), Underline: boolPtr(true)},
		ImageText: ansi.StylePrimitive{
			Color:  hex(0x0C),
			Format: "Image: {{.text}} →",
		},
		Code: ansi.StyleBlock{
			StylePrimitive: ansi.StylePrimitive{
				Prefix:          " ",
				Suffix:          " ",
				Color:           hex(0x09),
				BackgroundColor: hex(0x01),
			},
		},
		CodeBlock: ansi.StyleCodeBlock{
			StyleBlock: ansi.StyleBlock{
				StylePrimitive: ansi.StylePrimitive{Color: hex(0x05)},
				Margin:         uintPtr(2),
			},
			Chroma: &ansi.Chroma{
				Text:                ansi.StylePrimitive{Color: hex(0x05)},
				Error:               ansi.StylePrimitive{Color: hex(0x08)},
				Comment:             ansi.StylePrimitive{Color: hex(0x03)},
				CommentPreproc:      ansi.StylePrimitive{Color: hex(0x0F)},
				Keyword:             ansi.StylePrimitive{Color: hex(0x0E)},
				KeywordReserved:     ansi.StylePrimitive{Color: hex(0x0E)},
				KeywordNamespace:    ansi.StylePrimitive{Color: hex(0x0E)},
				KeywordType:         ansi.StylePrimitive{Color: hex(0x0A)},
				Operator:            ansi.StylePrimitive{Color: hex(0x0C)},
				Punctuation:         ansi.StylePrimitive{Color: hex(0x05)},
				Name:                ansi.StylePrimitive{Color: hex(0x05)},
				NameBuiltin:         ansi.StylePrimitive{Color: hex(0x0D)},
				NameTag:             ansi.StylePrimitive{Color: hex(0x08)},
				NameAttribute:       ansi.StylePrimitive{Color: hex(0x0D)},
				NameClass:           ansi.StylePrimitive{Color: hex(0x0A)},
				NameConstant:        ansi.StylePrimitive{Color: hex(0x09)},
				NameDecorator:       ansi.StylePrimitive{Color: hex(0x0E)},
				NameException:       ansi.StylePrimitive{Color: hex(0x08)},
				NameFunction:        ansi.StylePrimitive{Color: hex(0x0D)},
				NameOther:           ansi.StylePrimitive{Color: hex(0x05)},
				Literal:             ansi.StylePrimitive{Color: hex(0x09)},
				LiteralNumber:       ansi.StylePrimitive{Color: hex(0x09)},
				LiteralDate:         ansi.StylePrimitive{Color: hex(0x0B)},
				LiteralString:       ansi.StylePrimitive{Color: hex(0x0B)},
				LiteralStringEscape: ansi.StylePrimitive{Color: hex(0x0C)},
				GenericDeleted:      ansi.StylePrimitive{Color: hex(0x08)},
				GenericEmph:         ansi.StylePrimitive{Italic: boolPtr(true)},
				GenericInserted:     ansi.StylePrimitive{Color: hex(0x0B)},
				GenericStrong:       ansi.StylePrimitive{Bold: boolPtr(true)},
				GenericSubheading:   ansi.StylePrimitive{Color: hex(0x0D)},
				Background:          ansi.StylePrimitive{BackgroundColor: hex(0x01)},
			},
		},
		DefinitionDescription: ansi.StylePrimitive{BlockPrefix: "\n🠶 "},
		HTMLBlock:             ansi.StyleBlock{StylePrimitive: ansi.StylePrimitive{Color: hex(0x03)}},
		HTMLSpan:              ansi.StyleBlock{StylePrimitive: ansi.StylePrimitive{Color: hex(0x03)}},
	}
}

// TemplatePalette builds a template.Palette derived from p.
func TemplatePalette(p *Palette) *template.Palette {
	pal := template.NewPalette()
	tr := true
	chipColor := BestContrastColor(p.Colors[0x02], p.Colors[0x00], p.Colors[0x05], p.Colors[0x07])
	chipFG := colorToHex(chipColor)
	rules := []struct {
		key  string
		spec template.StyleSpec
	}{
		{"punct", template.StyleSpec{FG: p.Hex(0x04)}},
		{"heading", template.StyleSpec{FG: p.Hex(0x05), Bold: &tr}},
		{"error heading", template.StyleSpec{FG: p.Hex(0x08), Bold: &tr}},
		{"warning heading", template.StyleSpec{FG: p.Hex(0x0A), Bold: &tr}},
		{"hint heading", template.StyleSpec{FG: p.Hex(0x0C)}},
		{"chip", template.StyleSpec{FG: chipFG, BG: p.Hex(0x02)}},
		{"id", template.StyleSpec{FG: p.Hex(0x0D)}},
		{"state open", template.StyleSpec{FG: p.Hex(0x0B)}},
		{"state closed", template.StyleSpec{FG: p.Hex(0x08)}},
		{"state completed", template.StyleSpec{FG: p.Hex(0x0E)}},
		{"state merged", template.StyleSpec{FG: p.Hex(0x0E)}},
		{"prefix", template.StyleSpec{FG: p.Hex(0x0D), Bold: &tr}},
		{"rest", template.StyleSpec{FG: p.Hex(0x03)}},
		{"status success", template.StyleSpec{FG: p.Hex(0x0B)}},
		{"status failed", template.StyleSpec{FG: p.Hex(0x08)}},
		{"status timeout", template.StyleSpec{FG: p.Hex(0x08)}},
		{"status running", template.StyleSpec{FG: p.Hex(0x0C)}},
		{"status blocked", template.StyleSpec{FG: p.Hex(0x0A)}},
		{"status pending", template.StyleSpec{FG: p.Hex(0x0A)}},
		{"status cancelled", template.StyleSpec{FG: p.Hex(0x04)}},
		{"md emph", template.StyleSpec{Italic: &tr}},
		{"md strong", template.StyleSpec{Bold: &tr}},
		{"md strike", template.StyleSpec{Strikethrough: &tr}},
		{"md code", template.StyleSpec{FG: p.Hex(0x09)}},
		{"md codeblock", template.StyleSpec{BG: p.Hex(0x01)}},
		{"md link", template.StyleSpec{FG: p.Hex(0x0D), Underline: &tr}},
		{"md url", template.StyleSpec{FG: p.Hex(0x04)}},
		{"md image", template.StyleSpec{FG: p.Hex(0x0E)}},
		{"md quote", template.StyleSpec{FG: p.Hex(0x04), Italic: &tr}},
		{"md task done", template.StyleSpec{FG: p.Hex(0x0B)}},
		{"md footnote", template.StyleSpec{FG: p.Hex(0x0C)}},
		{"md html", template.StyleSpec{FG: p.Hex(0x03)}},
		{"diff header", template.StyleSpec{Bold: &tr}},
		{"diff hunk", template.StyleSpec{FG: p.Hex(0x0C)}},
		{"diff added", template.StyleSpec{FG: p.Hex(0x0B)}},
		{"diff removed", template.StyleSpec{FG: p.Hex(0x08)}},
	}
	for _, r := range rules {
		_ = pal.AddRule(r.key, r.spec)
	}
	return pal
}

func colorToHex(c color.Color) string {
	rgba, ok := color.RGBAModel.Convert(c).(color.RGBA)
	if !ok {
		return "#000000"
	}
	return fmt.Sprintf("#%02x%02x%02x", rgba.R, rgba.G, rgba.B)
}

func parseHexColor(raw string) (color.RGBA, bool) {
	cleaned := strings.TrimPrefix(strings.TrimSpace(raw), "#")
	switch len(cleaned) {
	case 3:
		r, errR := strconv.ParseUint(strings.Repeat(cleaned[0:1], 2), 16, 8)
		g, errG := strconv.ParseUint(strings.Repeat(cleaned[1:2], 2), 16, 8)
		b, errB := strconv.ParseUint(strings.Repeat(cleaned[2:3], 2), 16, 8)
		if errR != nil || errG != nil || errB != nil {
			return color.RGBA{}, false
		}
		return color.RGBA{R: uint8(r), G: uint8(g), B: uint8(b), A: 0xff}, true
	case 6:
		value, err := strconv.ParseUint(cleaned, 16, 32)
		if err != nil {
			return color.RGBA{}, false
		}
		return color.RGBA{
			R: uint8((value >> 16) & 0xff),
			G: uint8((value >> 8) & 0xff),
			B: uint8(value & 0xff),
			A: 0xff,
		}, true
	default:
		return color.RGBA{}, false
	}
}

func relativeLuminance(c color.Color) float64 {
	if c == nil {
		return 0
	}
	r16, g16, b16, _ := c.RGBA()
	return 0.2126*linearizeChannel(float64(r16)/65535.0) +
		0.7152*linearizeChannel(float64(g16)/65535.0) +
		0.0722*linearizeChannel(float64(b16)/65535.0)
}

func linearizeChannel(channel float64) float64 {
	if channel <= 0.03928 {
		return channel / 12.92
	}
	return math.Pow((channel+0.055)/1.055, 2.4)
}
