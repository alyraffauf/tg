package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/bluesky-social/indigo/atproto/atclient"
	"github.com/bluesky-social/indigo/atproto/syntax"
	"github.com/zalando/go-keyring"

	"github.com/alyraffauf/tg"
	"github.com/alyraffauf/tg/atproto"
	"github.com/alyraffauf/tg/cmd/internal/app"
	"github.com/alyraffauf/tg/cmd/internal/backend"
	"github.com/alyraffauf/tg/cmd/internal/commands"
	"github.com/alyraffauf/tg/cmd/internal/termui"
)

func TestNewRootCreatesIndependentCommandState(t *testing.T) {
	firstRoot := NewRoot(&app.Service{})
	secondRoot := NewRoot(&app.Service{})

	firstCreate, _, err := firstRoot.Find([]string{"repo", "create"})
	if err != nil {
		t.Fatalf("find first repo create command: %v", err)
	}
	secondCreate, _, err := secondRoot.Find([]string{"repo", "create"})
	if err != nil {
		t.Fatalf("find second repo create command: %v", err)
	}
	if firstCreate == secondCreate {
		t.Fatal("NewRoot reused the repo create command")
	}

	if err := firstCreate.Flags().Set("description", "first root"); err != nil {
		t.Fatalf("set first root flag: %v", err)
	}
	if got := secondCreate.Flags().Lookup("description").Value.String(); got != "" {
		t.Fatalf("second root inherited description %q", got)
	}
}

func TestListCommandsSupportFilters(t *testing.T) {
	root := NewRoot(&app.Service{})

	for _, path := range [][]string{{"issue", "list"}, {"pr", "list"}} {
		command, _, err := root.Find(path)
		if err != nil {
			t.Fatalf("find %s: %v", strings.Join(path, " "), err)
		}
		for _, name := range []string{"author", "state", "limit", "order"} {
			if command.Flags().Lookup(name) == nil {
				t.Fatalf("%s is missing --%s", strings.Join(path, " "), name)
			}
		}
	}

	command := commands.NewIssueListCommand(&app.Service{})
	if err := command.Flags().Set("limit", "0"); err != nil {
		t.Fatalf("set limit: %v", err)
	}
	flags := commands.ListFlags{Limit: 0}
	if _, err := flags.Options(command); err == nil {
		t.Fatal("issue list accepted an explicit zero limit")
	}
}

func TestVersionFlag(t *testing.T) {
	var output bytes.Buffer
	err := ExecuteWith([]string{"--version"}, nil, &output, &bytes.Buffer{})
	if err != nil {
		t.Fatalf("ExecuteWith(--version) error = %v", err)
	}
	if want := "tg version " + termui.Version + "\n"; output.String() != want {
		t.Errorf("--version output = %q, want %q", output.String(), want)
	}
}

func TestExecuteWithRendersErrors(t *testing.T) {
	var errorOutput bytes.Buffer
	err := ExecuteWith([]string{"issue", "edit", "abc123"}, nil, &bytes.Buffer{}, &errorOutput)
	if err == nil {
		t.Fatal("ExecuteWith() returned nil error")
	}

	want := "Error: " + err.Error() + "\n"
	if got := errorOutput.String(); got != want {
		t.Errorf("error output = %q, want %q", got, want)
	}
}

func TestExecuteWithRendersPreCommandErrors(t *testing.T) {
	var errorOutput bytes.Buffer
	err := ExecuteWith([]string{"--appview"}, nil, &bytes.Buffer{}, &errorOutput)
	if err == nil {
		t.Fatal("ExecuteWith() returned nil error")
	}

	if got := errorOutput.String(); !strings.Contains(got, "Error:") || !strings.Contains(got, "--appview") {
		t.Errorf("error output = %q", got)
	}
}

func TestRepoCreateSSHPortHelp(t *testing.T) {
	create, _, err := newRoot(&app.Service{}, "configured.example", "2200", "ssh").Find([]string{"repo", "create"})
	if err != nil {
		t.Fatalf("find repo create command: %v", err)
	}
	flag := create.Flags().Lookup("ssh-port")
	if flag == nil || flag.Usage != "SSH port for an explicitly selected Knot" {
		t.Fatalf("ssh-port flag = %+v", flag)
	}
	if flag.DefValue != "2200" {
		t.Fatalf("ssh-port default = %q, want 2200", flag.DefValue)
	}
	if err := create.Flags().Set("ssh-port", "2222"); err != nil {
		t.Fatalf("set ssh-port: %v", err)
	}
	if got := flag.Value.String(); got != "2222" {
		t.Fatalf("ssh-port = %q, want 2222", got)
	}
}

