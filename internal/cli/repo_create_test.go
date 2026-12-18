package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

func TestRenderRepoCreateReportsDefaultBranchAndWarnings(t *testing.T) {
	command := &cobra.Command{}
	var stdout, stderr bytes.Buffer
	command.SetOut(&stdout)
	command.SetErr(&stderr)

	_ = output(command, &app.RepoCreateResult{
		Handle: "owner.test", Name: "example", Pushed: true, DefaultBranch: "main",
		Warnings: []string{"could not set another setting"},
	}, func(repo *app.RepoCreateResult) { renderRepoCreate(command, repo) })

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
			receipt := &app.RepoCreateResult{Handle: "owner.test", Name: "example", URI: "at://did:plc:repo/org.tangled.repo.manifest/self", RepoDID: "did:plc:repo", Declared: true, Warnings: []string{"indexing pending"}}
			command := newRepoCreateCommand(func(context.Context, app.CreateRepoInput) (*app.RepoCreateResult, error) { return receipt, failure }, "", "22", "https")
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
				var result app.RepoCreateResult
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
	command := newRepoCreateCommand(func(_ context.Context, in app.CreateRepoInput) (*app.RepoCreateResult, error) {
		got = in
		return &app.RepoCreateResult{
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
			command := newRepoCreateCommand(func(context.Context, app.CreateRepoInput) (*app.RepoCreateResult, error) {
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
