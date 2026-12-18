package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/charmbracelet/colorprofile"
	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/cmd/internal/app"
	"github.com/alyraffauf/tg/cmd/internal/backend"
	"github.com/alyraffauf/tg/cmd/internal/commands"
	"github.com/alyraffauf/tg/cmd/internal/termui"
)

func newTestOutputCommand(t *testing.T, cfg termui.TemplateConfig, args ...string) (*cobra.Command, *bytes.Buffer) {
	t.Helper()
	cmd := &cobra.Command{Use: "test"}
	cmd.Flags().Bool("json", false, "")
	cmd.Flags().Bool("markdown", false, "")
	cmd.Flags().StringP("template", "T", "", "")
	if err := cmd.ParseFlags(args); err != nil {
		t.Fatalf("ParseFlags(%v): %v", args, err)
	}
	var stdout, stderr bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)
	cmd.SetContext(termui.WithTemplateRuntime(context.Background(), termui.TemplateRuntime{Config: cfg}))
	return cmd, &stdout
}

func TestTemplateFlagConflictsWithJSONAndMarkdown(t *testing.T) {
	for _, args := range [][]string{
		{"--json", "-T", "title", "config", "templates"},
		{"--markdown", "--template", "compact", "config", "templates"},
		{"--json", "--markdown", "config", "templates"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			var stderr bytes.Buffer
			err := ExecuteWith(args, nil, &bytes.Buffer{}, &stderr)
			if err == nil {
				t.Fatalf("ExecuteWith(%v) succeeded, expected conflict error", args)
			}
			if !errors.Is(err, termui.ErrConflictingTemplateFormat) && !errors.Is(err, termui.ErrConflictingOutputFormats) {
				t.Fatalf("ExecuteWith(%v) error = %v", args, err)
			}
		})
	}
}

func TestJSONAndMarkdownFlagsOverrideConfiguredTemplate(t *testing.T) {
	cfgDir := t.TempDir()
	cfgPath := filepath.Join(cfgDir, "config.toml")
	configTOML := `
[ui]
template = "compact"

[templates.compact]
ticket_list = 'id ++ ": " ++ title'
`
	if err := os.WriteFile(cfgPath, []byte(configTOML), 0o600); err != nil {
		t.Fatal(err)
	}

	// --json must override ui.template = "compact" without error (critical for MCP and scripts).
	var jsonOut, jsonErr bytes.Buffer
	if err := ExecuteWith([]string{"--config", cfgPath, "--json", "config", "templates"}, nil, &jsonOut, &jsonErr); err != nil {
		t.Fatalf("--json with ui.template failed: %v (stderr=%q)", err, jsonErr.String())
	}
	var parsed backend.TemplateDocsResult
	if err := json.Unmarshal(jsonOut.Bytes(), &parsed); err != nil {
		t.Fatalf("invalid JSON output: %v\n%s", err, jsonOut.String())
	}
	if parsed.ActiveTemplate != "compact" {
		t.Fatalf("activeTemplate = %q, want compact", parsed.ActiveTemplate)
	}

	// --markdown must also override ui.template cleanly.
	var mdOut, mdErr bytes.Buffer
	if err := ExecuteWith([]string{"--config", cfgPath, "--markdown", "config", "templates"}, nil, &mdOut, &mdErr); err != nil {
		t.Fatalf("--markdown with ui.template failed: %v (stderr=%q)", err, mdErr.String())
	}
	if !strings.Contains(mdOut.String(), "# Output Templates") {
		t.Fatalf("expected Markdown heading, got:\n%s", mdOut.String())
	}
}

func TestTemplateFlagSupportsBuiltInJSONAndMarkdown(t *testing.T) {
	item := &backend.ItemListResult{
		Items: []backend.Item{{
			Rkey:      "42",
			Title:     "Fix parser",
			State:     "open",
			Author:    backend.Author{Handle: "aly.codes", DID: "did:plc:aly"},
			CreatedAt: "2026-11-01T10:00:00Z",
			Labels:    []backend.Label{{Name: "bug", Color: "#ef4444"}},
		}},
	}

	// -T json produces canonical JSON identical to --json.
	cmdJSON, outJSON := newTestOutputCommand(t, termui.TemplateConfig{Default: "default"}, "-T", "json")
	if err := termui.OutputWithMarkdown(cmdJSON, item, nil, func(*backend.ItemListResult) { t.Fatal("human called") }); err != nil {
		t.Fatalf("-T json error = %v", err)
	}
	var decoded backend.ItemListResult
	if err := json.Unmarshal(outJSON.Bytes(), &decoded); err != nil || len(decoded.Items) != 1 || decoded.Items[0].Rkey != "42" {
		t.Fatalf("-T json decoded = (%+v, %v)", decoded, err)
	}

	// -T markdown invokes the built-in Markdown renderer when [templates.markdown] is uncustomized.
	cmdMD, outMD := newTestOutputCommand(t, termui.TemplateConfig{Default: "default"}, "-T", "markdown")
	if err := termui.OutputWithMarkdown(cmdMD, item, func(w io.Writer, res *backend.ItemListResult) error {
		return termui.RenderItemListMarkdown(w, res.Items, nil, "No issues found.")
	}, func(*backend.ItemListResult) { t.Fatal("human called") }); err != nil {
		t.Fatalf("-T markdown error = %v", err)
	}
	if !strings.Contains(outMD.String(), "| `42` |") || !strings.Contains(outMD.String(), "Fix parser") {
		t.Fatalf("-T markdown output = %q", outMD.String())
	}
}

