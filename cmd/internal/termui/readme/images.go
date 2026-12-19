// Package readme adds inline repository images to rendered Markdown.
package readme

import (
	"bytes"
	"encoding/base64"
	"image"
	"io/fs"
	"net/url"
	"path"
	"strconv"
	"strings"
	"unicode"

	"charm.land/glamour/v2"
	glamouransi "charm.land/glamour/v2/ansi"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/ansi/kitty"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/text"
)

const (
	maxPixels  = 8_000_000
	maxColumns = 96
	maxRows    = 24
)

type preview struct {
	commands []string
	grid     string
}

// Images holds the graphics for a single document.
type Images map[string]preview

func imagePath(block ast.Node) string {
	p, ok := block.(*ast.Paragraph)
	if !ok || p.ChildCount() != 1 {
		return ""
	}
	node := p.FirstChild()
	if link, linked := node.(*ast.Link); linked && link.ChildCount() == 1 {
		node = link.FirstChild()
	}
	img, ok := node.(*ast.Image)
	if !ok {
		return ""
	}
	u, err := url.Parse(string(img.Destination))
	if err != nil || u.IsAbs() || u.Host != "" || u.User != nil {
		return ""
	}
	name := strings.TrimPrefix(u.Path, "./")
	if !fs.ValidPath(name) || strings.ContainsAny(name, "\\:") || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return ""
	}
	switch strings.ToLower(path.Ext(name)) {
	case ".png", ".jpg", ".jpeg", ".gif":
		return name
	}
	return ""
}

// Prepare preserves the complete Markdown document (including reference links and alt
// text). Only the extra paragraphs we insert are replaced with Kitty grids.
func Prepare(body string, width int, animate bool, load func(string) ([]byte, error)) (string, Images) {
	if load == nil || width < 16 || !strings.Contains(body, "![") || strings.Contains(body, "TGIMG") {
		return body, nil
	}
	doc := goldmark.DefaultParser().Parse(text.NewReader([]byte(body)))
	var source strings.Builder
	images := make(Images)
	offset := 0
	attempts := 0
	for block := doc.FirstChild(); block != nil && attempts < 4; block = block.NextSibling() {
		name := imagePath(block)
		if name == "" {
			continue
		}
		attempts++
		data, err := load(name)
		if err != nil {
			continue
		}
		img := renderImage(data, width, animate)
		if len(img.commands) == 0 {
			continue
		}
		key := "TGIMG" + strconv.Itoa(attempts)
		images[key] = img
		end := block.Lines().At(block.Lines().Len() - 1).Stop
		source.WriteString(body[offset:end])
		source.WriteString("\n\n" + key + "\n\n")
		offset = end
	}
	if offset == 0 {
		return body, nil
	}
	source.WriteString(body[offset:])
	return source.String(), images
}

func renderImage(data []byte, width int, animate bool) preview {
	if len(data) > 4<<20 {
		return preview{}
	}
	_, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return preview{}
	}
	switch format {
	case "gif":
		return renderGIF(data, width, animate)
	case "png", "jpeg":
		return renderStill(data, format, width)
	}
	return preview{}
}

// Glamour's image mode can open local paths. Enable it only on a generated
// data URI, never on the repository's Markdown or HTML.
func renderStill(data []byte, format string, width int) preview {
	renderer, err := glamour.NewTermRenderer(
		glamour.WithStyles(glamouransi.StyleConfig{}),
		glamour.WithWordWrap(0),
		glamour.WithImageProtocol(glamouransi.ImageProtocolKittyPlaceholders),
		glamour.WithMaxImageSize(min(width-4, maxColumns), maxRows),
		glamour.WithMaxImagePixels(maxPixels),
	)
	if err != nil {
		return preview{}
	}
	grid, err := renderer.Render("![](data:image/" + format + ";base64," + base64.StdEncoding.EncodeToString(data) + ")")
	if err != nil || !strings.ContainsRune(grid, kitty.Placeholder) {
		return preview{}
	}
	return preview{commands: renderer.GraphicsCommands(), grid: strings.TrimSpace(grid)}
}

// Place returns the text and the Kitty commands that must precede it.
func (images Images) Place(rendered string) (string, []string) {
	if len(images) == 0 {
		return rendered, nil
	}
	var commands []string
	lines := strings.Split(rendered, "\n")
	for i, line := range lines {
		key := strings.TrimSpace(ansi.Strip(line))
		img, ok := images[key]
		if !ok {
			continue
		}
		delete(images, key)
		commands = append(commands, img.commands...)
		lines[i] = "  " + strings.ReplaceAll(img.grid, "\n", "\n  ")
	}
	return strings.Join(lines, "\n"), commands
}
