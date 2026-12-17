package cli

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/alyraffauf/tg/internal/app"
)

func TestRenderRepoCollaboratorsPermissionsAndMetadata(t *testing.T) {
	canContribute := true
	perms := &app.RepoPermissionsResult{
		RepoDID:            "did:plc:repo",
		Viewer:             "did:plc:alice",
		Role:               "collaborator",
		CanPush:            true,
		CanContribute:      &canContribute,
		ContributionPolicy: "members",
	}
	var permsBuf bytes.Buffer
	renderRepoPermissions(&permsBuf, perms)
	for _, want := range []string{"did:plc:repo", "collaborator", "true", "members"} {
		if !strings.Contains(permsBuf.String(), want) {
			t.Errorf("permissions output missing %q:\n%s", want, permsBuf.String())
		}
	}

	var permsMD bytes.Buffer
	if err := renderRepoPermissionsMarkdown(&permsMD, perms); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(permsMD.String(), "# Permissions") || !strings.Contains(permsMD.String(), "collaborator") {
		t.Fatalf("permissions markdown = %s", permsMD.String())
	}

	collabs := []app.Collaborator{{
		Subject:        app.Author{DID: "did:plc:bob", Handle: "bob.test"},
		AddedBy:        app.Author{DID: "did:plc:owner", Handle: "owner.test"},
		EffectiveSince: "2026-10-01T00:00:00Z",
		VerifiedAt:     "2026-10-01T01:00:00Z",
	}}
	var collabMD bytes.Buffer
	if err := renderCollaboratorListMarkdown(&collabMD, collabs); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"| Collaborator | Added By | Effective | Verified |", "bob.test", "owner.test"} {
		if !strings.Contains(collabMD.String(), want) {
			t.Errorf("collaborators markdown missing %q:\n%s", want, collabMD.String())
		}
	}

	repo := &app.RepoItem{
		Name:               "tg",
		Author:             "aly.gg",
		Knot:               "knot1.tangled.sh",
		URI:                "at://did:plc:repo/org.tangled.repo.manifest/self",
		Website:            "https://tg.example",
		Spindle:            "did:web:spindle.example",
		ContributionPolicy: "anyone",
		Topics:             []string{"go", "cli"},
		Source:             &app.RepoSource{Kind: "tangled", Repo: "did:plc:upstream"},
		CreatedAt:          "2026-07-08T08:52:09Z",
	}
	var repoMD bytes.Buffer
	if err := renderRepoViewMarkdown(&repoMD, repo, ""); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"https://tg.example", "`did:web:spindle.example`", "anyone", "`go`, `cli`", "`did:plc:upstream`"} {
		if !strings.Contains(repoMD.String(), want) {
			t.Errorf("repo view markdown missing %q:\n%s", want, repoMD.String())
		}
	}
}

type fakeBrowseRepoViewer struct {
	repo   *app.RepoItem
	webURL string
}

func (f fakeBrowseRepoViewer) ViewRepo(context.Context, app.Target) (*app.RepoItem, error) {
	return f.repo, nil
}

func (f fakeBrowseRepoViewer) RepoWebURL(handle, name string) string {
	service := &app.Service{}
	if f.webURL != "" {
		_ = service.SetWebURL(f.webURL)
	}
	return service.RepoWebURL(handle, name)
}

func TestResolveBrowseURLHandlesBareRepoDID(t *testing.T) {
	got, err := resolveBrowseURL(context.Background(), fakeBrowseRepoViewer{
		repo: &app.RepoItem{Author: "alice.test", Name: "demo"},
	}, app.Target{RepoDID: "did:plc:ewvi7nxzyoun6zhxrhs64oiz"})
	if err != nil {
		t.Fatalf("resolveBrowseURL() error = %v", err)
	}
	if got != "https://tangled.org/alice.test/demo" {
		t.Fatalf("url = %q, want https://tangled.org/alice.test/demo", got)
	}
}

func TestResolveBrowseURLUsesConfiguredWebURL(t *testing.T) {
	got, err := resolveBrowseURL(context.Background(), fakeBrowseRepoViewer{
		repo:   &app.RepoItem{Author: "alice.test", Name: "demo"},
		webURL: "https://staging.tangled.example/forge/",
	}, app.Target{RepoDID: "did:plc:ewvi7nxzyoun6zhxrhs64oiz"})
	if err != nil {
		t.Fatalf("resolveBrowseURL() error = %v", err)
	}
	if got != "https://staging.tangled.example/forge/alice.test/demo" {
		t.Fatalf("url = %q, want https://staging.tangled.example/forge/alice.test/demo", got)
	}
}

func TestBrowseCommandRespectsWebURLFlag(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("TG_WEB_URL", "")
	originalOpen := openBrowseURL
	var opened string
	openBrowseURL = func(_ context.Context, rawURL string) error {
		opened = rawURL
		return nil
	}
	t.Cleanup(func() { openBrowseURL = originalOpen })

	var stdout, stderr bytes.Buffer
	err := ExecuteWith([]string{"--web-url", "https://staging.tangled.example/forge/", "browse", "alice.test/demo"}, nil, &stdout, &stderr)
	if err != nil {
		t.Fatalf("ExecuteWith() error = %v, stderr = %q", err, stderr.String())
	}
	want := "https://staging.tangled.example/forge/alice.test/demo"
	if opened != want {
		t.Fatalf("opened = %q, want %q", opened, want)
	}
	if !strings.Contains(stderr.String(), want) {
		t.Fatalf("stderr = %q, want %q", stderr.String(), want)
	}
}
