package gitutil

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
)

func initInternalJJRepo(t *testing.T, root string) string {
	t.Helper()
	storeDir := filepath.Join(root, ".jj", "repo", "store")
	gitDir := filepath.Join(storeDir, "git")
	if err := os.MkdirAll(gitDir, 0o750); err != nil {
		t.Fatalf("mkdir %s: %v", gitDir, err)
	}
	runGit(t, gitDir, "init", "--bare", "--initial-branch=main")
	return gitDir
}

func initColocatedJJRepo(t *testing.T, root string) string {
	t.Helper()
	if err := os.MkdirAll(root, 0o750); err != nil {
		t.Fatalf("mkdir %s: %v", root, err)
	}
	runGit(t, root, "init", "--initial-branch=main")
	runGit(t, root, "config", "user.name", "Test User")
	runGit(t, root, "config", "user.email", "test@example.com")
	storeDir := filepath.Join(root, ".jj", "repo", "store")
	if err := os.MkdirAll(storeDir, 0o750); err != nil {
		t.Fatalf("mkdir %s: %v", storeDir, err)
	}
	writeTestFile(t, filepath.Join(storeDir, "git_target"), "../../../.git")
	return filepath.Join(root, ".git")
}

func installFakeJJ(t *testing.T, script string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell script fake jj requires unix")
	}
	binDir := t.TempDir()
	path := filepath.Join(binDir, "jj")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+script), 0o700); err != nil { //nolint:gosec // test fixture executable in t.TempDir
		t.Fatalf("write fake jj: %v", err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestDiscoverRepoPrecedenceAndBackingStore(t *testing.T) {
	t.Run("internal jj from subdirectory", func(t *testing.T) {
		root := t.TempDir()
		gitDir := initInternalJJRepo(t, root)
		nested := filepath.Join(root, "a", "b")
		if err := os.MkdirAll(nested, 0o750); err != nil {
			t.Fatal(err)
		}
		repo, found, err := discoverRepo(nested)
		if err != nil {
			t.Fatalf("discoverRepo() error = %v", err)
		}
		if !found || repo.Kind != RepoKindJJ || repo.Root != root || repo.GitDir != gitDir {
			t.Fatalf("discoverRepo() = %+v, found=%v, want jj root=%q gitDir=%q", repo, found, root, gitDir)
		}
	})

	t.Run("colocated jj wins over git", func(t *testing.T) {
		root := t.TempDir()
		gitDir := initColocatedJJRepo(t, root)
		repo, found, err := discoverRepo(root)
		if err != nil {
			t.Fatalf("discoverRepo() error = %v", err)
		}
		if !found || repo.Kind != RepoKindJJ || repo.Root != root || repo.GitDir != gitDir {
			t.Fatalf("discoverRepo() = %+v, found=%v, want colocated jj root=%q gitDir=%q", repo, found, root, gitDir)
		}
	})

	t.Run("secondary jj workspace follows .jj/repo pointer", func(t *testing.T) {
		base := t.TempDir()
		primary := filepath.Join(base, "primary")
		gitDir := initInternalJJRepo(t, primary)
		secondary := filepath.Join(base, "secondary")
		if err := os.MkdirAll(filepath.Join(secondary, ".jj"), 0o750); err != nil {
			t.Fatal(err)
		}
		writeTestFile(t, filepath.Join(secondary, ".jj", "repo"), "../../primary/.jj/repo")

		repo, found, err := discoverRepo(secondary)
		if err != nil {
			t.Fatalf("discoverRepo() error = %v", err)
		}
		if !found || repo.Kind != RepoKindJJ || repo.Root != secondary || repo.GitDir != gitDir {
			t.Fatalf("discoverRepo() = %+v, found=%v, want jj root=%q gitDir=%q", repo, found, secondary, gitDir)
		}
	})

	t.Run("nearer git wins over outer jj", func(t *testing.T) {
		outer := t.TempDir()
		initInternalJJRepo(t, outer)
		inner := filepath.Join(outer, "vendor", "lib")
		if err := os.MkdirAll(inner, 0o750); err != nil {
			t.Fatal(err)
		}
		runGit(t, inner, "init", "--initial-branch=main")

		repo, found, err := discoverRepo(inner)
		if err != nil {
			t.Fatalf("discoverRepo() error = %v", err)
		}
		if !found || repo.Kind != RepoKindGit || repo.Root != inner {
			t.Fatalf("discoverRepo() = %+v, found=%v, want git root=%q", repo, found, inner)
		}
	})

	t.Run("outside repository returns not found", func(t *testing.T) {
		dir := t.TempDir()
		repo, found, err := discoverRepo(dir)
		if err != nil || found {
			t.Fatalf("discoverRepo() = %+v, found=%v, err=%v; want not found", repo, found, err)
		}
	})
}

func TestDetectRepoCandidatesInJJWorkspaces(t *testing.T) {
	t.Run("internal jj reads backing git remotes from subdirectory", func(t *testing.T) {
		root := t.TempDir()
		gitDir := initInternalJJRepo(t, root)
		runGit(t, gitDir, "remote", "add", "upstream", "https://tangled.org/upstream.test/repo")
		runGit(t, gitDir, "remote", "add", "origin", "git@tangled.org:alice.test/repo")
		nested := filepath.Join(root, "pkg", "sub")
		if err := os.MkdirAll(nested, 0o750); err != nil {
			t.Fatal(err)
		}
		t.Chdir(nested)

		got, err := NewClient(nil, nil).DetectRepoCandidatesFromCWD(context.Background())
		if err != nil {
			t.Fatalf("DetectRepoCandidatesFromCWD() error = %v", err)
		}
		want := []RepoContext{
			{Handle: "alice.test", Repo: "repo"},
			{Handle: "upstream.test", Repo: "repo"},
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("DetectRepoCandidatesFromCWD() = %+v, want %+v", got, want)
		}
	})

	t.Run("inner jj hides outer git remotes", func(t *testing.T) {
		outer := t.TempDir()
		runGit(t, outer, "init", "--initial-branch=main")
		runGit(t, outer, "remote", "add", "origin", "https://tangled.org/outer.test/repo")
		inner := filepath.Join(outer, "inner")
		gitDir := initInternalJJRepo(t, inner)
		runGit(t, gitDir, "remote", "add", "origin", "https://tangled.org/inner.test/repo")
		t.Chdir(inner)

		got, err := NewClient(nil, nil).DetectRepoCandidatesFromCWD(context.Background())
		if err != nil {
			t.Fatalf("DetectRepoCandidatesFromCWD() error = %v", err)
		}
		want := []RepoContext{{Handle: "inner.test", Repo: "repo"}}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("DetectRepoCandidatesFromCWD() = %+v, want %+v", got, want)
		}
	})

	t.Run("secondary jj workspace reads primary remotes", func(t *testing.T) {
		base := t.TempDir()
		primary := filepath.Join(base, "primary")
		gitDir := initInternalJJRepo(t, primary)
		runGit(t, gitDir, "remote", "add", "origin", "https://tangled.org/did:plc:repo123")
		secondary := filepath.Join(base, "secondary")
		if err := os.MkdirAll(filepath.Join(secondary, ".jj"), 0o750); err != nil {
			t.Fatal(err)
		}
		writeTestFile(t, filepath.Join(secondary, ".jj", "repo"), "../../primary/.jj/repo")
		t.Chdir(secondary)

		got, err := NewClient(nil, nil).DetectRepoCandidatesFromCWD(context.Background())
		if err != nil {
			t.Fatalf("DetectRepoCandidatesFromCWD() error = %v", err)
		}
		want := []RepoContext{{RepoDID: "did:plc:repo123"}}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("DetectRepoCandidatesFromCWD() = %+v, want %+v", got, want)
		}
	})

	t.Run("jj without backing git dir falls back to jj git remote list", func(t *testing.T) {
		root := t.TempDir()
		if err := os.MkdirAll(filepath.Join(root, ".jj"), 0o750); err != nil {
			t.Fatal(err)
		}
		installFakeJJ(t, `
for arg in "$@"; do
  if [ "$arg" = "list" ]; then
    printf 'upstream https://tangled.org/up.test/repo\norigin git@tangled.org:alice.test/repo\n'
    exit 0
  fi
done
exit 1
`)
		t.Chdir(root)

		got, err := NewClient(nil, nil).DetectRepoCandidatesFromCWD(context.Background())
		if err != nil {
			t.Fatalf("DetectRepoCandidatesFromCWD() error = %v", err)
		}
		want := []RepoContext{
			{Handle: "alice.test", Repo: "repo"},
			{Handle: "up.test", Repo: "repo"},
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("DetectRepoCandidatesFromCWD() = %+v, want %+v", got, want)
		}
	})
}

