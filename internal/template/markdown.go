package template

import (
	"strconv"
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	extast "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/text"
)

var mdParser = goldmark.New(goldmark.WithExtensions(extension.GFM))

// RenderMarkdownInline renders inline Markdown (code, bold, italic, strikethrough) into Styled spans.
func RenderMarkdownInline(input string) Styled {
	if input == "" {
		return Styled{}
	}
	src := []byte(input)
	doc := mdParser.Parser().Parse(text.NewReader(src))
	var out Styled
	for child := doc.FirstChild(); child != nil; child = child.NextSibling() {
		if child != doc.FirstChild() {
			out = out.AppendString(" ")
		}
		renderInlineNode(&out, child, src, nil, true)
	}
	return out
}

// RenderMarkdown renders block and inline Markdown into Styled spans labelled with `md *`.
func RenderMarkdown(input string) Styled {
	if input == "" {
		return Styled{}
	}
	src := []byte(input)
	doc := mdParser.Parser().Parse(text.NewReader(src))
	var out Styled
	renderBlockChildren(&out, doc, src, "")
	return out
}

func renderBlockChildren(out *Styled, parent ast.Node, src []byte, prefix string) {
	first := true
	for child := parent.FirstChild(); child != nil; child = child.NextSibling() {
		if !first {
			*out = out.AppendString("\n")
		}
		first = false
		renderBlockNode(out, child, src, prefix)
	}
}

func renderBlockNode(out *Styled, node ast.Node, src []byte, prefix string) {
	switch n := node.(type) {
	case *ast.Heading:
		var inner Styled
		renderInlineNode(&inner, n, src, nil, false)
		*out = out.AppendString(prefix).Append(inner.Labelled([]string{"md", "heading"})).AppendString("\n")
	case *ast.Paragraph:
		var inner Styled
		renderInlineNode(&inner, n, src, nil, false)
		*out = out.Append(Indent(TextStyled(prefix), inner)).AppendString("\n")
	case *ast.TextBlock:
		var inner Styled
		renderInlineNode(&inner, n, src, nil, false)
		*out = out.Append(Indent(TextStyled(prefix), inner)).AppendString("\n")
	case *ast.FencedCodeBlock:
		renderCodeBlock(out, n.Lines(), src, prefix)
	case *ast.CodeBlock:
		renderCodeBlock(out, n.Lines(), src, prefix)
	case *ast.Blockquote:
		quotePrefix := prefix + "> "
		var inner Styled
		renderBlockChildren(&inner, n, src, quotePrefix)
		*out = out.Append(inner.Labelled([]string{"md", "quote"}))
	case *ast.List:
		renderListNode(out, n, src, prefix)
	case *ast.ThematicBreak:
		*out = out.AppendString(prefix).Append(TextStyled("---").Labelled([]string{"punct"})).AppendString("\n")
	case *ast.HTMLBlock:
		var b strings.Builder
		lines := n.Lines()
		for i := range lines.Len() {
			seg := lines.At(i)
			b.Write(seg.Value(src))
		}
		*out = out.Append(Indent(TextStyled(prefix), TextStyled(b.String()).Labelled([]string{"md", "html"})))
	default:
		var inner Styled
		renderInlineNode(&inner, node, src, nil, false)
		if !inner.IsEmpty() {
			*out = out.Append(Indent(TextStyled(prefix), inner)).AppendString("\n")
		}
	}
}

func renderCodeBlock(out *Styled, lines *text.Segments, src []byte, prefix string) {
	var b strings.Builder
	for i := range lines.Len() {
		seg := lines.At(i)
		b.WriteString(prefix)
		b.WriteString("  ")
		b.Write(seg.Value(src))
	}
	code := b.String()
	if code != "" && !strings.HasSuffix(code, "\n") {
		code += "\n"
	}
	*out = out.Append(TextStyled(code).Labelled([]string{"md", "codeblock"}))
}

func renderListNode(out *Styled, list *ast.List, src []byte, prefix string) {
	idx := list.Start
	if idx <= 0 {
		idx = 1
	}
	for item := list.FirstChild(); item != nil; item = item.NextSibling() {
		bullet := "- "
		if list.IsOrdered() {
			bullet = strconv.Itoa(idx) + ". "
			idx++
		}
		var itemOut Styled
		renderBlockChildren(&itemOut, item, src, "")
		trimmed := strings.TrimSuffix(itemOut.Plain(), "\n")
		if trimmed == "" {
			continue
		}
		*out = out.AppendString(prefix).Append(TextStyled(bullet).Labelled([]string{"punct"}))
		lines := strings.Split(trimmed, "\n")
		*out = out.AppendString(lines[0] + "\n")
		contIndent := prefix + strings.Repeat(" ", len(bullet))
		for _, line := range lines[1:] {
			*out = out.AppendString(contIndent + line + "\n")
		}
	}
}

