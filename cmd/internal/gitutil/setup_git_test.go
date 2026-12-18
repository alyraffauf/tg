package gitutil

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestConfigureGitAuthAndURLMatch(t *testing.T) {
	repoDir := t.TempDir()
	runGit(t, repoDir, "init")
	runGit(t, repoDir, "config", "--local", "credential.https://knot1.tangled.sh.helper", "cache")
	runGit(t, repoDir, "config", "--local", "credential.https://tangled.org.helper", "store")

	t.Chdir(repoDir)
	var stderr bytes.Buffer
	client := NewClient(&bytes.Buffer{}, &stderr)

	if err := client.EnsureGitRepository(context.Background()); err != nil {
		t.Fatalf("EnsureGitRepository() error = %v", err)
	}
	params := ConfigureGitAuthParams{
		CredentialHosts: []string{"knot1.tangled.sh", HostedGitHost},
		Helper:          GitCredentialHelperCommand,
	}
	if err := client.ConfigureGitAuth(context.Background(), params); err != nil {
		t.Fatalf("ConfigureGitAuth() error = %v", err)
	}
	// Calling again must stay idempotent without accumulating duplicate helpers.
	if err := client.ConfigureGitAuth(context.Background(), params); err != nil {
		t.Fatalf("second ConfigureGitAuth() error = %v", err)
	}

	wantHelpers := []string{"", GitCredentialHelperCommand}
	for _, host := range []string{"knot1.tangled.sh", HostedGitHost} {
		gotHelpers := runGitLines(t, repoDir, "config", "--local", "--get-all", CredentialHelperConfigKey(host))
		if !slices.Equal(gotHelpers, wantHelpers) {
			t.Fatalf("credential helpers for %s = %q, want %q", host, gotHelpers, wantHelpers)
		}
		gotUsePath := runGitLines(t, repoDir, "config", "--local", "--get-all", CredentialUseHTTPPathConfigKey(host))
		if !slices.Equal(gotUsePath, []string{"true"}) {
			t.Fatalf("useHttpPath for %s = %q, want [true]", host, gotUsePath)
		}
	}

	// Verify Git's own --get-urlmatch resolves both helper and useHttpPath for
	// hosted tangled.org URLs and direct Knot URLs.
	for _, targetURL := range []string{
		"https://tangled.org/did:plc:g5uweck3xar3m745g43giuhr",
		"https://tangled.org/aly.gg/tg",
		"https://knot1.tangled.sh/did:plc:g5uweck3xar3m745g43giuhr",
	} {
		gotHelper := runGitLines(t, repoDir, "config", "--get-urlmatch", "credential.helper", targetURL)
		if !slices.Equal(gotHelper, []string{GitCredentialHelperCommand}) {
			t.Fatalf("--get-urlmatch credential.helper %s = %q, want [%q]", targetURL, gotHelper, GitCredentialHelperCommand)
		}
		gotUsePath := runGitLines(t, repoDir, "config", "--get-urlmatch", "credential.useHttpPath", targetURL)
		if !slices.Equal(gotUsePath, []string{"true"}) {
			t.Fatalf("--get-urlmatch credential.useHttpPath %s = %q, want [true]", targetURL, gotUsePath)
		}
	}

	// Custom HTTPS port is preserved in the credential config keys and matches via --get-urlmatch.
	if err := client.ConfigureGitAuth(context.Background(), ConfigureGitAuthParams{
		CredentialHosts: []string{"knot.example:8443"},
		Helper:          GitCredentialHelperCommand,
	}); err != nil {
		t.Fatalf("ConfigureGitAuth(port) error = %v", err)
	}
	gotPortHelper := runGitLines(t, repoDir, "config", "--get-urlmatch", "credential.helper", "https://knot.example:8443/did:plc:repo")
	if !slices.Equal(gotPortHelper, []string{GitCredentialHelperCommand}) {
		t.Fatalf("port --get-urlmatch credential.helper = %q, want [%q]", gotPortHelper, GitCredentialHelperCommand)
	}
	gotPortUsePath := runGitLines(t, repoDir, "config", "--get-urlmatch", "credential.useHttpPath", "https://knot.example:8443/did:plc:repo")
	if !slices.Equal(gotPortUsePath, []string{"true"}) {
		t.Fatalf("port --get-urlmatch credential.useHttpPath = %q, want [true]", gotPortUsePath)
	}

	// Unset pinned account returns empty string without error.
	pinned, err := client.PinnedAccount(context.Background())
	if err != nil {
		t.Fatalf("PinnedAccount() unset error = %v", err)
	}
	if pinned != "" {
		t.Fatalf("PinnedAccount() unset = %q, want empty", pinned)
	}

	if err = client.ConfigureGitAuth(context.Background(), ConfigureGitAuthParams{
		CredentialHosts: []string{"knot1.tangled.sh", HostedGitHost},
		Helper:          GitCredentialHelperCommand,
		PinnedAccount:   "did:plc:alice",
	}); err != nil {
		t.Fatalf("ConfigureGitAuth(pin) error = %v", err)
	}
	// Overwriting replaces cleanly even if multiple values existed.
	runGit(t, repoDir, "config", "--local", "--add", PinnedAccountConfigKey, "did:plc:stale")
	if err = client.ConfigureGitAuth(context.Background(), ConfigureGitAuthParams{
		CredentialHosts: []string{"knot1.tangled.sh", HostedGitHost},
		Helper:          GitCredentialHelperCommand,
		PinnedAccount:   "did:plc:bob",
	}); err != nil {
		t.Fatalf("ConfigureGitAuth(replace pin) error = %v", err)
	}

	pinned, err = client.PinnedAccount(context.Background())
	if err != nil {
		t.Fatalf("PinnedAccount() error = %v", err)
	}
	if pinned != "did:plc:bob" {
		t.Fatalf("PinnedAccount() = %q, want %q", pinned, "did:plc:bob")
	}
	if stderr.Len() != 0 {
		t.Fatalf("unexpected stderr output: %q", stderr.String())
	}
}

