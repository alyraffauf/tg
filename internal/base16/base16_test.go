package base16

import (
	"image/color"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/alyraffauf/tg/internal/template"
)

func sampleYAMLv011() string {
	return `system: "base16"
name: "Custom Dark"
author: "Alice"
variant: "dark"
palette:
  base00: "#101112"
  base01: "#1a1b1c"
  base02: "#2a2b2c"
  base03: "#4a4b4c"
  base04: "#8a8b8c"
  base05: "#dadbdc"
  base06: "#eaebec"
  base07: "#fafbfc"
  base08: "#e06c75"
  base09: "#d19a66"
  base0A: "#e5c07b"
  base0B: "#98c379"
  base0C: "#56b6c2"
  base0D: "#61afef"
  base0E: "#c678dd"
  base0F: "#be5046"
`
}

func TestBuiltinPresetsValid(t *testing.T) {
	presets := BuiltinPresets()
	if len(presets) == 0 {
		t.Fatal("expected curated built-in Base16 presets")
	}

	seen := make(map[string]struct{}, len(presets))
	slugs := make([]string, 0, len(presets))
	for _, p := range presets {
		if p.Slug == "" || p.Name == "" {
			t.Errorf("preset missing slug or name: %+v", p)
		}
		if p.Variant != "dark" && p.Variant != "light" {
			t.Errorf("preset %q has invalid variant %q", p.Slug, p.Variant)
		}
		if _, dup := seen[p.Slug]; dup {
			t.Errorf("duplicate built-in preset slug %q", p.Slug)
		}
		seen[p.Slug] = struct{}{}
		slugs = append(slugs, p.Slug)

		got, ok := LookupPreset(strings.ToUpper(p.Slug))
		if !ok || got.Slug != p.Slug {
			t.Errorf("LookupPreset(%q) = (%+v, %v)", strings.ToUpper(p.Slug), got, ok)
		}
		if len(p.HexSlice()) != 16 {
			t.Errorf("preset %q HexSlice len = %d, want 16", p.Slug, len(p.HexSlice()))
		}
	}
	if !slices.IsSorted(slugs) {
		t.Errorf("builtinPresets not sorted by slug: %v", slugs)
	}
}

func TestParseYAML(t *testing.T) {
	t.Run("spec 0.11 format", func(t *testing.T) {
		p, err := ParseYAML([]byte(sampleYAMLv011()), "test.yaml")
		if err != nil {
			t.Fatalf("ParseYAML() error = %v", err)
		}
		if p.Name != "Custom Dark" || p.Author != "Alice" || !p.IsDark() {
			t.Fatalf("unexpected metadata: %+v", p)
		}
		if got := p.Hex(0x0D); got != "#61afef" {
			t.Fatalf("base0D = %q, want #61afef", got)
		}
		if got, ok := p.SlotHex("base0a"); !ok || got != "#e5c07b" {
			t.Fatalf("SlotHex(base0a) = (%q, %v), want (#e5c07b, true)", got, ok)
		}
	})

	t.Run("legacy flat format with bare and numeric hex and inferred light variant", func(t *testing.T) {
		raw := `scheme: "Legacy Light"
author: "Tester"
base00: fafafa
base01: f0f0f1
base02: e5e5e6
base03: 181818
base04: 696c77
base05: 383a42
base06: 202227
base07: 090a0b
base08: ca1243
base09: d75f00
base0A: c18401
base0B: 50a14f
base0C: 0184bc
base0D: 4078f2
base0E: a626a4
base0F: 986801
`
		p, err := ParseYAML([]byte(raw), "legacy.yaml")
		if err != nil {
			t.Fatalf("ParseYAML() error = %v", err)
		}
		if p.Name != "Legacy Light" {
			t.Errorf("Name = %q, want Legacy Light", p.Name)
		}
		if p.IsDark() || p.EffectiveVariant() != "light" {
			t.Errorf("expected inferred light variant, got dark=%v variant=%q", p.IsDark(), p.Variant)
		}
		if got := p.Hex(0x03); got != "#181818" {
			t.Errorf("numeric unquoted hex base03 = %q, want #181818", got)
		}
	})

	t.Run("base24 yaml accepted using base00-base0F", func(t *testing.T) {
		raw := strings.Replace(sampleYAMLv011(), `system: "base16"`, `system: "base24"`, 1) +
			"  base10: \"#000000\"\n  base17: \"#ffffff\"\n"
		p, err := ParseYAML([]byte(raw), "base24.yaml")
		if err != nil {
			t.Fatalf("ParseYAML(base24) error = %v", err)
		}
		if p.Hex(0x00) != "#101112" {
			t.Fatalf("base00 = %q, want #101112", p.Hex(0x00))
		}
	})

	t.Run("invalid documents rejected", func(t *testing.T) {
		cases := []struct {
			name    string
			content string
			wantErr string
		}{
			{name: "empty", content: "", wantErr: "empty YAML"},
			{name: "non-mapping", content: "- a\n- b\n", wantErr: "YAML mapping"},
			{name: "unsupported system", content: strings.Replace(sampleYAMLv011(), "base16", "base8", 1), wantErr: "unsupported theme system"},
			{name: "unsupported variant", content: strings.Replace(sampleYAMLv011(), "dark", "dim", 1), wantErr: "unsupported variant"},
			{name: "missing slot", content: strings.Replace(sampleYAMLv011(), "  base0F: \"#be5046\"\n", "", 1), wantErr: "missing required colors: base0F"},
			{name: "bad hex", content: strings.Replace(sampleYAMLv011(), "#61afef", "not-hex", 1), wantErr: "base0D"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				if _, err := ParseYAML([]byte(tc.content), "bad.yaml"); err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("ParseYAML() error = %v, want substring %q", err, tc.wantErr)
				}
			})
		}
	})
}