func TestJJBookmarksAndRevisions(t *testing.T) {
	root := t.TempDir()
	initColocatedJJRepo(t, root)
	commitTestFile(t, root, "a.txt", "a\n", "base")
	baseOID := gitOutputForTest(t, root, "rev-parse", "HEAD")
	commitTestFile(t, root, "b.txt", "b\n", "feature")
	featOID := gitOutputForTest(t, root, "rev-parse", "HEAD")
	runGit(t, root, "remote", "add", "origin", "https://tangled.org/alice.test/repo")
	runGit(t, root, "remote", "add", "upstream", "https://tangled.org/up.test/repo")
	runGit(t, root, "update-ref", "refs/remotes/origin/main", baseOID)
	runGit(t, root, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")
	// Detach HEAD like colocated jj does.
	runGit(t, root, "checkout", "--detach", featOID)

	installFakeJJ(t, `
args="$*"
case "$args" in
  *"bookmark list --all-remotes"*)
    printf 'main\t\t`+baseOID+`\n'
    printf 'main\torigin\t`+baseOID+`\n'
    printf 'release/2026\tupstream\t`+baseOID+`\n'
    printf 'feat/jj-support\t\t`+featOID+`\n'
    printf 'conflicted\t\tCONFLICT\n'
    printf 'upstream/main\t\t`+featOID+`\n'
    printf 'main\tupstream\t`+baseOID+`\n'
    exit 0
    ;;
  *"log --no-graph -r"*)
    rev=""
    prev=""
    for a in "$@"; do
      if [ "$prev" = "-r" ]; then
        rev="$a"
        break
      fi
      prev="$a"
    done
    case "$rev" in
      '(::@ ~ ::(bookmarks(exact:"main") | remote_bookmarks(exact:"main"))) & bookmarks()')
        printf 'z-top\ta-top\n'
        printf 'below\n'
        exit 0
        ;;
      "(::@ ~ ::`+baseOID+`) & bookmarks()")
        printf 'z-top\ta-top\n'
        printf 'below\n'
        exit 0
        ;;
      "::@ & bookmarks()")
        printf 'feat/jj-support\n'
        printf 'main\n'
        exit 0
        ;;
      "@-"|"kxyz")
        printf '`+featOID+`\n'
        exit 0
        ;;
      "multi")
        printf '`+featOID+`\n`+baseOID+`\n'
        exit 0
        ;;
    esac
    exit 1
    ;;
esac
exit 1
`)

	client := NewClient(nil, nil)
	ctx := context.Background()

	t.Run("CurrentBranch picks unique nearest bookmark", func(t *testing.T) {
		got, err := client.CurrentBranch(ctx, root)
		if err != nil || got != "feat/jj-support" {
			t.Fatalf("CurrentBranch() = %q, %v; want feat/jj-support", got, err)
		}
	})

	t.Run("CandidateBranches orders nearest commit first and sorts within commit", func(t *testing.T) {
		got, err := client.CandidateBranches(ctx, root, "main")
		if err != nil {
			t.Fatalf("CandidateBranches() error = %v", err)
		}
		want := []string{"a-top", "z-top", "below"}
		if !slices.Equal(got, want) {
			t.Fatalf("CandidateBranches() = %q, want %q", got, want)
		}
	})

	t.Run("ResolveCommit handles bookmarks, HEAD, change IDs, OIDs, and conflicts", func(t *testing.T) {
		for _, tc := range []struct {
			rev     string
			want    string
			wantErr string
		}{
			{rev: baseOID, want: baseOID},
			{rev: "feat/jj-support", want: featOID},
			{rev: "refs/heads/feat/jj-support", want: featOID},
			{rev: "main@origin", want: baseOID},
			{rev: "HEAD", want: featOID},
			{rev: "@-", want: featOID},
			{rev: "kxyz", want: featOID},
			{rev: "conflicted", wantErr: "conflicted"},
			{rev: "multi", wantErr: "multiple commits"},
		} {
			got, err := client.ResolveCommit(ctx, root, tc.rev)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Errorf("ResolveCommit(%q) = %q, %v; want error containing %q", tc.rev, got, err, tc.wantErr)
				}
				continue
			}
			if err != nil || got != tc.want {
				t.Errorf("ResolveCommit(%q) = %q, %v; want %q", tc.rev, got, err, tc.want)
			}
		}
	})

	t.Run("ResolvePullBase supports local, remote, and jj bookmark@remote bases", func(t *testing.T) {
		for _, tc := range []struct {
			base         string
			wantBranch   string
			wantRevision string
			wantErr      string
		}{
			{base: "main", wantBranch: "main", wantRevision: baseOID},
			{base: "feat/jj-support", wantBranch: "feat/jj-support", wantRevision: featOID},
			{base: "main@origin", wantBranch: "main", wantRevision: baseOID},
			{base: "release/2026@upstream", wantBranch: "release/2026", wantRevision: baseOID},
			{base: "origin/main", wantBranch: "main", wantRevision: baseOID},
			{base: "upstream/release/2026", wantBranch: "release/2026", wantRevision: baseOID},
			{base: "refs/heads/main", wantBranch: "main", wantRevision: baseOID},
			{base: "refs/remotes/upstream/release/2026", wantBranch: "release/2026", wantRevision: baseOID},
			{base: "upstream/main", wantErr: "ambiguous"},
			{base: "conflicted", wantErr: "conflicted"},
			{base: "HEAD", wantErr: "unambiguous"},
			{base: "@-", wantErr: "unambiguous"},
			{base: "refs/heads/HEAD", wantErr: "reserved branch name HEAD"},
			{base: "HEAD@origin", wantErr: "reserved branch name HEAD"},
		} {
			got, err := client.ResolvePullBase(ctx, root, tc.base)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Errorf("ResolvePullBase(%q) = %+v, %v; want error containing %q", tc.base, got, err, tc.wantErr)
				}
				continue
			}
			if err != nil || got.Branch != tc.wantBranch || got.Revision != tc.wantRevision {
				t.Errorf("ResolvePullBase(%q) = %+v, %v; want branch=%q rev=%q", tc.base, got, err, tc.wantBranch, tc.wantRevision)
			}
		}
	})

	t.Run("CandidateBranches uses commit OID boundary when onto is a full OID", func(t *testing.T) {
		got, err := client.CandidateBranches(ctx, root, baseOID)
		if err != nil {
			t.Fatalf("CandidateBranches(oid) error = %v", err)
		}
		want := []string{"a-top", "z-top", "below"}
		if !slices.Equal(got, want) {
			t.Fatalf("CandidateBranches(oid) = %q, want %q", got, want)
		}
	})

	t.Run("GeneratePatch resolves jj HEAD and bookmarks", func(t *testing.T) {
		patch, err := client.GeneratePatch(ctx, root, "main", "HEAD")
		if err != nil {
			t.Fatalf("GeneratePatch(main, HEAD) error = %v", err)
		}
		if len(patch) == 0 {
			t.Fatal("GeneratePatch() returned empty patch")
		}
	})

	t.Run("DefaultPullBase and MergeBase use jj backing git store", func(t *testing.T) {
		base, err := client.DefaultPullBase(ctx, root)
		if err != nil || base.Branch != "main" || base.Revision != baseOID {
			t.Fatalf("DefaultPullBase() = %+v, %v; want main@%s", base, err, baseOID)
		}
		mb, err := client.MergeBase(ctx, root, baseOID, featOID)
		if err != nil || mb != baseOID {
			t.Fatalf("MergeBase() = %q, %v; want %q", mb, err, baseOID)
		}
	})
}

