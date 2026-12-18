package gitutil

import (
	"bytes"
	"context"
	"fmt"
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
