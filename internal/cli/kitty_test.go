package cli

import (
	"bytes"
	"context"
	"io"
	"strings"
	"testing"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"

	"github.com/alyraffauf/tg/internal/app"
)

func TestSupportsKittyGraphicsDetection(t *testing.T) {
	origLookup := lookupEnv
	t.Cleanup(func() { lookupEnv = origLookup })

	tests := []struct {
		name string
		env  map[string]string
		want bool
	}{
		{name: "xterm-kitty", env: map[string]string{"TERM": "xterm-kitty"}, want: true},
		{name: "xterm-ghostty", env: map[string]string{"TERM": "xterm-ghostty"}, want: true},
		{name: "TERM_PROGRAM=ghostty", env: map[string]string{"TERM": "xterm-256color", "TERM_PROGRAM": "ghostty"}, want: true},
		{name: "TERM_PROGRAM=rex", env: map[string]string{"TERM_PROGRAM": "rex"}, want: true},
		{name: "plain xterm-256color", env: map[string]string{"TERM": "xterm-256color"}, want: false},
		{name: "KITTY_WINDOW_ID alone is not enough", env: map[string]string{"KITTY_WINDOW_ID": "1"}, want: false},
		{name: "TMUX disables auto detection", env: map[string]string{"TERM": "xterm-kitty", "TMUX": "/tmp/tmux-1000/default,1,0"}, want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			lookupEnv = func(key string) (string, bool) {
				v, ok := tt.env[key]
				return v, ok
			}
			if got := supportsKittyGraphics(); got != tt.want {
				t.Fatalf("supportsKittyGraphics() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestResolveCapsGraphicsModes(t *testing.T) {
	origLookup := lookupEnv
	t.Cleanup(func() { lookupEnv = origLookup })
	lookupEnv = func(key string) (string, bool) {
		if key == "TERM" {
			return "xterm-256color", true
		}
		return "", false
	}

	capable := terminalCaps{interactive: true, colorEnabled: true, profile: colorprofile.TrueColor, hasProfile: true}
	if resolveCapsGraphics(graphicsNone, capable) {
		t.Error("graphics=none should disable graphics")
	}
	if resolveCapsGraphics(graphicsAuto, capable) {
		t.Error("graphics=auto on xterm-256color should disable graphics")
	}
	if !resolveCapsGraphics(graphicsKitty, capable) {
		t.Error("graphics=kitty on capable TTY should enable graphics")
	}
	if resolveCapsGraphics(graphicsKitty, terminalCaps{interactive: false, colorEnabled: true}) {
		t.Error("graphics=kitty on non-TTY pipe should stay disabled")
	}
	if resolveCapsGraphics(graphicsKitty, terminalCaps{interactive: true, colorEnabled: false}) {
		t.Error("graphics=kitty without color should stay disabled")
	}
	if resolveCapsGraphics(graphicsKitty, terminalCaps{interactive: true, colorEnabled: true, profile: colorprofile.ANSI256, hasProfile: true}) {
		t.Error("graphics=kitty without TrueColor profile should stay disabled")
	}
}

func TestKittyImageIDPlaceholderAndTransmit(t *testing.T) {
	idA := kittyImageID("did:plc:alice")
	idB := kittyImageID("did:plc:bob")
	if idA == 0 || idA > 0x00ffffff {
		t.Fatalf("kittyImageID out of 24-bit range: %#x", idA)
	}
	if idA == idB {
		t.Fatalf("distinct DIDs produced identical image IDs: %d", idA)
	}

	placeholder := kittyPlaceholder(0x0a0b0c)
	if w := lipgloss.Width(placeholder); w != 2 {
		t.Fatalf("lipgloss.Width(placeholder) = %d, want 2", w)
	}
	wantPrefix := "\x1b[38;2;10;11;12m\U0010EEEE\u0305\u0305\U0010EEEE\u0305\u030D\x1b[39m"
	if placeholder != wantPrefix {
		t.Fatalf("kittyPlaceholder = %q, want %q", placeholder, wantPrefix)
	}

	sent := kittyTransmit(7, make([]byte, 5000))
	if !strings.HasPrefix(sent, "\x1b_Ga=T,U=1,f=100,i=7,c=2,r=1,q=2,m=1;") {
		t.Fatalf("unexpected first chunk header: %q", sent[:min(80, len(sent))])
	}
	if count := strings.Count(sent, "\x1b_G"); count != 2 {
		t.Fatalf("chunk count = %d, want 2", count)
	}
	if !strings.Contains(sent, "\x1b_Gm=0;") {
		t.Fatalf("missing final chunk m=0 in %q", sent)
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
	origTerm := isTerminal
	origWidth := terminalWidth
	prev := getTerminalConfig()
	t.Cleanup(func() {
		isTerminal = origTerm
		terminalWidth = origWidth
		setTerminalConfig(prev)
	})
	isTerminal = func(io.Writer) bool { return true }
	terminalWidth = func(io.Writer) int { return 100 }
	t.Setenv("NO_COLOR", "")
	t.Setenv("TERM", "xterm-kitty")
	t.Setenv("TMUX", "")

	fetcher := &fakeAvatarFetcher{
		avatars: map[string][]byte{
			"did:plc:alice": {0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a},
		},
	}

	t.Run("graphics=none skips avatar fetching completely", func(t *testing.T) {
		setTerminalConfig(terminalConfig{Color: colorAuto, Graphics: graphicsNone})
		var buf bytes.Buffer
		avatars := loadAvatarsForWriter(context.Background(), fetcher, &buf, []string{"did:plc:alice"})
		if avatars != nil {
			t.Fatal("expected nil avatarSet when graphics=none")
		}
		if fetcher.calls != 0 {
			t.Fatalf("expected 0 avatar fetch calls when graphics=none, got %d", fetcher.calls)
		}
	})

	t.Run("graphics=auto on xterm-kitty transmits and renders placeholders across views", func(t *testing.T) {
		setTerminalConfig(terminalConfig{Color: colorAuto, Graphics: graphicsAuto})
		var buf bytes.Buffer
		avatars := loadAvatarsForWriter(context.Background(), fetcher, &buf, []string{"did:plc:alice"})
		if avatars == nil {
			t.Fatal("expected non-nil avatarSet on xterm-kitty")
		}
		avatars.transmit(&buf)
		renderActorProfileWithAvatars(&buf, &app.ActorProfileResult{
			DID:        "did:plc:alice",
			Handle:     "alice.example",
			HasProfile: true,
		}, avatars)
		out := buf.String()
		if !strings.Contains(out, "\x1b_Ga=T,U=1,f=100,") {
			t.Fatalf("missing Kitty transmit APC sequence:\n%q", out)
		}
		if !strings.Contains(out, string(kittyPlaceholderRune)) {
			t.Fatalf("missing Kitty Unicode placeholder in actor profile:\n%q", out)
		}

		// List rendering keeps width constraints intact with avatar placeholders.
		buf.Reset()
		avatars.transmit(&buf)
		renderListWithColumnsAndAvatars(&buf, []app.Item{{
			Rkey:   "42",
			Title:  "Render avatars",
			State:  "open",
			Author: app.Author{DID: "did:plc:alice", Handle: "alice.example"},
		}}, []listColumn{columnRkey, columnTitle, columnAuthor}, avatars, "empty")
		if !strings.Contains(buf.String(), string(kittyPlaceholderRune)) {
			t.Fatalf("missing Kitty Unicode placeholder in issue list:\n%q", buf.String())
		}

		// Collaborators table renders avatar placeholders.
		buf.Reset()
		renderCollaboratorListWithAvatars(&buf, []app.Collaborator{{
			Subject:        app.Author{DID: "did:plc:alice", Handle: "alice.example"},
			AddedBy:        app.Author{DID: "did:plc:alice", Handle: "alice.example"},
			EffectiveSince: "2026-12-01T00:00:00Z",
		}}, avatars)
		if !strings.Contains(buf.String(), string(kittyPlaceholderRune)) {
			t.Fatalf("missing Kitty Unicode placeholder in collaborator list:\n%q", buf.String())
		}

		// Auth status renders avatar placeholder.
		buf.Reset()
		renderAuthStatusWithAvatars(&buf, &app.AuthStatusResult{
			Authenticated: true,
			Status:        app.SessionStatusActive,
			DID:           "did:plc:alice",
			Handle:        "alice.example",
		}, avatars)
		if !strings.Contains(buf.String(), string(kittyPlaceholderRune)) {
			t.Fatalf("missing Kitty Unicode placeholder in auth status:\n%q", buf.String())
		}
	})
}
