package commands

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/cmd/internal/app"
	"github.com/alyraffauf/tg/cmd/internal/backend"
	"github.com/alyraffauf/tg/cmd/internal/termui"
)

func TestReadCredentialInput(t *testing.T) {
	tests := []struct {
		name               string
		input              string
		expectedAttributes map[string]string
	}{
		{
			name:               "typical get request",
			input:              "protocol=https\nhost=knot1.tangled.sh\n\n",
			expectedAttributes: map[string]string{"protocol": "https", "host": "knot1.tangled.sh"},
		},
		{
			name:               "no blank terminator at EOF",
			input:              "host=knot1.tangled.sh",
			expectedAttributes: map[string]string{"host": "knot1.tangled.sh"},
		},
		{
			name:               "empty input",
			input:              "",
			expectedAttributes: map[string]string{},
		},
		{
			name:               "ignores lines without equals",
			input:              "garbage\nhost=knot1.tangled.sh\n\n",
			expectedAttributes: map[string]string{"host": "knot1.tangled.sh"},
		},
		{
			name:               "preserves path with slashes",
			input:              "protocol=https\nhost=knot1.tangled.sh\npath=aly.codes/morsels.git\n\n",
			expectedAttributes: map[string]string{"protocol": "https", "host": "knot1.tangled.sh", "path": "aly.codes/morsels.git"},
		},
	}

	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			credentialAttributes, err := readCredentialInput(strings.NewReader(testCase.input))
			if err != nil {
				t.Fatalf("readCredentialInput() error = %v", err)
			}
			if len(credentialAttributes) != len(testCase.expectedAttributes) {
				t.Fatalf("attribute count = %d, want %d (%v)", len(credentialAttributes), len(testCase.expectedAttributes), credentialAttributes)
			}
			for key, expectedValue := range testCase.expectedAttributes {
				if credentialAttributes[key] != expectedValue {
					t.Errorf("%s = %q, want %q", key, credentialAttributes[key], expectedValue)
				}
			}
		})
	}
}

func TestIsHTTPSCredentialRequest(t *testing.T) {
	tests := []struct {
		name  string
		attrs map[string]string
		want  bool
	}{
		{name: "HTTPS host", attrs: map[string]string{"protocol": "https", "host": "knot.example"}, want: true},
		{name: "case insensitive protocol", attrs: map[string]string{"protocol": "HTTPS", "host": "knot.example"}, want: true},
		{name: "HTTP host", attrs: map[string]string{"protocol": "http", "host": "knot.example"}, want: false},
		{name: "missing protocol", attrs: map[string]string{"host": "knot.example"}, want: false},
		{name: "missing host", attrs: map[string]string{"protocol": "https"}, want: false},
		{name: "blank host", attrs: map[string]string{"protocol": "https", "host": " "}, want: false},
	}

	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			if got := isHTTPSCredentialRequest(testCase.attrs); got != testCase.want {
				t.Errorf("isHTTPSCredentialRequest(%v) = %v, want %v", testCase.attrs, got, testCase.want)
			}
		})
	}
}

func TestLoginPassword(t *testing.T) {
	tests := []struct {
		name      string
		args      []string
		stdinFlag bool
		stdin     string
		want      string
		wantUse   bool
		wantErr   bool
	}{
		{"oauth", []string{"alice.example"}, false, "", "", false, false},
		{"argument", []string{"alice.example", "app-pass"}, false, "", "app-pass", true, false},
		{"stdin", []string{"alice.example"}, true, "app-pass\n", "app-pass", true, false},
		{"both", []string{"alice.example", "app-pass"}, true, "other", "", false, true},
		{"empty stdin", []string{"alice.example"}, true, "\n", "", false, true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, use, err := loginPassword(tt.args, tt.stdinFlag, strings.NewReader(tt.stdin))
			if (err != nil) != tt.wantErr {
				t.Fatalf("error = %v, wantErr %v", err, tt.wantErr)
			}
			if got != tt.want || use != tt.wantUse {
				t.Fatalf("got (%q, %v), want (%q, %v)", got, use, tt.want, tt.wantUse)
			}
		})
	}
}

func TestParseOAuthCallback(t *testing.T) {
	const callback = "http://127.0.0.1:12345/oauth/callback"
	tests := []struct {
		name    string
		input   string
		wantErr bool
	}{
		{"authorized", callback + "?state=login-state&code=auth-code\n", false},
		{"whitespace", " \t" + callback + "?state=login-state&code=auth-code\r\n", false},
		{"userinfo", "http://u@127.0.0.1:12345/oauth/callback?state=s&code=c", true},
		{"fragment", callback + "?state=s&code=c#fragment", true},
		{"without newline", callback + "?state=login-state&code=auth-code", false},
		{"authorization denied", callback + "?state=login-state&error=access_denied\n", false},
		{"empty input", "", true},
		{"wrong port", "http://127.0.0.1:54321/oauth/callback?state=s&code=c", true},
		{"wrong host", "http://example.com:12345/oauth/callback?state=s&code=c", true},
		{"missing state", callback + "?code=c", true},
		{"missing result", callback + "?state=s", true},
		{"invalid query", callback + "?state=s&code=%zz", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			query, err := parseOAuthCallback(tt.input, callback)
			if (err != nil) != tt.wantErr {
				t.Fatalf("error = %v, wantErr %v", err, tt.wantErr)
			}
			if !tt.wantErr && query.Get("state") != "login-state" {
				t.Fatalf("callback state = %q", query.Get("state"))
			}
		})
	}
}

func TestPromptOAuthCallbackRetriesInvalidPaste(t *testing.T) {
	const callback = "http://127.0.0.1:12345/oauth/callback"
	var output bytes.Buffer
	query, err := promptOAuthCallback(strings.NewReader("wrong URL\n"+callback+"?state=s&code=c\n"), &output, callback)
	if err != nil {
		t.Fatal(err)
	}
	if query.Get("code") != "c" || query.Get("state") != "s" {
		t.Fatalf("unexpected callback: %v", query)
	}
	if strings.Count(output.String(), "Callback URL: ") != 2 {
		t.Fatalf("expected another prompt after invalid input: %s", output.String())
	}
}

func TestPromptOAuthCallbackEOF(t *testing.T) {
	for _, input := range []string{"", "wrong URL", "\n"} {
		_, err := promptOAuthCallback(strings.NewReader(input), io.Discard, "http://127.0.0.1:12345/oauth/callback")
		if !errors.Is(err, io.EOF) {
			t.Fatalf("input %q: got %v, want EOF", input, err)
		}
	}
}

