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

type fakeSecretService struct {
	cwdTarget  app.Target
	cwdErr     error
	listResult *app.SecretListResult
	listErr    error
	listTarget app.Target
	addTarget  app.Target
	addKey     string
	addValue   string
	addErr     error
	deleteTgt  app.Target
	deleteKey  string
	deleteErr  error
}

func (f *fakeSecretService) TargetFromCWD(context.Context) (app.Target, error) {
	return f.cwdTarget, f.cwdErr
}

func (f *fakeSecretService) ListSecrets(_ context.Context, target app.Target) (*app.SecretListResult, error) {
	f.listTarget = target
	return f.listResult, f.listErr
}

func (f *fakeSecretService) AddSecret(_ context.Context, target app.Target, key, value string) (*app.SecretAddResult, error) {
	f.addTarget = target
	f.addKey = key
	f.addValue = value
	if f.addErr != nil {
		return nil, f.addErr
	}
	return &app.SecretAddResult{Key: key, Added: true}, nil
}

func (f *fakeSecretService) DeleteSecret(_ context.Context, target app.Target, key string) (*app.SecretDeleteResult, error) {
	f.deleteTgt = target
	f.deleteKey = key
	if f.deleteErr != nil {
		return nil, f.deleteErr
	}
	return &app.SecretDeleteResult{Key: key, Deleted: true}, nil
}

func wrapSecretCommand(sub *cobra.Command) *cobra.Command {
	root := &cobra.Command{Use: "tg", SilenceErrors: true, SilenceUsage: true}
	root.PersistentFlags().Bool("json", false, "")
	root.PersistentFlags().Bool("markdown", false, "")
	root.AddCommand(sub)
	return root
}

func TestSecretRootCommandsAndAliases(t *testing.T) {
	root := NewRoot(&app.Service{})
	for _, path := range [][]string{
		{"secret", "list"},
		{"secret", "ls"},
		{"secret", "add"},
		{"secret", "delete"},
		{"secret", "rm"},
	} {
		cmd, _, err := root.Find(path)
		if err != nil {
			t.Fatalf("Find(%v) error = %v", path, err)
		}
		if cmd == nil {
			t.Fatalf("Find(%v) returned nil command", path)
		}
	}
}

