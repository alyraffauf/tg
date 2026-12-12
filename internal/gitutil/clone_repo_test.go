package gitutil

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestCloneRepoTerminatesGitOptions(t *testing.T) {
	binDir := t.TempDir()
	argsFile := filepath.Join(t.TempDir(), "args")
	gitPath := filepath.Join(binDir, "git")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > \"$TG_TEST_ARGS_FILE\"\n"
	if err := os.WriteFile(gitPath, []byte(script), 0o700); err != nil { //nolint:gosec // fake git test script must be executable
		t.Fatalf("write fake git: %v", err)
	}
	t.Setenv("PATH", binDir)
	t.Setenv("TG_TEST_ARGS_FILE", argsFile)

	err := NewClient(nil, nil).CloneRepo(context.Background(), CloneRepoParams{
		Protocol: "https", RepoDID: "did:plc:repository", RepoDir: "--bare",
	})
	if err != nil {
		t.Fatalf("CloneRepo() error = %v", err)
	}
	data, err := os.ReadFile(argsFile) //nolint:gosec // reads test output file inside t.TempDir()
	if err != nil {
		t.Fatalf("read fake git arguments: %v", err)
	}
	got := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	want := []string{"clone", "--", "https://tangled.org/did:plc:repository", "--bare"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("git arguments = %q, want %q", got, want)
	}
}

func TestCloneRepoPassesEphemeralHTTPSAuthHeaderViaEnv(t *testing.T) {
	binDir := t.TempDir()
	argsFile := filepath.Join(t.TempDir(), "args")
	envFile := filepath.Join(t.TempDir(), "env")
	gitPath := filepath.Join(binDir, "git")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > \"$TG_TEST_ARGS_FILE\"\nprintf 'COUNT=%s\\nK0=%s\\nV0=%s\\nK1=%s\\nV1=%s\\n' \"$GIT_CONFIG_COUNT\" \"$GIT_CONFIG_KEY_0\" \"$GIT_CONFIG_VALUE_0\" \"$GIT_CONFIG_KEY_1\" \"$GIT_CONFIG_VALUE_1\" > \"$TG_TEST_ENV_FILE\"\n"
	if err := os.WriteFile(gitPath, []byte(script), 0o700); err != nil { //nolint:gosec // fake git test script must be executable
		t.Fatalf("write fake git: %v", err)
	}
	t.Setenv("PATH", binDir)
	t.Setenv("TG_TEST_ARGS_FILE", argsFile)
	t.Setenv("TG_TEST_ENV_FILE", envFile)
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "core.autocrlf")
	t.Setenv("GIT_CONFIG_VALUE_0", "false")

	err := NewClient(nil, nil).CloneRepo(context.Background(), CloneRepoParams{
		Protocol:  "https",
		KnotHost:  "knot.priv.example",
		RepoDID:   "did:plc:repository",
		RepoDir:   "dest",
		AuthToken: "secret-jwt",
	})
	if err != nil {
		t.Fatalf("CloneRepo() error = %v", err)
	}
	argsData, err := os.ReadFile(argsFile) //nolint:gosec // reads test output file inside t.TempDir()
	if err != nil {
		t.Fatalf("read args: %v", err)
	}
	if strings.Contains(string(argsData), "secret-jwt") {
		t.Fatalf("auth token leaked into git argv: %s", string(argsData))
	}
	envData, err := os.ReadFile(envFile) //nolint:gosec // reads test output file inside t.TempDir()
	if err != nil {
		t.Fatalf("read env: %v", err)
	}
	wantEnv := "COUNT=2\nK0=core.autocrlf\nV0=false\nK1=http.https://knot.priv.example/.extraHeader\nV1=Authorization: Bearer secret-jwt\n"
	if string(envData) != wantEnv {
		t.Fatalf("env = %q, want %q", string(envData), wantEnv)
	}
}

func TestDirectPrivateCloneBypassesHostedProxyOnDefaultKnot(t *testing.T) {
	directURL, err := cloneRemoteURL(CloneRepoParams{
		Protocol: "https",
		KnotHost: "knot1.tangled.sh",
		RepoDID:  "did:plc:repository",
		Direct:   true,
	})
	if err != nil {
		t.Fatalf("cloneRemoteURL(direct) error = %v", err)
	}
	if directURL != "https://knot1.tangled.sh/did:plc:repository" {
		t.Fatalf("directURL = %q, want direct knot1 URL", directURL)
	}
	publicURL, err := cloneRemoteURL(CloneRepoParams{
		Protocol: "https",
		KnotHost: "knot1.tangled.sh",
		RepoDID:  "did:plc:repository",
		Direct:   false,
	})
	if err != nil {
		t.Fatalf("cloneRemoteURL(public) error = %v", err)
	}
	if publicURL != "https://tangled.org/did:plc:repository" {
		t.Fatalf("publicURL = %q, want hosted proxy URL", publicURL)
	}
}
