package cli

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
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
		writeLoginURL(newTransientOutput(&output), loginURL)
		want := "Opening browser to complete login...\nIf it doesn't open, visit this URL:\n" + loginURL + "\n"
		if output.String() != want {
			t.Fatalf("got %q, want %q", output.String(), want)
		}
	})

	t.Run("hyperlink on a terminal", func(t *testing.T) {
		isTerminal = func(io.Writer) bool { return true }
		var output bytes.Buffer
		writeLoginURL(newTransientOutput(&output), loginURL)
		if !strings.Contains(output.String(), ansi.SetHyperlink(loginURL)) {
			t.Fatalf("missing OSC 8 hyperlink: %q", output.String())
		}
		if !strings.Contains(ansi.Strip(output.String()), "\n"+loginURL+"\n") {
			t.Fatalf("visible text should be the whole URL on its own line: %q", ansi.Strip(output.String()))
		}
	})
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
