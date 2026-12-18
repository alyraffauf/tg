package commands

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/cmd/internal/app"
	"github.com/alyraffauf/tg/cmd/internal/backend"
	"github.com/alyraffauf/tg/cmd/internal/termui"
)

func TestRenderCollaboratorChangeHumanAndMarkdown(t *testing.T) {
	added := &backend.CollaboratorChangeResult{
		Repo:    "alice.test/demo",
		RepoDID: "did:plc:repo",
		Subject: backend.Author{DID: "did:plc:bob", Handle: "bob.test"},
		URI:     "at://did:plc:repo/org.tangled.graph.collaborator/did:plc:bob",
		Action:  "added",
	}
	var out bytes.Buffer
	renderCollaboratorChange(&out, added)
	if got, want := out.String(), "Added collaborator bob.test (did:plc:bob) to alice.test/demo\n"; got != want {
		t.Fatalf("added output = %q, want %q", got, want)
	}

	removed := &backend.CollaboratorChangeResult{
		Repo:    "alice.test/demo",
		RepoDID: "did:plc:repo",
		Subject: backend.Author{DID: "did:plc:bob", Handle: "did:plc:bob"},
		URI:     "at://did:plc:repo/org.tangled.graph.collaborator/did:plc:bob",
		Action:  "removed",
	}
	out.Reset()
	renderCollaboratorChange(&out, removed)
	if got, want := out.String(), "Removed collaborator did:plc:bob from alice.test/demo\n"; got != want {
		t.Fatalf("removed output = %q, want %q", got, want)
	}

	var md bytes.Buffer
	if err := termui.RenderMarkdownValue(&md, added); err != nil {
		t.Fatalf("renderMarkdownValue() error = %v", err)
	}
	for _, want := range []string{"added", "alice.test/demo", "`did:plc:repo`", "bob.test", "`did:plc:bob`", "`at://did:plc:repo/org.tangled.graph.collaborator/did:plc:bob`"} {
		if !strings.Contains(md.String(), want) {
			t.Errorf("markdown missing %q:\n%s", want, md.String())
		}
	}
}

func TestRenderRepoCreateReportsDefaultBranchAndWarnings(t *testing.T) {
	command := &cobra.Command{}
	var stdout, stderr bytes.Buffer
	command.SetOut(&stdout)
	command.SetErr(&stderr)

	_ = termui.Output(command, &backend.RepoCreateResult{
		Handle: "owner.test", Name: "example", Pushed: true, DefaultBranch: "main",
		Warnings: []string{"could not set another setting"},
	}, func(repo *backend.RepoCreateResult) { renderRepoCreate(command, repo) })

	if got := stdout.String(); !strings.Contains(got, "Pushed to example\n") {
		t.Fatalf("stdout = %q", got)
	}
	if got := stderr.String(); !strings.Contains(got, "Set default branch to main\n") || !strings.Contains(got, "warning: could not set another setting\n") {
		t.Fatalf("stderr = %q", got)
	}
}

func TestRepoCreateRendersReceiptBeforeReturningLocalFailure(t *testing.T) {
	for _, jsonMode := range []bool{false, true} {
		t.Run(strconv.FormatBool(jsonMode), func(t *testing.T) {
			failure := errors.New("clone failed")
			receipt := &backend.RepoCreateResult{Handle: "owner.test", Name: "example", URI: "at://did:plc:repo/org.tangled.repo.manifest/self", RepoDID: "did:plc:repo", Declared: true, Warnings: []string{"indexing pending"}}
			command := NewRepoCreateCommand(func(context.Context, app.CreateRepoInput) (*backend.RepoCreateResult, error) { return receipt, failure }, "", "22", "https")
			var stdout, stderr bytes.Buffer
			command.SetOut(&stdout)
			command.SetErr(&stderr)
			command.Flags().Bool("json", jsonMode, "")
			command.SetArgs([]string{"example", "--clone"})
			command.SilenceErrors, command.SilenceUsage = true, true
			if err := command.Execute(); !errors.Is(err, failure) {
				t.Fatalf("err=%v", err)
			}
			if jsonMode {
				var result backend.RepoCreateResult
				if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
					t.Fatal(err)
				}
				if result.URI != receipt.URI || !result.Declared || result.Cloned || len(result.Warnings) != 1 {
					t.Fatalf("result=%+v", result)
				}
			} else if !strings.Contains(stdout.String(), "owner.test/example") || !strings.Contains(stderr.String(), "indexing pending") {
				t.Fatalf("stdout=%q stderr=%q", stdout.String(), stderr.String())
			}
		})
	}
}

