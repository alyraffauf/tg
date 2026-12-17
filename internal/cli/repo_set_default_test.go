package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

type fakeDefaultRemoteService struct {
	inspectResult *app.RepoDefaultRemoteResult
	setResult     *app.RepoDefaultRemoteResult
	unsetResult   *app.RepoDefaultRemoteResult
	err           error
	setRemote     string
	inspectCalls  int
	setCalls      int
	unsetCalls    int
}

func (f *fakeDefaultRemoteService) InspectDefaultRemote(context.Context) (*app.RepoDefaultRemoteResult, error) {
	f.inspectCalls++
	return f.inspectResult, f.err
}

func (f *fakeDefaultRemoteService) SetDefaultRemote(_ context.Context, remote string) (*app.RepoDefaultRemoteResult, error) {
	f.setCalls++
	f.setRemote = remote
	return f.setResult, f.err
}

func (f *fakeDefaultRemoteService) UnsetDefaultRemote(context.Context) (*app.RepoDefaultRemoteResult, error) {
	f.unsetCalls++
	return f.unsetResult, f.err
}

func runSetDefaultCmd(t *testing.T, svc defaultRemoteService, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	root := &cobra.Command{Use: "tg", SilenceErrors: true, SilenceUsage: true}
	configureRoot(root)
	repo := &cobra.Command{Use: "repo"}
	repo.AddCommand(newRepoSetDefaultCommandWith(svc))
	root.AddCommand(repo)
	var outBuf, errBuf bytes.Buffer
	root.SetOut(&outBuf)
	root.SetErr(&errBuf)
	root.SetArgs(append([]string{"repo", "set-default"}, args...))
	err = root.Execute()
	return outBuf.String(), errBuf.String(), err
}

