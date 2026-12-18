package gitutil

import (
	"context"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/alyraffauf/tg/knot"
)

func TestParseRepoCandidate(t *testing.T) {
	tests := []struct {
		name        string
		url         string
		wantOK      bool
		wantKnot    string
		wantHandle  string
		wantRepo    string
		wantRepoDID string
	}{
		{"ssh scp-like", "git@tangled.org:aly.codes/tg", true, "", "aly.codes", "tg", ""},
		{"ssh scp-like with .git", "git@tangled.org:aly.codes/tg.git", true, "", "aly.codes", "tg", ""},
		{"ssh scp-like no user", "tangled.org:aly.codes/tg", true, "", "aly.codes", "tg", ""},
		{"ssh scp-like trailing slash", "git@tangled.org:aly.codes/tg/", true, "", "aly.codes", "tg", ""},
		{"ssh:// with user", "ssh://git@tangled.org/aly.codes/tg", true, "", "aly.codes", "tg", ""},
		{"ssh:// without user", "ssh://tangled.org/aly.codes/tg", true, "", "aly.codes", "tg", ""},
		{"ssh:// with port", "ssh://git@tangled.org:2222/aly.codes/tg", true, "", "aly.codes", "tg", ""},
		{"git://", "git://tangled.org/aly.codes/tg", true, "", "aly.codes", "tg", ""},
		{"git:// with .git", "git://tangled.org/aly.codes/tg.git", true, "", "aly.codes", "tg", ""},
		{"https", "https://tangled.org/aly.codes/tg", true, "", "aly.codes", "tg", ""},
		{"https custom port", "https://KNOT.EXAMPLE:8443/did:plc:repo", true, "knot.example:8443", "", "", "did:plc:repo"},
		{"https default port", "https://tangled.org:443/aly.codes/tg", true, "", "aly.codes", "tg", ""},
		{"https nonstandard proxy port is untrusted", "https://tangled.org:8443/aly.codes/tg", true, "tangled.org:8443", "aly.codes", "tg", ""},
		{"https with .git", "https://tangled.org/aly.codes/tg.git", true, "", "aly.codes", "tg", ""},
		{"https trailing slash", "https://tangled.org/aly.codes/tg/", true, "", "aly.codes", "tg", ""},
		{"https .git trailing slash", "https://tangled.org/aly.codes/tg.git/", true, "", "aly.codes", "tg", ""},
		{"https extra segment", "https://tangled.org/aly.codes/tg/extra", false, "", "", "", ""},
		{"http", "http://tangled.org/aly.codes/tg", true, "", "aly.codes", "tg", ""},
		{"hostname case insensitive", "git@Tangled.ORG:aly.codes/tg", true, "", "aly.codes", "tg", ""},
		{"SSH permalink", "git@tangled.org:did:plc:repo", true, "", "", "", "did:plc:repo"},
		{"HTTPS permalink", "https://tangled.org/did:plc:repo", true, "", "", "", "did:plc:repo"},
		{"DID ending in .git", "https://tangled.org/did:web:forge.git/", true, "", "", "", "did:web:forge.git"},
		{"custom Knot permalink", "ssh://git@knot.example/did:plc:repo", true, "knot.example", "", "", "did:plc:repo"},
		{"invalid one-segment path", "git@tangled.org:not-a-did", false, "", "", "", ""},
		{"custom Knot ssh", "git@knot.example:aly.codes/tg", true, "knot.example", "aly.codes", "tg", ""},
		{"custom Knot ssh URL with port", "ssh://git@KNOT.EXAMPLE:2222/aly.codes/tg", true, "knot.example", "aly.codes", "tg", ""},
		{"github ssh is an untrusted candidate", "git@github.com:alyraffauf/tg.git", true, "github.com", "alyraffauf", "tg", ""},
		{"github https is an untrusted candidate", "https://github.com/alyraffauf/tg.git", true, "github.com", "alyraffauf", "tg", ""},
		{"unrelated HTTPS is an untrusted candidate", "https://example.com/foo/bar", true, "example.com", "foo", "bar", ""},
		{"unrelated git protocol", "git://example.com/foo/bar", false, "", "", "", ""},
		{"empty", "", false, "", "", "", ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rc, ok := parseRepoCandidate(tt.url, nil)
			if ok != tt.wantOK {
				t.Fatalf("ok = %v, want %v", ok, tt.wantOK)
			}
			if !ok {
				return
			}
			if rc.KnotHost != tt.wantKnot {
				t.Errorf("KnotHost = %q, want %q", rc.KnotHost, tt.wantKnot)
			}
			if rc.Handle != tt.wantHandle {
				t.Errorf("Handle = %q, want %q", rc.Handle, tt.wantHandle)
			}
			if rc.Repo != tt.wantRepo {
				t.Errorf("Repo = %q, want %q", rc.Repo, tt.wantRepo)
			}
			if rc.RepoDID != tt.wantRepoDID {
				t.Errorf("RepoDID = %q, want %q", rc.RepoDID, tt.wantRepoDID)
			}
		})
	}
}

