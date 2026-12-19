package commands

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/cmd/internal/app"
	"github.com/alyraffauf/tg/cmd/internal/backend"
	"github.com/alyraffauf/tg/cmd/internal/termui"
)

func TestRenderGitCommitsOmitsChangeColumnWhenAbsent(t *testing.T) {
	var withoutChange bytes.Buffer
	renderGitCommits(&withoutChange, &backend.GitCommitListResult{
		Commits: []backend.GitCommit{{OID: "abcdef1234567890", Subject: "init", Author: backend.GitSignature{Name: "Alice", When: "2026-10-01T00:00:00Z"}}},
	})
	if strings.Contains(withoutChange.String(), "CHANGE") {
		t.Fatalf("unexpected CHANGE column when no ChangeID present:\n%s", withoutChange.String())
	}

	var withChange bytes.Buffer
	renderGitCommits(&withChange, &backend.GitCommitListResult{
		Commits: []backend.GitCommit{{OID: "abcdef1234567890", ChangeID: "kxyz1234", Subject: "init", Author: backend.GitSignature{Name: "Alice", When: "2026-10-01T00:00:00Z"}}},
	})
	if !strings.Contains(withChange.String(), "CHANGE") || !strings.Contains(withChange.String(), "kxyz1234") {
		t.Fatalf("expected CHANGE column when ChangeID present:\n%s", withChange.String())
	}
}

type testRepoForkService struct {
	result *backend.RepoForkResult
	err    error
}

func (service testRepoForkService) ForkRepoWithOptions(context.Context, app.ForkRepoInput) (*backend.RepoForkResult, error) {
	return service.result, service.err
}

func TestRepoForkPrintsRetainedRepositoryBeforeReturningFailure(t *testing.T) {
	failure := errors.New("declaration write lost")
	receipt := &backend.RepoForkResult{RepoDID: "did:plc:fork", Handle: "owner.test", Name: "fork", URI: "at://did:plc:fork/org.tangled.repo.manifest/self", Knot: "knot.example"}
	command := NewRepoForkCommand(testRepoForkService{result: receipt, err: failure})
	var stdout bytes.Buffer
	command.SetOut(&stdout)
	command.SetErr(&bytes.Buffer{})
	command.Flags().Bool("json", true, "")
	command.SetArgs([]string{"alice.test/project", "fork"})
	command.SilenceErrors, command.SilenceUsage = true, true

	if err := command.Execute(); !errors.Is(err, failure) {
		t.Fatalf("err = %v, want %v", err, failure)
	}
	var result backend.RepoForkResult
	if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
		t.Fatalf("stdout is not a fork result: %v: %q", err, stdout.String())
	}
	if result.RepoDID != "did:plc:fork" || result.Declared {
		t.Fatalf("result = %+v, want undeclared did:plc:fork", result)
	}
}

func TestRenderGitReadsTerminalAndMarkdown(t *testing.T) {
	tree := &backend.GitTreeResult{
		Repo: "did:plc:repo", Source: "bobbin", Ref: "HEAD", Path: "",
		Entries: []backend.GitTreeEntry{{
			Name: "README.md\x1b[31m", Path: "README.md", Kind: "file", Size: 42,
			LastCommit: &backend.GitCommitSummary{OID: "abcdef1234567890", Subject: "docs: add readme"},
		}},
	}
	var term bytes.Buffer
	renderGitTree(&term, tree)
	if strings.Contains(term.String(), "\x1b") || !strings.Contains(term.String(), "abcdef123456") {
		t.Fatalf("renderGitTree = %q", term.String())
	}
	var md bytes.Buffer
	if err := termui.RenderGitTreeMarkdown(&md, tree); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(md.String(), "README.md") || !strings.Contains(md.String(), "docs: add readme") {
		t.Fatalf("renderGitTreeMarkdown = %s", md.String())
	}

	commits := &backend.GitCommitListResult{
		Repo: "did:plc:repo", Source: "knot", Ref: "master",
		Commits: []backend.GitCommit{{
			OID: "1234567890abcdef", Subject: "feat: remote\x1b[31m", ChangeID: "kxyz",
			Author: backend.GitSignature{Name: "Alice", When: "bad-date\x1b[31m"},
		}},
	}
	term.Reset()
	renderGitCommits(&term, commits)
	if strings.Contains(term.String(), "\x1b") || !strings.Contains(term.String(), "kxyz") {
		t.Fatalf("renderGitCommits = %q", term.String())
	}
	md.Reset()
	if err := termui.RenderGitCommitsMarkdown(&md, commits); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(md.String(), "`1234567890ab`") || !strings.Contains(md.String(), "`kxyz`") {
		t.Fatalf("renderGitCommitsMarkdown = %s", md.String())
	}

	branches := &backend.GitBranchListResult{
		Repo: "did:plc:repo", Source: "bobbin", DefaultBranch: "master",
		Branches: []backend.GitBranch{{Name: "master", Head: "1234567890abcdef", Default: true, CommittedAt: "2026-10-01T00:00:00Z"}},
	}
	term.Reset()
	renderGitBranches(&term, branches)
	if !strings.Contains(term.String(), "master *") {
		t.Fatalf("renderGitBranches = %q", term.String())
	}
	md.Reset()
	if err := termui.RenderGitBranchesMarkdown(&md, branches); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(md.String(), "`master`") {
		t.Fatalf("renderGitBranchesMarkdown = %s", md.String())
	}

	blob := &backend.GitBlobResult{Repo: "did:plc:repo", Ref: "HEAD", Path: "README.md", Size: 5, Encoding: "utf-8", Content: "hello"}
	md.Reset()
	if err := termui.RenderGitBlobMarkdown(&md, blob); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(md.String(), "```") || !strings.Contains(md.String(), "hello") {
		t.Fatalf("renderGitBlobMarkdown = %s", md.String())
	}
}

