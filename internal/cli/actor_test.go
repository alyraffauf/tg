package cli

import (
	"bytes"
	"strings"
	"testing"

	"github.com/alyraffauf/tg/internal/app"
)

func TestRenderActorViewsAndMarkdown(t *testing.T) {
	profile := &app.ActorProfileResult{
		DID:                "did:plc:alice",
		Handle:             "alice.test",
		HasProfile:         true,
		URI:                "at://did:plc:alice/org.tangled.actor.profile/self",
		Description:        "Hello \x1b[31mworld",
		Location:           "NYC",
		Pronouns:           "she/her",
		Links:              []string{"https://example.com"},
		PinnedRepositories: []string{"at://did:plc:alice/org.tangled.repo/\x1b[31mrepo"},
	}
	var out bytes.Buffer
	renderActorProfile(&out, profile)
	if strings.Contains(out.String(), "\x1b") {
		t.Fatalf("terminal profile retained control char: %q", out.String())
	}
	if !strings.Contains(out.String(), "alice.test") || !strings.Contains(out.String(), "NYC") {
		t.Fatalf("profile output = %s", out.String())
	}

	var md bytes.Buffer
	if err := renderActorProfileMarkdown(&md, profile); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(md.String(), "# alice.test") || !strings.Contains(md.String(), "NYC") {
		t.Fatalf("profile markdown = %s", md.String())
	}

	activity := &app.ActorActivityResult{
		DID:       "did:plc:alice",
		Handle:    "alice.test",
		Months:    []app.ActorActivityMonth{{Start: "2026-10-01T00:00:00Z", Commits: 5, CommitRepoCount: 2}},
		Truncated: true,
	}
	var actMD bytes.Buffer
	if err := renderActorActivityMarkdown(&actMD, activity); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(actMD.String(), "2026-10") || !strings.Contains(actMD.String(), "| 5 |") || !strings.Contains(actMD.String(), "truncated by server limit") {
		t.Fatalf("activity markdown = %s", actMD.String())
	}

	var searchMD bytes.Buffer
	if err := renderActorSearchMarkdown(&searchMD, &app.ActorSearchResult{
		Actors: []app.ActorSearchMatch{{DID: "did:plc:alice", Handle: "alice.test"}},
	}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(searchMD.String(), "alice.test") {
		t.Fatalf("search markdown = %s", searchMD.String())
	}

	var commitMD bytes.Buffer
	if err := renderLatestCommitMarkdown(&commitMD, &app.LatestCommitResult{
		DID: "did:plc:alice", HostKind: "pds", Host: "https://pds.example", CID: "bafycid", Rev: "3m7k", Time: "2026-10-01T00:00:00Z",
	}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(commitMD.String(), "`3m7k`") || !strings.Contains(commitMD.String(), "`bafycid`") {
		t.Fatalf("commit markdown = %s", commitMD.String())
	}
}