func TestRepoCreateForwardsWebsiteAndRepeatedTopics(t *testing.T) {
	var got app.CreateRepoInput
	command := NewRepoCreateCommand(func(_ context.Context, in app.CreateRepoInput) (*backend.RepoCreateResult, error) {
		got = in
		return &backend.RepoCreateResult{
			Handle: "owner.test", Name: in.Name, URI: "at://did:plc:repo/org.tangled.repo.manifest/self",
			RepoDID: "did:plc:repo", Declared: true,
		}, nil
	}, "", "22", "https")
	var stdout, stderr bytes.Buffer
	command.SetOut(&stdout)
	command.SetErr(&stderr)
	command.Flags().Bool("json", false, "")
	command.SetArgs([]string{
		"example",
		"--website", "https://example.com/example",
		"--topic", "go",
		"--topic", "atproto",
		"--topic", "a,b",
	})
	if err := command.Execute(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if got.Website != "https://example.com/example" {
		t.Fatalf("CreateRepoInput.Website = %q", got.Website)
	}
	wantTopics := []string{"go", "atproto", "a,b"}
	if !reflect.DeepEqual(got.Topics, wantTopics) {
		t.Fatalf("CreateRepoInput.Topics = %v, want %v", got.Topics, wantTopics)
	}
}

func TestRepoCreateRejectsExplicitEmptyWebsite(t *testing.T) {
	for _, value := range []string{"", "   "} {
		t.Run(strconv.Quote(value), func(t *testing.T) {
			called := false
			command := NewRepoCreateCommand(func(context.Context, app.CreateRepoInput) (*backend.RepoCreateResult, error) {
				called = true
				return nil, errors.New("unexpected createRepo call")
			}, "", "22", "https")
			command.Flags().Bool("json", false, "")
			command.SetArgs([]string{"example", "--website=" + value})
			command.SilenceErrors, command.SilenceUsage = true, true
			if err := command.Execute(); err == nil {
				t.Fatalf("Execute(--website=%q) succeeded, want error", value)
			}
			if called {
				t.Fatalf("createRepo was called for --website=%q", value)
			}
		})
	}
}

type fakeRepoEditService struct {
	called    bool
	cwdCalled bool
	gotTarget backend.Target
	gotInput  app.EditRepoInput
	result    *backend.RepoEditResult
	err       error
	cwdTarget backend.Target
	cwdErr    error
}

func (f *fakeRepoEditService) TargetFromCWD(context.Context) (backend.Target, error) {
	f.cwdCalled = true
	return f.cwdTarget, f.cwdErr
}

func (f *fakeRepoEditService) EditRepo(_ context.Context, target backend.Target, in app.EditRepoInput) (*backend.RepoEditResult, error) {
	f.called = true
	f.gotTarget = target
	f.gotInput = in
	if f.err != nil {
		return nil, f.err
	}
	if f.result != nil {
		return f.result, nil
	}
	return &backend.RepoEditResult{URI: "at://did:plc:repo/org.tangled.repo.manifest/self"}, nil
}

func TestRepoEditTopicFlags(t *testing.T) {
	tests := []struct {
		name       string
		args       []string
		wantTopics *[]string
		wantAdd    []string
		wantRemove []string
	}{
		{
			name:       "replace topics repeatable preserves commas",
			args:       []string{"alice.test/demo", "--topic", "go", "--topic", "one,two"},
			wantTopics: &[]string{"go", "one,two"},
		},
		{
			name:       "no-topics clears all topics",
			args:       []string{"alice.test/demo", "--no-topics"},
			wantTopics: &[]string{},
		},
		{
			name:       "add-topic and remove-topic repeatable preserve commas",
			args:       []string{"alice.test/demo", "--add-topic", "go", "--add-topic", "a,b", "--remove-topic", "old"},
			wantAdd:    []string{"go", "a,b"},
			wantRemove: []string{"old"},
		},
		{
			name:       "legacy add-label and remove-label still work",
			args:       []string{"alice.test/demo", "--add-label", "go,cli", "--remove-label", "old"},
			wantAdd:    []string{"go", "cli"},
			wantRemove: []string{"old"},
		},
		{
			name:    "combine add-topic with legacy add-label",
			args:    []string{"alice.test/demo", "--add-topic", "go", "--add-label", "cli"},
			wantAdd: []string{"go", "cli"},
		},
		{
			name:       "explicit no-topics=false combines with topic replacement",
			args:       []string{"alice.test/demo", "--no-topics=false", "--topic", "go"},
			wantTopics: &[]string{"go"},
		},
		{
			name:       "explicit no-topics=false combines with incremental topic edit",
			args:       []string{"alice.test/demo", "--no-topics=false", "--add-topic", "go", "--remove-topic", "old"},
			wantAdd:    []string{"go"},
			wantRemove: []string{"old"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			svc := &fakeRepoEditService{}
			command := NewRepoEditCommand(svc)
			var stdout, stderr bytes.Buffer
			command.SetOut(&stdout)
			command.SetErr(&stderr)
			command.Flags().Bool("json", false, "")
			command.SetArgs(tc.args)

			if err := command.Execute(); err != nil {
				t.Fatalf("Execute() error = %v", err)
			}
			if !svc.called {
				t.Fatal("EditRepo was not called")
			}
			if svc.gotTarget != (backend.Target{Handle: "alice.test", Repo: "demo"}) {
				t.Fatalf("target = %+v", svc.gotTarget)
			}
			if !reflect.DeepEqual(svc.gotInput.Topics, tc.wantTopics) {
				t.Fatalf("Topics = %#v, want %#v", svc.gotInput.Topics, tc.wantTopics)
			}
			if !reflect.DeepEqual(svc.gotInput.AddLabels, tc.wantAdd) {
				t.Fatalf("AddLabels = %#v, want %#v", svc.gotInput.AddLabels, tc.wantAdd)
			}
			if !reflect.DeepEqual(svc.gotInput.RemoveLabels, tc.wantRemove) {
				t.Fatalf("RemoveLabels = %#v, want %#v", svc.gotInput.RemoveLabels, tc.wantRemove)
			}
		})
	}
}

func TestRepoEditTopicFlagErrors(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		wantErr string
	}{
		{
			name:    "no fields provided",
			args:    []string{"alice.test/demo"},
			wantErr: "provide a repository field to update",
		},
		{
			name:    "explicit empty repository argument does not fall back to cwd",
			args:    []string{"--no-topics", "--", ""},
			wantErr: "expected handle/repo",
		},
		{
			name:    "no-topics false alone does not clear",
			args:    []string{"alice.test/demo", "--no-topics=false"},
			wantErr: "provide a repository field to update",
		},
		{
			name:    "topic conflicts with no-topics",
			args:    []string{"alice.test/demo", "--topic", "go", "--no-topics"},
			wantErr: "cannot combine --no-topics",
		},
		{
			name:    "topic conflicts with add-topic",
			args:    []string{"alice.test/demo", "--topic", "go", "--add-topic", "cli"},
			wantErr: "none of the others can be",
		},
		{
			name:    "topic conflicts with remove-topic",
			args:    []string{"alice.test/demo", "--topic", "go", "--remove-topic", "cli"},
			wantErr: "none of the others can be",
		},
		{
			name:    "topic conflicts with add-label",
			args:    []string{"alice.test/demo", "--topic", "go", "--add-label", "cli"},
			wantErr: "none of the others can be",
		},
		{
			name:    "topic conflicts with remove-label",
			args:    []string{"alice.test/demo", "--topic", "go", "--remove-label", "cli"},
			wantErr: "none of the others can be",
		},
		{
			name:    "no-topics conflicts with add-topic",
			args:    []string{"alice.test/demo", "--no-topics", "--add-topic", "cli"},
			wantErr: "cannot combine --no-topics",
		},
		{
			name:    "no-topics conflicts with remove-topic",
			args:    []string{"alice.test/demo", "--no-topics", "--remove-topic", "cli"},
			wantErr: "cannot combine --no-topics",
		},
		{
			name:    "no-topics conflicts with add-label",
			args:    []string{"alice.test/demo", "--no-topics", "--add-label", "cli"},
			wantErr: "cannot combine --no-topics",
		},
		{
			name:    "no-topics conflicts with remove-label",
			args:    []string{"alice.test/demo", "--no-topics", "--remove-label", "cli"},
			wantErr: "cannot combine --no-topics",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			svc := &fakeRepoEditService{}
			command := NewRepoEditCommand(svc)
			var stdout, stderr bytes.Buffer
			command.SetOut(&stdout)
			command.SetErr(&stderr)
			command.Flags().Bool("json", false, "")
			command.SetArgs(tc.args)

			err := command.Execute()
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("Execute() error = %v, want substring %q", err, tc.wantErr)
			}
			if svc.called {
				t.Fatal("EditRepo should not be called on error")
			}
			if svc.cwdCalled {
				t.Fatal("TargetFromCWD should not be called on error")
			}
		})
	}
}