func TestConfigureGitAuthRollsBackAllHostsOnFailure(t *testing.T) {
	repoDir := t.TempDir()
	runGit(t, repoDir, "init")
	multilineHelper := "!f() {\n  echo username=custom\n}; f"
	runGit(t, repoDir, "config", "--local", "--add", "credential.https://knot1.tangled.sh.helper", "cache")
	runGit(t, repoDir, "config", "--local", "--add", "credential.https://knot1.tangled.sh.helper", multilineHelper)
	runGit(t, repoDir, "config", "--local", "credential.https://tangled.org.helper", "osxkeychain")
	runGit(t, repoDir, "config", "--local", "credential.https://tangled.org.useHttpPath", "false")
	runGit(t, repoDir, "config", "--local", PinnedAccountConfigKey, "did:plc:original")

	t.Chdir(repoDir)
	client := NewClient(&bytes.Buffer{}, &bytes.Buffer{})
	injectedErr := errors.New("simulated config write failure")

	// Force failure on the 7th write (tangled.user) after both knot1.tangled.sh
	// and tangled.org helper/useHttpPath entries were modified.
	calls := 0
	err := client.configureGitAuth(context.Background(), ConfigureGitAuthParams{
		CredentialHosts: []string{"knot1.tangled.sh", HostedGitHost},
		Helper:          GitCredentialHelperCommand,
		PinnedAccount:   "did:plc:new",
	}, func(ctx context.Context, mode, key, value string) error {
		calls++
		if calls == 7 {
			return injectedErr
		}
		return client.setLocalConfig(ctx, mode, key, value)
	})
	if !errors.Is(err, injectedErr) {
		t.Fatalf("configureGitAuth() error = %v, want %v", err, injectedErr)
	}

	gotKnotHelpers, knotErr := client.getAllLocalConfig(context.Background(), "credential.https://knot1.tangled.sh.helper")
	if knotErr != nil || !slices.Equal(gotKnotHelpers, []string{"cache", multilineHelper}) {
		t.Fatalf("rolled-back knot helpers = %q, %v; want [cache %q]", gotKnotHelpers, knotErr, multilineHelper)
	}
	gotKnotUsePath, readErr := client.getAllLocalConfig(context.Background(), "credential.https://knot1.tangled.sh.useHttpPath")
	if readErr != nil || len(gotKnotUsePath) != 0 {
		t.Fatalf("rolled-back knot useHttpPath = %q, %v; want unset", gotKnotUsePath, readErr)
	}
	gotHostedHelpers := runGitLines(t, repoDir, "config", "--local", "--get-all", "credential.https://tangled.org.helper")
	if !slices.Equal(gotHostedHelpers, []string{"osxkeychain"}) {
		t.Fatalf("rolled-back hosted helpers = %q, want [osxkeychain]", gotHostedHelpers)
	}
	gotHostedUsePath := runGitLines(t, repoDir, "config", "--local", "--get-all", "credential.https://tangled.org.useHttpPath")
	if !slices.Equal(gotHostedUsePath, []string{"false"}) {
		t.Fatalf("rolled-back hosted useHttpPath = %q, want [false]", gotHostedUsePath)
	}
	gotPinned, pinErr := client.PinnedAccount(context.Background())
	if pinErr != nil || gotPinned != "did:plc:original" {
		t.Fatalf("rolled-back pinned = %q, %v; want did:plc:original", gotPinned, pinErr)
	}
}

