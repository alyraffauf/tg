package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

type testIssueDeleteService struct {
	cwdTarget   app.Target
	cwdErr      error
	cwdCalls    int
	deleteCalls int
	gotTarget   app.Target
	gotRkey     string
	gotCIDs     []string
	result      *app.TicketDeleteResult
	deleteErr   error
}

func (s *testIssueDeleteService) TargetFromCWD(context.Context) (app.Target, error) {
	s.cwdCalls++
	return s.cwdTarget, s.cwdErr
}

func (s *testIssueDeleteService) DeleteIssue(_ context.Context, target app.Target, rkey string, expectedCID ...string) (*app.TicketDeleteResult, error) {
	s.deleteCalls++
	s.gotTarget = target
	s.gotRkey = rkey
	s.gotCIDs = append([]string(nil), expectedCID...)
	if s.deleteErr != nil {
		return nil, s.deleteErr
	}
	if s.result != nil {
		return s.result, nil
	}
	return &app.TicketDeleteResult{
		Rkey: rkey,
		URI:  "at://did:plc:repo/org.tangled.track.ticket/" + rkey,
	}, nil
}

func TestIssueDeleteRequiresYesBeforeTouchingService(t *testing.T) {
	service := &testIssueDeleteService{}
	command := newIssueDeleteCommand(service)
	command.SetArgs([]string{"42"})
	command.SetErr(io.Discard)

	err := command.Execute()
	if err == nil || !strings.Contains(err.Error(), "--yes") {
		t.Fatalf("Execute() error = %v, want --yes confirmation error", err)
	}
	if service.cwdCalls != 0 || service.deleteCalls != 0 {
		t.Fatalf("service called without --yes: cwd=%d delete=%d", service.cwdCalls, service.deleteCalls)
	}
}

func TestIssueDeleteRejectsEmptyExpectedCIDFlag(t *testing.T) {
	service := &testIssueDeleteService{}
	command := newIssueDeleteCommand(service)
	command.SetArgs([]string{"--yes", "--expected-cid=", "--repo", "alice.test/repo", "42"})
	command.SetErr(io.Discard)

	err := command.Execute()
	if err == nil || !strings.Contains(err.Error(), "--expected-cid must not be empty") {
		t.Fatalf("Execute() error = %v, want empty expected-cid error", err)
	}
	if service.deleteCalls != 0 {
		t.Fatalf("service called with empty --expected-cid: %d", service.deleteCalls)
	}
}

func TestIssueDeletePassesFlagsAndRendersOutputs(t *testing.T) {
	for _, mode := range []string{"human", "json", "markdown"} {
		t.Run(mode, func(t *testing.T) {
			service := &testIssueDeleteService{
				result: &app.TicketDeleteResult{
					Rkey:     "42",
					URI:      "at://did:plc:repo/org.tangled.track.ticket/42",
					Warnings: []string{"deleted at://did:plc:repo/org.tangled.track.ticket/42, but Bobbin has not confirmed indexing: NotSettled"},
				},
			}
			root := &cobra.Command{Use: "tg", SilenceErrors: true, SilenceUsage: true}
			root.PersistentFlags().Bool("json", false, "")
			root.PersistentFlags().Bool("markdown", false, "")
			root.AddCommand(newIssueDeleteCommand(service))

			args := []string{"delete", "--yes", "--repo", "alice.test/repo", "--expected-cid", "bafycid", "42"}
			switch mode {
			case "json":
				args = append([]string{"--json"}, args...)
			case "markdown":
				args = append([]string{"--markdown"}, args...)
			}
			var stdout, stderr bytes.Buffer
			root.SetArgs(args)
			root.SetOut(&stdout)
			root.SetErr(&stderr)

			if err := root.Execute(); err != nil {
				t.Fatalf("Execute() error = %v", err)
			}
			if service.deleteCalls != 1 || service.gotTarget != (app.Target{Handle: "alice.test", Repo: "repo"}) || service.gotRkey != "42" || len(service.gotCIDs) != 1 || service.gotCIDs[0] != "bafycid" {
				t.Fatalf("service call = calls:%d target:%+v rkey:%q cids:%v", service.deleteCalls, service.gotTarget, service.gotRkey, service.gotCIDs)
			}

			switch mode {
			case "human":
				if stdout.String() != "Deleted issue 42\n" {
					t.Fatalf("stdout = %q", stdout.String())
				}
				if !strings.Contains(stderr.String(), "Bobbin has not confirmed indexing") {
					t.Fatalf("stderr = %q, want warning", stderr.String())
				}
			case "json":
				var got app.TicketDeleteResult
				if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
					t.Fatalf("decode JSON: %v (%q)", err, stdout.String())
				}
				if got.Rkey != "42" || got.URI != "at://did:plc:repo/org.tangled.track.ticket/42" || len(got.Warnings) != 1 {
					t.Fatalf("json = %+v", got)
				}
				if stderr.Len() != 0 {
					t.Fatalf("stderr = %q, want empty in --json mode", stderr.String())
				}
			case "markdown":
				out := stdout.String()
				if !strings.Contains(out, "- **Deleted:** `42`") || !strings.Contains(out, "- **URI:** `at://did:plc:repo/org.tangled.track.ticket/42`") {
					t.Fatalf("markdown = %q", out)
				}
				if !strings.Contains(stderr.String(), "Bobbin has not confirmed indexing") {
					t.Fatalf("stderr = %q, want warning", stderr.String())
				}
			}
		})
	}
}

func TestIssueDeleteRegisteredWithRmAliasAndWrapsErrors(t *testing.T) {
	root := NewRoot(&app.Service{})
	cmd, _, err := root.Find([]string{"issue", "rm"})
	if err != nil {
		t.Fatalf("Find(issue rm) error = %v", err)
	}
	if cmd.Name() != "delete" {
		t.Fatalf("Find(issue rm) = %q, want delete", cmd.Name())
	}

	service := &testIssueDeleteService{
		cwdTarget: app.Target{Handle: "alice.test", Repo: "repo"},
		deleteErr: errors.New("only a repository owner or collaborator can delete an issue"),
	}
	command := newIssueDeleteCommand(service)
	command.SetArgs([]string{"--yes", "42"})
	command.SetErr(io.Discard)
	err = command.Execute()
	if err == nil || !strings.Contains(err.Error(), "delete issue:") {
		t.Fatalf("Execute() error = %v, want wrapped delete issue error", err)
	}
}