func TestRepoCreateKnotFlag(t *testing.T) {
	create, _, err := newRoot(&app.Service{}, "configured.example", "22", "ssh").Find([]string{"repo", "create"})
	if err != nil {
		t.Fatalf("find repo create command: %v", err)
	}
	flag := create.Flags().Lookup("knot")
	if flag == nil {
		t.Fatal("repo create has no knot flag")
	}
	if flag.DefValue != "configured.example" || flag.Usage != "Knot host" {
		t.Fatalf("knot flag = %+v", flag)
	}
	if err := create.Flags().Set("knot", "flag.example"); err != nil {
		t.Fatalf("set knot flag: %v", err)
	}
	if got := flag.Value.String(); got != "flag.example" {
		t.Fatalf("explicit knot = %q, want flag.example", got)
	}
	if NewRoot(&app.Service{}).PersistentFlags().Lookup("knot") != nil {
		t.Fatal("knot flag must not be global")
	}
}

func TestNewRootCreatesIndependentStateCommands(t *testing.T) {
	firstRoot := NewRoot(&app.Service{})
	secondRoot := NewRoot(&app.Service{})

	firstClose, _, err := firstRoot.Find([]string{"issue", "close"})
	if err != nil {
		t.Fatalf("find first issue close command: %v", err)
	}
	secondClose, _, err := secondRoot.Find([]string{"issue", "close"})
	if err != nil {
		t.Fatalf("find second issue close command: %v", err)
	}
	if firstClose == secondClose {
		t.Fatal("NewRoot reused the issue close command")
	}

	if err := firstClose.Flags().Set("repo", "first/repository"); err != nil {
		t.Fatalf("set first issue close repo: %v", err)
	}
	if got := secondClose.Flags().Lookup("repo").Value.String(); got != "" {
		t.Fatalf("second root inherited repo %q", got)
	}
}

func TestParseFlagSettings(t *testing.T) {
	flags, err := parseFlagSettings([]string{
		"--appview", "https://flag.example",
		"--web-url", "https://web.example",
		"--account=flag.example",
		"--config", "/tmp/tg.toml",
		"--config-file", "/tmp/a,b.toml",
		"--config-file=/tmp/c.toml",
		"--config-set", "protocol=https",
		"--config-set", `templates.mine.ticket_list=row(id, title)`,
		"--request-timeout", "2m",
		"--write-retries", "3",
		"--write-backoff", "constant",
		"--write-retry-delay", "500ms",
		"--on-attest-failure", "rollback",
		"--pager", "less -R",
		"--diff-pager", "delta",
		"--no-pager",
		"--editor", "code --wait",
		"--interactive", "never",
		"--non-interactive",
		"--", "--account", "ignored", "--config-file", "ignored.toml", "--config-set", "knot=ignored",
	})
	if err != nil {
		t.Fatalf("parseFlagSettings() error = %v", err)
	}
	if flags.Appview != "https://flag.example" || !flags.AppviewSet {
		t.Fatalf("unexpected appview settings: %+v", flags)
	}
	if flags.WebURL != "https://web.example" || !flags.WebURLSet {
		t.Fatalf("unexpected web-url settings: %+v", flags)
	}
	if flags.Account != "flag.example" || !flags.AccountSet {
		t.Fatalf("unexpected account settings: %+v", flags)
	}
	if flags.ConfigPath != "/tmp/tg.toml" || !flags.ConfigSet {
		t.Fatalf("unexpected config settings: %+v", flags)
	}
	wantFiles := []string{"/tmp/a,b.toml", "/tmp/c.toml"}
	if !reflect.DeepEqual(flags.ConfigFiles, wantFiles) {
		t.Fatalf("ConfigFiles = %#v, want %#v", flags.ConfigFiles, wantFiles)
	}
	wantOverrides := []string{"protocol=https", `templates.mine.ticket_list=row(id, title)`}
	if !reflect.DeepEqual(flags.ConfigOverrides, wantOverrides) {
		t.Fatalf("ConfigOverrides = %#v, want %#v", flags.ConfigOverrides, wantOverrides)
	}
	if flags.RequestTimeout != 2*time.Minute || !flags.RequestTimeoutSet {
		t.Fatalf("unexpected request-timeout settings: %+v", flags)
	}
	if flags.WriteRetries != 3 || !flags.WriteRetriesSet {
		t.Fatalf("unexpected write-retries settings: %+v", flags)
	}
	if flags.WriteBackoff != "constant" || !flags.WriteBackoffSet {
		t.Fatalf("unexpected write-backoff settings: %+v", flags)
	}
	if flags.WriteRetryDelay != 500*time.Millisecond || !flags.WriteRetryDelaySet {
		t.Fatalf("unexpected write-retry-delay settings: %+v", flags)
	}
	if flags.OnAttestFailure != "rollback" || !flags.OnAttestFailureSet {
		t.Fatalf("unexpected on-attest-failure settings: %+v", flags)
	}
	if flags.Pager != "less -R" || !flags.PagerSet || flags.DiffPager != "delta" || !flags.DiffPagerSet || !flags.NoPager || !flags.NoPagerSet {
		t.Fatalf("unexpected pager settings: %+v", flags)
	}
	if flags.Editor != "code --wait" || !flags.EditorSet || flags.Interactive != "never" || !flags.InteractiveSet || !flags.NonInteractive || !flags.NonInteractiveSet {
		t.Fatalf("unexpected editor/interactive settings: %+v", flags)
	}
}

