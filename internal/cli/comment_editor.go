package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
)

const (
	commentDraftSentinel = "<!-- tg: everything below this line is ignored -->"
	commentDraftTemplate = "\n" + commentDraftSentinel + "\n" +
		"<!-- Enter a non-empty comment above. -->\n"
)

var (
	errCommentCreationCanceled = errors.New("comment creation canceled")
	errCommentEditCanceled     = errors.New("comment edit canceled")
)

type commentDraft struct {
	Body string
	Path string
}

func editCommentDraft(ctx context.Context, input io.Reader, output, errorOutput io.Writer) (commentDraft, error) {
	edited, err := editDraft(ctx, "comment", "tg-comment-*.md", commentDraftTemplate, input, output, errorOutput)
	if err != nil {
		return commentDraft{}, err
	}
	body := parseCommentDraft(edited.Contents)
	if strings.TrimSpace(body) == "" {
		removeCommentDraft(edited.Path, errorOutput)
		return commentDraft{}, errCommentCreationCanceled
	}
	return commentDraft{Body: body, Path: edited.Path}, nil
}

func editExistingCommentDraft(ctx context.Context, currentBody string, input io.Reader, output, errorOutput io.Writer) (commentDraft, error) {
	normalized := strings.ReplaceAll(currentBody, "\r\n", "\n")
	sentinel := uniqueCommentEditSentinel(normalized)
	template := strings.TrimRight(normalized, "\n") + "\n" + sentinel + "\n" +
		"<!-- Edit the comment above. Clearing the body cancels the edit. -->\n"
	edited, err := editDraft(ctx, "comment", "tg-comment-*.md", template, input, output, errorOutput)
	if err != nil {
		return commentDraft{}, err
	}
	body := parseCommentDraftWithSentinel(edited.Contents, sentinel)
	if strings.TrimSpace(body) == "" {
		removeCommentDraft(edited.Path, errorOutput)
		return commentDraft{}, errCommentEditCanceled
	}
	return commentDraft{Body: body, Path: edited.Path}, nil
}

func uniqueCommentEditSentinel(body string) string {
	sentinel := commentDraftSentinel
	for i := 1; strings.Contains(body, sentinel); i++ {
		sentinel = fmt.Sprintf("<!-- tg: everything below this line is ignored (%d) -->", i)
	}
	return sentinel
}

func parseCommentDraft(document string) string {
	return parseCommentDraftWithSentinel(document, commentDraftSentinel)
}

func parseCommentDraftWithSentinel(document, sentinel string) string {
	document = strings.ReplaceAll(document, "\r\n", "\n")
	lines := strings.Split(document, "\n")
	for index, line := range lines {
		if line == sentinel {
			lines = lines[:index]
			break
		}
	}
	return strings.Trim(strings.Join(lines, "\n"), "\n")
}

func removeCommentDraft(path string, errorOutput io.Writer) {
	removeDraft(path, "comment", errorOutput)
}

func commentSubmissionError(err error, draft commentDraft) error {
	if draft.Path == "" {
		return err
	}
	return fmt.Errorf("%w; draft saved to %s", err, draft.Path)
}