func renderInlineNode(out *Styled, node ast.Node, src []byte, labels []string, inlineOnly bool) {
	for child := node.FirstChild(); child != nil; child = child.NextSibling() {
		renderInlineChild(out, child, src, labels, inlineOnly)
	}
}

func renderInlineChild(out *Styled, child ast.Node, src []byte, labels []string, inlineOnly bool) {
	switch n := child.(type) {
	case *ast.Text:
		renderInlineText(out, n, src, labels, inlineOnly)
	case *ast.String:
		*out = out.Append(TextStyled(string(n.Value)).Labelled(labels))
	case *ast.CodeSpan:
		*out = out.Append(TextStyled(extractNodeText(n, src)).Labelled(appendLabels(labels, "md", "code")))
	case *ast.Emphasis:
		tag := "emph"
		if n.Level >= 2 {
			tag = "strong"
		}
		renderInlineNode(out, n, src, appendLabels(labels, "md", tag), inlineOnly)
	case *extast.Strikethrough:
		renderInlineNode(out, n, src, appendLabels(labels, "md", "strike"), inlineOnly)
	case *ast.Link:
		renderInlineLink(out, n, src, labels, inlineOnly)
	case *ast.AutoLink:
		url := string(n.URL(src))
		*out = out.Append(TextStyled(url).Labelled(appendLabels(labels, "md", "link")).WithLink(url))
	case *ast.Image:
		alt := extractNodeText(n, src)
		if alt == "" {
			alt = string(n.Destination)
		}
		*out = out.Append(TextStyled("[image: " + alt + "]").Labelled(appendLabels(labels, "md", "image")))
	case *extast.TaskCheckBox:
		renderInlineTask(out, n)
	case *ast.RawHTML:
		renderInlineRawHTML(out, n, src, labels)
	default:
		renderInlineNode(out, child, src, labels, inlineOnly)
	}
}

func renderInlineText(out *Styled, n *ast.Text, src []byte, labels []string, inlineOnly bool) {
	if seg := string(n.Segment.Value(src)); seg != "" {
		*out = out.Append(TextStyled(seg).Labelled(labels))
	}
	if n.HardLineBreak() || (!inlineOnly && n.SoftLineBreak()) {
		*out = out.AppendString("\n")
	} else if n.SoftLineBreak() {
		*out = out.AppendString(" ")
	}
}

func renderInlineLink(out *Styled, n *ast.Link, src []byte, labels []string, inlineOnly bool) {
	dest := string(n.Destination)
	var inner Styled
	renderInlineNode(&inner, n, src, appendLabels(labels, "md", "link"), inlineOnly)
	*out = out.Append(inner.WithLink(dest))
	if !inlineOnly && dest != "" && inner.Plain() != dest {
		*out = out.Append(TextStyled(" (" + dest + ")").Labelled([]string{"md", "url"}))
	}
}

func renderInlineTask(out *Styled, n *extast.TaskCheckBox) {
	if n.IsChecked {
		*out = out.Append(TextStyled("[x] ").Labelled([]string{"md", "task", "done"}))
		return
	}
	*out = out.Append(TextStyled("[ ] ").Labelled([]string{"punct"}))
}

func renderInlineRawHTML(out *Styled, n *ast.RawHTML, src []byte, labels []string) {
	var b strings.Builder
	for i := range n.Segments.Len() {
		seg := n.Segments.At(i)
		b.Write(seg.Value(src))
	}
	*out = out.Append(TextStyled(b.String()).Labelled(appendLabels(labels, "md", "html")))
}

func appendLabels(base []string, extra ...string) []string {
	out := make([]string, 0, len(base)+len(extra))
	out = append(out, base...)
	out = append(out, extra...)
	return out
}

func extractNodeText(node ast.Node, src []byte) string {
	var b strings.Builder
	for child := node.FirstChild(); child != nil; child = child.NextSibling() {
		if t, ok := child.(*ast.Text); ok {
			b.Write(t.Segment.Value(src))
			continue
		}
		b.WriteString(extractNodeText(child, src))
	}
	return b.String()
}
