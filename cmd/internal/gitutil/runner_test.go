package gitutil

import (
	"bytes"
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

func TestGitCommandStreamsDiagnosticsWithoutDuplicatingThemInErrors(t *testing.T) {
	var stderr bytes.Buffer
	client := NewClient(&bytes.Buffer{}, &stderr)

	err := client.gitCommand(context.Background(), t.TempDir(), "not-a-command")
	if err == nil {
		t.Fatal("gitCommand() error = nil")
	}
	diagnostic := strings.TrimSpace(stderr.String())
	if diagnostic == "" {
		t.Fatal("gitCommand() did not stream diagnostics")
	}
	if strings.Contains(err.Error(), diagnostic) {
		t.Fatalf("gitCommand() error duplicated diagnostics: %q", err)
	}
}

func TestApplyPatchStreamsDiagnosticsWithoutDuplicatingThemInErrors(t *testing.T) {
	repoDir := t.TempDir()
	runGit(t, repoDir, "init")
	var stderr bytes.Buffer
	client := NewClient(&bytes.Buffer{}, &stderr)

	err := client.applyPatch(context.Background(), repoDir, []byte("not a patch"))
	if err == nil {
		t.Fatal("applyPatch() error = nil")
	}
	diagnostic := strings.TrimSpace(stderr.String())
	if diagnostic == "" {
		t.Fatal("applyPatch() did not stream diagnostics")
	}
	if strings.Contains(err.Error(), diagnostic) {
		t.Fatalf("applyPatch() error duplicated diagnostics: %q", err)
	}
}

func TestQuietModeSilencesSuccessAndSurfacesFailureDetails(t *testing.T) {
	var stdout, stderr bytes.Buffer
	client := NewClient(&stdout, &stderr)
	client.Quiet = true

	repoDir := t.TempDir()
	if err := client.runGitIn(t.Context(), repoDir, "init"); err != nil {
		t.Fatalf("quiet git init error = %v", err)
	}
	if stdout.Len() != 0 || stderr.Len() != 0 {
		t.Fatalf("quiet git init wrote output: stdout=%q stderr=%q", stdout.String(), stderr.String())
	}

	err := client.gitCommand(t.Context(), repoDir, "not-a-command")
	if err == nil {
		t.Fatal("quiet gitCommand() error = nil")
	}
	if stderr.Len() != 0 {
		t.Fatalf("quiet gitCommand() streamed stderr: %q", stderr.String())
	}
	if !strings.Contains(err.Error(), "not-a-command") || !strings.Contains(err.Error(), "not a git command") {
		t.Fatalf("quiet gitCommand() dropped actionable git stderr detail: %q", err)
	}
}

func TestFormatQuietStderrRedactsCredentials(t *testing.T) {
	raw := fmt.Appendf(nil, "fatal: unable to access 'https://%s:%s@knot.example/repo.git/': Authorization: Bearer %s\n", "tokuser", "secretpass", "jwt-fixture-123")
	got := formatQuietStderr(raw)
	for _, secret := range []string{"tokuser", "secretpass", "jwt-fixture-123"} {
		if strings.Contains(got, secret) {
			t.Fatalf("formatQuietStderr() leaked %q in %q", secret, got)
		}
	}
	if !strings.Contains(got, "knot.example/repo.git") {
		t.Fatalf("formatQuietStderr() dropped actionable host/path: %q", got)
	}
}

func TestResolvePullBaseDistinguishesLocalAndRemoteBranches(t *testing.T) {
	repoDir := newPullBaseTestRepo(t)
	rootCommit := gitOutputForTest(t, repoDir, "rev-parse", "HEAD")
	runGit(t, repoDir, "remote", "add", "origin", "https://example.com/fork.git")
	runGit(t, repoDir, "update-ref", "refs/remotes/origin/main", rootCommit)
	runGit(t, repoDir, "remote", "add", "upstream", "https://example.com/upstream.git")
	runGit(t, repoDir, "update-ref", "refs/remotes/upstream/main", rootCommit)
	runGit(t, repoDir, "update-ref", "refs/remotes/upstream/release/2026", rootCommit)

	commitTestFile(t, repoDir, "local.txt", "local\n", "local main")
	localCommit := gitOutputForTest(t, repoDir, "rev-parse", "HEAD")
	runGit(t, repoDir, "branch", "release/2026", localCommit)

	tests := []struct {
		name         string
		base         string
		wantRevision string
		wantBranch   string
	}{
		{name: "local branch", base: "main", wantRevision: localCommit, wantBranch: "main"},
		{name: "local branch with slash", base: "release/2026", wantRevision: localCommit, wantBranch: "release/2026"},
		{name: "remote branch", base: "upstream/main", wantRevision: rootCommit, wantBranch: "main"},
		{name: "remote branch with slash", base: "upstream/release/2026", wantRevision: rootCommit, wantBranch: "release/2026"},
		{name: "full local ref", base: "refs/heads/release/2026", wantRevision: localCommit, wantBranch: "release/2026"},
		{name: "full remote ref", base: "refs/remotes/upstream/release/2026", wantRevision: rootCommit, wantBranch: "release/2026"},
	}

	client := NewClient(nil, nil)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			base, err := client.ResolvePullBase(context.Background(), repoDir, tt.base)
			if err != nil {
				t.Fatalf("ResolvePullBase() error = %v", err)
			}
			if base.Revision != tt.wantRevision || base.Branch != tt.wantBranch {
				t.Fatalf("ResolvePullBase() = %+v, want revision %q and branch %q", base, tt.wantRevision, tt.wantBranch)
			}
		})
	}
}

