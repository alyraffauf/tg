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

type labelDefinitionRecorder struct {
	cwdTarget    app.Target
	listTarget   app.Target
	listOpts     app.LabelListOptions
	listResult   *app.LabelListResult
	createInput  app.CreateLabelInput
	createResult *app.LabelMutationResult
	editInput    app.EditLabelInput
	editResult   *app.LabelMutationResult
	deleteInput  app.DeleteLabelInput
	deleteResult *app.LabelDeleteResult
	calls        int
}

func (r *labelDefinitionRecorder) TargetFromCWD(context.Context) (app.Target, error) {
	if r.cwdTarget.Handle != "" || r.cwdTarget.RepoDID != "" {
		return r.cwdTarget, nil
	}
	return app.Target{Handle: "alice.test", Repo: "project"}, nil
}

func (r *labelDefinitionRecorder) ListLabels(_ context.Context, target app.Target, opts app.LabelListOptions) (*app.LabelListResult, error) {
	r.calls++
	r.listTarget = target
	r.listOpts = opts
	if r.listResult != nil {
		return r.listResult, nil
	}
	return &app.LabelListResult{Items: []app.LabelDefinition{}}, nil
}

func (r *labelDefinitionRecorder) CreateLabel(_ context.Context, input app.CreateLabelInput) (*app.LabelMutationResult, error) {
	r.calls++
	r.createInput = input
	if r.createResult != nil {
		return r.createResult, nil
	}
	return &app.LabelMutationResult{
		Key:   "needs-review",
		Name:  input.Name,
		Color: "#A855F7",
		URI:   "at://did:plc:repo/org.tangled.label.definition/needs-review",
		CID:   "bafytest",
	}, nil
}

func (r *labelDefinitionRecorder) EditLabel(_ context.Context, input app.EditLabelInput) (*app.LabelMutationResult, error) {
	r.calls++
	r.editInput = input
	if r.editResult != nil {
		return r.editResult, nil
	}
	return &app.LabelMutationResult{
		Key:   "needs-review",
		Name:  "review",
		Color: "#22C55E",
		URI:   "at://did:plc:repo/org.tangled.label.definition/needs-review",
		CID:   "bafytest2",
	}, nil
}

func (r *labelDefinitionRecorder) DeleteLabel(_ context.Context, input app.DeleteLabelInput) (*app.LabelDeleteResult, error) {
	r.calls++
	r.deleteInput = input
	if r.deleteResult != nil {
		return r.deleteResult, nil
	}
	return &app.LabelDeleteResult{
		Key:  "needs-review",
		Name: "Needs Review",
		URI:  "at://did:plc:repo/org.tangled.label.definition/needs-review",
	}, nil
}

func wrapLabelTestRoot(sub *cobra.Command) *cobra.Command {
	root := &cobra.Command{Use: "tg"}
	root.PersistentFlags().Bool("json", false, "")
	root.PersistentFlags().Bool("markdown", false, "")
	label := newLabelCommand(nil)
	label.AddCommand(sub)
	root.AddCommand(label)
	return root
}

func TestLabelListCommandFormatsAndTargets(t *testing.T) {
	total := int64(2)
	sample := &app.LabelListResult{
		Items: []app.LabelDefinition{
			{Key: "needs-review", Name: "Needs Review", Color: "#A855F7", URI: "at://did:plc:repo/org.tangled.label.definition/needs-review", CreatedAt: "2026-10-01T00:00:00Z"},
		},
		Total:    &total,
		Warnings: []app.RecordWarning{{URI: "at://did:plc:repo/org.tangled.label.definition/bad", Error: "invalid"}},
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
		var decoded app.LabelListResult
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
		root := wrapLabelTestRoot(newLabelCreateCommand(recorder))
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

		rootMD := wrapLabelTestRoot(newLabelCreateCommand(&labelDefinitionRecorder{}))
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
			root := wrapLabelTestRoot(newLabelEditCommand(recorder))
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
		root := wrapLabelTestRoot(newLabelEditCommand(recorder))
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
		root := wrapLabelTestRoot(newLabelDeleteCommand(recorder))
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

		rootMD := wrapLabelTestRoot(newLabelDeleteCommand(&labelDefinitionRecorder{}))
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

func TestRootRegistersLabelSubcommands(t *testing.T) {
	root := NewRoot(&app.Service{})
	for _, path := range [][]string{
		{"label"},
		{"label", "list"},
		{"label", "create"},
		{"label", "edit"},
		{"label", "delete"},
	} {
		cmd, _, err := root.Find(path)
		if err != nil || cmd == nil {
			t.Fatalf("find %v: cmd=%v err=%v", path, cmd, err)
		}
	}
}

func TestLabelBadgeSanitizationAndAlphaHexColor(t *testing.T) {
	if got := labelDisplayName(app.Label{Name: "\x1b[31mbug\x1b[0m\nnext"}); got != "bug next" {
		t.Fatalf("labelDisplayName sanitized = %q, want %q", got, "bug next")
	}
	for _, valid := range []string{"#f00", "#f008", "#a855f7", "#a855f7cc"} {
		if _, ok := parseHexColor(valid); !ok {
			t.Fatalf("parseHexColor(%q) = false, want true", valid)
		}
	}
	for _, invalid := range []string{"#f00g", "#a855f7zz", "#12345"} {
		if _, ok := parseHexColor(invalid); ok {
			t.Fatalf("parseHexColor(%q) = true, want false", invalid)
		}
	}
}

func TestLabelHumanOutputsSanitizeControlCharacters(t *testing.T) {
	dirty := "\x1b[31mbad\x1b[0m\tlabel\nline"
	recorder := &labelDefinitionRecorder{
		listResult: &app.LabelListResult{
			Items: []app.LabelDefinition{{Key: "k\t1", Name: dirty, Color: "#f00\n", CreatedAt: "bad\tdate"}},
		},
		createResult: &app.LabelMutationResult{Key: "k", Name: dirty, URI: "at://did:plc:repo/org.tangled.label.definition/k"},
		editResult:   &app.LabelMutationResult{Key: "k", Name: dirty, URI: "at://did:plc:repo/org.tangled.label.definition/k"},
		deleteResult: &app.LabelDeleteResult{Key: "k", Name: dirty, URI: "at://did:plc:repo/org.tangled.label.definition/k"},
	}

	for _, tc := range []struct {
		name string
		cmd  *cobra.Command
		args []string
	}{
		{"list", newLabelListCommand(recorder), []string{"label", "list"}},
		{"create", newLabelCreateCommand(recorder), []string{"label", "create", "x"}},
		{"edit", newLabelEditCommand(recorder), []string{"label", "edit", "k", "--name", "x"}},
		{"delete", newLabelDeleteCommand(recorder), []string{"label", "delete", "k"}},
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