func TestRenderGitTreeInteractiveWidths(t *testing.T) {
	origTerm := termui.IsTerminal
	origWidth := termui.TerminalWidth
	origNow := termui.NowFunc
	t.Cleanup(func() {
		termui.IsTerminal = origTerm
		termui.TerminalWidth = origWidth
		termui.NowFunc = origNow
	})
	termui.NowFunc = func() time.Time { return time.Date(2026, 12, 15, 15, 0, 0, 0, time.UTC) }
	termui.IsTerminal = func(io.Writer) bool { return true }
	t.Setenv("NO_COLOR", "")
	t.Setenv("TERM", "xterm-256color")

	tree := &backend.GitTreeResult{
		Repo:   "did:plc:repo",
		Source: "knot",
		Ref:    "master",
		Path:   "internal/cli",
		Entries: []backend.GitTreeEntry{
			{
				Name: "README.md\x1b[31m", Kind: "file", Size: 4106,
				LastCommit: &backend.GitCommitSummary{
					OID:       "66d850e7bed51234567890",
					Subject:   "docs: document remote git reads and direct knot mode",
					Committer: backend.GitSignature{When: "2026-12-13T15:00:00Z"},
				},
			},
			{
				Name: "submod", Kind: "submodule", Size: 0,
				LastCommit: &backend.GitCommitSummary{
					OID:       "11d223751f6c",
					Subject:   "deps: pin submodule",
					Committer: backend.GitSignature{When: "2026-11-01T15:00:00Z"},
				},
			},
			{
				Name: "link.go", Kind: "symlink", Size: 18,
			},
			{
				Name: "assets", Kind: "directory", Size: 0,
				LastCommit: &backend.GitCommitSummary{
					OID:       "7a2483e16eb9",
					Subject:   "docs: rework README with terminal demo",
					Committer: backend.GitSignature{When: "2026-12-12T15:00:00Z"},
				},
			},
		},
	}

	for _, width := range []int{120, 84, 62, 46} {
		t.Run(fmt.Sprintf("width_%d", width), func(t *testing.T) {
			termui.TerminalWidth = func(io.Writer) int { return width }
			var buf bytes.Buffer
			renderGitTreeWithTarget(&buf, tree, "aly.gg/tg")
			out := buf.String()

			for i, line := range strings.Split(strings.TrimRight(out, "\n"), "\n") {
				if w := lipgloss.Width(line); w > width {
					t.Errorf("width %d: line %d is %d cols wide:\n%s", width, i, w, line)
				}
			}
			for _, want := range []string{"aly.gg/tg", "internal/cli", "master", "via knot", "assets", "README.md", "4.0 KB", "1 directory"} {
				if !strings.Contains(out, want) {
					t.Errorf("width %d: output missing %q:\n%s", width, want, out)
				}
			}
			// Directories must appear before files in interactive mode.
			if strings.Index(out, "assets") > strings.Index(out, "README.md") {
				t.Errorf("width %d: expected directories sorted before files:\n%s", width, out)
			}
		})
	}

	t.Run("no_color emits no ANSI escapes", func(t *testing.T) {
		t.Setenv("NO_COLOR", "1")
		termui.TerminalWidth = func(io.Writer) int { return 110 }
		var buf bytes.Buffer
		renderGitTreeWithTarget(&buf, tree, "aly.gg/tg")
		if strings.Contains(buf.String(), "\x1b[") {
			t.Fatalf("NO_COLOR output contained ANSI escapes: %q", buf.String())
		}
	})

	t.Run("empty tree interactive", func(t *testing.T) {
		termui.TerminalWidth = func(io.Writer) int { return 90 }
		var buf bytes.Buffer
		renderGitTreeWithTarget(&buf, &backend.GitTreeResult{Repo: "did:plc:repo", Ref: "HEAD"}, "aly.gg/tg")
		if !strings.Contains(buf.String(), "Empty directory.") {
			t.Fatalf("expected Empty directory message, got:\n%s", buf.String())
		}
	})

	t.Run("entries without commits omit commit columns", func(t *testing.T) {
		termui.TerminalWidth = func(io.Writer) int { return 110 }
		var buf bytes.Buffer
		renderGitTreeWithTarget(&buf, &backend.GitTreeResult{
			Ref: "HEAD",
			Entries: []backend.GitTreeEntry{
				{Name: "cmd", Kind: "directory"},
				{Name: "main.go", Kind: "file", Size: 128},
			},
		}, "aly.gg/tg")
		out := buf.String()
		if strings.Contains(out, "LAST COMMIT") || strings.Contains(out, "UPDATED") {
			t.Fatalf("expected commit columns omitted when no entries have commits:\n%s", out)
		}
	})
}

