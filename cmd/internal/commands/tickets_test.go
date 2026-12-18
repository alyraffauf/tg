package commands

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/cmd/internal/app"
	"github.com/alyraffauf/tg/cmd/internal/backend"
	"github.com/alyraffauf/tg/cmd/internal/termui"
)

type assignRecorder struct {
	input  app.AssignTicketInput
	result *backend.AssignResult
	calls  int
}

func (*assignRecorder) TargetFromCWD(context.Context) (backend.Target, error) {
	return backend.Target{Handle: "alice.test", Repo: "project"}, nil
}

func (r *assignRecorder) AssignIssue(_ context.Context, input app.AssignTicketInput) (*backend.AssignResult, error) {
	r.calls++
	r.input = input
	if r.result != nil {
		return r.result, nil
	}
	return &backend.AssignResult{
		Rkey:      input.Rkey,
		URI:       "at://did:plc:repo/org.tangled.track.ticket/" + input.Rkey,
		CID:       "bafynew",
		Assignees: []backend.Author{{DID: "did:plc:alice", Handle: "alice.test"}},
	}, nil
}

func (r *assignRecorder) AssignPull(ctx context.Context, input app.AssignTicketInput) (*backend.AssignResult, error) {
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
				result: &backend.AssignResult{Rkey: "42", Assignees: []backend.Author{}},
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

func TestAssignRenderingAndCompletion(t *testing.T) {
	var md bytes.Buffer
	if err := termui.RenderMarkdownValue(&md, &backend.AssignResult{
		Rkey:      "42",
		URI:       "at://did:plc:repo/org.tangled.track.ticket/42",
		CID:       "bafynew",
		Assignees: []backend.Author{{DID: "did:plc:alice", Handle: "alice.test"}, {DID: "did:plc:bob", Handle: "bob.test"}},
	}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(md.String(), "- **Assignees:** alice.test, bob.test\n") {
		t.Fatalf("markdown = %q", md.String())
	}

	var clearedMD bytes.Buffer
	if err := termui.RenderMarkdownValue(&clearedMD, &backend.AssignResult{Rkey: "42"}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(clearedMD.String(), "- **Assignees:** none\n") {
		t.Fatalf("cleared markdown = %q", clearedMD.String())
	}

	var viewMD bytes.Buffer
	if err := termui.RenderMarkdownValue(&viewMD, &backend.ViewResult{
		Rkey:      "42",
		Title:     "Assigned issue",
		State:     "open",
		Author:    backend.Author{DID: "did:plc:owner", Handle: "owner.test"},
		CreatedAt: "2026-10-01T00:00:00Z",
		Assignees: []backend.Author{{DID: "did:plc:alice", Handle: "alice.test"}},
	}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(viewMD.String(), "- **Assignees:** alice.test\n") {
		t.Fatalf("view markdown = %q", viewMD.String())
	}

	var listBuf bytes.Buffer
	termui.RenderListWithColumns(&listBuf, []backend.Item{{
		Rkey:      "42",
		Title:     "Assigned issue",
		State:     "open",
		Assignees: []backend.Author{{DID: "did:plc:alice", Handle: "alice.test"}},
	}}, []termui.ListColumn{termui.ColumnRkey, termui.ColumnAssignees}, "empty")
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
		if recorder.input.Target != (backend.Target{Handle: "aly.gg", Repo: "tg"}) || recorder.input.Rkey != "122" {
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
		if recorder.input.Target != (backend.Target{RepoDID: "did:plc:repo"}) || recorder.input.Rkey != "153" {
			t.Fatalf("input = %+v", recorder.input)
		}
	})
}

func TestParseTitledDraft(t *testing.T) {
	tests := []struct {
		name      string
		document  string
		wantTitle string
		wantBody  string
		wantError string
	}{
		{name: "title only", document: "Bug report\n", wantTitle: "Bug report"},
		{name: "empty body", document: "Bug report\n\n", wantTitle: "Bug report"},
		{name: "body", document: "Bug report\n\nSteps to reproduce\n\nMore detail\n", wantTitle: "Bug report", wantBody: "Steps to reproduce\n\nMore detail"},
		{name: "indented code body", document: "Bug report\n\n    code\n", wantTitle: "Bug report", wantBody: "    code"},
		{name: "trailing spaces preserved", document: "Bug report\n\nDetails  \n", wantTitle: "Bug report", wantBody: "Details  "},
		{name: "CRLF", document: "Bug report\r\n\r\nDetails\r\n", wantTitle: "Bug report", wantBody: "Details"},
		{name: "instructions removed", document: "Bug report\n\nDetails\n" + TitledDraftSentinel + "\nignored", wantTitle: "Bug report", wantBody: "Details"},
		{name: "other HTML comment retained", document: "Bug report\n\n<!-- keep this -->", wantTitle: "Bug report", wantBody: "<!-- keep this -->"},
		{name: "untouched template cancels", document: titledDraftTemplate, wantError: ErrTitledDraftCanceled.Error()},
		{name: "whitespace cancels", document: " \n\n\t", wantError: ErrTitledDraftCanceled.Error()},
		{name: "missing second line", document: "Bug report", wantError: "title must be followed by an empty line"},
		{name: "nonempty second line", document: "Bug report\nDetails", wantError: "second line must be empty"},
		{name: "empty title with body", document: "\n\nDetails", wantError: "title must not be empty"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			title, body, err := parseTitledDraft(test.document)
			if test.wantError != "" {
				if err == nil || !strings.Contains(err.Error(), test.wantError) {
					t.Fatalf("parseTitledDraft() error = %v, want containing %q", err, test.wantError)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseTitledDraft() error = %v", err)
			}
			if title != test.wantTitle || body != test.wantBody {
				t.Fatalf("parseTitledDraft() = (%q, %q), want (%q, %q)", title, body, test.wantTitle, test.wantBody)
			}
		})
	}
}

func TestIssueCreateBodyWithoutTitleDoesNotOpenEditor(t *testing.T) {
	command := NewIssueCreateCommand(nil)
	command.SetArgs([]string{"--body", "details"})
	command.SetErr(io.Discard)
	err := command.Execute()
	if err == nil || err.Error() != "title is required when --body or --body-file is used" {
		t.Fatalf("Execute() error = %v", err)
	}
}

func TestRemoveTitledDraftWarnsWhenRemovalFails(t *testing.T) {
	var errorOutput strings.Builder
	path := t.TempDir()
	if err := os.WriteFile(filepath.Join(path, "draft"), []byte("content"), 0o600); err != nil {
		t.Fatal(err)
	}
	removeTitledDraft(path, "issue", &errorOutput)
	if !strings.Contains(errorOutput.String(), "warning: remove issue draft") {
		t.Fatalf("warning = %q", errorOutput.String())
	}
}

func TestListLabelFlagsPreserveExactNamesAndOtherFilters(t *testing.T) {
	args := []string{"--label", "bug, urgent", "--label", "Help wanted", "--author", "alice.test", "--state", "open", "--limit", "3", "--order", "asc"}
	for _, command := range []*cobra.Command{NewIssueListCommand(nil), newPRListCommand(nil)} {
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
	var flags ListFlags
	command := &cobra.Command{}
	flags.add(command, nil, "open")
	if err := command.ParseFlags(args); err != nil {
		t.Fatal(err)
	}
	options, err := flags.Options(command)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(options.Labels, []string{"bug, urgent", "Help wanted"}) || options.Author != "alice.test" || options.State != "open" || options.Limit != 3 || options.Order != "asc" {
		t.Fatalf("options = %+v", options)
	}
}

type labelDefinitionRecorder struct {
	cwdTarget    backend.Target
	listTarget   backend.Target
	listOpts     app.LabelListOptions
	listResult   *backend.LabelListResult
	createInput  app.CreateLabelInput
	createResult *backend.LabelMutationResult
	editInput    app.EditLabelInput
	editResult   *backend.LabelMutationResult
	deleteInput  app.DeleteLabelInput
	deleteResult *backend.LabelDeleteResult
	calls        int
}

func (r *labelDefinitionRecorder) TargetFromCWD(context.Context) (backend.Target, error) {
	if r.cwdTarget.Handle != "" || r.cwdTarget.RepoDID != "" {
		return r.cwdTarget, nil
	}
	return backend.Target{Handle: "alice.test", Repo: "project"}, nil
}

func (r *labelDefinitionRecorder) ListLabels(_ context.Context, target backend.Target, opts app.LabelListOptions) (*backend.LabelListResult, error) {
	r.calls++
	r.listTarget = target
	r.listOpts = opts
	if r.listResult != nil {
		return r.listResult, nil
	}
	return &backend.LabelListResult{Items: []backend.LabelDefinition{}}, nil
}

func (r *labelDefinitionRecorder) CreateLabel(_ context.Context, input app.CreateLabelInput) (*backend.LabelMutationResult, error) {
	r.calls++
	r.createInput = input
	if r.createResult != nil {
		return r.createResult, nil
	}
	return &backend.LabelMutationResult{
		Key:   "needs-review",
		Name:  input.Name,
		Color: "#A855F7",
		URI:   "at://did:plc:repo/org.tangled.label.definition/needs-review",
		CID:   "bafytest",
	}, nil
}

func (r *labelDefinitionRecorder) EditLabel(_ context.Context, input app.EditLabelInput) (*backend.LabelMutationResult, error) {
	r.calls++
	r.editInput = input
	if r.editResult != nil {
		return r.editResult, nil
	}
	return &backend.LabelMutationResult{
		Key:   "needs-review",
		Name:  "review",
		Color: "#22C55E",
		URI:   "at://did:plc:repo/org.tangled.label.definition/needs-review",
		CID:   "bafytest2",
	}, nil
}

func (r *labelDefinitionRecorder) DeleteLabel(_ context.Context, input app.DeleteLabelInput) (*backend.LabelDeleteResult, error) {
	r.calls++
	r.deleteInput = input
	if r.deleteResult != nil {
		return r.deleteResult, nil
	}
	return &backend.LabelDeleteResult{
		Key:  "needs-review",
		Name: "Needs Review",
		URI:  "at://did:plc:repo/org.tangled.label.definition/needs-review",
	}, nil
}

func wrapLabelTestRoot(sub *cobra.Command) *cobra.Command {
	root := &cobra.Command{Use: "tg"}
	root.PersistentFlags().Bool("json", false, "")
	root.PersistentFlags().Bool("markdown", false, "")
	label := labelCommand()
	label.AddCommand(sub)
	root.AddCommand(label)
	return root
}

func TestLabelListCommandFormatsAndTargets(t *testing.T) {
	total := int64(2)
	sample := &backend.LabelListResult{
		Items: []backend.LabelDefinition{
			{Key: "needs-review", Name: "Needs Review", Color: "#A855F7", URI: "at://did:plc:repo/org.tangled.label.definition/needs-review", CreatedAt: "2026-10-01T00:00:00Z"},
		},
		Total:    &total,
		Warnings: []backend.RecordWarning{{URI: "at://did:plc:repo/org.tangled.label.definition/bad", Error: "invalid"}},
	}

	t.Run("positional target plain table and warnings", func(t *testing.T) {
		recorder := &labelDefinitionRecorder{listResult: sample}
		root := wrapLabelTestRoot(newLabelListCommand(recorder))
		var out, errOut bytes.Buffer
		root.SetOut(&out)
		root.SetErr(&errOut)
		root.SetArgs([]string{"label", "ls", "bob.test/other", "--limit", "1", "--order", "desc"})
		if err := root.Execute(); err != nil {
			t.Fatal(err)
		}
		if recorder.listTarget.Handle != "bob.test" || recorder.listTarget.Repo != "other" {
			t.Fatalf("target=%+v", recorder.listTarget)
		}
		if recorder.listOpts.Limit != 1 || recorder.listOpts.Order != "desc" {
			t.Fatalf("opts=%+v", recorder.listOpts)
		}
		for _, want := range []string{"NAME", "KEY", "COLOR", "Needs Review", "needs-review", "#A855F7"} {
			if !strings.Contains(out.String(), want) {
				t.Fatalf("stdout %q missing %q", out.String(), want)
			}
		}
		if !strings.Contains(errOut.String(), "warning:") {
			t.Fatalf("stderr %q missing warning", errOut.String())
		}
	})

	t.Run("repo flag JSON and Markdown", func(t *testing.T) {
		recorder := &labelDefinitionRecorder{listResult: sample}
		root := wrapLabelTestRoot(newLabelListCommand(recorder))
		var out bytes.Buffer
		root.SetOut(&out)
		root.SetErr(&bytes.Buffer{})
		root.SetArgs([]string{"label", "list", "-R", "bob.test/other", "--json"})
		if err := root.Execute(); err != nil {
			t.Fatal(err)
		}
		var decoded backend.LabelListResult
		if err := json.Unmarshal(out.Bytes(), &decoded); err != nil {
			t.Fatalf("unmarshal json: %v\n%s", err, out.String())
		}
		if len(decoded.Items) != 1 || decoded.Items[0].Key != "needs-review" {
			t.Fatalf("decoded=%+v", decoded)
		}

		recorderMD := &labelDefinitionRecorder{listResult: sample}
		rootMD := wrapLabelTestRoot(newLabelListCommand(recorderMD))
		var mdOut bytes.Buffer
		rootMD.SetOut(&mdOut)
		rootMD.SetErr(&bytes.Buffer{})
		rootMD.SetArgs([]string{"label", "list", "--markdown"})
		if err := rootMD.Execute(); err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{"| Name | Key | Color | Created |", "Needs Review", "`needs-review`", "`#A855F7`"} {
			if !strings.Contains(mdOut.String(), want) {
				t.Fatalf("markdown %q missing %q", mdOut.String(), want)
			}
		}
	})

	t.Run("rejects conflicting positional and repo flag or non-positive limit", func(t *testing.T) {
		for _, args := range [][]string{
			{"label", "list", "alice.test/project", "--repo", "bob.test/other"},
			{"label", "list", "--limit", "0"},
		} {
			recorder := &labelDefinitionRecorder{}
			root := wrapLabelTestRoot(newLabelListCommand(recorder))
			root.SetOut(&bytes.Buffer{})
			root.SetErr(&bytes.Buffer{})
			root.SetArgs(args)
			if err := root.Execute(); err == nil {
				t.Fatalf("accepted invalid args %v", args)
			}
			if recorder.calls != 0 {
				t.Fatalf("invalid args %v called service", args)
			}
		}
	})
}

func TestLabelCreateEditDeleteCommands(t *testing.T) {
	t.Run("create forwards flags and renders human and markdown", func(t *testing.T) {
		recorder := &labelDefinitionRecorder{}
		root := wrapLabelTestRoot(NewLabelCreateCommand(recorder))
		var out bytes.Buffer
		root.SetOut(&out)
		root.SetErr(&bytes.Buffer{})
		root.SetArgs([]string{"label", "create", "Needs Review", "--color", "a855f7", "--key", "review", "-R", "bob.test/other"})
		if err := root.Execute(); err != nil {
			t.Fatal(err)
		}
		if recorder.createInput.Name != "Needs Review" || recorder.createInput.Color != "a855f7" || recorder.createInput.Key != "review" || recorder.createInput.Target.Handle != "bob.test" {
			t.Fatalf("createInput=%+v", recorder.createInput)
		}
		if !strings.Contains(out.String(), "Created label Needs Review (needs-review)") {
			t.Fatalf("stdout=%q", out.String())
		}

		rootMD := wrapLabelTestRoot(NewLabelCreateCommand(&labelDefinitionRecorder{}))
		var mdOut bytes.Buffer
		rootMD.SetOut(&mdOut)
		rootMD.SetErr(&bytes.Buffer{})
		rootMD.SetArgs([]string{"label", "create", "Needs Review", "--markdown"})
		if err := rootMD.Execute(); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(mdOut.String(), "- **Key:** `needs-review`") {
			t.Fatalf("markdown=%q", mdOut.String())
		}
	})

	t.Run("edit validates flags and forwards values", func(t *testing.T) {
		for _, args := range [][]string{
			{"label", "edit", "bug"},
			{"label", "edit", "bug", "--color", "a855f7", "--clear-color"},
		} {
			recorder := &labelDefinitionRecorder{}
			root := wrapLabelTestRoot(NewLabelEditCommand(recorder))
			root.SetOut(&bytes.Buffer{})
			root.SetErr(&bytes.Buffer{})
			root.SetArgs(args)
			if err := root.Execute(); err == nil {
				t.Fatalf("accepted invalid args %v", args)
			}
			if recorder.calls != 0 {
				t.Fatalf("invalid edit args %v called service", args)
			}
		}

		recorder := &labelDefinitionRecorder{}
		root := wrapLabelTestRoot(NewLabelEditCommand(recorder))
		var out bytes.Buffer
		root.SetOut(&out)
		root.SetErr(&bytes.Buffer{})
		root.SetArgs([]string{"label", "edit", "needs-review", "--name", "review", "--clear-color", "--expected-cid", "cid1", "-R", "bob.test/other"})
		if err := root.Execute(); err != nil {
			t.Fatal(err)
		}
		if recorder.editInput.Selector != "needs-review" || recorder.editInput.Name == nil || *recorder.editInput.Name != "review" || !recorder.editInput.ClearColor || recorder.editInput.ExpectedCID != "cid1" {
			t.Fatalf("editInput=%+v", recorder.editInput)
		}
		if !strings.Contains(out.String(), "Updated label review (needs-review)") {
			t.Fatalf("stdout=%q", out.String())
		}
	})

	t.Run("delete alias rm and markdown", func(t *testing.T) {
		recorder := &labelDefinitionRecorder{}
		root := wrapLabelTestRoot(NewLabelDeleteCommand(recorder))
		var out bytes.Buffer
		root.SetOut(&out)
		root.SetErr(&bytes.Buffer{})
		root.SetArgs([]string{"label", "rm", "Needs Review", "--expected-cid", "cid1", "-R", "bob.test/other"})
		if err := root.Execute(); err != nil {
			t.Fatal(err)
		}
		if recorder.deleteInput.Selector != "Needs Review" || recorder.deleteInput.ExpectedCID != "cid1" || recorder.deleteInput.Target.Handle != "bob.test" {
			t.Fatalf("deleteInput=%+v", recorder.deleteInput)
		}
		if !strings.Contains(out.String(), "Deleted label Needs Review (needs-review)") {
			t.Fatalf("stdout=%q", out.String())
		}

		rootMD := wrapLabelTestRoot(NewLabelDeleteCommand(&labelDefinitionRecorder{}))
		var mdOut bytes.Buffer
		rootMD.SetOut(&mdOut)
		rootMD.SetErr(&bytes.Buffer{})
		rootMD.SetArgs([]string{"label", "delete", "Needs Review", "--markdown"})
		if err := rootMD.Execute(); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(mdOut.String(), "- **Deleted:** `needs-review`") {
			t.Fatalf("markdown=%q", mdOut.String())
		}
	})
}

func TestLabelHumanOutputsSanitizeControlCharacters(t *testing.T) {
	dirty := "\x1b[31mbad\x1b[0m\tlabel\nline"
	recorder := &labelDefinitionRecorder{
		listResult: &backend.LabelListResult{
			Items: []backend.LabelDefinition{{Key: "k\t1", Name: dirty, Color: "#f00\n", CreatedAt: "bad\tdate"}},
		},
		createResult: &backend.LabelMutationResult{Key: "k", Name: dirty, URI: "at://did:plc:repo/org.tangled.label.definition/k"},
		editResult:   &backend.LabelMutationResult{Key: "k", Name: dirty, URI: "at://did:plc:repo/org.tangled.label.definition/k"},
		deleteResult: &backend.LabelDeleteResult{Key: "k", Name: dirty, URI: "at://did:plc:repo/org.tangled.label.definition/k"},
	}

	for _, tc := range []struct {
		name string
		cmd  *cobra.Command
		args []string
	}{
		{"list", newLabelListCommand(recorder), []string{"label", "list"}},
		{"create", NewLabelCreateCommand(recorder), []string{"label", "create", "x"}},
		{"edit", NewLabelEditCommand(recorder), []string{"label", "edit", "k", "--name", "x"}},
		{"delete", NewLabelDeleteCommand(recorder), []string{"label", "delete", "k"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := wrapLabelTestRoot(tc.cmd)
			var out bytes.Buffer
			root.SetOut(&out)
			root.SetErr(&bytes.Buffer{})
			root.SetArgs(tc.args)
			if err := root.Execute(); err != nil {
				t.Fatal(err)
			}
			if strings.Contains(out.String(), "\x1b") {
				t.Fatalf("%s emitted raw ANSI escape: %q", tc.name, out.String())
			}
			if !strings.Contains(out.String(), "bad label line") {
				t.Fatalf("%s output %q missing sanitized name", tc.name, out.String())
			}
		})
	}
}

func TestListCommandsValidateColumnsBeforeFetch(t *testing.T) {
	for _, tc := range []struct {
		name string
		cmd  func() *cobra.Command
	}{
		{name: "issue list", cmd: func() *cobra.Command { return NewIssueListCommand(nil) }},
		{name: "pr list", cmd: func() *cobra.Command { return newPRListCommand(nil) }},
	} {
		t.Run(tc.name+"/unknown", func(t *testing.T) {
			command := tc.cmd()
			command.SetArgs([]string{"--columns", "rkey,nonexistent"})
			command.SetOut(io.Discard)
			command.SetErr(io.Discard)
			err := command.Execute()
			if err == nil || !strings.Contains(err.Error(), `unknown column "nonexistent"`) {
				t.Fatalf("Execute() error = %v", err)
			}
		})

		t.Run(tc.name+"/empty", func(t *testing.T) {
			command := tc.cmd()
			command.SetArgs([]string{"--columns", ""})
			command.SetOut(io.Discard)
			command.SetErr(io.Discard)
			err := command.Execute()
			if err == nil || !strings.Contains(err.Error(), "columns cannot be empty") {
				t.Fatalf("Execute() error = %v", err)
			}
		})
	}
}

func TestRenderTicketViewMarkdownIncludesRoundsChecksAndComments(t *testing.T) {
	view := &backend.ViewResult{
		Rkey:         "7",
		Title:        "Add search",
		State:        "open",
		Author:       backend.Author{Handle: "alice.test"},
		CreatedAt:    "2026-10-01T00:00:00Z",
		SourceBranch: "feat/search",
		TargetBranch: "master",
		RoundCount:   2,
		Head:         "abcdef1234567890",
		Body:         "PR body.",
		Rounds: []backend.PatchRound{
			{Rkey: "r1", Base: "1111111aaa", Head: "2222222bbb", SourceBranch: "feat/search", CreatedAt: "2026-10-01T00:00:00Z"},
			{Rkey: "r2", Base: "1111111aaa", Head: "abcdef1234", SourceBranch: "feat/search", CreatedAt: "2026-10-02T00:00:00Z"},
		},
		Pipelines: []backend.Pipeline{{
			ID:        "pipe1",
			Commit:    "abcdef1234",
			CreatedAt: "2026-10-02T00:01:00Z",
			Workflows: []backend.PipelineWorkflow{{Name: "test.yml", Status: "success"}},
		}},
		Comments: []backend.Comment{{
			Rkey:      "c2",
			Author:    backend.Author{Handle: "bob.test"},
			ReplyTo:   "at://did:plc:repo/org.tangled.feed.comment/c1",
			Commit:    &backend.CommentCommit{Repo: "did:plc:repo", OID: "abcdef1234567890abcdef1234567890abcdef12"},
			Body:      "Looks good!",
			CreatedAt: "2026-10-02T00:05:00Z",
		}},
	}

	var md bytes.Buffer
	if err := termui.RenderTicketViewMarkdown(&md, view); err != nil {
		t.Fatalf("renderTicketViewMarkdown() error = %v", err)
	}
	out := md.String()
	for _, want := range []string{"## Rounds", "`2222222`", "## Checks", "`pipe1`", "## Comments", "### bob.test", "> Replying to `c1`", "> Pinned to commit `abcdef1`", "Looks good!"} {
		if !strings.Contains(out, want) {
			t.Errorf("markdown missing %q:\n%s", want, out)
		}
	}

	var commentsBuf bytes.Buffer
	renderTicketComments(&commentsBuf, view.Comments)
	for _, want := range []string{"Comments (1):", "bob.test", "reply to c1", "pinned to abcdef1", "Looks good!"} {
		if !strings.Contains(commentsBuf.String(), want) {
			t.Errorf("comments output missing %q:\n%s", want, commentsBuf.String())
		}
	}
}

func TestRenderTicketCommentsStripsTerminalControlChars(t *testing.T) {
	var buf bytes.Buffer
	renderTicketComments(&buf, []backend.Comment{{
		Rkey:      "c1\x1b]0;title\x07",
		Author:    backend.Author{Handle: "evil\x1b[31m.test"},
		ReplyTo:   "at://did:plc:repo/org.tangled.feed.comment/p1\x1b[2J",
		Commit:    &backend.CommentCommit{OID: "abc\x1b[31mdef"},
		Body:      "hello \x1b[31mred\x1b[0m\n\tindented\x07",
		CreatedAt: "2026-10-02T00:05:00Z",
	}})
	out := buf.String()
	if strings.ContainsAny(out, "\x1b\x07") {
		t.Fatalf("rendered comments retained control chars: %q", out)
	}
	if !strings.Contains(out, "hello [31mred[0m\n\tindented") {
		t.Fatalf("unexpected sanitized body: %q", out)
	}
}

func TestIssueAndPRCommandsAcceptURLAndATURIWithoutRepoOrCWD(t *testing.T) {
	t.Run("issue edit resolves URL without CWD and rejects pull URL", func(t *testing.T) {
		recorder := &ticketRefEditRecorder{}
		cmd := NewIssueEditCommand(recorder)
		cmd.SetArgs([]string{"https://tangled.org/aly.gg/tg/issues/122", "--title", "Updated"})
		cmd.SetOut(io.Discard)
		cmd.SetErr(io.Discard)
		if err := cmd.Execute(); err != nil {
			t.Fatalf("Execute() error = %v", err)
		}
		if recorder.cwdCalls != 0 {
			t.Fatalf("TargetFromCWD called %d times, want 0", recorder.cwdCalls)
		}
		if recorder.input.Target != (backend.Target{Handle: "aly.gg", Repo: "tg"}) || recorder.input.Rkey != "122" {
			t.Fatalf("input = %+v", recorder.input)
		}

		bad := NewIssueEditCommand(recorder)
		bad.SetArgs([]string{"https://tangled.org/aly.gg/tg/pulls/123", "--title", "Updated"})
		bad.SetOut(io.Discard)
		bad.SetErr(io.Discard)
		if err := bad.Execute(); err == nil || !strings.Contains(err.Error(), "points to a pull request, not an issue") {
			t.Fatalf("pull URL on issue edit error = %v", err)
		}
	})

	t.Run("pr edit resolves AT URI without CWD and rejects conflicting --repo", func(t *testing.T) {
		recorder := &ticketRefEditRecorder{}
		cmd := NewPREditCommand(recorder)
		cmd.SetArgs([]string{"at://did:plc:repo/org.tangled.track.ticket/123", "--title", "Updated"})
		cmd.SetOut(io.Discard)
		cmd.SetErr(io.Discard)
		if err := cmd.Execute(); err != nil {
			t.Fatalf("Execute() error = %v", err)
		}
		if recorder.cwdCalls != 0 {
			t.Fatalf("TargetFromCWD called %d times, want 0", recorder.cwdCalls)
		}
		if recorder.input.Target != (backend.Target{RepoDID: "did:plc:repo"}) || recorder.input.Rkey != "123" {
			t.Fatalf("input = %+v", recorder.input)
		}

		conflict := NewPREditCommand(recorder)
		conflict.SetArgs([]string{"https://tangled.org/aly.gg/tg/pulls/123/latest", "--repo", "other.test/repo", "--title", "Updated"})
		conflict.SetOut(io.Discard)
		conflict.SetErr(io.Discard)
		if err := conflict.Execute(); err == nil || !strings.Contains(err.Error(), "conflicts with pull request repository") {
			t.Fatalf("conflicting --repo error = %v", err)
		}
	})

	t.Run("issue and pr comment resolve URL and fail before opening editor on conflict", func(t *testing.T) {
		t.Setenv("EDITOR", filepath.Join(t.TempDir(), "missing-editor"))
		svc := &ticketRefCommentRecorder{}
		issueCmd := NewIssueCommentCommand(svc)
		issueCmd.SetArgs([]string{"https://tangled.org/@aly.gg/tg/issues/122#comment-abc", "--body", "Hello"})
		issueCmd.SetOut(io.Discard)
		issueCmd.SetErr(io.Discard)
		if err := issueCmd.Execute(); err != nil {
			t.Fatalf("issue comment Execute() error = %v", err)
		}
		if svc.target != (backend.Target{Handle: "aly.gg", Repo: "tg"}) || svc.rkey != "122" {
			t.Fatalf("got (%+v, %q)", svc.target, svc.rkey)
		}

		prCmd := NewPRCommentCommand(svc)
		prCmd.SetArgs([]string{"https://tangled.org/aly.gg/tg/pulls/123/latest", "--body", "LGTM"})
		prCmd.SetOut(io.Discard)
		prCmd.SetErr(io.Discard)
		if err := prCmd.Execute(); err != nil {
			t.Fatalf("pr comment Execute() error = %v", err)
		}
		if svc.target != (backend.Target{Handle: "aly.gg", Repo: "tg"}) || svc.rkey != "123" {
			t.Fatalf("got (%+v, %q)", svc.target, svc.rkey)
		}

		conflictCmd := NewPRCommentCommand(svc)
		conflictCmd.SetArgs([]string{"https://tangled.org/aly.gg/tg/pulls/123", "--repo", "other.test/repo"})
		conflictCmd.SetOut(io.Discard)
		conflictCmd.SetErr(io.Discard)
		if err := conflictCmd.Execute(); err == nil || !strings.Contains(err.Error(), "conflicts with pull request repository") {
			t.Fatalf("conflicting comment error = %v", err)
		}
	})

	t.Run("pr watch resolves web URL and AT URI without CWD", func(t *testing.T) {
		svc := &watchCommandService{}
		cmd := NewPRWatchCommand(svc)
		cmd.SilenceUsage = true
		cmd.SilenceErrors = true
		cmd.Flags().Bool("json", false, "")
		cmd.SetArgs([]string{"https://tangled.org/aly.gg/tg/pulls/123/latest", "--json", "--batch"})
		var out bytes.Buffer
		cmd.SetOut(&out)
		if err := cmd.Execute(); err != nil {
			t.Fatalf("Execute() error = %v", err)
		}
		if len(svc.inputs) != 1 || svc.inputs[0].Target != (backend.Target{Handle: "aly.gg", Repo: "tg"}) || svc.inputs[0].Rkey != "123" {
			t.Fatalf("inputs = %+v", svc.inputs)
		}

		svc2 := &watchCommandService{}
		cmd2 := NewPRWatchCommand(svc2)
		cmd2.SilenceUsage = true
		cmd2.SilenceErrors = true
		cmd2.Flags().Bool("json", false, "")
		cmd2.SetArgs([]string{"at://did:plc:repo/org.tangled.track.ticket/99", "--json", "--batch"})
		cmd2.SetOut(io.Discard)
		if err := cmd2.Execute(); err != nil {
			t.Fatalf("Execute(AT URI) error = %v", err)
		}
		if len(svc2.inputs) != 1 || svc2.inputs[0].Target != (backend.Target{RepoDID: "did:plc:repo"}) || svc2.inputs[0].Rkey != "99" {
			t.Fatalf("inputs = %+v", svc2.inputs)
		}
	})

	t.Run("issue and pr view --web pass resolved target and rkey from URL and AT URI", func(t *testing.T) {
		issueSvc := &fakeWebService{issueURL: "https://tangled.org/alice.test/demo/issues/109"}
		var opened string
		stubBrowserOpener(t, func(_ context.Context, rawURL string) error {
			opened = rawURL
			return nil
		})
		issueRoot := wrapCommandWithOutputFlags(newIssueViewCommand(issueSvc))
		issueRoot.SetOut(io.Discard)
		issueRoot.SetErr(io.Discard)
		issueRoot.SetArgs([]string{"view", "--web", "https://tangled.org/alice.test/demo/issues/109"})
		if err := issueRoot.Execute(); err != nil {
			t.Fatalf("issue view --web error = %v", err)
		}
		if issueSvc.gotTarget != (backend.Target{Handle: "alice.test", Repo: "demo"}) || issueSvc.gotID != "109" || opened != issueSvc.issueURL {
			t.Fatalf("issue view --web got target=%+v id=%q opened=%q", issueSvc.gotTarget, issueSvc.gotID, opened)
		}
		if issueSvc.viewCalled {
			t.Fatal("ViewIssue called when --web was set")
		}

		prSvc := &fakeWebService{pullURL: "https://tangled.org/alice.test/demo/pulls/123"}
		opened = ""
		prRoot := wrapCommandWithOutputFlags(newPRViewCommand(prSvc))
		prRoot.SetOut(io.Discard)
		prRoot.SetErr(io.Discard)
		prRoot.SetArgs([]string{"view", "--web", "at://did:plc:repo/org.tangled.track.ticket/123"})
		if err := prRoot.Execute(); err != nil {
			t.Fatalf("pr view --web error = %v", err)
		}
		if prSvc.gotTarget != (backend.Target{RepoDID: "did:plc:repo"}) || prSvc.gotID != "123" || opened != prSvc.pullURL {
			t.Fatalf("pr view --web got target=%+v id=%q opened=%q", prSvc.gotTarget, prSvc.gotID, opened)
		}
		if prSvc.viewCalled {
			t.Fatal("ViewPull called when --web was set")
		}
	})

	t.Run("all issue, PR, and stream commands reject mismatched URL kind and conflicting --repo before network", func(t *testing.T) {
		svc := &app.Service{}
		cases := []struct {
			name    string
			cmd     func() *cobra.Command
			args    []string
			wantErr string
		}{
			{
				name:    "issue view rejects pull URL",
				cmd:     func() *cobra.Command { return newIssueViewCommand(svc) },
				args:    []string{"https://tangled.org/aly.gg/tg/pulls/123"},
				wantErr: "points to a pull request, not an issue",
			},
			{
				name:    "issue close rejects conflicting --repo",
				cmd:     func() *cobra.Command { return newIssueCloseCommand(svc) },
				args:    []string{"https://tangled.org/aly.gg/tg/issues/122", "--repo", "aly.gg/other"},
				wantErr: "conflicts with issue repository",
			},
			{
				name:    "issue complete rejects bad AT URI collection",
				cmd:     func() *cobra.Command { return newIssueCompleteCommand(svc) },
				args:    []string{"at://did:plc:repo/org.tangled.feed.comment/1"},
				wantErr: "expected org.tangled.track.ticket",
			},
			{
				name:    "issue reopen rejects pull URL",
				cmd:     func() *cobra.Command { return newIssueReopenCommand(svc) },
				args:    []string{"https://tangled.org/did:plc:repo/pulls/123"},
				wantErr: "points to a pull request, not an issue",
			},
			{
				name:    "issue delete rejects pull URL",
				cmd:     func() *cobra.Command { return NewIssueDeleteCommand(svc) },
				args:    []string{"https://tangled.org/aly.gg/tg/pulls/123", "--yes"},
				wantErr: "points to a pull request, not an issue",
			},
			{
				name:    "issue delete rejects conflicting --repo",
				cmd:     func() *cobra.Command { return NewIssueDeleteCommand(svc) },
				args:    []string{"https://tangled.org/aly.gg/tg/issues/122", "--repo", "aly.gg/other", "--yes"},
				wantErr: "conflicts with issue repository",
			},
			{
				name:    "pr view rejects issue URL",
				cmd:     func() *cobra.Command { return newPRViewCommand(svc) },
				args:    []string{"https://tangled.org/aly.gg/tg/issues/122"},
				wantErr: "points to an issue, not a pull request",
			},
			{
				name:    "pr checks rejects conflicting --repo DID",
				cmd:     func() *cobra.Command { return newPRChecksCommand(svc) },
				args:    []string{"at://did:plc:repo/org.tangled.track.ticket/123", "--repo", "did:plc:other"},
				wantErr: "conflicts with pull request repository",
			},
			{
				name:    "pr diff rejects issue URL",
				cmd:     func() *cobra.Command { return newPRDiffCommand(svc) },
				args:    []string{"https://tangled.org/aly.gg/tg/issues/122"},
				wantErr: "points to an issue, not a pull request",
			},
			{
				name:    "pr checkout rejects conflicting --repo",
				cmd:     func() *cobra.Command { return newPRCheckoutCommand(svc) },
				args:    []string{"https://tangled.org/aly.gg/tg/pulls/123", "--repo", "aly.gg/other"},
				wantErr: "conflicts with pull request repository",
			},
			{
				name:    "pr close rejects issue URL",
				cmd:     func() *cobra.Command { return newPRCloseCommand(svc) },
				args:    []string{"https://tangled.org/aly.gg/tg/issues/122"},
				wantErr: "points to an issue, not a pull request",
			},
			{
				name:    "pr reopen rejects conflicting --repo",
				cmd:     func() *cobra.Command { return newPRReopenCommand(svc) },
				args:    []string{"https://tangled.org/aly.gg/tg/pulls/123", "--repo", "aly.gg/other"},
				wantErr: "conflicts with pull request repository",
			},
			{
				name:    "pr update rejects issue URL",
				cmd:     func() *cobra.Command { return NewPRUpdateCommand(svc) },
				args:    []string{"https://tangled.org/aly.gg/tg/issues/122"},
				wantErr: "points to an issue, not a pull request",
			},
			{
				name:    "pr merge rejects conflicting --repo",
				cmd:     func() *cobra.Command { return newPRMergeCommand(svc) },
				args:    []string{"at://did:plc:repo/org.tangled.track.ticket/123", "--repo", "did:plc:other"},
				wantErr: "conflicts with pull request repository",
			},
			{
				name:    "pr mark-merged rejects issue URL",
				cmd:     func() *cobra.Command { return newPRMarkMergedCommand(svc) },
				args:    []string{"https://tangled.org/aly.gg/tg/issues/122"},
				wantErr: "points to an issue, not a pull request",
			},
			{
				name:    "pr delete rejects issue URL",
				cmd:     func() *cobra.Command { return NewPRDeleteCommand(svc) },
				args:    []string{"https://tangled.org/aly.gg/tg/issues/122", "--yes"},
				wantErr: "points to an issue, not a pull request",
			},
			{
				name:    "pr delete rejects conflicting --repo",
				cmd:     func() *cobra.Command { return NewPRDeleteCommand(svc) },
				args:    []string{"https://tangled.org/aly.gg/tg/pulls/123", "--repo", "aly.gg/other", "--yes"},
				wantErr: "conflicts with pull request repository",
			},
			{
				name:    "stream --issue rejects pull URL",
				cmd:     func() *cobra.Command { return NewStreamCommand(svc) },
				args:    []string{"--issue", "https://tangled.org/aly.gg/tg/pulls/123"},
				wantErr: "points to a pull request, not an issue",
			},
			{
				name:    "stream --pr rejects issue URL",
				cmd:     func() *cobra.Command { return NewStreamCommand(svc) },
				args:    []string{"--pr", "https://tangled.org/aly.gg/tg/issues/122"},
				wantErr: "points to an issue, not a pull request",
			},
			{
				name:    "stream --pr rejects conflicting --repo",
				cmd:     func() *cobra.Command { return NewStreamCommand(svc) },
				args:    []string{"--pr", "https://tangled.org/aly.gg/tg/pulls/123", "--repo", "aly.gg/other"},
				wantErr: "conflicts with pull request repository",
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				cmd := tc.cmd()
				cmd.SilenceUsage = true
				cmd.SilenceErrors = true
				cmd.SetArgs(tc.args)
				cmd.SetOut(io.Discard)
				cmd.SetErr(io.Discard)
				err := cmd.Execute()
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("Execute() error = %v, want containing %q", err, tc.wantErr)
				}
			})
		}
	})
}

type ticketRefEditRecorder struct {
	cwdCalls int
	input    app.EditTicketInput
}

func (r *ticketRefEditRecorder) TargetFromCWD(context.Context) (backend.Target, error) {
	r.cwdCalls++
	return backend.Target{}, errors.New("unexpected CWD detection")
}

func (*ticketRefEditRecorder) ViewIssue(context.Context, backend.Target, string, ...app.ViewOptions) (*backend.ViewResult, error) {
	return &backend.ViewResult{}, nil
}

func (*ticketRefEditRecorder) ViewPull(context.Context, backend.Target, string, ...app.ViewOptions) (*backend.ViewResult, error) {
	return &backend.ViewResult{}, nil
}

func (r *ticketRefEditRecorder) EditIssue(_ context.Context, input app.EditTicketInput) (*backend.UpdatedRecordResult, error) {
	r.input = input
	return &backend.UpdatedRecordResult{Rkey: input.Rkey}, nil
}

func (r *ticketRefEditRecorder) EditPull(_ context.Context, input app.EditTicketInput) (*backend.UpdatedRecordResult, error) {
	r.input = input
	return &backend.UpdatedRecordResult{Rkey: input.Rkey}, nil
}

type ticketRefCommentRecorder struct {
	target backend.Target
	rkey   string
	body   string
}

func (*ticketRefCommentRecorder) TargetFromCWD(context.Context) (backend.Target, error) {
	return backend.Target{}, errors.New("unexpected CWD detection")
}

func (r *ticketRefCommentRecorder) CommentIssue(_ context.Context, target backend.Target, rkey, body string, _ ...app.CommentOptions) (*backend.CreatedRecordResult, error) {
	r.target, r.rkey, r.body = target, rkey, body
	return &backend.CreatedRecordResult{URI: "at://did:plc:repo/org.tangled.feed.comment/1"}, nil
}

func (r *ticketRefCommentRecorder) CommentPull(_ context.Context, target backend.Target, rkey, body string, _ ...app.CommentOptions) (*backend.CreatedRecordResult, error) {
	r.target, r.rkey, r.body = target, rkey, body
	return &backend.CreatedRecordResult{URI: "at://did:plc:repo/org.tangled.feed.comment/1"}, nil
}
