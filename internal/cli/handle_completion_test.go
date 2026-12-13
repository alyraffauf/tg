package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

type stubHandleSearcher struct {
	result     *app.ActorSearchResult
	err        error
	lastPrefix string
	lastLimit  int
	calls      int
}

func (s *stubHandleSearcher) SearchActors(_ context.Context, prefix string, limit int) (*app.ActorSearchResult, error) {
	s.calls++
	s.lastPrefix = prefix
	s.lastLimit = limit
	return s.result, s.err
}

func TestCompleteHandleArgAndFlag(t *testing.T) {
	searcher := &stubHandleSearcher{
		result: &app.ActorSearchResult{
			Actors: []app.ActorSearchMatch{
				{DID: "did:plc:1", Handle: "alice.test"},
				{DID: "did:plc:2", Handle: "alice.test"},        // duplicate
				{DID: "did:plc:3", Handle: "alison.test\tevil"}, // control/tab rejected
				{DID: "did:plc:4", Handle: "alice.test/repo"},   // malformed handle rejected
				{DID: "did:plc:5", Handle: "handle.invalid"},    // invalid handle sentinel rejected
				{DID: "did:plc:6", Handle: "alicia.test"},
			},
		},
	}

	fn := completeHandleArgWith(searcher, 0)
	cmd := &cobra.Command{Use: "test"}

	// Empty, DID, handle/repo, and wrong arg index do not hit network.
	for _, tc := range []struct {
		args []string
		word string
	}{
		{nil, ""},
		{nil, "did:plc:123"},
		{nil, "alice.test/repo"},
		{[]string{"existing"}, "ali"},
	} {
		got, dir := fn(cmd, tc.args, tc.word)
		if len(got) != 0 || dir != cobra.ShellCompDirectiveNoFileComp {
			t.Fatalf("fn(%v, %q) = (%v, %v), want empty/NoFileComp", tc.args, tc.word, got, dir)
		}
	}
	if searcher.calls != 0 {
		t.Fatalf("searcher called %d times on skipped inputs", searcher.calls)
	}

	// Normal prefix returns deduplicated sanitized handles.
	got, dir := fn(cmd, nil, "ali")
	if dir != cobra.ShellCompDirectiveNoFileComp || !slices.Equal(got, []string{"alice.test", "alicia.test"}) {
		t.Fatalf("fn(ali) = (%v, %v)", got, dir)
	}
	if searcher.lastPrefix != "ali" || searcher.lastLimit != handleCompletionLimit {
		t.Fatalf("search args = (%q, %d)", searcher.lastPrefix, searcher.lastLimit)
	}

	// Leading @ is stripped for lookup and preserved in completions.
	gotAt, _ := fn(cmd, nil, "@ali")
	if !slices.Equal(gotAt, []string{"@alice.test", "@alicia.test"}) || searcher.lastPrefix != "ali" {
		t.Fatalf("fn(@ali) = %v (prefix %q)", gotAt, searcher.lastPrefix)
	}

	// Flag completion works regardless of positional args and fails silently on errors.
	flagFn := completeHandleFlagWith(searcher)
	gotFlag, _ := flagFn(cmd, []string{"repo"}, "ali")
	if !slices.Equal(gotFlag, []string{"alice.test", "alicia.test"}) {
		t.Fatalf("flagFn = %v", gotFlag)
	}

	searcher.err = errors.New("offline")
	gotErr, dirErr := flagFn(cmd, nil, "ali")
	if len(gotErr) != 0 || dirErr != cobra.ShellCompDirectiveNoFileComp {
		t.Fatalf("error case = (%v, %v), want empty/NoFileComp", gotErr, dirErr)
	}
}