func TestLoadFileAndDiscovery(t *testing.T) {
	dir := t.TempDir()
	yamlPath := filepath.Join(dir, "nord.yaml")
	if err := os.WriteFile(yamlPath, []byte(sampleYAMLv011()), 0o600); err != nil {
		t.Fatal(err)
	}
	tomlPath := filepath.Join(dir, "my-toml.toml")
	tomlContent := `name = "My TOML Theme"
variant = "dark"
[palette]
base00 = "#010203"
base01 = "#111213"
base02 = "#212223"
base03 = "#313233"
base04 = "#717273"
base05 = "#d1d2d3"
base06 = "#e1e2e3"
base07 = "#f1f2f3"
base08 = "#ff0000"
base09 = "#ff8800"
base0A = "#ffff00"
base0B = "#00ff00"
base0C = "#00ffff"
base0D = "#0088ff"
base0E = "#ff00ff"
base0F = "#884400"
`
	if err := os.WriteFile(tomlPath, []byte(tomlContent), 0o600); err != nil {
		t.Fatal(err)
	}

	discovered := DiscoverInDirs([]string{dir})
	if len(discovered) != 2 {
		t.Fatalf("DiscoverInDirs() count = %d, want 2: %+v", len(discovered), discovered)
	}

	foundPath, ok := FindInDirs([]string{dir}, "NORD")
	if !ok || foundPath != yamlPath {
		t.Fatalf("FindInDirs(NORD) = (%q, %v), want (%q, true)", foundPath, ok, yamlPath)
	}

	tomlPalette, err := LoadFile(tomlPath)
	if err != nil {
		t.Fatalf("LoadFile(toml) error = %v", err)
	}
	if tomlPalette.Name != "My TOML Theme" || tomlPalette.Hex(0x0D) != "#0088ff" {
		t.Fatalf("unexpected TOML palette: %+v", tomlPalette)
	}

	if _, err := LoadFile(dir); err == nil || !strings.Contains(err.Error(), "regular file") {
		t.Fatalf("LoadFile(dir) error = %v, want regular file error", err)
	}

	// Symlink to a regular theme file outside the directory works (e.g. Nix store symlinks).
	externalDir := t.TempDir()
	targetYAML := filepath.Join(externalDir, "store-theme.yaml")
	if err := os.WriteFile(targetYAML, []byte(sampleYAMLv011()), 0o600); err != nil {
		t.Fatal(err)
	}
	symlinkPath := filepath.Join(dir, "linked.yaml")
	if err := os.Symlink(targetYAML, symlinkPath); err != nil {
		t.Fatal(err)
	}
	if linked, err := LoadFile(symlinkPath); err != nil || linked.Slug != "linked" {
		t.Fatalf("LoadFile(symlink) = (%+v, %v), want slug linked", linked, err)
	}

	// Oversized file exceeding 1 MiB is rejected during read.
	hugePath := filepath.Join(externalDir, "huge.yaml")
	if err := os.WriteFile(hugePath, make([]byte, maxThemeFileBytes+16), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadFile(hugePath); err == nil || !strings.Contains(err.Error(), "exceeds") {
		t.Fatalf("LoadFile(huge) error = %v, want exceeds error", err)
	}
}

func TestDiscoveryAndSelectionAgreeOnPrecedenceAndMasking(t *testing.T) {
	dir := t.TempDir()
	tomlContent := `name = "From TOML"
variant = "dark"
[palette]
base00 = "#010203"
base01 = "#111213"
base02 = "#212223"
base03 = "#313233"
base04 = "#717273"
base05 = "#d1d2d3"
base06 = "#e1e2e3"
base07 = "#f1f2f3"
base08 = "#ff0000"
base09 = "#ff8800"
base0A = "#ffff00"
base0B = "#00ff00"
base0C = "#00ffff"
base0D = "#0088ff"
base0E = "#ff00ff"
base0F = "#884400"
`
	// Valid foo.toml + valid foo.yaml: both FindInDirs and DiscoverInDirs pick foo.yaml.
	fooTOML := filepath.Join(dir, "foo.toml")
	fooYAML := filepath.Join(dir, "foo.yaml")
	if err := os.WriteFile(fooTOML, []byte(tomlContent), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fooYAML, []byte(sampleYAMLv011()), 0o600); err != nil {
		t.Fatal(err)
	}
	// Invalid bar.yaml + valid bar.toml: bar.yaml masks bar.toml in both paths.
	barTOML := filepath.Join(dir, "bar.toml")
	barYAML := filepath.Join(dir, "bar.yaml")
	if err := os.WriteFile(barTOML, []byte(tomlContent), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(barYAML, []byte("not: valid: base16"), 0o600); err != nil {
		t.Fatal(err)
	}

	foundFoo, ok := FindInDirs([]string{dir}, "foo")
	if !ok || foundFoo != fooYAML {
		t.Fatalf("FindInDirs(foo) = (%q, %v), want %q", foundFoo, ok, fooYAML)
	}
	foundBar, ok := FindInDirs([]string{dir}, "bar")
	if !ok || foundBar != barYAML {
		t.Fatalf("FindInDirs(bar) = (%q, %v), want %q", foundBar, ok, barYAML)
	}

	discovered := DiscoverInDirs([]string{dir})
	if len(discovered) != 1 || discovered[0].Path != fooYAML || discovered[0].Palette.Name != "Custom Dark" {
		t.Fatalf("DiscoverInDirs() = %+v, want only %q (Custom Dark)", discovered, fooYAML)
	}
	shadowed := ShadowedSlugsInDirs([]string{dir})
	_, hasFoo := shadowed["foo"]
	_, hasBar := shadowed["bar"]
	if !hasFoo || !hasBar {
		t.Fatalf("ShadowedSlugsInDirs() = %v, want foo and bar", shadowed)
	}
}

func TestSolarizedChipAndBadgeContrast(t *testing.T) {
	for _, slug := range []string{"solarized-dark", "solarized-light"} {
		p, ok := LookupPreset(slug)
		if !ok {
			t.Fatalf("missing preset %s", slug)
		}
		chipFG := BestContrastColor(p.Colors[0x02], p.Colors[0x00], p.Colors[0x05], p.Colors[0x07])
		if ratio := ContrastRatio(chipFG, p.Colors[0x02]); ratio < 4.5 {
			t.Errorf("%s chip contrast = %.2f, want >= 4.5", slug, ratio)
		}
		darkText, lightText := BadgeContrastColors(&p)
		for _, slot := range []int{0x08, 0x0A, 0x0B, 0x0D, 0x0E} {
			badgeFG := BestContrastColor(p.Colors[slot], darkText, lightText)
			if ratio := ContrastRatio(badgeFG, p.Colors[slot]); ratio < 4.5 {
				t.Errorf("%s badge base0%X contrast = %.2f, want >= 4.5", slug, slot, ratio)
			}
		}
		pal := TemplatePalette(&p)
		rendered := template.Render(template.TextStyled("tag").Labelled([]string{"chip"}), pal, template.RenderOptions{Color: true})
		if !strings.Contains(rendered, "\x1b[") {
			t.Errorf("%s chip did not emit color escapes: %q", slug, rendered)
		}
	}

	solDark, _ := LookupPreset("solarized-dark")
	darkText, lightText := BadgeContrastColors(&solDark)
	bestBlue := BestContrastColor(solDark.Colors[0x0D], darkText, lightText)
	if bestBlue != solDark.Colors[0x00] && ContrastRatio(bestBlue, solDark.Colors[0x0D]) <= ContrastRatio(color.RGBA{R: 0xff, G: 0xff, B: 0xff, A: 0xff}, solDark.Colors[0x0D]) {
		t.Fatalf("solarized-dark blue accent contrast picked %v (ratio %.2f), want better than white", bestBlue, ContrastRatio(bestBlue, solDark.Colors[0x0D]))
	}
}