func TestInteractiveViewsUnifiedDesign(t *testing.T) {
	origTerm := termui.IsTerminal
	origWidth := termui.TerminalWidth
	origNow := termui.NowFunc
	t.Cleanup(func() {
		termui.IsTerminal = origTerm
		termui.TerminalWidth = origWidth
		termui.NowFunc = origNow
	})
	termui.NowFunc = func() time.Time { return time.Date(2026, 12, 15, 15, 0, 0, 0, time.UTC) }
	termui.IsTerminal = func(io.Writer) bool { return true }
	termui.TerminalWidth = func(io.Writer) int { return 100 }
	t.Setenv("NO_COLOR", "")
	t.Setenv("TERM", "xterm-256color")

	t.Run("repo commits and branches", func(t *testing.T) {
		var buf bytes.Buffer
		renderGitCommitsWithTarget(&buf, &backend.GitCommitListResult{
			Repo: "did:plc:repo", Ref: "master", Source: "bobbin",
			Commits: []backend.GitCommit{{
				OID: "5d3bc42dd4c0cdeafa6c", Subject: "docs: polish", ChangeID: "kxyz",
				Author: backend.GitSignature{Name: "Aly", When: "2026-12-13T15:00:00Z"},
			}},
		}, "aly.gg/tg")
		for _, want := range []string{"┃", "aly.gg/tg", "master", "5d3bc42", "kxyz", "2d ago", "1 commit"} {
			if !strings.Contains(buf.String(), want) {
				t.Errorf("commits missing %q:\n%s", want, buf.String())
			}
		}

		buf.Reset()
		renderGitBranchesWithTarget(&buf, &backend.GitBranchListResult{
			Repo: "did:plc:repo", Source: "bobbin",
			Branches: []backend.GitBranch{
				{Name: "master", Head: "5d3bc42dd4c0", Default: true, CommittedAt: "2026-12-13T15:00:00Z"},
				{Name: "feat/ui", Head: "11d223751f6c", CommittedAt: "2026-12-10T15:00:00Z"},
			},
		}, "aly.gg/tg")
		for _, want := range []string{"┃", "default", "master", "feat/ui", "5d3bc42", "2 branches"} {
			if !strings.Contains(buf.String(), want) {
				t.Errorf("branches missing %q:\n%s", want, buf.String())
			}
		}
	})

	t.Run("knot spindle permissions identity record stream actor", func(t *testing.T) {
		var buf bytes.Buffer
		renderKnotInfo(&buf, &backend.KnotInfoResult{Host: "knot1.tangled.sh", Healthy: true, HealthStatus: 200, HealthLatencyMs: 42, Version: "1.20.0"})
		if !strings.Contains(buf.String(), "┃") || !strings.Contains(buf.String(), "healthy") {
			t.Errorf("knot info unexpected:\n%s", buf.String())
		}

		buf.Reset()
		renderSpindleInfo(&buf, &backend.SpindleInfoResult{Host: "spindle.tangled.network", Healthy: true, HealthStatus: 200, HealthLatencyMs: 88})
		if !strings.Contains(buf.String(), "┃") || !strings.Contains(buf.String(), "healthy") {
			t.Errorf("spindle info unexpected:\n%s", buf.String())
		}

		buf.Reset()
		canContrib := true
		renderRepoPermissions(&buf, &backend.RepoPermissionsResult{RepoDID: "did:plc:r", Viewer: "aly.gg", Role: "owner", CanPush: true, CanContribute: &canContrib})
		if !strings.Contains(buf.String(), "┃") || !strings.Contains(buf.String(), "✓ yes") {
			t.Errorf("repo permissions unexpected:\n%s", buf.String())
		}

		buf.Reset()
		renderIdentity(&buf, &backend.IdentityResult{
			DID: "did:plc:r", Kind: "repo", Knot: "knot1.tangled.sh",
			Services: []backend.IdentityService{{ID: "#tangled_knot", Type: "TangledKnot", Endpoint: "https://knot1.tangled.sh"}},
		})
		if !strings.Contains(buf.String(), "┃") || !strings.Contains(buf.String(), "SERVICE") {
			t.Errorf("identity unexpected:\n%s", buf.String())
		}

		buf.Reset()
		renderRecordResult(&buf, &backend.RecordResult{
			URI: "at://did:plc:a/org.tangled.repo/self", Host: "knot1.tangled.sh", HostKind: "knot",
			Value: json.RawMessage(`{"name":"tg","stars":405}`),
		})
		if !strings.Contains(buf.String(), "┃") || !strings.Contains(buf.String(), `"name"`) || !strings.Contains(buf.String(), "\x1b[") {
			t.Errorf("record get unexpected:\n%s", buf.String())
		}

		buf.Reset()
		renderActorActivity(&buf, &backend.ActorActivityResult{
			Handle: "aly.gg",
			Months: []backend.ActorActivityMonth{
				{Start: "2026-12-01T00:00:00Z", Commits: 42, CommitRepoCount: 3},
				{Start: "2026-11-01T00:00:00Z", Commits: 10, CommitRepoCount: 1},
			},
		})
		if !strings.Contains(buf.String(), "▇") || !strings.Contains(buf.String(), "52 commits") {
			t.Errorf("actor activity unexpected:\n%s", buf.String())
		}

		buf.Reset()
		if err := renderStreamEvent(&buf, backend.StreamEvent{Kind: "commit", Operation: "create", URI: "at://did:plc:a/c/1", CID: "bafyreig6urrv3k3nxxiqg6ooqdtaavinpphg", Time: "2026-12-15T14:00:00Z"}); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(buf.String(), "+ create") || !strings.Contains(buf.String(), "bafyreig6urrv3k3nxxiqg6ooqdtaavinpphg") {
			t.Errorf("stream event unexpected:\n%s", buf.String())
		}

		termui.TerminalWidth = func(io.Writer) int { return 80 }
		buf.Reset()
		renderActorProfile(&buf, &backend.ActorProfileResult{
			DID: "did:plc:alice", Handle: "alice.example", PreferredHandle: "ali.example", HasProfile: true,
		})
		if !strings.Contains(buf.String(), "@alice.example") || !strings.Contains(buf.String(), "ali.example") {
			t.Errorf("actor profile should keep resolved handle and show preferred handle:\n%s", buf.String())
		}
	})

	t.Run("long path header wraps and malformed git timestamps are sanitized", func(t *testing.T) {
		t.Setenv("NO_COLOR", "1")
		termui.TerminalWidth = func(io.Writer) int { return 46 }
		var buf bytes.Buffer
		renderGitTreeWithTarget(&buf, &backend.GitTreeResult{
			Repo: "did:plc:repo",
			Ref:  "feature/very-long-branch-name-exceeding-width",
			Path: "packages/subpackage/deeply/nested/directory/with/long/path",
			Entries: []backend.GitTreeEntry{{
				Name: "main.go", Kind: "file", Size: 42,
				LastCommit: &backend.GitCommitSummary{
					OID:       "abcdef123456",
					Subject:   "init",
					Committer: backend.GitSignature{When: "bad-date\x1b[31m"},
				},
			}},
		}, "aly.gg/tg")
		out := buf.String()
		if strings.Contains(out, "\x1b") {
			t.Fatalf("malformed timestamp leaked ANSI escape:\n%q", out)
		}
		for i, line := range strings.Split(strings.TrimRight(out, "\n"), "\n") {
			if w := lipgloss.Width(line); w > 46 {
				t.Errorf("line %d is %d cols wide (max 46):\n%s", i, w, line)
			}
		}
	})

	t.Run("record list shows rkey at narrow widths and preserves empty-page cursors", func(t *testing.T) {
		t.Setenv("NO_COLOR", "1")
		termui.TerminalWidth = func(io.Writer) int { return 80 }
		var buf bytes.Buffer
		renderRecordListResult(&buf, &backend.RecordListResult{
			Items: []backend.RecordResult{{
				URI: "at://did:plc:zntngpowgd6rorjt3haywj36/org.tangled.repo.issue/3n4qegskuiauy",
				CID: "bafyreidel6onnrs5lap7c7mzab57s42dazhmkq5i22nhcftxkdls6ssznq",
			}},
		})
		if !strings.Contains(buf.String(), "RKEY") || !strings.Contains(buf.String(), "3n4qegskuiauy") {
			t.Errorf("narrow record list should preserve rkey:\n%s", buf.String())
		}

		buf.Reset()
		renderRecordListResult(&buf, &backend.RecordListResult{Cursor: "cur-next-1"})
		if !strings.Contains(buf.String(), "No records found.") || !strings.Contains(buf.String(), "cur-next-1") {
			t.Errorf("empty record list should preserve cursor:\n%s", buf.String())
		}

		buf.Reset()
		renderKnotMembers(&buf, &backend.KnotMemberListResult{Cursor: "cur-next-2"})
		if !strings.Contains(buf.String(), "No knot members.") || !strings.Contains(buf.String(), "cur-next-2") {
			t.Errorf("empty knot members should preserve cursor:\n%s", buf.String())
		}

		termui.TerminalWidth = func(io.Writer) int { return 36 }
		buf.Reset()
		renderKnotMembers(&buf, &backend.KnotMemberListResult{Cursor: "very-long-pagination-cursor-token-1234567890"})
		for i, line := range strings.Split(strings.TrimRight(buf.String(), "\n"), "\n") {
			if w := lipgloss.Width(line); w > 36 {
				t.Errorf("cursor line %d is %d cols wide (max 36):\n%s", i, w, line)
			}
		}

		termui.TerminalWidth = func(io.Writer) int { return 80 }
		buf.Reset()
		renderActorProfile(&buf, &backend.ActorProfileResult{
			DID: "did:plc:alice", Handle: "alice.example", HasProfile: true,
			Links: []string{"https://alice.example/projects"},
		})
		if strings.Contains(buf.String(), "\x1b") {
			t.Fatalf("NO_COLOR actor profile emitted escape sequence:\n%q", buf.String())
		}
		if !strings.Contains(buf.String(), "https://alice.example/projects") {
			t.Errorf("NO_COLOR actor profile missing plain link:\n%s", buf.String())
		}
	})
}

func TestRepoCreateRejectsMalformedSSHPortForExplicitKnot(t *testing.T) {
	command := NewRepoCreateCommand((&app.Service{}).CreateRepo, "configured.example", "not-a-port", "ssh")
	if err := command.Flags().Set("clone", "true"); err != nil {
		t.Fatalf("set clone flag: %v", err)
	}
	err := command.RunE(command, []string{"example"})
	if err == nil || !strings.Contains(err.Error(), `invalid SSH port "not-a-port"`) {
		t.Fatalf("repo create error = %v", err)
	}
}

func TestParseRepoCreateSSHPortIgnoresProxyRemote(t *testing.T) {
	port, err := app.ParseRepoCreateSSHPort("not-a-port", "", "ssh", true, "")
	if err != nil {
		t.Fatalf("app.ParseRepoCreateSSHPort() error = %v", err)
	}
	if port != 0 {
		t.Fatalf("port = %d, want 0", port)
	}
}

