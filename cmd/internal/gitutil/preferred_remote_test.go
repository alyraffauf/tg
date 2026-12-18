package gitutil

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestPreferredRemotePersistInspectAndUnset(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")

	repoDir := newPullBaseTestRepo(t)
	runGit(t, repoDir, "remote", "add", "origin", "git@tangled.org:alice.example/fork")
	runGit(t, repoDir, "remote", "add", "upstream", "https://tangled.org/tangled.org/core")
	runGit(t, repoDir, "remote", "add", "my.Upstream/1", "git@tangled.org:bob.example/core")
	t.Chdir(repoDir)

	client := NewClient(nil, nil)
	ctx := context.Background()

	// Without a preference, origin is checked first.
	candidates, err := client.DetectRepoCandidatesFromCWD(ctx)
	if err != nil {
		t.Fatalf("DetectRepoCandidatesFromCWD() error = %v", err)
	}
	if len(candidates) != 3 || candidates[0].Handle != "alice.example" || candidates[0].PreferredRemote != "" {
		t.Fatalf("initial candidates = %+v", candidates)
	}

	// Persist upstream as preferred.
	cleared, err := client.SetPreferredRemote(ctx, "upstream")
	if err != nil {
		t.Fatalf("SetPreferredRemote(upstream) error = %v", err)
	}
	if len(cleared) != 0 {
		t.Fatalf("initial cleared = %v, want empty", cleared)
	}

	// Verify official tangled CLI config key and value.
	gotConfig := strings.TrimSpace(gitOutputForTest(t, repoDir, "config", "--local", "--get", "remote.upstream.tangled-resolved"))
	if gotConfig != "base" {
		t.Fatalf("remote.upstream.tangled-resolved = %q, want %q", gotConfig, "base")
	}

	// Detection now uses only upstream.
	candidates, err = client.DetectRepoCandidatesFromCWD(ctx)
	if err != nil {
		t.Fatalf("DetectRepoCandidatesFromCWD() with preferred error = %v", err)
	}
	want := []RepoContext{{Handle: "tangled.org", Repo: "core", PreferredRemote: "upstream"}}
	if !reflect.DeepEqual(candidates, want) {
		t.Fatalf("candidates = %+v, want %+v", candidates, want)
	}

	// Inspect orders preferred remote first.
	inspection, err := client.InspectRemotes(ctx)
	if err != nil {
		t.Fatalf("InspectRemotes() error = %v", err)
	}
	if !slices.Equal(inspection.Preferred, []string{"upstream"}) {
		t.Fatalf("Preferred = %v, want [upstream]", inspection.Preferred)
	}
	if len(inspection.Remotes) != 3 || inspection.Remotes[0].Name != "upstream" || !inspection.Remotes[0].Preferred {
		t.Fatalf("Remotes[0] = %+v", inspection.Remotes)
	}
	if inspection.Remotes[1].Name != "origin" || inspection.Remotes[1].Preferred {
		t.Fatalf("Remotes[1] = %+v", inspection.Remotes[1])
	}

	// Switch preference to a remote name with dots, uppercase, and a slash.
	cleared, err = client.SetPreferredRemote(ctx, "my.Upstream/1")
	if err != nil {
		t.Fatalf("SetPreferredRemote(my.Upstream/1) error = %v", err)
	}
	if !slices.Equal(cleared, []string{"upstream"}) {
		t.Fatalf("cleared = %v, want [upstream]", cleared)
	}
	candidates, err = client.DetectRepoCandidatesFromCWD(ctx)
	if err != nil {
		t.Fatalf("DetectRepoCandidatesFromCWD() after switch error = %v", err)
	}
	want = []RepoContext{{Handle: "bob.example", Repo: "core", PreferredRemote: "my.Upstream/1"}}
	if !reflect.DeepEqual(candidates, want) {
		t.Fatalf("candidates = %+v, want %+v", candidates, want)
	}

	// Duplicate values on the same key are cleanly unset.
	runGit(t, repoDir, "config", "--local", "--add", "remote.my.Upstream/1.tangled-resolved", "did:plc:extra")
	unsetRes, err := client.UnsetPreferredRemote(ctx)
	if err != nil {
		t.Fatalf("UnsetPreferredRemote() error = %v", err)
	}
	if !slices.Equal(unsetRes.Cleared, []string{"my.Upstream/1"}) || len(unsetRes.Remaining) != 0 {
		t.Fatalf("UnsetPreferredRemote() = %+v", unsetRes)
	}

	// Unsetting again is idempotent.
	unsetRes, err = client.UnsetPreferredRemote(ctx)
	if err != nil {
		t.Fatalf("second UnsetPreferredRemote() error = %v", err)
	}
	if len(unsetRes.Cleared) != 0 || len(unsetRes.Remaining) != 0 {
		t.Fatalf("second UnsetPreferredRemote() = %+v", unsetRes)
	}

	// Detection returns to origin-first.
	candidates, err = client.DetectRepoCandidatesFromCWD(ctx)
	if err != nil {
		t.Fatalf("DetectRepoCandidatesFromCWD() after unset error = %v", err)
	}
	if len(candidates) != 3 || candidates[0].Handle != "alice.example" || candidates[0].PreferredRemote != "" {
		t.Fatalf("post-unset candidates = %+v", candidates)
	}
}

