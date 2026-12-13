package cli

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/alyraffauf/tg/internal/app"
)

type failingStreamWriter struct{}

func (failingStreamWriter) Write([]byte) (int, error) {
	return 0, errors.New("disk full")
}

func TestRenderStreamEventHumanAndMarkdown(t *testing.T) {
	active := true
	events := []app.StreamEvent{
		{
			Cursor:     100,
			Time:       "bad-ts\x1b[31m",
			DID:        "did:plc:repo",
			Kind:       "commit",
			Operation:  "create",
			Collection: "org.tangled.feed.comment",
			RKey:       "3m7k",
			URI:        "at://did:plc:repo/org.tangled.feed.comment/3m7k",
			CID:        "bafycid",
		},
		{
			Cursor: 101,
			Time:   "2026-10-01T00:00:00Z",
			DID:    "did:plc:alice",
			Kind:   "identity",
			Handle: "alice.test",
		},
		{
			Cursor: 102,
			Time:   "2026-10-01T00:00:01Z",
			DID:    "did:plc:alice",
			Kind:   "account",
			Active: &active,
			Status: "active",
		},
	}

	var term bytes.Buffer
	var md bytes.Buffer
	for _, ev := range events {
		if err := renderStreamEvent(&term, ev); err != nil {
			t.Fatal(err)
		}
		if err := renderStreamEventMarkdown(&md, ev); err != nil {
			t.Fatal(err)
		}
	}
	if err := renderStreamEvent(failingStreamWriter{}, events[0]); err == nil {
		t.Fatal("renderStreamEvent ignored write error")
	}
	if strings.Contains(term.String(), "\x1b") {
		t.Fatalf("terminal stream output retained escape sequence: %q", term.String())
	}
	if !strings.Contains(term.String(), "commit/create") || !strings.Contains(term.String(), "alice.test") || !strings.Contains(term.String(), "active=true") {
		t.Fatalf("terminal output = %s", term.String())
	}
	if !strings.Contains(md.String(), "`commit/create`") || !strings.Contains(md.String(), "handle=alice.test") {
		t.Fatalf("markdown output = %s", md.String())
	}
}