type fakeDefaultRemoteService struct {
	inspectResult *backend.RepoDefaultRemoteResult
	setResult     *backend.RepoDefaultRemoteResult
	unsetResult   *backend.RepoDefaultRemoteResult
	err           error
	setRemote     string
	inspectCalls  int
	setCalls      int
	unsetCalls    int
}

func (f *fakeDefaultRemoteService) InspectDefaultRemote(context.Context) (*backend.RepoDefaultRemoteResult, error) {
	f.inspectCalls++
	return f.inspectResult, f.err
}

func (f *fakeDefaultRemoteService) SetDefaultRemote(_ context.Context, remote string) (*backend.RepoDefaultRemoteResult, error) {
	f.setCalls++
	f.setRemote = remote
	return f.setResult, f.err
}

func (f *fakeDefaultRemoteService) UnsetDefaultRemote(context.Context) (*backend.RepoDefaultRemoteResult, error) {
	f.unsetCalls++
	return f.unsetResult, f.err
}

func runSetDefaultCmd(t *testing.T, svc defaultRemoteService, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	root := &cobra.Command{Use: "tg", SilenceErrors: true, SilenceUsage: true}
	termui.ConfigureRoot(root)
	repo := &cobra.Command{Use: "repo"}
	repo.AddCommand(NewRepoSetDefaultCommandWith(svc))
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
			inspectResult: &backend.RepoDefaultRemoteResult{
				Action: app.DefaultRemoteActionInspect,
				Remote: "upstream",
				Target: "tangled.org/core",
				Host:   "tangled.org",
				URL:    "https://tangled.org/tangled.org/core",
				Candidates: []backend.RepoDefaultRemoteCandidate{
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
		var decoded backend.RepoDefaultRemoteResult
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
			setResult: &backend.RepoDefaultRemoteResult{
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
					unsetResult: &backend.RepoDefaultRemoteResult{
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
			inspectResult: &backend.RepoDefaultRemoteResult{
				Action: app.DefaultRemoteActionInspect,
				Candidates: []backend.RepoDefaultRemoteCandidate{
					{Remote: "upstream", Target: "tangled.org/core"},
					{Remote: "origin", Target: "alice.example/core"},
				},
			},
		}
		cmd := NewRepoSetDefaultCommandWith(svc)
		got, directive := cmd.ValidArgsFunction(cmd, nil, "up")
		if directive != cobra.ShellCompDirectiveNoFileComp {
			t.Fatalf("directive = %v", directive)
		}
		if !slices.Equal(got, []string{"upstream\ttangled.org/core"}) {
			t.Fatalf("completions = %v", got)
		}
	})
}

func TestRepoViewHasNoPipelineFlag(t *testing.T) {
	command := newRepoViewCommand(&app.Service{})
	flag := command.Flags().Lookup("pipeline")
	if flag != nil {
		t.Fatal("repo view should include pipeline status automatically")
	}
}

type fakeArtifactService struct {
	cwdTarget  backend.Target
	cwdErr     error
	listTarget backend.Target
	listOpts   app.ArtifactListOptions
	listResult *backend.ArtifactListResult
	listErr    error

	uploadTarget backend.Target
	uploadOpts   app.ArtifactUploadOptions
	uploadResult *backend.ArtifactUploadResult
	uploadErr    error

	deleteTarget backend.Target
	deleteOpts   app.ArtifactDeleteOptions
	deleteResult *backend.ArtifactDeleteResult
	deleteErr    error
}

func (f *fakeArtifactService) TargetFromCWD(context.Context) (backend.Target, error) {
	return f.cwdTarget, f.cwdErr
}

func (f *fakeArtifactService) ListArtifacts(_ context.Context, t backend.Target, opts app.ArtifactListOptions) (*backend.ArtifactListResult, error) {
	f.listTarget = t
	f.listOpts = opts
	return f.listResult, f.listErr
}

func (f *fakeArtifactService) UploadArtifacts(_ context.Context, t backend.Target, opts app.ArtifactUploadOptions) (*backend.ArtifactUploadResult, error) {
	f.uploadTarget = t
	f.uploadOpts = opts
	return f.uploadResult, f.uploadErr
}

func (f *fakeArtifactService) DeleteArtifact(_ context.Context, t backend.Target, opts app.ArtifactDeleteOptions) (*backend.ArtifactDeleteResult, error) {
	f.deleteTarget = t
	f.deleteOpts = opts
	return f.deleteResult, f.deleteErr
}

func attachTestOutputFlags(cmd *cobra.Command) {
	cmd.SilenceErrors = true
	cmd.SilenceUsage = true
	cmd.Flags().Bool("json", false, "Print JSON output")
	cmd.Flags().Bool("markdown", false, "Print raw Markdown output")
}

func TestArtifactListCommand(t *testing.T) {
	t.Run("human, json, and markdown output with filters", func(t *testing.T) {
		fake := &fakeArtifactService{
			listResult: &backend.ArtifactListResult{
				Items: []backend.Artifact{
					{
						Rkey:        "3k1",
						URI:         "at://did:plc:repo/org.tangled.repo.artifact/3k1",
						Name:        "tg-v1.0.0.tar.gz",
						Commit:      "abcdef1234567890abcdef1234567890abcdef12",
						Tags:        []string{"v1.0.0"},
						BlobCID:     "bafkreitest",
						Size:        2048,
						MimeType:    "application/gzip",
						Author:      backend.Author{DID: "did:plc:alice", Handle: "alice.example"},
						CreatedAt:   "2026-12-17T00:00:00Z",
						DownloadURL: "https://tangled.org/aly.gg/tg/artifacts/3k1",
					},
				},
				Warnings: []backend.RecordWarning{{Error: "tag warning"}},
			},
		}

		// Human output with positional repo
		cmd := newArtifactListCommand(fake)
		attachTestOutputFlags(cmd)
		var out, errBuf bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&errBuf)
		cmd.SetArgs([]string{"aly.gg/tg", "--tag", "v1.0.0", "-L", "10", "--order", "oldest"})
		if err := cmd.Execute(); err != nil {
			t.Fatalf("Execute() error = %v", err)
		}
		if fake.listTarget.Handle != "aly.gg" || fake.listTarget.Repo != "tg" {
			t.Fatalf("target = %+v", fake.listTarget)
		}
		if fake.listOpts.Tag != "v1.0.0" || fake.listOpts.Limit != 10 || fake.listOpts.Order != "oldest" {
			t.Fatalf("opts = %+v", fake.listOpts)
		}
		if !strings.Contains(out.String(), "tg-v1.0.0.tar.gz") || !strings.Contains(out.String(), "2.0 KB") {
			t.Fatalf("human output = %q", out.String())
		}
		if !strings.Contains(errBuf.String(), "tag warning") {
			t.Fatalf("stderr = %q", errBuf.String())
		}

		// JSON output with --repo flag
		cmdJSON := newArtifactListCommand(fake)
		attachTestOutputFlags(cmdJSON)
		out.Reset()
		cmdJSON.SetOut(&out)
		cmdJSON.SetArgs([]string{"--repo", "aly.gg/tg", "--json"})
		if err := cmdJSON.Execute(); err != nil {
			t.Fatalf("Execute(--json) error = %v", err)
		}
		var decoded backend.ArtifactListResult
		if err := json.Unmarshal(out.Bytes(), &decoded); err != nil {
			t.Fatalf("json.Unmarshal error = %v (output=%q)", err, out.String())
		}
		if len(decoded.Items) != 1 || decoded.Items[0].Name != "tg-v1.0.0.tar.gz" {
			t.Fatalf("decoded = %+v", decoded)
		}

		// Markdown output
		cmdMD := newArtifactListCommand(fake)
		attachTestOutputFlags(cmdMD)
		out.Reset()
		cmdMD.SetOut(&out)
		cmdMD.SetArgs([]string{"aly.gg/tg", "--markdown"})
		if err := cmdMD.Execute(); err != nil {
			t.Fatalf("Execute(--markdown) error = %v", err)
		}
		if !strings.Contains(out.String(), "| ID | Name | Tag | Commit | Size | Author | Created |") {
			t.Fatalf("markdown output = %q", out.String())
		}
	})

	t.Run("rejects conflicting positional repo and --repo or invalid limit", func(t *testing.T) {
		fake := &fakeArtifactService{}
		cmd := newArtifactListCommand(fake)
		attachTestOutputFlags(cmd)
		cmd.SetArgs([]string{"aly.gg/tg", "--repo", "aly.gg/tg"})
		if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), "cannot specify both") {
			t.Fatalf("expected conflict error, got %v", err)
		}

		cmdZero := newArtifactListCommand(fake)
		attachTestOutputFlags(cmdZero)
		cmdZero.SetArgs([]string{"aly.gg/tg", "--limit", "0"})
		if err := cmdZero.Execute(); err == nil || !strings.Contains(err.Error(), "between 1 and 1000") {
			t.Fatalf("expected limit error, got %v", err)
		}
	})
}