func TestCandidateBranchesInGitCheckout(t *testing.T) {
	repoDir := newPullBaseTestRepo(t)
	client := NewClient(nil, nil)
	ctx := context.Background()

	got, err := client.CandidateBranches(ctx, repoDir, "main")
	if err != nil || !slices.Equal(got, []string{"main"}) {
		t.Fatalf("CandidateBranches() on main = %q, %v", got, err)
	}
	runGit(t, repoDir, "checkout", "--detach", "HEAD")
	got, err = client.CandidateBranches(ctx, repoDir, "main")
	if err != nil || len(got) != 0 {
		t.Fatalf("CandidateBranches() on detached HEAD = %q, %v; want empty", got, err)
	}
}

func TestCheckoutPatchRejectsInternalJJWorkspace(t *testing.T) {
	root := t.TempDir()
	initInternalJJRepo(t, root)
	err := NewClient(nil, nil).CheckoutPatch(context.Background(), CheckoutPatchParams{
		RepoDir:      root,
		Branch:       "pr-1",
		TargetBranch: "main",
	})
	if err == nil || !strings.Contains(err.Error(), "colocated jj repository") {
		t.Fatalf("CheckoutPatch() error = %v, want colocated jj error", err)
	}
}

func TestDiscoverRepoRejectsNonRegularJJPointerFiles(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("mkfifo requires unix")
	}
	root := t.TempDir()
	jjDir := filepath.Join(root, ".jj")
	if err := os.MkdirAll(jjDir, 0o750); err != nil {
		t.Fatal(err)
	}
	fifo := filepath.Join(jjDir, "repo")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatalf("mkfifo: %v", err)
	}
	_, _, err := discoverRepo(root)
	if err == nil || !strings.Contains(err.Error(), "non-regular file") {
		t.Fatalf("discoverRepo() error = %v, want non-regular file error", err)
	}
}