func TestKnotRemoteURL(t *testing.T) {
	tests := []struct {
		name     string
		knotHost string
		sshPort  int
		repoPath string
		want     string
	}{
		{name: "hosted proxy", sshPort: 22, want: "git@tangled.org:aly.codes/tg"},
		{name: "hosted proxy and custom port", sshPort: 2222, want: "ssh://git@tangled.org:2222/aly.codes/tg"},
		{name: "default knot through hosted proxy", knotHost: knot.DefaultKnot, sshPort: 22, want: "git@tangled.org:aly.codes/tg"},
		{name: "default knot through hosted proxy and custom port", knotHost: knot.DefaultKnot, sshPort: 2222, want: "ssh://git@tangled.org:2222/aly.codes/tg"},
		{name: "custom knot and port", knotHost: "knot.secluded.site", sshPort: 2222, want: "ssh://git@knot.secluded.site:2222/aly.codes/tg"},
		{name: "repository DID", knotHost: "knot.example", sshPort: 22, want: "git@knot.example:did:plc:repo", repoPath: "did:plc:repo"},
		{name: "repository DID and custom port", knotHost: "knot.example", sshPort: 2222, want: "ssh://git@knot.example:2222/did:plc:repo", repoPath: "did:plc:repo"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repoPath := tt.repoPath
			if repoPath == "" {
				repoPath = "aly.codes/tg"
			}
			if got := knotRemoteURL(tt.knotHost, tt.sshPort, repoPath, false); got != tt.want {
				t.Fatalf("knotRemoteURL() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestCloneRemoteURL(t *testing.T) {
	tests := []struct {
		name        string
		protocol    string
		knotHost    string
		sshPort     int
		repoDID     string
		expectedURL string
		expectedErr string
	}{
		{name: "SSH", protocol: "ssh", knotHost: "knot.example", sshPort: 22, expectedURL: "git@knot.example:aly.codes/tg"},
		{name: "SSH permalink", protocol: "ssh", knotHost: "knot.example", sshPort: 22, repoDID: "did:plc:repo", expectedURL: "git@knot.example:did:plc:repo"},
		{name: "SSH permalink with custom port", protocol: "ssh", knotHost: "knot.example", sshPort: 2222, repoDID: "did:plc:repo", expectedURL: "ssh://git@knot.example:2222/did:plc:repo"},
		{name: "SSH permalink without Knot", protocol: "ssh", sshPort: 22, repoDID: "did:plc:repo", expectedURL: "git@tangled.org:did:plc:repo"},
		{name: "HTTPS", protocol: "https", knotHost: "knot.example", expectedURL: "https://knot.example/aly.codes/tg.git"},
		{name: "HTTPS permalink", protocol: "https", knotHost: "knot.example", repoDID: "did:plc:repo", expectedURL: "https://knot.example/did:plc:repo"},
		{name: "HTTPS permalink without Knot", protocol: "https", repoDID: "did:plc:repo", expectedURL: "https://tangled.org/did:plc:repo"},
		{name: "invalid permalink", protocol: "ssh", repoDID: "not-a-did", expectedErr: "invalid repository DID \"not-a-did\""},
		{name: "HTTPS without knot", protocol: "https", expectedErr: "HTTPS clone requires a Knot host"},
		{name: "unsupported protocol", protocol: "git", expectedErr: "unsupported clone protocol \"git\""},
	}

	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			cloneURL, err := cloneRemoteURL(CloneRepoParams{
				Protocol: testCase.protocol, KnotHost: testCase.knotHost, SSHPort: testCase.sshPort,
				Handle: "aly.codes", Repo: "tg", RepoDID: testCase.repoDID,
			})
			if testCase.expectedErr != "" {
				if err == nil || !strings.Contains(err.Error(), testCase.expectedErr) {
					t.Fatalf("cloneRemoteURL() error = %v, want containing %q", err, testCase.expectedErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("cloneRemoteURL() error = %v", err)
			}
			if cloneURL != testCase.expectedURL {
				t.Fatalf("cloneRemoteURL() = %q, want %q", cloneURL, testCase.expectedURL)
			}
		})
	}
}

func TestOriginFirst(t *testing.T) {
	tests := []struct {
		name  string
		input []string
		want  []string
	}{
		{"origin first", []string{"upstream", "origin", "fork"}, []string{"origin", "upstream", "fork"}},
		{"no origin", []string{"upstream", "fork"}, []string{"upstream", "fork"}},
		{"only origin", []string{"origin"}, []string{"origin"}},
		{"empty", []string{}, []string{}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := originFirst(tt.input); !slices.Equal(got, tt.want) {
				t.Errorf("got %v, want %v", got, tt.want)
			}
		})
	}
}

func TestDetectRepoCandidatesFromBranchRemoteSettings(t *testing.T) {
	tests := []struct {
		name  string
		setup func(t *testing.T, repoDir string)
		want  []RepoContext
	}{
		{
			// No named remotes: the branch fetches from and pushes to a URL.
			name: "branch remote is a URL",
			setup: func(t *testing.T, repoDir string) {
				t.Helper()
				runGit(t, repoDir, "config", "branch.main.remote", "git@tangled.org:alice.example.com/project")
			},
			want: []RepoContext{{Handle: "alice.example.com", Repo: "project"}},
		},
		{
			name: "branch pushRemote is a URL",
			setup: func(t *testing.T, repoDir string) {
				t.Helper()
				runGit(t, repoDir, "config", "branch.main.pushRemote", "https://tangled.org/alice.example.com/project")
			},
			want: []RepoContext{{Handle: "alice.example.com", Repo: "project"}},
		},
		{
			name: "detached HEAD uses remote.pushDefault",
			setup: func(t *testing.T, repoDir string) {
				t.Helper()
				runGit(t, repoDir, "config", "branch.main.remote", "git@tangled.org:alice.example.com/ignored")
				runGit(t, repoDir, "config", "remote.pushDefault", "git@tangled.org:alice.example.com/project")
				runGit(t, repoDir, "checkout", "--detach")
			},
			want: []RepoContext{{Handle: "alice.example.com", Repo: "project"}},
		},
		{
			// Named remotes keep precedence; a URL setting is appended once.
			name: "named remotes first, repeated URL once",
			setup: func(t *testing.T, repoDir string) {
				t.Helper()
				runGit(t, repoDir, "remote", "add", "origin", "git@tangled.org:alice.example.com/origin")
				runGit(t, repoDir, "config", "branch.main.remote", "git@tangled.org:alice.example.com/project")
				runGit(t, repoDir, "config", "branch.main.pushRemote", "git@tangled.org:alice.example.com/project")
			},
			want: []RepoContext{
				{Handle: "alice.example.com", Repo: "origin"},
				{Handle: "alice.example.com", Repo: "project"},
			},
		},
		{
			// A setting that names a remote was already scanned via that remote.
			name: "setting naming a remote is not scanned twice",
			setup: func(t *testing.T, repoDir string) {
				t.Helper()
				runGit(t, repoDir, "remote", "add", "origin", "git@tangled.org:alice.example.com/project")
				runGit(t, repoDir, "config", "branch.main.remote", "origin")
				runGit(t, repoDir, "config", "remote.pushDefault", "origin")
			},
			want: []RepoContext{{Handle: "alice.example.com", Repo: "project"}},
		},
		{
			name: "multi-valued key does not fail detection",
			setup: func(t *testing.T, repoDir string) {
				t.Helper()
				runGit(t, repoDir, "config", "--add", "branch.main.pushRemote", "git@tangled.org:alice.example.com/project")
				runGit(t, repoDir, "config", "--add", "branch.main.pushRemote", "https://example.com/not-tangled.git")
			},
			want: []RepoContext{{Handle: "alice.example.com", Repo: "project"}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repoDir := newPullBaseTestRepo(t)
			tt.setup(t, repoDir)
			t.Chdir(repoDir)
			got, err := NewClient(nil, nil).DetectRepoCandidatesFromCWD(context.Background())
			if err != nil {
				t.Fatalf("DetectRepoCandidatesFromCWD() error = %v", err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("DetectRepoCandidatesFromCWD() = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestDetectRepoCandidatesWithoutAnyTangledRemote(t *testing.T) {
	repoDir := newPullBaseTestRepo(t)
	runGit(t, repoDir, "config", "branch.main.remote", "https://example.com/not-tangled.git")
	t.Chdir(repoDir)
	_, err := NewClient(nil, nil).DetectRepoCandidatesFromCWD(context.Background())
	if err == nil || !strings.Contains(err.Error(), "current branch's remote settings") {
		t.Fatalf("DetectRepoCandidatesFromCWD() error = %v, want a no-candidate error naming branch settings", err)
	}
}

func TestDetectPushRepoCandidates(t *testing.T) {
	tests := []struct {
		name    string
		setup   func(t *testing.T, dir string)
		want    []RepoContext
		wantErr string
	}{
		{
			name: "branch pushRemote overrides pushDefault and origin",
			setup: func(t *testing.T, dir string) {
				t.Helper()
				runGit(t, dir, "remote", "add", "origin", "git@tangled.org:upstream.example/project")
				runGit(t, dir, "remote", "add", "fork", "git@tangled.org:alice.example/project")
				runGit(t, dir, "remote", "add", "other", "git@tangled.org:other.example/project")
				runGit(t, dir, "config", "remote.pushDefault", "other")
				runGit(t, dir, "config", "branch.feature.pushRemote", "fork")
			},
			want: []RepoContext{{Handle: "alice.example", Repo: "project"}},
		},
		{
			name: "remote.pushDefault overrides branch.remote and origin",
			setup: func(t *testing.T, dir string) {
				t.Helper()
				runGit(t, dir, "remote", "add", "origin", "git@tangled.org:upstream.example/project")
				runGit(t, dir, "remote", "add", "fork", "git@tangled.org:alice.example/project")
				runGit(t, dir, "config", "branch.feature.remote", "origin")
				runGit(t, dir, "config", "remote.pushDefault", "fork")
			},
			want: []RepoContext{{Handle: "alice.example", Repo: "project"}},
		},
		{
			name: "origin pushurl overrides origin fetch url",
			setup: func(t *testing.T, dir string) {
				t.Helper()
				runGit(t, dir, "remote", "add", "origin", "git@tangled.org:upstream.example/project")
				runGit(t, dir, "remote", "set-url", "--push", "origin", "git@tangled.org:alice.example/project")
			},
			want: []RepoContext{{Handle: "alice.example", Repo: "project"}},
		},
		{
			name: "multiple push URLs return all distinct Tangled candidates",
			setup: func(t *testing.T, dir string) {
				t.Helper()
				runGit(t, dir, "remote", "add", "origin", "git@tangled.org:upstream.example/project")
				runGit(t, dir, "remote", "set-url", "--push", "--add", "origin", "git@tangled.org:upstream.example/project")
				runGit(t, dir, "remote", "set-url", "--push", "--add", "origin", "git@tangled.org:alice.example/project")
			},
			want: []RepoContext{
				{Handle: "upstream.example", Repo: "project"},
				{Handle: "alice.example", Repo: "project"},
			},
		},
		{
			name: "no origin and no push config errors",
			setup: func(t *testing.T, dir string) {
				t.Helper()
				runGit(t, dir, "remote", "add", "upstream", "git@tangled.org:upstream.example/project")
			},
			wantErr: `no push remote configured for branch "feature"`,
		},
		{
			name: "non-Tangled push URL errors",
			setup: func(t *testing.T, dir string) {
				t.Helper()
				runGit(t, dir, "remote", "add", "origin", "git@tangled.org:upstream.example/project")
				runGit(t, dir, "remote", "set-url", "--push", "origin", "https://example.com/not-tangled.git")
			},
			wantErr: `has no Tangled repository URL`,
		},
		{
			name: "preferred target remote does not override push source remote",
			setup: func(t *testing.T, dir string) {
				t.Helper()
				runGit(t, dir, "remote", "add", "origin", "https://tangled.org/alice.example/fork")
				runGit(t, dir, "remote", "add", "upstream", "https://tangled.org/upstream.example/project")
				runGit(t, dir, "config", "remote.upstream.tangled-resolved", "base")
			},
			want: []RepoContext{{Handle: "alice.example", Repo: "fork"}},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repoDir := newPullBaseTestRepo(t)
			tt.setup(t, repoDir)
			got, err := NewClient(nil, nil).DetectPushRepoCandidates(context.Background(), repoDir, "feature")
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("DetectPushRepoCandidates() error = %v, want substring %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("DetectPushRepoCandidates() error = %v", err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("DetectPushRepoCandidates() = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestPreferredTargetRemoteCoexistsWithPushSourceDetection(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	repoDir := newPullBaseTestRepo(t)
	runGit(t, repoDir, "remote", "add", "origin", "https://tangled.org/alice.example/fork")
	runGit(t, repoDir, "remote", "add", "upstream", "https://tangled.org/upstream.example/project")
	runGit(t, repoDir, "config", "remote.upstream.tangled-resolved", "base")
	t.Chdir(repoDir)

	client := NewClient(nil, nil)
	targetCandidates, err := client.DetectRepoCandidatesFromCWD(context.Background())
	if err != nil {
		t.Fatalf("DetectRepoCandidatesFromCWD() error = %v", err)
	}
	wantTarget := []RepoContext{{Handle: "upstream.example", Repo: "project", PreferredRemote: "upstream"}}
	if !reflect.DeepEqual(targetCandidates, wantTarget) {
		t.Fatalf("DetectRepoCandidatesFromCWD() = %+v, want %+v", targetCandidates, wantTarget)
	}

	pushCandidates, err := client.DetectPushRepoCandidates(context.Background(), repoDir, "feature")
	if err != nil {
		t.Fatalf("DetectPushRepoCandidates() error = %v", err)
	}
	wantPush := []RepoContext{{Handle: "alice.example", Repo: "fork"}}
	if !reflect.DeepEqual(pushCandidates, wantPush) {
		t.Fatalf("DetectPushRepoCandidates() = %+v, want %+v", pushCandidates, wantPush)
	}
}

func assertResolvedSSHRemotes(t *testing.T, sshBinDir string) {
	t.Helper()
	t.Setenv("GIT_SSH_COMMAND", "")
	t.Setenv("GIT_SSH", "")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("PATH", sshBinDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	repo := newPullBaseTestRepo(t)
	runGit(t, repo, "remote", "add", "origin", "git@work:alice.example/fork")
	runGit(t, repo, "config", "branch.main.remote", "ssh://mirror@work:2222/alice.example/upstream")
	runGit(t, repo, "config", "branch.main.pushRemote", "git@tangled.org:alice.example/other")
	t.Chdir(repo)
	got, err := DetectRepoCandidatesFromCWD(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := []RepoContext{
		{Handle: "alice.example", Repo: "fork"},
		{KnotHost: "knot.example", Handle: "alice.example", Repo: "upstream"},
		{KnotHost: "other.example", Handle: "alice.example", Repo: "other"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func TestDetectSSHRemotesWithUserSpecificHostnames(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fixture uses a POSIX shell wrapper")
	}
	ssh, err := exec.LookPath("ssh")
	if err != nil {
		t.Skip("requires OpenSSH")
	}
	// Minimal containers without /etc/passwd (such as unsandboxed Nixery
	// builds) fail OpenSSH's getpwuid startup check before reading any config.
	if out, err := exec.CommandContext(t.Context(), ssh, "-F", os.DevNull, "-G", "example.com").CombinedOutput(); err != nil { //nolint:gosec // probes local OpenSSH binary located via LookPath
		msg := strings.TrimSpace(string(out))
		if strings.Contains(msg, "No user exists for uid") || strings.Contains(msg, "You don't exist") {
			t.Skipf("requires passwd entry for OpenSSH: %s", msg)
		}
		t.Fatalf("ssh -G probe failed: %v (%s)", err, msg)
	}
	dir := t.TempDir()
	configPath := filepath.Join(dir, "config")
	t.Setenv("TEST_SSH", ssh)
	t.Setenv("TEST_SSH_CONFIG", configPath)
	config := `Match originalhost work user git
    HostName tangled.org
Match originalhost work user mirror exec "test %p = 2222"
    HostName knot.example
Host tangled.org
    HostName other.example
`
	if err := os.WriteFile(configPath, []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "ssh"), []byte("#!/bin/sh\nexec \"$TEST_SSH\" -F \"$TEST_SSH_CONFIG\" \"$@\"\n"), 0o700); err != nil { //nolint:gosec // test ssh wrapper script must be executable
		t.Fatal(err)
	}
	assertResolvedSSHRemotes(t, dir)
}

func TestDetectSSHRemotesParsesSSHConfigOutput(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fixture uses a POSIX shell stub")
	}
	dir := t.TempDir()
	stub := `#!/bin/sh
case "$*" in
  "-G -l git -- work") printf 'hostname tangled.org\n' ;;
  "-G -l mirror -p 2222 -- work") printf 'hostname knot.example\n' ;;
  "-G -l git -- tangled.org") printf 'hostname other.example\n' ;;
  *) exit 1 ;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "ssh"), []byte(stub), 0o700); err != nil { //nolint:gosec // test ssh stub script must be executable
		t.Fatal(err)
	}
	assertResolvedSSHRemotes(t, dir)
}

func TestSSHLookupWithoutOpenSSH(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	remote, err := url.Parse("ssh://git@knot.example/owner.example/project")
	if err != nil {
		t.Fatal(err)
	}
	if got := make(sshAliases).hostname(t.Context(), remote); got != "knot.example" {
		t.Fatalf("hostname = %q, want literal Knot host", got)
	}
}

func FuzzParseRepoCandidate(f *testing.F) {
	f.Add("https://tangled.org/owner.test/repo")
	f.Add("git@knot.example:did:plc:abc123")
	f.Fuzz(func(t *testing.T, remote string) {
		if len(remote) > 16<<10 {
			t.Skip()
		}
		_, _ = parseRepoCandidate(remote, nil)
	})
}
