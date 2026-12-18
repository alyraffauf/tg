package cli

import (
	"bytes"
	"strings"
	"testing"

	"github.com/alyraffauf/tg/internal/app"
)

func TestRepoCollaboratorsCommandTreeAndAliases(t *testing.T) {
	root := NewRoot(&app.Service{})

	for _, tc := range []struct {
		path     []string
		wantName string
	}{
		{[]string{"repo", "collaborators"}, "collaborators"},
		{[]string{"repo", "collaborator"}, "collaborators"},
		{[]string{"repo", "collab"}, "collaborators"},
		{[]string{"repo", "collaborators", "list"}, "list"},
		{[]string{"repo", "collaborators", "ls"}, "list"},
		{[]string{"repo", "collaborator", "list"}, "list"},
		{[]string{"repo", "collab", "ls"}, "list"},
		{[]string{"repo", "collaborators", "add"}, "add"},
		{[]string{"repo", "collaborator", "add"}, "add"},
		{[]string{"repo", "collab", "add"}, "add"},
		{[]string{"repo", "collaborators", "remove"}, "remove"},
		{[]string{"repo", "collaborators", "rm"}, "remove"},
		{[]string{"repo", "collaborator", "remove"}, "remove"},
		{[]string{"repo", "collab", "rm"}, "remove"},
	} {
		cmd, _, err := root.Find(tc.path)
		if err != nil {
			t.Fatalf("Find(%v) error = %v", tc.path, err)
		}
		if cmd.Name() != tc.wantName {
			t.Fatalf("Find(%v) command = %q, want %q", tc.path, cmd.Name(), tc.wantName)
		}
	}

	// Verify existing positional repo listing form still routes to parent collaborators command.
	for _, path := range [][]string{
		{"repo", "collaborators", "aly.gg/tg"},
		{"repo", "collaborators", "--", "aly.gg/tg"},
		{"repo", "collaborators", "did:plc:repo123"},
		{"repo", "collaborators", "--", "did:plc:repo123"},
	} {
		cmd, remaining, err := root.Find(path)
		if err != nil {
			t.Fatalf("Find(%v) error = %v", path, err)
		}
		if cmd.Name() != "collaborators" {
			t.Fatalf("Find(%v) command = %q, want collaborators", path, cmd.Name())
		}
		if len(remaining) == 0 {
			t.Fatalf("Find(%v) remaining args empty", path)
		}
	}
}

func TestRepoCollaboratorsIndependentFlagState(t *testing.T) {
	first := NewRoot(&app.Service{})
	second := NewRoot(&app.Service{})

	firstAdd, _, err := first.Find([]string{"repo", "collaborators", "add"})
	if err != nil {
		t.Fatalf("find first add: %v", err)
	}
	secondAdd, _, err := second.Find([]string{"repo", "collaborators", "add"})
	if err != nil {
		t.Fatalf("find second add: %v", err)
	}
	if err := firstAdd.ParseFlags([]string{"--repo", "first/repo"}); err != nil {
		t.Fatalf("parse first repo flag: %v", err)
	}
	if err := secondAdd.ParseFlags(nil); err != nil {
		t.Fatalf("parse second flags: %v", err)
	}
	if got := secondAdd.InheritedFlags().Lookup("repo").Value.String(); got != "" {
		t.Fatalf("second root inherited repo %q", got)
	}
}

func TestRepoCollaboratorsRejectsBothRepoFlagAndPositional(t *testing.T) {
	for _, args := range [][]string{
		{"repo", "collaborators", "-R", "alice.test/demo", "bob.test/other"},
		{"repo", "collaborators", "list", "--repo", "alice.test/demo", "bob.test/other"},
		{"repo", "collaborators", "add", "--repo", "alice.test/demo", "bob.test", "bob.test/other"},
		{"repo", "collaborators", "add", "--repo=", "bob.test", "bob.test/other"},
		{"repo", "collaborators", "remove", "-R", "alice.test/demo", "bob.test", "bob.test/other"},
		{"repo", "collaborators", "remove", "--repo=", "bob.test", "bob.test/other"},
	} {
		var stderr bytes.Buffer
		err := ExecuteWith(args, nil, &bytes.Buffer{}, &stderr)
		if err == nil || !strings.Contains(err.Error(), "not both") {
			t.Fatalf("ExecuteWith(%v) error = %v, want conflict error", args, err)
		}
	}
}

func TestRepoCollaboratorsRejectsExplicitEmptyRepoFlag(t *testing.T) {
	for _, args := range [][]string{
		{"repo", "collaborators", "--repo="},
		{"repo", "collaborators", "list", "--repo="},
		{"repo", "collaborators", "add", "--repo=", "bob.test"},
		{"repo", "collaborators", "remove", "--repo=", "bob.test"},
	} {
		var stderr bytes.Buffer
		err := ExecuteWith(args, nil, &bytes.Buffer{}, &stderr)
		if err == nil || !strings.Contains(err.Error(), `expected handle/repo or repository DID, got ""`) {
			t.Fatalf("ExecuteWith(%v) error = %v, want empty target parse error", args, err)
		}
	}
}

func TestRenderCollaboratorChangeHumanAndMarkdown(t *testing.T) {
	added := &app.CollaboratorChangeResult{
		Repo:    "alice.test/demo",
		RepoDID: "did:plc:repo",
		Subject: app.Author{DID: "did:plc:bob", Handle: "bob.test"},
		URI:     "at://did:plc:repo/org.tangled.graph.collaborator/did:plc:bob",
		Action:  "added",
	}
	var out bytes.Buffer
	renderCollaboratorChange(&out, added)
	if got, want := out.String(), "Added collaborator bob.test (did:plc:bob) to alice.test/demo\n"; got != want {
		t.Fatalf("added output = %q, want %q", got, want)
	}

	removed := &app.CollaboratorChangeResult{
		Repo:    "alice.test/demo",
		RepoDID: "did:plc:repo",
		Subject: app.Author{DID: "did:plc:bob", Handle: "did:plc:bob"},
		URI:     "at://did:plc:repo/org.tangled.graph.collaborator/did:plc:bob",
		Action:  "removed",
	}
	out.Reset()
	renderCollaboratorChange(&out, removed)
	if got, want := out.String(), "Removed collaborator did:plc:bob from alice.test/demo\n"; got != want {
		t.Fatalf("removed output = %q, want %q", got, want)
	}

	var md bytes.Buffer
	if err := renderMarkdownValue(&md, added); err != nil {
		t.Fatalf("renderMarkdownValue() error = %v", err)
	}
	for _, want := range []string{"added", "alice.test/demo", "`did:plc:repo`", "bob.test", "`did:plc:bob`", "`at://did:plc:repo/org.tangled.graph.collaborator/did:plc:bob`"} {
		if !strings.Contains(md.String(), want) {
			t.Errorf("markdown missing %q:\n%s", want, md.String())
		}
	}
}