func runJJ(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "jj", args...) //nolint:gosec // test helper invokes jj with controlled args
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"JJ_CONFIG=",
		"JJ_USER=Test User",
		"JJ_EMAIL=test@example.com",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("jj %v failed: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func TestRealJJIntegration(t *testing.T) {
	if _, err := exec.LookPath("jj"); err != nil {
		t.Skip("jj binary not in PATH")
	}

	client := NewClient(nil, nil)

	t.Run("internal jj repo remotes, stacked bookmarks, revisions, and patch", func(t *testing.T) {
		base := t.TempDir()
		root := filepath.Join(base, "repo")
		runJJ(t, base, "git", "init", "--no-colocate", root)
		runJJ(t, root, "git", "remote", "add", "origin", "git@tangled.org:alice.test/project")

		writeTestFile(t, filepath.Join(root, "a.txt"), "base\n")
		runJJ(t, root, "describe", "-m", "base")
		runJJ(t, root, "bookmark", "create", "main", "-r", "@")
		baseOID := runJJ(t, root, "log", "--no-graph", "-r", "@", "-T", "commit_id")

		runJJ(t, root, "new", "-m", "below")
		writeTestFile(t, filepath.Join(root, "b.txt"), "below\n")
		runJJ(t, root, "bookmark", "create", "below", "-r", "@")

		runJJ(t, root, "new", "-m", "top")
		writeTestFile(t, filepath.Join(root, "c.txt"), "top\n")
		runJJ(t, root, "bookmark", "create", "feat/top", "-r", "@")
		topOID := runJJ(t, root, "log", "--no-graph", "-r", "@", "-T", "commit_id")

		runJJ(t, root, "new")

		nested := filepath.Join(root, "sub", "dir")
		if err := os.MkdirAll(nested, 0o750); err != nil {
			t.Fatal(err)
		}
		t.Chdir(nested)

		kind, err := client.RepoKind(t.Context(), "")
		if err != nil || kind != RepoKindJJ {
			t.Fatalf("RepoKind() = %q, %v; want jj", kind, err)
		}
		candidates, err := client.DetectRepoCandidatesFromCWD(t.Context())
		if err != nil || !reflect.DeepEqual(candidates, []RepoContext{{Handle: "alice.test", Repo: "project"}}) {
			t.Fatalf("DetectRepoCandidatesFromCWD() = %+v, %v", candidates, err)
		}
		pushCandidates, err := client.DetectPushRepoCandidates(t.Context(), nested, "feat/top")
		if err != nil || !reflect.DeepEqual(pushCandidates, []RepoContext{{Handle: "alice.test", Repo: "project"}}) {
			t.Fatalf("DetectPushRepoCandidates(nested) = %+v, %v", pushCandidates, err)
		}

		stackByName, err := client.CandidateBranches(t.Context(), root, "main")
		if err != nil || !slices.Equal(stackByName, []string{"feat/top", "below"}) {
			t.Fatalf("CandidateBranches(main) = %q, %v; want [feat/top below]", stackByName, err)
		}
		stackByOID, err := client.CandidateBranches(t.Context(), root, baseOID)
		if err != nil || !slices.Equal(stackByOID, []string{"feat/top", "below"}) {
			t.Fatalf("CandidateBranches(baseOID) = %q, %v; want [feat/top below]", stackByOID, err)
		}

		cur, err := client.CurrentBranch(t.Context(), root)
		if err != nil || cur != "feat/top" {
			t.Fatalf("CurrentBranch() = %q, %v; want feat/top", cur, err)
		}
		if got, err := client.ResolveCommit(t.Context(), root, "feat/top"); err != nil || got != topOID {
			t.Fatalf("ResolveCommit(feat/top) = %q, %v; want %q", got, err, topOID)
		}
		if got, err := client.ResolveCommit(t.Context(), root, "HEAD"); err != nil || got != topOID {
			t.Fatalf("ResolveCommit(HEAD) = %q, %v; want %q", got, err, topOID)
		}
		if pb, err := client.ResolvePullBase(t.Context(), root, "main"); err != nil || pb.Branch != "main" || pb.Revision != baseOID {
			t.Fatalf("ResolvePullBase(main) = %+v, %v", pb, err)
		}
		if mb, err := client.MergeBase(t.Context(), root, baseOID, topOID); err != nil || mb != baseOID {
			t.Fatalf("MergeBase() = %q, %v; want %q", mb, err, baseOID)
		}
		if msg, err := client.CommitMessage(t.Context(), root, "feat/top"); err != nil || strings.TrimSpace(msg) != "top" {
			t.Fatalf("CommitMessage(feat/top) = %q, %v; want %q", msg, err, "top")
		}
		if msg, err := client.CommitMessage(t.Context(), root, topOID); err != nil || strings.TrimSpace(msg) != "top" {
			t.Fatalf("CommitMessage(topOID) = %q, %v; want %q", msg, err, "top")
		}
		if patch, err := client.GeneratePatch(t.Context(), root, "main", "HEAD"); err != nil || len(patch) == 0 {
			t.Fatalf("GeneratePatch(main, HEAD) len=%d err=%v", len(patch), err)
		}
	})

	t.Run("secondary jj workspace detects remotes and bookmarks", func(t *testing.T) {
		base := t.TempDir()
		primary := filepath.Join(base, "primary")
		secondary := filepath.Join(base, "secondary")
		runJJ(t, base, "git", "init", "--colocate", primary)
		runJJ(t, primary, "git", "remote", "add", "origin", "https://tangled.org/alice.test/ws-repo")
		writeTestFile(t, filepath.Join(primary, "a.txt"), "init\n")
		runJJ(t, primary, "describe", "-m", "init")
		runJJ(t, primary, "bookmark", "create", "main", "-r", "@")
		runJJ(t, primary, "workspace", "add", secondary)

		writeTestFile(t, filepath.Join(secondary, "b.txt"), "ws\n")
		runJJ(t, secondary, "describe", "-m", "ws change")
		runJJ(t, secondary, "bookmark", "create", "ws-feat", "-r", "@")
		runJJ(t, secondary, "new")

		t.Chdir(secondary)
		candidates, err := client.DetectRepoCandidatesFromCWD(t.Context())
		if err != nil || !reflect.DeepEqual(candidates, []RepoContext{{Handle: "alice.test", Repo: "ws-repo"}}) {
			t.Fatalf("DetectRepoCandidatesFromCWD() = %+v, %v", candidates, err)
		}
		stack, err := client.CandidateBranches(t.Context(), secondary, "main")
		if err != nil || !slices.Equal(stack, []string{"ws-feat"}) {
			t.Fatalf("CandidateBranches() = %q, %v; want [ws-feat]", stack, err)
		}
	})
}

