package template

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/charmbracelet/x/ansi"
)

// StyleSpec describes a color rule in [colors].
// Either Color (single foreground color string) or the table fields may be set.
type StyleSpec struct {
	FG            string
	BG            string
	Bold          *bool
	Dim           *bool
	Italic        *bool
	Underline     *bool
	Reverse       *bool
	Strikethrough *bool
}

type ansiColorKind int

const (
	colorNone ansiColorKind = iota
	colorDefault
	colorANSI
	colorANSI256
	colorRGB
)

type ansiColor struct {
	kind   ansiColorKind
	code   int // 0-7 standard, 8-15 bright, or 0-255 for colorANSI256
	rgbVal RGB
}

type resolvedStyle struct {
	fg            ansiColor
	bg            ansiColor
	bold          *bool
	dim           *bool
	italic        *bool
	underline     *bool
	reverse       *bool
	strikethrough *bool
}

func (r resolvedStyle) merged(other resolvedStyle) resolvedStyle {
	if other.fg.kind != colorNone {
		r.fg = other.fg
	}
	if other.bg.kind != colorNone {
		r.bg = other.bg
	}
	if other.bold != nil {
		r.bold = other.bold
	}
	if other.dim != nil {
		r.dim = other.dim
	}
	if other.italic != nil {
		r.italic = other.italic
	}
	if other.underline != nil {
		r.underline = other.underline
	}
	if other.reverse != nil {
		r.reverse = other.reverse
	}
	if other.strikethrough != nil {
		r.strikethrough = other.strikethrough
	}
	return r
}

func (r resolvedStyle) isEmpty() bool {
	return (r.fg.kind == colorNone || r.fg.kind == colorDefault) &&
		(r.bg.kind == colorNone || r.bg.kind == colorDefault) &&
		!boolTrue(r.bold) &&
		!boolTrue(r.dim) &&
		!boolTrue(r.italic) &&
		!boolTrue(r.underline) &&
		!boolTrue(r.reverse) &&
		!boolTrue(r.strikethrough)
}

func (r resolvedStyle) equal(other resolvedStyle) bool {
	return r.fg == other.fg &&
		r.bg == other.bg &&
		boolTrue(r.bold) == boolTrue(other.bold) &&
		boolTrue(r.dim) == boolTrue(other.dim) &&
		boolTrue(r.italic) == boolTrue(other.italic) &&
		boolTrue(r.underline) == boolTrue(other.underline) &&
		boolTrue(r.reverse) == boolTrue(other.reverse) &&
		boolTrue(r.strikethrough) == boolTrue(other.strikethrough)
}

func boolTrue(b *bool) bool { return b != nil && *b }

func (r resolvedStyle) sgrPrefix() string {
	if r.isEmpty() {
		return ""
	}
	var codes []string
	if boolTrue(r.bold) {
		codes = append(codes, "1")
	}
	if boolTrue(r.dim) {
		codes = append(codes, "2")
	}
	if boolTrue(r.italic) {
		codes = append(codes, "3")
	}
	if boolTrue(r.underline) {
		codes = append(codes, "4")
	}
	if boolTrue(r.reverse) {
		codes = append(codes, "7")
	}
	if boolTrue(r.strikethrough) {
		codes = append(codes, "9")
	}
	if s := colorSGR(r.fg, false); s != "" {
		codes = append(codes, s)
	}
	if s := colorSGR(r.bg, true); s != "" {
		codes = append(codes, s)
	}
	if len(codes) == 0 {
		return ""
	}
	return "\x1b[" + strings.Join(codes, ";") + "m"
}

func colorSGR(c ansiColor, bg bool) string {
	switch c.kind {
	case colorNone, colorDefault:
		return ""
	case colorANSI:
		base := 30
		if bg {
			base = 40
		}
		if c.code >= 8 {
			base += 60
			return strconv.Itoa(base + (c.code - 8))
		}
		return strconv.Itoa(base + c.code)
	case colorANSI256:
		lead := "38;5"
		if bg {
			lead = "48;5"
		}
		return fmt.Sprintf("%s;%d", lead, c.code)
	case colorRGB:
		lead := "38;2"
		if bg {
			lead = "48;2"
		}
		return fmt.Sprintf("%s;%d;%d;%d", lead, c.rgbVal.R, c.rgbVal.G, c.rgbVal.B)
	}
	return ""
}

