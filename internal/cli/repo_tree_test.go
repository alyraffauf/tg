package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"charm.land/lipgloss/v2"

	"github.com/alyraffauf/tg/internal/app"
)

func TestFormatByteSize(t *testing.T) {
	tests := []struct {
		size int64
		want string
	}{
		{size: -1, want: "0 B"},
		{size: 0, want: "0 B"},
		{size: 34, want: "34 B"},
		{size: 1023, want: "1023 B"},
		{size: 1024, want: "1.0 KB"},
		{size: 4095, want: "4.0 KB"},
		{size: 34967, want: "34.1 KB"},
		{size: 150 * 1024, want: "150 KB"},
		{size: 5 * 1024 * 1024, want: "5.0 MB"},
	}
	for _, tt := range tests {
		if got := formatByteSize(tt.size); got != tt.want {
			t.Errorf("formatByteSize(%d) = %q, want %q", tt.size, got, tt.want)
		}
	}
}

func TestRelativeTime(t *testing.T) {
	origNow := nowFunc
	t.Cleanup(func() { nowFunc = origNow })
	anchor := time.Date(2026, 12, 15, 15, 0, 0, 0, time.UTC)
	nowFunc = func() time.Time { return anchor }

	tests := []struct {
		ts   string
		want string
	}{
		{ts: "", want: ""},
		{ts: anchor.Add(-20 * time.Second).Format(time.RFC3339), want: "just now"},
		{ts: anchor.Add(-12 * time.Minute).Format(time.RFC3339), want: "12m ago"},
		{ts: anchor.Add(-5 * time.Hour).Format(time.RFC3339), want: "5h ago"},
		{ts: anchor.Add(-3 * 24 * time.Hour).Format(time.RFC3339), want: "3d ago"},
		{ts: anchor.Add(-28 * 24 * time.Hour).Format(time.RFC3339), want: "4w ago"},
		{ts: anchor.Add(-150 * 24 * time.Hour).Format(time.RFC3339), want: "5mo ago"},
		{ts: anchor.Add(-400 * 24 * time.Hour).Format(time.RFC3339), want: "1y ago"},
		{ts: "not-a-timestamp", want: "not-a-timestamp"},
		{ts: "bad-date\x1b[31m\x07", want: "bad-date"},
	}
	for _, tt := range tests {
		if got := relativeTime(tt.ts); got != tt.want {
			t.Errorf("relativeTime(%q) = %q, want %q", tt.ts, got, tt.want)
		}
	}
}