func TestParseFlagSettingsRejectsMissingValue(t *testing.T) {
	if _, err := parseFlagSettings([]string{"--appview"}); err == nil {
		t.Fatal("parseFlagSettings() accepted a missing value")
	}
}

func TestCommandValuesDoNotChangeGlobalSettings(t *testing.T) {
	for _, value := range []string{"--config", "--config-file", "--config-set", "--account", "--appview", "--web-url", "--foster-knot", "--request-timeout", "--write-retries", "--write-backoff", "--write-retry-delay", "--on-attest-failure", "--pager", "--diff-pager", "--no-pager", "--editor", "--interactive", "--non-interactive"} {
		t.Run(value, func(t *testing.T) {
			flags, err := parseFlagSettings([]string{"issue", "edit", "key", "--title", value, "--help"})
			if err != nil {
				t.Fatal(err)
			}
			if flags.ConfigSet || len(flags.ConfigFiles) > 0 || len(flags.ConfigOverrides) > 0 || flags.AccountSet || flags.AppviewSet || flags.WebURLSet || flags.FosterKnotSet || flags.RequestTimeoutSet || flags.WriteRetriesSet || flags.WriteBackoffSet || flags.WriteRetryDelaySet || flags.OnAttestFailureSet ||
				flags.PagerSet || flags.DiffPagerSet || flags.NoPagerSet || flags.EditorSet || flags.InteractiveSet || flags.NonInteractiveSet {
				t.Fatalf("command value changed settings: %+v", flags)
			}
		})
	}
}

func TestExecuteWithLayeredConfigAndOverridesAffectCommandDefaults(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("TG_CONFIG", "")
	t.Setenv("TG_CONFIG_FILES", "")
	t.Setenv("TG_CONFIG_ITEMS", "")

	base := filepath.Join(dir, "base.toml")
	overlay := filepath.Join(dir, "overlay.toml")
	if err := os.WriteFile(base, []byte("knot = \"base.knot\"\nssh-port = 2200\nprotocol = \"ssh\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(overlay, []byte("knot = \"overlay.knot\"\nssh-port = 2222\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	err := ExecuteWith([]string{
		"--config", base,
		"--config-file", overlay,
		"--config-set", "ssh-port=2244",
		"repo", "create", "--help",
	}, nil, &stdout, &stderr)
	if err != nil {
		t.Fatalf("ExecuteWith(repo create --help) error = %v stderr = %q", err, stderr.String())
	}
	createHelp := stdout.String()
	for _, want := range []string{`default "overlay.knot"`, `default "2244"`} {
		if !strings.Contains(createHelp, want) {
			t.Fatalf("repo create help output missing %q:\n%s", want, createHelp)
		}
	}

	stdout.Reset()
	stderr.Reset()
	err = ExecuteWith([]string{
		"--config", base,
		"--config-file", overlay,
		"--config-set", "via=invalid",
		"--version",
	}, nil, &stdout, &stderr)
	if err == nil || !strings.Contains(stderr.String(), "via") {
		t.Fatalf("ExecuteWith(--config-set via=invalid) err=%v stderr=%q", err, stderr.String())
	}
}

func TestExecuteWithReportsInvalidConfigOverrideAndFile(t *testing.T) {
	t.Run("bad config-set", func(t *testing.T) {
		var stderr bytes.Buffer
		err := ExecuteWith([]string{"--config-set", "invalid", "--version"}, nil, &bytes.Buffer{}, &stderr)
		if err == nil || !strings.Contains(stderr.String(), "--config-set") {
			t.Fatalf("err=%v stderr=%q", err, stderr.String())
		}
	})
	t.Run("missing config-file", func(t *testing.T) {
		var stderr bytes.Buffer
		missing := filepath.Join(t.TempDir(), "missing.toml")
		err := ExecuteWith([]string{"--config-file", missing, "--version"}, nil, &bytes.Buffer{}, &stderr)
		if err == nil || !strings.Contains(stderr.String(), "--config-file") {
			t.Fatalf("err=%v stderr=%q", err, stderr.String())
		}
	})
}

