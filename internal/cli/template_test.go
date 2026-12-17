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

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

func newTestOutputCommand(t *testing.T, cfg templateConfig, args ...string) (*cobra.Command, *bytes.Buffer) {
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
	cmd.SetContext(withTemplateRuntime(context.Background(), templateRuntime{config: cfg}))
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
			if !errors.Is(err, errConflictingTemplateFormat) && !errors.Is(err, errConflictingOutputFormats) {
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
	var parsed app.TemplateDocsResult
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
	item := &app.ItemListResult{
		Items: []app.Item{{
			Rkey:      "42",
			Title:     "Fix parser",
			State:     "open",
			Author:    app.Author{Handle: "aly.codes", DID: "did:plc:aly"},
			CreatedAt: "2026-11-01T10:00:00Z",
			Labels:    []app.Label{{Name: "bug", Color: "#ef4444"}},
		}},
	}

	// -T json produces canonical JSON identical to --json.
	cmdJSON, outJSON := newTestOutputCommand(t, templateConfig{Default: "default"}, "-T", "json")
	if err := outputWithMarkdown(cmdJSON, item, nil, func(*app.ItemListResult) { t.Fatal("human called") }); err != nil {
		t.Fatalf("-T json error = %v", err)
	}
	var decoded app.ItemListResult
	if err := json.Unmarshal(outJSON.Bytes(), &decoded); err != nil || len(decoded.Items) != 1 || decoded.Items[0].Rkey != "42" {
		t.Fatalf("-T json decoded = (%+v, %v)", decoded, err)
	}

	// -T markdown invokes the built-in Markdown renderer when [templates.markdown] is uncustomized.
	cmdMD, outMD := newTestOutputCommand(t, templateConfig{Default: "default"}, "-T", "markdown")
	if err := outputWithMarkdown(cmdMD, item, func(w io.Writer, res *app.ItemListResult) error {
		return renderItemListMarkdown(w, res.Items, nil, "No issues found.")
	}, func(*app.ItemListResult) { t.Fatal("human called") }); err != nil {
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
	cfg, err := loadTemplateConfig(cfgPath)
	if err != nil {
		t.Fatalf("loadTemplateConfig() error = %v", err)
	}

	list := &app.ItemListResult{
		Items: []app.Item{
			{
				Rkey:      "42",
				Title:     "Add templates",
				State:     "open",
				Author:    app.Author{Handle: "aly.codes", DID: "did:plc:aly"},
				CreatedAt: "2026-11-01T10:00:00Z",
				Labels:    []app.Label{{Name: "feature", Color: "#8b5cf6"}},
			},
			{
				Rkey:      "43",
				Title:     "Fix bug",
				State:     "closed",
				Author:    app.Author{Handle: "bob.test", DID: "did:plc:bob"},
				CreatedAt: "2026-11-02T10:00:00Z",
				Labels:    []app.Label{},
			},
		},
	}

	// Named template uses header + item + display templates + aliases.
	cmdNamed, outNamed := newTestOutputCommand(t, cfg, "-T", "compact")
	setTemplateMeta(cmdNamed, templateMeta{repo: "aly.codes/tg"})
	if err := outputWithMarkdown(cmdNamed, list, nil, func(*app.ItemListResult) { t.Fatal("human called") }); err != nil {
		t.Fatalf("named template error = %v", err)
	}
	wantNamed := "Count: 2\n#42 [open] Add templates by aly\n#43 [closed] Fix bug by bob.test\n"
	if outNamed.String() != wantNamed {
		t.Fatalf("named output =\n%q\nwant:\n%q", outNamed.String(), wantNamed)
	}

	// Inline expression skips header and evaluates per-item expression with aliases.
	cmdInline, outInline := newTestOutputCommand(t, cfg, "-T", `id ++ "\t" ++ badge(state) ++ "\t" ++ url`)
	setTemplateMeta(cmdInline, templateMeta{repo: "aly.codes/tg"})
	if err := outputWithMarkdown(cmdInline, list, nil, func(*app.ItemListResult) { t.Fatal("human called") }); err != nil {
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
	cfg, err := loadTemplateConfig(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	list := &app.ItemListResult{
		Items: []app.Item{{Rkey: "7", Title: "Hello", State: "open", Author: app.Author{Handle: "a"}, Labels: []app.Label{}}},
	}

	// -T markdown picks up user's [templates.markdown] override.
	cmdT, outT := newTestOutputCommand(t, cfg, "-T", "markdown")
	if err := output(cmdT, list, func(*app.ItemListResult) { t.Fatal("human called") }); err != nil {
		t.Fatal(err)
	}
	if outT.String() != "- #7 Hello\n" {
		t.Fatalf("-T markdown custom = %q", outT.String())
	}

	// --markdown preserves canonical Markdown even when [templates.markdown] is customized.
	cmdFlag, outFlag := newTestOutputCommand(t, cfg, "--markdown")
	if err := outputWithMarkdown(cmdFlag, list, func(w io.Writer, res *app.ItemListResult) error {
		return renderItemListMarkdown(w, res.Items, nil, "No issues found.")
	}, func(*app.ItemListResult) { t.Fatal("human called") }); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(outFlag.String(), "| `7` |") {
		t.Fatalf("--markdown output = %q", outFlag.String())
	}
}

func TestDynamicInlineTemplateOnNonSlottedCommand(t *testing.T) {
	profile := &app.ActorProfileResult{
		DID:        "did:plc:aly",
		Handle:     "aly.codes",
		HasProfile: true,
		Location:   "Boston",
	}
	cmd, out := newTestOutputCommand(t, templateConfig{Default: "default"}, "-T", `handle ++ " (" ++ location ++ ") " ++ did`)
	if err := output(cmd, profile, func(*app.ActorProfileResult) { t.Fatal("human called") }); err != nil {
		t.Fatalf("dynamic inline error = %v", err)
	}
	if want := "aly.codes (Boston) did:plc:aly\n"; out.String() != want {
		t.Fatalf("dynamic output = %q, want %q", out.String(), want)
	}
}

func TestConfigValidationRejectsBadTemplatesAliasesAndColors(t *testing.T) {
	tests := []struct {
		name    string
		toml    string
		wantErr string
	}{
		{
			name:    "redefining json template",
			toml:    "[templates.json]\nticket_list = 'id'\n",
			wantErr: "json",
		},
		{
			name:    "unknown template slot key",
			toml:    "[templates.compact]\nunknown_slot = 'id'\n",
			wantErr: "unknown template key",
		},
		{
			name:    "invalid color name",
			toml:    "[colors]\nid = 'octarine'\n",
			wantErr: "not a valid color",
		},
		{
			name:    "invalid alias syntax",
			toml:    "[template-aliases]\n'bad(' = 'id'\n",
			wantErr: "template-aliases",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.toml")
			if err := os.WriteFile(path, []byte(tc.toml), 0o600); err != nil {
				t.Fatal(err)
			}
			_, err := loadTemplateConfig(path)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("loadTemplateConfig() error = %v, want substring %q", err, tc.wantErr)
			}
		})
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

func TestTemplateEnvPrecedence(t *testing.T) {
	cfgDir := t.TempDir()
	cfgPath := filepath.Join(cfgDir, "config.toml")
	if err := os.WriteFile(cfgPath, []byte("[ui]\ntemplate = \"from-config\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TG_TEMPLATE", "from-tg-template")
	t.Setenv("TG_UI_TEMPLATE", "")
	cfg, err := loadTemplateConfig(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Default != "from-tg-template" {
		t.Fatalf("Default = %q, want from-tg-template", cfg.Default)
	}

	t.Setenv("TG_UI_TEMPLATE", "from-ui-env")
	cfg, err = loadTemplateConfig(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Default != "from-ui-env" {
		t.Fatalf("Default = %q, want from-ui-env", cfg.Default)
	}
}

func TestTemplateUsesFieldDetectsLazyFetches(t *testing.T) {
	cmd, _ := newTestOutputCommand(t, templateConfig{Default: "default"}, "-T", `comments.len()`)
	if !templateUsesField(cmd, slotTicketView, "Ticket", "comments") {
		t.Fatal("expected comments to be detected as used")
	}
	if templateUsesField(cmd, slotTicketView, "Ticket", "pipelines") {
		t.Fatal("pipelines should not be marked used")
	}

	cmdDefault, _ := newTestOutputCommand(t, templateConfig{Default: "default"})
	if templateUsesField(cmdDefault, slotTicketView, "Ticket", "comments") {
		t.Fatal("default uncustomized template should not force comment fetch")
	}
}

func TestPipelineTemplateUniqueCommitPrefixes(t *testing.T) {
	pipelines := []app.Pipeline{
		{
			ID:        "pipe-1",
			Commit:    "abcdef1111111111",
			CreatedAt: "2026-11-01T10:00:00Z",
			Trigger:   map[string]any{"$type": "org.tangled.event.push", "ref": "master"},
			Workflows: []app.PipelineWorkflow{{Name: "test.yml", Status: "success"}},
		},
		{
			ID:        "pipe-2",
			Commit:    "abc9992222222222",
			CreatedAt: "2026-11-01T11:00:00Z",
			Trigger:   map[string]any{"$type": "org.tangled.event.push", "ref": "dev"},
			Workflows: []app.PipelineWorkflow{{Name: "test.yml", Status: "failed"}},
		},
	}
	cmd, out := newTestOutputCommand(t, templateConfig{Default: "default"}, "-T", `id ++ " " ++ commit.shortest().prefix() ++ " " ++ status.name() ++ " " ++ passed ++ "/" ++ total`)
	if err := output(cmd, pipelines, func([]app.Pipeline) { t.Fatal("human called") }); err != nil {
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
	cfg := templateConfig{
		Default: "compact",
		Formats: map[string]templateFormatDef{
			"compact": {Slots: map[string]string{"ticket_list": `id ++ " " ++ title`}},
		},
	}
	cmd, out := newTestOutputCommand(t, cfg)
	var writeErr error
	if err := output(cmd, app.PullDiffResult{Patch: "diff --git a/a b/a\n"}, func(diff app.PullDiffResult) {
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
	cmd, _ := newTestOutputCommand(t, templateConfig{Default: "default"}, "-T", `comment_count`)
	if !templateUsesField(cmd, slotTicketView, "Ticket", "comment_count") {
		t.Fatal("expected comment_count to be detected as used")
	}
}

func TestDeterministicColorPrecedence(t *testing.T) {
	cfgDir := t.TempDir()
	cfgPath := filepath.Join(cfgDir, "config.toml")
	if err := os.WriteFile(cfgPath, []byte("[colors]\nalpha = \"red\"\nbeta = \"blue\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := loadTemplateConfig(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	origTerm := isTerminal
	t.Cleanup(func() { isTerminal = origTerm })
	t.Setenv("NO_COLOR", "")
	t.Setenv("TERM", "xterm-256color")
	isTerminal = func(io.Writer) bool { return true }

	var first string
	for range 20 {
		cmd, out := newTestOutputCommand(t, cfg, "-T", `label("alpha beta", "x")`)
		if err := output(cmd, &app.DeletedRecordResult{Rkey: "1"}, func(*app.DeletedRecordResult) {}); err != nil {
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
	cmd, out := newTestOutputCommand(t, templateConfig{Default: "default"}, "-T", `user.did()`)
	if err := renderAuthLoginOutput(cmd, "did:plc:alice"); err != nil {
		t.Fatalf("renderAuthLoginOutput(-T) error = %v", err)
	}
	if out.String() != "did:plc:alice\n" {
		t.Fatalf("auth login -T output = %q, want did:plc:alice\\n", out.String())
	}

	cmdJSON, outJSON := newTestOutputCommand(t, templateConfig{Default: "default"}, "-T", "json")
	if err := renderAuthLoginOutput(cmdJSON, "did:plc:alice"); err != nil {
		t.Fatalf("renderAuthLoginOutput(-T json) error = %v", err)
	}
	if !strings.Contains(outJSON.String(), `"did": "did:plc:alice"`) {
		t.Fatalf("auth login -T json output = %q", outJSON.String())
	}
}

func runTestSubcommand(t *testing.T, sub *cobra.Command, cfg templateConfig, args ...string) (string, error) {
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
	err := root.ExecuteContext(withTemplateRuntime(context.Background(), templateRuntime{config: cfg}))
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

func (f *fakeWriteServices) TargetFromCWD(context.Context) (app.Target, error) {
	return app.Target{Handle: "aly.gg", Repo: "tg"}, nil
}

func (f *fakeWriteServices) CreateIssueWithInput(_ context.Context, _ app.CreateIssueInput) (*app.CreatedRecordResult, error) {
	f.issueCreates++
	return &app.CreatedRecordResult{
		Rkey: "42",
		URI:  "at://did:plc:aly/org.tangled.track.ticket/42",
		CID:  "bafyissue42",
	}, nil
}

func (f *fakeWriteServices) CommentIssue(_ context.Context, _ app.Target, _, _ string, _ ...app.CommentOptions) (*app.CreatedRecordResult, error) {
	f.issueComms++
	return &app.CreatedRecordResult{
		Rkey: "c7",
		URI:  "at://did:plc:aly/org.tangled.track.comment/c7",
		CID:  "bafycomm7",
	}, nil
}

func (*fakeWriteServices) ViewIssue(context.Context, app.Target, string, ...app.ViewOptions) (*app.ViewResult, error) {
	return &app.ViewResult{}, nil
}

func (*fakeWriteServices) ViewPull(context.Context, app.Target, string, ...app.ViewOptions) (*app.ViewResult, error) {
	return &app.ViewResult{}, nil
}

func (f *fakeWriteServices) EditIssue(_ context.Context, in app.EditTicketInput) (*app.UpdatedRecordResult, error) {
	f.issueEdits++
	return &app.UpdatedRecordResult{
		Rkey: in.Rkey,
		URI:  "at://did:plc:aly/org.tangled.track.ticket/" + in.Rkey,
		CID:  "bafyedit42",
	}, nil
}

func (f *fakeWriteServices) DeleteIssue(_ context.Context, _ app.Target, rkey string, _ ...string) (*app.TicketDeleteResult, error) {
	f.issueDeletes++
	return &app.TicketDeleteResult{
		Rkey: rkey,
		URI:  "at://did:plc:aly/org.tangled.track.ticket/" + rkey,
	}, nil
}

func (f *fakeWriteServices) CreatePull(_ context.Context, in app.CreatePullInput) (*app.PRCreateResult, error) {
	f.prCreates++
	return &app.PRCreateResult{
		PatchStatus: app.PatchSubmitted,
		URI:         "at://did:plc:aly/org.tangled.track.ticket/99",
		CID:         "bafypr99",
		Title:       in.Title,
		Base:        "master",
		Head:        "feat/templates",
	}, nil
}

func (f *fakeWriteServices) CommentPull(_ context.Context, _ app.Target, _, _ string, _ ...app.CommentOptions) (*app.CreatedRecordResult, error) {
	f.prComms++
	return &app.CreatedRecordResult{
		Rkey: "pc1",
		URI:  "at://did:plc:aly/org.tangled.track.comment/pc1",
		CID:  "bafyprcomm1",
	}, nil
}

func (f *fakeWriteServices) EditPull(_ context.Context, in app.EditTicketInput) (*app.UpdatedRecordResult, error) {
	f.prEdits++
	return &app.UpdatedRecordResult{
		Rkey: in.Rkey,
		URI:  "at://did:plc:aly/org.tangled.track.ticket/" + in.Rkey,
		CID:  "bafypredit99",
	}, nil
}

func (f *fakeWriteServices) UpdatePullRound(_ context.Context, in app.UpdatePullRoundInput) (*app.PRUpdateResult, error) {
	f.prUpdates++
	return &app.PRUpdateResult{
		Rkey:    in.Rkey,
		URI:     "at://did:plc:aly/org.tangled.track.patch/p2",
		CID:     "bafyprupdate99",
		Version: 1,
	}, nil
}

func (f *fakeWriteServices) DeletePull(_ context.Context, in app.DeletePullInput) (*app.TicketDeleteResult, error) {
	f.prDeletes++
	return &app.TicketDeleteResult{
		Rkey: in.Rkey,
		URI:  "at://did:plc:aly/org.tangled.track.ticket/" + in.Rkey,
	}, nil
}

func (f *fakeWriteServices) CreateRepo(_ context.Context, in app.CreateRepoInput) (*app.RepoCreateResult, error) {
	f.repoCreates++
	return &app.RepoCreateResult{
		Handle:        "alice.test",
		Name:          in.Name,
		URI:           "at://did:plc:alice/sh.tangled.repo/demo",
		DefaultBranch: "main",
	}, nil
}

func (f *fakeWriteServices) EditRepo(_ context.Context, _ app.Target, _ app.EditRepoInput) (*app.RepoEditResult, error) {
	f.repoEdits++
	return &app.RepoEditResult{
		URI: "at://did:plc:alice/sh.tangled.repo/demo",
	}, nil
}

func (f *fakeWriteServices) ForkRepoWithOptions(_ context.Context, in app.ForkRepoInput) (*app.RepoForkResult, error) {
	f.repoForks++
	name := in.Name
	if name == "" {
		name = in.Source.Repo
	}
	return &app.RepoForkResult{
		Handle: "alice.test",
		Name:   name,
		URI:    "at://did:plc:alice/sh.tangled.repo/" + name,
	}, nil
}

func (f *fakeWriteServices) CreateString(_ context.Context, _ app.CreateStringInput) (*app.CreatedRecordResult, error) {
	f.strCreates++
	return &app.CreatedRecordResult{
		Rkey: "s1",
		URI:  "at://did:plc:alice/sh.tangled.string/s1",
		CID:  "bafystr1",
	}, nil
}

func (f *fakeWriteServices) InspectDefaultRemote(context.Context) (*app.RepoDefaultRemoteResult, error) {
	return &app.RepoDefaultRemoteResult{Action: app.DefaultRemoteActionInspect}, nil
}

func (f *fakeWriteServices) SetDefaultRemote(_ context.Context, remote string) (*app.RepoDefaultRemoteResult, error) {
	f.repoDefaultSets++
	return &app.RepoDefaultRemoteResult{Action: app.DefaultRemoteActionSet, Remote: remote}, nil
}

func (f *fakeWriteServices) UnsetDefaultRemote(context.Context) (*app.RepoDefaultRemoteResult, error) {
	f.repoDefaultUnset++
	return &app.RepoDefaultRemoteResult{Action: app.DefaultRemoteActionUnset}, nil
}

func TestWriteTemplateMetadataForTicketCommands(t *testing.T) {
	defaultCfg := templateConfig{Default: "default"}
	svc := &fakeWriteServices{}

	out, err := runTestSubcommand(t, newIssueCreateCommand(svc), defaultCfg,
		"Bug title", "--body", "details", "-R", "aly.gg/tg",
		"-T", `action ++ "|" ++ kind ++ "|" ++ id ++ "|" ++ repo ++ "|" ++ url ++ "|" ++ name`)
	if err != nil {
		t.Fatalf("issue create error = %v", err)
	}
	if want := "created|issue|42|aly.gg/tg|https://tangled.org/aly.gg/tg/issues/42|Bug title\n"; out != want {
		t.Fatalf("issue create output = %q, want %q", out, want)
	}

	out, err = runTestSubcommand(t, newIssueCommentCommand(svc), defaultCfg,
		"42", "--body", "hi", "-R", "aly.gg/tg",
		"-T", `action ++ "|" ++ kind ++ "|" ++ id ++ "|" ++ repo ++ "|" ++ url`)
	if err != nil {
		t.Fatalf("issue comment error = %v", err)
	}
	if want := "created|comment|c7|aly.gg/tg|\n"; out != want {
		t.Fatalf("issue comment output = %q, want %q", out, want)
	}

	out, err = runTestSubcommand(t, newIssueEditCommand(svc), defaultCfg,
		"42", "--title", "Updated", "-R", "aly.gg/tg",
		"-T", `action ++ "|" ++ kind ++ "|" ++ id ++ "|" ++ repo ++ "|" ++ url`)
	if err != nil {
		t.Fatalf("issue edit error = %v", err)
	}
	if want := "edited|issue|42|aly.gg/tg|https://tangled.org/aly.gg/tg/issues/42\n"; out != want {
		t.Fatalf("issue edit output = %q, want %q", out, want)
	}

	out, err = runTestSubcommand(t, newPRCreateCommand(svc), defaultCfg,
		"--title", "Feat", "--body", "body", "-R", "aly.gg/tg",
		"-T", `action ++ "|" ++ kind ++ "|" ++ id ++ "|" ++ repo ++ "|" ++ url ++ "|" ++ name ++ "|" ++ branch`)
	if err != nil {
		t.Fatalf("pr create error = %v", err)
	}
	if want := "created|pull request|99|aly.gg/tg|https://tangled.org/aly.gg/tg/pulls/99|Feat|feat/templates\n"; out != want {
		t.Fatalf("pr create output = %q, want %q", out, want)
	}

	out, err = runTestSubcommand(t, newPRCommentCommand(svc), defaultCfg,
		"99", "--body", "lgtm", "-R", "aly.gg/tg",
		"-T", `action ++ "|" ++ kind ++ "|" ++ id ++ "|" ++ repo ++ "|" ++ url`)
	if err != nil {
		t.Fatalf("pr comment error = %v", err)
	}
	if want := "created|comment|pc1|aly.gg/tg|\n"; out != want {
		t.Fatalf("pr comment output = %q, want %q", out, want)
	}

	out, err = runTestSubcommand(t, newPREditCommand(svc), defaultCfg,
		"99", "--title", "Feat 2", "-R", "aly.gg/tg",
		"-T", `action ++ "|" ++ kind ++ "|" ++ id ++ "|" ++ repo ++ "|" ++ url`)
	if err != nil {
		t.Fatalf("pr edit error = %v", err)
	}
	if want := "edited|pull request|99|aly.gg/tg|https://tangled.org/aly.gg/tg/pulls/99\n"; out != want {
		t.Fatalf("pr edit output = %q, want %q", out, want)
	}

	out, err = runTestSubcommand(t, newPRUpdateCommand(svc), defaultCfg,
		"99", "-R", "aly.gg/tg",
		"-T", `action ++ "|" ++ kind ++ "|" ++ id ++ "|" ++ repo ++ "|" ++ url`)
	if err != nil {
		t.Fatalf("pr update error = %v", err)
	}
	if want := "updated|pull request|99|aly.gg/tg|https://tangled.org/aly.gg/tg/pulls/99\n"; out != want {
		t.Fatalf("pr update output = %q, want %q", out, want)
	}

	out, err = runTestSubcommand(t, newIssueDeleteCommand(svc), defaultCfg,
		"42", "--yes", "-R", "aly.gg/tg",
		"-T", `action ++ "|" ++ kind ++ "|" ++ id ++ "|" ++ repo ++ "|" ++ uri`)
	if err != nil {
		t.Fatalf("issue delete error = %v", err)
	}
	if want := "deleted|issue|42|aly.gg/tg|at://did:plc:aly/org.tangled.track.ticket/42\n"; out != want {
		t.Fatalf("issue delete output = %q, want %q", out, want)
	}

	out, err = runTestSubcommand(t, newPRDeleteCommand(svc), defaultCfg,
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
	defaultCfg := templateConfig{Default: "default"}
	svc := &fakeWriteServices{}

	out, err := runTestSubcommand(t, newRepoCreateCommand(svc.CreateRepo, "", "22", "https"), defaultCfg,
		"demo", "-T", `action ++ "|" ++ kind ++ "|" ++ repo ++ "|" ++ url ++ "|" ++ branch`)
	if err != nil {
		t.Fatalf("repo create error = %v", err)
	}
	if want := "created|repository|alice.test/demo|https://tangled.org/alice.test/demo|main\n"; out != want {
		t.Fatalf("repo create output = %q, want %q", out, want)
	}

	out, err = runTestSubcommand(t, newRepoForkCommand(svc), defaultCfg,
		"aly.gg/tg", "-T", `action ++ "|" ++ kind ++ "|" ++ repo ++ "|" ++ url`)
	if err != nil {
		t.Fatalf("repo fork error = %v", err)
	}
	if want := "forked|repository|alice.test/tg|https://tangled.org/alice.test/tg\n"; out != want {
		t.Fatalf("repo fork output = %q, want %q", out, want)
	}

	out, err = runTestSubcommand(t, newRepoEditCommand(svc), defaultCfg,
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
	out, err = runTestSubcommand(t, newStringCreateCommand(svc), defaultCfg,
		snippetFile, "-T", `action ++ "|" ++ kind ++ "|" ++ id ++ "|" ++ name ++ "|" ++ uri`)
	if err != nil {
		t.Fatalf("string create error = %v", err)
	}
	if want := "created|string|s1|note.txt|at://did:plc:alice/sh.tangled.string/s1\n"; out != want {
		t.Fatalf("string create output = %q, want %q", out, want)
	}

	cmd, buf := newTestOutputCommand(t, defaultCfg, "-T", `action ++ "|" ++ kind ++ "|" ++ id ++ "|" ++ repo ++ "|" ++ url ++ "|" ++ state`)
	setTemplateMeta(cmd, templateMeta{repo: "aly.gg/tg", isPull: true, writeKind: "pull request", writeAction: ticketStateAction("close", "closed")})
	if err := output(cmd, &app.StateResult{Rkey: "12", State: "closed", URI: "at://did:plc:aly/org.tangled.track.ticket/12"}, func(*app.StateResult) {}); err != nil {
		t.Fatalf("state result output error = %v", err)
	}
	if want := "closed|pull request|12|aly.gg/tg|https://tangled.org/aly.gg/tg/pulls/12|closed\n"; buf.String() != want {
		t.Fatalf("state result output = %q, want %q", buf.String(), want)
	}
}

func TestWriteTemplatePreflightBlocksMutationsOnTypeError(t *testing.T) {
	defaultCfg := templateConfig{Default: "default"}
	brokenNamedCfg := templateConfig{
		Default: "default",
		Formats: map[string]templateFormatDef{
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
		cfg   templateConfig
		args  []string
		count func() int
	}{
		{
			name:  "issue create inline typo",
			cmd:   func() *cobra.Command { return newIssueCreateCommand(svc) },
			cfg:   defaultCfg,
			args:  []string{"Bug", "--body", "desc", "-R", "aly.gg/tg", "-T", "nonexistent_field"},
			count: func() int { return svc.issueCreates },
		},
		{
			name:  "issue create broken named slot",
			cmd:   func() *cobra.Command { return newIssueCreateCommand(svc) },
			cfg:   brokenNamedCfg,
			args:  []string{"Bug", "--body", "desc", "-R", "aly.gg/tg", "-T", "broken"},
			count: func() int { return svc.issueCreates },
		},
		{
			name:  "issue comment inline typo",
			cmd:   func() *cobra.Command { return newIssueCommentCommand(svc) },
			cfg:   defaultCfg,
			args:  []string{"42", "--body", "hi", "-R", "aly.gg/tg", "-T", "nonexistent_field"},
			count: func() int { return svc.issueComms },
		},
		{
			name:  "issue edit broken named slot",
			cmd:   func() *cobra.Command { return newIssueEditCommand(svc) },
			cfg:   brokenNamedCfg,
			args:  []string{"42", "--title", "x", "-R", "aly.gg/tg", "-T", "broken"},
			count: func() int { return svc.issueEdits },
		},
		{
			name:  "pr create inline typo",
			cmd:   func() *cobra.Command { return newPRCreateCommand(svc) },
			cfg:   defaultCfg,
			args:  []string{"--title", "Feat", "--body", "b", "-R", "aly.gg/tg", "-T", "nonexistent_field"},
			count: func() int { return svc.prCreates },
		},
		{
			name:  "pr create broken named slot",
			cmd:   func() *cobra.Command { return newPRCreateCommand(svc) },
			cfg:   brokenNamedCfg,
			args:  []string{"--title", "Feat", "--body", "b", "-R", "aly.gg/tg", "-T", "broken"},
			count: func() int { return svc.prCreates },
		},
		{
			name:  "pr comment inline typo",
			cmd:   func() *cobra.Command { return newPRCommentCommand(svc) },
			cfg:   defaultCfg,
			args:  []string{"99", "--body", "hi", "-R", "aly.gg/tg", "-T", "nonexistent_field"},
			count: func() int { return svc.prComms },
		},
		{
			name:  "pr edit inline typo",
			cmd:   func() *cobra.Command { return newPREditCommand(svc) },
			cfg:   defaultCfg,
			args:  []string{"99", "--title", "x", "-R", "aly.gg/tg", "-T", "nonexistent_field"},
			count: func() int { return svc.prEdits },
		},
		{
			name:  "repo create inline typo",
			cmd:   func() *cobra.Command { return newRepoCreateCommand(svc.CreateRepo, "", "22", "https") },
			cfg:   defaultCfg,
			args:  []string{"demo", "-T", "nonexistent_field"},
			count: func() int { return svc.repoCreates },
		},
		{
			name:  "repo fork inline typo",
			cmd:   func() *cobra.Command { return newRepoForkCommand(svc) },
			cfg:   defaultCfg,
			args:  []string{"aly.gg/tg", "-T", "nonexistent_field"},
			count: func() int { return svc.repoForks },
		},
		{
			name:  "issue delete inline typo",
			cmd:   func() *cobra.Command { return newIssueDeleteCommand(svc) },
			cfg:   defaultCfg,
			args:  []string{"42", "--yes", "-R", "aly.gg/tg", "-T", "nonexistent_field"},
			count: func() int { return svc.issueDeletes },
		},
		{
			name:  "pr update inline typo",
			cmd:   func() *cobra.Command { return newPRUpdateCommand(svc) },
			cfg:   defaultCfg,
			args:  []string{"99", "-R", "aly.gg/tg", "-T", "nonexistent_field"},
			count: func() int { return svc.prUpdates },
		},
		{
			name:  "pr delete inline typo",
			cmd:   func() *cobra.Command { return newPRDeleteCommand(svc) },
			cfg:   defaultCfg,
			args:  []string{"99", "--yes", "-R", "aly.gg/tg", "-T", "nonexistent_field"},
			count: func() int { return svc.prDeletes },
		},
		{
			name:  "pr delete broken named slot",
			cmd:   func() *cobra.Command { return newPRDeleteCommand(svc) },
			cfg:   brokenNamedCfg,
			args:  []string{"99", "--yes", "-R", "aly.gg/tg", "-T", "broken"},
			count: func() int { return svc.prDeletes },
		},
		{
			name:  "repo edit inline typo",
			cmd:   func() *cobra.Command { return newRepoEditCommand(svc) },
			cfg:   defaultCfg,
			args:  []string{"alice.test/demo", "--description", "hi", "-T", "nonexistent_field"},
			count: func() int { return svc.repoEdits },
		},
		{
			name:  "string create inline typo",
			cmd:   func() *cobra.Command { return newStringCreateCommand(svc) },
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
		badCfg := templateConfig{Default: "default", LoadErr: errors.New("bad template config")}
		out, err := runTestSubcommand(t, newIssueCreateCommand(svc), badCfg, "Bug", "--body", "desc", "-R", "aly.gg/tg", "--json")
		if err != nil {
			t.Fatalf("issue create --json error = %v", err)
		}
		if svc.issueCreates != 1 || !strings.Contains(out, `"rkey": "42"`) {
			t.Fatalf("issueCreates=%d out=%q", svc.issueCreates, out)
		}
	})

	t.Run("dynamic preflight validates static JSON fields", func(t *testing.T) {
		badCmd, _ := newTestOutputCommand(t, defaultCfg, "-T", "typo_field")
		if err := preflightDynamicTemplate(badCmd, &app.PipelineCancelResult{}); err == nil || !strings.Contains(err.Error(), "typo_field") {
			t.Fatalf("preflightDynamicTemplate(bad) = %v, want unknown field error", err)
		}
		goodCmd, _ := newTestOutputCommand(t, defaultCfg, "-T", "pipeline")
		if err := preflightDynamicTemplate(goodCmd, &app.PipelineCancelResult{}); err != nil {
			t.Fatalf("preflightDynamicTemplate(good) = %v", err)
		}
		goodSetupGit, _ := newTestOutputCommand(t, defaultCfg, "-T", "knot")
		if err := preflightDynamicTemplate(goodSetupGit, &app.AuthSetupGitResult{}); err != nil {
			t.Fatalf("preflightDynamicTemplate(AuthSetupGitResult) = %v", err)
		}
		_, err := runTestSubcommand(t, newAuthSetupGitCommand(nil, "", false), defaultCfg, "-T", "typo_field")
		if err == nil || !strings.Contains(err.Error(), "typo_field") {
			t.Fatalf("auth setup-git invalid -T error = %v, want preflight unknown field error", err)
		}
		_, err = runTestSubcommand(t, newAPICommand(nil), defaultCfg, "-X", "post", "org.tangled.example.doSomething", "-T", "typo_field")
		if err == nil || !strings.Contains(err.Error(), "typo_field") {
			t.Fatalf("api -X post invalid -T error = %v, want preflight unknown field error", err)
		}
		_, err = runTestSubcommand(t, newRepoSetDefaultCommandWith(svc), defaultCfg, "upstream", "-T", "typo_field")
		if err == nil || !strings.Contains(err.Error(), "typo_field") || svc.repoDefaultSets != 0 {
			t.Fatalf("repo set-default set invalid -T err=%v calls=%d", err, svc.repoDefaultSets)
		}
		_, err = runTestSubcommand(t, newRepoSetDefaultCommandWith(svc), defaultCfg, "--unset", "-T", "typo_field")
		if err == nil || !strings.Contains(err.Error(), "typo_field") || svc.repoDefaultUnset != 0 {
			t.Fatalf("repo set-default unset invalid -T err=%v calls=%d", err, svc.repoDefaultUnset)
		}
		var repoFlag string
		_, err = runTestSubcommand(t, newRepoCollaboratorsAddCommand(nil, &repoFlag), defaultCfg, "alice.test", "aly.gg/tg", "-T", "typo_field")
		if err == nil || !strings.Contains(err.Error(), "typo_field") {
			t.Fatalf("repo collaborators add invalid -T err=%v", err)
		}
		_, err = runTestSubcommand(t, newRepoCollaboratorsRemoveCommand(nil, &repoFlag), defaultCfg, "alice.test", "aly.gg/tg", "-T", "typo_field")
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
		cmd, buf := newTestOutputCommand(t, templateConfig{Default: "default"}, "-T", expr)
		cmd.SetContext(withTemplateRuntime(cmd.Context(), templateRuntime{
			config: templateConfig{Default: "default"},
			webURL: rawBase,
		}))
		return cmd, buf
	}

	t.Run("ticket list and view including nested pipelines", func(t *testing.T) {
		cmd, buf := newWebURLCmd(t, `url`)
		setTemplateMeta(cmd, templateMeta{repo: "aly.gg/tg"})
		if err := output(cmd, &app.ItemListResult{Items: []app.Item{{Rkey: "42", Title: "Bug"}}}, func(*app.ItemListResult) {}); err != nil {
			t.Fatal(err)
		}
		if got, want := buf.String(), wantBase+"/aly.gg/tg/issues/42\n"; got != want {
			t.Fatalf("ticket list url = %q, want %q", got, want)
		}

		cmd, buf = newWebURLCmd(t, `url ++ "|" ++ pipelines.map(|p| p.url()).join(",")`)
		setTemplateMeta(cmd, templateMeta{repo: "aly.gg/tg", isPull: true})
		if err := output(cmd, &app.ViewResult{
			Rkey: "160", Title: "Templates", SourceBranch: "feat", TargetBranch: "master",
			Pipelines: []app.Pipeline{{ID: "pipe1", Commit: "abcdef1234567890"}},
		}, func(*app.ViewResult) {}); err != nil {
			t.Fatal(err)
		}
		if got, want := buf.String(), wantBase+"/aly.gg/tg/pulls/160|"+wantBase+"/aly.gg/tg/pipelines/pipe1\n"; got != want {
			t.Fatalf("ticket view url = %q, want %q", got, want)
		}
	})

	t.Run("repo and pipeline slots", func(t *testing.T) {
		cmd, buf := newWebURLCmd(t, `url`)
		if err := output(cmd, &app.RepoItem{Author: "aly.gg", Name: "tg"}, func(*app.RepoItem) {}); err != nil {
			t.Fatal(err)
		}
		if got, want := buf.String(), wantBase+"/aly.gg/tg\n"; got != want {
			t.Fatalf("repo view url = %q, want %q", got, want)
		}

		cmd, buf = newWebURLCmd(t, `url`)
		setTemplateMeta(cmd, templateMeta{repo: "aly.gg/tg"})
		if err := output(cmd, []app.Pipeline{{ID: "pipe2", Commit: "1234567890abcdef"}}, func([]app.Pipeline) {}); err != nil {
			t.Fatal(err)
		}
		if got, want := buf.String(), wantBase+"/aly.gg/tg/pipelines/pipe2\n"; got != want {
			t.Fatalf("pipeline list url = %q, want %q", got, want)
		}
	})

	t.Run("write results", func(t *testing.T) {
		cmd, buf := newWebURLCmd(t, `url`)
		setTemplateMeta(cmd, templateMeta{repo: "aly.gg/tg", writeKind: "issue", writeAction: "created"})
		if err := output(cmd, &app.CreatedRecordResult{Rkey: "7", URI: "at://did:plc:aly/org.tangled.track.ticket/7"}, func(*app.CreatedRecordResult) {}); err != nil {
			t.Fatal(err)
		}
		if got, want := buf.String(), wantBase+"/aly.gg/tg/issues/7\n"; got != want {
			t.Fatalf("issue create url = %q, want %q", got, want)
		}

		cmd, buf = newWebURLCmd(t, `url`)
		setTemplateMeta(cmd, templateMeta{repo: "aly.gg/tg", isPull: true, writeKind: "pull request", writeAction: "created"})
		if err := output(cmd, &app.PRCreateResult{URI: "at://did:plc:aly/org.tangled.track.ticket/160", Title: "PR", Head: "feat"}, func(*app.PRCreateResult) {}); err != nil {
			t.Fatal(err)
		}
		if got, want := buf.String(), wantBase+"/aly.gg/tg/pulls/160\n"; got != want {
			t.Fatalf("pr create url = %q, want %q", got, want)
		}

		cmd, buf = newWebURLCmd(t, `url`)
		if err := output(cmd, &app.RepoCreateResult{Handle: "aly.gg", Name: "tg"}, func(*app.RepoCreateResult) {}); err != nil {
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
				captured = templateRuntimeFromContext(cmd.Context()).webURL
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

type fakeSecretPreflightService struct {
	targetCalls int
	addCalls    int
	deleteCalls int
}

func (f *fakeSecretPreflightService) TargetFromCWD(context.Context) (app.Target, error) {
	f.targetCalls++
	return app.Target{Handle: "aly.gg", Repo: "tg"}, nil
}

func (f *fakeSecretPreflightService) AddSecret(context.Context, app.Target, string, string) (*app.SecretAddResult, error) {
	f.addCalls++
	return &app.SecretAddResult{Key: "FAKE_KEY"}, nil
}

func (f *fakeSecretPreflightService) DeleteSecret(context.Context, app.Target, string) (*app.SecretDeleteResult, error) {
	f.deleteCalls++
	return &app.SecretDeleteResult{Key: "FAKE_KEY"}, nil
}

type failOnReadReader struct {
	reads int
}

func (r *failOnReadReader) Read([]byte) (int, error) {
	r.reads++
	return 0, errors.New("stdin must not be read when template preflight fails")
}

func TestSecretMutationsPreflightBeforeInputOrWrite(t *testing.T) {
	t.Run("secret add rejects bad -T before reading stdin or calling AddSecret", func(t *testing.T) {
		svc := &fakeSecretPreflightService{}
		cmd := newSecretAddCommand(svc)
		cmd.Flags().Bool("json", false, "")
		cmd.Flags().Bool("markdown", false, "")
		cmd.Flags().StringP("template", "T", "", "")
		cmd.SetContext(withTemplateRuntime(context.Background(), templateRuntime{config: templateConfig{Default: "default"}}))
		in := &failOnReadReader{}
		cmd.SetIn(in)
		cmd.SetOut(&bytes.Buffer{})
		cmd.SetErr(&bytes.Buffer{})
		cmd.SetArgs([]string{"-R", "aly.gg/tg", "-T", "no_such_field", "FAKE_KEY"})

		err := cmd.Execute()
		if err == nil || !strings.Contains(err.Error(), "no_such_field") {
			t.Fatalf("secret add bad -T error = %v, want no_such_field", err)
		}
		if in.reads != 0 {
			t.Fatalf("stdin reads = %d, want 0", in.reads)
		}
		if svc.targetCalls != 0 || svc.addCalls != 0 {
			t.Fatalf("secret add service calls = (target=%d, add=%d), want (0, 0)", svc.targetCalls, svc.addCalls)
		}
	})

	t.Run("secret add renders valid -T template with fake service", func(t *testing.T) {
		svc := &fakeSecretPreflightService{}
		cmd := newSecretAddCommand(svc)
		cmd.Flags().Bool("json", false, "")
		cmd.Flags().Bool("markdown", false, "")
		cmd.Flags().StringP("template", "T", "", "")
		cmd.SetContext(withTemplateRuntime(context.Background(), templateRuntime{config: templateConfig{Default: "default"}}))
		var out bytes.Buffer
		cmd.SetIn(strings.NewReader("fake-value\n"))
		cmd.SetOut(&out)
		cmd.SetErr(&bytes.Buffer{})
		cmd.SetArgs([]string{"-R", "aly.gg/tg", "-T", `key`, "FAKE_KEY"})

		if err := cmd.Execute(); err != nil {
			t.Fatalf("secret add valid -T error = %v", err)
		}
		if svc.addCalls != 1 || out.String() != "FAKE_KEY\n" {
			t.Fatalf("secret add valid -T = (calls=%d, out=%q), want (1, \"FAKE_KEY\\n\")", svc.addCalls, out.String())
		}
	})

	t.Run("secret delete rejects bad -T before calling DeleteSecret", func(t *testing.T) {
		svc := &fakeSecretPreflightService{}
		cmd := newSecretDeleteCommand(svc)
		cmd.Flags().Bool("json", false, "")
		cmd.Flags().Bool("markdown", false, "")
		cmd.Flags().StringP("template", "T", "", "")
		cmd.SetContext(withTemplateRuntime(context.Background(), templateRuntime{config: templateConfig{Default: "default"}}))
		cmd.SetOut(&bytes.Buffer{})
		cmd.SetErr(&bytes.Buffer{})
		cmd.SetArgs([]string{"-R", "aly.gg/tg", "-T", "no_such_field", "FAKE_KEY"})

		err := cmd.Execute()
		if err == nil || !strings.Contains(err.Error(), "no_such_field") {
			t.Fatalf("secret delete bad -T error = %v, want no_such_field", err)
		}
		if svc.targetCalls != 0 || svc.deleteCalls != 0 {
			t.Fatalf("secret delete service calls = (target=%d, delete=%d), want (0, 0)", svc.targetCalls, svc.deleteCalls)
		}
	})
}

type fakeTicketLabelService struct {
	issueCalls int
	pullCalls  int
}

func (f *fakeTicketLabelService) TargetFromCWD(context.Context) (app.Target, error) {
	return app.Target{Handle: "aly.gg", Repo: "tg"}, nil
}

func (*fakeTicketLabelService) ViewIssue(context.Context, app.Target, string, ...app.ViewOptions) (*app.ViewResult, error) {
	return &app.ViewResult{}, nil
}

func (*fakeTicketLabelService) ViewPull(context.Context, app.Target, string, ...app.ViewOptions) (*app.ViewResult, error) {
	return &app.ViewResult{}, nil
}

func (f *fakeTicketLabelService) EditIssue(context.Context, app.EditTicketInput) (*app.UpdatedRecordResult, error) {
	f.issueCalls++
	return &app.UpdatedRecordResult{Rkey: "12", URI: "at://did:plc:aly/sh.tangled.repo.issue/12", CID: "bafycid"}, nil
}

func (f *fakeTicketLabelService) EditPull(context.Context, app.EditTicketInput) (*app.UpdatedRecordResult, error) {
	f.pullCalls++
	return &app.UpdatedRecordResult{Rkey: "160", URI: "at://did:plc:aly/sh.tangled.repo.pull/160", CID: "bafycid"}, nil
}

func TestTicketLabelPreflightAndWriteMetadata(t *testing.T) {
	run := func(t *testing.T, cmd *cobra.Command, args []string) (string, error) {
		t.Helper()
		cmd.Flags().Bool("json", false, "")
		cmd.Flags().Bool("markdown", false, "")
		cmd.Flags().StringP("template", "T", "", "")
		cmd.SetContext(withTemplateRuntime(context.Background(), templateRuntime{config: templateConfig{Default: "default"}}))
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&bytes.Buffer{})
		cmd.SetArgs(args)
		err := cmd.Execute()
		return out.String(), err
	}

	t.Run("issue label preflight rejects bad -T before EditIssue", func(t *testing.T) {
		svc := &fakeTicketLabelService{}
		_, err := run(t, newIssueLabelCommand(svc), []string{"-R", "aly.gg/tg", "-T", "bogus_field", "12", "bug"})
		if err == nil || !strings.Contains(err.Error(), "bogus_field") {
			t.Fatalf("issue label bad -T error = %v, want bogus_field", err)
		}
		if svc.issueCalls != 0 {
			t.Fatalf("EditIssue calls = %d, want 0", svc.issueCalls)
		}
	})

	t.Run("issue label populates write metadata", func(t *testing.T) {
		svc := &fakeTicketLabelService{}
		out, err := run(t, newIssueLabelCommand(svc), []string{"-R", "aly.gg/tg", "-T", `kind ++ "|" ++ action ++ "|" ++ repo ++ "|" ++ id.key()`, "12", "bug"})
		if err != nil {
			t.Fatalf("issue label valid -T error = %v", err)
		}
		if svc.issueCalls != 1 || out != "issue|edited|aly.gg/tg|12\n" {
			t.Fatalf("issue label output = %q (calls=%d), want issue|edited|aly.gg/tg|12", out, svc.issueCalls)
		}
	})

	t.Run("pr label preflight and write metadata", func(t *testing.T) {
		svc := &fakeTicketLabelService{}
		if _, err := run(t, newPRLabelCommand(svc), []string{"-R", "aly.gg/tg", "-T", "bogus_field", "160", "enhancement"}); err == nil || !strings.Contains(err.Error(), "bogus_field") {
			t.Fatalf("pr label bad -T error = %v, want bogus_field", err)
		}
		if svc.pullCalls != 0 {
			t.Fatalf("EditPull calls after bad -T = %d, want 0", svc.pullCalls)
		}
		out, err := run(t, newPRLabelCommand(svc), []string{"-R", "aly.gg/tg", "-T", `kind ++ "|" ++ action ++ "|" ++ repo ++ "|" ++ id.key()`, "160", "enhancement"})
		if err != nil {
			t.Fatalf("pr label valid -T error = %v", err)
		}
		if svc.pullCalls != 1 || out != "pull request|edited|aly.gg/tg|160\n" {
			t.Fatalf("pr label output = %q (calls=%d), want pull request|edited|aly.gg/tg|160", out, svc.pullCalls)
		}
	})
}

func TestSharedColorsAndTerminalFlagsInTemplates(t *testing.T) {
	origTerm := isTerminal
	prevTermCfg := getTerminalConfig()
	t.Cleanup(func() {
		isTerminal = origTerm
		setTerminalConfig(prevTermCfg)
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

	loaded, err := loadConfig(flagSettings{ConfigPath: cfgPath, ConfigSet: true})
	if err != nil {
		t.Fatalf("loadConfig shared [colors] error = %v", err)
	}
	setTerminalConfig(loaded.UI)
	isTerminal = func(io.Writer) bool { return false }
	t.Setenv("NO_COLOR", "1")

	cmd, out := newTestOutputCommand(t, loaded.Templates, "-T", `label("id", "42") ++ " " ++ label("urgent", "HOT") ++ " " ++ hyperlink("https://tangled.org/aly.gg/tg", "tg")`)
	if outErr := output(cmd, &app.DeletedRecordResult{Rkey: "1"}, func(*app.DeletedRecordResult) {}); outErr != nil {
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
	isTerminal = func(io.Writer) bool { return true }
	t.Setenv("NO_COLOR", "")
	t.Setenv("TERM", "xterm-256color")
	setTerminalConfig(terminalConfig{Color: colorNever, Hyperlinks: hyperlinksNever})

	cmdNever, outNever := newTestOutputCommand(t, loaded.Templates, "-T", `label("urgent", "HOT") ++ " " ++ hyperlink("https://tangled.org/aly.gg/tg", "tg")`)
	if outErr := output(cmdNever, &app.DeletedRecordResult{Rkey: "1"}, func(*app.DeletedRecordResult) {}); outErr != nil {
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

func (f *fakeLabelDefinitionService) TargetFromCWD(context.Context) (app.Target, error) {
	return app.Target{Handle: "aly.gg", Repo: "tg"}, nil
}

func (f *fakeLabelDefinitionService) CreateLabel(context.Context, app.CreateLabelInput) (*app.LabelMutationResult, error) {
	f.createCalls++
	return &app.LabelMutationResult{Key: "needs-review", Name: "Needs Review", URI: "at://did:plc:aly/org.tangled.label.definition/needs-review", CID: "bafycid"}, nil
}

func (f *fakeLabelDefinitionService) EditLabel(context.Context, app.EditLabelInput) (*app.LabelMutationResult, error) {
	f.editCalls++
	return &app.LabelMutationResult{Key: "needs-review", Name: "Review", URI: "at://did:plc:aly/org.tangled.label.definition/needs-review", CID: "bafycid2"}, nil
}

func (f *fakeLabelDefinitionService) DeleteLabel(context.Context, app.DeleteLabelInput) (*app.LabelDeleteResult, error) {
	f.deleteCalls++
	return &app.LabelDeleteResult{Key: "needs-review", Name: "Review", URI: "at://did:plc:aly/org.tangled.label.definition/needs-review"}, nil
}

func executeTemplateTestCmd(cmd *cobra.Command, args []string) (string, error) {
	cmd.Flags().Bool("json", false, "")
	cmd.Flags().Bool("markdown", false, "")
	cmd.Flags().StringP("template", "T", "", "")
	cmd.SetContext(withTemplateRuntime(context.Background(), templateRuntime{config: templateConfig{Default: "default"}}))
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
		if _, err := executeTemplateTestCmd(newLabelCreateCommand(svc), []string{"-R", "aly.gg/tg", "-T", "no_such_field", "Needs Review"}); err == nil || !strings.Contains(err.Error(), "no_such_field") {
			t.Fatalf("label create bad -T error = %v, want no_such_field", err)
		}
		if svc.createCalls != 0 {
			t.Fatalf("CreateLabel calls after bad -T = %d, want 0", svc.createCalls)
		}
		out, err := executeTemplateTestCmd(newLabelCreateCommand(svc), []string{"-R", "aly.gg/tg", "-T", `key ++ ":" ++ name`, "Needs Review"})
		if err != nil || svc.createCalls != 1 || out != "needs-review:Needs Review\n" {
			t.Fatalf("label create valid -T = (out=%q, calls=%d, err=%v)", out, svc.createCalls, err)
		}
	})

	t.Run("label edit preflight and valid template", func(t *testing.T) {
		svc := &fakeLabelDefinitionService{}
		if _, err := executeTemplateTestCmd(newLabelEditCommand(svc), []string{"-R", "aly.gg/tg", "-T", "no_such_field", "--name", "Review", "needs-review"}); err == nil || !strings.Contains(err.Error(), "no_such_field") {
			t.Fatalf("label edit bad -T error = %v, want no_such_field", err)
		}
		if svc.editCalls != 0 {
			t.Fatalf("EditLabel calls after bad -T = %d, want 0", svc.editCalls)
		}
		out, err := executeTemplateTestCmd(newLabelEditCommand(svc), []string{"-R", "aly.gg/tg", "-T", `key ++ ":" ++ name`, "--name", "Review", "needs-review"})
		if err != nil || svc.editCalls != 1 || out != "needs-review:Review\n" {
			t.Fatalf("label edit valid -T = (out=%q, calls=%d, err=%v)", out, svc.editCalls, err)
		}
	})

	t.Run("label delete preflight and valid template", func(t *testing.T) {
		svc := &fakeLabelDefinitionService{}
		if _, err := executeTemplateTestCmd(newLabelDeleteCommand(svc), []string{"-R", "aly.gg/tg", "-T", "no_such_field", "needs-review"}); err == nil || !strings.Contains(err.Error(), "no_such_field") {
			t.Fatalf("label delete bad -T error = %v, want no_such_field", err)
		}
		if svc.deleteCalls != 0 {
			t.Fatalf("DeleteLabel calls after bad -T = %d, want 0", svc.deleteCalls)
		}
		out, err := executeTemplateTestCmd(newLabelDeleteCommand(svc), []string{"-R", "aly.gg/tg", "-T", `key ++ ":" ++ name`, "needs-review"})
		if err != nil || svc.deleteCalls != 1 || out != "needs-review:Review\n" {
			t.Fatalf("label delete valid -T = (out=%q, calls=%d, err=%v)", out, svc.deleteCalls, err)
		}
	})
}

type fakePRCommentPinService struct {
	calls int
}

func (f *fakePRCommentPinService) TargetFromCWD(context.Context) (app.Target, error) {
	return app.Target{Handle: "aly.gg", Repo: "tg"}, nil
}

func (f *fakePRCommentPinService) PinPullComment(context.Context, app.PinPullCommentInput) (*app.UpdatedRecordResult, error) {
	f.calls++
	return &app.UpdatedRecordResult{Rkey: "c1", URI: "at://did:plc:aly/sh.tangled.repo.pull.comment/c1", CID: "bafycid"}, nil
}

func TestPRCommentPinPreflightAndWriteMetadata(t *testing.T) {
	svc := &fakePRCommentPinService{}
	if _, err := executeTemplateTestCmd(newPRCommentPinCommand(svc), []string{"-R", "aly.gg/tg", "-T", "bogus_field", "--unpin", "c1"}); err == nil || !strings.Contains(err.Error(), "bogus_field") {
		t.Fatalf("pr comment-pin bad -T error = %v, want bogus_field", err)
	}
	if svc.calls != 0 {
		t.Fatalf("PinPullComment calls after bad -T = %d, want 0", svc.calls)
	}
	out, err := executeTemplateTestCmd(newPRCommentPinCommand(svc), []string{"-R", "aly.gg/tg", "-T", `kind ++ "|" ++ action ++ "|" ++ repo ++ "|" ++ id.key()`, "--unpin", "c1"})
	if err != nil || svc.calls != 1 || out != "comment|unpinned|aly.gg/tg|c1\n" {
		t.Fatalf("pr comment-pin valid -T = (out=%q, calls=%d, err=%v)", out, svc.calls, err)
	}
}