func TestArtifactUploadCommand(t *testing.T) {
	fake := &fakeArtifactService{
		uploadResult: &backend.ArtifactUploadResult{
			Tag:    "v1.2.0",
			Commit: "abcdef1234567890abcdef1234567890abcdef12",
			Items: []backend.ArtifactUploadItem{
				{
					Rkey:        "3k1",
					URI:         "at://did:plc:repo/org.tangled.repo.artifact/3k1",
					Name:        "custom.tar.gz",
					Tag:         "v1.2.0",
					Commit:      "abcdef1234567890abcdef1234567890abcdef12",
					BlobCID:     "bafkreitest",
					Size:        4096,
					MimeType:    "application/gzip",
					DownloadURL: "https://tangled.org/aly.gg/tg/artifacts/3k1",
				},
			},
		},
	}

	cmd := newArtifactUploadCommand(fake)
	attachTestOutputFlags(cmd)
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"--repo", "aly.gg/tg", "--tag", "v1.2.0", "--name", "custom.tar.gz", "/tmp/build.tar.gz"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if fake.uploadTarget.Handle != "aly.gg" || fake.uploadTarget.Repo != "tg" {
		t.Fatalf("target = %+v", fake.uploadTarget)
	}
	if fake.uploadOpts.Tag != "v1.2.0" || fake.uploadOpts.Name != "custom.tar.gz" || len(fake.uploadOpts.Files) != 1 {
		t.Fatalf("opts = %+v", fake.uploadOpts)
	}
	if !strings.Contains(out.String(), "Uploaded custom.tar.gz (4.0 KB) to v1.2.0") {
		t.Fatalf("output = %q", out.String())
	}

	// Markdown rendering
	cmdMD := newArtifactUploadCommand(fake)
	attachTestOutputFlags(cmdMD)
	out.Reset()
	cmdMD.SetOut(&out)
	cmdMD.SetArgs([]string{"--repo", "aly.gg/tg", "--tag", "v1.2.0", "--markdown", "/tmp/build.tar.gz"})
	if err := cmdMD.Execute(); err != nil {
		t.Fatalf("Execute(--markdown) error = %v", err)
	}
	if !strings.Contains(out.String(), "| ID | Name | Tag | Size | URI |") {
		t.Fatalf("markdown output = %q", out.String())
	}

	// Partial upload failure emits completed receipts in JSON alongside the error
	fake.uploadErr = errors.New("upload artifact \"second.tar.gz\" (1 of 2 already uploaded): disk full")
	cmdPartial := newArtifactUploadCommand(fake)
	attachTestOutputFlags(cmdPartial)
	out.Reset()
	cmdPartial.SetOut(&out)
	cmdPartial.SetArgs([]string{"--repo", "aly.gg/tg", "--tag", "v1.2.0", "--json", "/tmp/first.tar.gz", "/tmp/second.tar.gz"})
	err := cmdPartial.Execute()
	if err == nil || !strings.Contains(err.Error(), "1 of 2 already uploaded") {
		t.Fatalf("expected partial upload error, got %v", err)
	}
	var partial backend.ArtifactUploadResult
	if jsonErr := json.Unmarshal(out.Bytes(), &partial); jsonErr != nil {
		t.Fatalf("partial JSON decode error = %v (output=%q)", jsonErr, out.String())
	}
	if len(partial.Items) != 1 || partial.Items[0].Rkey != "3k1" {
		t.Fatalf("partial items = %+v", partial.Items)
	}
}