func TestSecretListFormatsAndTargetModes(t *testing.T) {
	items := []app.SecretItem{{
		Key:       "DEPLOY_TOKEN",
		CreatedAt: "2026-12-01T00:00:00Z",
		CreatedBy: app.Author{DID: "did:plc:alice", Handle: "alice.test"},
	}}

	t.Run("positional repo plain output", func(t *testing.T) {
		svc := &fakeSecretService{listResult: &app.SecretListResult{Items: items}}
		root := wrapSecretCommand(newSecretListCommand(svc))
		var stdout, stderr bytes.Buffer
		root.SetOut(&stdout)
		root.SetErr(&stderr)
		root.SetArgs([]string{"list", "owner.test/repo"})
		if err := root.Execute(); err != nil {
			t.Fatalf("Execute() error = %v", err)
		}
		if svc.listTarget.String() != "owner.test/repo" {
			t.Fatalf("target = %q", svc.listTarget.String())
		}
		out := stdout.String()
		if !strings.Contains(out, "DEPLOY_TOKEN") || !strings.Contains(out, "alice.test") || !strings.Contains(out, shortDate(items[0].CreatedAt)) {
			t.Fatalf("stdout = %q", out)
		}
	})

	t.Run("flag repo json output", func(t *testing.T) {
		svc := &fakeSecretService{listResult: &app.SecretListResult{Items: items}}
		root := wrapSecretCommand(newSecretListCommand(svc))
		var stdout bytes.Buffer
		root.SetOut(&stdout)
		root.SetArgs([]string{"list", "--repo", "owner.test/repo", "--json"})
		if err := root.Execute(); err != nil {
			t.Fatalf("Execute() error = %v", err)
		}
		var decoded app.SecretListResult
		if err := json.Unmarshal(stdout.Bytes(), &decoded); err != nil {
			t.Fatalf("json.Unmarshal() error = %v; stdout=%q", err, stdout.String())
		}
		if len(decoded.Items) != 1 || decoded.Items[0].Key != "DEPLOY_TOKEN" {
			t.Fatalf("decoded = %+v", decoded)
		}
	})

	t.Run("markdown output", func(t *testing.T) {
		svc := &fakeSecretService{
			cwdTarget:  app.Target{Handle: "owner.test", Repo: "repo"},
			listResult: &app.SecretListResult{Items: items},
		}
		root := wrapSecretCommand(newSecretListCommand(svc))
		var stdout bytes.Buffer
		root.SetOut(&stdout)
		root.SetArgs([]string{"list", "--markdown"})
		if err := root.Execute(); err != nil {
			t.Fatalf("Execute() error = %v", err)
		}
		out := stdout.String()
		if !strings.Contains(out, "`DEPLOY_TOKEN`") || !strings.Contains(out, "alice.test") {
			t.Fatalf("markdown = %q", out)
		}
	})

	t.Run("empty markdown and plain output", func(t *testing.T) {
		svc := &fakeSecretService{
			cwdTarget:  app.Target{Handle: "owner.test", Repo: "repo"},
			listResult: &app.SecretListResult{Items: []app.SecretItem{}},
		}
		root := wrapSecretCommand(newSecretListCommand(svc))
		var stdout bytes.Buffer
		root.SetOut(&stdout)
		root.SetArgs([]string{"list", "--markdown"})
		if err := root.Execute(); err != nil {
			t.Fatalf("Execute() error = %v", err)
		}
		if stdout.String() != "_No secrets found._\n" {
			t.Fatalf("empty markdown = %q", stdout.String())
		}

		stdout.Reset()
		root = wrapSecretCommand(newSecretListCommand(svc))
		root.SetOut(&stdout)
		root.SetArgs([]string{"list"})
		if err := root.Execute(); err != nil {
			t.Fatalf("Execute() error = %v", err)
		}
		if !strings.Contains(stdout.String(), "No secrets found.") {
			t.Fatalf("empty plain = %q", stdout.String())
		}
	})

	t.Run("rejects both repo flag and positional arg", func(t *testing.T) {
		svc := &fakeSecretService{}
		root := wrapSecretCommand(newSecretListCommand(svc))
		root.SetArgs([]string{"list", "--repo", "owner.test/repo", "other.test/repo"})
		if err := root.Execute(); err == nil || !strings.Contains(err.Error(), "cannot specify both") {
			t.Fatalf("error = %v", err)
		}
	})

	t.Run("interactive rendering sanitizes escape sequences and falls back to DID", func(t *testing.T) {
		originalIsTerminal := isTerminal
		originalTerminalWidth := terminalWidth
		t.Cleanup(func() {
			isTerminal = originalIsTerminal
			terminalWidth = originalTerminalWidth
		})
		isTerminal = func(io.Writer) bool { return true }
		terminalWidth = func(io.Writer) int { return 100 }
		t.Setenv("NO_COLOR", "1")

		var out bytes.Buffer
		renderSecretList(&out, []app.SecretItem{{
			Key:       "DEPLOY_\x1b[31mTOKEN",
			CreatedAt: "2026-12-01T12:00:00Z",
			CreatedBy: app.Author{DID: "did:plc:alice"},
		}})
		rendered := out.String()
		if strings.Contains(rendered, "\x1b") {
			t.Fatalf("interactive output retained escape sequence: %q", rendered)
		}
		if !strings.Contains(rendered, "did:plc:alice") || !strings.Contains(rendered, "1 secret") {
			t.Fatalf("interactive output = %q", rendered)
		}
	})
}