func TestHandleCompletionsRegisteredOnCommands(t *testing.T) {
	root := NewRoot(nil)
	for _, path := range [][]string{
		{"actor", "profile"},
		{"actor", "activity"},
		{"actor", "latest-commit"},
		{"auth", "login"},
		{"auth", "act-as"},
		{"identity"},
		{"record", "list"},
		{"repo", "list"},
		{"ssh-key", "list"},
		{"string", "list"},
		{"string", "view"},
	} {
		cmd, _, err := root.Find(path)
		if err != nil {
			t.Fatalf("Find(%v) error = %v", path, err)
		}
		if cmd.ValidArgsFunction == nil {
			t.Fatalf("%v missing ValidArgsFunction", path)
		}
	}
	for _, tc := range []struct {
		path []string
		flag string
	}{
		{[]string{"issue", "list"}, "author"},
		{[]string{"pr", "list"}, "author"},
		{[]string{"stream"}, "actor"},
	} {
		cmd, _, err := root.Find(tc.path)
		if err != nil {
			t.Fatalf("Find(%v) error = %v", tc.path, err)
		}
		if _, ok := cmd.GetFlagCompletionFunc(tc.flag); !ok {
			t.Fatalf("%v missing --%s flag completion", tc.path, tc.flag)
		}
	}
	if _, ok := root.GetFlagCompletionFunc("act-as"); !ok {
		t.Fatal("root missing --act-as flag completion")
	}
}

func TestPositiveNumericFlagsRejectedOnZeroAndNegative(t *testing.T) {
	for _, args := range [][]string{
		{"actor", "activity", "alice.test", "--months", "0"},
		{"actor", "activity", "alice.test", "--months", "-1"},
		{"actor", "search", "ali", "--limit", "0"},
		{"actor", "search", "ali", "--limit", "-5"},
		{"record", "list", "alice.test", "org.tangled.repo.declaration", "--limit", "0"},
		{"repo", "commits", "alice.test/tg", "--limit", "0"},
		{"repo", "commits", "alice.test/tg", "--limit", "-1"},
		{"repo", "branches", "alice.test/tg", "--limit", "0"},
		{"knot", "members", "knot1.example", "--limit", "0"},
		{"knot", "members", "knot1.example", "--limit", "101"},
	} {
		var stdout, stderr bytes.Buffer
		if err := ExecuteWith(args, strings.NewReader(""), &stdout, &stderr); err == nil {
			t.Fatalf("ExecuteWith(%v) succeeded, want validation error", args)
		}
	}
}

func TestRenderGitCommitsOmitsChangeColumnWhenAbsent(t *testing.T) {
	var withoutChange bytes.Buffer
	renderGitCommits(&withoutChange, &app.GitCommitListResult{
		Commits: []app.GitCommit{{OID: "abcdef1234567890", Subject: "init", Author: app.GitSignature{Name: "Alice", When: "2026-10-01T00:00:00Z"}}},
	})
	if strings.Contains(withoutChange.String(), "CHANGE") {
		t.Fatalf("unexpected CHANGE column when no ChangeID present:\n%s", withoutChange.String())
	}

	var withChange bytes.Buffer
	renderGitCommits(&withChange, &app.GitCommitListResult{
		Commits: []app.GitCommit{{OID: "abcdef1234567890", ChangeID: "kxyz1234", Subject: "init", Author: app.GitSignature{Name: "Alice", When: "2026-10-01T00:00:00Z"}}},
	})
	if !strings.Contains(withChange.String(), "CHANGE") || !strings.Contains(withChange.String(), "kxyz1234") {
		t.Fatalf("expected CHANGE column when ChangeID present:\n%s", withChange.String())
	}
}

func TestAuthorFlagCompletionPreservesExplicitAppview(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/xrpc/org.tangled.actor.searchActorsTypeahead" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"actors": []map[string]string{{"did": "did:plc:1", "handle": "alice.test"}},
		})
	}))
	defer server.Close()

	for _, args := range [][]string{
		{"__complete", "--appview", server.URL, "issue", "list", "--author", "ali"},
		{"__complete", "--appview", server.URL, "issue", "list", "--author=ali"},
	} {
		var stdout, stderr bytes.Buffer
		if err := ExecuteWith(args, strings.NewReader(""), &stdout, &stderr); err != nil {
			t.Fatalf("ExecuteWith(%v) error = %v (stderr=%q)", args, err, stderr.String())
		}
		if !strings.Contains(stdout.String(), "alice.test") {
			t.Fatalf("ExecuteWith(%v) stdout = %q, want alice.test", args, stdout.String())
		}
	}
}