func TestRenderTable(t *testing.T) {
	origTerm := termui.IsTerminal
	origWidth := termui.TerminalWidth
	t.Cleanup(func() {
		termui.IsTerminal = origTerm
		termui.TerminalWidth = origWidth
	})

	header := []string{"RKEY", "TITLE"}
	rows := [][]string{
		{"1", "Fix bug"},
		{"2", "Add feature"},
	}

	t.Run("empty prints message", func(t *testing.T) {
		var buf bytes.Buffer
		termui.RenderTable(&buf, header, nil, "nothing here")
		if got := buf.String(); got != "nothing here\n" {
			t.Fatalf("got %q, want %q", got, "nothing here\n")
		}
	})

	t.Run("piped is plain", func(t *testing.T) {
		termui.IsTerminal = func(io.Writer) bool { return false }
		var buf bytes.Buffer
		termui.RenderTable(&buf, header, rows, "")
		out := buf.String()

		// One line per header + row.
		if got := strings.Count(out, "\n"); got != len(rows)+1 {
			t.Fatalf("got %d lines, want %d", got, len(rows)+1)
		}
		for _, want := range []string{"RKEY", "TITLE", "1", "Fix bug", "2", "Add feature"} {
			if !strings.Contains(out, want) {
				t.Errorf("output missing %q:\n%s", want, out)
			}
		}
		if strings.ContainsAny(out, "│─╭╮╰╯├┤┬┴┼") {
			t.Errorf("piped output should have no border glyphs:\n%s", out)
		}
	})

	t.Run("tty has a header separator", func(t *testing.T) {
		termui.IsTerminal = func(io.Writer) bool { return true }
		var buf bytes.Buffer
		termui.RenderTable(&buf, header, rows, "")
		out := buf.String()

		for _, want := range []string{"RKEY", "TITLE", "1", "Fix bug", "2", "Add feature"} {
			if !strings.Contains(out, want) {
				t.Errorf("output missing %q:\n%s", want, out)
			}
		}
		if !strings.HasPrefix(out, "\n") {
			t.Errorf("tty output should have top padding before headers:\n%q", out)
		}
		if !strings.Contains(out, "─") {
			t.Errorf("tty output should have a header separator:\n%s", out)
		}
		if strings.ContainsAny(out, "│╭╮╰╯") {
			t.Errorf("tty output should not have an outer border:\n%s", out)
		}
	})

	t.Run("tty with unknown width renders natural", func(t *testing.T) {
		termui.IsTerminal = func(io.Writer) bool { return true }
		termui.TerminalWidth = func(io.Writer) int { return 0 }

		longRows := [][]string{
			{"3jz7x", "Fix leak in the resolver cache layer"},
		}
		var buf bytes.Buffer
		termui.RenderTable(&buf, []string{"RKEY", "TITLE"}, longRows, "")
		out := buf.String()

		if !strings.Contains(out, "Fix leak in the resolver cache layer") {
			t.Errorf("natural render should not truncate:\n%s", out)
		}
		if strings.Contains(out, "…") {
			t.Errorf("natural render should not truncate:\n%s", out)
		}
		if strings.ContainsAny(out, "│╭╮╰╯") {
			t.Errorf("tty output should not have an outer border:\n%s", out)
		}
	})

	t.Run("narrow terminal shrinks to fit", func(t *testing.T) {
		termui.IsTerminal = func(io.Writer) bool { return true }
		const cols = 40
		termui.TerminalWidth = func(io.Writer) int { return cols }

		narrowRows := [][]string{
			{"3jz7x", "Fix leak in the resolver cache layer"},
			{"3k2ab", "Support --json output for repo list command"},
		}
		var buf bytes.Buffer
		termui.RenderTable(&buf, []string{"RKEY", "TITLE"}, narrowRows, "")
		out := buf.String()

		if !strings.Contains(out, "…") {
			t.Errorf("narrow output should truncate with …:\n%s", out)
		}
		for i, line := range strings.Split(strings.TrimRight(out, "\n"), "\n") {
			if w := lipgloss.Width(line); w > cols {
				t.Errorf("line %d is %d cols wide (max %d):\n%s", i, w, cols, line)
			}
		}
	})

	t.Run("untrusted ANSI in cells is stripped while explicit preStyled cells keep styles", func(t *testing.T) {
		termui.IsTerminal = func(io.Writer) bool { return true }
		termui.TerminalWidth = func(io.Writer) int { return 100 }

		t.Setenv("NO_COLOR", "1")
		t.Setenv("TERM", "xterm-256color")
		var noColorBuf bytes.Buffer
		renderPipelineWorkflows(&noColorBuf, []backend.PipelineWorkflow{{
			Name:   "test.yml",
			Status: "failed",
			Error:  "boom\x1b[31m\x1b]8;;https://evil.example\x07",
		}})
		if strings.Contains(noColorBuf.String(), "\x1b") {
			t.Fatalf("NO_COLOR workflow table leaked ANSI escape: %q", noColorBuf.String())
		}
		if !strings.Contains(noColorBuf.String(), "boom") {
			t.Fatalf("workflow error missing sanitized text:\n%s", noColorBuf.String())
		}

		t.Setenv("NO_COLOR", "")
		var colorBuf bytes.Buffer
		RenderPipelineList(&colorBuf, []backend.Pipeline{{
			ID:        "3n4abc",
			Commit:    "abcdef123456",
			Trigger:   map[string]any{"$type": "org.tangled.event.push", "ref": "refs/heads/main\x1b[31m"},
			Workflows: []backend.PipelineWorkflow{{Name: "test.yml", Status: "success"}},
			CreatedAt: "2026-12-15T00:00:00Z",
		}})
		out := colorBuf.String()
		if !strings.Contains(out, "\x1b[") || !strings.Contains(out, "✓ 1 passed") {
			t.Fatalf("color pipeline list lost locally styled status:\n%q", out)
		}
		if strings.Contains(out, "refs/heads/main\x1b[31m") {
			t.Fatalf("remote trigger retained injected ANSI escape:\n%q", out)
		}
	})
}

type fakeSecretPreflightService struct {
	targetCalls int
	addCalls    int
	deleteCalls int
}

func (f *fakeSecretPreflightService) TargetFromCWD(context.Context) (backend.Target, error) {
	f.targetCalls++
	return backend.Target{Handle: "aly.gg", Repo: "tg"}, nil
}

func (f *fakeSecretPreflightService) AddSecret(context.Context, backend.Target, string, string) (*backend.SecretAddResult, error) {
	f.addCalls++
	return &backend.SecretAddResult{Key: "FAKE_KEY"}, nil
}

func (f *fakeSecretPreflightService) DeleteSecret(context.Context, backend.Target, string) (*backend.SecretDeleteResult, error) {
	f.deleteCalls++
	return &backend.SecretDeleteResult{Key: "FAKE_KEY"}, nil
}

type failOnReadReader struct {
	reads int
}

func (r *failOnReadReader) Read([]byte) (int, error) {
	r.reads++
	return 0, errors.New("stdin must not be read when template preflight fails")
}