func TestRenderGitTreeInteractiveWidths(t *testing.T) {
	origTerm := isTerminal
	origWidth := terminalWidth
	origNow := nowFunc
	t.Cleanup(func() {
		isTerminal = origTerm
		terminalWidth = origWidth
		nowFunc = origNow
	})
	nowFunc = func() time.Time { return time.Date(2026, 12, 15, 15, 0, 0, 0, time.UTC) }
	isTerminal = func(io.Writer) bool { return true }
	t.Setenv("NO_COLOR", "")
	t.Setenv("TERM", "xterm-256color")

	tree := &app.GitTreeResult{
		Repo:   "did:plc:repo",
		Source: "knot",
		Ref:    "master",
		Path:   "internal/cli",
		Entries: []app.GitTreeEntry{
			{
				Name: "README.md\x1b[31m", Kind: "file", Size: 4106,
				LastCommit: &app.GitCommitSummary{
					OID:       "66d850e7bed51234567890",
					Subject:   "docs: document remote git reads and direct knot mode",
					Committer: app.GitSignature{When: "2026-12-13T15:00:00Z"},
				},
			},
			{
				Name: "submod", Kind: "submodule", Size: 0,
				LastCommit: &app.GitCommitSummary{
					OID:       "11d223751f6c",
					Subject:   "deps: pin submodule",
					Committer: app.GitSignature{When: "2026-11-01T15:00:00Z"},
				},
			},
			{
				Name: "link.go", Kind: "symlink", Size: 18,
			},
			{
				Name: "assets", Kind: "directory", Size: 0,
				LastCommit: &app.GitCommitSummary{
					OID:       "7a2483e16eb9",
					Subject:   "docs: rework README with terminal demo",
					Committer: app.GitSignature{When: "2026-12-12T15:00:00Z"},
				},
			},
		},
	}

	for _, width := range []int{120, 84, 62, 46} {
		t.Run(fmt.Sprintf("width_%d", width), func(t *testing.T) {
			terminalWidth = func(io.Writer) int { return width }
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
		terminalWidth = func(io.Writer) int { return 110 }
		var buf bytes.Buffer
		renderGitTreeWithTarget(&buf, tree, "aly.gg/tg")
		if strings.Contains(buf.String(), "\x1b[") {
			t.Fatalf("NO_COLOR output contained ANSI escapes: %q", buf.String())
		}
	})

	t.Run("empty tree interactive", func(t *testing.T) {
		terminalWidth = func(io.Writer) int { return 90 }
		var buf bytes.Buffer
		renderGitTreeWithTarget(&buf, &app.GitTreeResult{Repo: "did:plc:repo", Ref: "HEAD"}, "aly.gg/tg")
		if !strings.Contains(buf.String(), "Empty directory.") {
			t.Fatalf("expected Empty directory message, got:\n%s", buf.String())
		}
	})

	t.Run("entries without commits omit commit columns", func(t *testing.T) {
		terminalWidth = func(io.Writer) int { return 110 }
		var buf bytes.Buffer
		renderGitTreeWithTarget(&buf, &app.GitTreeResult{
			Ref: "HEAD",
			Entries: []app.GitTreeEntry{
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
	origTerm := isTerminal
	origWidth := terminalWidth
	origNow := nowFunc
	t.Cleanup(func() {
		isTerminal = origTerm
		terminalWidth = origWidth
		nowFunc = origNow
	})
	nowFunc = func() time.Time { return time.Date(2026, 12, 15, 15, 0, 0, 0, time.UTC) }
	isTerminal = func(io.Writer) bool { return true }
	terminalWidth = func(io.Writer) int { return 100 }
	t.Setenv("NO_COLOR", "")
	t.Setenv("TERM", "xterm-256color")

	t.Run("repo commits and branches", func(t *testing.T) {
		var buf bytes.Buffer
		renderGitCommitsWithTarget(&buf, &app.GitCommitListResult{
			Repo: "did:plc:repo", Ref: "master", Source: "bobbin",
			Commits: []app.GitCommit{{
				OID: "5d3bc42dd4c0cdeafa6c", Subject: "docs: polish", ChangeID: "kxyz",
				Author: app.GitSignature{Name: "Aly", When: "2026-12-13T15:00:00Z"},
			}},
		}, "aly.gg/tg")
		for _, want := range []string{"┃", "aly.gg/tg", "master", "5d3bc42", "kxyz", "2d ago", "1 commit"} {
			if !strings.Contains(buf.String(), want) {
				t.Errorf("commits missing %q:\n%s", want, buf.String())
			}
		}

		buf.Reset()
		renderGitBranchesWithTarget(&buf, &app.GitBranchListResult{
			Repo: "did:plc:repo", Source: "bobbin",
			Branches: []app.GitBranch{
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
		renderKnotInfo(&buf, &app.KnotInfoResult{Host: "knot1.tangled.sh", Healthy: true, HealthStatus: 200, HealthLatencyMs: 42, Version: "1.20.0"})
		if !strings.Contains(buf.String(), "┃") || !strings.Contains(buf.String(), "healthy") {
			t.Errorf("knot info unexpected:\n%s", buf.String())
		}

		buf.Reset()
		renderSpindleInfo(&buf, &app.SpindleInfoResult{Host: "spindle.tangled.network", Healthy: true, HealthStatus: 200, HealthLatencyMs: 88})
		if !strings.Contains(buf.String(), "┃") || !strings.Contains(buf.String(), "healthy") {
			t.Errorf("spindle info unexpected:\n%s", buf.String())
		}

		buf.Reset()
		canContrib := true
		renderRepoPermissions(&buf, &app.RepoPermissionsResult{RepoDID: "did:plc:r", Viewer: "aly.gg", Role: "owner", CanPush: true, CanContribute: &canContrib})
		if !strings.Contains(buf.String(), "┃") || !strings.Contains(buf.String(), "✓ yes") {
			t.Errorf("repo permissions unexpected:\n%s", buf.String())
		}

		buf.Reset()
		renderIdentity(&buf, &app.IdentityResult{
			DID: "did:plc:r", Kind: "repo", Knot: "knot1.tangled.sh",
			Services: []app.IdentityService{{ID: "#tangled_knot", Type: "TangledKnot", Endpoint: "https://knot1.tangled.sh"}},
		})
		if !strings.Contains(buf.String(), "┃") || !strings.Contains(buf.String(), "SERVICE") {
			t.Errorf("identity unexpected:\n%s", buf.String())
		}

		buf.Reset()
		renderRecordResult(&buf, &app.RecordResult{
			URI: "at://did:plc:a/org.tangled.repo/self", Host: "knot1.tangled.sh", HostKind: "knot",
			Value: json.RawMessage(`{"name":"tg","stars":405}`),
		})
		if !strings.Contains(buf.String(), "┃") || !strings.Contains(buf.String(), `"name"`) || !strings.Contains(buf.String(), "\x1b[") {
			t.Errorf("record get unexpected:\n%s", buf.String())
		}

		buf.Reset()
		renderActorActivity(&buf, &app.ActorActivityResult{
			Handle: "aly.gg",
			Months: []app.ActorActivityMonth{
				{Start: "2026-12-01T00:00:00Z", Commits: 42, CommitRepoCount: 3},
				{Start: "2026-11-01T00:00:00Z", Commits: 10, CommitRepoCount: 1},
			},
		})
		if !strings.Contains(buf.String(), "▇") || !strings.Contains(buf.String(), "52 commits") {
			t.Errorf("actor activity unexpected:\n%s", buf.String())
		}

		buf.Reset()
		if err := renderStreamEvent(&buf, app.StreamEvent{Kind: "commit", Operation: "create", URI: "at://did:plc:a/c/1", CID: "bafyreig6urrv3k3nxxiqg6ooqdtaavinpphg", Time: "2026-12-15T14:00:00Z"}); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(buf.String(), "+ create") || !strings.Contains(buf.String(), "bafyreig6urrv3k3nxxiqg6ooqdtaavinpphg") {
			t.Errorf("stream event unexpected:\n%s", buf.String())
		}

		terminalWidth = func(io.Writer) int { return 80 }
		buf.Reset()
		renderActorProfile(&buf, &app.ActorProfileResult{
			DID: "did:plc:alice", Handle: "alice.example", PreferredHandle: "ali.example", HasProfile: true,
		})
		if !strings.Contains(buf.String(), "@alice.example") || !strings.Contains(buf.String(), "ali.example") {
			t.Errorf("actor profile should keep resolved handle and show preferred handle:\n%s", buf.String())
		}
	})

	t.Run("long path header wraps and malformed git timestamps are sanitized", func(t *testing.T) {
		t.Setenv("NO_COLOR", "1")
		terminalWidth = func(io.Writer) int { return 46 }
		var buf bytes.Buffer
		renderGitTreeWithTarget(&buf, &app.GitTreeResult{
			Repo: "did:plc:repo",
			Ref:  "feature/very-long-branch-name-exceeding-width",
			Path: "packages/subpackage/deeply/nested/directory/with/long/path",
			Entries: []app.GitTreeEntry{{
				Name: "main.go", Kind: "file", Size: 42,
				LastCommit: &app.GitCommitSummary{
					OID:       "abcdef123456",
					Subject:   "init",
					Committer: app.GitSignature{When: "bad-date\x1b[31m"},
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
		terminalWidth = func(io.Writer) int { return 80 }
		var buf bytes.Buffer
		renderRecordListResult(&buf, &app.RecordListResult{
			Items: []app.RecordResult{{
				URI: "at://did:plc:zntngpowgd6rorjt3haywj36/org.tangled.repo.issue/3n4qegskuiauy",
				CID: "bafyreidel6onnrs5lap7c7mzab57s42dazhmkq5i22nhcftxkdls6ssznq",
			}},
		})
		if !strings.Contains(buf.String(), "RKEY") || !strings.Contains(buf.String(), "3n4qegskuiauy") {
			t.Errorf("narrow record list should preserve rkey:\n%s", buf.String())
		}

		buf.Reset()
		renderRecordListResult(&buf, &app.RecordListResult{Cursor: "cur-next-1"})
		if !strings.Contains(buf.String(), "No records found.") || !strings.Contains(buf.String(), "cur-next-1") {
			t.Errorf("empty record list should preserve cursor:\n%s", buf.String())
		}

		buf.Reset()
		renderKnotMembers(&buf, &app.KnotMemberListResult{Cursor: "cur-next-2"})
		if !strings.Contains(buf.String(), "No knot members.") || !strings.Contains(buf.String(), "cur-next-2") {
			t.Errorf("empty knot members should preserve cursor:\n%s", buf.String())
		}

		terminalWidth = func(io.Writer) int { return 36 }
		buf.Reset()
		renderKnotMembers(&buf, &app.KnotMemberListResult{Cursor: "very-long-pagination-cursor-token-1234567890"})
		for i, line := range strings.Split(strings.TrimRight(buf.String(), "\n"), "\n") {
			if w := lipgloss.Width(line); w > 36 {
				t.Errorf("cursor line %d is %d cols wide (max 36):\n%s", i, w, line)
			}
		}

		terminalWidth = func(io.Writer) int { return 80 }
		buf.Reset()
		renderActorProfile(&buf, &app.ActorProfileResult{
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