func TestRepoSetDefaultCommandModesAndFormats(t *testing.T) {
	t.Run("inspect human, json, markdown, and warnings", func(t *testing.T) {
		svc := &fakeDefaultRemoteService{
			inspectResult: &app.RepoDefaultRemoteResult{
				Action: app.DefaultRemoteActionInspect,
				Remote: "upstream",
				Target: "tangled.org/core",
				Host:   "tangled.org",
				URL:    "https://tangled.org/tangled.org/core",
				Candidates: []app.RepoDefaultRemoteCandidate{
					{
						Remote:    "upstream",
						Target:    "tangled.org/core",
						Host:      "tangled.org",
						URL:       "https://tangled.org/tangled.org/core",
						Preferred: true,
					},
					{
						Remote: "origin",
						Target: "alice.example/core",
						Host:   "tangled.org",
						URL:    "git@tangled.org:alice.example/core",
					},
				},
				Warnings: []string{"multiple Git remotes are marked"},
			},
		}

		stdout, stderr, err := runSetDefaultCmd(t, svc)
		if err != nil {
			t.Fatalf("inspect error = %v", err)
		}
		for _, want := range []string{"DEFAULT", "REMOTE", "REPOSITORY", "HOST", "✓", "upstream", "tangled.org/core", "origin"} {
			if !strings.Contains(stdout, want) {
				t.Errorf("human stdout missing %q:\n%s", want, stdout)
			}
		}
		if !strings.Contains(stderr, "multiple Git remotes are marked") {
			t.Errorf("stderr missing warning: %q", stderr)
		}

		jsonOut, _, err := runSetDefaultCmd(t, svc, "--json")
		if err != nil {
			t.Fatalf("inspect --json error = %v", err)
		}
		var decoded app.RepoDefaultRemoteResult
		if unmarshalErr := json.Unmarshal([]byte(jsonOut), &decoded); unmarshalErr != nil {
			t.Fatalf("unmarshal json: %v\n%s", unmarshalErr, jsonOut)
		}
		if decoded.Action != app.DefaultRemoteActionInspect || decoded.Remote != "upstream" || len(decoded.Candidates) != 2 {
			t.Fatalf("decoded = %+v", decoded)
		}

		mdOut, _, err := runSetDefaultCmd(t, svc, "--markdown")
		if err != nil {
			t.Fatalf("inspect --markdown error = %v", err)
		}
		for _, want := range []string{"| Default | Remote | Repository | Host |", "| ✓ | `upstream` | tangled.org/core | `tangled.org` |"} {
			if !strings.Contains(mdOut, want) {
				t.Errorf("markdown missing %q:\n%s", want, mdOut)
			}
		}
	})

	t.Run("set human and markdown", func(t *testing.T) {
		svc := &fakeDefaultRemoteService{
			setResult: &app.RepoDefaultRemoteResult{
				Action:  app.DefaultRemoteActionSet,
				Remote:  "upstream",
				Target:  "tangled.org/core",
				Host:    "tangled.org",
				URL:     "git@tangled.org:tangled.org/core",
				Cleared: []string{"origin"},
			},
		}
		stdout, _, err := runSetDefaultCmd(t, svc, "upstream")
		if err != nil {
			t.Fatalf("set error = %v", err)
		}
		if svc.setRemote != "upstream" || svc.setCalls != 1 {
			t.Fatalf("setRemote = %q calls = %d", svc.setRemote, svc.setCalls)
		}
		if !strings.Contains(stdout, "Set preferred Git remote to upstream (tangled.org/core)") {
			t.Fatalf("stdout = %q", stdout)
		}

		mdOut, _, err := runSetDefaultCmd(t, svc, "--markdown", "upstream")
		if err != nil {
			t.Fatalf("set --markdown error = %v", err)
		}
		for _, want := range []string{"`upstream`", "tangled.org/core", "`origin`"} {
			if !strings.Contains(mdOut, want) {
				t.Errorf("markdown missing %q:\n%s", want, mdOut)
			}
		}
	})

	t.Run("unset empty, single, and multiple", func(t *testing.T) {
		for _, tc := range []struct {
			name    string
			cleared []string
			want    string
			wantMD  string
		}{
			{"none", nil, "No preferred Git remote was set.", "No preferred Git remote was set."},
			{"one", []string{"upstream"}, "Unset preferred Git remote upstream", "`upstream`"},
			{"many", []string{"origin", "upstream"}, "Unset preferred Git remotes: origin, upstream", "`origin`, `upstream`"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				svc := &fakeDefaultRemoteService{
					unsetResult: &app.RepoDefaultRemoteResult{
						Action:  app.DefaultRemoteActionUnset,
						Cleared: tc.cleared,
					},
				}
				stdout, _, err := runSetDefaultCmd(t, svc, "--unset")
				if err != nil {
					t.Fatalf("unset error = %v", err)
				}
				if !strings.Contains(stdout, tc.want) {
					t.Fatalf("stdout = %q, want %q", stdout, tc.want)
				}
				mdOut, _, err := runSetDefaultCmd(t, svc, "--markdown", "--unset")
				if err != nil {
					t.Fatalf("unset --markdown error = %v", err)
				}
				if !strings.Contains(mdOut, tc.wantMD) {
					t.Fatalf("md = %q, want %q", mdOut, tc.wantMD)
				}
			})
		}
	})

	t.Run("rejects remote combined with --unset", func(t *testing.T) {
		svc := &fakeDefaultRemoteService{}
		_, _, err := runSetDefaultCmd(t, svc, "--unset", "upstream")
		if err == nil || !strings.Contains(err.Error(), "cannot specify both") {
			t.Fatalf("error = %v, want conflict error", err)
		}
		if svc.setCalls != 0 || svc.unsetCalls != 0 || svc.inspectCalls != 0 {
			t.Fatalf("unexpected service calls: %+v", svc)
		}
	})

	t.Run("completion lists matching remotes", func(t *testing.T) {
		svc := &fakeDefaultRemoteService{
			inspectResult: &app.RepoDefaultRemoteResult{
				Action: app.DefaultRemoteActionInspect,
				Candidates: []app.RepoDefaultRemoteCandidate{
					{Remote: "upstream", Target: "tangled.org/core"},
					{Remote: "origin", Target: "alice.example/core"},
				},
			},
		}
		cmd := newRepoSetDefaultCommandWith(svc)
		got, directive := cmd.ValidArgsFunction(cmd, nil, "up")
		if directive != cobra.ShellCompDirectiveNoFileComp {
			t.Fatalf("directive = %v", directive)
		}
		if !slices.Equal(got, []string{"upstream\ttangled.org/core"}) {
			t.Fatalf("completions = %v", got)
		}
	})
}