func TestSecretMutationsPreflightBeforeInputOrWrite(t *testing.T) {
	t.Run("secret add rejects bad -T before reading stdin or calling AddSecret", func(t *testing.T) {
		svc := &fakeSecretPreflightService{}
		cmd := newSecretAddCommand(svc)
		cmd.Flags().Bool("json", false, "")
		cmd.Flags().Bool("markdown", false, "")
		cmd.Flags().StringP("template", "T", "", "")
		cmd.SetContext(termui.WithTemplateRuntime(context.Background(), termui.TemplateRuntime{Config: termui.TemplateConfig{Default: "default"}}))
		in := &failOnReadReader{}
		cmd.SetIn(in)
		cmd.SetOut(&bytes.Buffer{})
		cmd.SetErr(&bytes.Buffer{})
		cmd.SetArgs([]string{"-R", "aly.gg/tg", "-T", "no_such_field", "FAKE_KEY"})

		err := cmd.Execute()
		if err == nil || !strings.Contains(err.Error(), "no_such_field") {
			t.Fatalf("secret add bad -T error = %v, want no_such_field", err)
		}
		if in.reads != 0 {
			t.Fatalf("stdin reads = %d, want 0", in.reads)
		}
		if svc.targetCalls != 0 || svc.addCalls != 0 {
			t.Fatalf("secret add service calls = (target=%d, add=%d), want (0, 0)", svc.targetCalls, svc.addCalls)
		}
	})

	t.Run("secret add renders valid -T template with fake service", func(t *testing.T) {
		svc := &fakeSecretPreflightService{}
		cmd := newSecretAddCommand(svc)
		cmd.Flags().Bool("json", false, "")
		cmd.Flags().Bool("markdown", false, "")
		cmd.Flags().StringP("template", "T", "", "")
		cmd.SetContext(termui.WithTemplateRuntime(context.Background(), termui.TemplateRuntime{Config: termui.TemplateConfig{Default: "default"}}))
		var out bytes.Buffer
		cmd.SetIn(strings.NewReader("fake-value\n"))
		cmd.SetOut(&out)
		cmd.SetErr(&bytes.Buffer{})
		cmd.SetArgs([]string{"-R", "aly.gg/tg", "-T", `key`, "FAKE_KEY"})

		if err := cmd.Execute(); err != nil {
			t.Fatalf("secret add valid -T error = %v", err)
		}
		if svc.addCalls != 1 || out.String() != "FAKE_KEY\n" {
			t.Fatalf("secret add valid -T = (calls=%d, out=%q), want (1, \"FAKE_KEY\\n\")", svc.addCalls, out.String())
		}
	})

	t.Run("secret delete rejects bad -T before calling DeleteSecret", func(t *testing.T) {
		svc := &fakeSecretPreflightService{}
		cmd := newSecretDeleteCommand(svc)
		cmd.Flags().Bool("json", false, "")
		cmd.Flags().Bool("markdown", false, "")
		cmd.Flags().StringP("template", "T", "", "")
		cmd.SetContext(termui.WithTemplateRuntime(context.Background(), termui.TemplateRuntime{Config: termui.TemplateConfig{Default: "default"}}))
		cmd.SetOut(&bytes.Buffer{})
		cmd.SetErr(&bytes.Buffer{})
		cmd.SetArgs([]string{"-R", "aly.gg/tg", "-T", "no_such_field", "FAKE_KEY"})

		err := cmd.Execute()
		if err == nil || !strings.Contains(err.Error(), "no_such_field") {
			t.Fatalf("secret delete bad -T error = %v, want no_such_field", err)
		}
		if svc.targetCalls != 0 || svc.deleteCalls != 0 {
			t.Fatalf("secret delete service calls = (target=%d, delete=%d), want (0, 0)", svc.targetCalls, svc.deleteCalls)
		}
	})
}

type fakeTicketLabelService struct {
	issueCalls int
	pullCalls  int
}

func (f *fakeTicketLabelService) TargetFromCWD(context.Context) (backend.Target, error) {
	return backend.Target{Handle: "aly.gg", Repo: "tg"}, nil
}

func (*fakeTicketLabelService) ViewIssue(context.Context, backend.Target, string, ...app.ViewOptions) (*backend.ViewResult, error) {
	return &backend.ViewResult{}, nil
}

func (*fakeTicketLabelService) ViewPull(context.Context, backend.Target, string, ...app.ViewOptions) (*backend.ViewResult, error) {
	return &backend.ViewResult{}, nil
}

func (f *fakeTicketLabelService) EditIssue(context.Context, app.EditTicketInput) (*backend.UpdatedRecordResult, error) {
	f.issueCalls++
	return &backend.UpdatedRecordResult{Rkey: "12", URI: "at://did:plc:aly/sh.tangled.repo.issue/12", CID: "bafycid"}, nil
}

func (f *fakeTicketLabelService) EditPull(context.Context, app.EditTicketInput) (*backend.UpdatedRecordResult, error) {
	f.pullCalls++
	return &backend.UpdatedRecordResult{Rkey: "160", URI: "at://did:plc:aly/sh.tangled.repo.pull/160", CID: "bafycid"}, nil
}

func TestTicketLabelPreflightAndWriteMetadata(t *testing.T) {
	run := func(t *testing.T, cmd *cobra.Command, args []string) (string, error) {
		t.Helper()
		cmd.Flags().Bool("json", false, "")
		cmd.Flags().Bool("markdown", false, "")
		cmd.Flags().StringP("template", "T", "", "")
		cmd.SetContext(termui.WithTemplateRuntime(context.Background(), termui.TemplateRuntime{Config: termui.TemplateConfig{Default: "default"}}))
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&bytes.Buffer{})
		cmd.SetArgs(args)
		err := cmd.Execute()
		return out.String(), err
	}

	t.Run("issue label preflight rejects bad -T before EditIssue", func(t *testing.T) {
		svc := &fakeTicketLabelService{}
		_, err := run(t, NewIssueLabelCommand(svc), []string{"-R", "aly.gg/tg", "-T", "bogus_field", "12", "bug"})
		if err == nil || !strings.Contains(err.Error(), "bogus_field") {
			t.Fatalf("issue label bad -T error = %v, want bogus_field", err)
		}
		if svc.issueCalls != 0 {
			t.Fatalf("EditIssue calls = %d, want 0", svc.issueCalls)
		}
	})

	t.Run("issue label populates write metadata", func(t *testing.T) {
		svc := &fakeTicketLabelService{}
		out, err := run(t, NewIssueLabelCommand(svc), []string{"-R", "aly.gg/tg", "-T", `kind ++ "|" ++ action ++ "|" ++ repo ++ "|" ++ id.key()`, "12", "bug"})
		if err != nil {
			t.Fatalf("issue label valid -T error = %v", err)
		}
		if svc.issueCalls != 1 || out != "issue|edited|aly.gg/tg|12\n" {
			t.Fatalf("issue label output = %q (calls=%d), want issue|edited|aly.gg/tg|12", out, svc.issueCalls)
		}
	})

	t.Run("pr label preflight and write metadata", func(t *testing.T) {
		svc := &fakeTicketLabelService{}
		if _, err := run(t, NewPRLabelCommand(svc), []string{"-R", "aly.gg/tg", "-T", "bogus_field", "160", "enhancement"}); err == nil || !strings.Contains(err.Error(), "bogus_field") {
			t.Fatalf("pr label bad -T error = %v, want bogus_field", err)
		}
		if svc.pullCalls != 0 {
			t.Fatalf("EditPull calls after bad -T = %d, want 0", svc.pullCalls)
		}
		out, err := run(t, NewPRLabelCommand(svc), []string{"-R", "aly.gg/tg", "-T", `kind ++ "|" ++ action ++ "|" ++ repo ++ "|" ++ id.key()`, "160", "enhancement"})
		if err != nil {
			t.Fatalf("pr label valid -T error = %v", err)
		}
		if svc.pullCalls != 1 || out != "pull request|edited|aly.gg/tg|160\n" {
			t.Fatalf("pr label output = %q (calls=%d), want pull request|edited|aly.gg/tg|160", out, svc.pullCalls)
		}
	})
}