func TestResolvePullBaseRejectsAmbiguousAndNonBranchRevisions(t *testing.T) {
	repoDir := newPullBaseTestRepo(t)
	rootCommit := gitOutputForTest(t, repoDir, "rev-parse", "HEAD")
	runGit(t, repoDir, "remote", "add", "origin", "https://example.com/fork.git")
	runGit(t, repoDir, "update-ref", "refs/remotes/origin/remote-only", rootCommit)
	runGit(t, repoDir, "remote", "add", "upstream", "https://example.com/upstream.git")
	runGit(t, repoDir, "update-ref", "refs/remotes/upstream/main", rootCommit)
	runGit(t, repoDir, "branch", "upstream/main", rootCommit)
	runGit(t, repoDir, "update-ref", "refs/heads/HEAD", rootCommit)
	runGit(t, repoDir, "update-ref", "refs/remotes/origin/HEAD", rootCommit)
	runGit(t, repoDir, "tag", "v1", rootCommit)

	client := NewClient(nil, nil)
	tests := []struct {
		name      string
		base      string
		wantError string
	}{
		{name: "ambiguous local and remote", base: "upstream/main", wantError: "ambiguous"},
		{name: "tag", base: "v1", wantError: "local branch or configured remote-tracking branch"},
		{name: "commit", base: rootCommit, wantError: "local branch or configured remote-tracking branch"},
		{name: "head", base: "HEAD", wantError: "local branch or configured remote-tracking branch"},
		{name: "direct local head ref", base: "refs/heads/HEAD", wantError: "reserved branch name HEAD"},
		{name: "direct remote head ref", base: "origin/HEAD", wantError: "reserved branch name HEAD"},
		{name: "revision expression", base: "main~1", wantError: "local branch or configured remote-tracking branch"},
		{name: "unqualified remote branch", base: "remote-only", wantError: "local branch or configured remote-tracking branch"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := client.ResolvePullBase(context.Background(), repoDir, tt.base)
			if err == nil || !strings.Contains(err.Error(), tt.wantError) {
				t.Fatalf("ResolvePullBase() error = %v, want error containing %q", err, tt.wantError)
			}
		})
	}
}