func TestRequestTimeoutDoesNotConflictWithPRWatchTimeout(t *testing.T) {
	flags, err := parseFlagSettings([]string{"pr", "watch", "abc123", "--timeout", "10s", "--request-timeout", "45s"})
	if err != nil {
		t.Fatalf("parseFlagSettings() error = %v", err)
	}
	if flags.RequestTimeout != 45*time.Second || !flags.RequestTimeoutSet {
		t.Fatalf("unexpected request-timeout settings: %+v", flags)
	}
}

func TestStreamTimeoutAndPrettyFlagSettings(t *testing.T) {
	flags, err := parseFlagSettings([]string{"stream", "--timeout", "10s", "--request-timeout", "45s", "--pretty"})
	if err != nil {
		t.Fatalf("parseFlagSettings() error = %v", err)
	}
	if flags.RequestTimeout != 45*time.Second || !flags.RequestTimeoutSet {
		t.Fatalf("unexpected request-timeout settings: %+v", flags)
	}
	if !flags.StructuredOutput {
		t.Fatal("StructuredOutput = false for stream --pretty, want true")
	}
}

func TestInvalidRequestTimeoutReportsDiagnostic(t *testing.T) {
	var stderr bytes.Buffer
	err := ExecuteWith([]string{"--request-timeout=0s", "--version"}, nil, &bytes.Buffer{}, &stderr)
	if err == nil || !strings.Contains(stderr.String(), "request-timeout") {
		t.Fatalf("error=%v diagnostic=%q", err, stderr.String())
	}
}

func TestInvalidFosterKnotReportsDiagnostic(t *testing.T) {
	var stderr bytes.Buffer
	err := ExecuteWith([]string{"--foster-knot=https://example.com/path", "--version"}, nil, &bytes.Buffer{}, &stderr)
	if err == nil || stderr.Len() == 0 {
		t.Fatalf("error=%v diagnostic=%q", err, stderr.String())
	}
}

func TestInvalidWebURLReportsDiagnostic(t *testing.T) {
	var stderr bytes.Buffer
	err := ExecuteWith([]string{"--web-url=javascript:alert(1)", "--version"}, nil, &bytes.Buffer{}, &stderr)
	if err == nil || !strings.Contains(stderr.String(), "web URL") {
		t.Fatalf("error=%v diagnostic=%q", err, stderr.String())
	}
}

func TestInvalidWritePolicyReportsDiagnostic(t *testing.T) {
	var stderr bytes.Buffer
	err := ExecuteWith([]string{"--on-attest-failure=bogus", "--version"}, nil, &bytes.Buffer{}, &stderr)
	if err == nil || !strings.Contains(stderr.String(), "on-attest-failure") {
		t.Fatalf("error=%v diagnostic=%q", err, stderr.String())
	}
}

func TestAttestationSubcommandAliases(t *testing.T) {
	for _, alias := range []string{"pending", "flush"} {
		t.Run(alias, func(t *testing.T) {
			var stdout bytes.Buffer
			if err := ExecuteWith([]string{"auth", "attestations", alias, "--help"}, nil, &stdout, &bytes.Buffer{}); err != nil {
				t.Fatalf("auth attestations %s --help error = %v", alias, err)
			}
			if stdout.Len() == 0 {
				t.Fatalf("auth attestations %s --help produced empty help", alias)
			}
		})
	}
}

func TestExecuteWithRejectsInvalidUIFlags(t *testing.T) {
	for _, args := range [][]string{
		{"--interactive=bogus", "--version"},
		{"--interactive=always", "--non-interactive", "--version"},
		{"--editor=", "--version"},
		{"--pager=less 'open", "--version"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			var stderr bytes.Buffer
			err := ExecuteWith(args, nil, &bytes.Buffer{}, &stderr)
			if err == nil || stderr.Len() == 0 {
				t.Fatalf("ExecuteWith(%v) error=%v stderr=%q", args, err, stderr.String())
			}
		})
	}
}

func TestExecuteWithNonInteractiveBlocksEditorLaunch(t *testing.T) {
	setInteractiveTerminal(t)
	var stderr bytes.Buffer
	err := ExecuteWith([]string{"--non-interactive", "issue", "create", "--repo", "alice.example/project"}, nil, &bytes.Buffer{}, &stderr)
	if err == nil || !strings.Contains(err.Error(), "non-interactive mode") {
		t.Fatalf("ExecuteWith() error=%v stderr=%q", err, stderr.String())
	}
}

