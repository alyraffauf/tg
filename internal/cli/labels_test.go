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

type labelEditRecorder struct {
	view        *app.ViewResult
	target      app.Target
	rkey        string
	title, body *string
	attachments []string
	labels      app.LabelEditInput
	expectedCID []string
	cwdCalls    int
	calls       int
}

func (recorder *labelEditRecorder) TargetFromCWD(context.Context) (app.Target, error) {
	recorder.cwdCalls++
	return app.Target{Handle: "alice.test", Repo: "project"}, nil
}

func (recorder *labelEditRecorder) ViewIssue(context.Context, app.Target, string, ...app.ViewOptions) (*app.ViewResult, error) {
	if recorder.view != nil {
		return recorder.view, nil
	}
	return &app.ViewResult{Rkey: "ticket", CID: "snapshot-cid", Title: "Current title", Body: "Current body"}, nil
}

func (recorder *labelEditRecorder) ViewPull(ctx context.Context, target app.Target, rkey string, opts ...app.ViewOptions) (*app.ViewResult, error) {
	return recorder.ViewIssue(ctx, target, rkey, opts...)
}

func (recorder *labelEditRecorder) EditIssue(_ context.Context, input app.EditTicketInput) (*app.UpdatedRecordResult, error) {
	recorder.calls++
	recorder.target, recorder.rkey, recorder.title, recorder.body = input.Target, input.Rkey, input.Title, input.Body
	recorder.attachments = input.Attachments
	recorder.labels, recorder.expectedCID = input.Labels, []string{input.ExpectedCID}
	return &app.UpdatedRecordResult{Rkey: input.Rkey}, nil
}

func (recorder *labelEditRecorder) EditPull(ctx context.Context, input app.EditTicketInput) (*app.UpdatedRecordResult, error) {
	return recorder.EditIssue(ctx, input)
}

func TestLabelOnlyEdits(t *testing.T) {
	t.Setenv("EDITOR", filepath.Join(t.TempDir(), "missing-editor"))
	for _, kind := range []string{"issue", "pull"} {
		for _, withText := range []bool{false, true} {
			t.Run(kind+map[bool]string{false: "/labels", true: "/labels-and-text"}[withText], func(t *testing.T) {
				recorder := &labelEditRecorder{}
				command := newIssueEditCommand(recorder)
				if kind == "pull" {
					command = newPREditCommand(recorder)
				}
				args := []string{"ticket", "--repo", "bob.test/other", "--add-label", "bug, urgent", "--add-label", "help wanted", "--remove-label", "done", "--expected-cid", "current"}
				if withText {
					args = append(args, "--title", "New title", "--body", "")
				}
				command.SetArgs(args)
				command.SetOut(io.Discard)
				command.SetErr(io.Discard)
				if err := command.Execute(); err != nil {
					t.Fatal(err)
				}
				if recorder.calls != 1 || recorder.target.Handle != "bob.test" || recorder.target.Repo != "other" {
					t.Fatalf("unexpected call: %+v", recorder)
				}
				want := app.LabelEditInput{AddLabels: []string{"bug, urgent", "help wanted"}, RemoveLabels: []string{"done"}}
				if !reflect.DeepEqual(recorder.labels, want) {
					t.Fatalf("labels = %#v, want %#v", recorder.labels, want)
				}
				if !reflect.DeepEqual(recorder.expectedCID, []string{"current"}) {
					t.Fatalf("expected CID = %v", recorder.expectedCID)
				}
				if withText {
					if recorder.title == nil || *recorder.title != "New title" || recorder.body == nil || *recorder.body != "" {
						t.Fatal("explicit title and empty body not preserved")
					}
				} else if recorder.title != nil || recorder.body != nil {
					t.Fatal("label-only edit changes title or body")
				}
			})
		}
	}
}