func TestWriteLoginURL(t *testing.T) {
	origTerm := termui.IsTerminal
	t.Cleanup(func() { termui.IsTerminal = origTerm })
	const loginURL = "https://bsky.social/oauth/authorize?client_id=tg&request_uri=urn%3Aexample"

	t.Run("plain when not a terminal", func(t *testing.T) {
		termui.IsTerminal = func(io.Writer) bool { return false }
		var output bytes.Buffer
		writeLoginURL(termui.NewTransientOutput(&output), loginURL, false)
		want := "Opening browser to complete login...\nIf it doesn't open, visit this URL:\n" + loginURL + "\n"
		if output.String() != want {
			t.Fatalf("got %q, want %q", output.String(), want)
		}
	})

	t.Run("no-browser plain when not a terminal", func(t *testing.T) {
		termui.IsTerminal = func(io.Writer) bool { return false }
		var output bytes.Buffer
		writeLoginURL(termui.NewTransientOutput(&output), loginURL, true)
		want := "Visit this URL to complete login:\n" + loginURL + "\n"
		if output.String() != want {
			t.Fatalf("got %q, want %q", output.String(), want)
		}
	})

	t.Run("hyperlink on a terminal", func(t *testing.T) {
		t.Setenv("TERM", "xterm-256color")
		t.Setenv("NO_COLOR", "")
		termui.IsTerminal = func(io.Writer) bool { return true }
		var output bytes.Buffer
		writeLoginURL(termui.NewTransientOutput(&output), loginURL, false)
		if !strings.Contains(output.String(), ansi.SetHyperlink(loginURL)) {
			t.Fatalf("missing OSC 8 hyperlink: %q", output.String())
		}
		if !strings.Contains(ansi.Strip(output.String()), "\n"+loginURL+"\n") {
			t.Fatalf("visible text should be the whole URL on its own line: %q", ansi.Strip(output.String()))
		}
	})

	t.Run("no-browser hyperlink on a terminal", func(t *testing.T) {
		t.Setenv("TERM", "xterm-256color")
		t.Setenv("NO_COLOR", "")
		termui.IsTerminal = func(io.Writer) bool { return true }
		var output bytes.Buffer
		writeLoginURL(termui.NewTransientOutput(&output), loginURL, true)
		if !strings.Contains(output.String(), ansi.SetHyperlink(loginURL)) {
			t.Fatalf("missing OSC 8 hyperlink: %q", output.String())
		}
		stripped := ansi.Strip(output.String())
		if strings.Contains(stripped, "Opening browser") {
			t.Fatalf("no-browser should not announce browser launch: %q", stripped)
		}
		if !strings.Contains(stripped, "\n"+loginURL+"\n") {
			t.Fatalf("visible text should be the whole URL on its own line: %q", stripped)
		}
	})
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type errReader struct {
	err    error
	failed chan struct{}
	once   sync.Once
}

func (r *errReader) Read([]byte) (int, error) {
	r.once.Do(func() { close(r.failed) })
	return 0, r.err
}

func TestWaitForOAuthLoginNoBrowser(t *testing.T) {
	const (
		serverAddr = "127.0.0.1:43210"
		loginURL   = "https://auth.example/authorize?state=s"
	)

	t.Run("skips browser launch and accepts pasted callback", func(t *testing.T) {
		origLaunch := launchBrowser
		t.Cleanup(func() { launchBrowser = origLaunch })

		var launched atomic.Bool
		launchBrowser = func(context.Context, string) error {
			launched.Store(true)
			return nil
		}

		cmd := newAuthLoginCommand(nil)
		cmd.SetIn(strings.NewReader("http://" + serverAddr + termui.OAuthCallbackPath + "?state=s&code=c\n"))
		var promptOut syncBuffer
		var gotQuery url.Values
		err := waitForOAuthLogin(
			context.Background(),
			cmd,
			serverAddr,
			loginURL,
			true,
			termui.NewTransientOutput(io.Discard),
			&promptOut,
			make(chan error, 1),
			func(_ context.Context, query url.Values) error {
				gotQuery = query
				return nil
			},
		)
		if err != nil {
			t.Fatalf("waitForOAuthLogin() error = %v", err)
		}
		if launched.Load() {
			t.Fatal("launchBrowser was called despite --no-browser")
		}
		if gotQuery.Get("state") != "s" || gotQuery.Get("code") != "c" {
			t.Fatalf("finishLogin query = %v", gotQuery)
		}
		if !strings.Contains(promptOut.String(), "Callback URL: ") {
			t.Fatalf("expected callback paste prompt, got %q", promptOut.String())
		}
	})

	t.Run("skips browser launch and survives stdin read error until loopback callback", func(t *testing.T) {
		origLaunch := launchBrowser
		t.Cleanup(func() { launchBrowser = origLaunch })

		var launched atomic.Bool
		launchBrowser = func(context.Context, string) error {
			launched.Store(true)
			return nil
		}

		reader := &errReader{
			err:    errors.New("bad file descriptor"),
			failed: make(chan struct{}),
		}
		cmd := newAuthLoginCommand(nil)
		cmd.SetIn(reader)
		var promptOut syncBuffer
		resultChannel := make(chan error, 1)
		go func() {
			<-reader.failed
			resultChannel <- nil
		}()

		err := waitForOAuthLogin(
			context.Background(),
			cmd,
			serverAddr,
			loginURL,
			true,
			termui.NewTransientOutput(io.Discard),
			&promptOut,
			resultChannel,
			func(context.Context, url.Values) error {
				t.Error("manual finishLogin should not run when loopback callback succeeds")
				return nil
			},
		)
		if err != nil {
			t.Fatalf("waitForOAuthLogin() error = %v", err)
		}
		if launched.Load() {
			t.Fatal("launchBrowser was called despite --no-browser")
		}
	})

	t.Run("launches browser by default", func(t *testing.T) {
		origLaunch := launchBrowser
		origLookup := termui.LookupEnv
		t.Cleanup(func() {
			launchBrowser = origLaunch
			termui.LookupEnv = origLookup
		})
		termui.LookupEnv = func(string) (string, bool) { return "", false }

		launched := make(chan string, 1)
		launchBrowser = func(_ context.Context, target string) error {
			launched <- target
			return nil
		}

		cmd := newAuthLoginCommand(nil)
		cmd.SetIn(strings.NewReader(""))
		resultChannel := make(chan error, 1)
		go func() {
			<-launched
			resultChannel <- nil
		}()

		err := waitForOAuthLogin(
			context.Background(),
			cmd,
			serverAddr,
			loginURL,
			false,
			termui.NewTransientOutput(io.Discard),
			&syncBuffer{},
			resultChannel,
			func(context.Context, url.Values) error { return nil },
		)
		if err != nil {
			t.Fatalf("waitForOAuthLogin() error = %v", err)
		}
	})
}

func TestAuthLoginFlagsRegistered(t *testing.T) {
	cmd := newAuthLoginCommand(nil)
	for _, name := range []string{"no-switch", "no-browser", "insecure", "password-stdin", "auth-factor-token"} {
		if cmd.Flags().Lookup(name) == nil {
			t.Errorf("missing --%s flag on auth login", name)
		}
	}
}

func TestIsSSHSession(t *testing.T) {
	origLookup := termui.LookupEnv
	t.Cleanup(func() { termui.LookupEnv = origLookup })
	tests := []struct {
		name string
		env  map[string]string
		want bool
	}{
		{"local", map[string]string{}, false},
		{"empty", map[string]string{"SSH_CONNECTION": ""}, false},
		{"connection", map[string]string{"SSH_CONNECTION": "10.0.0.2 51234 10.0.0.1 22"}, true},
		{"client", map[string]string{"SSH_CLIENT": "10.0.0.2 51234 22"}, true},
		{"tty", map[string]string{"SSH_TTY": "/dev/pts/3"}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			termui.LookupEnv = func(name string) (string, bool) {
				value, ok := tt.env[name]
				return value, ok
			}
			if got := isSSHSession(); got != tt.want {
				t.Fatalf("isSSHSession() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestAuthLoginOAuthRejectedInNonInteractiveMode(t *testing.T) {
	cmd := newAuthLoginCommand(nil)
	cmd.SetContext(termui.WithUISettings(context.Background(), termui.UISettings{Interactive: termui.InteractiveNever}))
	cmd.SetArgs([]string{"alice.example"})
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)

	err := cmd.Execute()
	if err == nil || !strings.Contains(err.Error(), "interactive session") {
		t.Fatalf("Execute() error = %v, want interactive session error", err)
	}
}

func TestWaitForOAuthLoginFailsWhenBrowserAndPromptUnavailable(t *testing.T) {
	origBrowser := launchBrowser
	origIn := termui.IsTerminalInput
	origOut := termui.IsTerminal
	t.Cleanup(func() {
		launchBrowser = origBrowser
		termui.IsTerminalInput = origIn
		termui.IsTerminal = origOut
	})
	launchBrowser = func(context.Context, string) error { return errors.New("no browser") }
	termui.IsTerminalInput = func(io.Reader) bool { return false }
	termui.IsTerminal = func(io.Writer) bool { return false }

	cmd := &cobra.Command{}
	cmd.SetContext(termui.WithUISettings(context.Background(), termui.UISettings{Interactive: termui.InteractiveAuto}))
	cmd.SetIn(strings.NewReader(""))
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)

	var out bytes.Buffer
	err := waitForOAuthLogin(
		context.Background(),
		cmd,
		"127.0.0.1:12345",
		"https://example.com/oauth",
		false,
		termui.NewTransientOutput(&out),
		&out,
		make(chan error, 1),
		func(context.Context, url.Values) error { return nil },
	)
	if err == nil || !strings.Contains(err.Error(), "could not open browser") || !strings.Contains(err.Error(), "--password-stdin") {
		t.Fatalf("waitForOAuthLogin() error = %v, want actionable browser/non-interactive error", err)
	}
}

func TestRenderAuthSetupGitAndPinnedOutputs(t *testing.T) {
	result := &backend.AuthSetupGitResult{ //nolint:gosec // test fixture containing Git credential config names, not secrets
		Repo:              "alice.test/project",
		Knot:              "knot1.tangled.sh",
		CredentialConfig:  "credential.https://knot1.tangled.sh.helper",
		UseHTTPPathConfig: "credential.https://knot1.tangled.sh.useHttpPath",
		Helper:            "!tg auth git-credential",
		PinnedDID:         "did:plc:alice",
		PinnedHandle:      "alice.test",
	}

	var human bytes.Buffer
	renderAuthSetupGit(&human, result)
	wantHuman := "✓ Configured Git HTTPS credentials\n" +
		"  Repository  alice.test/project\n" +
		"  Knot  knot1.tangled.sh\n" +
		"  Config  credential.https://knot1.tangled.sh.helper\n" +
		"  HTTP Path  credential.https://knot1.tangled.sh.useHttpPath = true\n" +
		"  Helper  !tg auth git-credential\n" +
		"  Pinned  alice.test\n" +
		"  Pinned DID  did:plc:alice\n" +
		"  Pin Scope  local Git config (tangled.user)\n"
	if human.String() != wantHuman {
		t.Fatalf("renderAuthSetupGit() =\n%q\nwant:\n%q", human.String(), wantHuman)
	}

	var md bytes.Buffer
	if err := termui.RenderAuthSetupGitMarkdown(&md, result); err != nil {
		t.Fatalf("renderAuthSetupGitMarkdown() error = %v", err)
	}
	for _, snippet := range []string{"Configured Git HTTPS credentials", "alice.test/project", "`knot1.tangled.sh`", "`did:plc:alice`"} {
		if !strings.Contains(md.String(), snippet) {
			t.Fatalf("markdown missing %q:\n%s", snippet, md.String())
		}
	}

	var statusOut bytes.Buffer
	RenderAuthStatus(&statusOut, &backend.AuthStatusResult{
		Authenticated: true,
		Status:        backend.SessionStatusActive,
		Handle:        "alice.test",
		DID:           "did:plc:alice",
		Pinned:        true,
	})
	if !strings.Contains(statusOut.String(), "Pinned  .git/config (tangled.user)") {
		t.Fatalf("renderAuthStatus(pinned) = %q", statusOut.String())
	}

	var statusMD bytes.Buffer
	if err := termui.RenderAuthStatusMarkdown(&statusMD, &backend.AuthStatusResult{
		Authenticated: true,
		Status:        backend.SessionStatusActive,
		Handle:        "alice.test",
		DID:           "did:plc:alice",
		Pinned:        true,
	}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(statusMD.String(), "`tangled.user`") {
		t.Fatalf("renderAuthStatusMarkdown(pinned) = %q", statusMD.String())
	}

	var listOut bytes.Buffer
	renderAuthAccountList(&listOut, []backend.AuthAccountResult{
		{Active: true, Pinned: false, Handle: "alice.test", DID: "did:plc:alice", Method: "oauth"},
		{Active: false, Pinned: true, Handle: "bob.test", DID: "did:plc:bob", Method: "password"},
	})
	if !strings.Contains(listOut.String(), "pinned") {
		t.Fatalf("renderAuthAccountList(pinned) = %q", listOut.String())
	}
}

func TestRenderAuthStatus(t *testing.T) {
	tests := []struct {
		name   string
		result backend.AuthStatusResult
		want   string
	}{
		{
			name: "not logged in",
			want: "○ Not logged in\n  Action  tg auth login <handle>\n",
		},
		{
			name: "active",
			result: backend.AuthStatusResult{
				Authenticated: true,
				Status:        backend.SessionStatusActive,
				Handle:        "aly.codes",
				DID:           "did:plc:abc123",
			},
			want: "✓ Authenticated\n  Account  aly.codes\n  DID  did:plc:abc123\n  Session  Active\n",
		},
		{
			name: "expired",
			result: backend.AuthStatusResult{
				Authenticated: true,
				Status:        backend.SessionStatusExpired,
				Handle:        "aly.codes",
			},
			want: "! Session expired\n  Account  aly.codes\n  Action  tg auth login aly.codes\n",
		},
		{
			name: "unknown",
			result: backend.AuthStatusResult{
				Authenticated: true,
				Status:        backend.SessionStatusUnknown,
				Handle:        "aly.codes",
			},
			want: "? Could not verify session\n  Account  aly.codes\n  Reason  Network error\n  Retry  tg auth status\n",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var output bytes.Buffer
			RenderAuthStatus(&output, &tt.result)
			if got := output.String(); got != tt.want {
				t.Fatalf("renderAuthStatus() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestRenderAuthMessages(t *testing.T) {
	tests := []struct {
		name   string
		render func(*bytes.Buffer)
		want   string
	}{
		{
			name: "login",
			render: func(output *bytes.Buffer) {
				renderAuthLogin(output, "did:plc:abc123")
			},
			want: "✓ Logged in\n  DID  did:plc:abc123\n",
		},
		{
			name: "logout",
			render: func(output *bytes.Buffer) {
				renderAuthLogout(output, &backend.AuthLogoutResult{WasLoggedIn: true})
			},
			want: "✓ Logged out\n",
		},
		{
			name: "switch",
			render: func(output *bytes.Buffer) {
				renderAuthSwitch(output, &backend.AuthAccountResult{
					Handle: "aly.codes",
					DID:    "did:plc:abc123",
					Method: "oauth",
				})
			},
			want: "✓ Active account changed\n  Account  aly.codes\n  DID  did:plc:abc123\n  Method  oauth\n",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var output bytes.Buffer
			tt.render(&output)
			if got := output.String(); got != tt.want {
				t.Fatalf("render() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestAuthStatusRejectsOperand(t *testing.T) {
	cmd := newAuthStatusCommand(nil)
	if err := cmd.ValidateArgs([]string{"someone.test"}); err == nil {
		t.Fatal("auth status accepted an account argument")
	}
}

func TestPromptAuthFactorTokenAndDelegationRendering(t *testing.T) {
	var prompt bytes.Buffer
	code, err := promptAuthFactorToken(strings.NewReader("  654321 \n"), &prompt)
	if err != nil {
		t.Fatalf("promptAuthFactorToken() error = %v", err)
	}
	if code != "654321" || !strings.Contains(prompt.String(), "Two-factor") {
		t.Fatalf("code=%q prompt=%q", code, prompt.String())
	}

	delegation := &backend.AuthDelegationResult{
		Active:           true,
		DID:              "did:plc:org",
		Handle:           "acme.test",
		Method:           "password",
		ControllerDID:    "did:plc:alice",
		ControllerHandle: "alice.test",
	}
	var out bytes.Buffer
	renderAuthDelegation(&out, delegation)
	if !strings.Contains(out.String(), "Acting as organization") || !strings.Contains(out.String(), "alice.test") {
		t.Fatalf("renderAuthDelegation = %s", out.String())
	}

	var md bytes.Buffer
	if err := termui.RenderAuthDelegationMarkdown(&md, delegation); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(md.String(), "Acting as organization") || !strings.Contains(md.String(), "did:plc:alice") {
		t.Fatalf("renderAuthDelegationMarkdown = %s", md.String())
	}

	status := &backend.AuthStatusResult{
		Authenticated:    true,
		Status:           backend.SessionStatusActive,
		DID:              "did:plc:org",
		Handle:           "acme.test",
		ControllerDID:    "did:plc:alice",
		ControllerHandle: "alice.test",
	}
	var statusMD bytes.Buffer
	if err := termui.RenderAuthStatusMarkdown(&statusMD, status); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(statusMD.String(), "Controller") || !strings.Contains(statusMD.String(), "did:plc:alice") {
		t.Fatalf("renderAuthStatusMarkdown = %s", statusMD.String())
	}
}

func TestQuietModePreservesPartialFailureDiagnostics(t *testing.T) {
	var stdout, stderr bytes.Buffer
	cmd := &cobra.Command{}
	cmd.Flags().Bool("quiet", true, "")
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)

	renderPullCreate(cmd, &backend.PRCreateResult{
		URI:         "at://did:plc:repo/org.tangled.track.ticket/1",
		PatchStatus: backend.PatchRejected,
	})
	if !strings.Contains(stderr.String(), "patch was rejected") {
		t.Fatalf("quiet mode suppressed partial-failure diagnostic: %q", stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	renderPullCreate(cmd, &backend.PRCreateResult{
		URI:  "at://did:plc:repo/org.tangled.track.ticket/1",
		Head: "feat",
		Base: "main",
	})
	if stdout.Len() != 0 {
		t.Fatalf("quiet mode printed routine PR confirmation: %q", stdout.String())
	}

	stderr.Reset()
	renderRepoCreate(cmd, &backend.RepoCreateResult{
		Handle:   "alice.example",
		Name:     "demo",
		RepoDID:  "did:plc:repo123",
		Declared: false,
	})
	if !strings.Contains(stderr.String(), "no confirmed owner declaration") {
		t.Fatalf("quiet mode suppressed repo create partial-failure diagnostic: %q", stderr.String())
	}
}

type fakeQuietSecretService struct{}

func (fakeQuietSecretService) TargetFromCWD(context.Context) (backend.Target, error) {
	return backend.Target{Handle: "alice.example", Repo: "demo"}, nil
}

func (fakeQuietSecretService) AddSecret(_ context.Context, _ backend.Target, key, _ string) (*backend.SecretAddResult, error) {
	return &backend.SecretAddResult{Key: key, Added: true}, nil
}

func (fakeQuietSecretService) DeleteSecret(_ context.Context, _ backend.Target, key string) (*backend.SecretDeleteResult, error) {
	return &backend.SecretDeleteResult{Key: key, Deleted: true}, nil
}

func TestSecretCommandsQuietStatusParity(t *testing.T) {
	runCmd := func(t *testing.T, sub *cobra.Command, args ...string) (string, string) {
		t.Helper()
		root := &cobra.Command{Use: "tg", SilenceErrors: true, SilenceUsage: true}
		termui.ConfigureRoot(root)
		secretCmd := &cobra.Command{Use: "secret"}
		secretCmd.AddCommand(sub)
		root.AddCommand(secretCmd)
		var stdout, stderr bytes.Buffer
		root.SetOut(&stdout)
		root.SetErr(&stderr)
		root.SetIn(strings.NewReader("synth-secret-stdin\n"))
		root.SetArgs(append([]string{"secret"}, args...))
		if err := root.Execute(); err != nil {
			t.Fatalf("Execute(%v) error = %v stderr = %q", args, err, stderr.String())
		}
		return stdout.String(), stderr.String()
	}

	svc := fakeQuietSecretService{}
	if out, errOut := runCmd(t, newSecretAddCommand(svc), "add", "DEPLOY_TOKEN", "--quiet"); out != "" || errOut != "" {
		t.Fatalf("secret add --quiet stdout=%q stderr=%q, want empty", out, errOut)
	}
	if out, _ := runCmd(t, newSecretAddCommand(svc), "add", "DEPLOY_TOKEN", "--quiet", "--json"); !strings.Contains(out, `"key": "DEPLOY_TOKEN"`) {
		t.Fatalf("secret add --quiet --json stdout=%q, want JSON payload", out)
	}
	if out, _ := runCmd(t, newSecretAddCommand(svc), "add", "DEPLOY_TOKEN", "--quiet", "-T", "key"); strings.TrimSpace(out) != "DEPLOY_TOKEN" {
		t.Fatalf("secret add --quiet -T key stdout=%q, want DEPLOY_TOKEN", out)
	}
	if out, errOut := runCmd(t, newSecretDeleteCommand(svc), "delete", "DEPLOY_TOKEN", "--quiet"); out != "" || errOut != "" {
		t.Fatalf("secret delete --quiet stdout=%q stderr=%q, want empty", out, errOut)
	}
	if out, _ := runCmd(t, newSecretDeleteCommand(svc), "delete", "DEPLOY_TOKEN", "--quiet", "--json"); !strings.Contains(out, `"key": "DEPLOY_TOKEN"`) {
		t.Fatalf("secret delete --quiet --json stdout=%q, want JSON payload", out)
	}
}

func TestRenderActorViewsAndMarkdown(t *testing.T) {
	profile := &backend.ActorProfileResult{
		DID:                "did:plc:alice",
		Handle:             "alice.test",
		HasProfile:         true,
		URI:                "at://did:plc:alice/org.tangled.actor.profile/self",
		Description:        "Hello \x1b[31mworld",
		Location:           "NYC",
		Pronouns:           "she/her",
		Labels:             []string{"bot", "custom-label"},
		Links:              []string{"https://example.com"},
		PinnedRepositories: []string{"at://did:plc:alice/org.tangled.repo/\x1b[31mrepo"},
	}
	var out bytes.Buffer
	renderActorProfile(&out, profile)
	if strings.Contains(out.String(), "\x1b") {
		t.Fatalf("terminal profile retained control char: %q", out.String())
	}
	if !strings.Contains(out.String(), "alice.test") || !strings.Contains(out.String(), "NYC") || !strings.Contains(out.String(), "bot, custom-label") {
		t.Fatalf("profile output = %s", out.String())
	}

	var md bytes.Buffer
	if err := termui.RenderActorProfileMarkdown(&md, profile); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(md.String(), "# alice.test") || !strings.Contains(md.String(), "NYC") || !strings.Contains(md.String(), "bot, custom-label") {
		t.Fatalf("profile markdown = %s", md.String())
	}

	activity := &backend.ActorActivityResult{
		DID:       "did:plc:alice",
		Handle:    "alice.test",
		Months:    []backend.ActorActivityMonth{{Start: "2026-10-01T00:00:00Z", Commits: 5, CommitRepoCount: 2}},
		Truncated: true,
	}
	var actMD bytes.Buffer
	if err := termui.RenderActorActivityMarkdown(&actMD, activity); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(actMD.String(), "2026-10") || !strings.Contains(actMD.String(), "| 5 |") || !strings.Contains(actMD.String(), "truncated by server limit") {
		t.Fatalf("activity markdown = %s", actMD.String())
	}

	var searchMD bytes.Buffer
	if err := termui.RenderActorSearchMarkdown(&searchMD, &backend.ActorSearchResult{
		Actors: []backend.ActorSearchMatch{{DID: "did:plc:alice", Handle: "alice.test"}},
	}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(searchMD.String(), "alice.test") {
		t.Fatalf("search markdown = %s", searchMD.String())
	}

	var commitMD bytes.Buffer
	if err := termui.RenderLatestCommitMarkdown(&commitMD, &backend.LatestCommitResult{
		DID: "did:plc:alice", HostKind: "pds", Host: "https://pds.example", CID: "bafycid", Rev: "3m7k", Time: "2026-10-01T00:00:00Z",
	}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(commitMD.String(), "`3m7k`") || !strings.Contains(commitMD.String(), "`bafycid`") {
		t.Fatalf("commit markdown = %s", commitMD.String())
	}
}

type failingStreamWriter struct{}

func (failingStreamWriter) Write([]byte) (int, error) {
	return 0, errors.New("disk full")
}

func TestRenderStreamEventHumanAndMarkdown(t *testing.T) {
	active := true
	events := []backend.StreamEvent{
		{
			Cursor:     100,
			Time:       "bad-ts\x1b[31m",
			DID:        "did:plc:repo",
			Kind:       "commit",
			Operation:  "create",
			Collection: "org.tangled.feed.comment",
			RKey:       "3m7k",
			URI:        "at://did:plc:repo/org.tangled.feed.comment/3m7k",
			CID:        "bafycid",
		},
		{
			Cursor: 101,
			Time:   "2026-10-01T00:00:00Z",
			DID:    "did:plc:alice",
			Kind:   "identity",
			Handle: "alice.test",
		},
		{
			Cursor: 102,
			Time:   "2026-10-01T00:00:01Z",
			DID:    "did:plc:alice",
			Kind:   "account",
			Active: &active,
			Status: "active",
		},
	}

	var term bytes.Buffer
	var md bytes.Buffer
	for _, ev := range events {
		if err := renderStreamEvent(&term, ev); err != nil {
			t.Fatal(err)
		}
		if err := renderStreamEventMarkdown(&md, ev); err != nil {
			t.Fatal(err)
		}
	}
	if err := renderStreamEvent(failingStreamWriter{}, events[0]); err == nil {
		t.Fatal("renderStreamEvent ignored write error")
	}
	if strings.Contains(term.String(), "\x1b") {
		t.Fatalf("terminal stream output retained escape sequence: %q", term.String())
	}
	if !strings.Contains(term.String(), "commit/create") || !strings.Contains(term.String(), "alice.test") || !strings.Contains(term.String(), "active=true") {
		t.Fatalf("terminal output = %s", term.String())
	}
	if !strings.Contains(md.String(), "`commit/create`") || !strings.Contains(md.String(), "handle=alice.test") {
		t.Fatalf("markdown output = %s", md.String())
	}
}

func TestCompleteStreamCollections(t *testing.T) {
	all := completeStreamCollections("")
	if len(all) != 6 {
		t.Fatalf("len(all) = %d (%v), want 6", len(all), all)
	}
	re := completeStreamCollections("re")
	wantRe := []string{"refs\torg.tangled.git.refs", "reaction\torg.tangled.feed.reaction"}
	if !slices.Equal(re, wantRe) {
		t.Fatalf("complete(re) = %v, want %v", re, wantRe)
	}
	comma := completeStreamCollections("refs,re")
	wantComma := []string{"refs,reaction\torg.tangled.feed.reaction"}
	if !slices.Equal(comma, wantComma) {
		t.Fatalf("complete(refs,re) = %v, want %v", comma, wantComma)
	}
}

type fakeWebService struct {
	cwdTarget   backend.Target
	cwdErr      error
	cwdCalls    int
	repoURL     string
	issueURL    string
	pullURL     string
	commentURL  string
	pipelineURL string
	err         error

	gotTarget   backend.Target
	gotID       string
	gotWorkflow string
	gotViewOpts app.ViewOptions
	viewCalled  bool
}

func (f *fakeWebService) TargetFromCWD(context.Context) (backend.Target, error) {
	f.cwdCalls++
	return f.cwdTarget, f.cwdErr
}

func (f *fakeWebService) RepoWebURL(_, _ string) string {
	return f.repoURL
}

func (f *fakeWebService) ResolveRepoWebURL(_ context.Context, target backend.Target) (string, error) {
	f.gotTarget = target
	return f.repoURL, f.err
}

func (f *fakeWebService) IssueWebURL(_ context.Context, target backend.Target, rkey string) (string, error) {
	f.gotTarget = target
	f.gotID = rkey
	return f.issueURL, f.err
}

func (f *fakeWebService) PullWebURL(_ context.Context, target backend.Target, rkey string, opts ...app.ViewOptions) (string, error) {
	f.gotTarget = target
	f.gotID = rkey
	if len(opts) > 0 {
		f.gotViewOpts = opts[0]
	}
	return f.pullURL, f.err
}

func (f *fakeWebService) CommentWebURL(_ context.Context, target backend.Target, commentRef string) (string, error) {
	f.gotTarget = target
	f.gotID = commentRef
	return f.commentURL, f.err
}

func (f *fakeWebService) PipelineWebURL(_ context.Context, target backend.Target, pipelineID, workflow string) (string, error) {
	f.gotTarget = target
	f.gotID = pipelineID
	f.gotWorkflow = workflow
	return f.pipelineURL, f.err
}

func (f *fakeWebService) ViewIssue(context.Context, backend.Target, string, ...app.ViewOptions) (*backend.ViewResult, error) {
	f.viewCalled = true
	return nil, errors.New("unexpected ViewIssue call")
}

func (f *fakeWebService) ViewPull(context.Context, backend.Target, string, ...app.ViewOptions) (*backend.ViewResult, error) {
	f.viewCalled = true
	return nil, errors.New("unexpected ViewPull call")
}

func (f *fakeWebService) ViewPipeline(context.Context, backend.Target, string) (*backend.Pipeline, error) {
	f.viewCalled = true
	return nil, errors.New("unexpected ViewPipeline call")
}

func (f *fakeWebService) ViewRepo(context.Context, backend.Target) (*backend.RepoItem, error) {
	f.viewCalled = true
	return nil, errors.New("unexpected ViewRepo call")
}

func (f *fakeWebService) PipelineStatus(context.Context, backend.Target, ...backend.PipelineStatusOptions) (*backend.PipelineStatusResult, error) {
	return nil, errors.New("unexpected PipelineStatus call")
}

func (f *fakeWebService) RepoReadme(context.Context, backend.Target) (string, error) {
	return "", nil
}

func (f *fakeWebService) RepoReadmeImage(context.Context, string, string) ([]byte, error) {
	return nil, errors.New("no image")
}

func stubBrowserOpener(t *testing.T, fn func(context.Context, string) error) {
	t.Helper()
	prev := OpenBrowseURL
	OpenBrowseURL = fn
	t.Cleanup(func() { OpenBrowseURL = prev })
}

func wrapCommandWithOutputFlags(cmd *cobra.Command) *cobra.Command {
	root := &cobra.Command{Use: "tg", SilenceErrors: true, SilenceUsage: true}
	root.PersistentFlags().Bool("json", false, "Print JSON output")
	root.PersistentFlags().Bool("markdown", false, "Print raw Markdown output")
	root.AddCommand(cmd)
	return root
}

func TestBrowseCommand(t *testing.T) {
	t.Run("opens repo, issue, pull, comment, and pipeline in browser", func(t *testing.T) {
		tests := []struct {
			name         string
			args         []string
			wantURL      string
			wantTarget   backend.Target
			wantID       string
			wantWorkflow string
			wantCWDCalls int
		}{
			{
				name:       "repo positional bare DID",
				args:       []string{"browse", "did:plc:repo"},
				wantURL:    "https://tangled.org/alice.test/demo",
				wantTarget: backend.Target{RepoDID: "did:plc:repo"},
			},
			{
				name:         "repo from CWD",
				args:         []string{"browse"},
				wantURL:      "https://tangled.org/alice.test/demo",
				wantTarget:   backend.Target{Handle: "alice.test", Repo: "demo"},
				wantCWDCalls: 1,
			},
			{
				name:       "issue via --repo",
				args:       []string{"browse", "--repo", "alice.test/demo", "--issue", "109"},
				wantURL:    "https://tangled.org/alice.test/demo/issues/109",
				wantTarget: backend.Target{Handle: "alice.test", Repo: "demo"},
				wantID:     "109",
			},
			{
				name:       "pull request via positional repo",
				args:       []string{"browse", "alice.test/demo", "--pr", "123"},
				wantURL:    "https://tangled.org/alice.test/demo/pulls/123",
				wantTarget: backend.Target{Handle: "alice.test", Repo: "demo"},
				wantID:     "123",
			},
			{
				name:         "comment rkey from CWD",
				args:         []string{"browse", "--comment", "3n45dvaryg4uu"},
				wantURL:      "https://tangled.org/alice.test/demo/issues/109#comment-3n45dvaryg4uu",
				wantTarget:   backend.Target{Handle: "alice.test", Repo: "demo"},
				wantID:       "3n45dvaryg4uu",
				wantCWDCalls: 1,
			},
			{
				name:       "comment AT-URI skips CWD detection",
				args:       []string{"browse", "--comment", "at://did:plc:repo/org.tangled.feed.comment/3n45dvaryg4uu"},
				wantURL:    "https://tangled.org/alice.test/demo/issues/109#comment-3n45dvaryg4uu",
				wantTarget: backend.Target{},
				wantID:     "at://did:plc:repo/org.tangled.feed.comment/3n45dvaryg4uu",
			},
			{
				name:       "comment AT-URI with explicit repo passes target for validation",
				args:       []string{"browse", "-R", "alice.test/demo", "--comment", "at://did:plc:repo/org.tangled.feed.comment/3n45dvaryg4uu"},
				wantURL:    "https://tangled.org/alice.test/demo/issues/109#comment-3n45dvaryg4uu",
				wantTarget: backend.Target{Handle: "alice.test", Repo: "demo"},
				wantID:     "at://did:plc:repo/org.tangled.feed.comment/3n45dvaryg4uu",
			},
			{
				name:         "pipeline with explicit workflow",
				args:         []string{"browse", "-R", "alice.test/demo", "--pipeline", "3n4vbepgd4m22", "--workflow", "test.yml"},
				wantURL:      "https://tangled.org/alice.test/demo/pipelines/3n4vbepgd4m22/workflow/test.yml",
				wantTarget:   backend.Target{Handle: "alice.test", Repo: "demo"},
				wantID:       "3n4vbepgd4m22",
				wantWorkflow: "test.yml",
			},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				svc := &fakeWebService{
					cwdTarget:   backend.Target{Handle: "alice.test", Repo: "demo"},
					repoURL:     "https://tangled.org/alice.test/demo",
					issueURL:    "https://tangled.org/alice.test/demo/issues/109",
					pullURL:     "https://tangled.org/alice.test/demo/pulls/123",
					commentURL:  "https://tangled.org/alice.test/demo/issues/109#comment-3n45dvaryg4uu",
					pipelineURL: "https://tangled.org/alice.test/demo/pipelines/3n4vbepgd4m22/workflow/test.yml",
				}
				var opened string
				stubBrowserOpener(t, func(_ context.Context, rawURL string) error {
					opened = rawURL
					return nil
				})

				root := wrapCommandWithOutputFlags(NewBrowseCommand(svc))
				var stdout, stderr bytes.Buffer
				root.SetOut(&stdout)
				root.SetErr(&stderr)
				root.SetArgs(tt.args)
				if err := root.Execute(); err != nil {
					t.Fatalf("Execute(%v) error = %v", tt.args, err)
				}
				if opened != tt.wantURL {
					t.Fatalf("opened = %q, want %q", opened, tt.wantURL)
				}
				if svc.gotTarget != tt.wantTarget {
					t.Fatalf("target = %+v, want %+v", svc.gotTarget, tt.wantTarget)
				}
				if svc.gotID != tt.wantID {
					t.Fatalf("id = %q, want %q", svc.gotID, tt.wantID)
				}
				if svc.gotWorkflow != tt.wantWorkflow {
					t.Fatalf("workflow = %q, want %q", svc.gotWorkflow, tt.wantWorkflow)
				}
				if svc.cwdCalls != tt.wantCWDCalls {
					t.Fatalf("cwdCalls = %d, want %d", svc.cwdCalls, tt.wantCWDCalls)
				}
				if !strings.Contains(stderr.String(), tt.wantURL) {
					t.Fatalf("stderr = %q, want URL %q", stderr.String(), tt.wantURL)
				}
				if stdout.Len() != 0 {
					t.Fatalf("stdout = %q, want empty", stdout.String())
				}
			})
		}
	})

	t.Run("no-browser prints plain, json, and markdown without launching browser", func(t *testing.T) {
		const wantURL = "https://tangled.org/alice.test/demo/issues/109#comment-3n45dvaryg4uu"
		launched := false
		stubBrowserOpener(t, func(context.Context, string) error {
			launched = true
			return nil
		})

		svc := &fakeWebService{commentURL: wantURL}

		// Plain
		root := wrapCommandWithOutputFlags(NewBrowseCommand(svc))
		var out bytes.Buffer
		root.SetOut(&out)
		root.SetErr(&bytes.Buffer{})
		root.SetArgs([]string{"browse", "--no-browser", "--comment", "at://did:plc:repo/org.tangled.feed.comment/3n45dvaryg4uu"})
		if err := root.Execute(); err != nil {
			t.Fatalf("plain --no-browser error = %v", err)
		}
		if out.String() != wantURL+"\n" {
			t.Fatalf("plain output = %q, want %q", out.String(), wantURL+"\n")
		}

		// JSON
		root = wrapCommandWithOutputFlags(NewBrowseCommand(svc))
		out.Reset()
		root.SetOut(&out)
		root.SetErr(&bytes.Buffer{})
		root.SetArgs([]string{"browse", "-n", "--json", "--comment", "at://did:plc:repo/org.tangled.feed.comment/3n45dvaryg4uu"})
		if err := root.Execute(); err != nil {
			t.Fatalf("json --no-browser error = %v", err)
		}
		var parsed backend.BrowseResult
		if err := json.Unmarshal(out.Bytes(), &parsed); err != nil || parsed.URL != wantURL {
			t.Fatalf("json output = %q (err=%v), want URL %q", out.String(), err, wantURL)
		}

		// Markdown
		root = wrapCommandWithOutputFlags(NewBrowseCommand(svc))
		out.Reset()
		root.SetOut(&out)
		root.SetErr(&bytes.Buffer{})
		root.SetArgs([]string{"browse", "-n", "--markdown", "--comment", "at://did:plc:repo/org.tangled.feed.comment/3n45dvaryg4uu"})
		if err := root.Execute(); err != nil {
			t.Fatalf("markdown --no-browser error = %v", err)
		}
		if out.String() != wantURL+"\n" {
			t.Fatalf("markdown output = %q, want %q", out.String(), wantURL+"\n")
		}
		if launched {
			t.Fatal("browser was launched despite --no-browser")
		}
	})

	t.Run("validation errors", func(t *testing.T) {
		tests := []struct {
			name    string
			args    []string
			wantErr string
		}{
			{"workflow without pipeline", []string{"browse", "--workflow", "test.yml"}, "--workflow requires --pipeline"},
			{"positional and repo flag", []string{"browse", "alice.test/demo", "--repo", "bob.test/other"}, "not both"},
			{"json without no-browser", []string{"browse", "alice.test/demo", "--json"}, "--no-browser"},
			{"markdown without no-browser", []string{"browse", "alice.test/demo", "--markdown"}, "--no-browser"},
			{"mutually exclusive flags", []string{"browse", "--issue", "1", "--pr", "2"}, "if any flags in the group"},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				svc := &fakeWebService{}
				root := wrapCommandWithOutputFlags(NewBrowseCommand(svc))
				root.SetOut(&bytes.Buffer{})
				root.SetErr(&bytes.Buffer{})
				root.SetArgs(tt.args)
				err := root.Execute()
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("Execute(%v) error = %v, want substring %q", tt.args, err, tt.wantErr)
				}
			})
		}
	})
}

func TestViewCommandsWebFlag(t *testing.T) {
	tests := []struct {
		name         string
		build        func(*fakeWebService) *cobra.Command
		args         []string
		wantURL      string
		wantID       string
		wantWorkflow string
	}{
		{
			name:    "issue view --web",
			build:   func(s *fakeWebService) *cobra.Command { return newIssueViewCommand(s) },
			args:    []string{"view", "109", "-R", "alice.test/demo", "--web"},
			wantURL: "https://tangled.org/alice.test/demo/issues/109",
			wantID:  "109",
		},
		{
			name:    "pr view --web",
			build:   func(s *fakeWebService) *cobra.Command { return newPRViewCommand(s) },
			args:    []string{"view", "123", "-R", "alice.test/demo", "-w"},
			wantURL: "https://tangled.org/alice.test/demo/pulls/123",
			wantID:  "123",
		},
		{
			name:    "pr view --web infers current branch without record key",
			build:   func(s *fakeWebService) *cobra.Command { return newPRViewCommand(s) },
			args:    []string{"view", "-R", "alice.test/demo", "--source-repo", "bob.test/demo", "-w"},
			wantURL: "https://tangled.org/alice.test/demo/pulls/123",
			wantID:  "",
		},
		{
			name:         "pipeline view --web with workflow",
			build:        func(s *fakeWebService) *cobra.Command { return newPipelineViewCommand(s) },
			args:         []string{"view", "3n4vbepgd4m22", "-R", "alice.test/demo", "--web", "--workflow", "test.yml"},
			wantURL:      "https://tangled.org/alice.test/demo/pipelines/3n4vbepgd4m22/workflow/test.yml",
			wantID:       "3n4vbepgd4m22",
			wantWorkflow: "test.yml",
		},
		{
			name:    "repo view --web",
			build:   func(s *fakeWebService) *cobra.Command { return newRepoViewCommand(s) },
			args:    []string{"view", "alice.test/demo", "--web"},
			wantURL: "https://tangled.org/alice.test/demo",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc := &fakeWebService{
				repoURL:     "https://tangled.org/alice.test/demo",
				issueURL:    "https://tangled.org/alice.test/demo/issues/109",
				pullURL:     "https://tangled.org/alice.test/demo/pulls/123",
				pipelineURL: "https://tangled.org/alice.test/demo/pipelines/3n4vbepgd4m22/workflow/test.yml",
			}
			var opened string
			stubBrowserOpener(t, func(_ context.Context, rawURL string) error {
				opened = rawURL
				return nil
			})

			root := wrapCommandWithOutputFlags(tt.build(svc))
			var stdout, stderr bytes.Buffer
			root.SetOut(&stdout)
			root.SetErr(&stderr)
			root.SetArgs(tt.args)
			if err := root.Execute(); err != nil {
				t.Fatalf("Execute(%v) error = %v", tt.args, err)
			}
			if opened != tt.wantURL {
				t.Fatalf("opened = %q, want %q", opened, tt.wantURL)
			}
			if svc.gotID != tt.wantID {
				t.Fatalf("id = %q, want %q", svc.gotID, tt.wantID)
			}
			if svc.gotWorkflow != tt.wantWorkflow {
				t.Fatalf("workflow = %q, want %q", svc.gotWorkflow, tt.wantWorkflow)
			}
			if svc.viewCalled {
				t.Fatal("view method was called when --web was set")
			}
			if !strings.Contains(stderr.String(), tt.wantURL) {
				t.Fatalf("stderr = %q, want URL %q", stderr.String(), tt.wantURL)
			}
		})
	}

	t.Run("rejects --web with --json or --markdown", func(t *testing.T) {
		for _, formatFlag := range []string{"--json", "--markdown"} {
			for _, tc := range []struct {
				name  string
				build func(*fakeWebService) *cobra.Command
				args  []string
			}{
				{"issue", func(s *fakeWebService) *cobra.Command { return newIssueViewCommand(s) }, []string{"view", "109", "--web", formatFlag}},
				{"pr", func(s *fakeWebService) *cobra.Command { return newPRViewCommand(s) }, []string{"view", "123", "--web", formatFlag}},
				{"pipeline", func(s *fakeWebService) *cobra.Command { return newPipelineViewCommand(s) }, []string{"view", "p1", "--web", formatFlag}},
				{"repo", func(s *fakeWebService) *cobra.Command { return newRepoViewCommand(s) }, []string{"view", "alice.test/demo", "--web", formatFlag}},
			} {
				t.Run(tc.name+"/"+formatFlag, func(t *testing.T) {
					svc := &fakeWebService{}
					root := wrapCommandWithOutputFlags(tc.build(svc))
					root.SetOut(&bytes.Buffer{})
					root.SetErr(&bytes.Buffer{})
					root.SetArgs(tc.args)
					err := root.Execute()
					if err == nil || !strings.Contains(err.Error(), "--web cannot be used with --json or --markdown") {
						t.Fatalf("Execute(%v) error = %v", tc.args, err)
					}
				})
			}
		}
	})

	t.Run("pipeline view rejects --workflow without --web", func(t *testing.T) {
		svc := &fakeWebService{}
		root := wrapCommandWithOutputFlags(newPipelineViewCommand(svc))
		root.SetOut(&bytes.Buffer{})
		root.SetErr(&bytes.Buffer{})
		root.SetArgs([]string{"view", "p1", "--workflow", "test.yml"})
		err := root.Execute()
		if err == nil || !strings.Contains(err.Error(), "--workflow requires --web") {
			t.Fatalf("error = %v, want --workflow requires --web", err)
		}
	})

	t.Run("openInBrowser refuses non-http URLs", func(t *testing.T) {
		cmd := &cobra.Command{Use: "test"}
		cmd.SetErr(&bytes.Buffer{})
		if err := openInBrowser(cmd, "file:///etc/passwd"); err == nil {
			t.Fatal("openInBrowser accepted file:// URL")
		}
	})
}

func TestRenderKnotIdentityAndRecordMarkdown(t *testing.T) {
	var knotMD bytes.Buffer
	if err := termui.RenderKnotInfoMarkdown(&knotMD, &backend.KnotInfoResult{
		Host: "knot1.example", DID: "did:web:knot1.example", Version: "1.0.0", Capabilities: []string{"knot-social-writes"}, Healthy: true, HealthStatus: 200, HealthLatencyMs: 9,
	}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(knotMD.String(), "knot1.example") || !strings.Contains(knotMD.String(), "ok (HTTP 200, 9ms)") {
		t.Fatalf("knot markdown = %s", knotMD.String())
	}

	var identMD bytes.Buffer
	if err := termui.RenderIdentityMarkdown(&identMD, &backend.IdentityResult{
		DID: "did:plc:repo", Kind: "repo", Knot: "knot1.example",
		Services: []backend.IdentityService{{ID: "#tangled_knot", Type: "TangledKnot", Endpoint: "https://knot1.example"}},
	}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(identMD.String(), "repo") || !strings.Contains(identMD.String(), "#tangled_knot") {
		t.Fatalf("identity markdown = %s", identMD.String())
	}

	var recMD bytes.Buffer
	if err := termui.RenderRecordResultMarkdown(&recMD, &backend.RecordResult{
		URI: "at://did:plc:repo/org.tangled.track.ticket/1", CID: "bafy1", HostKind: "knot", Host: "https://knot1.example", Value: json.RawMessage(`{"title":"hi"}`),
	}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(recMD.String(), "```json") || !strings.Contains(recMD.String(), `"title":"hi"`) {
		t.Fatalf("record markdown = %s", recMD.String())
	}

	var histMD bytes.Buffer
	history := &backend.RecordHistoryResult{
		URI: "at://did:plc:repo/org.tangled.track.ticket/1", Host: "https://knot1.example",
		Versions: []backend.RecordHistoryEntry{{
			ChangeID:  "c1",
			Editor:    "did:plc:alice",
			CreatedAt: "bad-date\x1b[31m",
			CID:       "bafy1",
			Attested:  true,
			Value:     json.RawMessage(`{"title":"hello"}`),
		}},
		UnreadEditors: []backend.RecordHistoryUnread{{Editor: "did:plc:bob", Error: "pds offline"}},
	}
	if err := termui.RenderRecordHistoryMarkdown(&histMD, history); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(histMD.String(), "`c1`") || !strings.Contains(histMD.String(), "attested") ||
		!strings.Contains(histMD.String(), `"title":"hello"`) || !strings.Contains(histMD.String(), "did:plc:bob") {
		t.Fatalf("history markdown = %s", histMD.String())
	}

	var histTerm bytes.Buffer
	renderRecordHistory(&histTerm, history)
	if strings.Contains(histTerm.String(), "\x1b") {
		t.Fatalf("terminal history retained control char: %q", histTerm.String())
	}
	if !strings.Contains(histTerm.String(), `"title": "hello"`) || !strings.Contains(histTerm.String(), "did:plc:bob") {
		t.Fatalf("terminal history missing values or warning: %s", histTerm.String())
	}

	var membersTerm bytes.Buffer
	renderKnotMembers(&membersTerm, &backend.KnotMemberListResult{
		Host: "knot1.example", KnotDID: "did:web:knot1.example",
		Items: []backend.KnotMember{{DID: "did:plc:alice", Handle: "alice.test", CreatedAt: "invalid\x1b[31mts"}},
	})
	if strings.Contains(membersTerm.String(), "\x1b") {
		t.Fatalf("terminal knot members retained control char: %q", membersTerm.String())
	}
}

type fakeAvatarFetcher struct {
	calls   int
	avatars map[string][]byte
}

func (f *fakeAvatarFetcher) ActorAvatars(_ context.Context, dids []string) map[string][]byte {
	f.calls++
	out := make(map[string][]byte, len(dids))
	for _, did := range dids {
		if png, ok := f.avatars[did]; ok {
			out[did] = png
		}
	}
	return out
}

func TestAvatarLoadingAndRenderingRespectsGraphicsPolicy(t *testing.T) {
	origTerm := termui.IsTerminal
	origWidth := termui.TerminalWidth
	prev := termui.GetTerminalConfig()
	t.Cleanup(func() {
		termui.IsTerminal = origTerm
		termui.TerminalWidth = origWidth
		termui.SetTerminalConfig(prev)
	})
	termui.IsTerminal = func(io.Writer) bool { return true }
	termui.TerminalWidth = func(io.Writer) int { return 100 }
	t.Setenv("NO_COLOR", "")
	t.Setenv("TERM", "xterm-kitty")
	t.Setenv("TMUX", "")

	fetcher := &fakeAvatarFetcher{
		avatars: map[string][]byte{
			"did:plc:alice": {0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a},
		},
	}

	t.Run("graphics=none skips avatar fetching completely", func(t *testing.T) {
		termui.SetTerminalConfig(termui.TerminalConfig{Color: termui.ColorAuto, Graphics: termui.GraphicsNone})
		var buf bytes.Buffer
		avatars := termui.LoadAvatarsForWriter(context.Background(), fetcher, &buf, []string{"did:plc:alice"})
		if avatars != nil {
			t.Fatal("expected nil avatarSet when graphics=none")
		}
		if fetcher.calls != 0 {
			t.Fatalf("expected 0 avatar fetch calls when graphics=none, got %d", fetcher.calls)
		}
	})

	t.Run("graphics=auto on xterm-kitty transmits and renders placeholders across views", func(t *testing.T) {
		termui.SetTerminalConfig(termui.TerminalConfig{Color: termui.ColorAuto, Graphics: termui.GraphicsAuto})
		var buf bytes.Buffer
		avatars := termui.LoadAvatarsForWriter(context.Background(), fetcher, &buf, []string{"did:plc:alice"})
		if avatars == nil {
			t.Fatal("expected non-nil avatarSet on xterm-kitty")
		}
		avatars.Transmit(&buf)
		renderActorProfileWithAvatars(&buf, &backend.ActorProfileResult{
			DID:        "did:plc:alice",
			Handle:     "alice.example",
			HasProfile: true,
		}, avatars)
		out := buf.String()
		if !strings.Contains(out, "\x1b_Ga=T,U=1,f=100,") {
			t.Fatalf("missing Kitty transmit APC sequence:\n%q", out)
		}
		if !strings.Contains(out, string(termui.KittyPlaceholderRune)) {
			t.Fatalf("missing Kitty Unicode placeholder in actor profile:\n%q", out)
		}

		// List rendering keeps width constraints intact with avatar placeholders.
		buf.Reset()
		avatars.Transmit(&buf)
		termui.RenderListWithColumnsAndAvatars(&buf, []backend.Item{{
			Rkey:   "42",
			Title:  "Render avatars",
			State:  "open",
			Author: backend.Author{DID: "did:plc:alice", Handle: "alice.example"},
		}}, []termui.ListColumn{termui.ColumnRkey, termui.ColumnTitle, termui.ColumnAuthor}, avatars, backend.TicketKindIssue, "empty")
		if !strings.Contains(buf.String(), string(termui.KittyPlaceholderRune)) {
			t.Fatalf("missing Kitty Unicode placeholder in issue list:\n%q", buf.String())
		}

		// Collaborators table renders avatar placeholders.
		buf.Reset()
		renderCollaboratorListWithAvatars(&buf, []backend.Collaborator{{
			Subject:        backend.Author{DID: "did:plc:alice", Handle: "alice.example"},
			AddedBy:        backend.Author{DID: "did:plc:alice", Handle: "alice.example"},
			EffectiveSince: "2026-12-01T00:00:00Z",
		}}, avatars)
		if !strings.Contains(buf.String(), string(termui.KittyPlaceholderRune)) {
			t.Fatalf("missing Kitty Unicode placeholder in collaborator list:\n%q", buf.String())
		}

		// Auth status renders avatar placeholder.
		buf.Reset()
		renderAuthStatusWithAvatars(&buf, &backend.AuthStatusResult{
			Authenticated: true,
			Status:        backend.SessionStatusActive,
			DID:           "did:plc:alice",
			Handle:        "alice.example",
		}, avatars)
		if !strings.Contains(buf.String(), string(termui.KittyPlaceholderRune)) {
			t.Fatalf("missing Kitty Unicode placeholder in auth status:\n%q", buf.String())
		}
	})
}
