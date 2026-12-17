package app

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/alyraffauf/tg/internal/gitutil"
	"github.com/alyraffauf/tg/tangled"
)

func TestInspectDefaultRemoteFiltersNonTangledAndWarnsOnStalePreference(t *testing.T) {
	t.Run("lists hosted and plausible custom-knot remotes with preferred active", func(t *testing.T) {
		git := &testGit{
			remoteInspection: gitutil.RemoteInspection{
				Preferred: []string{"upstream"},
				Remotes: []gitutil.RemoteInfo{
					{
						Name:      "upstream",
						Preferred: true,
						Candidates: []gitutil.RemoteCandidate{{
							URL: "https://tangled.org/tangled.org/core",
							Context: gitutil.RepoContext{
								Handle:          "tangled.org",
								Repo:            "core",
								PreferredRemote: "upstream",
							},
						}},
					},
					{
						Name: "origin",
						Candidates: []gitutil.RemoteCandidate{{
							URL: "git@knot.example:alice.example/core",
							Context: gitutil.RepoContext{
								KnotHost: "knot.example",
								Handle:   "alice.example",
								Repo:     "core",
							},
						}},
					},
					{
						Name: "github",
						Candidates: []gitutil.RemoteCandidate{{
							URL: "git@github.com:alyraffauf/tg.git",
							Context: gitutil.RepoContext{
								KnotHost: "github.com",
								Handle:   "alyraffauf",
								Repo:     "tg",
							},
						}},
					},
				},
			},
		}
		service := &Service{git: git}
		result, err := service.InspectDefaultRemote(context.Background())
		if err != nil {
			t.Fatalf("InspectDefaultRemote() error = %v", err)
		}
		if result.Action != DefaultRemoteActionInspect || result.Remote != "upstream" || result.Target != "tangled.org/core" || result.Host != "tangled.org" {
			t.Fatalf("result = %+v", result)
		}
		if len(result.Candidates) != 2 {
			t.Fatalf("candidates = %+v, want 2 (github filtered out)", result.Candidates)
		}
		if !result.Candidates[0].Preferred || result.Candidates[0].Remote != "upstream" {
			t.Fatalf("candidates[0] = %+v", result.Candidates[0])
		}
		if result.Candidates[1].Preferred || result.Candidates[1].Remote != "origin" || result.Candidates[1].Host != "knot.example" {
			t.Fatalf("candidates[1] = %+v", result.Candidates[1])
		}
		if len(result.Warnings) != 0 {
			t.Fatalf("unexpected warnings: %v", result.Warnings)
		}
	})

	t.Run("empty inspect serializes candidates as empty JSON array and warns on stale preference", func(t *testing.T) {
		git := &testGit{
			remoteInspection: gitutil.RemoteInspection{
				Preferred: []string{"ghost", "extra"},
				Remotes:   nil,
			},
		}
		service := &Service{git: git}
		result, err := service.InspectDefaultRemote(context.Background())
		if err != nil {
			t.Fatalf("InspectDefaultRemote() error = %v", err)
		}
		if result.Remote != "ghost" {
			t.Fatalf("Remote = %q, want ghost", result.Remote)
		}
		if len(result.Warnings) != 2 {
			t.Fatalf("warnings = %v, want 2", result.Warnings)
		}
		raw, err := json.Marshal(result)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(raw), `"candidates":[]`) {
			t.Fatalf("json = %s, want empty candidates array", raw)
		}
	})

	t.Run("multi-URL remote prefers hosted Tangled candidate in inspect to match set and detection", func(t *testing.T) {
		git := &testGit{
			remoteInspection: gitutil.RemoteInspection{
				Preferred: []string{"upstream"},
				Remotes: []gitutil.RemoteInfo{{
					Name:      "upstream",
					Preferred: true,
					Candidates: []gitutil.RemoteCandidate{
						{
							URL: "git@wrong.example:alice.example/fork",
							Context: gitutil.RepoContext{
								KnotHost:        "wrong.example",
								Handle:          "alice.example",
								Repo:            "fork",
								PreferredRemote: "upstream",
							},
						},
						{
							URL: "https://tangled.org/alice.example/core",
							Context: gitutil.RepoContext{
								Handle:          "alice.example",
								Repo:            "core",
								PreferredRemote: "upstream",
							},
						},
					},
				}},
			},
		}
		service := &Service{git: git}
		result, err := service.InspectDefaultRemote(context.Background())
		if err != nil {
			t.Fatalf("InspectDefaultRemote() error = %v", err)
		}
		if result.Target != "alice.example/core" || result.Host != "tangled.org" {
			t.Fatalf("result = %+v, want hosted target alice.example/core", result)
		}
	})

	t.Run("sanitizes credential-bearing URLs returned by git client", func(t *testing.T) {
		marker := "SYNTHETIC_MARKER"
		syntheticURL := "ssh://git:" + marker + "@tangled.org/aly.gg/tg"
		git := &testGit{
			remoteInspection: gitutil.RemoteInspection{
				Preferred: []string{"origin"},
				Remotes: []gitutil.RemoteInfo{{
					Name:      "origin",
					Preferred: true,
					Candidates: []gitutil.RemoteCandidate{{
						URL: syntheticURL,
						Context: gitutil.RepoContext{
							Handle:          "aly.gg",
							Repo:            "tg",
							PreferredRemote: "origin",
						},
					}},
				}},
			},
		}
		service := &Service{git: git}
		inspected, err := service.InspectDefaultRemote(context.Background())
		if err != nil {
			t.Fatalf("InspectDefaultRemote() error = %v", err)
		}
		if inspected.URL != "ssh://tangled.org/aly.gg/tg" || inspected.Candidates[0].URL != "ssh://tangled.org/aly.gg/tg" {
			t.Fatalf("inspected = %+v, want sanitized URL", inspected)
		}

		persisted, err := service.SetDefaultRemote(context.Background(), "origin")
		if err != nil {
			t.Fatalf("SetDefaultRemote() error = %v", err)
		}
		if persisted.URL != "ssh://tangled.org/aly.gg/tg" {
			t.Fatalf("persisted = %+v, want sanitized URL", persisted)
		}
	})
}