func TestArtifactDeleteCommand(t *testing.T) {
	t.Run("AT URI without --repo skips CWD lookup", func(t *testing.T) {
		fake := &fakeArtifactService{
			cwdErr: errors.New("not a git repository"),
			deleteResult: &backend.ArtifactDeleteResult{
				Rkey: "3k1",
				URI:  "at://did:plc:repo/org.tangled.repo.artifact/3k1",
			},
		}
		cmd := newArtifactDeleteCommand(fake)
		attachTestOutputFlags(cmd)
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetArgs([]string{"at://did:plc:repo/org.tangled.repo.artifact/3k1"})
		if err := cmd.Execute(); err != nil {
			t.Fatalf("Execute() error = %v", err)
		}
		if fake.deleteTarget != (backend.Target{}) {
			t.Fatalf("expected empty target for AT URI, got %+v", fake.deleteTarget)
		}
		if !strings.Contains(out.String(), "Deleted artifact 3k1") {
			t.Fatalf("output = %q", out.String())
		}
	})

	t.Run("delete by tag and filename", func(t *testing.T) {
		fake := &fakeArtifactService{
			deleteResult: &backend.ArtifactDeleteResult{
				Rkey: "3k1",
				URI:  "at://did:plc:repo/org.tangled.repo.artifact/3k1",
				Name: "tg.tar.gz",
				Tag:  "v1.2.0",
			},
		}
		cmd := newArtifactDeleteCommand(fake)
		attachTestOutputFlags(cmd)
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetArgs([]string{"--repo", "aly.gg/tg", "--tag", "v1.2.0", "tg.tar.gz"})
		if err := cmd.Execute(); err != nil {
			t.Fatalf("Execute() error = %v", err)
		}
		if fake.deleteOpts.Tag != "v1.2.0" || fake.deleteOpts.Artifact != "tg.tar.gz" {
			t.Fatalf("opts = %+v", fake.deleteOpts)
		}
		if !strings.Contains(out.String(), "Deleted artifact tg.tar.gz from v1.2.0 (3k1)") {
			t.Fatalf("output = %q", out.String())
		}

		// Markdown output
		cmdMD := newArtifactDeleteCommand(fake)
		attachTestOutputFlags(cmdMD)
		out.Reset()
		cmdMD.SetOut(&out)
		cmdMD.SetArgs([]string{"--repo", "aly.gg/tg", "--tag", "v1.2.0", "--markdown", "tg.tar.gz"})
		if err := cmdMD.Execute(); err != nil {
			t.Fatalf("Execute(--markdown) error = %v", err)
		}
		if !strings.Contains(out.String(), "**Deleted:** `3k1`") || !strings.Contains(out.String(), "**Tag:** `v1.2.0`") {
			t.Fatalf("markdown output = %q", out.String())
		}
	})
}