func TestListLabelFlagsPreserveExactNamesAndOtherFilters(t *testing.T) {
	args := []string{"--label", "bug, urgent", "--label", "Help wanted", "--author", "alice.test", "--state", "open", "--limit", "3", "--order", "asc"}
	for _, command := range []*cobra.Command{newIssueListCommand(nil), newPRListCommand(nil)} {
		if err := command.ParseFlags(args); err != nil {
			t.Fatal(err)
		}
		labels, err := command.Flags().GetStringArray("label")
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(labels, []string{"bug, urgent", "Help wanted"}) {
			t.Fatalf("labels = %q", labels)
		}
	}
	var flags listFlags
	command := &cobra.Command{}
	flags.add(command, nil, "open")
	if err := command.ParseFlags(args); err != nil {
		t.Fatal(err)
	}
	options, err := flags.options(command)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(options.Labels, []string{"bug, urgent", "Help wanted"}) || options.Author != "alice.test" || options.State != "open" || options.Limit != 3 || options.Order != "asc" {
		t.Fatalf("options = %+v", options)
	}
}

func TestRenderListLabelNames(t *testing.T) {
	var output bytes.Buffer
	renderList(&output, []app.Item{{Rkey: "ticket", Title: "Problem", Labels: []app.Label{{Name: "bug"}, {Name: "help wanted"}, {URI: "at://repo/label/unknown"}}}}, "empty")
	for _, want := range []string{"LABELS", "bug, help wanted, at://repo/label/unknown"} {
		if !strings.Contains(output.String(), want) {
			t.Fatalf("output %q does not contain %q", output.String(), want)
		}
	}
}

func TestEditClearAndReplaceLabelFlags(t *testing.T) {
	for _, kind := range []string{"issue", "pull"} {
		t.Run(kind+"/clear-only", func(t *testing.T) {
			recorder := &labelEditRecorder{}
			command := newIssueEditCommand(recorder)
			if kind == "pull" {
				command = newPREditCommand(recorder)
			}
			command.SetArgs([]string{"ticket", "--repo", "bob.test/other", "--clear-labels", "--expected-cid", "cid1"})
			command.SetOut(io.Discard)
			command.SetErr(io.Discard)
			if err := command.Execute(); err != nil {
				t.Fatal(err)
			}
			want := app.LabelEditInput{ClearLabels: true}
			if !reflect.DeepEqual(recorder.labels, want) {
				t.Fatalf("labels = %#v, want %#v", recorder.labels, want)
			}
		})

		t.Run(kind+"/replace", func(t *testing.T) {
			recorder := &labelEditRecorder{}
			command := newIssueEditCommand(recorder)
			if kind == "pull" {
				command = newPREditCommand(recorder)
			}
			command.SetArgs([]string{"ticket", "--repo", "bob.test/other", "--clear-labels", "--add-label", "area-cli", "--add-label", "bug, urgent"})
			command.SetOut(io.Discard)
			command.SetErr(io.Discard)
			if err := command.Execute(); err != nil {
				t.Fatal(err)
			}
			want := app.LabelEditInput{ClearLabels: true, AddLabels: []string{"area-cli", "bug, urgent"}}
			if !reflect.DeepEqual(recorder.labels, want) {
				t.Fatalf("labels = %#v, want %#v", recorder.labels, want)
			}
		})

		t.Run(kind+"/clear-false-allows-remove", func(t *testing.T) {
			recorder := &labelEditRecorder{}
			command := newIssueEditCommand(recorder)
			if kind == "pull" {
				command = newPREditCommand(recorder)
			}
			command.SetArgs([]string{"ticket", "--repo", "bob.test/other", "--clear-labels=false", "--remove-label", "bug"})
			command.SetOut(io.Discard)
			command.SetErr(io.Discard)
			if err := command.Execute(); err != nil {
				t.Fatal(err)
			}
			want := app.LabelEditInput{RemoveLabels: []string{"bug"}}
			if !reflect.DeepEqual(recorder.labels, want) {
				t.Fatalf("labels = %#v, want %#v", recorder.labels, want)
			}
		})

		t.Run(kind+"/clear-conflicts-with-remove", func(t *testing.T) {
			recorder := &labelEditRecorder{}
			command := newIssueEditCommand(recorder)
			if kind == "pull" {
				command = newPREditCommand(recorder)
			}
			command.SetArgs([]string{"ticket", "--clear-labels", "--remove-label", "bug"})
			command.SetOut(io.Discard)
			command.SetErr(io.Discard)
			if err := command.Execute(); err == nil {
				t.Fatal("accepted --clear-labels with --remove-label")
			}
			if recorder.calls != 0 {
				t.Fatalf("calls = %d", recorder.calls)
			}
		})

		t.Run(kind+"/replace-labels-with-attachments", func(t *testing.T) {
			recorder := &labelEditRecorder{}
			command := newIssueEditCommand(recorder)
			if kind == "pull" {
				command = newPREditCommand(recorder)
			}
			command.SetArgs([]string{
				"ticket",
				"--repo", "bob.test/other",
				"-a", "shot.png",
				"--attach", "demo.mp4",
				"--clear-labels",
				"--add-label", "docs",
			})
			command.SetOut(io.Discard)
			command.SetErr(io.Discard)
			if err := command.Execute(); err != nil {
				t.Fatal(err)
			}
			wantLabels := app.LabelEditInput{ClearLabels: true, AddLabels: []string{"docs"}}
			wantAttachments := []string{"shot.png", "demo.mp4"}
			if !reflect.DeepEqual(recorder.labels, wantLabels) || !reflect.DeepEqual(recorder.attachments, wantAttachments) {
				t.Fatalf("labels=%#v attachments=%#v", recorder.labels, recorder.attachments)
			}
		})
	}
}