func TestSecretAddPipedStdinHandling(t *testing.T) {
	originalIsTerminalInput := isTerminalInput
	t.Cleanup(func() { isTerminalInput = originalIsTerminalInput })
	isTerminalInput = func(io.Reader) bool { return false }

	maxVal := strings.Repeat("a", app.MaxSecretValueBytes)
	tests := []struct {
		name      string
		stdin     string
		wantValue string
		wantErr   string
	}{
		{name: "strips trailing LF", stdin: "my-token\n", wantValue: "my-token"},
		{name: "strips trailing CRLF", stdin: "my-token\r\n", wantValue: "my-token"},
		{name: "preserves no trailing newline", stdin: "my-token", wantValue: "my-token"},
		{name: "strips only one trailing newline", stdin: "line1\nline2\n\n", wantValue: "line1\nline2\n"},
		{name: "preserves surrounding spaces", stdin: "  spaced  \n", wantValue: "  spaced  "},
		{name: "accepts max bytes with CRLF", stdin: maxVal + "\r\n", wantValue: maxVal},
		{name: "rejects empty stdin", stdin: "", wantErr: "cannot be empty"},
		{name: "rejects newline-only stdin", stdin: "\n", wantErr: "cannot be empty"},
		{name: "rejects invalid utf8", stdin: string([]byte{0xff, 0xfe, 'a'}), wantErr: "valid UTF-8"},
		{name: "rejects oversized payload", stdin: strings.Repeat("a", app.MaxSecretValueBytes+1), wantErr: "exceeds maximum length"},
		{name: "rejects oversized multibyte utf8 cleanly as length error", stdin: strings.Repeat("a", app.MaxSecretValueBytes-1) + "🎉", wantErr: "exceeds maximum length"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			svc := &fakeSecretService{cwdTarget: app.Target{Handle: "owner.test", Repo: "repo"}}
			root := wrapSecretCommand(newSecretAddCommand(svc))
			var stdout, stderr bytes.Buffer
			root.SetIn(strings.NewReader(tc.stdin))
			root.SetOut(&stdout)
			root.SetErr(&stderr)
			root.SetArgs([]string{"add", "DEPLOY_TOKEN"})
			err := root.Execute()
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("error = %v, want substring %q", err, tc.wantErr)
				}
				if svc.addKey != "" {
					t.Fatalf("AddSecret called unexpectedly with key %q", svc.addKey)
				}
				return
			}
			if err != nil {
				t.Fatalf("Execute() error = %v", err)
			}
			if svc.addKey != "DEPLOY_TOKEN" || svc.addValue != tc.wantValue {
				t.Fatalf("AddSecret(%q, %q), want (%q, %q)", svc.addKey, svc.addValue, "DEPLOY_TOKEN", tc.wantValue)
			}
			if strings.Contains(stdout.String(), tc.wantValue) || strings.Contains(stderr.String(), tc.wantValue) {
				t.Fatalf("output leaked secret value: stdout=%q stderr=%q", stdout.String(), stderr.String())
			}
			if !strings.Contains(stdout.String(), "Added secret DEPLOY_TOKEN.") {
				t.Fatalf("stdout = %q", stdout.String())
			}
		})
	}
}