func TestPreferredRemoteEdgeCases(t *testing.T) {
	t.Run("empty value treated as unset", func(t *testing.T) {
		t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
		t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
		repoDir := newPullBaseTestRepo(t)
		runGit(t, repoDir, "remote", "add", "origin", "git@tangled.org:alice.example/origin")
		runGit(t, repoDir, "remote", "add", "upstream", "git@tangled.org:bob.example/upstream")
		runGit(t, repoDir, "config", "--local", "remote.upstream.tangled-resolved", "")
		t.Chdir(repoDir)

		got, err := NewClient(nil, nil).DetectRepoCandidatesFromCWD(context.Background())
		if err != nil {
			t.Fatalf("DetectRepoCandidatesFromCWD() error = %v", err)
		}
		if len(got) != 2 || got[0].Handle != "alice.example" {
			t.Fatalf("got = %+v, want origin first", got)
		}
	})

	t.Run("non-base value from tangled CLI is honored", func(t *testing.T) {
		t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
		t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
		repoDir := newPullBaseTestRepo(t)
		runGit(t, repoDir, "remote", "add", "origin", "git@tangled.org:alice.example/origin")
		runGit(t, repoDir, "remote", "add", "upstream", "git@tangled.org:bob.example/upstream")
		runGit(t, repoDir, "config", "--local", "remote.upstream.tangled-resolved", "did:plc:repo")
		t.Chdir(repoDir)

		got, err := NewClient(nil, nil).DetectRepoCandidatesFromCWD(context.Background())
		if err != nil {
			t.Fatalf("DetectRepoCandidatesFromCWD() error = %v", err)
		}
		want := []RepoContext{{Handle: "bob.example", Repo: "upstream", PreferredRemote: "upstream"}}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("got = %+v, want %+v", got, want)
		}
	})

	t.Run("preferred remote without valid URL fails instead of falling back to origin", func(t *testing.T) {
		t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
		t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
		repoDir := newPullBaseTestRepo(t)
		runGit(t, repoDir, "remote", "add", "origin", "git@tangled.org:alice.example/origin")
		runGit(t, repoDir, "config", "--local", "remote.ghost.tangled-resolved", "base")
		t.Chdir(repoDir)

		_, err := NewClient(nil, nil).DetectRepoCandidatesFromCWD(context.Background())
		if err == nil || !strings.Contains(err.Error(), `preferred Git remote "ghost"`) || !strings.Contains(err.Error(), "tg repo set-default --unset") {
			t.Fatalf("error = %v, want actionable preferred-remote error", err)
		}
	})

	t.Run("unset reports remaining global preference", func(t *testing.T) {
		globalCfg := filepath.Join(t.TempDir(), "gitconfig")
		if err := os.WriteFile(globalCfg, []byte("[remote \"upstream\"]\n\ttangled-resolved = base\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("GIT_CONFIG_GLOBAL", globalCfg)
		t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
		repoDir := newPullBaseTestRepo(t)
		runGit(t, repoDir, "remote", "add", "origin", "git@tangled.org:alice.example/origin")
		runGit(t, repoDir, "config", "--local", "remote.origin.tangled-resolved", "base")
		t.Chdir(repoDir)

		res, err := NewClient(nil, nil).UnsetPreferredRemote(context.Background())
		if err != nil {
			t.Fatalf("UnsetPreferredRemote() error = %v", err)
		}
		if !slices.Equal(res.Cleared, []string{"origin"}) || !slices.Equal(res.Remaining, []string{"upstream"}) {
			t.Fatalf("UnsetPreferredRemote() = %+v, want Cleared=[origin] Remaining=[upstream]", res)
		}
	})

	t.Run("local preference overrides global preference for another remote", func(t *testing.T) {
		globalCfg := filepath.Join(t.TempDir(), "gitconfig")
		if err := os.WriteFile(globalCfg, []byte("[remote \"origin\"]\n\ttangled-resolved = base\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("GIT_CONFIG_GLOBAL", globalCfg)
		t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
		repoDir := newPullBaseTestRepo(t)
		runGit(t, repoDir, "remote", "add", "origin", "git@tangled.org:alice.example/origin")
		runGit(t, repoDir, "remote", "add", "upstream", "git@tangled.org:bob.example/upstream")
		t.Chdir(repoDir)

		client := NewClient(nil, nil)
		if _, err := client.SetPreferredRemote(context.Background(), "upstream"); err != nil {
			t.Fatalf("SetPreferredRemote(upstream) error = %v", err)
		}
		got, err := client.DetectRepoCandidatesFromCWD(context.Background())
		if err != nil {
			t.Fatalf("DetectRepoCandidatesFromCWD() error = %v", err)
		}
		want := []RepoContext{{Handle: "bob.example", Repo: "upstream", PreferredRemote: "upstream"}}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("got = %+v, want %+v", got, want)
		}
	})

	t.Run("higher-precedence command scope override rejects SetPreferredRemote", func(t *testing.T) {
		t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
		t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
		t.Setenv("GIT_CONFIG_COUNT", "1")
		t.Setenv("GIT_CONFIG_KEY_0", "remote.origin.tangled-resolved")
		t.Setenv("GIT_CONFIG_VALUE_0", "base")
		repoDir := newPullBaseTestRepo(t)
		runGit(t, repoDir, "remote", "add", "origin", "git@tangled.org:alice.example/origin")
		runGit(t, repoDir, "remote", "add", "upstream", "git@tangled.org:bob.example/upstream")
		t.Chdir(repoDir)

		_, err := NewClient(nil, nil).SetPreferredRemote(context.Background(), "upstream")
		if err == nil || !strings.Contains(err.Error(), "higher precedence") {
			t.Fatalf("SetPreferredRemote() error = %v, want higher-precedence override error", err)
		}
	})

	t.Run("higher-precedence empty value masks SetPreferredRemote", func(t *testing.T) {
		t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
		t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
		t.Setenv("GIT_CONFIG_COUNT", "1")
		t.Setenv("GIT_CONFIG_KEY_0", "remote.upstream.tangled-resolved")
		t.Setenv("GIT_CONFIG_VALUE_0", "")
		repoDir := newPullBaseTestRepo(t)
		runGit(t, repoDir, "remote", "add", "upstream", "git@tangled.org:bob.example/upstream")
		t.Chdir(repoDir)

		_, err := NewClient(nil, nil).SetPreferredRemote(context.Background(), "upstream")
		if err == nil || !strings.Contains(err.Error(), "empty value") {
			t.Fatalf("SetPreferredRemote() error = %v, want empty-value override error", err)
		}
	})

	t.Run("push-only and refspec-only remotes do not block inspection or detection", func(t *testing.T) {
		t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
		t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
		repoDir := newPullBaseTestRepo(t)
		runGit(t, repoDir, "config", "--local", "remote.refspec-only.fetch", "+refs/heads/*:refs/remotes/refspec-only/*")
		runGit(t, repoDir, "config", "--local", "remote.push-only.pushurl", "git@tangled.org:alice.example/pushonly")
		runGit(t, repoDir, "remote", "add", "upstream", "https://tangled.org/tangled.org/core")
		t.Chdir(repoDir)

		client := NewClient(nil, nil)
		inspection, err := client.InspectRemotes(context.Background())
		if err != nil {
			t.Fatalf("InspectRemotes() error = %v", err)
		}
		var pushOnly *RemoteInfo
		for i := range inspection.Remotes {
			if inspection.Remotes[i].Name == "push-only" {
				pushOnly = &inspection.Remotes[i]
			}
		}
		if pushOnly == nil || len(pushOnly.Candidates) != 1 || pushOnly.Candidates[0].Context.Repo != "pushonly" {
			t.Fatalf("push-only remote = %+v", pushOnly)
		}
		got, err := client.DetectRepoCandidatesFromCWD(context.Background())
		if err != nil {
			t.Fatalf("DetectRepoCandidatesFromCWD() error = %v", err)
		}
		if len(got) != 2 {
			t.Fatalf("got = %+v, want 2 candidates (push-only + upstream)", got)
		}
	})
}

func TestSanitizeRemoteURLStripsCredentialsAcrossSchemes(t *testing.T) {
	tests := []struct {
		name string
		raw  string
		want string
	}{
		{"plain https", "https://tangled.org/aly.gg/tg", "https://tangled.org/aly.gg/tg"},
		{"plain http", "http://tangled.org/aly.gg/tg", "http://tangled.org/aly.gg/tg"},
		{"plain scp git user", "git@tangled.org:aly.gg/tg", "git@tangled.org:aly.gg/tg"},
		{"plain scp git user with @handle", "git@tangled.org:@aly.gg/tg", "git@tangled.org:@aly.gg/tg"},
		{"plain ssh git user", "ssh://git@tangled.org/aly.gg/tg", "ssh://git@tangled.org/aly.gg/tg"},
		{"ssh with password", "ssh://git:SYNTHETIC_MARKER@tangled.org/aly.gg/tg", "ssh://tangled.org/aly.gg/tg"},
		{"ssh with empty password", "ssh://git:@tangled.org/aly.gg/tg", "ssh://tangled.org/aly.gg/tg"},
		{"ssh with non-git user token", "ssh://SYNTHETIC_TOKEN@tangled.org/aly.gg/tg", "ssh://tangled.org/aly.gg/tg"},
		{"ssh with port and password", "ssh://alice:SYNTHETIC_MARKER@knot.example:2222/aly.gg/tg", "ssh://knot.example:2222/aly.gg/tg"},
		{"http with user and password", "http://git:SYNTHETIC_MARKER@tangled.org/aly.gg/tg", "http://tangled.org/aly.gg/tg"},
		{"http with bearer token username", "http://SYNTHETIC_TOKEN@tangled.org/aly.gg/tg", "http://tangled.org/aly.gg/tg"},
		{"https with user and password", "https://user:SYNTHETIC_MARKER@tangled.org/aly.gg/tg", "https://tangled.org/aly.gg/tg"},
		{"https with bearer token username", "https://SYNTHETIC_TOKEN@knot.example/aly.gg/tg", "https://knot.example/aly.gg/tg"},
		{"git scheme with password", "git://user:SYNTHETIC_MARKER@tangled.org/aly.gg/tg", "git://tangled.org/aly.gg/tg"},
		{"scp with password", "git:SYNTHETIC_MARKER@tangled.org:aly.gg/tg", "tangled.org:aly.gg/tg"},
		{"scp with non-git token user", "SYNTHETIC_TOKEN@tangled.org:aly.gg/tg", "tangled.org:aly.gg/tg"},
		{"scp with extra at in userinfo", "git@SYNTHETIC_MARKER@tangled.org:aly.gg/tg", "tangled.org:aly.gg/tg"},
		{"http with query and fragment", "http://tangled.org/aly.gg/tg?token=SYNTHETIC_MARKER#frag", "http://tangled.org/aly.gg/tg"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := SanitizeRemoteURL(tt.raw)
			if got != tt.want {
				t.Fatalf("SanitizeRemoteURL(%q) = %q, want %q", tt.raw, got, tt.want)
			}
			if strings.Contains(got, "SYNTHETIC_MARKER") || strings.Contains(got, "SYNTHETIC_TOKEN") {
				t.Fatalf("SanitizeRemoteURL(%q) leaked secret in %q", tt.raw, got)
			}
		})
	}
}

func TestInspectRemotesNeverReturnsCredentials(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	repoDir := newPullBaseTestRepo(t)
	runGit(t, repoDir, "remote", "add", "origin", "ssh://git:SYNTHETIC_MARKER@tangled.org/aly.gg/tg")
	runGit(t, repoDir, "remote", "add", "http-secret", "http://user:SYNTHETIC_HTTP@tangled.org/aly.gg/tg")
	runGit(t, repoDir, "remote", "add", "https-secret", "https://SYNTHETIC_HTTPS@tangled.org/aly.gg/tg")
	t.Chdir(repoDir)

	inspection, err := NewClient(nil, nil).InspectRemotes(context.Background())
	if err != nil {
		t.Fatalf("InspectRemotes() error = %v", err)
	}
	for _, info := range inspection.Remotes {
		for _, u := range info.URLs {
			for _, secret := range []string{"SYNTHETIC_MARKER", "SYNTHETIC_HTTP", "SYNTHETIC_HTTPS"} {
				if strings.Contains(u, secret) {
					t.Fatalf("remote %q URLs leaked %s: %q", info.Name, secret, u)
				}
			}
		}
		for _, cand := range info.Candidates {
			for _, secret := range []string{"SYNTHETIC_MARKER", "SYNTHETIC_HTTP", "SYNTHETIC_HTTPS"} {
				if strings.Contains(cand.URL, secret) {
					t.Fatalf("remote %q candidate URL leaked %s: %q", info.Name, secret, cand.URL)
				}
			}
		}
	}
}