func TestHyperlinksModePoliciesAndValidation(t *testing.T) {
	origTerm := termui.IsTerminal
	prev := termui.GetTerminalConfig()
	t.Cleanup(func() {
		termui.IsTerminal = origTerm
		termui.SetTerminalConfig(prev)
	})

	const testURL = "https://tangled.org/aly.gg/tg"

	t.Run("hyperlinks always emits OSC 8 on pipe without SGR when color is never", func(t *testing.T) {
		termui.IsTerminal = func(io.Writer) bool { return false }
		termui.SetTerminalConfig(termui.TerminalConfig{Color: termui.ColorNever, Hyperlinks: termui.HyperlinksAlways})

		theme := termui.ThemeFor(&bytes.Buffer{})
		got := termui.RenderHyperlink(theme, testURL)
		if !strings.Contains(got, ansi.SetHyperlink(testURL)) {
			t.Fatalf("hyperlinks=always missing OSC 8 escape: %q", got)
		}
		if strings.Contains(got, "\x1b[") {
			t.Fatalf("color=never hyperlinks=always emitted SGR color escape: %q", got)
		}
		if ansi.Strip(got) != testURL {
			t.Fatalf("stripped hyperlink = %q, want %q", ansi.Strip(got), testURL)
		}
	})

	t.Run("hyperlinks never suppresses OSC 8 even on color TTY", func(t *testing.T) {
		termui.IsTerminal = func(io.Writer) bool { return true }
		t.Setenv("NO_COLOR", "")
		t.Setenv("TERM", "xterm-256color")
		termui.SetTerminalConfig(termui.TerminalConfig{Color: termui.ColorAuto, Hyperlinks: termui.HyperlinksNever})

		theme := termui.ThemeFor(&bytes.Buffer{})
		got := termui.RenderHyperlink(theme, testURL)
		if strings.Contains(got, "\x1b]8;") {
			t.Fatalf("hyperlinks=never emitted OSC 8 escape: %q", got)
		}
		if !strings.Contains(got, "\x1b[") {
			t.Fatalf("expected color styling to remain enabled when hyperlinks=never: %q", got)
		}
	})

	t.Run("non-http or control-char URLs are never wrapped in OSC 8", func(t *testing.T) {
		termui.IsTerminal = func(io.Writer) bool { return true }
		termui.SetTerminalConfig(termui.TerminalConfig{Color: termui.ColorNever, Hyperlinks: termui.HyperlinksAlways})
		theme := termui.ThemeFor(&bytes.Buffer{})
		for _, bad := range []string{"javascript:alert(1)", "file:///etc/passwd", "https://example.com/\x07bad"} {
			if got := termui.RenderHyperlink(theme, bad); strings.Contains(got, "\x1b]8;") {
				t.Errorf("renderHyperlink(%q) emitted OSC 8 escape: %q", bad, got)
			}
		}
	})

	t.Run("piped actor and repo views preserve OSC 8 links under hyperlinks=always color=never", func(t *testing.T) {
		termui.IsTerminal = func(io.Writer) bool { return false }
		termui.SetTerminalConfig(termui.TerminalConfig{Color: termui.ColorNever, Hyperlinks: termui.HyperlinksAlways})

		var actorBuf bytes.Buffer
		renderActorProfile(&actorBuf, &backend.ActorProfileResult{
			DID:        "did:plc:alice",
			Handle:     "alice.example",
			HasProfile: true,
			Links:      []string{"https://alice.example"},
		})
		if !strings.Contains(actorBuf.String(), ansi.SetHyperlink("https://alice.example")) {
			t.Fatalf("piped actor profile missing OSC 8 link under hyperlinks=always:\n%q", actorBuf.String())
		}
		if strings.Contains(actorBuf.String(), "\x1b[") {
			t.Fatalf("piped actor profile emitted SGR escape under color=never:\n%q", actorBuf.String())
		}
		if !strings.Contains(actorBuf.String(), "DID:") {
			t.Fatalf("piped actor profile should keep plain key/value layout:\n%s", actorBuf.String())
		}

		var repoBuf bytes.Buffer
		renderRepoViewDetail(&repoBuf, &backend.RepoItem{
			Name:    "tg",
			URI:     "at://did:plc:repo/org.tangled.repo.manifest/self",
			Author:  "aly.gg",
			Website: "https://tg.aly.codes",
			Source:  &backend.RepoSource{Kind: "external", URL: "https://example.com/upstream"},
		}, "", "https://forge.example/base/aly.gg/tg", nil)
		if !strings.Contains(repoBuf.String(), ansi.SetHyperlink("https://tg.aly.codes")) {
			t.Fatalf("piped repo view missing website OSC 8 link under hyperlinks=always:\n%q", repoBuf.String())
		}
		if !strings.Contains(repoBuf.String(), ansi.SetHyperlink("https://example.com/upstream")) {
			t.Fatalf("piped repo view missing source URL OSC 8 link under hyperlinks=always:\n%q", repoBuf.String())
		}
		if strings.Contains(repoBuf.String(), "\x1b[") {
			t.Fatalf("piped repo view emitted SGR escape under color=never:\n%q", repoBuf.String())
		}
		if !strings.Contains(repoBuf.String(), "Name:") || !strings.Contains(repoBuf.String(), "at://did:plc:repo/") || strings.Contains(repoBuf.String(), "forge.example") {
			t.Fatalf("piped repo view should keep plain key/value layout:\n%s", repoBuf.String())
		}
	})

	t.Run("repo view hyperlinks website when enabled", func(t *testing.T) {
		termui.IsTerminal = func(io.Writer) bool { return true }
		t.Setenv("NO_COLOR", "")
		t.Setenv("TERM", "xterm-256color")
		termui.SetTerminalConfig(termui.TerminalConfig{Color: termui.ColorAuto, Hyperlinks: termui.HyperlinksAuto})

		var buf bytes.Buffer
		renderRepoViewDetail(&buf, &backend.RepoItem{
			Name:    "tg",
			URI:     "at://did:plc:repo/org.tangled.repo.manifest/self",
			Author:  "aly.gg",
			Website: "https://tg.aly.codes",
		}, "", "https://forge.example/base/aly.gg/tg", nil)
		if !strings.Contains(buf.String(), ansi.SetHyperlink("https://forge.example/base/aly.gg/tg")) || strings.Contains(buf.String(), "at://") {
			t.Fatalf("repo view should link the repository page: %q", buf.String())
		}
		if !strings.Contains(buf.String(), ansi.SetHyperlink("https://tg.aly.codes")) {
			t.Fatalf("repo view website missing OSC 8 hyperlink:\n%q", buf.String())
		}
	})
}

