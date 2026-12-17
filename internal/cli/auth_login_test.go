package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/spf13/cobra"
)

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
	origTerm := isTerminal
	t.Cleanup(func() { isTerminal = origTerm })
	const loginURL = "https://bsky.social/oauth/authorize?client_id=tg&request_uri=urn%3Aexample"

	t.Run("plain when not a terminal", func(t *testing.T) {
		isTerminal = func(io.Writer) bool { return false }
		var output bytes.Buffer
		writeLoginURL(newTransientOutput(&output), loginURL, false)
		want := "Opening browser to complete login...\nIf it doesn't open, visit this URL:\n" + loginURL + "\n"
		if output.String() != want {
			t.Fatalf("got %q, want %q", output.String(), want)
		}
	})

	t.Run("no-browser plain when not a terminal", func(t *testing.T) {
		isTerminal = func(io.Writer) bool { return false }
		var output bytes.Buffer
		writeLoginURL(newTransientOutput(&output), loginURL, true)
		want := "Visit this URL to complete login:\n" + loginURL + "\n"
		if output.String() != want {
			t.Fatalf("got %q, want %q", output.String(), want)
		}
	})

	t.Run("hyperlink on a terminal", func(t *testing.T) {
		t.Setenv("TERM", "xterm-256color")
		t.Setenv("NO_COLOR", "")
		isTerminal = func(io.Writer) bool { return true }
		var output bytes.Buffer
		writeLoginURL(newTransientOutput(&output), loginURL, false)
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
		isTerminal = func(io.Writer) bool { return true }
		var output bytes.Buffer
		writeLoginURL(newTransientOutput(&output), loginURL, true)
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
		cmd.SetIn(strings.NewReader("http://" + serverAddr + oauthCallbackPath + "?state=s&code=c\n"))
		var promptOut syncBuffer
		var gotQuery url.Values
		err := waitForOAuthLogin(
			context.Background(),
			cmd,
			serverAddr,
			loginURL,
			true,
			newTransientOutput(io.Discard),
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
			newTransientOutput(io.Discard),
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
		origLookup := lookupEnv
		t.Cleanup(func() {
			launchBrowser = origLaunch
			lookupEnv = origLookup
		})
		lookupEnv = func(string) (string, bool) { return "", false }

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
			newTransientOutput(io.Discard),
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
	origLookup := lookupEnv
	t.Cleanup(func() { lookupEnv = origLookup })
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
			lookupEnv = func(name string) (string, bool) {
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
	cmd.SetContext(withUISettings(context.Background(), uiSettings{Interactive: interactiveNever}))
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
	origIn := isTerminalInput
	origOut := isTerminal
	t.Cleanup(func() {
		launchBrowser = origBrowser
		isTerminalInput = origIn
		isTerminal = origOut
	})
	launchBrowser = func(context.Context, string) error { return errors.New("no browser") }
	isTerminalInput = func(io.Reader) bool { return false }
	isTerminal = func(io.Writer) bool { return false }

	cmd := &cobra.Command{}
	cmd.SetContext(withUISettings(context.Background(), uiSettings{Interactive: interactiveAuto}))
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
		newTransientOutput(&out),
		&out,
		make(chan error, 1),
		func(context.Context, url.Values) error { return nil },
	)
	if err == nil || !strings.Contains(err.Error(), "could not open browser") || !strings.Contains(err.Error(), "--password-stdin") {
		t.Fatalf("waitForOAuthLogin() error = %v, want actionable browser/non-interactive error", err)
	}
}
