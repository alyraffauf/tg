package app

import (
	"bytes"
	"context"
	"testing"

	"github.com/bluesky-social/indigo/atproto/identity"
	"github.com/bluesky-social/indigo/atproto/syntax"

	"github.com/alyraffauf/tg/atproto"
	"github.com/alyraffauf/tg/knot"
	"github.com/alyraffauf/tg/tangled"
)

func TestRemoteGitReadsBobbinAndDirectKnot(t *testing.T) {
	const repoDID = "did:plc:g5uweck3xar3m745g43giuhr"
	const ownerDID = "did:plc:ewvi7nxzyoun6zhxrhs64oiz"

	name := "demo"
	repoDIDCopy := repoDID
	repo := &tangled.Repo{
		OwnerDID: ownerDID,
		Value:    tangled.RepoMetadata{Name: &name, Knot: "knot.example", RepoDid: &repoDIDCopy},
	}

	bobbinView := testAppview{
		repo: repo,
		blob: []byte("hello world\n"),
		gitTree: &tangled.GitTree{
			Entries: []tangled.GitTreeEntry{
				{Name: "cmd", Mode: "0040000", Size: 0},
				{Name: "go.mod", Mode: "0100644", Size: 128, LastCommit: &tangled.GitCommit{
					Hash:    "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
					Message: "chore: init\n\ndetails",
				}},
			},
		},
		gitCommits: &tangled.GitCommitList{
			Commits: []tangled.GitCommit{{
				Hash:         "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
				Message:      "feat: add git reads\n\nmore info",
				Author:       tangled.GitSignature{Name: "Alice", Email: "a@example.com", When: "2026-10-01T00:00:00Z"},
				ExtraHeaders: []tangled.GitExtraHeader{{Key: "change-id", Value: "kxyz123"}},
			}},
		},
		gitBranches: &tangled.GitBranchList{
			DefaultBranch: "master",
			Branches: []tangled.GitBranch{
				{Name: "master", OID: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", Committer: tangled.GitSignature{When: "2026-10-01T00:00:00Z"}},
				{Name: "dev", OID: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"},
			},
		},
		gitArchive: []byte("bobbin-tar-gz"),
	}

	knotMock := &testKnot{
		records: map[string]*atproto.GetRecordOutput{
			tangled.RepoCollection + "/self": {
				URI: "at://" + repoDID + "/" + tangled.RepoCollection + "/self",
				Value: map[string]any{
					"$type":       tangled.RepoCollection,
					"declaration": map[string]any{"owner": ownerDID, "name": "demo"},
					"createdAt":   "2026-10-01T00:00:00Z",
				},
			},
		},
		gitTree: &knot.GitTree{
			Entries: []knot.GitTreeEntry{{Name: "knot.go", Mode: "0100755", Size: 99}},
		},
		gitCommits: &knot.GitCommitList{
			Commits: []knot.GitCommit{{OID: "cccccccccccccccccccccccccccccccccccccccc", Message: "knot commit"}},
		},
		gitBranches: &knot.GitBranchList{
			DefaultBranch: "main",
			Branches:      []knot.GitBranch{{Name: "main", OID: "cccccccccccccccccccccccccccccccccccccccc"}},
		},
		gitArchive: []byte("knot-zip"),
	}

	service := testService(&testPDS{}, &testGit{}, knotMock)
	service.appview = bobbinView
	service.resolver = stubIdentityResolver{
		byHandle: map[string]*identity.Identity{"alice.test": {DID: syntax.DID(ownerDID), Handle: syntax.Handle("alice.test")}},
		byDID: map[string]*identity.Identity{
			repoDID: {
				DID: syntax.DID(repoDID),
				Services: map[string]identity.ServiceEndpoint{
					"atproto_pds":  {Type: "AtprotoPersonalDataServer", URL: "https://knot.example"},
					"tangled_knot": {Type: "TangledKnot", URL: "https://knot.example"},
				},
			},
			ownerDID: {DID: syntax.DID(ownerDID), Handle: syntax.Handle("alice.test")},
		},
	}

	target := Target{Handle: "alice.test", Repo: "demo"}

	tree, err := service.RepoTree(context.Background(), target, "master", "src")
	if err != nil {
		t.Fatalf("RepoTree(bobbin) error = %v", err)
	}
	if tree.Source != "bobbin" || len(tree.Entries) != 2 || tree.Entries[0].Kind != "directory" || tree.Entries[1].Path != "src/go.mod" || tree.Entries[1].LastCommit.Subject != "chore: init" {
		t.Fatalf("tree = %+v", tree)
	}

	blob, err := service.RepoBlob(context.Background(), target, "master", "README.md")
	if err != nil {
		t.Fatalf("RepoBlob() error = %v", err)
	}
	if blob.Encoding != "utf-8" || blob.Content != "hello world\n" {
		t.Fatalf("blob = %+v", blob)
	}

	commits, err := service.RepoCommits(context.Background(), target, "master", "", 10)
	if err != nil {
		t.Fatalf("RepoCommits(bobbin) error = %v", err)
	}
	if commits.Source != "bobbin" || len(commits.Commits) != 1 || commits.Commits[0].ChangeID != "kxyz123" || commits.Commits[0].Subject != "feat: add git reads" {
		t.Fatalf("commits = %+v", commits)
	}

	branches, err := service.RepoBranches(context.Background(), target, 10)
	if err != nil {
		t.Fatalf("RepoBranches(bobbin) error = %v", err)
	}
	if branches.Source != "bobbin" || len(branches.Branches) != 2 || !branches.Branches[0].Default || branches.Branches[1].Default {
		t.Fatalf("branches = %+v", branches)
	}

	var buf bytes.Buffer
	arch, err := service.RepoArchive(context.Background(), target, GitArchiveOptions{Ref: "refs/heads/master"}, &buf)
	if err != nil {
		t.Fatalf("RepoArchive(bobbin) error = %v", err)
	}
	if arch.Source != "bobbin" || arch.Prefix != "demo-master" || buf.String() != "bobbin-tar-gz" {
		t.Fatalf("arch = %+v body=%q", arch, buf.String())
	}

	// Switch to direct Knot mode with Bobbin completely offline.
	service.appview = &offlineWatchRepo{appviewClient: testAppview{}}
	if err = service.SetReadVia("knot"); err != nil {
		t.Fatal(err)
	}
	didTarget := Target{RepoDID: repoDID}

	knotTree, err := service.RepoTree(context.Background(), didTarget, "", "")
	if err != nil || knotTree.Source != "knot" || len(knotTree.Entries) != 1 || knotTree.Entries[0].Name != "knot.go" {
		t.Fatalf("RepoTree(knot) = (%+v, %v)", knotTree, err)
	}
	knotCommits, err := service.RepoCommits(context.Background(), didTarget, "main", "", 5)
	if err != nil || knotCommits.Source != "knot" || len(knotCommits.Commits) != 1 || knotCommits.Commits[0].OID != "cccccccccccccccccccccccccccccccccccccccc" {
		t.Fatalf("RepoCommits(knot) = (%+v, %v)", knotCommits, err)
	}
	knotBranches, err := service.RepoBranches(context.Background(), didTarget, 10)
	if err != nil || knotBranches.Source != "knot" || knotBranches.DefaultBranch != "main" {
		t.Fatalf("RepoBranches(knot) = (%+v, %v)", knotBranches, err)
	}
	buf.Reset()
	knotArch, err := service.RepoArchive(context.Background(), didTarget, GitArchiveOptions{Ref: "main", Format: "zip"}, &buf)
	if err != nil || knotArch.Source != "knot" || knotArch.Format != "zip" || buf.String() != "knot-zip" {
		t.Fatalf("RepoArchive(knot) = (%+v, %v) body=%q", knotArch, err, buf.String())
	}
	if _, err := service.RepoBlob(context.Background(), didTarget, "main", "README.md"); err == nil {
		t.Fatal("RepoBlob(via=knot) succeeded, want Bobbin-required error")
	}

	// Path traversal rejected; leading/trailing spaces in git filenames preserved.
	if _, err := service.RepoTree(context.Background(), didTarget, "", "../secret"); err == nil {
		t.Fatal("accepted path traversal")
	}
	if got, err := normalizeRepoPath("notes ", false); err != nil || got != "notes " {
		t.Fatalf("normalizeRepoPath(%q) = (%q, %v), want (%q, nil)", "notes ", got, err, "notes ")
	}
}
