package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
)

const (
	titledDraftSentinel = "<!-- tg: everything below this line is ignored -->"
	titledDraftTemplate = "\n\n" + titledDraftSentinel + "\n" +
		"<!-- Enter a title above, followed by a blank line and an optional body. -->\n"
	issueDraftTemplate = "\n\n" + titledDraftSentinel + "\n" +
		"<!-- Enter a title above, followed by a blank line and an optional body. -->\n"
)

var errTitledDraftCanceled = errors.New("title and body creation canceled")

type titledDraft struct {
	Title string
	Body  string
	Path  string
}

func editTitledDraft(ctx context.Context, kind, pattern, template string, input io.Reader, output, errorOutput io.Writer) (titledDraft, error) {
	spec, _, err := resolveEditorSetting(configRawValue{}, flagSettings{})
	if err != nil {
		return titledDraft{}, fmt.Errorf("open %s editor: %w", kind, err)
	}
	return editTitledDraftWithSentinel(ctx, spec, kind, pattern, template, titledDraftSentinel, input, output, errorOutput)
}

func editTitledDraftWithEditor(ctx context.Context, spec programSpec, kind, pattern, template string, input io.Reader, output, errorOutput io.Writer) (titledDraft, error) {
	return editTitledDraftWithSentinel(ctx, spec, kind, pattern, template, titledDraftSentinel, input, output, errorOutput)
}

func editTitledDraftWithSentinel(ctx context.Context, spec programSpec, kind, pattern, template, sentinel string, input io.Reader, output, errorOutput io.Writer) (titledDraft, error) {
	edited, err := editDraftWithEditor(ctx, spec, kind, pattern, template, input, output, errorOutput)
	if err != nil {
		return titledDraft{}, err
	}
	title, body, err := parseTitledDraftWithSentinel(edited.Contents, sentinel)
	if errors.Is(err, errTitledDraftCanceled) {
		removeDraft(edited.Path, kind, errorOutput)
		return titledDraft{}, err
	}
	if err != nil {
		return titledDraft{}, fmt.Errorf("parse %s draft: %w; draft saved to %s", kind, err, edited.Path)
	}
	return titledDraft{Title: title, Body: body, Path: edited.Path}, nil
}

func editIssueDraft(ctx context.Context, input io.Reader, output, errorOutput io.Writer) (titledDraft, error) {
	return editTitledDraft(ctx, "issue", "tg-issue-*.md", issueDraftTemplate, input, output, errorOutput)
}

func editIssueDraftWithEditor(ctx context.Context, spec programSpec, input io.Reader, output, errorOutput io.Writer) (titledDraft, error) {
	return editTitledDraftWithEditor(ctx, spec, "issue", "tg-issue-*.md", issueDraftTemplate, input, output, errorOutput)
}

func existingTitledDraftTemplate(title, body string) (template, sentinel string) {
	sentinel = uniqueTitledDraftSentinel(title, body)
	var out strings.Builder
	out.WriteString(strings.TrimSpace(title))
	out.WriteString("\n\n")
	if body != "" {
		out.WriteString(body)
		if !strings.HasSuffix(body, "\n") {
			out.WriteByte('\n')
		}
		out.WriteByte('\n')
	}
	out.WriteString(sentinel)
	out.WriteString("\n<!-- Edit the title above, leave the second line blank, and edit the body below. -->\n")
	return out.String(), sentinel
}

func uniqueTitledDraftSentinel(title, body string) string {
	combined := strings.ReplaceAll(title+"\n"+body, "\r\n", "\n")
	candidate := titledDraftSentinel
	for n := 2; containsLine(combined, candidate); n++ {
		candidate = fmt.Sprintf("<!-- tg: everything below this line is ignored (%d) -->", n)
	}
	return candidate
}

func containsLine(text, target string) bool {
	for line := range strings.SplitSeq(text, "\n") {
		if line == target {
			return true
		}
	}
	return false
}

func parseTitledDraft(document string) (string, string, error) {
	return parseTitledDraftWithSentinel(document, titledDraftSentinel)
}

func parseTitledDraftWithSentinel(document, sentinel string) (string, string, error) {
	document = strings.ReplaceAll(document, "\r\n", "\n")
	lines := strings.Split(document, "\n")
	for index, line := range lines {
		if line == sentinel {
			lines = lines[:index]
			break
		}
	}
	document = strings.Join(lines, "\n")
	if strings.TrimSpace(document) == "" {
		return "", "", errTitledDraftCanceled
	}

	titleLine, remainder, found := strings.Cut(document, "\n")
	if !found {
		return "", "", errors.New("title must be followed by an empty line")
	}
	blankLine, body, found := strings.Cut(remainder, "\n")
	if !found {
		blankLine = remainder
		body = ""
	}
	if blankLine != "" {
		return "", "", errors.New("second line must be empty")
	}
	title := strings.TrimSpace(titleLine)
	if title == "" {
		return "", "", errors.New("title must not be empty")
	}
	return title, strings.Trim(body, "\n"), nil
}

func removeTitledDraft(path, kind string, errorOutput io.Writer) {
	removeDraft(path, kind, errorOutput)
}
