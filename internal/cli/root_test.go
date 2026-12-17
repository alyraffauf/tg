package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/alyraffauf/tg/internal/app"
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

	command := newIssueListCommand(&app.Service{})
	if err := command.Flags().Set("limit", "0"); err != nil {
		t.Fatalf("set limit: %v", err)
	}
	flags := listFlags{limit: 0}
	if _, err := flags.options(command); err == nil {
		t.Fatal("issue list accepted an explicit zero limit")
	}
}

func TestVersionFlag(t *testing.T) {
	var output bytes.Buffer
	err := ExecuteWith([]string{"--version"}, nil, &output, &bytes.Buffer{})
	if err != nil {
		t.Fatalf("ExecuteWith(--version) error = %v", err)
	}
	if want := "tg version " + version + "\n"; output.String() != want {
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

func TestRepoCreateRejectsMalformedSSHPortForExplicitKnot(t *testing.T) {
	command := newRepoCreateCommand((&app.Service{}).CreateRepo, "configured.example", "not-a-port", "ssh")
	if err := command.Flags().Set("clone", "true"); err != nil {
		t.Fatalf("set clone flag: %v", err)
	}
	err := command.RunE(command, []string{"example"})
	if err == nil || !strings.Contains(err.Error(), `invalid SSH port "not-a-port"`) {
		t.Fatalf("repo create error = %v", err)
	}
}

func TestParseRepoCreateSSHPortIgnoresProxyRemote(t *testing.T) {
	port, err := parseRepoCreateSSHPort("not-a-port", "", "ssh", true, "")
	if err != nil {
		t.Fatalf("parseRepoCreateSSHPort() error = %v", err)
	}
	if port != 0 {
		t.Fatalf("port = %d, want 0", port)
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