func TestSecretAddValueFlag(t *testing.T) {
	originalIsTerminalInput := isTerminalInput
	t.Cleanup(func() { isTerminalInput = originalIsTerminalInput })
	isTerminalInput = func(io.Reader) bool { return true }

	t.Run("explicit value preserves literal newline and skips prompt", func(t *testing.T) {
		svc := &fakeSecretService{}
		root := wrapSecretCommand(newSecretAddCommand(svc))
		var stdout, stderr bytes.Buffer
		root.SetOut(&stdout)
		root.SetErr(&stderr)
		root.SetArgs([]string{"add", "API_KEY", "--repo", "owner.test/repo", "--value", "secret\n", "--json"})
		if err := root.Execute(); err != nil {
			t.Fatalf("Execute() error = %v", err)
		}
		if svc.addValue != "secret\n" || svc.addTarget.String() != "owner.test/repo" {
			t.Fatalf("got target=%q value=%q", svc.addTarget.String(), svc.addValue)
		}
		if stderr.Len() != 0 {
			t.Fatalf("unexpected stderr prompt: %q", stderr.String())
		}
		var decoded app.SecretAddResult
		if err := json.Unmarshal(stdout.Bytes(), &decoded); err != nil {
			t.Fatalf("json.Unmarshal() error = %v", err)
		}
		if !decoded.Added || decoded.Key != "API_KEY" {
			t.Fatalf("decoded = %+v", decoded)
		}
		if strings.Contains(stdout.String(), "secret") {
			t.Fatalf("json output leaked secret value: %q", stdout.String())
		}
	})

	t.Run("explicit empty value errors without reading stdin", func(t *testing.T) {
		svc := &fakeSecretService{cwdTarget: app.Target{Handle: "owner.test", Repo: "repo"}}
		root := wrapSecretCommand(newSecretAddCommand(svc))
		root.SetIn(strings.NewReader("should-not-be-read\n"))
		root.SetArgs([]string{"add", "API_KEY", "--value", ""})
		err := root.Execute()
		if err == nil || !strings.Contains(err.Error(), "cannot be empty") {
			t.Fatalf("error = %v", err)
		}
		if svc.addKey != "" {
			t.Fatalf("AddSecret called unexpectedly")
		}
	})
}

func TestSecretAddHiddenPrompt(t *testing.T) {
	originalIsTerminalInput := isTerminalInput
	originalReadPasswordInput := readPasswordInput
	t.Cleanup(func() {
		isTerminalInput = originalIsTerminalInput
		readPasswordInput = originalReadPasswordInput
	})
	isTerminalInput = func(io.Reader) bool { return true }

	t.Run("prompts on stderr and keeps json stdout clean", func(t *testing.T) {
		prompted := false
		readPasswordInput = func(io.Reader) ([]byte, error) {
			prompted = true
			return []byte("hidden-secret-value\r"), nil
		}
		svc := &fakeSecretService{cwdTarget: app.Target{Handle: "owner.test", Repo: "repo"}}
		root := wrapSecretCommand(newSecretAddCommand(svc))
		var stdout, stderr bytes.Buffer
		root.SetOut(&stdout)
		root.SetErr(&stderr)
		root.SetArgs([]string{"add", "DEPLOY_TOKEN", "--json"})
		if err := root.Execute(); err != nil {
			t.Fatalf("Execute() error = %v", err)
		}
		if !prompted || svc.addValue != "hidden-secret-value" {
			t.Fatalf("prompted=%t value=%q", prompted, svc.addValue)
		}
		if !strings.Contains(stderr.String(), "Secret value for DEPLOY_TOKEN: \n") {
			t.Fatalf("stderr = %q", stderr.String())
		}
		if strings.Contains(stderr.String(), "hidden-secret-value") || strings.Contains(stdout.String(), "hidden-secret-value") {
			t.Fatalf("secret leaked: stdout=%q stderr=%q", stdout.String(), stderr.String())
		}
		var decoded app.SecretAddResult
		if err := json.Unmarshal(stdout.Bytes(), &decoded); err != nil {
			t.Fatalf("json.Unmarshal() error = %v; stdout=%q", err, stdout.String())
		}
		if !decoded.Added || decoded.Key != "DEPLOY_TOKEN" {
			t.Fatalf("decoded = %+v", decoded)
		}
	})

	t.Run("rejects invalid key before prompting", func(t *testing.T) {
		prompted := false
		readPasswordInput = func(io.Reader) ([]byte, error) {
			prompted = true
			return []byte("value"), nil
		}
		svc := &fakeSecretService{cwdTarget: app.Target{Handle: "owner.test", Repo: "repo"}}
		root := wrapSecretCommand(newSecretAddCommand(svc))
		root.SetArgs([]string{"add", "bad-key"})
		if err := root.Execute(); err == nil {
			t.Fatal("Execute() = nil, want invalid key error")
		}
		if prompted {
			t.Fatal("prompted before validating secret key")
		}
	})

	t.Run("rejects missing repo before prompting", func(t *testing.T) {
		prompted := false
		readPasswordInput = func(io.Reader) ([]byte, error) {
			prompted = true
			return []byte("value"), nil
		}
		svc := &fakeSecretService{cwdErr: errors.New("not in a git repo")}
		root := wrapSecretCommand(newSecretAddCommand(svc))
		root.SetArgs([]string{"add", "VALID_KEY"})
		if err := root.Execute(); err == nil {
			t.Fatal("Execute() = nil, want target error")
		}
		if prompted {
			t.Fatal("prompted before resolving repository target")
		}
	})

	t.Run("handles cancelled prompt cleanly", func(t *testing.T) {
		readPasswordInput = func(io.Reader) ([]byte, error) {
			return nil, errors.New("interrupted")
		}
		svc := &fakeSecretService{cwdTarget: app.Target{Handle: "owner.test", Repo: "repo"}}
		root := wrapSecretCommand(newSecretAddCommand(svc))
		var stderr bytes.Buffer
		root.SetErr(&stderr)
		root.SetArgs([]string{"add", "VALID_KEY"})
		err := root.Execute()
		if err == nil || !strings.Contains(err.Error(), "interrupted") {
			t.Fatalf("error = %v", err)
		}
		if !strings.HasSuffix(stderr.String(), "\n") {
			t.Fatalf("stderr missing trailing newline: %q", stderr.String())
		}
	})
}

