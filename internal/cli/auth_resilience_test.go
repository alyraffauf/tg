package cli

import (
	"bytes"
	"strings"
	"testing"

	"github.com/alyraffauf/tg/internal/app"
)

func TestLoadConfigReadAuthAnonymousAndActAs(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("TG_READ_AUTH", "proxied")
	t.Setenv("TG_ACT_AS", "acme.test")

	cfg, err := loadConfig(flagSettings{})
	if err != nil {
		t.Fatalf("loadConfig() error = %v", err)
	}
	if cfg.ReadAuth != "proxied" || cfg.ActAs != "acme.test" {
		t.Fatalf("cfg = %+v", cfg)
	}

	anonCfg, err := loadConfig(flagSettings{Anonymous: true, AnonymousSet: true})
	if err != nil {
		t.Fatalf("loadConfig(--anonymous) error = %v", err)
	}
	if anonCfg.ReadAuth != "none" || !anonCfg.Anonymous {
		t.Fatalf("anonCfg = %+v, want ReadAuth=none", anonCfg)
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

	delegation := &app.AuthDelegationResult{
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
	if err := renderAuthDelegationMarkdown(&md, delegation); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(md.String(), "Acting as organization") || !strings.Contains(md.String(), "did:plc:alice") {
		t.Fatalf("renderAuthDelegationMarkdown = %s", md.String())
	}

	status := &app.AuthStatusResult{
		Authenticated:    true,
		Status:           app.SessionStatusActive,
		DID:              "did:plc:org",
		Handle:           "acme.test",
		ControllerDID:    "did:plc:alice",
		ControllerHandle: "alice.test",
	}
	var statusMD bytes.Buffer
	if err := renderAuthStatusMarkdown(&statusMD, status); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(statusMD.String(), "Controller") || !strings.Contains(statusMD.String(), "did:plc:alice") {
		t.Fatalf("renderAuthStatusMarkdown = %s", statusMD.String())
	}
}