func TestSetDefaultRemoteValidationAndPersistence(t *testing.T) {
	t.Run("hosted remote persists offline without appview calls", func(t *testing.T) {
		git := &testGit{
			remoteInspection: gitutil.RemoteInspection{
				Remotes: []gitutil.RemoteInfo{{
					Name: "upstream",
					Candidates: []gitutil.RemoteCandidate{{
						URL:     "git@tangled.org:tangled.org/core",
						Context: gitutil.RepoContext{Handle: "tangled.org", Repo: "core"},
					}},
				}},
			},
			setPreferredClear: []string{"origin"},
		}
		service := &Service{git: git}
		result, err := service.SetDefaultRemote(context.Background(), "upstream")
		if err != nil {
			t.Fatalf("SetDefaultRemote() error = %v", err)
		}
		if git.setPreferredInput != "upstream" {
			t.Fatalf("SetPreferredRemote called with %q, want upstream", git.setPreferredInput)
		}
		if result.Action != DefaultRemoteActionSet || result.Remote != "upstream" || result.Target != "tangled.org/core" || result.Host != "tangled.org" {
			t.Fatalf("result = %+v", result)
		}
		if !slices.Equal(result.Cleared, []string{"origin"}) {
			t.Fatalf("Cleared = %v, want [origin]", result.Cleared)
		}
	})

	t.Run("custom knot remote is verified against repository record", func(t *testing.T) {
		service, _, _ := migrationService(t)
		view := service.appview.(testAppview)
		view.repo = &tangled.Repo{
			URI:      "at://did:plc:repo/org.tangled.repo.manifest/self",
			OwnerDID: "did:plc:owner",
			Value: tangled.RepoMetadata{
				Name:    optionalString("tg"),
				Knot:    "knot.example",
				RepoDid: optionalString("did:plc:repo"),
			},
		}
		service.appview = view
		git := &testGit{
			remoteInspection: gitutil.RemoteInspection{
				Remotes: []gitutil.RemoteInfo{
					{
						Name: "custom",
						Candidates: []gitutil.RemoteCandidate{{
							URL: "git@knot.example:owner.test/tg",
							Context: gitutil.RepoContext{
								KnotHost: "knot.example",
								Handle:   "owner.test",
								Repo:     "tg",
							},
						}},
					},
					{
						Name: "wrongknot",
						Candidates: []gitutil.RemoteCandidate{{
							URL: "git@other.example:owner.test/tg",
							Context: gitutil.RepoContext{
								KnotHost: "other.example",
								Handle:   "owner.test",
								Repo:     "tg",
							},
						}},
					},
					{
						Name: "github",
						Candidates: []gitutil.RemoteCandidate{{
							URL: "git@github.com:alyraffauf/tg.git",
							Context: gitutil.RepoContext{
								KnotHost: "github.com",
								Handle:   "alyraffauf",
								Repo:     "tg",
							},
						}},
					},
				},
			},
		}
		service.git = git

		result, err := service.SetDefaultRemote(context.Background(), "custom")
		if err != nil {
			t.Fatalf("SetDefaultRemote(custom) error = %v", err)
		}
		if result.Remote != "custom" || result.Target != "owner.test/tg" || result.Host != "knot.example" {
			t.Fatalf("result = %+v", result)
		}

		if _, err := service.SetDefaultRemote(context.Background(), "wrongknot"); err == nil || !strings.Contains(err.Error(), "does not match repository record Knot") {
			t.Fatalf("SetDefaultRemote(wrongknot) error = %v, want Knot mismatch", err)
		}

		if _, err := service.SetDefaultRemote(context.Background(), "github"); err == nil || !strings.Contains(err.Error(), "not a valid ATProto handle or DID") {
			t.Fatalf("SetDefaultRemote(github) error = %v, want handle validation failure", err)
		}

		if _, err := service.SetDefaultRemote(context.Background(), "missing"); err == nil || !strings.Contains(err.Error(), `does not exist`) {
			t.Fatalf("SetDefaultRemote(missing) error = %v, want missing remote error", err)
		}
	})

	t.Run("rejects empty remote name", func(t *testing.T) {
		service := &Service{git: &testGit{}}
		if _, err := service.SetDefaultRemote(context.Background(), "   "); err == nil {
			t.Fatal("expected error for blank remote name")
		}
	})

	t.Run("hosted repository DID remote is verified like TargetFromCWD", func(t *testing.T) {
		service, _, _ := migrationService(t)
		view := service.appview.(testAppview)
		view.repo = &tangled.Repo{
			URI:      "at://did:plc:repo/org.tangled.repo.manifest/self",
			OwnerDID: "did:plc:owner",
			Value: tangled.RepoMetadata{
				Name:    optionalString("tg"),
				Knot:    "knot.example",
				RepoDid: optionalString("did:plc:repo"),
			},
		}
		service.appview = view
		service.git = &testGit{
			remoteInspection: gitutil.RemoteInspection{
				Remotes: []gitutil.RemoteInfo{
					{
						Name: "good-did",
						Candidates: []gitutil.RemoteCandidate{{
							URL:     "git@tangled.org:did:plc:repo",
							Context: gitutil.RepoContext{RepoDID: "did:plc:repo"},
						}},
					},
					{
						Name: "bad-did",
						Candidates: []gitutil.RemoteCandidate{{
							URL:     "git@tangled.org:did:plc:missing",
							Context: gitutil.RepoContext{RepoDID: "did:plc:missing"},
						}},
					},
				},
			},
		}

		result, err := service.SetDefaultRemote(context.Background(), "good-did")
		if err != nil {
			t.Fatalf("SetDefaultRemote(good-did) error = %v", err)
		}
		if result.Target != "owner.test/tg" || result.Host != "tangled.org" {
			t.Fatalf("result = %+v, want resolved owner.test/tg on tangled.org", result)
		}

		if _, err := service.SetDefaultRemote(context.Background(), "bad-did"); err == nil || !strings.Contains(err.Error(), "does not match a Tangled repository record") {
			t.Fatalf("SetDefaultRemote(bad-did) error = %v, want DID verification failure", err)
		}
	})
}