func TestHelpAndCompletionRequestsExecute(t *testing.T) {
	for _, test := range []struct {
		args []string
		want string
	}{
		{[]string{"help"}, "Usage:"},
		{[]string{"help", "issue"}, "issue"},
		{[]string{"__complete", "issue", ""}, "create"},
		{[]string{"__completeNoDesc", "issue", "edit", "--ti"}, "--title"},
		{[]string{"__complete", "issue", "edit", "--title", ""}, ":"},
	} {
		t.Run(strings.Join(test.args, " "), func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			if err := ExecuteWith(test.args, nil, &stdout, &stderr); err != nil {
				t.Fatalf("err=%v stderr=%q", err, stderr.String())
			}
			if !strings.Contains(stdout.String(), test.want) {
				t.Fatalf("stdout=%q", stdout.String())
			}
		})
	}
}

func TestAuthSetupGitCommandRegistrationAndValidation(t *testing.T) {
	root := NewRoot(&app.Service{})
	cmd, _, err := root.Find([]string{"auth", "setup-git"})
	if err != nil {
		t.Fatalf("find auth setup-git: %v", err)
	}
	if cmd.Name() != "setup-git" {
		t.Fatalf("command name = %q, want setup-git", cmd.Name())
	}
	if flag := cmd.Flags().Lookup("repo"); flag == nil || flag.Shorthand != "R" {
		t.Fatalf("repo flag = %+v, want -R/--repo", flag)
	}
	if err = cmd.ValidateArgs([]string{"extra"}); err == nil {
		t.Fatal("auth setup-git accepted a positional argument")
	}

	var stderr bytes.Buffer
	err = ExecuteWith([]string{"auth", "setup-git", "--account", ""}, nil, &bytes.Buffer{}, &stderr)
	if err == nil || !strings.Contains(err.Error(), "--account cannot be empty") {
		t.Fatalf("empty --account error = %v, stderr = %q", err, stderr.String())
	}
}