func TestInlineExpressionNamedTemplateAndAliasesOnTickets(t *testing.T) {
	cfgDir := t.TempDir()
	cfgPath := filepath.Join(cfgDir, "config.toml")
	configTOML := `
[template-aliases]
short_author = 'author.handle().replace(".codes", "")'
'badge(s)' = '"[" ++ s ++ "]"'

[templates.compact]
color = false
id = '"#" ++ self'
ticket_list_header = '"Count: " ++ count ++ "\n"'
ticket_list = 'id ++ " " ++ badge(state) ++ " " ++ title ++ " by " ++ short_author'
`
	if err := os.WriteFile(cfgPath, []byte(configTOML), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := termui.LoadTemplateConfig(cfgPath)
	if err != nil {
		t.Fatalf("loadTemplateConfig() error = %v", err)
	}

	list := &backend.ItemListResult{
		Items: []backend.Item{
			{
				Rkey:      "42",
				Title:     "Add templates",
				State:     "open",
				Author:    backend.Author{Handle: "aly.codes", DID: "did:plc:aly"},
				CreatedAt: "2026-11-01T10:00:00Z",
				Labels:    []backend.Label{{Name: "feature", Color: "#8b5cf6"}},
			},
			{
				Rkey:      "43",
				Title:     "Fix bug",
				State:     "closed",
				Author:    backend.Author{Handle: "bob.test", DID: "did:plc:bob"},
				CreatedAt: "2026-11-02T10:00:00Z",
				Labels:    []backend.Label{},
			},
		},
	}

	// Named template uses header + item + display templates + aliases.
	cmdNamed, outNamed := newTestOutputCommand(t, cfg, "-T", "compact")
	termui.SetTemplateMeta(cmdNamed, termui.TemplateMeta{Repo: "aly.codes/tg"})
	if err := termui.OutputWithMarkdown(cmdNamed, list, nil, func(*backend.ItemListResult) { t.Fatal("human called") }); err != nil {
		t.Fatalf("named template error = %v", err)
	}
	wantNamed := "Count: 2\n#42 [open] Add templates by aly\n#43 [closed] Fix bug by bob.test\n"
	if outNamed.String() != wantNamed {
		t.Fatalf("named output =\n%q\nwant:\n%q", outNamed.String(), wantNamed)
	}

	// Inline expression skips header and evaluates per-item expression with aliases.
	cmdInline, outInline := newTestOutputCommand(t, cfg, "-T", `id ++ "\t" ++ badge(state) ++ "\t" ++ url`)
	termui.SetTemplateMeta(cmdInline, termui.TemplateMeta{Repo: "aly.codes/tg"})
	if err := termui.OutputWithMarkdown(cmdInline, list, nil, func(*backend.ItemListResult) { t.Fatal("human called") }); err != nil {
		t.Fatalf("inline template error = %v", err)
	}
	wantInline := "42\t[open]\thttps://tangled.org/aly.codes/tg/issues/42\n43\t[closed]\thttps://tangled.org/aly.codes/tg/issues/43\n"
	if outInline.String() != wantInline {
		t.Fatalf("inline output =\n%q\nwant:\n%q", outInline.String(), wantInline)
	}
}

func TestCustomMarkdownTemplateOverrideAndCanonicalMarkdownFlag(t *testing.T) {
	cfgDir := t.TempDir()
	cfgPath := filepath.Join(cfgDir, "config.toml")
	configTOML := `
[templates.markdown]
ticket_list = '"- #" ++ id.key() ++ " " ++ title'
`
	if err := os.WriteFile(cfgPath, []byte(configTOML), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := termui.LoadTemplateConfig(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	list := &backend.ItemListResult{
		Items: []backend.Item{{Rkey: "7", Title: "Hello", State: "open", Author: backend.Author{Handle: "a"}, Labels: []backend.Label{}}},
	}

	// -T markdown picks up user's [templates.markdown] override.
	cmdT, outT := newTestOutputCommand(t, cfg, "-T", "markdown")
	if err := termui.Output(cmdT, list, func(*backend.ItemListResult) { t.Fatal("human called") }); err != nil {
		t.Fatal(err)
	}
	if outT.String() != "- #7 Hello\n" {
		t.Fatalf("-T markdown custom = %q", outT.String())
	}

	// --markdown preserves canonical Markdown even when [templates.markdown] is customized.
	cmdFlag, outFlag := newTestOutputCommand(t, cfg, "--markdown")
	if err := termui.OutputWithMarkdown(cmdFlag, list, func(w io.Writer, res *backend.ItemListResult) error {
		return termui.RenderItemListMarkdown(w, res.Items, nil, "No issues found.")
	}, func(*backend.ItemListResult) { t.Fatal("human called") }); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(outFlag.String(), "| `7` |") {
		t.Fatalf("--markdown output = %q", outFlag.String())
	}
}

func TestDynamicInlineTemplateOnNonSlottedCommand(t *testing.T) {
	profile := &backend.ActorProfileResult{
		DID:        "did:plc:aly",
		Handle:     "aly.codes",
		HasProfile: true,
		Location:   "Boston",
	}
	cmd, out := newTestOutputCommand(t, termui.TemplateConfig{Default: "default"}, "-T", `handle ++ " (" ++ location ++ ") " ++ did`)
	if err := termui.Output(cmd, profile, func(*backend.ActorProfileResult) { t.Fatal("human called") }); err != nil {
		t.Fatalf("dynamic inline error = %v", err)
	}
	if want := "aly.codes (Boston) did:plc:aly\n"; out.String() != want {
		t.Fatalf("dynamic output = %q, want %q", out.String(), want)
	}
}

func TestConfigTemplatesDiscoveryCommand(t *testing.T) {
	cfgDir := t.TempDir()
	cfgPath := filepath.Join(cfgDir, "config.toml")
	configTOML := `
[ui]
template = "compact"

[template-aliases]
my_id = '"#" ++ id.key()'

[templates.compact]
ticket_list = 'my_id ++ " " ++ title'
`
	if err := os.WriteFile(cfgPath, []byte(configTOML), 0o600); err != nil {
		t.Fatal(err)
	}

	var humanOut, stderr bytes.Buffer
	if err := ExecuteWith([]string{"--config", cfgPath, "config", "templates"}, nil, &humanOut, &stderr); err != nil {
		t.Fatalf("config templates error = %v (stderr=%q)", err, stderr.String())
	}
	for _, want := range []string{
		"Active template (ui.template): compact",
		"compact",
		"ticket_list (Ticket)",
		"my_id",
		"dim(content)",
		"Ticket: an issue or a pull request",
		"truncate_end(width, content, [ellipsis])",
		"contains(needle)",
		"shortest([min_len])",
	} {
		if !strings.Contains(humanOut.String(), want) {
			t.Errorf("config templates human output missing %q:\n%s", want, humanOut.String())
		}
	}

	// Shell completion for --template includes built-ins and configured named templates.
	var compOut bytes.Buffer
	if err := ExecuteWith([]string{"--config", cfgPath, "__complete", "issue", "list", "--template", ""}, nil, &compOut, &bytes.Buffer{}); err != nil {
		t.Fatalf("template completion error = %v", err)
	}
	for _, want := range []string{"default", "json", "markdown", "compact"} {
		if !strings.Contains(compOut.String(), want) {
			t.Errorf("completion missing %q:\n%s", want, compOut.String())
		}
	}
}

func TestTemplateUsesFieldDetectsLazyFetches(t *testing.T) {
	cmd, _ := newTestOutputCommand(t, termui.TemplateConfig{Default: "default"}, "-T", `comments.len()`)
	if !termui.TemplateUsesField(cmd, termui.SlotTicketView, "Ticket", "comments") {
		t.Fatal("expected comments to be detected as used")
	}
	if termui.TemplateUsesField(cmd, termui.SlotTicketView, "Ticket", "pipelines") {
		t.Fatal("pipelines should not be marked used")
	}

	cmdDefault, _ := newTestOutputCommand(t, termui.TemplateConfig{Default: "default"})
	if termui.TemplateUsesField(cmdDefault, termui.SlotTicketView, "Ticket", "comments") {
		t.Fatal("default uncustomized template should not force comment fetch")
	}
}

func TestPipelineTemplateUniqueCommitPrefixes(t *testing.T) {
	pipelines := []backend.Pipeline{
		{
			ID:        "pipe-1",
			Commit:    "abcdef1111111111",
			CreatedAt: "2026-11-01T10:00:00Z",
			Trigger:   map[string]any{"$type": "org.tangled.event.push", "ref": "master"},
			Workflows: []backend.PipelineWorkflow{{Name: "test.yml", Status: "success"}},
		},
		{
			ID:        "pipe-2",
			Commit:    "abc9992222222222",
			CreatedAt: "2026-11-01T11:00:00Z",
			Trigger:   map[string]any{"$type": "org.tangled.event.push", "ref": "dev"},
			Workflows: []backend.PipelineWorkflow{{Name: "test.yml", Status: "failed"}},
		},
	}
	cmd, out := newTestOutputCommand(t, termui.TemplateConfig{Default: "default"}, "-T", `id ++ " " ++ commit.shortest().prefix() ++ " " ++ status.name() ++ " " ++ passed ++ "/" ++ total`)
	if err := termui.Output(cmd, pipelines, func([]backend.Pipeline) { t.Fatal("human called") }); err != nil {
		t.Fatalf("pipeline template error = %v", err)
	}
	want := "pipe-1 abcd success 1/1\npipe-2 abc9 failed 0/1\n"
	if out.String() != want {
		t.Fatalf("pipeline output =\n%q\nwant:\n%q", out.String(), want)
	}
}

func TestInvalidTemplateConfigDoesNotBlockJSONOrMarkdown(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(cfgPath, []byte("[colors]\nid = 'not-a-color'\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	var jsonOut, jsonErr bytes.Buffer
	if err := ExecuteWith([]string{"--config", cfgPath, "--json", "config", "templates"}, nil, &jsonOut, &jsonErr); err != nil {
		t.Fatalf("--json blocked by bad [colors]: %v (stderr=%q)", err, jsonErr.String())
	}

	var mdOut, mdErr bytes.Buffer
	if err := ExecuteWith([]string{"--config", cfgPath, "--markdown", "config", "templates"}, nil, &mdOut, &mdErr); err != nil {
		t.Fatalf("--markdown blocked by bad [colors]: %v (stderr=%q)", err, mdErr.String())
	}

	var humanErr bytes.Buffer
	if err := ExecuteWith([]string{"--config", cfgPath, "config", "templates"}, nil, &bytes.Buffer{}, &humanErr); err == nil || !strings.Contains(err.Error(), "not a valid color") {
		t.Fatalf("normal mode error = %v, want invalid color error", err)
	}
}

func TestPRDiffPreservesPatchUnderNamedTemplate(t *testing.T) {
	cfg := termui.TemplateConfig{
		Default: "compact",
		Formats: map[string]termui.TemplateFormatDef{
			"compact": {Slots: map[string]string{"ticket_list": `id ++ " " ++ title`}},
		},
	}
	cmd, out := newTestOutputCommand(t, cfg)
	var writeErr error
	if err := termui.Output(cmd, backend.PullDiffResult{Patch: "diff --git a/a b/a\n"}, func(diff backend.PullDiffResult) {
		if _, err := io.WriteString(cmd.OutOrStdout(), diff.Patch); err != nil {
			writeErr = err
		}
	}); err != nil || writeErr != nil {
		t.Fatalf("output error = (%v, %v)", err, writeErr)
	}
	if out.String() != "diff --git a/a b/a\n" {
		t.Fatalf("pr diff output = %q, want raw patch", out.String())
	}
}

func TestTemplateUsesFieldDetectsCommentCount(t *testing.T) {
	cmd, _ := newTestOutputCommand(t, termui.TemplateConfig{Default: "default"}, "-T", `comment_count`)
	if !termui.TemplateUsesField(cmd, termui.SlotTicketView, "Ticket", "comment_count") {
		t.Fatal("expected comment_count to be detected as used")
	}
}

func TestDeterministicColorPrecedence(t *testing.T) {
	cfgDir := t.TempDir()
	cfgPath := filepath.Join(cfgDir, "config.toml")
	if err := os.WriteFile(cfgPath, []byte("[colors]\nalpha = \"red\"\nbeta = \"blue\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := termui.LoadTemplateConfig(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	origTerm := termui.IsTerminal
	t.Cleanup(func() { termui.IsTerminal = origTerm })
	t.Setenv("NO_COLOR", "")
	t.Setenv("TERM", "xterm-256color")
	termui.IsTerminal = func(io.Writer) bool { return true }

	var first string
	for range 20 {
		cmd, out := newTestOutputCommand(t, cfg, "-T", `label("alpha beta", "x")`)
		if err := termui.Output(cmd, &backend.DeletedRecordResult{Rkey: "1"}, func(*backend.DeletedRecordResult) {}); err != nil {
			t.Fatal(err)
		}
		if first == "" {
			first = out.String()
		} else if out.String() != first {
			t.Fatalf("nondeterministic color output: got %q, want %q", out.String(), first)
		}
	}
}

func TestAuthLoginSupportsTemplateFlag(t *testing.T) {
	cmd, out := newTestOutputCommand(t, termui.TemplateConfig{Default: "default"}, "-T", `user.did()`)
	if err := commands.RenderAuthLoginOutput(cmd, "did:plc:alice"); err != nil {
		t.Fatalf("renderAuthLoginOutput(-T) error = %v", err)
	}
	if out.String() != "did:plc:alice\n" {
		t.Fatalf("auth login -T output = %q, want did:plc:alice\\n", out.String())
	}

	cmdJSON, outJSON := newTestOutputCommand(t, termui.TemplateConfig{Default: "default"}, "-T", "json")
	if err := commands.RenderAuthLoginOutput(cmdJSON, "did:plc:alice"); err != nil {
		t.Fatalf("renderAuthLoginOutput(-T json) error = %v", err)
	}
	if !strings.Contains(outJSON.String(), `"did": "did:plc:alice"`) {
		t.Fatalf("auth login -T json output = %q", outJSON.String())
	}
}

func runTestSubcommand(t *testing.T, sub *cobra.Command, cfg termui.TemplateConfig, args ...string) (string, error) {
	t.Helper()
	root := &cobra.Command{Use: "tg", SilenceErrors: true, SilenceUsage: true}
	root.PersistentFlags().Bool("json", false, "")
	root.PersistentFlags().Bool("markdown", false, "")
	root.PersistentFlags().StringP("template", "T", "", "")
	root.AddCommand(sub)
	var stdout, stderr bytes.Buffer
	root.SetOut(&stdout)
	root.SetErr(&stderr)
	root.SetArgs(append([]string{sub.Name()}, args...))
	err := root.ExecuteContext(termui.WithTemplateRuntime(context.Background(), termui.TemplateRuntime{Config: cfg}))
	return stdout.String(), err
}

type fakeWriteServices struct {
	issueCreates     int
	issueEdits       int
	issueDeletes     int
	issueComms       int
	prCreates        int
	prEdits          int
	prUpdates        int
	prDeletes        int
	prComms          int
	repoCreates      int
	repoEdits        int
	repoForks        int
	repoDefaultSets  int
	repoDefaultUnset int
	strCreates       int
}

func (f *fakeWriteServices) TargetFromCWD(context.Context) (backend.Target, error) {
	return backend.Target{Handle: "aly.gg", Repo: "tg"}, nil
}

func (f *fakeWriteServices) CreateIssueWithInput(_ context.Context, _ app.CreateIssueInput) (*backend.CreatedRecordResult, error) {
	f.issueCreates++
	return &backend.CreatedRecordResult{
		Rkey: "42",
		URI:  "at://did:plc:aly/org.tangled.track.ticket/42",
		CID:  "bafyissue42",
	}, nil
}

func (f *fakeWriteServices) CommentIssue(_ context.Context, _ backend.Target, _, _ string, _ ...app.CommentOptions) (*backend.CreatedRecordResult, error) {
	f.issueComms++
	return &backend.CreatedRecordResult{
		Rkey: "c7",
		URI:  "at://did:plc:aly/org.tangled.track.comment/c7",
		CID:  "bafycomm7",
	}, nil
}

func (*fakeWriteServices) ViewIssue(context.Context, backend.Target, string, ...app.ViewOptions) (*backend.ViewResult, error) {
	return &backend.ViewResult{}, nil
}

func (*fakeWriteServices) ViewPull(context.Context, backend.Target, string, ...app.ViewOptions) (*backend.ViewResult, error) {
	return &backend.ViewResult{}, nil
}

func (f *fakeWriteServices) EditIssue(_ context.Context, in app.EditTicketInput) (*backend.UpdatedRecordResult, error) {
	f.issueEdits++
	return &backend.UpdatedRecordResult{
		Rkey: in.Rkey,
		URI:  "at://did:plc:aly/org.tangled.track.ticket/" + in.Rkey,
		CID:  "bafyedit42",
	}, nil
}

func (f *fakeWriteServices) DeleteIssue(_ context.Context, _ backend.Target, rkey string, _ ...string) (*backend.TicketDeleteResult, error) {
	f.issueDeletes++
	return &backend.TicketDeleteResult{
		Rkey: rkey,
		URI:  "at://did:plc:aly/org.tangled.track.ticket/" + rkey,
	}, nil
}

func (f *fakeWriteServices) CreatePull(_ context.Context, in app.CreatePullInput) (*backend.PRCreateResult, error) {
	f.prCreates++
	return &backend.PRCreateResult{
		PatchStatus: backend.PatchSubmitted,
		URI:         "at://did:plc:aly/org.tangled.track.ticket/99",
		CID:         "bafypr99",
		Title:       in.Title,
		Base:        "master",
		Head:        "feat/templates",
	}, nil
}

func (f *fakeWriteServices) CommentPull(_ context.Context, _ backend.Target, _, _ string, _ ...app.CommentOptions) (*backend.CreatedRecordResult, error) {
	f.prComms++
	return &backend.CreatedRecordResult{
		Rkey: "pc1",
		URI:  "at://did:plc:aly/org.tangled.track.comment/pc1",
		CID:  "bafyprcomm1",
	}, nil
}

func (f *fakeWriteServices) EditPull(_ context.Context, in app.EditTicketInput) (*backend.UpdatedRecordResult, error) {
	f.prEdits++
	return &backend.UpdatedRecordResult{
		Rkey: in.Rkey,
		URI:  "at://did:plc:aly/org.tangled.track.ticket/" + in.Rkey,
		CID:  "bafypredit99",
	}, nil
}

func (f *fakeWriteServices) UpdatePullRound(_ context.Context, in app.UpdatePullRoundInput) (*backend.PRUpdateResult, error) {
	f.prUpdates++
	return &backend.PRUpdateResult{
		Rkey:    in.Rkey,
		URI:     "at://did:plc:aly/org.tangled.track.patch/p2",
		CID:     "bafyprupdate99",
		Version: 1,
	}, nil
}

func (f *fakeWriteServices) DeletePull(_ context.Context, in app.DeletePullInput) (*backend.TicketDeleteResult, error) {
	f.prDeletes++
	return &backend.TicketDeleteResult{
		Rkey: in.Rkey,
		URI:  "at://did:plc:aly/org.tangled.track.ticket/" + in.Rkey,
	}, nil
}

func (f *fakeWriteServices) CreateRepo(_ context.Context, in app.CreateRepoInput) (*backend.RepoCreateResult, error) {
	f.repoCreates++
	return &backend.RepoCreateResult{
		Handle:        "alice.test",
		Name:          in.Name,
		URI:           "at://did:plc:alice/sh.tangled.repo/demo",
		DefaultBranch: "main",
	}, nil
}

func (f *fakeWriteServices) EditRepo(_ context.Context, _ backend.Target, _ app.EditRepoInput) (*backend.RepoEditResult, error) {
	f.repoEdits++
	return &backend.RepoEditResult{
		URI: "at://did:plc:alice/sh.tangled.repo/demo",
	}, nil
}

func (f *fakeWriteServices) ForkRepoWithOptions(_ context.Context, in app.ForkRepoInput) (*backend.RepoForkResult, error) {
	f.repoForks++
	name := in.Name
	if name == "" {
		name = in.Source.Repo
	}
	return &backend.RepoForkResult{
		Handle: "alice.test",
		Name:   name,
		URI:    "at://did:plc:alice/sh.tangled.repo/" + name,
	}, nil
}

func (f *fakeWriteServices) CreateString(_ context.Context, _ backend.CreateStringInput) (*backend.CreatedRecordResult, error) {
	f.strCreates++
	return &backend.CreatedRecordResult{
		Rkey: "s1",
		URI:  "at://did:plc:alice/sh.tangled.string/s1",
		CID:  "bafystr1",
	}, nil
}

func (f *fakeWriteServices) InspectDefaultRemote(context.Context) (*backend.RepoDefaultRemoteResult, error) {
	return &backend.RepoDefaultRemoteResult{Action: app.DefaultRemoteActionInspect}, nil
}

func (f *fakeWriteServices) SetDefaultRemote(_ context.Context, remote string) (*backend.RepoDefaultRemoteResult, error) {
	f.repoDefaultSets++
	return &backend.RepoDefaultRemoteResult{Action: app.DefaultRemoteActionSet, Remote: remote}, nil
}

func (f *fakeWriteServices) UnsetDefaultRemote(context.Context) (*backend.RepoDefaultRemoteResult, error) {
	f.repoDefaultUnset++
	return &backend.RepoDefaultRemoteResult{Action: app.DefaultRemoteActionUnset}, nil
}

func TestWriteTemplateMetadataForTicketCommands(t *testing.T) {
	defaultCfg := termui.TemplateConfig{Default: "default"}
	svc := &fakeWriteServices{}

	out, err := runTestSubcommand(t, commands.NewIssueCreateCommand(svc), defaultCfg,
		"Bug title", "--body", "details", "-R", "aly.gg/tg",
		"-T", `action ++ "|" ++ kind ++ "|" ++ id ++ "|" ++ repo ++ "|" ++ url ++ "|" ++ name`)
	if err != nil {
		t.Fatalf("issue create error = %v", err)
	}
	if want := "created|issue|42|aly.gg/tg|https://tangled.org/aly.gg/tg/issues/42|Bug title\n"; out != want {
		t.Fatalf("issue create output = %q, want %q", out, want)
	}

	out, err = runTestSubcommand(t, commands.NewIssueCommentCommand(svc), defaultCfg,
		"42", "--body", "hi", "-R", "aly.gg/tg",
		"-T", `action ++ "|" ++ kind ++ "|" ++ id ++ "|" ++ repo ++ "|" ++ url`)
	if err != nil {
		t.Fatalf("issue comment error = %v", err)
	}
	if want := "created|comment|c7|aly.gg/tg|\n"; out != want {
		t.Fatalf("issue comment output = %q, want %q", out, want)
	}

	out, err = runTestSubcommand(t, commands.NewIssueEditCommand(svc), defaultCfg,
		"42", "--title", "Updated", "-R", "aly.gg/tg",
		"-T", `action ++ "|" ++ kind ++ "|" ++ id ++ "|" ++ repo ++ "|" ++ url`)
	if err != nil {
		t.Fatalf("issue edit error = %v", err)
	}
	if want := "edited|issue|42|aly.gg/tg|https://tangled.org/aly.gg/tg/issues/42\n"; out != want {
		t.Fatalf("issue edit output = %q, want %q", out, want)
	}

	out, err = runTestSubcommand(t, commands.NewPRCreateCommand(svc), defaultCfg,
		"--title", "Feat", "--body", "body", "-R", "aly.gg/tg",
		"-T", `action ++ "|" ++ kind ++ "|" ++ id ++ "|" ++ repo ++ "|" ++ url ++ "|" ++ name ++ "|" ++ branch`)
	if err != nil {
		t.Fatalf("pr create error = %v", err)
	}
	if want := "created|pull request|99|aly.gg/tg|https://tangled.org/aly.gg/tg/pulls/99|Feat|feat/templates\n"; out != want {
		t.Fatalf("pr create output = %q, want %q", out, want)
	}

	out, err = runTestSubcommand(t, commands.NewPRCommentCommand(svc), defaultCfg,
		"99", "--body", "lgtm", "-R", "aly.gg/tg",
		"-T", `action ++ "|" ++ kind ++ "|" ++ id ++ "|" ++ repo ++ "|" ++ url`)
	if err != nil {
		t.Fatalf("pr comment error = %v", err)
	}
	if want := "created|comment|pc1|aly.gg/tg|\n"; out != want {
		t.Fatalf("pr comment output = %q, want %q", out, want)
	}

	out, err = runTestSubcommand(t, commands.NewPREditCommand(svc), defaultCfg,
		"99", "--title", "Feat 2", "-R", "aly.gg/tg",
		"-T", `action ++ "|" ++ kind ++ "|" ++ id ++ "|" ++ repo ++ "|" ++ url`)
	if err != nil {
		t.Fatalf("pr edit error = %v", err)
	}
	if want := "edited|pull request|99|aly.gg/tg|https://tangled.org/aly.gg/tg/pulls/99\n"; out != want {
		t.Fatalf("pr edit output = %q, want %q", out, want)
	}

	out, err = runTestSubcommand(t, commands.NewPRUpdateCommand(svc), defaultCfg,
		"99", "-R", "aly.gg/tg",
		"-T", `action ++ "|" ++ kind ++ "|" ++ id ++ "|" ++ repo ++ "|" ++ url`)
	if err != nil {
		t.Fatalf("pr update error = %v", err)
	}
	if want := "updated|pull request|99|aly.gg/tg|https://tangled.org/aly.gg/tg/pulls/99\n"; out != want {
		t.Fatalf("pr update output = %q, want %q", out, want)
	}

	out, err = runTestSubcommand(t, commands.NewIssueDeleteCommand(svc), defaultCfg,
		"42", "--yes", "-R", "aly.gg/tg",
		"-T", `action ++ "|" ++ kind ++ "|" ++ id ++ "|" ++ repo ++ "|" ++ uri`)
	if err != nil {
		t.Fatalf("issue delete error = %v", err)
	}
	if want := "deleted|issue|42|aly.gg/tg|at://did:plc:aly/org.tangled.track.ticket/42\n"; out != want {
		t.Fatalf("issue delete output = %q, want %q", out, want)
	}

	out, err = runTestSubcommand(t, commands.NewPRDeleteCommand(svc), defaultCfg,
		"99", "--yes", "-R", "aly.gg/tg",
		"-T", `action ++ "|" ++ kind ++ "|" ++ id ++ "|" ++ repo ++ "|" ++ uri`)
	if err != nil {
		t.Fatalf("pr delete error = %v", err)
	}
	if want := "deleted|pull request|99|aly.gg/tg|at://did:plc:aly/org.tangled.track.ticket/99\n"; out != want {
		t.Fatalf("pr delete output = %q, want %q", out, want)
	}
}

func TestWriteTemplateMetadataForRepoAndStringCommands(t *testing.T) {
	defaultCfg := termui.TemplateConfig{Default: "default"}
	svc := &fakeWriteServices{}

	out, err := runTestSubcommand(t, commands.NewRepoCreateCommand(svc.CreateRepo, "", "22", "https"), defaultCfg,
		"demo", "-T", `action ++ "|" ++ kind ++ "|" ++ repo ++ "|" ++ url ++ "|" ++ branch`)
	if err != nil {
		t.Fatalf("repo create error = %v", err)
	}
	if want := "created|repository|alice.test/demo|https://tangled.org/alice.test/demo|main\n"; out != want {
		t.Fatalf("repo create output = %q, want %q", out, want)
	}

	out, err = runTestSubcommand(t, commands.NewRepoForkCommand(svc), defaultCfg,
		"aly.gg/tg", "-T", `action ++ "|" ++ kind ++ "|" ++ repo ++ "|" ++ url`)
	if err != nil {
		t.Fatalf("repo fork error = %v", err)
	}
	if want := "forked|repository|alice.test/tg|https://tangled.org/alice.test/tg\n"; out != want {
		t.Fatalf("repo fork output = %q, want %q", out, want)
	}

	out, err = runTestSubcommand(t, commands.NewRepoEditCommand(svc), defaultCfg,
		"alice.test/demo", "--description", "hi", "-T", `action ++ "|" ++ kind ++ "|" ++ repo ++ "|" ++ url`)
	if err != nil {
		t.Fatalf("repo edit error = %v", err)
	}
	if want := "edited|repository|alice.test/demo|https://tangled.org/alice.test/demo\n"; out != want {
		t.Fatalf("repo edit output = %q, want %q", out, want)
	}

	snippetFile := filepath.Join(t.TempDir(), "note.txt")
	if writeErr := os.WriteFile(snippetFile, []byte("hello"), 0o600); writeErr != nil {
		t.Fatal(writeErr)
	}
	out, err = runTestSubcommand(t, commands.NewStringCreateCommand(svc), defaultCfg,
		snippetFile, "-T", `action ++ "|" ++ kind ++ "|" ++ id ++ "|" ++ name ++ "|" ++ uri`)
	if err != nil {
		t.Fatalf("string create error = %v", err)
	}
	if want := "created|string|s1|note.txt|at://did:plc:alice/sh.tangled.string/s1\n"; out != want {
		t.Fatalf("string create output = %q, want %q", out, want)
	}

	cmd, buf := newTestOutputCommand(t, defaultCfg, "-T", `action ++ "|" ++ kind ++ "|" ++ id ++ "|" ++ repo ++ "|" ++ url ++ "|" ++ state`)
	termui.SetTemplateMeta(cmd, termui.TemplateMeta{Repo: "aly.gg/tg", IsPull: true, WriteKind: "pull request", WriteAction: termui.TicketStateAction("close", "closed")})
	if err := termui.Output(cmd, &backend.StateResult{Rkey: "12", State: "closed", URI: "at://did:plc:aly/org.tangled.track.ticket/12"}, func(*backend.StateResult) {}); err != nil {
		t.Fatalf("state result output error = %v", err)
	}
	if want := "closed|pull request|12|aly.gg/tg|https://tangled.org/aly.gg/tg/pulls/12|closed\n"; buf.String() != want {
		t.Fatalf("state result output = %q, want %q", buf.String(), want)
	}
}

func TestWriteTemplatePreflightBlocksMutationsOnTypeError(t *testing.T) {
	defaultCfg := termui.TemplateConfig{Default: "default"}
	brokenNamedCfg := termui.TemplateConfig{
		Default: "default",
		Formats: map[string]termui.TemplateFormatDef{
			"broken": {Slots: map[string]string{
				"created": "nonexistent_field",
				"changed": "nonexistent_field",
				"deleted": "nonexistent_field",
			}},
		},
	}

	snippetFile := filepath.Join(t.TempDir(), "note.txt")
	if err := os.WriteFile(snippetFile, []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}

	svc := &fakeWriteServices{}
	cases := []struct {
		name  string
		cmd   func() *cobra.Command
		cfg   termui.TemplateConfig
		args  []string
		count func() int
	}{
		{
			name:  "issue create inline typo",
			cmd:   func() *cobra.Command { return commands.NewIssueCreateCommand(svc) },
			cfg:   defaultCfg,
			args:  []string{"Bug", "--body", "desc", "-R", "aly.gg/tg", "-T", "nonexistent_field"},
			count: func() int { return svc.issueCreates },
		},
		{
			name:  "issue create broken named slot",
			cmd:   func() *cobra.Command { return commands.NewIssueCreateCommand(svc) },
			cfg:   brokenNamedCfg,
			args:  []string{"Bug", "--body", "desc", "-R", "aly.gg/tg", "-T", "broken"},
			count: func() int { return svc.issueCreates },
		},
		{
			name:  "issue comment inline typo",
			cmd:   func() *cobra.Command { return commands.NewIssueCommentCommand(svc) },
			cfg:   defaultCfg,
			args:  []string{"42", "--body", "hi", "-R", "aly.gg/tg", "-T", "nonexistent_field"},
			count: func() int { return svc.issueComms },
		},
		{
			name:  "issue edit broken named slot",
			cmd:   func() *cobra.Command { return commands.NewIssueEditCommand(svc) },
			cfg:   brokenNamedCfg,
			args:  []string{"42", "--title", "x", "-R", "aly.gg/tg", "-T", "broken"},
			count: func() int { return svc.issueEdits },
		},
		{
			name:  "pr create inline typo",
			cmd:   func() *cobra.Command { return commands.NewPRCreateCommand(svc) },
			cfg:   defaultCfg,
			args:  []string{"--title", "Feat", "--body", "b", "-R", "aly.gg/tg", "-T", "nonexistent_field"},
			count: func() int { return svc.prCreates },
		},
		{
			name:  "pr create broken named slot",
			cmd:   func() *cobra.Command { return commands.NewPRCreateCommand(svc) },
			cfg:   brokenNamedCfg,
			args:  []string{"--title", "Feat", "--body", "b", "-R", "aly.gg/tg", "-T", "broken"},
			count: func() int { return svc.prCreates },
		},
		{
			name:  "pr comment inline typo",
			cmd:   func() *cobra.Command { return commands.NewPRCommentCommand(svc) },
			cfg:   defaultCfg,
			args:  []string{"99", "--body", "hi", "-R", "aly.gg/tg", "-T", "nonexistent_field"},
			count: func() int { return svc.prComms },
		},
		{
			name:  "pr edit inline typo",
			cmd:   func() *cobra.Command { return commands.NewPREditCommand(svc) },
			cfg:   defaultCfg,
			args:  []string{"99", "--title", "x", "-R", "aly.gg/tg", "-T", "nonexistent_field"},
			count: func() int { return svc.prEdits },
		},
		{
			name:  "repo create inline typo",
			cmd:   func() *cobra.Command { return commands.NewRepoCreateCommand(svc.CreateRepo, "", "22", "https") },
			cfg:   defaultCfg,
			args:  []string{"demo", "-T", "nonexistent_field"},
			count: func() int { return svc.repoCreates },
		},
		{
			name:  "repo fork inline typo",
			cmd:   func() *cobra.Command { return commands.NewRepoForkCommand(svc) },
			cfg:   defaultCfg,
			args:  []string{"aly.gg/tg", "-T", "nonexistent_field"},
			count: func() int { return svc.repoForks },
		},
		{
			name:  "issue delete inline typo",
			cmd:   func() *cobra.Command { return commands.NewIssueDeleteCommand(svc) },
			cfg:   defaultCfg,
			args:  []string{"42", "--yes", "-R", "aly.gg/tg", "-T", "nonexistent_field"},
			count: func() int { return svc.issueDeletes },
		},
		{
			name:  "pr update inline typo",
			cmd:   func() *cobra.Command { return commands.NewPRUpdateCommand(svc) },
			cfg:   defaultCfg,
			args:  []string{"99", "-R", "aly.gg/tg", "-T", "nonexistent_field"},
			count: func() int { return svc.prUpdates },
		},
		{
			name:  "pr delete inline typo",
			cmd:   func() *cobra.Command { return commands.NewPRDeleteCommand(svc) },
			cfg:   defaultCfg,
			args:  []string{"99", "--yes", "-R", "aly.gg/tg", "-T", "nonexistent_field"},
			count: func() int { return svc.prDeletes },
		},
		{
			name:  "pr delete broken named slot",
			cmd:   func() *cobra.Command { return commands.NewPRDeleteCommand(svc) },
			cfg:   brokenNamedCfg,
			args:  []string{"99", "--yes", "-R", "aly.gg/tg", "-T", "broken"},
			count: func() int { return svc.prDeletes },
		},
		{
			name:  "repo edit inline typo",
			cmd:   func() *cobra.Command { return commands.NewRepoEditCommand(svc) },
			cfg:   defaultCfg,
			args:  []string{"alice.test/demo", "--description", "hi", "-T", "nonexistent_field"},
			count: func() int { return svc.repoEdits },
		},
		{
			name:  "string create inline typo",
			cmd:   func() *cobra.Command { return commands.NewStringCreateCommand(svc) },
			cfg:   defaultCfg,
			args:  []string{snippetFile, "-T", "nonexistent_field"},
			count: func() int { return svc.strCreates },
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := runTestSubcommand(t, tc.cmd(), tc.cfg, tc.args...)
			if err == nil {
				t.Fatal("expected preflight template compile error, got nil")
			}
			if !strings.Contains(err.Error(), "nonexistent_field") {
				t.Fatalf("error = %v, want unknown field mention", err)
			}
			if got := tc.count(); got != 0 {
				t.Fatalf("mutation was invoked %d times despite invalid template", got)
			}
		})
	}

	t.Run("json bypasses malformed template config on write", func(t *testing.T) {
		badCfg := termui.TemplateConfig{Default: "default", LoadErr: errors.New("bad template config")}
		out, err := runTestSubcommand(t, commands.NewIssueCreateCommand(svc), badCfg, "Bug", "--body", "desc", "-R", "aly.gg/tg", "--json")
		if err != nil {
			t.Fatalf("issue create --json error = %v", err)
		}
		if svc.issueCreates != 1 || !strings.Contains(out, `"rkey": "42"`) {
			t.Fatalf("issueCreates=%d out=%q", svc.issueCreates, out)
		}
	})

	t.Run("dynamic preflight validates static JSON fields", func(t *testing.T) {
		badCmd, _ := newTestOutputCommand(t, defaultCfg, "-T", "typo_field")
		if err := termui.PreflightDynamicTemplate(badCmd, &backend.PipelineCancelResult{}); err == nil || !strings.Contains(err.Error(), "typo_field") {
			t.Fatalf("preflightDynamicTemplate(bad) = %v, want unknown field error", err)
		}
		goodCmd, _ := newTestOutputCommand(t, defaultCfg, "-T", "pipeline")
		if err := termui.PreflightDynamicTemplate(goodCmd, &backend.PipelineCancelResult{}); err != nil {
			t.Fatalf("preflightDynamicTemplate(good) = %v", err)
		}
		goodSetupGit, _ := newTestOutputCommand(t, defaultCfg, "-T", "knot")
		if err := termui.PreflightDynamicTemplate(goodSetupGit, &backend.AuthSetupGitResult{}); err != nil {
			t.Fatalf("preflightDynamicTemplate(AuthSetupGitResult) = %v", err)
		}
		_, err := runTestSubcommand(t, commands.NewAuthSetupGitCommand(nil, "", false), defaultCfg, "-T", "typo_field")
		if err == nil || !strings.Contains(err.Error(), "typo_field") {
			t.Fatalf("auth setup-git invalid -T error = %v, want preflight unknown field error", err)
		}
		_, err = runTestSubcommand(t, commands.NewAPICommand(nil), defaultCfg, "-X", "post", "org.tangled.example.doSomething", "-T", "typo_field")
		if err == nil || !strings.Contains(err.Error(), "typo_field") {
			t.Fatalf("api -X post invalid -T error = %v, want preflight unknown field error", err)
		}
		_, err = runTestSubcommand(t, commands.NewRepoSetDefaultCommandWith(svc), defaultCfg, "upstream", "-T", "typo_field")
		if err == nil || !strings.Contains(err.Error(), "typo_field") || svc.repoDefaultSets != 0 {
			t.Fatalf("repo set-default set invalid -T err=%v calls=%d", err, svc.repoDefaultSets)
		}
		_, err = runTestSubcommand(t, commands.NewRepoSetDefaultCommandWith(svc), defaultCfg, "--unset", "-T", "typo_field")
		if err == nil || !strings.Contains(err.Error(), "typo_field") || svc.repoDefaultUnset != 0 {
			t.Fatalf("repo set-default unset invalid -T err=%v calls=%d", err, svc.repoDefaultUnset)
		}
		var repoFlag string
		_, err = runTestSubcommand(t, commands.NewRepoCollaboratorsAddCommand(nil, &repoFlag), defaultCfg, "alice.test", "aly.gg/tg", "-T", "typo_field")
		if err == nil || !strings.Contains(err.Error(), "typo_field") {
			t.Fatalf("repo collaborators add invalid -T err=%v", err)
		}
		_, err = runTestSubcommand(t, commands.NewRepoCollaboratorsRemoveCommand(nil, &repoFlag), defaultCfg, "alice.test", "aly.gg/tg", "-T", "typo_field")
		if err == nil || !strings.Contains(err.Error(), "typo_field") {
			t.Fatalf("repo collaborators remove invalid -T err=%v", err)
		}
	})
}

func TestTemplateLinksHonorConfiguredWebURL(t *testing.T) {
	const rawBase = "https://Forge.Example.com/tangled///"
	const wantBase = "https://forge.example.com/tangled"

	newWebURLCmd := func(t *testing.T, expr string) (*cobra.Command, *bytes.Buffer) {
		t.Helper()
		cmd, buf := newTestOutputCommand(t, termui.TemplateConfig{Default: "default"}, "-T", expr)
		cmd.SetContext(termui.WithTemplateRuntime(cmd.Context(), termui.TemplateRuntime{
			Config: termui.TemplateConfig{Default: "default"},
			WebURL: rawBase,
		}))
		return cmd, buf
	}

	t.Run("ticket list and view including nested pipelines", func(t *testing.T) {
		cmd, buf := newWebURLCmd(t, `url`)
		termui.SetTemplateMeta(cmd, termui.TemplateMeta{Repo: "aly.gg/tg"})
		if err := termui.Output(cmd, &backend.ItemListResult{Items: []backend.Item{{Rkey: "42", Title: "Bug"}}}, func(*backend.ItemListResult) {}); err != nil {
			t.Fatal(err)
		}
		if got, want := buf.String(), wantBase+"/aly.gg/tg/issues/42\n"; got != want {
			t.Fatalf("ticket list url = %q, want %q", got, want)
		}

		cmd, buf = newWebURLCmd(t, `url ++ "|" ++ pipelines.map(|p| p.url()).join(",")`)
		termui.SetTemplateMeta(cmd, termui.TemplateMeta{Repo: "aly.gg/tg", IsPull: true})
		if err := termui.Output(cmd, &backend.ViewResult{
			Rkey: "160", Title: "Templates", SourceBranch: "feat", TargetBranch: "master",
			Pipelines: []backend.Pipeline{{ID: "pipe1", Commit: "abcdef1234567890"}},
		}, func(*backend.ViewResult) {}); err != nil {
			t.Fatal(err)
		}
		if got, want := buf.String(), wantBase+"/aly.gg/tg/pulls/160|"+wantBase+"/aly.gg/tg/pipelines/pipe1\n"; got != want {
			t.Fatalf("ticket view url = %q, want %q", got, want)
		}
	})

	t.Run("repo and pipeline slots", func(t *testing.T) {
		cmd, buf := newWebURLCmd(t, `url`)
		if err := termui.Output(cmd, &backend.RepoItem{Author: "aly.gg", Name: "tg"}, func(*backend.RepoItem) {}); err != nil {
			t.Fatal(err)
		}
		if got, want := buf.String(), wantBase+"/aly.gg/tg\n"; got != want {
			t.Fatalf("repo view url = %q, want %q", got, want)
		}

		cmd, buf = newWebURLCmd(t, `url`)
		termui.SetTemplateMeta(cmd, termui.TemplateMeta{Repo: "aly.gg/tg"})
		if err := termui.Output(cmd, []backend.Pipeline{{ID: "pipe2", Commit: "1234567890abcdef"}}, func([]backend.Pipeline) {}); err != nil {
			t.Fatal(err)
		}
		if got, want := buf.String(), wantBase+"/aly.gg/tg/pipelines/pipe2\n"; got != want {
			t.Fatalf("pipeline list url = %q, want %q", got, want)
		}
	})

	t.Run("write results", func(t *testing.T) {
		cmd, buf := newWebURLCmd(t, `url`)
		termui.SetTemplateMeta(cmd, termui.TemplateMeta{Repo: "aly.gg/tg", WriteKind: "issue", WriteAction: "created"})
		if err := termui.Output(cmd, &backend.CreatedRecordResult{Rkey: "7", URI: "at://did:plc:aly/org.tangled.track.ticket/7"}, func(*backend.CreatedRecordResult) {}); err != nil {
			t.Fatal(err)
		}
		if got, want := buf.String(), wantBase+"/aly.gg/tg/issues/7\n"; got != want {
			t.Fatalf("issue create url = %q, want %q", got, want)
		}

		cmd, buf = newWebURLCmd(t, `url`)
		termui.SetTemplateMeta(cmd, termui.TemplateMeta{Repo: "aly.gg/tg", IsPull: true, WriteKind: "pull request", WriteAction: "created"})
		if err := termui.Output(cmd, &backend.PRCreateResult{URI: "at://did:plc:aly/org.tangled.track.ticket/160", Title: "PR", Head: "feat"}, func(*backend.PRCreateResult) {}); err != nil {
			t.Fatal(err)
		}
		if got, want := buf.String(), wantBase+"/aly.gg/tg/pulls/160\n"; got != want {
			t.Fatalf("pr create url = %q, want %q", got, want)
		}

		cmd, buf = newWebURLCmd(t, `url`)
		if err := termui.Output(cmd, &backend.RepoCreateResult{Handle: "aly.gg", Name: "tg"}, func(*backend.RepoCreateResult) {}); err != nil {
			t.Fatal(err)
		}
		if got, want := buf.String(), wantBase+"/aly.gg/tg\n"; got != want {
			t.Fatalf("repo create url = %q, want %q", got, want)
		}
	})

	t.Run("root wires service web URL and --web-url override into template runtime", func(t *testing.T) {
		service := &app.Service{}
		if err := service.SetWebURL(rawBase); err != nil {
			t.Fatal(err)
		}
		root := NewRoot(service)
		var captured string
		probe := &cobra.Command{
			Use: "probe",
			RunE: func(cmd *cobra.Command, _ []string) error {
				captured = termui.TemplateRuntimeFromContext(cmd.Context()).WebURL
				return nil
			},
		}
		root.AddCommand(probe)

		root.SetArgs([]string{"probe"})
		if err := root.Execute(); err != nil {
			t.Fatalf("root.Execute() error = %v", err)
		}
		if captured != wantBase {
			t.Fatalf("runtime webURL from service = %q, want %q", captured, wantBase)
		}

		root.SetArgs([]string{"--web-url", "https://Alt.Example.com/prefix/", "probe"})
		if err := root.Execute(); err != nil {
			t.Fatalf("root.Execute(--web-url) error = %v", err)
		}
		if captured != "https://alt.example.com/prefix" {
			t.Fatalf("runtime webURL from --web-url = %q, want https://alt.example.com/prefix", captured)
		}
	})
}

func TestSharedColorsAndTerminalFlagsInTemplates(t *testing.T) {
	origTerm := termui.IsTerminal
	prevTermCfg := termui.GetTerminalConfig()
	t.Cleanup(func() {
		termui.IsTerminal = origTerm
		termui.SetTerminalConfig(prevTermCfg)
		resetTerminalCaches()
	})

	cfgPath := filepath.Join(t.TempDir(), "config.toml")
	cfgContent := `[ui]
color = "always"
hyperlinks = "always"

[colors]
identifier = { fg = "ansi-color-42", reverse = true }
"status running" = { fg = "bright magenta", reverse = true }
"error heading" = { fg = "red", bg = "default", strikethrough = true }
urgent = { fg = "bright red", reverse = true, strikethrough = true }
`
	if err := os.WriteFile(cfgPath, []byte(cfgContent), 0o600); err != nil {
		t.Fatal(err)
	}

	loaded, err := termui.LoadConfig(termui.FlagSettings{ConfigPath: cfgPath, ConfigSet: true})
	if err != nil {
		t.Fatalf("loadConfig shared [colors] error = %v", err)
	}
	termui.SetTerminalConfig(loaded.UI)
	termui.IsTerminal = func(io.Writer) bool { return false }
	t.Setenv("NO_COLOR", "1")

	cmd, out := newTestOutputCommand(t, loaded.Templates, "-T", `label("id", "42") ++ " " ++ label("urgent", "HOT") ++ " " ++ hyperlink("https://tangled.org/aly.gg/tg", "tg")`)
	if outErr := termui.Output(cmd, &backend.DeletedRecordResult{Rkey: "1"}, func(*backend.DeletedRecordResult) {}); outErr != nil {
		t.Fatalf("render shared colors error = %v", outErr)
	}
	got := out.String()
	// identifier alias maps to id (reverse + ansi-color-42), urgent has reverse + strikethrough + bright red (91),
	// and ui.color=always + ui.hyperlinks=always force ANSI and OSC-8 even on piped output with NO_COLOR=1.
	for _, want := range []string{"\x1b[7;38;5;42m42\x1b[0m", "\x1b[7;9;91mHOT\x1b[0m", "\x1b]8;;https://tangled.org/aly.gg/tg\x1b\\tg\x1b]8;;\x1b\\"} {
		if !strings.Contains(got, want) {
			t.Fatalf("rendered template output = %q, want substring %q", got, want)
		}
	}

	// --color=never + --hyperlinks=never suppress both ANSI and OSC-8 even on a TTY.
	termui.IsTerminal = func(io.Writer) bool { return true }
	t.Setenv("NO_COLOR", "")
	t.Setenv("TERM", "xterm-256color")
	termui.SetTerminalConfig(termui.TerminalConfig{Color: termui.ColorNever, Hyperlinks: termui.HyperlinksNever})

	cmdNever, outNever := newTestOutputCommand(t, loaded.Templates, "-T", `label("urgent", "HOT") ++ " " ++ hyperlink("https://tangled.org/aly.gg/tg", "tg")`)
	if outErr := termui.Output(cmdNever, &backend.DeletedRecordResult{Rkey: "1"}, func(*backend.DeletedRecordResult) {}); outErr != nil {
		t.Fatalf("render color/hyperlinks never error = %v", outErr)
	}
	if outNever.String() != "HOT tg\n" {
		t.Fatalf("color=never hyperlinks=never output = %q, want %q", outNever.String(), "HOT tg\n")
	}
}

type fakeLabelDefinitionService struct {
	createCalls int
	editCalls   int
	deleteCalls int
}

func (f *fakeLabelDefinitionService) TargetFromCWD(context.Context) (backend.Target, error) {
	return backend.Target{Handle: "aly.gg", Repo: "tg"}, nil
}

func (f *fakeLabelDefinitionService) CreateLabel(context.Context, app.CreateLabelInput) (*backend.LabelMutationResult, error) {
	f.createCalls++
	return &backend.LabelMutationResult{Key: "needs-review", Name: "Needs Review", URI: "at://did:plc:aly/org.tangled.label.definition/needs-review", CID: "bafycid"}, nil
}

func (f *fakeLabelDefinitionService) EditLabel(context.Context, app.EditLabelInput) (*backend.LabelMutationResult, error) {
	f.editCalls++
	return &backend.LabelMutationResult{Key: "needs-review", Name: "Review", URI: "at://did:plc:aly/org.tangled.label.definition/needs-review", CID: "bafycid2"}, nil
}

func (f *fakeLabelDefinitionService) DeleteLabel(context.Context, app.DeleteLabelInput) (*backend.LabelDeleteResult, error) {
	f.deleteCalls++
	return &backend.LabelDeleteResult{Key: "needs-review", Name: "Review", URI: "at://did:plc:aly/org.tangled.label.definition/needs-review"}, nil
}

func executeTemplateTestCmd(cmd *cobra.Command, args []string) (string, error) {
	cmd.Flags().Bool("json", false, "")
	cmd.Flags().Bool("markdown", false, "")
	cmd.Flags().StringP("template", "T", "", "")
	cmd.SetContext(termui.WithTemplateRuntime(context.Background(), termui.TemplateRuntime{Config: termui.TemplateConfig{Default: "default"}}))
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&bytes.Buffer{})
	cmd.SetArgs(args)
	err := cmd.Execute()
	return out.String(), err
}

func TestLabelDefinitionsPreflightBeforeWrite(t *testing.T) {
	t.Run("label create preflight and valid template", func(t *testing.T) {
		svc := &fakeLabelDefinitionService{}
		if _, err := executeTemplateTestCmd(commands.NewLabelCreateCommand(svc), []string{"-R", "aly.gg/tg", "-T", "no_such_field", "Needs Review"}); err == nil || !strings.Contains(err.Error(), "no_such_field") {
			t.Fatalf("label create bad -T error = %v, want no_such_field", err)
		}
		if svc.createCalls != 0 {
			t.Fatalf("CreateLabel calls after bad -T = %d, want 0", svc.createCalls)
		}
		out, err := executeTemplateTestCmd(commands.NewLabelCreateCommand(svc), []string{"-R", "aly.gg/tg", "-T", `key ++ ":" ++ name`, "Needs Review"})
		if err != nil || svc.createCalls != 1 || out != "needs-review:Needs Review\n" {
			t.Fatalf("label create valid -T = (out=%q, calls=%d, err=%v)", out, svc.createCalls, err)
		}
	})

	t.Run("label edit preflight and valid template", func(t *testing.T) {
		svc := &fakeLabelDefinitionService{}
		if _, err := executeTemplateTestCmd(commands.NewLabelEditCommand(svc), []string{"-R", "aly.gg/tg", "-T", "no_such_field", "--name", "Review", "needs-review"}); err == nil || !strings.Contains(err.Error(), "no_such_field") {
			t.Fatalf("label edit bad -T error = %v, want no_such_field", err)
		}
		if svc.editCalls != 0 {
			t.Fatalf("EditLabel calls after bad -T = %d, want 0", svc.editCalls)
		}
		out, err := executeTemplateTestCmd(commands.NewLabelEditCommand(svc), []string{"-R", "aly.gg/tg", "-T", `key ++ ":" ++ name`, "--name", "Review", "needs-review"})
		if err != nil || svc.editCalls != 1 || out != "needs-review:Review\n" {
			t.Fatalf("label edit valid -T = (out=%q, calls=%d, err=%v)", out, svc.editCalls, err)
		}
	})

	t.Run("label delete preflight and valid template", func(t *testing.T) {
		svc := &fakeLabelDefinitionService{}
		if _, err := executeTemplateTestCmd(commands.NewLabelDeleteCommand(svc), []string{"-R", "aly.gg/tg", "-T", "no_such_field", "needs-review"}); err == nil || !strings.Contains(err.Error(), "no_such_field") {
			t.Fatalf("label delete bad -T error = %v, want no_such_field", err)
		}
		if svc.deleteCalls != 0 {
			t.Fatalf("DeleteLabel calls after bad -T = %d, want 0", svc.deleteCalls)
		}
		out, err := executeTemplateTestCmd(commands.NewLabelDeleteCommand(svc), []string{"-R", "aly.gg/tg", "-T", `key ++ ":" ++ name`, "needs-review"})
		if err != nil || svc.deleteCalls != 1 || out != "needs-review:Review\n" {
			t.Fatalf("label delete valid -T = (out=%q, calls=%d, err=%v)", out, svc.deleteCalls, err)
		}
	})
}

type fakePRCommentPinService struct {
	calls int
}

func (f *fakePRCommentPinService) TargetFromCWD(context.Context) (backend.Target, error) {
	return backend.Target{Handle: "aly.gg", Repo: "tg"}, nil
}

func (f *fakePRCommentPinService) PinPullComment(context.Context, app.PinPullCommentInput) (*backend.UpdatedRecordResult, error) {
	f.calls++
	return &backend.UpdatedRecordResult{Rkey: "c1", URI: "at://did:plc:aly/sh.tangled.repo.pull.comment/c1", CID: "bafycid"}, nil
}

func TestPRCommentPinPreflightAndWriteMetadata(t *testing.T) {
	svc := &fakePRCommentPinService{}
	if _, err := executeTemplateTestCmd(commands.NewPRCommentPinCommand(svc), []string{"-R", "aly.gg/tg", "-T", "bogus_field", "--unpin", "c1"}); err == nil || !strings.Contains(err.Error(), "bogus_field") {
		t.Fatalf("pr comment-pin bad -T error = %v, want bogus_field", err)
	}
	if svc.calls != 0 {
		t.Fatalf("PinPullComment calls after bad -T = %d, want 0", svc.calls)
	}
	out, err := executeTemplateTestCmd(commands.NewPRCommentPinCommand(svc), []string{"-R", "aly.gg/tg", "-T", `kind ++ "|" ++ action ++ "|" ++ repo ++ "|" ++ id.key()`, "--unpin", "c1"})
	if err != nil || svc.calls != 1 || out != "comment|unpinned|aly.gg/tg|c1\n" {
		t.Fatalf("pr comment-pin valid -T = (out=%q, calls=%d, err=%v)", out, svc.calls, err)
	}
}

func TestColorPolicyHonorsNoColorAndDumbTerm(t *testing.T) {
	origTerm := termui.IsTerminal
	origWidth := termui.TerminalWidth
	t.Cleanup(func() {
		termui.IsTerminal = origTerm
		termui.TerminalWidth = origWidth
	})
	termui.IsTerminal = func(io.Writer) bool { return true }
	termui.TerminalWidth = func(io.Writer) int { return 80 }

	t.Run("NO_COLOR suppresses ANSI escapes", func(t *testing.T) {
		t.Setenv("NO_COLOR", "1")
		t.Setenv("TERM", "xterm-256color")

		var errBuf bytes.Buffer
		termui.RenderError(&errBuf, errors.New("boom"))
		if strings.Contains(errBuf.String(), "\x1b[") {
			t.Fatalf("renderError emitted ANSI with NO_COLOR: %q", errBuf.String())
		}

		var authBuf bytes.Buffer
		commands.RenderAuthStatus(&authBuf, &backend.AuthStatusResult{
			Authenticated: true,
			Status:        backend.SessionStatusActive,
			Handle:        "aly.codes",
		})
		if strings.Contains(authBuf.String(), "\x1b[") {
			t.Fatalf("renderAuthStatus emitted ANSI with NO_COLOR: %q", authBuf.String())
		}

		var listBuf bytes.Buffer
		renderList(&listBuf, []backend.Item{{
			Rkey:   "42",
			Title:  "Support light themes",
			State:  "open",
			Author: backend.Author{Handle: "aly.codes"},
			Labels: []backend.Label{{Name: "bug", Color: "#EF4444"}},
		}}, "empty")
		if strings.Contains(listBuf.String(), "\x1b[") {
			t.Fatalf("renderList emitted ANSI with NO_COLOR: %q", listBuf.String())
		}
		if !strings.Contains(listBuf.String(), "open") || !strings.Contains(listBuf.String(), "bug") {
			t.Fatalf("renderList dropped content under NO_COLOR:\n%s", listBuf.String())
		}
	})

	t.Run("empty NO_COLOR does not disable color", func(t *testing.T) {
		t.Setenv("NO_COLOR", "")
		t.Setenv("TERM", "xterm-256color")

		caps := termui.DetectTerminalCaps(&bytes.Buffer{})
		if !caps.ColorEnabled {
			t.Fatal("empty NO_COLOR should leave colors enabled")
		}
	})

	t.Run("TERM=dumb disables color", func(t *testing.T) {
		t.Setenv("NO_COLOR", "")
		t.Setenv("TERM", "dumb")

		caps := termui.DetectTerminalCaps(&bytes.Buffer{})
		if caps.ColorEnabled {
			t.Fatal("TERM=dumb should disable colors")
		}
	})
}

func TestBackgroundProbeCachedAndSkippedForJSONAndWarnings(t *testing.T) {
	origTerm := termui.IsTerminal
	origProbe := termui.HasDarkBackground
	origProfile := termui.DetectColorProfile
	t.Cleanup(func() {
		termui.IsTerminal = origTerm
		termui.HasDarkBackground = origProbe
		termui.DetectColorProfile = origProfile
		resetTerminalCaches()
	})
	resetTerminalCaches()

	t.Setenv("NO_COLOR", "")
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("COLORFGBG", "")

	tmpFile, err := os.CreateTemp(t.TempDir(), "tty-sim")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tmpFile.Close() })

	termui.IsTerminal = func(w io.Writer) bool { return w == tmpFile || w == os.Stdin }
	termui.DetectColorProfile = func(*os.File) colorprofile.Profile { return colorprofile.TrueColor }

	probes := 0
	termui.HasDarkBackground = func(_, _ *os.File) bool {
		probes++
		return true
	}

	// Empty warnings must never run the OSC 11 background probe.
	termui.RenderRecordWarnings(tmpFile, nil)
	termui.RenderWarnings(tmpFile, nil)
	if probes != 0 {
		t.Fatalf("expected 0 background probes for empty warnings, got %d", probes)
	}

	// Multi-row pipeline list should probe at most once across all rows.
	commands.RenderPipelineList(tmpFile, []backend.Pipeline{
		{ID: "p1", Commit: "abcdef1234", Workflows: []backend.PipelineWorkflow{{Status: "success"}}},
		{ID: "p2", Commit: "1234abcdef", Workflows: []backend.PipelineWorkflow{{Status: "failed"}}},
		{ID: "p3", Commit: "9999abcdef", Workflows: []backend.PipelineWorkflow{{Status: "running"}}},
	})
	if probes != 1 {
		t.Fatalf("expected 1 cached background probe across multi-row pipeline list, got %d", probes)
	}

	// COLORFGBG bypasses probing completely.
	resetTerminalCaches()
	probes = 0
	t.Setenv("COLORFGBG", "0;15")
	caps := termui.DetectTerminalCaps(tmpFile)
	if probes != 0 {
		t.Fatalf("expected 0 probes when COLORFGBG is set, got %d", probes)
	}
	if caps.DarkBackground {
		t.Fatal("COLORFGBG=0;15 should detect light background")
	}
}

func resetTerminalCaches() {
	termui.TerminalCacheMu.Lock()
	defer termui.TerminalCacheMu.Unlock()
	clear(termui.DarkBackgroundCache)
	clear(termui.ColorProfileCache)
}

func TestColorModeAlwaysAndNeverPolicies(t *testing.T) {
	origTerm := termui.IsTerminal
	origWidth := termui.TerminalWidth
	origProfile := termui.DetectColorProfile
	prev := termui.GetTerminalConfig()
	t.Cleanup(func() {
		termui.IsTerminal = origTerm
		termui.TerminalWidth = origWidth
		termui.DetectColorProfile = origProfile
		termui.SetTerminalConfig(prev)
		resetTerminalCaches()
	})
	termui.TerminalWidth = func(io.Writer) int { return 80 }

	t.Run("color always forces ANSI on piped output and overrides NO_COLOR", func(t *testing.T) {
		termui.IsTerminal = func(io.Writer) bool { return false }
		t.Setenv("NO_COLOR", "1")
		t.Setenv("TERM", "dumb")
		termui.SetTerminalConfig(termui.TerminalConfig{Color: termui.ColorAlways})

		var errBuf bytes.Buffer
		termui.RenderError(&errBuf, errors.New("failed"))
		if !strings.Contains(errBuf.String(), "\x1b[") {
			t.Fatalf("color=always renderError missing ANSI: %q", errBuf.String())
		}

		var jsonBuf bytes.Buffer
		if err := termui.RenderJSON(&jsonBuf, map[string]string{"k": "v"}); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(jsonBuf.String(), "\x1b[") {
			t.Fatalf("color=always renderJSON missing ANSI: %q", jsonBuf.String())
		}

		var listBuf bytes.Buffer
		renderList(&listBuf, []backend.Item{{Rkey: "1", Title: "Hello", State: "open"}}, "No items.")
		if !strings.Contains(listBuf.String(), "\x1b[") {
			t.Fatalf("color=always renderList missing ANSI: %q", listBuf.String())
		}

		// File-backed pipe with NoTTY colorprofile must still emit ANSI under color=always.
		resetTerminalCaches()
		termui.DetectColorProfile = func(*os.File) colorprofile.Profile { return colorprofile.NoTTY }
		tmpFile, err := os.CreateTemp(t.TempDir(), "pipe-sim")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = tmpFile.Close() })
		termui.RenderError(tmpFile, errors.New("piped"))
		raw, err := os.ReadFile(tmpFile.Name())
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(raw), "\x1b[") {
			t.Fatalf("color=always on file pipe was stripped of ANSI: %q", string(raw))
		}
	})

	t.Run("color never suppresses ANSI even on TTY", func(t *testing.T) {
		termui.IsTerminal = func(io.Writer) bool { return true }
		t.Setenv("NO_COLOR", "")
		t.Setenv("TERM", "xterm-256color")
		termui.SetTerminalConfig(termui.TerminalConfig{Color: termui.ColorNever})

		var errBuf bytes.Buffer
		termui.RenderError(&errBuf, errors.New("failed"))
		if strings.Contains(errBuf.String(), "\x1b[") {
			t.Fatalf("color=never renderError emitted ANSI: %q", errBuf.String())
		}

		var jsonBuf bytes.Buffer
		if err := termui.RenderJSON(&jsonBuf, map[string]string{"k": "v"}); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(jsonBuf.String(), "\x1b[") {
			t.Fatalf("color=never renderJSON emitted ANSI: %q", jsonBuf.String())
		}
	})
}

func TestGlobalTerminalFlagCompletions(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"__complete", "--color", ""}, "always"},
		{[]string{"__complete", "--hyperlinks", "n"}, "never"},
		{[]string{"__complete", "--graphics", "k"}, "kitty"},
	} {
		var stdout, stderr bytes.Buffer
		if err := ExecuteWith(tc.args, nil, &stdout, &stderr); err != nil {
			t.Fatalf("ExecuteWith(%v) error = %v stderr=%q", tc.args, err, stderr.String())
		}
		if !strings.Contains(stdout.String(), tc.want) {
			t.Errorf("ExecuteWith(%v) stdout = %q, want %q", tc.args, stdout.String(), tc.want)
		}
	}
}