func TestRenderPatchDiffColorizationPreservesBytes(t *testing.T) {
	origTerm := termui.IsTerminal
	prev := termui.GetTerminalConfig()
	t.Cleanup(func() {
		termui.IsTerminal = origTerm
		termui.SetTerminalConfig(prev)
	})

	patch := "diff --git a/a.txt b/a.txt\r\n--- a/a.txt\n+++ b/a.txt\n@@ -1,2 +1,2 @@\n-old\n+new\n context"

	t.Run("piped default writes exact raw bytes", func(t *testing.T) {
		termui.IsTerminal = func(io.Writer) bool { return false }
		termui.SetTerminalConfig(termui.DefaultTerminalConfig())
		var buf bytes.Buffer
		if err := renderPatchDiff(&buf, []byte(patch)); err != nil {
			t.Fatal(err)
		}
		if buf.String() != patch {
			t.Fatalf("piped diff altered bytes:\ngot:  %q\nwant: %q", buf.String(), patch)
		}
	})

	t.Run("color always highlights diff lines and strips back identically", func(t *testing.T) {
		termui.IsTerminal = func(io.Writer) bool { return false }
		termui.SetTerminalConfig(termui.TerminalConfig{Color: termui.ColorAlways})
		var buf bytes.Buffer
		if err := renderPatchDiff(&buf, []byte(patch)); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(buf.String(), "\x1b[") {
			t.Fatalf("colorized diff missing ANSI escapes: %q", buf.String())
		}
		if stripped := ansi.Strip(buf.String()); stripped != patch {
			t.Fatalf("stripped colorized diff differs from raw patch:\ngot:  %q\nwant: %q", stripped, patch)
		}
	})

	t.Run("hunk content starting with +++ or --- uses added/removed styles, not header style", func(t *testing.T) {
		termui.IsTerminal = func(io.Writer) bool { return false }
		termui.SetTerminalConfig(termui.TerminalConfig{
			Color: termui.ColorAlways,
			Colors: map[string]termui.StyleSpec{
				"diff header":  {Fg: termui.StyleColor{Set: true, Color: termui.NamedANSIColors["yellow"]}},
				"diff added":   {Fg: termui.StyleColor{Set: true, Color: termui.NamedANSIColors["green"]}},
				"diff removed": {Fg: termui.StyleColor{Set: true, Color: termui.NamedANSIColors["red"]}},
			},
		})
		hunkPatch := "diff --git a/doc.md b/doc.md\n--- a/doc.md\n+++ b/doc.md\n@@ -1,2 +1,2 @@\n--- old rule\n+++ new rule\n keep\n"
		var buf bytes.Buffer
		if err := renderPatchDiff(&buf, []byte(hunkPatch)); err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(strings.TrimSuffix(buf.String(), "\n"), "\n")
		if len(lines) != 7 {
			t.Fatalf("expected 7 lines, got %d: %q", len(lines), buf.String())
		}
		theme := termui.NewTheme(termui.DetectTerminalCaps(&buf))
		if lines[1] != theme.DiffHeader.Render("--- a/doc.md") {
			t.Errorf("file header --- styled as %q, want %q", lines[1], theme.DiffHeader.Render("--- a/doc.md"))
		}
		if lines[2] != theme.DiffHeader.Render("+++ b/doc.md") {
			t.Errorf("file header +++ styled as %q, want %q", lines[2], theme.DiffHeader.Render("+++ b/doc.md"))
		}
		if lines[4] != theme.DiffRemoved.Render("--- old rule") {
			t.Errorf("hunk removed line --- styled as %q, want %q", lines[4], theme.DiffRemoved.Render("--- old rule"))
		}
		if lines[5] != theme.DiffAdded.Render("+++ new rule") {
			t.Errorf("hunk added line +++ styled as %q, want %q", lines[5], theme.DiffAdded.Render("+++ new rule"))
		}
		if stripped := ansi.Strip(buf.String()); stripped != hunkPatch {
			t.Fatalf("stripped diff mismatch:\ngot:  %q\nwant: %q", stripped, hunkPatch)
		}
	})

	t.Run("tabbed diff lines preserve literal tabs with default and overridden styles", func(t *testing.T) {
		termui.IsTerminal = func(io.Writer) bool { return false }
		tabPatch := "diff --git a/main.go b/main.go\n" +
			"--- a/main.go\t2026-01-01 00:00:00 +0000\n" +
			"+++ b/main.go\t2026-01-01 00:00:01 +0000\n" +
			"@@ -1,3 +1,3 @@\tfunc main()\n" +
			"-\t\"fmt\"\n" +
			"+\t\"errors\"\n" +
			" \t\"io\"\n"
		for _, tc := range []struct {
			name string
			cfg  termui.TerminalConfig
		}{
			{
				name: "default diff styles",
				cfg:  termui.TerminalConfig{Color: termui.ColorAlways},
			},
			{
				name: "overridden diff styles",
				cfg: termui.TerminalConfig{
					Color: termui.ColorAlways,
					Colors: map[string]termui.StyleSpec{
						"diff header":  {Fg: termui.StyleColor{Set: true, Color: termui.NamedANSIColors["yellow"]}},
						"diff hunk":    {Fg: termui.StyleColor{Set: true, Color: termui.NamedANSIColors["cyan"]}},
						"diff added":   {Fg: termui.StyleColor{Set: true, Color: termui.NamedANSIColors["green"]}},
						"diff removed": {Fg: termui.StyleColor{Set: true, Color: termui.NamedANSIColors["red"]}},
					},
				},
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				termui.SetTerminalConfig(tc.cfg)
				var buf bytes.Buffer
				if err := renderPatchDiff(&buf, []byte(tabPatch)); err != nil {
					t.Fatal(err)
				}
				if !strings.Contains(buf.String(), "\x1b[") {
					t.Fatalf("colorized tabbed diff missing ANSI escapes: %q", buf.String())
				}
				if stripped := ansi.Strip(buf.String()); stripped != tabPatch {
					t.Fatalf("stripped colorized tabbed diff differs from raw patch:\ngot:  %q\nwant: %q", stripped, tabPatch)
				}
				if gotTabs, wantTabs := strings.Count(buf.String(), "\t"), strings.Count(tabPatch, "\t"); gotTabs != wantTabs {
					t.Fatalf("tab count changed: got %d, want %d\noutput: %q", gotTabs, wantTabs, buf.String())
				}
			})
		}
	})
}

func TestPullChecksKeepHistoricalFailureBelowCurrentSummary(t *testing.T) {
	oldTerm, oldWidth := termui.IsTerminal, termui.TerminalWidth
	t.Cleanup(func() { termui.IsTerminal, termui.TerminalWidth = oldTerm, oldWidth })
	termui.IsTerminal = func(io.Writer) bool { return true }
	termui.TerminalWidth = func(io.Writer) int { return 80 }
	t.Setenv("NO_COLOR", "1")
	view := &backend.ViewResult{Rkey: "163", Title: "Title", Head: "abcdef01234", Body: "Review body", Pipelines: []backend.Pipeline{
		{ID: "previous", Commit: "abcdef09999", Workflows: []backend.PipelineWorkflow{{Name: "test.yml", Status: "failed"}}},
		{ID: "current", Commit: "abcdef01234", Workflows: []backend.PipelineWorkflow{{Name: "test.yml", Status: "success"}}},
	}}
	var out bytes.Buffer
	renderPRView(&out, view, nil, true, false)
	top, history, found := strings.Cut(out.String(), view.Body)
	if !found || !strings.Contains(top, "1 passed") || strings.Contains(top, "failed") || !strings.Contains(history, "test.yml") || !strings.Contains(history, "previous") {
		t.Fatalf("unexpected check history:\n%s", out.String())
	}
	view.Pipelines = view.Pipelines[:1]
	out.Reset()
	renderPRView(&out, view, nil, true, false)
	top, _, _ = strings.Cut(out.String(), view.Body)
	if !strings.Contains(top, "No pipeline for this head") {
		t.Fatalf("wrong result on missing head: %s", top)
	}
}

func TestPullChecksAndFailuresAtSplitWidth(t *testing.T) {
	oldTerm, oldWidth := termui.IsTerminal, termui.TerminalWidth
	t.Cleanup(func() { termui.IsTerminal, termui.TerminalWidth = oldTerm, oldWidth })
	termui.IsTerminal = func(io.Writer) bool { return true }
	termui.TerminalWidth = func(io.Writer) int { return 44 }
	t.Setenv("NO_COLOR", "1")
	run := backend.Pipeline{
		ID: "3n4xud2vmn722", Commit: "a0c2a83", CreatedAt: "2026-12-18T18:00:00Z",
		Workflows: []backend.PipelineWorkflow{
			{Name: "test.yml", Status: "failed", Error: "public repo: authority temporarily unavailable: repo not found"},
			{Name: "build.yml", Status: "success"},
		},
	}
	var out bytes.Buffer
	renderPipelineTable(&out, []backend.Pipeline{run}, true)
	for _, want := range []string{"COMMIT", "STATUS", run.ID, run.Commit, "1 failed"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("missing %q in checks:\n%s", want, out.String())
		}
	}
	out.Reset()
	renderPipelineWorkflows(&out, run.Workflows)
	before, _, ok := strings.Cut(out.String(), "WORKFLOW")
	if !ok || !strings.Contains(strings.Join(strings.Fields(before), " "), run.Workflows[0].Error) {
		t.Fatalf("missing failure before table:\n%s", out.String())
	}
}