func TestPinnedAccountPrecedenceEndToEnd(t *testing.T) {
	keyring.MockInit()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	cfgDir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfgDir)
	t.Setenv("TG_ACCOUNT", "")

	ctx := context.Background()
	aliceDID := syntax.DID("did:plc:aaaabbbbccccddddeeeeffff")
	bobDID := syntax.DID("did:plc:111122223333444455556666")
	carolDID := syntax.DID("did:plc:777788889999000011112222")
	store := atproto.NewKeyringStore()
	for _, acc := range []struct {
		did    syntax.DID
		handle string
		token  string
	}{
		{aliceDID, "alice.test", "token-alice"},
		{bobDID, "bob.test", "token-bob"},
		{carolDID, "carol.test", "token-carol"},
	} {
		if err := store.SavePasswordSession(ctx, atclient.PasswordSessionData{
			AccountDID: acc.did, Host: "https://pds.example", AccessToken: acc.token,
		}); err != nil {
			t.Fatal(err)
		}
		if err := store.SetAccountHandle(acc.did.String(), acc.handle); err != nil {
			t.Fatal(err)
		}
	}

	// Set config.toml to carol.test so we verify tangled.user beats config.toml.
	tgDir := filepath.Join(cfgDir, "tg")
	if err := os.MkdirAll(tgDir, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tgDir, "config.toml"), []byte("account = \"carol.test\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	repoDir := t.TempDir()
	gitRun := func(args ...string) {
		t.Helper()
		cmd := exec.CommandContext(ctx, "git", args...) //nolint:gosec // test helper runs git with controlled test arguments
		cmd.Dir = repoDir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	gitRun("init")
	gitRun("config", "--local", "tangled.user", bobDID.String())
	t.Chdir(repoDir)

	// 1. Pinned tangled.user (bob) beats config.toml (carol) and default (alice).
	var out, errBuf bytes.Buffer
	if err := ExecuteWith([]string{"auth", "token"}, nil, &out, &errBuf); err != nil {
		t.Fatalf("auth token (pinned) error = %v stderr=%q", err, errBuf.String())
	}
	if out.String() != "token-bob\n" {
		t.Fatalf("auth token (pinned) = %q, want token-bob", out.String())
	}

	// 2. --account flag beats tangled.user.
	out.Reset()
	errBuf.Reset()
	if err := ExecuteWith([]string{"--account", "alice.test", "auth", "token"}, nil, &out, &errBuf); err != nil {
		t.Fatalf("auth token (--account) error = %v stderr=%q", err, errBuf.String())
	}
	if out.String() != "token-alice\n" {
		t.Fatalf("auth token (--account) = %q, want token-alice", out.String())
	}

	// 3. TG_ACCOUNT env var beats tangled.user.
	t.Setenv("TG_ACCOUNT", "carol.test")
	out.Reset()
	errBuf.Reset()
	if err := ExecuteWith([]string{"auth", "token"}, nil, &out, &errBuf); err != nil {
		t.Fatalf("auth token (TG_ACCOUNT) error = %v stderr=%q", err, errBuf.String())
	}
	if out.String() != "token-carol\n" {
		t.Fatalf("auth token (TG_ACCOUNT) = %q, want token-carol", out.String())
	}
	t.Setenv("TG_ACCOUNT", "")

	// 4. auth list --json marks bob as pinned.
	out.Reset()
	errBuf.Reset()
	if err := ExecuteWith([]string{"auth", "list", "--json"}, nil, &out, &errBuf); err != nil {
		t.Fatalf("auth list --json error = %v stderr=%q", err, errBuf.String())
	}
	var accounts []backend.AuthAccountResult
	if err := json.Unmarshal(out.Bytes(), &accounts); err != nil {
		t.Fatalf("unmarshal auth list: %v", err)
	}
	foundPinnedBob := false
	for _, acc := range accounts {
		if acc.DID == bobDID.String() && acc.Pinned {
			foundPinnedBob = true
		}
	}
	if !foundPinnedBob {
		t.Fatalf("auth list did not mark bob as pinned: %+v", accounts)
	}

	// 5. auth switch warns when checkout pins a different account.
	out.Reset()
	errBuf.Reset()
	if err := ExecuteWith([]string{"auth", "switch", "alice.test"}, nil, &out, &errBuf); err != nil {
		t.Fatalf("auth switch error = %v stderr=%q", err, errBuf.String())
	}
	if !strings.Contains(errBuf.String(), "tangled.user") {
		t.Fatalf("auth switch stderr = %q, want tangled.user warning", errBuf.String())
	}
}

func TestGitCredentialEmitsQuitOnErrorAndDrainsStore(t *testing.T) {
	// store/erase drain stdin and succeed.
	for _, op := range []string{"store", "erase"} {
		var out bytes.Buffer
		cmd := commands.NewAuthGitCredentialCommand(&app.Service{})
		cmd.SetIn(strings.NewReader("protocol=https\nhost=knot1.tangled.sh\nusername=a\npassword=b\n\n"))
		cmd.SetOut(&out)
		cmd.SetArgs([]string{op})
		if err := cmd.Execute(); err != nil {
			t.Fatalf("git-credential %s error = %v", op, err)
		}
		if out.Len() != 0 {
			t.Fatalf("git-credential %s wrote %q", op, out.String())
		}
	}

	// get emits quit=1 when GitCredential returns an error.
	nonRepo := t.TempDir()
	t.Chdir(nonRepo)
	var out, errBuf bytes.Buffer
	err := ExecuteWith([]string{"auth", "git-credential", "get"}, strings.NewReader("protocol=https\nhost=knot1.tangled.sh\n\n"), &out, &errBuf)
	if err == nil {
		t.Fatal("git-credential get outside repo succeeded, want error")
	}
	if out.String() != "quit=1\n" {
		t.Fatalf("git-credential get stdout = %q, want quit=1\\n", out.String())
	}
}

func TestAuthTokenOutputModes(t *testing.T) {
	keyring.MockInit()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	const token = "test-access-token"
	store := atproto.NewKeyringStore()
	err := store.SavePasswordSession(context.Background(), atclient.PasswordSessionData{
		AccountDID: syntax.DID("did:plc:aaaabbbbccccddddeeeeffff"), Host: "https://pds.example", AccessToken: token,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, jsonMode := range []bool{false, true} {
		var stdout bytes.Buffer
		service := app.NewWithStreams("https://appview.example", &stdout, &bytes.Buffer{})
		root := NewRoot(service)
		root.SetOut(&stdout)
		args := []string{"auth", "token"}
		if jsonMode {
			args = append(args, "--json")
		}
		root.SetArgs(args)
		if err := root.Execute(); err != nil {
			t.Fatal(err)
		}
		if jsonMode {
			var result backend.AccessTokenResult
			if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
			if result.Token != token {
				t.Fatalf("result=%+v", result)
			}
		} else if stdout.String() != token+"\n" {
			t.Fatalf("stdout=%q", stdout.String())
		}
	}
}

func TestHandleCompletionsRegisteredOnCommands(t *testing.T) {
	root := NewRoot(nil)
	for _, path := range [][]string{
		{"actor", "profile"},
		{"actor", "activity"},
		{"actor", "latest-commit"},
		{"auth", "login"},
		{"auth", "act-as"},
		{"identity"},
		{"record", "list"},
		{"repo", "list"},
		{"ssh-key", "list"},
		{"string", "list"},
		{"string", "view"},
	} {
		cmd, _, err := root.Find(path)
		if err != nil {
			t.Fatalf("Find(%v) error = %v", path, err)
		}
		if cmd.ValidArgsFunction == nil {
			t.Fatalf("%v missing ValidArgsFunction", path)
		}
	}
	for _, tc := range []struct {
		path []string
		flag string
	}{
		{[]string{"issue", "list"}, "author"},
		{[]string{"pr", "list"}, "author"},
		{[]string{"stream"}, "actor"},
	} {
		cmd, _, err := root.Find(tc.path)
		if err != nil {
			t.Fatalf("Find(%v) error = %v", tc.path, err)
		}
		if _, ok := cmd.GetFlagCompletionFunc(tc.flag); !ok {
			t.Fatalf("%v missing --%s flag completion", tc.path, tc.flag)
		}
	}
	if _, ok := root.GetFlagCompletionFunc("act-as"); !ok {
		t.Fatal("root missing --act-as flag completion")
	}
}

func TestPositiveNumericFlagsRejectedOnZeroAndNegative(t *testing.T) {
	for _, args := range [][]string{
		{"actor", "activity", "alice.test", "--months", "0"},
		{"actor", "activity", "alice.test", "--months", "-1"},
		{"actor", "search", "ali", "--limit", "0"},
		{"actor", "search", "ali", "--limit", "-5"},
		{"record", "list", "alice.test", "org.tangled.repo.declaration", "--limit", "0"},
		{"repo", "commits", "alice.test/tg", "--limit", "0"},
		{"repo", "commits", "alice.test/tg", "--limit", "-1"},
		{"repo", "branches", "alice.test/tg", "--limit", "0"},
		{"knot", "members", "knot1.example", "--limit", "0"},
		{"knot", "members", "knot1.example", "--limit", "101"},
	} {
		var stdout, stderr bytes.Buffer
		if err := ExecuteWith(args, strings.NewReader(""), &stdout, &stderr); err == nil {
			t.Fatalf("ExecuteWith(%v) succeeded, want validation error", args)
		}
	}
}

func TestAuthorFlagCompletionPreservesExplicitAppview(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/xrpc/org.tangled.actor.searchActorsTypeahead" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"actors": []map[string]string{{"did": "did:plc:1", "handle": "alice.test"}},
		})
	}))
	defer server.Close()

	for _, args := range [][]string{
		{"__complete", "--appview", server.URL, "issue", "list", "--author", "ali"},
		{"__complete", "--appview", server.URL, "issue", "list", "--author=ali"},
	} {
		var stdout, stderr bytes.Buffer
		if err := ExecuteWith(args, strings.NewReader(""), &stdout, &stderr); err != nil {
			t.Fatalf("ExecuteWith(%v) error = %v (stderr=%q)", args, err, stderr.String())
		}
		if !strings.Contains(stdout.String(), "alice.test") {
			t.Fatalf("ExecuteWith(%v) stdout = %q, want alice.test", args, stdout.String())
		}
	}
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