type paletteRule struct {
	words []string
	style resolvedStyle
}

// Palette maps label sets to terminal styles.
type Palette struct {
	rules []paletteRule
}

// NewPalette returns an empty Palette.
func NewPalette() *Palette { return &Palette{} }

// DefaultPalette returns the built-in color palette matching tangled CLI 0.1.0.
func DefaultPalette() *Palette {
	p := NewPalette()
	tr := true
	rules := []struct {
		key  string
		spec StyleSpec
	}{
		{"punct", StyleSpec{Dim: &tr}},
		{"heading", StyleSpec{Bold: &tr}},
		{"error heading", StyleSpec{FG: "red"}},
		{"warning heading", StyleSpec{FG: "yellow"}},
		{"hint heading", StyleSpec{FG: "cyan"}},
		{"chip", StyleSpec{FG: "black", BG: "bright white"}},
		{"id", StyleSpec{FG: "cyan"}},
		{"state open", StyleSpec{FG: "green"}},
		{"state closed", StyleSpec{FG: "red"}},
		{"state completed", StyleSpec{FG: "magenta"}},
		{"state merged", StyleSpec{FG: "magenta"}},
		{"prefix", StyleSpec{FG: "blue", Bold: &tr}},
		{"rest", StyleSpec{FG: "bright black"}},
		{"status success", StyleSpec{FG: "green"}},
		{"status failed", StyleSpec{FG: "red"}},
		{"status timeout", StyleSpec{FG: "red"}},
		{"status running", StyleSpec{FG: "yellow"}},
		{"status blocked", StyleSpec{FG: "magenta"}},
		{"status pending", StyleSpec{Dim: &tr}},
		{"status cancelled", StyleSpec{Dim: &tr}},
		{"md emph", StyleSpec{Italic: &tr}},
		{"md strong", StyleSpec{Bold: &tr}},
		{"md strike", StyleSpec{Strikethrough: &tr}},
		{"md code", StyleSpec{FG: "yellow"}},
		{"md codeblock", StyleSpec{BG: "bright black"}},
		{"md link", StyleSpec{FG: "blue", Underline: &tr}},
		{"md url", StyleSpec{Dim: &tr}},
		{"md image", StyleSpec{FG: "magenta"}},
		{"md quote", StyleSpec{Italic: &tr}},
		{"md task done", StyleSpec{FG: "green"}},
		{"md footnote", StyleSpec{FG: "cyan"}},
		{"md html", StyleSpec{Dim: &tr}},
		{"diff header", StyleSpec{Bold: &tr}},
		{"diff hunk", StyleSpec{FG: "cyan"}},
		{"diff added", StyleSpec{FG: "green"}},
		{"diff removed", StyleSpec{FG: "red"}},
	}
	for _, r := range rules {
		_ = p.AddRule(r.key, r.spec)
	}
	return p
}

// AddRule validates and inserts or replaces a color rule for space-separated labels.
func (p *Palette) AddRule(labels string, spec StyleSpec) error {
	var fg, bg ansiColor
	var err error
	if spec.FG != "" {
		fg, err = parseColor(spec.FG)
		if err != nil {
			return err
		}
	}
	if spec.BG != "" {
		bg, err = parseColor(spec.BG)
		if err != nil {
			return err
		}
	}
	words := strings.Fields(labels)
	rule := paletteRule{
		words: words,
		style: resolvedStyle{
			fg:            fg,
			bg:            bg,
			bold:          spec.Bold,
			dim:           spec.Dim,
			italic:        spec.Italic,
			underline:     spec.Underline,
			reverse:       spec.Reverse,
			strikethrough: spec.Strikethrough,
		},
	}
	p.rules = slices.DeleteFunc(p.rules, func(existing paletteRule) bool {
		return slices.Equal(existing.words, words)
	})
	p.rules = append(p.rules, rule)
	slices.SortStableFunc(p.rules, func(a, b paletteRule) int {
		return len(a.words) - len(b.words)
	})
	return nil
}

func (p *Palette) resolve(labels []string, fg, bg *RGB) resolvedStyle {
	var out resolvedStyle
	if p != nil {
		for _, rule := range p.rules {
			if allLabelsMatch(rule.words, labels) {
				out = out.merged(rule.style)
			}
		}
	}
	return out.withColors(fg, bg)
}