func TestRepoSetDefaultEndToEndInGitCheckout(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	repoDir := t.TempDir()
	for _, args := range [][]string{
		{"init", "-q"},
		{"remote", "add", "origin", "git@tangled.org:alice.example/fork"},
		{"remote", "add", "upstream", "https://tangled.org/aly.gg/tg"},
	} {
		cmd := exec.CommandContext(t.Context(), "git", args...) //nolint:gosec // test helper invokes git with fixed arguments
		cmd.Dir = repoDir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	t.Chdir(repoDir)

	var outBuf, errBuf bytes.Buffer
	if err := ExecuteWith([]string{"repo", "set-default", "upstream", "--json"}, nil, &outBuf, &errBuf); err != nil {
		t.Fatalf("set-default upstream error = %v (stderr=%s)", err, errBuf.String())
	}
	var setRes app.RepoDefaultRemoteResult
	if err := json.Unmarshal(outBuf.Bytes(), &setRes); err != nil {
		t.Fatalf("unmarshal set result: %v\n%s", err, outBuf.String())
	}
	if setRes.Action != app.DefaultRemoteActionSet || setRes.Remote != "upstream" || setRes.Target != "aly.gg/tg" {
		t.Fatalf("setRes = %+v", setRes)
	}

	outBuf.Reset()
	errBuf.Reset()
	if err := ExecuteWith([]string{"repo", "set-default", "--json"}, nil, &outBuf, &errBuf); err != nil {
		t.Fatalf("inspect error = %v (stderr=%s)", err, errBuf.String())
	}
	var inspectRes app.RepoDefaultRemoteResult
	if err := json.Unmarshal(outBuf.Bytes(), &inspectRes); err != nil {
		t.Fatalf("unmarshal inspect result: %v\n%s", err, outBuf.String())
	}
	if inspectRes.Remote != "upstream" || len(inspectRes.Candidates) != 2 || !inspectRes.Candidates[0].Preferred {
		t.Fatalf("inspectRes = %+v", inspectRes)
	}

	outBuf.Reset()
	errBuf.Reset()
	if err := ExecuteWith([]string{"repo", "set-default", "--unset", "--json"}, nil, &outBuf, &errBuf); err != nil {
		t.Fatalf("unset error = %v (stderr=%s)", err, errBuf.String())
	}
	var unsetRes app.RepoDefaultRemoteResult
	if err := json.Unmarshal(outBuf.Bytes(), &unsetRes); err != nil {
		t.Fatalf("unmarshal unset result: %v\n%s", err, outBuf.String())
	}
	if unsetRes.Action != app.DefaultRemoteActionUnset || !slices.Equal(unsetRes.Cleared, []string{"upstream"}) {
		t.Fatalf("unsetRes = %+v", unsetRes)
	}
}

func TestRepoSetDefaultStripsCredentialsInAllOutputModes(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	repoDir := t.TempDir()
	for _, args := range [][]string{
		{"init", "-q"},
		{"remote", "add", "origin", "ssh://git:SYNTHETIC_SSH_SECRET@tangled.org/aly.gg/tg"},
		{"remote", "add", "mirror", "http://user:SYNTHETIC_HTTP_SECRET@tangled.org/aly.gg/tg"},
	} {
		cmd := exec.CommandContext(t.Context(), "git", args...) //nolint:gosec // test helper invokes git with fixed arguments
		cmd.Dir = repoDir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	t.Chdir(repoDir)

	commands := [][]string{
		{"repo", "set-default", "--json"},
		{"repo", "set-default", "--markdown"},
		{"repo", "set-default", "origin", "--json"},
		{"repo", "set-default", "origin", "--markdown"},
		{"repo", "set-default", "mirror", "--json"},
		{"repo", "set-default", "mirror", "--markdown"},
	}
	for _, args := range commands {
		var outBuf, errBuf bytes.Buffer
		if err := ExecuteWith(args, nil, &outBuf, &errBuf); err != nil {
			t.Fatalf("ExecuteWith(%v) error = %v (stderr=%s)", args, err, errBuf.String())
		}
		combined := outBuf.String() + "\n" + errBuf.String()
		for _, secret := range []string{"SYNTHETIC_SSH_SECRET", "SYNTHETIC_HTTP_SECRET"} {
			if strings.Contains(combined, secret) {
				t.Fatalf("ExecuteWith(%v) leaked %s:\n%s", args, secret, combined)
			}
		}
	}
}