func TestSecretDeleteFormats(t *testing.T) {
	t.Run("human output", func(t *testing.T) {
		svc := &fakeSecretService{}
		root := wrapSecretCommand(newSecretDeleteCommand(svc))
		var stdout bytes.Buffer
		root.SetOut(&stdout)
		root.SetArgs([]string{"delete", "DEPLOY_TOKEN", "--repo", "owner.test/repo"})
		if err := root.Execute(); err != nil {
			t.Fatalf("Execute() error = %v", err)
		}
		if svc.deleteTgt.String() != "owner.test/repo" || svc.deleteKey != "DEPLOY_TOKEN" {
			t.Fatalf("delete = (%q, %q)", svc.deleteTgt.String(), svc.deleteKey)
		}
		if stdout.String() != "Deleted secret DEPLOY_TOKEN.\n" {
			t.Fatalf("stdout = %q", stdout.String())
		}
	})

	t.Run("json and markdown output", func(t *testing.T) {
		svc := &fakeSecretService{cwdTarget: app.Target{Handle: "owner.test", Repo: "repo"}}
		root := wrapSecretCommand(newSecretDeleteCommand(svc))
		var stdout bytes.Buffer
		root.SetOut(&stdout)
		root.SetArgs([]string{"delete", "DEPLOY_TOKEN", "--json"})
		if err := root.Execute(); err != nil {
			t.Fatalf("Execute() error = %v", err)
		}
		var decoded app.SecretDeleteResult
		if err := json.Unmarshal(stdout.Bytes(), &decoded); err != nil {
			t.Fatalf("json.Unmarshal() error = %v", err)
		}
		if !decoded.Deleted || decoded.Key != "DEPLOY_TOKEN" {
			t.Fatalf("decoded = %+v", decoded)
		}

		stdout.Reset()
		root = wrapSecretCommand(newSecretDeleteCommand(svc))
		root.SetOut(&stdout)
		root.SetArgs([]string{"delete", "DEPLOY_TOKEN", "--markdown"})
		if err := root.Execute(); err != nil {
			t.Fatalf("Execute() error = %v", err)
		}
		if !strings.Contains(stdout.String(), "`DEPLOY_TOKEN`") || !strings.Contains(stdout.String(), "true") {
			t.Fatalf("markdown = %q", stdout.String())
		}
	})
}
