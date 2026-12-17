package cli

import (
	"bytes"
	"context"
	"io"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

type assignRecorder struct {
	input  app.AssignTicketInput
	result *app.AssignResult
	calls  int
}

func (*assignRecorder) TargetFromCWD(context.Context) (app.Target, error) {
	return app.Target{Handle: "alice.test", Repo: "project"}, nil
}

func (r *assignRecorder) AssignIssue(_ context.Context, input app.AssignTicketInput) (*app.AssignResult, error) {
	r.calls++
	r.input = input
	if r.result != nil {
		return r.result, nil
	}
	return &app.AssignResult{
		Rkey:      input.Rkey,
		URI:       "at://did:plc:repo/org.tangled.track.ticket/" + input.Rkey,
		CID:       "bafynew",
		Assignees: []app.Author{{DID: "did:plc:alice", Handle: "alice.test"}},
	}, nil
}

func (r *assignRecorder) AssignPull(ctx context.Context, input app.AssignTicketInput) (*app.AssignResult, error) {
	return r.AssignIssue(ctx, input)
}

func TestIssueAndPRAssignCommands(t *testing.T) {
	for _, kind := range []string{"issue", "pr"} {
		t.Run(kind+"/add-and-remove", func(t *testing.T) {
			recorder := &assignRecorder{}
			cmd := newIssueAssignCommand(recorder)
			if kind == "pr" {
				cmd = newPRAssignCommand(recorder)
			}
			var out bytes.Buffer
			cmd.SetOut(&out)
			cmd.SetErr(io.Discard)
			cmd.SetArgs([]string{"42", "me", "bob.test", "-r", "carol.test", "--repo", "owner.test/repo", "--expected-cid", "bafyold"})
			if err := cmd.Execute(); err != nil {
				t.Fatal(err)
			}
			if recorder.calls != 1 {
				t.Fatalf("calls = %d, want 1", recorder.calls)
			}
			if recorder.input.Rkey != "42" || recorder.input.Target.Handle != "owner.test" || recorder.input.Target.Repo != "repo" || recorder.input.ExpectedCID != "bafyold" {
				t.Fatalf("input = %+v", recorder.input)
			}
			wantEdit := app.AssigneeEditInput{Add: []string{"me", "bob.test"}, Remove: []string{"carol.test"}}
			if !reflect.DeepEqual(recorder.input.Assignees, wantEdit) {
				t.Fatalf("assignees = %+v, want %+v", recorder.input.Assignees, wantEdit)
			}
			if !strings.Contains(out.String(), "42 assignees: alice.test") {
				t.Fatalf("output = %q", out.String())
			}
		})

		t.Run(kind+"/clear-alone", func(t *testing.T) {
			recorder := &assignRecorder{
				result: &app.AssignResult{Rkey: "42", Assignees: []app.Author{}},
			}
			cmd := newIssueAssignCommand(recorder)
			if kind == "pr" {
				cmd = newPRAssignCommand(recorder)
			}
			var out bytes.Buffer
			cmd.SetOut(&out)
			cmd.SetErr(io.Discard)
			cmd.SetArgs([]string{"42", "--clear"})
			if err := cmd.Execute(); err != nil {
				t.Fatal(err)
			}
			if !recorder.input.Assignees.Clear || len(recorder.input.Assignees.Add) != 0 {
				t.Fatalf("assignees = %+v", recorder.input.Assignees)
			}
			if !strings.Contains(out.String(), "42 assignees: none") {
				t.Fatalf("output = %q", out.String())
			}
		})

		t.Run(kind+"/clear-with-users", func(t *testing.T) {
			recorder := &assignRecorder{}
			cmd := newIssueAssignCommand(recorder)
			if kind == "pr" {
				cmd = newPRAssignCommand(recorder)
			}
			cmd.SetOut(io.Discard)
			cmd.SetErr(io.Discard)
			cmd.SetArgs([]string{"42", "--clear", "alice.test"})
			if err := cmd.Execute(); err != nil {
				t.Fatal(err)
			}
			want := app.AssigneeEditInput{Clear: true, Add: []string{"alice.test"}}
			if !reflect.DeepEqual(recorder.input.Assignees, want) {
				t.Fatalf("assignees = %+v, want %+v", recorder.input.Assignees, want)
			}
		})

		t.Run(kind+"/rejects-empty-and-conflicting-flags", func(t *testing.T) {
			for _, args := range [][]string{
				{"42"},
				{"42", "--clear", "-r", "me"},
			} {
				recorder := &assignRecorder{}
				cmd := newIssueAssignCommand(recorder)
				if kind == "pr" {
					cmd = newPRAssignCommand(recorder)
				}
				cmd.SetOut(io.Discard)
				cmd.SetErr(io.Discard)
				cmd.SetArgs(args)
				if err := cmd.Execute(); err == nil {
					t.Fatalf("args %v unexpectedly succeeded", args)
				}
				if recorder.calls != 0 {
					t.Fatalf("rejected args %v called service", args)
				}
			}
		})
	}
}

func TestIssueAndPRCreateForwardAssignFlag(t *testing.T) {
	t.Run("issue flags", func(t *testing.T) {
		service := &testIssueCreateService{}
		cmd := newIssueCreateCommand(service)
		cmd.SetOut(io.Discard)
		cmd.SetErr(io.Discard)
		cmd.SetArgs([]string{"Bug", "--body", "Details", "--assign", "me", "--assign", "bob.test", "--repo", "alice.test/project"})
		if err := cmd.Execute(); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(service.assignees, []string{"me", "bob.test"}) {
			t.Fatalf("assignees = %v", service.assignees)
		}
	})

	t.Run("issue editor", func(t *testing.T) {
		setInteractiveTerminal(t)
		pathLog := filepath.Join(t.TempDir(), "path")
		t.Setenv("EDITOR", writeDraftEditor(t, pathLog, "Bug\n\nDetails\n", 0))
		service := &testIssueCreateService{}
		cmd := newIssueCreateCommand(service)
		cmd.SetIn(nil)
		cmd.SetOut(io.Discard)
		cmd.SetErr(io.Discard)
		cmd.SetArgs([]string{"--assign", "me", "--repo", "alice.test/project"})
		if err := cmd.Execute(); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(service.assignees, []string{"me"}) {
			t.Fatalf("assignees = %v", service.assignees)
		}
	})

	t.Run("pr flags", func(t *testing.T) {
		service := &testPullCreateService{}
		cmd := newPRCreateCommand(service)
		cmd.SetOut(io.Discard)
		cmd.SetErr(io.Discard)
		cmd.SetArgs([]string{"--title", "Fix", "--assign", "me", "--assign", "did:plc:bob", "--repo", "alice.test/project"})
		if err := cmd.Execute(); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(service.input.Assignees, []string{"me", "did:plc:bob"}) {
			t.Fatalf("assignees = %v", service.input.Assignees)
		}
	})

	t.Run("pr fill", func(t *testing.T) {
		service := &testPullCreateService{}
		cmd := newPRCreateCommand(service)
		cmd.SetOut(io.Discard)
		cmd.SetErr(io.Discard)
		cmd.SetArgs([]string{"--fill", "--assign", "me", "--assign", "bob.test", "--repo", "alice.test/project"})
		if err := cmd.Execute(); err != nil {
			t.Fatal(err)
		}
		if !service.input.Fill || !reflect.DeepEqual(service.input.Assignees, []string{"me", "bob.test"}) {
			t.Fatalf("input = %+v", service.input)
		}
	})

	t.Run("pr editor", func(t *testing.T) {
		setInteractiveTerminal(t)
		pathLog := filepath.Join(t.TempDir(), "path")
		t.Setenv("EDITOR", writeDraftEditor(t, pathLog, "Fix PR\n\nDetails\n", 0))
		service := &testPullCreateService{}
		cmd := newPRCreateCommand(service)
		cmd.SetIn(nil)
		cmd.SetOut(io.Discard)
		cmd.SetErr(io.Discard)
		cmd.SetArgs([]string{"--assign", "me", "--assign", "bob.test", "--repo", "alice.test/project"})
		if err := cmd.Execute(); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(service.input.Assignees, []string{"me", "bob.test"}) {
			t.Fatalf("assignees = %v", service.input.Assignees)
		}
	})
}

func TestAssignRenderingAndCompletion(t *testing.T) {
	var md bytes.Buffer
	if err := renderMarkdownValue(&md, &app.AssignResult{
		Rkey:      "42",
		URI:       "at://did:plc:repo/org.tangled.track.ticket/42",
		CID:       "bafynew",
		Assignees: []app.Author{{DID: "did:plc:alice", Handle: "alice.test"}, {DID: "did:plc:bob", Handle: "bob.test"}},
	}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(md.String(), "- **Assignees:** alice.test, bob.test\n") {
		t.Fatalf("markdown = %q", md.String())
	}

	var clearedMD bytes.Buffer
	if err := renderMarkdownValue(&clearedMD, &app.AssignResult{Rkey: "42"}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(clearedMD.String(), "- **Assignees:** none\n") {
		t.Fatalf("cleared markdown = %q", clearedMD.String())
	}

	var viewMD bytes.Buffer
	if err := renderMarkdownValue(&viewMD, &app.ViewResult{
		Rkey:      "42",
		Title:     "Assigned issue",
		State:     "open",
		Author:    app.Author{DID: "did:plc:owner", Handle: "owner.test"},
		CreatedAt: "2026-10-01T00:00:00Z",
		Assignees: []app.Author{{DID: "did:plc:alice", Handle: "alice.test"}},
	}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(viewMD.String(), "- **Assignees:** alice.test\n") {
		t.Fatalf("view markdown = %q", viewMD.String())
	}

	var listBuf bytes.Buffer
	renderListWithColumns(&listBuf, []app.Item{{
		Rkey:      "42",
		Title:     "Assigned issue",
		State:     "open",
		Assignees: []app.Author{{DID: "did:plc:alice", Handle: "alice.test"}},
	}}, []listColumn{columnRkey, columnAssignees}, "empty")
	if !strings.Contains(listBuf.String(), "ASSIGNEES") || !strings.Contains(listBuf.String(), "alice.test") {
		t.Fatalf("list output = %q", listBuf.String())
	}

	// Completion on nil *app.Service must offer "me" without panicking.
	cmd := newIssueAssignCommand((*app.Service)(nil))
	got, directive := cmd.ValidArgsFunction(cmd, []string{"42"}, "m")
	if directive != cobra.ShellCompDirectiveNoFileComp || !reflect.DeepEqual(got, []string{"me"}) {
		t.Fatalf("completions = (%v, %v)", got, directive)
	}
}

func TestAssignAcceptsTicketURLAndATURI(t *testing.T) {
	t.Run("issue url", func(t *testing.T) {
		recorder := &assignRecorder{}
		cmd := newIssueAssignCommand(recorder)
		cmd.SetOut(io.Discard)
		cmd.SetErr(io.Discard)
		cmd.SetArgs([]string{"https://tangled.org/aly.gg/tg/issues/122", "me"})
		if err := cmd.Execute(); err != nil {
			t.Fatal(err)
		}
		if recorder.input.Target != (app.Target{Handle: "aly.gg", Repo: "tg"}) || recorder.input.Rkey != "122" {
			t.Fatalf("input = %+v", recorder.input)
		}
	})

	t.Run("pr at-uri", func(t *testing.T) {
		recorder := &assignRecorder{}
		cmd := newPRAssignCommand(recorder)
		cmd.SetOut(io.Discard)
		cmd.SetErr(io.Discard)
		cmd.SetArgs([]string{"at://did:plc:repo/org.tangled.track.ticket/153", "me"})
		if err := cmd.Execute(); err != nil {
			t.Fatal(err)
		}
		if recorder.input.Target != (app.Target{RepoDID: "did:plc:repo"}) || recorder.input.Rkey != "153" {
			t.Fatalf("input = %+v", recorder.input)
		}
	})
}