func TestTicketLabelCommands(t *testing.T) {
	root := NewRoot(&app.Service{})
	for _, path := range [][]string{{"issue", "label"}, {"pr", "label"}} {
		if _, _, err := root.Find(path); err != nil {
			t.Fatalf("find %v: %v", path, err)
		}
	}

	for _, kind := range []string{"issue", "pull"} {
		newCmd := func(recorder *labelEditRecorder) *cobra.Command {
			if kind == "pull" {
				return newPRLabelCommand(recorder)
			}
			return newIssueLabelCommand(recorder)
		}

		t.Run(kind+"/add-and-remove", func(t *testing.T) {
			recorder := &labelEditRecorder{}
			var stdout bytes.Buffer
			command := newCmd(recorder)
			command.SetArgs([]string{"ticket", "bug, urgent", "area-cli", "-r", "wontfix", "--repo", "bob.test/other", "--expected-cid", "cid1"})
			command.SetOut(&stdout)
			command.SetErr(io.Discard)
			if err := command.Execute(); err != nil {
				t.Fatal(err)
			}
			want := app.LabelEditInput{AddLabels: []string{"bug, urgent", "area-cli"}, RemoveLabels: []string{"wontfix"}}
			if recorder.calls != 1 || !reflect.DeepEqual(recorder.labels, want) || !reflect.DeepEqual(recorder.expectedCID, []string{"cid1"}) {
				t.Fatalf("recorder = %+v", recorder)
			}
			if !strings.Contains(stdout.String(), "Updated") || !strings.Contains(stdout.String(), "ticket") {
				t.Fatalf("stdout = %q", stdout.String())
			}
		})

		t.Run(kind+"/clear-and-replace", func(t *testing.T) {
			recorder := &labelEditRecorder{}
			command := newCmd(recorder)
			command.SetArgs([]string{"ticket", "--clear", "area-cli", "--repo", "bob.test/other"})
			command.SetOut(io.Discard)
			command.SetErr(io.Discard)
			if err := command.Execute(); err != nil {
				t.Fatal(err)
			}
			want := app.LabelEditInput{ClearLabels: true, AddLabels: []string{"area-cli"}}
			if !reflect.DeepEqual(recorder.labels, want) {
				t.Fatalf("labels = %#v, want %#v", recorder.labels, want)
			}
		})

		t.Run(kind+"/clear-only", func(t *testing.T) {
			recorder := &labelEditRecorder{}
			command := newCmd(recorder)
			command.SetArgs([]string{"ticket", "--clear", "--repo", "bob.test/other"})
			command.SetOut(io.Discard)
			command.SetErr(io.Discard)
			if err := command.Execute(); err != nil {
				t.Fatal(err)
			}
			want := app.LabelEditInput{ClearLabels: true, AddLabels: []string{}}
			if !reflect.DeepEqual(recorder.labels, want) {
				t.Fatalf("labels = %#v, want %#v", recorder.labels, want)
			}
		})

		t.Run(kind+"/clear-false-allows-remove", func(t *testing.T) {
			recorder := &labelEditRecorder{}
			command := newCmd(recorder)
			command.SetArgs([]string{"ticket", "--clear=false", "--remove", "bug", "--repo", "bob.test/other"})
			command.SetOut(io.Discard)
			command.SetErr(io.Discard)
			if err := command.Execute(); err != nil {
				t.Fatal(err)
			}
			want := app.LabelEditInput{AddLabels: []string{}, RemoveLabels: []string{"bug"}}
			if !reflect.DeepEqual(recorder.labels, want) {
				t.Fatalf("labels = %#v, want %#v", recorder.labels, want)
			}
		})

		t.Run(kind+"/rejects-empty-and-conflicting", func(t *testing.T) {
			for _, args := range [][]string{{"ticket"}, {"ticket", "--clear", "--remove", "bug"}} {
				recorder := &labelEditRecorder{}
				command := newCmd(recorder)
				command.SetArgs(args)
				command.SetOut(io.Discard)
				command.SetErr(io.Discard)
				if err := command.Execute(); err == nil {
					t.Fatalf("args %v unexpectedly succeeded", args)
				}
				if recorder.calls != 0 {
					t.Fatalf("args %v invoked service", args)
				}
			}
		})
	}
}

