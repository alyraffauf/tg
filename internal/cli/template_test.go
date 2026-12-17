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
