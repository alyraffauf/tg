package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

type fakePullDeleteService struct {
	cwdCalls int
	called   bool
	input    app.DeletePullInput
	result   *app.TicketDeleteResult
	err      error
}

func (f *fakePullDeleteService) TargetFromCWD(context.Context) (app.Target, error) {
	f.cwdCalls++
	return app.Target{Handle: "detected.test", Repo: "repo"}, nil
}

func (f *fakePullDeleteService) DeletePull(_ context.Context, input app.DeletePullInput) (*app.TicketDeleteResult, error) {
	f.called = true
	f.input = input
	if f.err != nil {
		return nil, f.err
	}
	return f.result, nil
}

func newTestPRDeleteRoot(service pullDeleteService) *cobra.Command {
	root := &cobra.Command{Use: "tg", SilenceErrors: true, SilenceUsage: true}
	root.PersistentFlags().Bool("json", false, "Print JSON output")
	root.PersistentFlags().Bool("markdown", false, "Print raw Markdown output")
	pr := &cobra.Command{Use: "pr"}
	pr.AddCommand(newPRDeleteCommand(service))
	root.AddCommand(pr)
	return root
}

func TestPRDeleteRequiresYesBeforeCallingService(t *testing.T) {
	for _, args := range [][]string{
		{"pr", "delete", "3m2zq4c6pmk2a"},
		{"pr", "rm", "3m2zq4c6pmk2a", "--force"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			service := &fakePullDeleteService{}
			root := newTestPRDeleteRoot(service)
			root.SetArgs(args)
			err := root.Execute()
			if err == nil || !strings.Contains(err.Error(), "--yes") {
				t.Fatalf("Execute() error = %v, want --yes prompt", err)
			}
			if service.called {
				t.Fatal("DeletePull called without --yes")
			}
		})
	}
}

func TestPRDeleteRejectsExplicitEmptyExpectedCID(t *testing.T) {
	for _, args := range [][]string{
		{"pr", "delete", "--yes", "--expected-cid=", "3m2zq4c6pmk2a"},
		{"pr", "delete", "--yes", "--expected-cid", "   ", "3m2zq4c6pmk2a"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			service := &fakePullDeleteService{}
			root := newTestPRDeleteRoot(service)
			root.SetArgs(args)
			err := root.Execute()
			if err == nil || !strings.Contains(err.Error(), "--expected-cid") {
				t.Fatalf("Execute() error = %v, want --expected-cid error", err)
			}
			if service.called {
				t.Fatal("DeletePull called with empty --expected-cid")
			}
		})
	}
}

func TestPRDeletePassesFlagsAndRendersOutputs(t *testing.T) {
	uri := "at://did:plc:repo/org.tangled.track.ticket/3m2zq4c6pmk2a"

	t.Run("human via rm alias", func(t *testing.T) {
		service := &fakePullDeleteService{result: &app.TicketDeleteResult{Rkey: "3m2zq4c6pmk2a", URI: uri}}
		root := newTestPRDeleteRoot(service)
		var out bytes.Buffer
		root.SetOut(&out)
		root.SetArgs([]string{"pr", "rm", "--yes", "--force", "--expected-cid", "bafycid", "--repo", "alice.test/demo", "3m2zq4c6pmk2a"})
		if err := root.Execute(); err != nil {
			t.Fatalf("Execute() error = %v", err)
		}
		if !service.called {
			t.Fatal("DeletePull was not called")
		}
		if service.input.Target.Handle != "alice.test" || service.input.Target.Repo != "demo" || service.input.Rkey != "3m2zq4c6pmk2a" || service.input.ExpectedCID != "bafycid" || !service.input.Force {
			t.Fatalf("input = %+v", service.input)
		}
		if got := out.String(); got != "Deleted pull request 3m2zq4c6pmk2a\n" {
			t.Fatalf("stdout = %q", got)
		}
	})

	t.Run("json", func(t *testing.T) {
		service := &fakePullDeleteService{result: &app.TicketDeleteResult{Rkey: "3m2zq4c6pmk2a", URI: uri}}
		root := newTestPRDeleteRoot(service)
		var out bytes.Buffer
		root.SetOut(&out)
		root.SetArgs([]string{"--json", "pr", "delete", "--yes", "--repo", "alice.test/demo", "3m2zq4c6pmk2a"})
		if err := root.Execute(); err != nil {
			t.Fatalf("Execute() error = %v", err)
		}
		var got app.TicketDeleteResult
		if err := json.Unmarshal(out.Bytes(), &got); err != nil {
			t.Fatalf("unmarshal json: %v (%s)", err, out.String())
		}
		if got.Rkey != "3m2zq4c6pmk2a" || got.URI != uri {
			t.Fatalf("json = %+v", got)
		}
	})

	t.Run("markdown", func(t *testing.T) {
		service := &fakePullDeleteService{result: &app.TicketDeleteResult{Rkey: "3m2zq4c6pmk2a", URI: uri}}
		root := newTestPRDeleteRoot(service)
		var out bytes.Buffer
		root.SetOut(&out)
		root.SetArgs([]string{"--markdown", "pr", "delete", "--yes", "--repo", "alice.test/demo", "3m2zq4c6pmk2a"})
		if err := root.Execute(); err != nil {
			t.Fatalf("Execute() error = %v", err)
		}
		if got := out.String(); !strings.Contains(got, "`3m2zq4c6pmk2a`") || !strings.Contains(got, "`"+uri+"`") {
			t.Fatalf("markdown = %q", got)
		}
	})

	t.Run("cwd target detection", func(t *testing.T) {
		service := &fakePullDeleteService{result: &app.TicketDeleteResult{Rkey: "3m2zq4c6pmk2a", URI: uri}}
		root := newTestPRDeleteRoot(service)
		var out bytes.Buffer
		root.SetOut(&out)
		root.SetArgs([]string{"pr", "delete", "--yes", "3m2zq4c6pmk2a"})
		if err := root.Execute(); err != nil {
			t.Fatalf("Execute() error = %v", err)
		}
		if service.input.Target.Handle != "detected.test" || service.input.Target.Repo != "repo" {
			t.Fatalf("detected target = %+v", service.input.Target)
		}
	})
}