func TestLabelCommandsAndEditsAcceptTicketRefs(t *testing.T) {
	t.Run("issue label resolves web URL and AT URI without CWD and rejects pull URL", func(t *testing.T) {
		recorder := &labelEditRecorder{}
		cmd := newIssueLabelCommand(recorder)
		cmd.SetArgs([]string{"https://tangled.org/aly.gg/tg/issues/122", "bug", "--remove", "wontfix"})
		cmd.SetOut(io.Discard)
		cmd.SetErr(io.Discard)
		if err := cmd.Execute(); err != nil {
			t.Fatalf("Execute() error = %v", err)
		}
		if recorder.cwdCalls != 0 || recorder.target != (app.Target{Handle: "aly.gg", Repo: "tg"}) || recorder.rkey != "122" {
			t.Fatalf("recorder = %+v", recorder)
		}
		want := app.LabelEditInput{AddLabels: []string{"bug"}, RemoveLabels: []string{"wontfix"}}
		if !reflect.DeepEqual(recorder.labels, want) {
			t.Fatalf("labels = %#v, want %#v", recorder.labels, want)
		}

		atRecorder := &labelEditRecorder{}
		atCmd := newIssueLabelCommand(atRecorder)
		atCmd.SetArgs([]string{"at://did:plc:repo/org.tangled.track.ticket/122", "--clear", "docs"})
		atCmd.SetOut(io.Discard)
		atCmd.SetErr(io.Discard)
		if err := atCmd.Execute(); err != nil {
			t.Fatalf("AT URI Execute() error = %v", err)
		}
		if atRecorder.cwdCalls != 0 || atRecorder.target != (app.Target{RepoDID: "did:plc:repo"}) || atRecorder.rkey != "122" {
			t.Fatalf("atRecorder = %+v", atRecorder)
		}

		bad := newIssueLabelCommand(&labelEditRecorder{})
		bad.SetArgs([]string{"https://tangled.org/aly.gg/tg/pulls/130", "bug"})
		bad.SetOut(io.Discard)
		bad.SetErr(io.Discard)
		if err := bad.Execute(); err == nil || !strings.Contains(err.Error(), "points to a pull request, not an issue") {
			t.Fatalf("pull URL on issue label error = %v", err)
		}
	})

	t.Run("pr label resolves web URL without CWD and rejects issue URL or conflicting --repo", func(t *testing.T) {
		recorder := &labelEditRecorder{}
		cmd := newPRLabelCommand(recorder)
		cmd.SetArgs([]string{"https://tangled.org/aly.gg/tg/pulls/130/latest", "--clear", "area-cli"})
		cmd.SetOut(io.Discard)
		cmd.SetErr(io.Discard)
		if err := cmd.Execute(); err != nil {
			t.Fatalf("Execute() error = %v", err)
		}
		if recorder.cwdCalls != 0 || recorder.target != (app.Target{Handle: "aly.gg", Repo: "tg"}) || recorder.rkey != "130" {
			t.Fatalf("recorder = %+v", recorder)
		}
		want := app.LabelEditInput{ClearLabels: true, AddLabels: []string{"area-cli"}}
		if !reflect.DeepEqual(recorder.labels, want) {
			t.Fatalf("labels = %#v, want %#v", recorder.labels, want)
		}

		badKind := newPRLabelCommand(&labelEditRecorder{})
		badKind.SetArgs([]string{"https://tangled.org/aly.gg/tg/issues/122", "bug"})
		badKind.SetOut(io.Discard)
		badKind.SetErr(io.Discard)
		if err := badKind.Execute(); err == nil || !strings.Contains(err.Error(), "points to an issue, not a pull request") {
			t.Fatalf("issue URL on pr label error = %v", err)
		}

		conflict := newPRLabelCommand(&labelEditRecorder{})
		conflict.SetArgs([]string{"https://tangled.org/aly.gg/tg/pulls/130", "--repo", "other.test/repo", "bug"})
		conflict.SetOut(io.Discard)
		conflict.SetErr(io.Discard)
		if err := conflict.Execute(); err == nil || !strings.Contains(err.Error(), "conflicts with pull request repository") {
			t.Fatalf("conflicting --repo error = %v", err)
		}
	})

	t.Run("issue and pr edit resolve URL and AT URI with --clear-labels", func(t *testing.T) {
		issueRec := &labelEditRecorder{}
		issueCmd := newIssueEditCommand(issueRec)
		issueCmd.SetArgs([]string{"https://tangled.org/aly.gg/tg/issues/122", "--clear-labels", "--add-label", "docs"})
		issueCmd.SetOut(io.Discard)
		issueCmd.SetErr(io.Discard)
		if err := issueCmd.Execute(); err != nil {
			t.Fatalf("issue edit Execute() error = %v", err)
		}
		if issueRec.cwdCalls != 0 || issueRec.target != (app.Target{Handle: "aly.gg", Repo: "tg"}) || issueRec.rkey != "122" {
			t.Fatalf("issueRec = %+v", issueRec)
		}
		if !reflect.DeepEqual(issueRec.labels, app.LabelEditInput{ClearLabels: true, AddLabels: []string{"docs"}}) {
			t.Fatalf("issueRec.labels = %#v", issueRec.labels)
		}

		prRec := &labelEditRecorder{}
		prCmd := newPREditCommand(prRec)
		prCmd.SetArgs([]string{"at://did:plc:repo/org.tangled.track.ticket/130", "--clear-labels", "--add-label", "area-cli"})
		prCmd.SetOut(io.Discard)
		prCmd.SetErr(io.Discard)
		if err := prCmd.Execute(); err != nil {
			t.Fatalf("pr edit Execute() error = %v", err)
		}
		if prRec.cwdCalls != 0 || prRec.target != (app.Target{RepoDID: "did:plc:repo"}) || prRec.rkey != "130" {
			t.Fatalf("prRec = %+v", prRec)
		}
		if !reflect.DeepEqual(prRec.labels, app.LabelEditInput{ClearLabels: true, AddLabels: []string{"area-cli"}}) {
			t.Fatalf("prRec.labels = %#v", prRec.labels)
		}
	})
}