func TestSkillShowOutputModes(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	t.Run("human output prints raw skill even on color TTY", func(t *testing.T) {
		origTerm := termui.IsTerminal
		t.Cleanup(func() { termui.IsTerminal = origTerm })
		t.Setenv("NO_COLOR", "")
		t.Setenv("TERM", "xterm-256color")
		termui.IsTerminal = func(io.Writer) bool { return true }

		var stdout, stderr bytes.Buffer
		if err := ExecuteWith([]string{"skill", "show"}, nil, &stdout, &stderr); err != nil {
			t.Fatalf("ExecuteWith(skill show) error = %v stderr = %q", err, stderr.String())
		}
		if stdout.String() != tg.SkillMarkdown {
			t.Fatal("skill show stdout did not match embedded SKILL.md verbatim")
		}
		if strings.Contains(stdout.String(), "\x1b[") {
			t.Fatal("skill show emitted ANSI escape codes on TTY")
		}
		if stderr.Len() != 0 {
			t.Fatalf("unexpected stderr = %q", stderr.String())
		}
	})

	t.Run("json output", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		if err := ExecuteWith([]string{"skill", "show", "--json"}, nil, &stdout, &stderr); err != nil {
			t.Fatalf("ExecuteWith(skill show --json) error = %v stderr = %q", err, stderr.String())
		}
		var got backend.SkillShowResult
		if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
			t.Fatalf("unmarshal json: %v (output=%q)", err, stdout.String())
		}
		if got.Name != "tg" || got.Version != termui.Version || got.Content != tg.SkillMarkdown {
			t.Fatalf("unexpected JSON result: name=%q version=%q contentLen=%d", got.Name, got.Version, len(got.Content))
		}
	})

	t.Run("markdown output", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		if err := ExecuteWith([]string{"skill", "show", "--markdown"}, nil, &stdout, &stderr); err != nil {
			t.Fatalf("ExecuteWith(skill show --markdown) error = %v stderr = %q", err, stderr.String())
		}
		if stdout.String() != tg.SkillMarkdown {
			t.Fatal("skill show --markdown did not match embedded SKILL.md verbatim")
		}
	})
}