func TestPRDeleteResolvesURLAndATURIAndPreservesSafeguards(t *testing.T) {
	uri := "at://did:plc:repo/org.tangled.track.ticket/3m2zq4c6pmk2a"

	t.Run("web URL without repo or CWD preserves flags", func(t *testing.T) {
		service := &fakePullDeleteService{result: &app.TicketDeleteResult{Rkey: "3m2zq4c6pmk2a", URI: uri}}
		root := newTestPRDeleteRoot(service)
		var out bytes.Buffer
		root.SetOut(&out)
		root.SetArgs([]string{"pr", "delete", "--yes", "--force", "--expected-cid", "bafycid", "https://tangled.org/alice.test/demo/pulls/3m2zq4c6pmk2a/latest"})
		if err := root.Execute(); err != nil {
			t.Fatalf("Execute() error = %v", err)
		}
		if service.cwdCalls != 0 {
			t.Fatalf("TargetFromCWD called %d times, want 0", service.cwdCalls)
		}
		if !service.called {
			t.Fatal("DeletePull was not called")
		}
		if service.input.Target != (app.Target{Handle: "alice.test", Repo: "demo"}) || service.input.Rkey != "3m2zq4c6pmk2a" || service.input.ExpectedCID != "bafycid" || !service.input.Force {
			t.Fatalf("input = %+v", service.input)
		}
	})

	t.Run("AT URI without repo or CWD", func(t *testing.T) {
		service := &fakePullDeleteService{result: &app.TicketDeleteResult{Rkey: "3m2zq4c6pmk2a", URI: uri}}
		root := newTestPRDeleteRoot(service)
		var out bytes.Buffer
		root.SetOut(&out)
		root.SetArgs([]string{"pr", "delete", "--yes", uri})
		if err := root.Execute(); err != nil {
			t.Fatalf("Execute() error = %v", err)
		}
		if service.cwdCalls != 0 {
			t.Fatalf("TargetFromCWD called %d times, want 0", service.cwdCalls)
		}
		if service.input.Target != (app.Target{RepoDID: "did:plc:repo"}) || service.input.Rkey != "3m2zq4c6pmk2a" {
			t.Fatalf("input = %+v", service.input)
		}
	})

	t.Run("URL without --yes rejected before calling service", func(t *testing.T) {
		service := &fakePullDeleteService{}
		root := newTestPRDeleteRoot(service)
		root.SetArgs([]string{"pr", "delete", "https://tangled.org/alice.test/demo/pulls/3m2zq4c6pmk2a"})
		err := root.Execute()
		if err == nil || !strings.Contains(err.Error(), "--yes") {
			t.Fatalf("Execute() error = %v, want --yes error", err)
		}
		if service.called || service.cwdCalls != 0 {
			t.Fatalf("unexpected service calls: called=%v cwdCalls=%d", service.called, service.cwdCalls)
		}
	})

	t.Run("issue URL rejected before calling service", func(t *testing.T) {
		service := &fakePullDeleteService{}
		root := newTestPRDeleteRoot(service)
		root.SetArgs([]string{"pr", "delete", "--yes", "https://tangled.org/alice.test/demo/issues/3m2zq4c6pmk2a"})
		err := root.Execute()
		if err == nil || !strings.Contains(err.Error(), "points to an issue, not a pull request") {
			t.Fatalf("Execute() error = %v, want issue URL error", err)
		}
		if service.called {
			t.Fatal("DeletePull called for issue URL")
		}
	})

	t.Run("conflicting --repo rejected before calling service", func(t *testing.T) {
		service := &fakePullDeleteService{}
		root := newTestPRDeleteRoot(service)
		root.SetArgs([]string{"pr", "delete", "--yes", "--repo", "other.test/repo", "https://tangled.org/alice.test/demo/pulls/3m2zq4c6pmk2a"})
		err := root.Execute()
		if err == nil || !strings.Contains(err.Error(), "conflicts with pull request repository") {
			t.Fatalf("Execute() error = %v, want repo conflict error", err)
		}
		if service.called {
			t.Fatal("DeletePull called on --repo conflict")
		}
	})
}

func TestPRDeleteRegisteredInRoot(t *testing.T) {
	root := NewRoot(&app.Service{})
	cmd, _, err := root.Find([]string{"pr", "delete"})
	if err != nil {
		t.Fatalf("find pr delete: %v", err)
	}
	if cmd.Name() != "delete" {
		t.Fatalf("command name = %q, want delete", cmd.Name())
	}
	aliasCmd, _, err := root.Find([]string{"pr", "rm"})
	if err != nil {
		t.Fatalf("find pr rm: %v", err)
	}
	if aliasCmd != cmd {
		t.Fatal("pr rm alias did not resolve to pr delete")
	}
}