func (r resolvedStyle) withColors(fg, bg *RGB) resolvedStyle {
	if bg != nil {
		r.bg = ansiColor{kind: colorRGB, rgbVal: *bg}
		if fg == nil {
			r.fg = ansiColor{kind: colorRGB, rgbVal: contrastRGB(*bg)}
		}
	}
	if fg != nil {
		r.fg = ansiColor{kind: colorRGB, rgbVal: *fg}
	}
	return r
}

func allLabelsMatch(required, present []string) bool {
	for _, w := range required {
		if !slices.Contains(present, w) {
			return false
		}
	}
	return true
}

// ParseHexColor parses a #RRGGBB or #RGB hex color string.
func ParseHexColor(text string) (RGB, bool) {
	s := strings.TrimPrefix(strings.TrimSpace(text), "#")
	if len(s) == 3 {
		s = string([]byte{s[0], s[0], s[1], s[1], s[2], s[2]})
	}
	if len(s) != 6 {
		return RGB{}, false
	}
	v, err := strconv.ParseUint(s, 16, 32)
	if err != nil {
		return RGB{}, false
	}
	return RGB{
		R: uint8((v >> 16) & 0xff),
		G: uint8((v >> 8) & 0xff),
		B: uint8(v & 0xff),
	}, true
}

func parseColor(text string) (ansiColor, error) {
	norm := strings.ToLower(strings.TrimSpace(text))
	if norm == "" {
		return ansiColor{}, nil
	}
	if norm == "default" {
		return ansiColor{kind: colorDefault}, nil
	}
	if strings.HasPrefix(norm, "#") {
		rgb, ok := ParseHexColor(norm)
		if !ok {
			return ansiColor{}, fmt.Errorf("%q is not a valid color", text)
		}
		return ansiColor{kind: colorRGB, rgbVal: rgb}, nil
	}
	if num, ok := strings.CutPrefix(norm, "ansi-color-"); ok {
		index, err := strconv.Atoi(num)
		if err != nil || index < 0 || index > 255 {
			return ansiColor{}, fmt.Errorf("%q is not a valid color", text)
		}
		return ansiColor{kind: colorANSI256, code: index}, nil
	}
	norm = strings.Join(strings.Fields(norm), " ")
	bright := false
	if after, ok := strings.CutPrefix(norm, "bright "); ok {
		bright = true
		norm = strings.TrimSpace(after)
	} else if after, ok := strings.CutPrefix(norm, "bright-"); ok {
		bright = true
		norm = strings.TrimSpace(after)
	}
	base, ok := ansiColorCode(norm)
	if !ok {
		return ansiColor{}, fmt.Errorf("%q is not a valid color", text)
	}
	if bright {
		base += 8
	}
	return ansiColor{kind: colorANSI, code: base}, nil
}

func ansiColorCode(name string) (int, bool) {
	switch name {
	case "black":
		return 0, true
	case "red":
		return 1, true
	case "green":
		return 2, true
	case "yellow":
		return 3, true
	case "blue":
		return 4, true
	case "magenta":
		return 5, true
	case "cyan":
		return 6, true
	case "white":
		return 7, true
	default:
		return 0, false
	}
}

func contrastRGB(bg RGB) RGB {
	// W3C relative luminance approximation for terminal readability.
	lum := 0.299*float64(bg.R) + 0.587*float64(bg.G) + 0.114*float64(bg.B)
	if lum > 150 {
		return RGB{R: 0, G: 0, B: 0}
	}
	return RGB{R: 255, G: 255, B: 255}
}

// RenderOptions controls ANSI color, OSC 8 links, width truncation, and column spacing.
type RenderOptions struct {
	Color bool
	Links bool
	Width int
	Gap   int
}

const minColumnWidth = 8

// Render turns a Styled document into its final string output.
func Render(doc Styled, palette *Palette, opts RenderOptions) string {
	if opts.Gap <= 0 {
		opts.Gap = 2
	}
	var out strings.Builder
	var table [][]Styled
	for _, piece := range doc.Pieces {
		if piece.IsRow {
			table = append(table, piece.Cells)
			continue
		}
		if piece.Span.Text == "" {
			continue
		}
		flushTable(&out, &table, palette, opts)
		writeSpan(&out, piece.Span, palette, opts)
	}
	flushTable(&out, &table, palette, opts)
	return out.String()
}