type fakeForkService struct {
	gotInput app.ForkRepoInput
	result   *backend.RepoForkResult
}

func (f *fakeForkService) ForkRepoWithOptions(_ context.Context, in app.ForkRepoInput) (*backend.RepoForkResult, error) {
	f.gotInput = in
	return f.result, nil
}

func TestRepoCreatePassesPrivateFlagAndRendersPrivateOutput(t *testing.T) {
	var got app.CreateRepoInput
	command := NewRepoCreateCommand(func(_ context.Context, in app.CreateRepoInput) (*backend.RepoCreateResult, error) {
		got = in
		return &backend.RepoCreateResult{
			Handle: "owner.test", Name: in.Name, URI: "at://did:plc:repo/org.tangled.repo.manifest/self",
			RepoDID: "did:plc:repo", Declared: true, Private: in.Private,
		}, nil
	}, "knot.priv.example", "22", "https")
	var stdout, stderr bytes.Buffer
	command.SetOut(&stdout)
	command.SetErr(&stderr)
	command.Flags().Bool("json", false, "")
	command.SetArgs([]string{"secret", "--private"})
	if err := command.Execute(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if !got.Private {
		t.Fatalf("CreateRepoInput.Private = false, want true")
	}
	if !strings.Contains(stdout.String(), "private repository owner.test/secret") {
		t.Fatalf("stdout = %q", stdout.String())
	}
}

func TestRepoForkPassesPrivateFlagAndRendersPrivateOutput(t *testing.T) {
	svc := &fakeForkService{result: &backend.RepoForkResult{
		Handle: "owner.test", Name: "secret-fork", RepoDID: "did:plc:fork",
		Declared: true, Private: true, ImportStatus: "present",
	}}
	command := NewRepoForkCommand(svc)
	var stdout, stderr bytes.Buffer
	command.SetOut(&stdout)
	command.SetErr(&stderr)
	command.Flags().Bool("json", false, "")
	command.SetArgs([]string{"alice.test/secret", "secret-fork", "--private"})
	if err := command.Execute(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if !svc.gotInput.Private || svc.gotInput.Name != "secret-fork" {
		t.Fatalf("ForkRepoInput = %+v", svc.gotInput)
	}
	if !strings.Contains(stdout.String(), "Forked alice.test/secret as private repository owner.test/secret-fork") {
		t.Fatalf("stdout = %q", stdout.String())
	}
}

func TestRepoEditHasVisibilityFlag(t *testing.T) {
	command := NewRepoEditCommand(&app.Service{})
	if command.Flags().Lookup("visibility") == nil {
		t.Fatal("repo edit missing --visibility flag")
	}
}

func TestRenderRepoCollaboratorsPermissionsAndMetadata(t *testing.T) {
	canContribute := true
	perms := &backend.RepoPermissionsResult{
		RepoDID:            "did:plc:repo",
		Viewer:             "did:plc:alice",
		Role:               "collaborator",
		CanPush:            true,
		CanContribute:      &canContribute,
		ContributionPolicy: "members",
	}
	var permsBuf bytes.Buffer
	renderRepoPermissions(&permsBuf, perms)
	for _, want := range []string{"did:plc:repo", "collaborator", "true", "members"} {
		if !strings.Contains(permsBuf.String(), want) {
			t.Errorf("permissions output missing %q:\n%s", want, permsBuf.String())
		}
	}

	var permsMD bytes.Buffer
	if err := termui.RenderRepoPermissionsMarkdown(&permsMD, perms); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(permsMD.String(), "# Permissions") || !strings.Contains(permsMD.String(), "collaborator") {
		t.Fatalf("permissions markdown = %s", permsMD.String())
	}

	collabs := []backend.Collaborator{{
		Subject:        backend.Author{DID: "did:plc:bob", Handle: "bob.test"},
		AddedBy:        backend.Author{DID: "did:plc:owner", Handle: "owner.test"},
		EffectiveSince: "2026-10-01T00:00:00Z",
		VerifiedAt:     "2026-10-01T01:00:00Z",
	}}
	var collabMD bytes.Buffer
	if err := termui.RenderCollaboratorListMarkdown(&collabMD, collabs); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"| Collaborator | Added By | Effective | Verified |", "bob.test", "owner.test"} {
		if !strings.Contains(collabMD.String(), want) {
			t.Errorf("collaborators markdown missing %q:\n%s", want, collabMD.String())
		}
	}

	repo := &backend.RepoItem{
		Name:               "tg",
		Author:             "aly.gg",
		Knot:               "knot1.tangled.sh",
		URI:                "at://did:plc:repo/org.tangled.repo.manifest/self",
		Website:            "https://tg.example",
		Spindle:            "did:web:spindle.example",
		ContributionPolicy: "anyone",
		Topics:             []string{"go", "cli"},
		Source:             &backend.RepoSource{Kind: "tangled", Repo: "did:plc:upstream"},
		CreatedAt:          "2026-07-08T08:52:09Z",
	}
	var repoMD bytes.Buffer
	if err := termui.RenderRepoViewMarkdown(&repoMD, repo, ""); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"https://tg.example", "`did:web:spindle.example`", "anyone", "`go`, `cli`", "`did:plc:upstream`"} {
		if !strings.Contains(repoMD.String(), want) {
			t.Errorf("repo view markdown missing %q:\n%s", want, repoMD.String())
		}
	}
}