func TestDetectRepoCandidatesHonorsPreferredRemoteInJJWorkspaces(t *testing.T) {
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(t.TempDir(), "empty-gitconfig"))

	client := NewClient(nil, nil)

	t.Run("colocated jj honors preferred remote and fails closed when stale", func(t *testing.T) {
		root := t.TempDir()
		runGit(t, root, "init")
		runGit(t, root, "remote", "add", "origin", "git@tangled.org:fork.test/project")
		runGit(t, root, "remote", "add", "upstream", "git@tangled.org:upstream.test/project")
		runGit(t, root, "remote", "add", "localonly", "/tmp/local-mirror.git")
		if err := os.MkdirAll(filepath.Join(root, ".jj", "repo", "store"), 0o750); err != nil {
			t.Fatal(err)
		}
		writeTestFile(t, filepath.Join(root, ".jj", "repo", "store", "git_target"), "../../../.git\n")

		runGit(t, root, "config", "--local", "remote.upstream.tangled-resolved", "base")
		t.Chdir(root)

		candidates, err := client.DetectRepoCandidatesFromCWD(t.Context())
		if err != nil {
			t.Fatalf("DetectRepoCandidatesFromCWD() error = %v", err)
		}
		want := []RepoContext{{Handle: "upstream.test", Repo: "project", PreferredRemote: "upstream"}}
		if !reflect.DeepEqual(candidates, want) {
			t.Fatalf("DetectRepoCandidatesFromCWD() = %+v, want %+v", candidates, want)
		}

		// Non-Tangled preferred remote fails closed instead of falling back to origin.
		runGit(t, root, "config", "--local", "--unset-all", "remote.upstream.tangled-resolved")
		runGit(t, root, "config", "--local", "remote.localonly.tangled-resolved", "base")
		if _, err := client.DetectRepoCandidatesFromCWD(t.Context()); err == nil || !strings.Contains(err.Error(), `preferred Git remote "localonly" has no Tangled repository URL`) {
			t.Fatalf("non-Tangled preferred remote err = %v", err)
		}

		// Stale preferred remote (configured without a URL) fails closed instead of falling back to origin.
		runGit(t, root, "config", "--local", "--unset-all", "remote.localonly.tangled-resolved")
		runGit(t, root, "config", "--local", "remote.gone.tangled-resolved", "base")
		if _, err := client.DetectRepoCandidatesFromCWD(t.Context()); err == nil || !strings.Contains(err.Error(), `preferred Git remote "gone" has no Tangled repository URL`) {
			t.Fatalf("stale preferred remote err = %v", err)
		}
	})

	t.Run("internal git-backed jj honors preferred remote and fails closed when stale", func(t *testing.T) {
		root := t.TempDir()
		gitDir := filepath.Join(root, ".jj", "repo", "store", "git")
		if err := os.MkdirAll(gitDir, 0o750); err != nil {
			t.Fatal(err)
		}
		runGit(t, root, "init", "--bare", gitDir)
		runGit(t, root, "--git-dir", gitDir, "remote", "add", "origin", "git@tangled.org:fork.test/project")
		runGit(t, root, "--git-dir", gitDir, "remote", "add", "upstream", "git@tangled.org:upstream.test/project")
		writeTestFile(t, filepath.Join(root, ".jj", "repo", "store", "git_target"), "git\n")

		runGit(t, root, "--git-dir", gitDir, "config", "--local", "remote.upstream.tangled-resolved", "base")
		t.Chdir(root)

		candidates, err := client.DetectRepoCandidatesFromCWD(t.Context())
		if err != nil {
			t.Fatalf("DetectRepoCandidatesFromCWD() error = %v", err)
		}
		want := []RepoContext{{Handle: "upstream.test", Repo: "project", PreferredRemote: "upstream"}}
		if !reflect.DeepEqual(candidates, want) {
			t.Fatalf("DetectRepoCandidatesFromCWD() = %+v, want %+v", candidates, want)
		}

		// Stale local remote entry (URL removed, config key left behind) fails closed instead of falling back to origin.
		runGit(t, root, "--git-dir", gitDir, "config", "--local", "--unset-all", "remote.upstream.tangled-resolved")
		runGit(t, root, "--git-dir", gitDir, "config", "--local", "remote.gone.tangled-resolved", "base")
		if _, err := client.DetectRepoCandidatesFromCWD(t.Context()); err == nil || !strings.Contains(err.Error(), `preferred Git remote "gone" has no Tangled repository URL`) {
			t.Fatalf("stale local preferred remote err = %v", err)
		}
	})
}