func TestRepositoryIdentityAndDescription(t *testing.T) {
	oldTerm, oldWidth := termui.IsTerminal, termui.TerminalWidth
	t.Cleanup(func() { termui.IsTerminal, termui.TerminalWidth = oldTerm, oldWidth })
	termui.IsTerminal = func(io.Writer) bool { return true }
	termui.TerminalWidth = func(io.Writer) int { return 44 }
	t.Setenv("NO_COLOR", "1")
	item := backend.RepoItem{Author: "aly.gg", Name: "tg", Description: "A terminal client\nfor Tangled with a \x1b[31mlong description.", Knot: "knot1.tangled.sh"}
	var out bytes.Buffer
	renderRepoViewDetail(&out, &item, "", "https://tangled.org/aly.gg/tg", nil)
	header, _, ok := strings.Cut(out.String(), "Knot:")
	text := strings.Join(strings.Fields(strings.ReplaceAll(header, "┃", " ")), " ")
	if !ok || text != "aly.gg/tg A terminal client for Tangled with a long description." {
		t.Fatalf("unexpected repo heading:\n%s", out.String())
	}
	for line := range strings.SplitSeq(out.String(), "\n") {
		if lipgloss.Width(line) > 44 {
			t.Errorf("oversized line: %q", line)
		}
	}
	item.Description = ""
	item.Name = "aly.gg/tg"
	for _, search := range []bool{true, false} {
		out.Reset()
		renderRepoTable(&out, []backend.RepoItem{item}, search)
		if !strings.Contains(out.String(), "aly.gg/tg") || strings.Contains(out.String(), "aly.gg/aly.gg/") || !strings.Contains(out.String(), "—") {
			t.Fatalf("unexpected repository table: %s", out.String())
		}
	}
}

func TestCheckColumnsStayPutOnSuccess(t *testing.T) {
	oldTerm, oldWidth := termui.IsTerminal, termui.TerminalWidth
	t.Cleanup(func() { termui.IsTerminal, termui.TerminalWidth = oldTerm, oldWidth })
	termui.IsTerminal = func(io.Writer) bool { return true }
	termui.TerminalWidth = func(io.Writer) int { return 80 }
	t.Setenv("NO_COLOR", "1")
	for _, status := range []string{"success", "failed"} {
		var out bytes.Buffer
		renderPipelineTable(&out, []backend.Pipeline{{ID: "3n4xud2vmn722", Commit: "a0c2a83", Workflows: []backend.PipelineWorkflow{{Name: "test.yml", Status: status}}}}, true)
		fields := strings.Fields(out.String())
		if len(fields) < 5 || strings.Join(fields[:5], " ") != "ID COMMIT STATUS FAILED CREATED" || strings.Contains(out.String(), "test.yml") != (status == "failed") {
			t.Fatalf("unexpected check table: %s", out.String())
		}
	}
}

func TestTerminalColumnOrderAndPipeCompatibility(t *testing.T) {
	oldTerm, oldWidth := termui.IsTerminal, termui.TerminalWidth
	t.Cleanup(func() { termui.IsTerminal, termui.TerminalWidth = oldTerm, oldWidth })
	termui.TerminalWidth = func(io.Writer) int { return 160 }
	t.Setenv("NO_COLOR", "1")
	for _, tc := range []struct {
		name, terminal, pipe string
		render               func(io.Writer)
	}{
		{"accounts", "HANDLE ACTIVE DID METHOD", "ACTIVE HANDLE DID METHOD", func(w io.Writer) {
			renderAuthAccountList(w, []backend.AuthAccountResult{{Handle: "aly.gg", Active: true, DID: "did:web:aly.gg", Method: "oauth"}})
		}},
		{"remotes", "REMOTE DEFAULT REPOSITORY HOST", "DEFAULT REMOTE REPOSITORY HOST", func(w io.Writer) {
			renderRepoDefaultRemote(w, &backend.RepoDefaultRemoteResult{Candidates: []backend.RepoDefaultRemoteCandidate{{Remote: "origin", Preferred: true, Target: "aly.gg/tg", Host: "tangled.org"}}})
		}},
		{"repositories", "NAME DESCRIPTION KNOT CREATED", "NAME KNOT DESCRIPTION CREATED", func(w io.Writer) {
			renderRepoList(w, []backend.RepoItem{{Name: "tg", Description: "Forge", Knot: "knot1.tangled.sh"}})
		}},
		{"artifacts", "ID NAME AUTHOR TAG COMMIT SIZE CREATED", "ID NAME TAG COMMIT SIZE AUTHOR CREATED", func(w io.Writer) {
			renderArtifactList(w, []backend.Artifact{{Name: "build", Author: backend.Author{Handle: "aly.gg"}}}, "empty")
		}},
		{"history", "CHANGE EDITOR CID ATTESTATION CREATED", "CHANGE EDITOR CREATED CID ATTESTATION", func(w io.Writer) {
			renderRecordHistory(w, &backend.RecordHistoryResult{Versions: []backend.RecordHistoryEntry{{Editor: "aly.gg"}}})
		}},
		{"commit status", "ID COMMIT STATUS CREATED", "COMMIT PIPELINE STATUS WORKFLOWS CREATED", func(w io.Writer) {
			renderPipelineStatuses(w, &backend.PipelineStatusesResult{Items: []backend.PipelineCommitStatus{{Commit: "a0c2a83", State: "failed", Pipeline: &backend.Pipeline{ID: "3n4xud2vmn722"}}}})
		}},
		{"pipeline list", "ID COMMIT STATUS TRIGGER CREATED", "ID COMMIT TRIGGER STATUS CREATED", func(w io.Writer) {
			RenderPipelineList(w, []backend.Pipeline{{ID: "3n4xud2vmn722", Commit: "a0c2a83"}})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, tty := range []bool{true, false} {
				termui.IsTerminal = func(io.Writer) bool { return tty }
				want := tc.pipe
				if tty {
					want = tc.terminal
				}
				var out bytes.Buffer
				tc.render(&out)
				head, _, _ := strings.Cut(strings.TrimSpace(ansi.Strip(out.String())), "\n")
				if strings.Join(strings.Fields(head), " ") != want {
					t.Errorf("tty=%v, want %q, got %q", tty, want, head)
				}
			}
		})
	}
}

func TestRepoViewURLUsesConfiguredWebBase(t *testing.T) {
	service := new(app.Service)
	if err := service.SetWebURL("https://forge.example/base/"); err != nil {
		t.Fatal(err)
	}
	item := &backend.RepoItem{Author: "aly.gg", Name: "demo project"}
	if got := repoViewURL(service, item); got != "https://forge.example/base/aly.gg/demo%20project" {
		t.Fatalf("repository URL = %q", got)
	}
	item.Author = ""
	if got := repoViewURL(service, item); got != "" {
		t.Fatalf("unexpected URL without owner: %q", got)
	}
}
