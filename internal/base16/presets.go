package base16

import (
	"embed"
	"io/fs"
	"path"
	"slices"
	"strings"
	"sync"
)

//go:embed schemes
var builtinSchemeFS embed.FS

var (
	builtinPresetsOnce sync.Once
	builtinPresetsList []Palette
)

func loadBuiltinPresets() []Palette {
	builtinPresetsOnce.Do(func() {
		loaded, err := readAllEmbeddedSchemes()
		if err != nil {
			panic("load built-in base16 schemes: " + err.Error())
		}
		builtinPresetsList = loaded
	})
	return builtinPresetsList
}

func readAllEmbeddedSchemes() ([]Palette, error) {
	var loaded []Palette
	err := fs.WalkDir(builtinSchemeFS, "schemes", func(entryPath string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() || !strings.EqualFold(path.Ext(entryPath), ".yaml") {
			return nil
		}
		palette, err := loadEmbeddedScheme(entryPath)
		if err != nil {
			return err
		}
		loaded = append(loaded, palette)
		return nil
	})
	if err != nil {
		return nil, err
	}
	slices.SortFunc(loaded, func(a, b Palette) int {
		return strings.Compare(a.Slug, b.Slug)
	})
	return loaded, nil
}

func loadEmbeddedScheme(entryPath string) (Palette, error) {
	data, err := builtinSchemeFS.ReadFile(entryPath)
	if err != nil {
		return Palette{}, err
	}
	palette, err := ParseYAML(data, entryPath)
	if err != nil {
		return Palette{}, err
	}
	stem := strings.TrimSuffix(path.Base(entryPath), path.Ext(entryPath))
	if palette.Slug == "" {
		palette.Slug = stem
	}
	if palette.Name == "" {
		palette.Name = stem
	}
	return *palette, nil
}

// LookupPreset finds a built-in Base16 preset by slug (case-insensitive).
func LookupPreset(name string) (Palette, bool) {
	target := strings.ToLower(strings.TrimSpace(name))
	for _, preset := range loadBuiltinPresets() {
		if preset.Slug == target {
			return preset, true
		}
	}
	return Palette{}, false
}

// BuiltinPresets returns a copy of all curated built-in Base16 presets sorted by slug.
func BuiltinPresets() []Palette {
	presets := loadBuiltinPresets()
	out := make([]Palette, len(presets))
	copy(out, presets)
	return out
}