func TestDetectPushRepoCandidatesInJJWorkspaces(t *testing.T) {
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(t.TempDir(), "empty-gitconfig"))

	client := NewClient(nil, nil)

	root := t.TempDir()
	gitDir := filepath.Join(root, ".jj", "repo", "store", "git")
	if err := os.MkdirAll(gitDir, 0o750); err != nil {
		t.Fatal(err)
	}
	nested := filepath.Join(root, "nested", "dir")
	if err := os.MkdirAll(nested, 0o750); err != nil {
		t.Fatal(err)
	}
	runGit(t, root, "init", "--bare", gitDir)
	runGit(t, root, "--git-dir", gitDir, "remote", "add", "origin", "git@tangled.org:fork.test/project")
	runGit(t, root, "--git-dir", gitDir, "remote", "add", "upstream", "git@tangled.org:upstream.test/project")
	runGit(t, root, "--git-dir", gitDir, "remote", "add", "pushdest", "git@tangled.org:push.test/project")
	writeTestFile(t, filepath.Join(root, ".jj", "repo", "store", "git_target"), "git\n")

	// Preferred target remote must not override push source resolution.
	runGit(t, root, "--git-dir", gitDir, "config", "--local", "remote.upstream.tangled-resolved", "base")
	got, err := client.DetectPushRepoCandidates(t.Context(), nested, "feat/jj")
	if err != nil || !reflect.DeepEqual(got, []RepoContext{{Handle: "fork.test", Repo: "project"}}) {
		t.Fatalf("DetectPushRepoCandidates(origin fallback) = %+v, %v", got, err)
	}

	// remote.pushDefault overrides origin.
	runGit(t, root, "--git-dir", gitDir, "config", "--local", "remote.pushDefault", "pushdest")
	got, err = client.DetectPushRepoCandidates(t.Context(), nested, "feat/jj")
	if err != nil || !reflect.DeepEqual(got, []RepoContext{{Handle: "push.test", Repo: "project"}}) {
		t.Fatalf("DetectPushRepoCandidates(pushDefault) = %+v, %v", got, err)
	}

	// branch.<name>.pushRemote takes highest precedence.
	runGit(t, root, "--git-dir", gitDir, "config", "--local", "branch.feat/jj.pushRemote", "origin")
	got, err = client.DetectPushRepoCandidates(t.Context(), nested, "feat/jj")
	if err != nil || !reflect.DeepEqual(got, []RepoContext{{Handle: "fork.test", Repo: "project"}}) {
		t.Fatalf("DetectPushRepoCandidates(branch pushRemote) = %+v, %v", got, err)
	}
}