func sanitizeSpanText(text string) string {
	stripped := ansi.Strip(text)
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return -1
		}
		return r
	}, stripped)
}

func writeSpan(out *strings.Builder, span Span, palette *Palette, opts RenderOptions) {
	safeText := sanitizeSpanText(span.Text)
	if safeText == "" {
		return
	}
	link := ""
	if opts.Links && isLinkable(span.Link) {
		link = span.Link
	}
	if !opts.Color && link == "" {
		out.WriteString(safeText)
		return
	}
	var sgr string
	if opts.Color {
		sgr = palette.resolve(span.Labels, span.FG, span.BG).sgrPrefix()
	}
	lines := strings.Split(safeText, "\n")
	for i, line := range lines {
		if i > 0 {
			out.WriteByte('\n')
		}
		if line == "" {
			continue
		}
		if link != "" {
			out.WriteString("\x1b]8;;")
			out.WriteString(link)
			out.WriteString("\x1b\\")
		}
		if sgr != "" {
			out.WriteString(sgr)
			out.WriteString(line)
			out.WriteString("\x1b[0m")
		} else {
			out.WriteString(line)
		}
		if link != "" {
			out.WriteString("\x1b]8;;\x1b\\")
		}
	}
}

func isLinkable(url string) bool {
	if !strings.HasPrefix(url, "https://") && !strings.HasPrefix(url, "http://") {
		return false
	}
	return !strings.ContainsFunc(url, unicode.IsControl)
}

func writeStyled(out *strings.Builder, s Styled, palette *Palette, opts RenderOptions) {
	spans := s.Flattened()
	if len(spans) == 0 {
		return
	}
	var merged []Span
	for _, sp := range spans {
		if len(merged) > 0 {
			last := &merged[len(merged)-1]
			if last.Link == sp.Link &&
				palette.resolve(last.Labels, last.FG, last.BG).equal(palette.resolve(sp.Labels, sp.FG, sp.BG)) {
				last.Text += sp.Text
				continue
			}
		}
		merged = append(merged, sp)
	}
	for _, sp := range merged {
		writeSpan(out, sp, palette, opts)
	}
}

func flushTable(out *strings.Builder, table *[][]Styled, palette *Palette, opts RenderOptions) {
	rows := *table
	if len(rows) == 0 {
		return
	}
	*table = nil

	cols := 0
	for _, row := range rows {
		cols = max(cols, len(row))
	}
	widths := make([]int, cols)
	for _, row := range rows {
		for i, cell := range row {
			widths[i] = max(widths[i], cell.Width())
		}
	}
	if opts.Width > 0 && cols > 1 {
		shrinkWidths(widths, opts.Width, opts.Gap)
	}
	ellipsis := TextStyled("…")
	for _, row := range rows {
		lastNonEmpty := lastNonEmptyCell(row)
		for i := 0; i <= lastNonEmpty && i < len(row); i++ {
			cell := row[i]
			shown := cell
			if cell.Width() > widths[i] {
				shown = cell.TruncateEnd(widths[i], ellipsis)
			}
			writeStyled(out, shown, palette, opts)
			if i < lastNonEmpty {
				pad := max(widths[i]-shown.Width(), 0) + opts.Gap
				out.WriteString(strings.Repeat(" ", pad))
			}
		}
		out.WriteByte('\n')
	}
}

func lastNonEmptyCell(row []Styled) int {
	for i, cell := range slices.Backward(row) {
		if !cell.IsEmpty() {
			return i
		}
	}
	return 0
}

func shrinkWidths(widths []int, limit, gap int) {
	total := func() int {
		sum := 0
		for _, w := range widths {
			sum += w
		}
		if len(widths) > 1 {
			sum += gap * (len(widths) - 1)
		}
		return sum
	}
	for total() > limit {
		widest := -1
		widestVal := 0
		for i := 1; i < len(widths); i++ {
			if widths[i] > widestVal {
				widest = i
				widestVal = widths[i]
			}
		}
		if widest < 0 || widestVal <= minColumnWidth {
			return
		}
		widths[widest]--
	}
}
