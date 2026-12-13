package cli

import (
	"bytes"
	"strings"
	"testing"

	"github.com/alyraffauf/tg/internal/app"
)

func TestRenderGitReadsTerminalAndMarkdown(t *testing.T) {
	tree := &app.GitTreeResult{
		Repo: "did:plc:repo", Source: "bobbin", Ref: "HEAD", Path: "",
		Entries: []app.GitTreeEntry{{
			Name: "README.md\x1b[31m", Path: "README.md", Kind: "file", Size: 42,
			LastCommit: &app.GitCommitSummary{OID: "abcdef1234567890", Subject: "docs: add readme"},
		}},
	}
	var term bytes.Buffer
	renderGitTree(&term, tree)
	if strings.Contains(term.String(), "\x1b") || !strings.Contains(term.String(), "abcdef123456") {
		t.Fatalf("renderGitTree = %q", term.String())
	}
	var md bytes.Buffer
	if err := renderGitTreeMarkdown(&md, tree); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(md.String(), "README.md") || !strings.Contains(md.String(), "docs: add readme") {
		t.Fatalf("renderGitTreeMarkdown = %s", md.String())
	}

	commits := &app.GitCommitListResult{
		Repo: "did:plc:repo", Source: "knot", Ref: "master",
		Commits: []app.GitCommit{{
			OID: "1234567890abcdef", Subject: "feat: remote\x1b[31m", ChangeID: "kxyz",
			Author: app.GitSignature{Name: "Alice", When: "bad-date\x1b[31m"},
		}},
	}
	term.Reset()
	renderGitCommits(&term, commits)
	if strings.Contains(term.String(), "\x1b") || !strings.Contains(term.String(), "kxyz") {
		t.Fatalf("renderGitCommits = %q", term.String())
	}
	md.Reset()
	if err := renderGitCommitsMarkdown(&md, commits); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(md.String(), "`1234567890ab`") || !strings.Contains(md.String(), "`kxyz`") {
		t.Fatalf("renderGitCommitsMarkdown = %s", md.String())
	}

	branches := &app.GitBranchListResult{
		Repo: "did:plc:repo", Source: "bobbin", DefaultBranch: "master",
		Branches: []app.GitBranch{{Name: "master", Head: "1234567890abcdef", Default: true, CommittedAt: "2026-10-01T00:00:00Z"}},
	}
	term.Reset()
	renderGitBranches(&term, branches)
	if !strings.Contains(term.String(), "master *") {
		t.Fatalf("renderGitBranches = %q", term.String())
	}
	md.Reset()
	if err := renderGitBranchesMarkdown(&md, branches); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(md.String(), "`master`") {
		t.Fatalf("renderGitBranchesMarkdown = %s", md.String())
	}

	blob := &app.GitBlobResult{Repo: "did:plc:repo", Ref: "HEAD", Path: "README.md", Size: 5, Encoding: "utf-8", Content: "hello"}
	md.Reset()
	if err := renderGitBlobMarkdown(&md, blob); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(md.String(), "```") || !strings.Contains(md.String(), "hello") {
		t.Fatalf("renderGitBlobMarkdown = %s", md.String())
	}
}