func TestDefaultPullBaseUsesOriginHead(t *testing.T) {
	repoDir := newPullBaseTestRepo(t)
	rootCommit := gitOutputForTest(t, repoDir, "rev-parse", "HEAD")
	runGit(t, repoDir, "remote", "add", "origin", "https://example.com/fork.git")
	runGit(t, repoDir, "update-ref", "refs/remotes/origin/main", rootCommit)
	runGit(t, repoDir, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")
	commitTestFile(t, repoDir, "local.txt", "local\n", "local main")

	base, err := NewClient(nil, nil).DefaultPullBase(context.Background(), repoDir)
	if err != nil {
		t.Fatalf("DefaultPullBase() error = %v", err)
	}
	if base.Revision != rootCommit || base.Branch != "main" {
		t.Fatalf("DefaultPullBase() = %+v, want revision %q and branch main", base, rootCommit)
	}
}

func TestResolveCommitHandlesRevisionsAndRejectsOptions(t *testing.T) {
	repoDir := newPullBaseTestRepo(t)
	rootCommit := gitOutputForTest(t, repoDir, "rev-parse", "HEAD")
	commitTestFile(t, repoDir, "second.txt", "second\n", "second")
	secondCommit := gitOutputForTest(t, repoDir, "rev-parse", "HEAD")

	client := NewClient(nil, nil)
	gotHead, err := client.ResolveCommit(t.Context(), repoDir, "HEAD")
	if err != nil || gotHead != secondCommit {
		t.Fatalf("ResolveCommit(HEAD) = (%q, %v), want %q", gotHead, err, secondCommit)
	}
	gotShort, err := client.ResolveCommit(t.Context(), repoDir, secondCommit[:7])
	if err != nil || gotShort != secondCommit {
		t.Fatalf("ResolveCommit(short) = (%q, %v), want %q", gotShort, err, secondCommit)
	}
	gotParent, err := client.ResolveCommit(t.Context(), repoDir, "HEAD~1")
	if err != nil || gotParent != rootCommit {
		t.Fatalf("ResolveCommit(HEAD~1) = (%q, %v), want %q", gotParent, err, rootCommit)
	}
	for _, bad := range []string{"", "   ", "--all", "-q"} {
		if _, err := client.ResolveCommit(t.Context(), repoDir, bad); err == nil {
			t.Fatalf("ResolveCommit(%q) succeeded, want error", bad)
		}
	}
}

func TestCommitMessageReadsRawCommitSubjectAndBody(t *testing.T) {
	repoDir := newPullBaseTestRepo(t)
	want := "Add --fill flag\n\nPopulate title and body.\n\n    indented code\n"
	commitTestFile(t, repoDir, "feature.txt", "feature\n", want)
	featureCommit := gitOutputForTest(t, repoDir, "rev-parse", "HEAD")

	runGit(t, repoDir, "commit", "--allow-empty", "--allow-empty-message", "-m", "")
	emptyCommit := gitOutputForTest(t, repoDir, "rev-parse", "HEAD")

	client := NewClient(nil, nil)

	got, err := client.CommitMessage(t.Context(), repoDir, featureCommit)
	if err != nil {
		t.Fatalf("CommitMessage(feature) error = %v", err)
	}
	if got != want {
		t.Fatalf("CommitMessage(feature) = %q, want %q", got, want)
	}

	gotEmpty, err := client.CommitMessage(t.Context(), repoDir, emptyCommit)
	if err != nil {
		t.Fatalf("CommitMessage(empty) error = %v", err)
	}
	if strings.TrimSpace(gotEmpty) != "" {
		t.Fatalf("CommitMessage(empty) = %q, want blank message", gotEmpty)
	}

	if _, err := client.CommitMessage(t.Context(), repoDir, "nonexistent-ref"); err == nil {
		t.Fatal("CommitMessage(nonexistent-ref) succeeded, want error")
	}
}

func newPullBaseTestRepo(t *testing.T) string {
	t.Helper()
	tempDir := t.TempDir()
	repoDir := filepath.Join(tempDir, "repo")
	runGit(t, tempDir, "init", "--initial-branch=main", repoDir)
	runGit(t, repoDir, "config", "user.name", "Test User")
	runGit(t, repoDir, "config", "user.email", "test@example.com")
	commitTestFile(t, repoDir, "root.txt", "root\n", "root")
	return repoDir
}

func commitTestFile(t *testing.T, repoDir, name, contents, message string) {
	t.Helper()
	writeTestFile(t, filepath.Join(repoDir, name), contents)
	runGit(t, repoDir, "add", name)
	runGit(t, repoDir, "commit", "-m", message)
}