func TestSkillPathOutputModes(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	dataHome := t.TempDir()
	t.Setenv("XDG_DATA_HOME", dataHome)
	wantPath := filepath.Join(dataHome, "tg", "skills", "tg", "SKILL.md")

	t.Run("human output writes skill and prints path", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		if err := ExecuteWith([]string{"skill", "path"}, nil, &stdout, &stderr); err != nil {
			t.Fatalf("ExecuteWith(skill path) error = %v stderr = %q", err, stderr.String())
		}
		if got := stdout.String(); got != wantPath+"\n" {
			t.Fatalf("stdout = %q, want %q", got, wantPath+"\n")
		}
		content, err := os.ReadFile(wantPath) //nolint:gosec // reads materialized skill in temp directory
		if err != nil {
			t.Fatalf("read written skill: %v", err)
		}
		if string(content) != tg.SkillMarkdown {
			t.Fatal("written skill file did not match embedded SKILL.md")
		}
	})

	t.Run("json output", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		if err := ExecuteWith([]string{"skill", "path", "--json"}, nil, &stdout, &stderr); err != nil {
			t.Fatalf("ExecuteWith(skill path --json) error = %v stderr = %q", err, stderr.String())
		}
		var got backend.SkillPathResult
		if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
			t.Fatalf("unmarshal json: %v (output=%q)", err, stdout.String())
		}
		if got.Name != "tg" || got.Version != termui.Version || got.Path != wantPath {
			t.Fatalf("unexpected JSON result: %+v", got)
		}
	})

	t.Run("markdown output", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		if err := ExecuteWith([]string{"skill", "path", "--markdown"}, nil, &stdout, &stderr); err != nil {
			t.Fatalf("ExecuteWith(skill path --markdown) error = %v stderr = %q", err, stderr.String())
		}
		if got, want := stdout.String(), termui.MarkdownCode(wantPath)+"\n"; got != want {
			t.Fatalf("stdout = %q, want %q", got, want)
		}
	})
}

func TestSkillCommandValidationAndWriteErrors(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())

	for _, args := range [][]string{
		{"skill", "show", "extra"},
		{"skill", "path", "extra"},
	} {
		var stderr bytes.Buffer
		if err := ExecuteWith(args, nil, &bytes.Buffer{}, &stderr); err == nil {
			t.Fatalf("ExecuteWith(%v) succeeded with unexpected positional argument", args)
		}
	}

	var stderr bytes.Buffer
	err := ExecuteWith([]string{"skill", "show", "--json", "--markdown"}, nil, &bytes.Buffer{}, &stderr)
	if !errors.Is(err, termui.ErrConflictingOutputFormats) {
		t.Fatalf("conflicting output flags error = %v, want %v", err, termui.ErrConflictingOutputFormats)
	}

	for _, args := range [][]string{
		{"skill", "show"},
		{"skill", "path"},
	} {
		if err := ExecuteWith(args, nil, errorWriter{}, io.Discard); !errors.Is(err, errWrite) {
			t.Fatalf("ExecuteWith(%v) write error = %v, want %v", args, err, errWrite)
		}
	}

	var helpOut bytes.Buffer
	if err := ExecuteWith([]string{"skill", "--help"}, nil, &helpOut, &bytes.Buffer{}); err != nil {
		t.Fatalf("ExecuteWith(skill --help) error = %v", err)
	}
	for _, want := range []string{"show", "path", "agent skill"} {
		if !strings.Contains(helpOut.String(), want) {
			t.Fatalf("skill --help missing %q:\n%s", want, helpOut.String())
		}
	}
}
