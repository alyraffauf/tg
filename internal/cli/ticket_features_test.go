package cli

import (
	"bytes"
	"strings"
	"testing"

	"github.com/alyraffauf/tg/internal/app"
)

func TestRenderTicketViewMarkdownIncludesRoundsChecksAndComments(t *testing.T) {
	view := &app.ViewResult{
		Rkey:         "7",
		Title:        "Add search",
		State:        "open",
		Author:       app.Author{Handle: "alice.test"},
		CreatedAt:    "2026-10-01T00:00:00Z",
		SourceBranch: "feat/search",
		TargetBranch: "master",
		RoundCount:   2,
		Head:         "abcdef1234567890",
		Body:         "PR body.",
		Rounds: []app.PatchRound{
			{Rkey: "r1", Base: "1111111aaa", Head: "2222222bbb", SourceBranch: "feat/search", CreatedAt: "2026-10-01T00:00:00Z"},
			{Rkey: "r2", Base: "1111111aaa", Head: "abcdef1234", SourceBranch: "feat/search", CreatedAt: "2026-10-02T00:00:00Z"},
		},
		Pipelines: []app.Pipeline{{
			ID:        "pipe1",
			Commit:    "abcdef1234",
			CreatedAt: "2026-10-02T00:01:00Z",
			Workflows: []app.PipelineWorkflow{{Name: "test.yml", Status: "success"}},
		}},
		Comments: []app.Comment{{
			Rkey:      "c2",
			Author:    app.Author{Handle: "bob.test"},
			ReplyTo:   "at://did:plc:repo/org.tangled.feed.comment/c1",
			Commit:    &app.CommentCommit{Repo: "did:plc:repo", OID: "abcdef1234567890abcdef1234567890abcdef12"},
			Body:      "Looks good!",
			CreatedAt: "2026-10-02T00:05:00Z",
		}},
	}

	var md bytes.Buffer
	if err := renderTicketViewMarkdown(&md, view); err != nil {
		t.Fatalf("renderTicketViewMarkdown() error = %v", err)
	}
	out := md.String()
	for _, want := range []string{"## Rounds", "`2222222`", "## Checks", "`pipe1`", "## Comments", "### bob.test", "> Replying to `c1`", "> Pinned to commit `abcdef1`", "Looks good!"} {
		if !strings.Contains(out, want) {
			t.Errorf("markdown missing %q:\n%s", want, out)
		}
	}

	var commentsBuf bytes.Buffer
	renderTicketComments(&commentsBuf, view.Comments)
	for _, want := range []string{"Comments (1):", "bob.test", "reply to c1", "pinned to abcdef1", "Looks good!"} {
		if !strings.Contains(commentsBuf.String(), want) {
			t.Errorf("comments output missing %q:\n%s", want, commentsBuf.String())
		}
	}
}

func TestRenderTicketCommentsStripsTerminalControlChars(t *testing.T) {
	var buf bytes.Buffer
	renderTicketComments(&buf, []app.Comment{{
		Rkey:      "c1\x1b]0;title\x07",
		Author:    app.Author{Handle: "evil\x1b[31m.test"},
		ReplyTo:   "at://did:plc:repo/org.tangled.feed.comment/p1\x1b[2J",
		Commit:    &app.CommentCommit{OID: "abc\x1b[31mdef"},
		Body:      "hello \x1b[31mred\x1b[0m\n\tindented\x07",
		CreatedAt: "2026-10-02T00:05:00Z",
	}})
	out := buf.String()
	if strings.ContainsAny(out, "\x1b\x07") {
		t.Fatalf("rendered comments retained control chars: %q", out)
	}
	if !strings.Contains(out, "hello [31mred[0m\n\tindented") {
		t.Fatalf("unexpected sanitized body: %q", out)
	}
}