func TestCheckHTTPSPushRemotes(t *testing.T) {
	tests := []struct {
		name           string
		gitCommands    [][]string
		knotHost       string
		wantKnotHTTPS  bool
		wantHostHTTPS  bool
		wantSSHRemotes []SSHPushRemote
	}{
		{
			name:          "hosted HTTPS remote",
			gitCommands:   [][]string{{"remote", "add", "origin", "https://tangled.org/alice.test/repo"}},
			knotHost:      "knot1.tangled.sh",
			wantHostHTTPS: true,
		},
		{
			name:          "direct Knot HTTPS remote",
			gitCommands:   [][]string{{"remote", "add", "origin", "https://knot.example:8443/did:plc:repo"}},
			knotHost:      "knot.example:8443",
			wantKnotHTTPS: true,
		},
		{
			name:           "SSH remote only",
			gitCommands:    [][]string{{"remote", "add", "origin", "git@tangled.org:alice.test/repo"}},
			knotHost:       "knot1.tangled.sh",
			wantSSHRemotes: []SSHPushRemote{{Name: "origin"}},
		},
		{
			name: "SSH fetch URL with HTTPS pushurl",
			gitCommands: [][]string{
				{"remote", "add", "origin", "git@tangled.org:alice.test/repo"},
				{"remote", "set-url", "--push", "origin", "https://tangled.org/alice.test/repo"},
			},
			knotHost:      "knot1.tangled.sh",
			wantHostHTTPS: true,
		},
		{
			name: "HTTPS fetch URL with SSH pushurl",
			gitCommands: [][]string{
				{"remote", "add", "origin", "https://tangled.org/alice.test/repo"},
				{"remote", "set-url", "--push", "origin", "git@tangled.org:alice.test/repo"},
			},
			knotHost:       "knot1.tangled.sh",
			wantSSHRemotes: []SSHPushRemote{{Name: "origin", HasExplicitPushURL: true}},
		},
		{
			name: "HTTPS fetch URL rewritten to SSH by pushInsteadOf",
			gitCommands: [][]string{
				{"remote", "add", "origin", "https://tangled.org/alice.test/repo"},
				{"config", "--local", "url.git@tangled.org:.pushInsteadOf", "https://tangled.org/"},
			},
			knotHost:       "knot1.tangled.sh",
			wantSSHRemotes: []SSHPushRemote{{Name: "origin", RewrittenByInsteadOf: true}},
		},
		{
			name: "pushInsteadOf rewrites SSH to HTTPS",
			gitCommands: [][]string{
				{"remote", "add", "origin", "git@tangled.org:alice.test/repo"},
				{"config", "--local", "url.https://tangled.org/.pushInsteadOf", "git@tangled.org:"},
			},
			knotHost:      "knot1.tangled.sh",
			wantHostHTTPS: true,
		},
		{
			name:        "unrelated GitHub SSH remote is ignored",
			gitCommands: [][]string{{"remote", "add", "origin", "git@github.com:alice/repo.git"}},
			knotHost:    "knot1.tangled.sh",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			runGit(t, dir, "init")
			for _, args := range tt.gitCommands {
				runGit(t, dir, args...)
			}
			t.Chdir(dir)

			client := NewClient(&bytes.Buffer{}, &bytes.Buffer{})
			status, err := client.CheckHTTPSPushRemotes(context.Background(), tt.knotHost)
			if err != nil {
				t.Fatalf("CheckHTTPSPushRemotes() error = %v", err)
			}
			if status.HasKnotHTTPSPush != tt.wantKnotHTTPS {
				t.Fatalf("HasKnotHTTPSPush = %v, want %v", status.HasKnotHTTPSPush, tt.wantKnotHTTPS)
			}
			if status.HasHostedHTTPSPush != tt.wantHostHTTPS {
				t.Fatalf("HasHostedHTTPSPush = %v, want %v", status.HasHostedHTTPSPush, tt.wantHostHTTPS)
			}
			if !slices.Equal(status.SSHRemotes, tt.wantSSHRemotes) {
				t.Fatalf("SSHRemotes = %+v, want %+v", status.SSHRemotes, tt.wantSSHRemotes)
			}
		})
	}
}