func TestUnsetDefaultRemoteAndTargetErrorHint(t *testing.T) {
	t.Run("unset reports cleared and warns on remaining external config", func(t *testing.T) {
		service := &Service{
			git: &testGit{
				unsetPreferredRes: gitutil.PreferredRemoteClear{
					Cleared:   []string{"upstream"},
					Remaining: []string{"global-remote"},
				},
			},
		}
		result, err := service.UnsetDefaultRemote(context.Background())
		if err != nil {
			t.Fatalf("UnsetDefaultRemote() error = %v", err)
		}
		if result.Action != DefaultRemoteActionUnset || !slices.Equal(result.Cleared, []string{"upstream"}) {
			t.Fatalf("result = %+v", result)
		}
		if len(result.Warnings) != 1 || !strings.Contains(result.Warnings[0], "global-remote") {
			t.Fatalf("warnings = %v", result.Warnings)
		}
	})

	t.Run("TargetFromCWD names preferred remote when resolution fails", func(t *testing.T) {
		service, _, _ := migrationService(t)
		view := service.appview.(testAppview)
		view.repo = &tangled.Repo{
			URI:      "at://did:plc:repo/org.tangled.repo.manifest/self",
			OwnerDID: "did:plc:owner",
			Value: tangled.RepoMetadata{
				Name:    optionalString("tg"),
				Knot:    "knot.example",
				RepoDid: optionalString("did:plc:repo"),
			},
		}
		service.appview = view
		service.git = &testGit{
			repoCandidates: []gitutil.RepoContext{{
				KnotHost:        "wrong.example",
				Handle:          "owner.test",
				Repo:            "tg",
				PreferredRemote: "upstream",
			}},
		}
		_, err := service.TargetFromCWD(context.Background())
		if err == nil || !strings.Contains(err.Error(), `preferred Git remote "upstream"`) || !strings.Contains(err.Error(), "tg repo set-default --unset") {
			t.Fatalf("TargetFromCWD() error = %v, want preferred-remote failure with unset hint", err)
		}
	})
}