func TestSetupGitWorksFromSubdirectoryAndSharedWorktreeConfig(t *testing.T) {
	mainDir := t.TempDir()
	runGit(t, mainDir, "init")
	runGit(t, mainDir, "config", "user.name", "Test")
	runGit(t, mainDir, "config", "user.email", "test@example.com")
	runGit(t, mainDir, "commit", "--allow-empty", "-m", "init")

	subDir := filepath.Join(mainDir, "nested", "dir")
	if err := os.MkdirAll(subDir, 0o750); err != nil {
		t.Fatal(err)
	}

	t.Chdir(subDir)
	client := NewClient(&bytes.Buffer{}, &bytes.Buffer{})
	if err := client.ConfigureGitAuth(context.Background(), ConfigureGitAuthParams{
		CredentialHosts: []string{"knot1.tangled.sh", HostedGitHost},
		Helper:          GitCredentialHelperCommand,
		PinnedAccount:   "did:plc:sub",
	}); err != nil {
		t.Fatalf("ConfigureGitAuth(subdir) error = %v", err)
	}
	got, err := client.PinnedAccount(context.Background())
	if err != nil || got != "did:plc:sub" {
		t.Fatalf("PinnedAccount(subdir) = %q, %v; want did:plc:sub", got, err)
	}

	// Standard git config --local is shared across linked worktrees for
	// interoperability with the official tangled CLI.
	worktreeDir := filepath.Join(t.TempDir(), "wt")
	runGit(t, mainDir, "worktree", "add", worktreeDir, "-b", "wt")
	t.Chdir(worktreeDir)
	got, err = client.PinnedAccount(context.Background())
	if err != nil || got != "did:plc:sub" {
		t.Fatalf("PinnedAccount(worktree) = %q, %v; want did:plc:sub", got, err)
	}
}

func TestSetupGitOutsideGitRepository(t *testing.T) {
	nonRepoDir := t.TempDir()
	t.Chdir(nonRepoDir)
	var stderr bytes.Buffer
	client := NewClient(&bytes.Buffer{}, &stderr)

	if err := client.EnsureGitRepository(context.Background()); !errors.Is(err, ErrNotGitRepository) {
		t.Fatalf("EnsureGitRepository() = %v, want ErrNotGitRepository", err)
	}
	if err := client.ConfigureGitAuth(context.Background(), ConfigureGitAuthParams{
		CredentialHosts: []string{"knot1.tangled.sh"},
		Helper:          GitCredentialHelperCommand,
	}); !errors.Is(err, ErrNotGitRepository) {
		t.Fatalf("ConfigureGitAuth() = %v, want ErrNotGitRepository", err)
	}
	pinned, err := client.PinnedAccount(context.Background())
	if err != nil || pinned != "" {
		t.Fatalf("PinnedAccount() outside repo = %q, %v; want empty, nil", pinned, err)
	}
	if stderr.Len() != 0 {
		t.Fatalf("PinnedAccount() leaked stderr: %q", stderr.String())
	}
}

func TestSetupGitRejectsInvalidInputs(t *testing.T) {
	client := NewClient(&bytes.Buffer{}, &bytes.Buffer{})
	if err := client.ConfigureGitAuth(context.Background(), ConfigureGitAuthParams{
		Helper: GitCredentialHelperCommand,
	}); err == nil {
		t.Fatal("ConfigureGitAuth accepted empty credential hosts")
	}
	if err := client.ConfigureGitAuth(context.Background(), ConfigureGitAuthParams{
		CredentialHosts: []string{"bad host"},
		Helper:          GitCredentialHelperCommand,
	}); err == nil {
		t.Fatal("ConfigureGitAuth accepted host with whitespace")
	}
	if err := client.ConfigureGitAuth(context.Background(), ConfigureGitAuthParams{
		CredentialHosts: []string{"knot.example"},
		Helper:          "bad\nhelper",
	}); err == nil {
		t.Fatal("ConfigureGitAuth accepted helper with newline")
	}
	if err := client.ConfigureGitAuth(context.Background(), ConfigureGitAuthParams{
		CredentialHosts: []string{"knot.example"},
		Helper:          GitCredentialHelperCommand,
		PinnedAccount:   "bad account",
	}); err == nil {
		t.Fatal("ConfigureGitAuth accepted pinned account with whitespace")
	}
}

func runGitLines(t *testing.T, dir string, args ...string) []string {
	t.Helper()
	cmd := exec.CommandContext(context.Background(), "git", args...) //nolint:gosec // test helper runs git with controlled test arguments
	cmd.Dir = dir
	raw, err := cmd.Output()
	if err != nil {
		t.Fatalf("git %v: %v", args, err)
	}
	out := strings.TrimSuffix(string(raw), "\n")
	if out == "" {
		return nil
	}
	return strings.Split(out, "\n")
}
