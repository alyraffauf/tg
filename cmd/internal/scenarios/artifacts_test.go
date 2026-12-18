package scenarios

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bluesky-social/indigo/atproto/atclient"
	"github.com/bluesky-social/indigo/atproto/identity"
	"github.com/bluesky-social/indigo/atproto/syntax"

	"github.com/alyraffauf/tg/atproto"
	"github.com/alyraffauf/tg/cmd/internal/app"
	"github.com/alyraffauf/tg/cmd/internal/backend"
	"github.com/alyraffauf/tg/knot"
	"github.com/alyraffauf/tg/spindle"
	"github.com/alyraffauf/tg/tangled"
)

func testArtifactRepo() *tangled.Repo {
	name := "tg"
	repoDID := "did:plc:repo"
	return &tangled.Repo{
		URI:            "at://did:plc:repo/org.tangled.repo.manifest/self",
		OwnerDID:       "did:plc:owner",
		DeclarationURI: "at://did:plc:owner/org.tangled.repo.declaration/tg",
		Value: tangled.RepoMetadata{
			Name:    &name,
			Knot:    "knot.example",
			RepoDid: &repoDID,
		},
	}
}

func makeArtifactRaw(name, oid, mimeType, createdAt, editor string, size int64) json.RawMessage {
	record := tangled.Artifact{
		Type:    tangled.ArtifactCollection,
		Name:    name,
		Subject: tangled.GitOID{Type: tangled.GitOIDType, OID: oid},
		Artifact: &atproto.Blob{
			Type:     "blob",
			Ref:      map[string]string{"$link": testCID},
			MimeType: mimeType,
			Size:     size,
		},
		CreatedAt: createdAt,
		Editor:    editor,
	}
	raw, err := json.Marshal(record)
	if err != nil {
		panic(err)
	}
	return raw
}

func TestListArtifactsTagFilteringAndOrdering(t *testing.T) {
	commit1 := strings.Repeat("1", 40)
	commit2 := strings.Repeat("2", 40)
	tagObj2 := strings.Repeat("a", 40)
	total := int64(4)
	var seenOrder string

	tag1Artifacts := []tangled.ArtifactListItem{
		{URI: "at://did:plc:repo/org.tangled.repo.artifact/3k2", CID: testCID, Value: makeArtifactRaw("tg-v1.tar.gz", commit1, "application/gzip", "2026-12-16T12:00:00Z", "did:plc:editor", 1024)},
		{URI: "at://did:plc:repo/org.tangled.repo.artifact/3k3", CID: testCID, Value: makeArtifactRaw("tg-v1.zip", commit1, "application/zip", "2026-12-15T12:00:00Z", "did:plc:editor", 512)},
	}
	tag2Artifacts := []tangled.ArtifactListItem{
		{URI: "at://did:plc:repo/org.tangled.repo.artifact/3k1", CID: testCID, Value: makeArtifactRaw("tg-v2.tar.gz", tagObj2, "application/gzip", "2026-12-17T12:00:00Z", "did:plc:editor", 2048)},
	}
	var listArtifactsCalls int

	appview := testAppview{
		repo: testArtifactRepo(),
		gitTags: &tangled.GitTagList{
			Tags: []tangled.GitTag{
				{Name: "v1.0.0", OID: commit1, Artifacts: tag1Artifacts},
				{Name: "v1.0.0-alias", OID: commit1},
				{Name: "v2.0.0", OID: commit2, Annotation: &tangled.GitTagAnnotation{Message: "release v2", OID: tagObj2}, Artifacts: tag2Artifacts},
			},
		},
		artifactsHook: func(_ string, opts tangled.ArtifactListOpts) (*tangled.ArtifactList, error) {
			listArtifactsCalls++
			seenOrder = opts.Order
			items := []tangled.ArtifactListItem{
				tag2Artifacts[0],
				tag1Artifacts[0],
				tag1Artifacts[1],
				{URI: "at://did:plc:repo/org.tangled.repo.artifact/3bad", CID: testCID, Value: json.RawMessage(`{"$type":"org.tangled.repo.artifact"}`)},
			}
			if opts.Order == "asc" {
				slices.Reverse(items)
			}
			return &tangled.ArtifactList{Items: items, Total: &total}, nil
		},
	}
	resolver := testResolver{
		identities: map[string]*identity.Identity{
			"did:plc:editor": {DID: syntax.DID("did:plc:editor"), Handle: syntax.Handle("alice.example")},
		},
	}
	service := &app.Service{Appview: appview, Resolver: resolver}

	t.Run("unfiltered attaches tags and warns on malformed record", func(t *testing.T) {
		res, err := service.ListArtifacts(context.Background(), backend.Target{Handle: "aly.gg", Repo: "tg"}, app.ArtifactListOptions{Order: "newest"})
		if err != nil {
			t.Fatalf("ListArtifacts() error = %v", err)
		}
		if seenOrder != "desc" {
			t.Fatalf("order = %q, want desc", seenOrder)
		}
		if len(res.Items) != 3 {
			t.Fatalf("len(Items) = %d, want 3", len(res.Items))
		}
		if len(res.Warnings) != 1 {
			t.Fatalf("len(Warnings) = %d, want 1 (%+v)", len(res.Warnings), res.Warnings)
		}
		if res.Total == nil || *res.Total != 4 {
			t.Fatalf("Total = %v, want 4", res.Total)
		}
		// Annotated tag OID matched v2.0.0.
		if !slices.Equal(res.Items[0].Tags, []string{"v2.0.0"}) {
			t.Fatalf("item[0].Tags = %v, want [v2.0.0]", res.Items[0].Tags)
		}
		if res.Items[0].DownloadURL != "https://tangled.org/aly.gg/tg/artifacts/3k1" {
			t.Fatalf("item[0].DownloadURL = %q", res.Items[0].DownloadURL)
		}
		if res.Items[0].Author.Handle != "alice.example" {
			t.Fatalf("item[0].Author = %+v", res.Items[0].Author)
		}
		// Shared commit OID matched both v1.0.0 and v1.0.0-alias.
		if !slices.Equal(res.Items[1].Tags, []string{"v1.0.0", "v1.0.0-alias"}) {
			t.Fatalf("item[1].Tags = %v, want [v1.0.0 v1.0.0-alias]", res.Items[1].Tags)
		}
	})

	t.Run("tag filter uses Bobbin tag.artifacts without repo-wide listArtifacts scan", func(t *testing.T) {
		beforeCalls := listArtifactsCalls
		res, err := service.ListArtifacts(context.Background(), backend.Target{Handle: "aly.gg", Repo: "tg"}, app.ArtifactListOptions{
			Tag:   "refs/tags/v1.0.0",
			Limit: 1,
			Order: "oldest",
		})
		if err != nil {
			t.Fatalf("ListArtifacts() error = %v", err)
		}
		if listArtifactsCalls != beforeCalls {
			t.Fatalf("ListArtifacts called repo-wide listArtifacts %d times for tag filter, want 0", listArtifactsCalls-beforeCalls)
		}
		if len(res.Items) != 1 || res.Items[0].Name != "tg-v1.zip" {
			t.Fatalf("Items = %+v, want only tg-v1.zip", res.Items)
		}
		if res.Total != nil {
			t.Fatalf("filtered Total = %v, want nil", *res.Total)
		}

		// Sibling tag pointing at same commit inherits Bobbin's artifacts attached to v1.0.0.
		aliasRes, err := service.ListArtifacts(context.Background(), backend.Target{Handle: "aly.gg", Repo: "tg"}, app.ArtifactListOptions{
			Tag: "v1.0.0-alias",
		})
		if err != nil {
			t.Fatalf("ListArtifacts(v1.0.0-alias) error = %v", err)
		}
		if len(aliasRes.Items) != 2 {
			t.Fatalf("alias Items = %+v, want 2", aliasRes.Items)
		}
	})

	t.Run("unknown tag fails", func(t *testing.T) {
		_, err := service.ListArtifacts(context.Background(), backend.Target{Handle: "aly.gg", Repo: "tg"}, app.ArtifactListOptions{Tag: "v9.9.9"})
		if err == nil || !strings.Contains(err.Error(), "not found") {
			t.Fatalf("expected tag not found error, got %v", err)
		}
	})

	t.Run("validation errors", func(t *testing.T) {
		if _, err := service.ListArtifacts(context.Background(), backend.Target{Handle: "aly.gg", Repo: "tg"}, app.ArtifactListOptions{Order: "random"}); err == nil {
			t.Fatal("expected invalid order error")
		}
		if _, err := service.ListArtifacts(context.Background(), backend.Target{Handle: "aly.gg", Repo: "tg"}, app.ArtifactListOptions{Limit: 1001}); err == nil {
			t.Fatal("expected limit > 1000 error")
		}
	})
}

func TestListArtifactsWarnsWhenTagsUnavailable(t *testing.T) {
	commit := strings.Repeat("3", 40)
	service := &app.Service{
		Appview: testAppview{
			repo:       testArtifactRepo(),
			gitTagsErr: errors.New("mirror down"),
			artifacts: &tangled.ArtifactList{
				Items: []tangled.ArtifactListItem{
					{URI: "at://did:plc:repo/org.tangled.repo.artifact/3k1", CID: testCID, Value: makeArtifactRaw("bin.tar.gz", commit, "application/gzip", "2026-12-17T00:00:00Z", "", 100)},
				},
			},
		},
		Resolver: testResolver{},
	}

	res, err := service.ListArtifacts(context.Background(), backend.Target{Handle: "aly.gg", Repo: "tg"}, app.ArtifactListOptions{})
	if err != nil {
		t.Fatalf("ListArtifacts() error = %v", err)
	}
	if len(res.Items) != 1 {
		t.Fatalf("len(Items) = %d, want 1", len(res.Items))
	}
	if len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0].Error, "mirror down") {
		t.Fatalf("Warnings = %+v", res.Warnings)
	}
	wantURL := "https://tangled.org/aly.gg/tg/artifacts/3k1"
	if res.Items[0].DownloadURL != wantURL {
		t.Fatalf("DownloadURL = %q, want %q", res.Items[0].DownloadURL, wantURL)
	}
}

func TestListArtifactsOmitsDownloadURLForPrivateRepo(t *testing.T) {
	commit := strings.Repeat("7", 40)
	privateRepo := testArtifactRepo()
	privateRepo.Manifest.Visibility = "private"
	service := &app.Service{
		Appview: testAppview{
			repo: privateRepo,
			gitTags: &tangled.GitTagList{
				Tags: []tangled.GitTag{{Name: "v1.0.0", OID: commit, Artifacts: []tangled.ArtifactListItem{
					{URI: "at://did:plc:repo/org.tangled.repo.artifact/3k1", CID: testCID, Value: makeArtifactRaw("secret.tar.gz", commit, "application/gzip", "2026-12-17T00:00:00Z", "", 100)},
				}}},
			},
		},
		Resolver: testResolver{},
	}

	res, err := service.ListArtifacts(context.Background(), backend.Target{Handle: "aly.gg", Repo: "tg"}, app.ArtifactListOptions{Tag: "v1.0.0"})
	if err != nil {
		t.Fatalf("ListArtifacts() error = %v", err)
	}
	if len(res.Items) != 1 || res.Items[0].DownloadURL != "" {
		t.Fatalf("private repo artifact DownloadURL = %q, want empty", res.Items[0].DownloadURL)
	}

	if err = service.SetWebURL("https://staging.example.com/forge"); err != nil {
		t.Fatalf("SetWebURL() error = %v", err)
	}
	res, err = service.ListArtifacts(context.Background(), backend.Target{Handle: "aly.gg", Repo: "tg"}, app.ArtifactListOptions{Tag: "v1.0.0"})
	if err != nil {
		t.Fatalf("ListArtifacts(custom web URL) error = %v", err)
	}
	if len(res.Items) != 1 || res.Items[0].DownloadURL != "" {
		t.Fatalf("private repo artifact DownloadURL with custom web URL = %q, want empty", res.Items[0].DownloadURL)
	}
}

func TestArtifactDownloadURLRespectsWebURLAndFallbacks(t *testing.T) {
	commit := strings.Repeat("8", 40)
	service := &app.Service{
		Appview: testAppview{
			repo: testArtifactRepo(),
			gitTags: &tangled.GitTagList{
				Tags: []tangled.GitTag{{Name: "v1.0.0", OID: commit, Artifacts: []tangled.ArtifactListItem{
					{URI: "at://did:plc:repo/org.tangled.repo.artifact/3k1", CID: testCID, Value: makeArtifactRaw("app.tar.gz", commit, "application/gzip", "2026-12-17T00:00:00Z", "", 100)},
				}}},
			},
		},
		Resolver: testResolver{},
	}
	if err := service.SetWebURL("https://Staging.Example.com/forge///"); err != nil {
		t.Fatalf("SetWebURL() error = %v", err)
	}

	listed, err := service.ListArtifacts(context.Background(), backend.Target{Handle: "aly.gg", Repo: "tg"}, app.ArtifactListOptions{Tag: "v1.0.0"})
	if err != nil {
		t.Fatalf("ListArtifacts() error = %v", err)
	}
	wantListURL := "https://staging.example.com/forge/aly.gg/tg/artifacts/3k1"
	if len(listed.Items) != 1 || listed.Items[0].DownloadURL != wantListURL {
		t.Fatalf("listed DownloadURL = %q, want %q", listed.Items[0].DownloadURL, wantListURL)
	}

	// Direct Knot fallback when owner/repo name is unavailable preserves getBlob URL.
	repoNoName := testArtifactRepo()
	repoNoName.OwnerDID = ""
	repoNoName.Value.Name = nil
	fallback := service.ArtifactDownloadURL(repoNoName, "", "", "did:plc:repo", "3k1", testCID)
	wantFallback := "https://knot.example/xrpc/com.atproto.sync.getBlob?cid=" + testCID + "&did=did%3Aplc%3Arepo"
	if fallback != wantFallback {
		t.Fatalf("fallback DownloadURL = %q, want %q", fallback, wantFallback)
	}
}

func TestListArtifactsDirectViaKnot(t *testing.T) {
	commit := strings.Repeat("4", 40)
	manifestRecord := map[string]any{
		"$type": tangled.RepoCollection,
		"declaration": map[string]any{
			"owner": "did:plc:owner",
			"name":  "tg",
		},
		"createdAt": "2026-10-01T00:00:00Z",
	}
	var artifactValue any
	_ = json.Unmarshal(makeArtifactRaw("tg-linux.tar.gz", commit, "application/gzip", "2026-12-17T10:00:00Z", "did:plc:owner", 4096), &artifactValue)

	knotClient := &testKnot{
		records: map[string]*atproto.GetRecordOutput{
			tangled.RepoCollection + "/self": {URI: "at://did:plc:repo/org.tangled.repo.manifest/self", Value: manifestRecord},
		},
		gitTags: &knot.GitTagList{
			Tags: []knot.GitTag{{Name: "v0.12.0", OID: commit}},
		},
		listRecordsByCollection: map[string][]atproto.RecordItem{
			tangled.ArtifactCollection: {
				{URI: "at://did:plc:repo/org.tangled.repo.artifact/3k9", CID: testCID, Value: artifactValue},
			},
		},
	}
	service := &app.Service{
		ReadVia: "knot",
		Knot:    &testKnotFactory{client: knotClient},
		Resolver: testResolver{
			identities: map[string]*identity.Identity{
				"did:plc:repo": {
					DID: syntax.DID("did:plc:repo"),
					Services: map[string]identity.ServiceEndpoint{
						"atproto_pds":  {Type: "AtprotoPersonalDataServer", URL: "https://knot1.tangled.sh"},
						"tangled_knot": {Type: "TangledKnot", URL: "https://knot1.tangled.sh/did:plc:repo"},
					},
				},
				"did:plc:owner": {DID: syntax.DID("did:plc:owner"), Handle: syntax.Handle("aly.gg")},
			},
		},
	}

	res, err := service.ListArtifacts(context.Background(), backend.Target{RepoDID: "did:plc:repo"}, app.ArtifactListOptions{Tag: "v0.12.0"})
	if err != nil {
		t.Fatalf("ListArtifacts(--via knot) error = %v", err)
	}
	if len(res.Items) != 1 || res.Items[0].Name != "tg-linux.tar.gz" || !slices.Equal(res.Items[0].Tags, []string{"v0.12.0"}) {
		t.Fatalf("Items = %+v", res.Items)
	}
}

func TestUploadArtifacts(t *testing.T) {
	commit := strings.Repeat("5", 40)
	dir := t.TempDir()
	tarPath := filepath.Join(dir, "build-output.tar.gz")
	if err := os.WriteFile(tarPath, []byte("gzip-bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	htmlPath := filepath.Join(dir, "notes.html")
	if err := os.WriteFile(htmlPath, []byte("<html><body>hi</body></html>"), 0o600); err != nil {
		t.Fatal(err)
	}
	emptyPath := filepath.Join(dir, "empty.bin")
	if err := os.WriteFile(emptyPath, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	newUploadService := func() (*app.Service, *testPDS, *testKnot) {
		pds := &testPDS{}
		knotClient := &testKnot{
			capabilities: []string{knot.CapabilitySocialWrites},
		}
		service := &app.Service{
			Appview: testAppview{
				repo: testArtifactRepo(),
				gitTags: &tangled.GitTagList{
					Tags: []tangled.GitTag{{Name: "v1.2.0", OID: commit}},
				},
			},
			Sessions: testSessions{pds: pds},
			Knot:     &testKnotFactory{client: knotClient},
			Resolver: testResolver{},
		}
		return service, pds, knotClient
	}

	t.Run("single file with name override", func(t *testing.T) {
		service, pds, knotClient := newUploadService()
		res, err := service.UploadArtifacts(context.Background(), backend.Target{Handle: "aly.gg", Repo: "tg"}, app.ArtifactUploadOptions{
			Tag:   "refs/tags/v1.2.0",
			Name:  "tg-v1.2.0-linux.tar.gz",
			Files: []string{tarPath},
		})
		if err != nil {
			t.Fatalf("UploadArtifacts() error = %v", err)
		}
		if res.Tag != "v1.2.0" || res.Commit != commit || len(res.Items) != 1 {
			t.Fatalf("result = %+v", res)
		}
		item := res.Items[0]
		if item.Name != "tg-v1.2.0-linux.tar.gz" || item.Size != 10 || item.MimeType != "application/gzip" {
			t.Fatalf("item = %+v", item)
		}
		if item.DownloadURL != "https://tangled.org/aly.gg/tg/artifacts/3m2zq4c6pmk2a" {
			t.Fatalf("DownloadURL = %q", item.DownloadURL)
		}
		if knotClient.uploadCalls != 1 {
			t.Fatalf("uploadCalls = %d, want 1", knotClient.uploadCalls)
		}
		if len(knotClient.procedureMethods) != 1 || knotClient.procedureMethods[0] != "com.atproto.repo.createRecord" {
			t.Fatalf("procedureMethods = %v", knotClient.procedureMethods)
		}
		if !slices.Contains(pds.serviceAuthLexiconMethods, "com.atproto.repo.uploadBlob") ||
			!slices.Contains(pds.serviceAuthLexiconMethods, "com.atproto.repo.createRecord") {
			t.Fatalf("serviceAuthLexiconMethods = %v", pds.serviceAuthLexiconMethods)
		}
	})

	t.Run("custom web URL with path prefix applied to upload download link", func(t *testing.T) {
		service, _, _ := newUploadService()
		if err := service.SetWebURL("https://Staging.Example.com/forge/"); err != nil {
			t.Fatalf("SetWebURL() error = %v", err)
		}
		res, err := service.UploadArtifacts(context.Background(), backend.Target{Handle: "aly.gg", Repo: "tg"}, app.ArtifactUploadOptions{
			Tag:   "v1.2.0",
			Files: []string{tarPath},
		})
		if err != nil {
			t.Fatalf("UploadArtifacts() error = %v", err)
		}
		wantURL := "https://staging.example.com/forge/aly.gg/tg/artifacts/3m2zq4c6pmk2a"
		if len(res.Items) != 1 || res.Items[0].DownloadURL != wantURL {
			t.Fatalf("DownloadURL = %q, want %q", res.Items[0].DownloadURL, wantURL)
		}
	})

	t.Run("multi-file upload downgrades html mimeType to octet-stream", func(t *testing.T) {
		service, _, knotClient := newUploadService()
		res, err := service.UploadArtifacts(context.Background(), backend.Target{Handle: "aly.gg", Repo: "tg"}, app.ArtifactUploadOptions{
			Tag:   "v1.2.0",
			Files: []string{tarPath, htmlPath},
		})
		if err != nil {
			t.Fatalf("UploadArtifacts() error = %v", err)
		}
		if len(res.Items) != 2 || knotClient.uploadCalls != 2 {
			t.Fatalf("items=%d uploads=%d", len(res.Items), knotClient.uploadCalls)
		}
		if res.Items[1].MimeType != "application/octet-stream" {
			t.Fatalf("html artifact mimeType = %q, want application/octet-stream", res.Items[1].MimeType)
		}
	})

	t.Run("partial failure returns already uploaded receipts with error", func(t *testing.T) {
		service, _, knotClient := newUploadService()
		knotClient.uploadHook = func(call int) error {
			if call == 2 {
				return errors.New("knot disk full")
			}
			return nil
		}
		res, err := service.UploadArtifacts(context.Background(), backend.Target{Handle: "aly.gg", Repo: "tg"}, app.ArtifactUploadOptions{
			Tag:   "v1.2.0",
			Files: []string{tarPath, htmlPath},
		})
		if err == nil || !strings.Contains(err.Error(), "1 of 2 already uploaded") {
			t.Fatalf("expected partial upload error, got (%+v, %v)", res, err)
		}
		if res == nil || len(res.Items) != 1 || res.Items[0].Name != "build-output.tar.gz" {
			t.Fatalf("partial result = %+v, want first uploaded item preserved", res)
		}
	})

	t.Run("validation rejects bad options before uploading", func(t *testing.T) {
		service, _, knotClient := newUploadService()
		cases := []struct {
			name string
			opts app.ArtifactUploadOptions
		}{
			{"missing tag", app.ArtifactUploadOptions{Files: []string{tarPath}}},
			{"no files", app.ArtifactUploadOptions{Tag: "v1.2.0"}},
			{"name with multiple files", app.ArtifactUploadOptions{Tag: "v1.2.0", Name: "one.tar.gz", Files: []string{tarPath, htmlPath}}},
			{"name with slash", app.ArtifactUploadOptions{Tag: "v1.2.0", Name: "sub/file.tar.gz", Files: []string{tarPath}}},
			{"name over 255 bytes", app.ArtifactUploadOptions{Tag: "v1.2.0", Name: strings.Repeat("a", 256), Files: []string{tarPath}}},
			{"empty file", app.ArtifactUploadOptions{Tag: "v1.2.0", Files: []string{emptyPath}}},
			{"directory", app.ArtifactUploadOptions{Tag: "v1.2.0", Files: []string{dir}}},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				if _, err := service.UploadArtifacts(context.Background(), backend.Target{Handle: "aly.gg", Repo: "tg"}, tc.opts); err == nil {
					t.Fatal("expected error, got nil")
				}
			})
		}
		if knotClient.uploadCalls != 0 {
			t.Fatalf("uploadCalls = %d, want 0", knotClient.uploadCalls)
		}
	})
}

func TestDeleteArtifact(t *testing.T) {
	commit := strings.Repeat("6", 40)
	newDeleteService := func(items []tangled.ArtifactListItem, awaitErr error) (*app.Service, *testKnot) {
		pds := &testPDS{}
		knotClient := &testKnot{
			capabilities: []string{knot.CapabilitySocialWrites},
		}
		service := &app.Service{
			Appview: testAppview{
				repo:      testArtifactRepo(),
				repoByDID: testArtifactRepo(),
				awaitErr:  awaitErr,
				gitTags: &tangled.GitTagList{
					Tags: []tangled.GitTag{{Name: "v1.2.0", OID: commit, Artifacts: items}},
				},
				artifacts: &tangled.ArtifactList{Items: items},
			},
			Sessions: testSessions{pds: pds},
			Knot:     &testKnotFactory{client: knotClient},
			Resolver: testResolver{},
		}
		return service, knotClient
	}

	t.Run("delete by rkey passes swapRecord from current record", func(t *testing.T) {
		service, knotClient := newDeleteService(nil, nil)
		res, err := service.DeleteArtifact(context.Background(), backend.Target{Handle: "aly.gg", Repo: "tg"}, app.ArtifactDeleteOptions{
			Artifact: "3m2zq4c6pmk2a",
		})
		if err != nil {
			t.Fatalf("DeleteArtifact() error = %v", err)
		}
		if res.Rkey != "3m2zq4c6pmk2a" || res.URI != "at://did:plc:repo/org.tangled.repo.artifact/3m2zq4c6pmk2a" {
			t.Fatalf("result = %+v", res)
		}
		if len(knotClient.procedureMethods) != 1 || knotClient.procedureMethods[0] != "com.atproto.repo.deleteRecord" {
			t.Fatalf("procedureMethods = %v", knotClient.procedureMethods)
		}
		if len(knotClient.procedureInputs) != 1 || knotClient.procedureInputs[0]["swapRecord"] != testCID {
			t.Fatalf("procedureInputs = %+v, want swapRecord=%s", knotClient.procedureInputs, testCID)
		}
	})

	t.Run("delete by AT URI without target resolves repo from URI", func(t *testing.T) {
		service, knotClient := newDeleteService(nil, errors.New("indexer lagging"))
		uri := "at://did:plc:repo/org.tangled.repo.artifact/3m2zq4c6pmk2a"
		res, err := service.DeleteArtifact(context.Background(), backend.Target{}, app.ArtifactDeleteOptions{
			Artifact: uri,
		})
		if err != nil {
			t.Fatalf("DeleteArtifact() error = %v", err)
		}
		if res.URI != uri || len(res.Warnings) != 1 {
			t.Fatalf("result = %+v", res)
		}
		if len(knotClient.procedureInputs) != 1 || knotClient.procedureInputs[0]["rkey"] != "3m2zq4c6pmk2a" || knotClient.procedureInputs[0]["swapRecord"] != testCID {
			t.Fatalf("procedureInputs = %+v, want rkey and swapRecord=%s", knotClient.procedureInputs, testCID)
		}
	})

	t.Run("delete by tag and unique filename passes swapRecord and resolves repo once", func(t *testing.T) {
		var getRepoCalls int
		service, knotClient := newDeleteService([]tangled.ArtifactListItem{
			{URI: "at://did:plc:repo/org.tangled.repo.artifact/3m2zq4c6pmk2a", CID: testCID, Value: makeArtifactRaw("tg.tar.gz", commit, "application/gzip", "2026-12-17T00:00:00Z", "did:plc:owner", 128)},
		}, nil)
		av := service.Appview.(testAppview)
		av.getRepoHook = func(string) { getRepoCalls++ }
		service.Appview = av

		res, err := service.DeleteArtifact(context.Background(), backend.Target{Handle: "aly.gg", Repo: "tg"}, app.ArtifactDeleteOptions{
			Tag:      "v1.2.0",
			Artifact: "tg.tar.gz",
		})
		if err != nil {
			t.Fatalf("DeleteArtifact() error = %v", err)
		}
		if getRepoCalls != 1 {
			t.Fatalf("getRepoCalls = %d, want 1", getRepoCalls)
		}
		if res.Rkey != "3m2zq4c6pmk2a" || res.Name != "tg.tar.gz" || res.Tag != "v1.2.0" {
			t.Fatalf("result = %+v", res)
		}
		if len(knotClient.procedureInputs) != 1 || knotClient.procedureInputs[0]["swapRecord"] != testCID {
			t.Fatalf("procedureInputs = %+v, want swapRecord=%s", knotClient.procedureInputs, testCID)
		}
	})

	t.Run("delete by tag fetches swapRecord when listing omits CID", func(t *testing.T) {
		service, knotClient := newDeleteService([]tangled.ArtifactListItem{
			{URI: "at://did:plc:repo/org.tangled.repo.artifact/3m2zq4c6pmk2a", Value: makeArtifactRaw("tg.tar.gz", commit, "application/gzip", "2026-12-17T00:00:00Z", "did:plc:owner", 128)},
		}, nil)

		res, err := service.DeleteArtifact(context.Background(), backend.Target{Handle: "aly.gg", Repo: "tg"}, app.ArtifactDeleteOptions{
			Tag:      "v1.2.0",
			Artifact: "tg.tar.gz",
		})
		if err != nil {
			t.Fatalf("DeleteArtifact() error = %v", err)
		}
		if res.Rkey != "3m2zq4c6pmk2a" || res.Name != "tg.tar.gz" || res.Tag != "v1.2.0" {
			t.Fatalf("result = %+v", res)
		}
		if len(knotClient.procedureInputs) != 1 || knotClient.procedureInputs[0]["swapRecord"] != testCID {
			t.Fatalf("procedureInputs = %+v, want swapRecord=%s", knotClient.procedureInputs, testCID)
		}
	})

	t.Run("delete by tag rejects mismatched repo DID in matched artifact URI", func(t *testing.T) {
		service, knotClient := newDeleteService([]tangled.ArtifactListItem{
			{URI: "at://did:plc:other/org.tangled.repo.artifact/3m2zq4c6pmk2a", CID: testCID, Value: makeArtifactRaw("tg.tar.gz", commit, "application/gzip", "2026-12-17T00:00:00Z", "did:plc:owner", 128)},
		}, nil)
		_, err := service.DeleteArtifact(context.Background(), backend.Target{Handle: "aly.gg", Repo: "tg"}, app.ArtifactDeleteOptions{
			Tag:      "v1.2.0",
			Artifact: "tg.tar.gz",
		})
		if err == nil || !strings.Contains(err.Error(), "targets did:plc:other") {
			t.Fatalf("expected repo DID mismatch error, got %v", err)
		}
		if len(knotClient.procedureMethods) != 0 {
			t.Fatalf("expected no delete calls on mismatched URI, got %v", knotClient.procedureMethods)
		}
	})

	t.Run("delete by tag refuses ambiguous duplicate names", func(t *testing.T) {
		service, knotClient := newDeleteService([]tangled.ArtifactListItem{
			{URI: "at://did:plc:repo/org.tangled.repo.artifact/3k1", CID: testCID, Value: makeArtifactRaw("tg.tar.gz", commit, "application/gzip", "2026-12-17T00:00:00Z", "did:plc:owner", 128)},
			{URI: "at://did:plc:repo/org.tangled.repo.artifact/3k2", CID: testCID, Value: makeArtifactRaw("tg.tar.gz", commit, "application/gzip", "2026-12-17T00:01:00Z", "did:plc:owner", 128)},
		}, nil)
		_, err := service.DeleteArtifact(context.Background(), backend.Target{Handle: "aly.gg", Repo: "tg"}, app.ArtifactDeleteOptions{
			Tag:      "v1.2.0",
			Artifact: "tg.tar.gz",
		})
		if err == nil || !strings.Contains(err.Error(), "3k1") || !strings.Contains(err.Error(), "3k2") {
			t.Fatalf("expected ambiguity error with IDs, got %v", err)
		}
		if len(knotClient.procedureMethods) != 0 {
			t.Fatalf("expected no delete calls on ambiguity, got %v", knotClient.procedureMethods)
		}
	})

	t.Run("delete rejects mismatched repo DID on AT URI", func(t *testing.T) {
		service, _ := newDeleteService(nil, nil)
		_, err := service.DeleteArtifact(context.Background(), backend.Target{Handle: "aly.gg", Repo: "tg"}, app.ArtifactDeleteOptions{
			Artifact: "at://did:plc:other/org.tangled.repo.artifact/3m2zq4c6pmk2a",
		})
		if err == nil || !strings.Contains(err.Error(), "targets did:plc:other") {
			t.Fatalf("expected mismatch error, got %v", err)
		}
	})
}

const testAttestationActor = "did:plc:owner"

// attestationQueue holds files written into one actor's queue directory.
type attestationQueue struct {
	dir     string
	valid   []string // rkeys of well-formed entries
	invalid []string // file names of entries that must be preserved
}

func writeQueueFile(t *testing.T, dir, name string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func validQueueEntry(t *testing.T, rkey string) []byte {
	t.Helper()
	entry := backend.AttestationEntry{Rkey: rkey, CreatedAt: "2026-11-01T00:00:00Z"}
	entry.Subject.URI = "at://did:plc:repo/" + tangled.IssueCollection + "/" + rkey
	entry.Subject.CID = testCID
	data, err := json.Marshal(entry)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// seedMixedQueue writes two valid entries and three distinct kinds of bad
// entries: unparseable JSON, an entry whose key disagrees with its file name,
// and an entry with a malformed subject.
func seedMixedQueue(t *testing.T, service *app.Service, actor string) attestationQueue {
	t.Helper()
	dir, err := service.AttestationDir(actor)
	if err != nil {
		t.Fatal(err)
	}
	queue := attestationQueue{dir: dir}
	for i := range 2 {
		rkey := string(syntax.NewTID(1_800_000_000_000_000+int64(i), 0))
		writeQueueFile(t, dir, rkey+".json", validQueueEntry(t, rkey))
		queue.valid = append(queue.valid, rkey)
	}
	corrupt := string(syntax.NewTID(1_700_000_000_000_000, 0)) + ".json"
	writeQueueFile(t, dir, corrupt, []byte(`{"rkey":`))
	mismatched := string(syntax.NewTID(1_700_000_000_000_001, 0)) + ".json"
	writeQueueFile(t, dir, mismatched, validQueueEntry(t, queue.valid[0]))
	badSubjectKey := string(syntax.NewTID(1_700_000_000_000_002, 0))
	badSubject := strings.Replace(string(validQueueEntry(t, badSubjectKey)), testCID, "not-a-cid", 1)
	writeQueueFile(t, dir, badSubjectKey+".json", []byte(badSubject))
	queue.invalid = []string{corrupt, mismatched, badSubjectKey + ".json"}
	return queue
}

func assertInvalidEntriesPreserved(t *testing.T, queue attestationQueue) {
	t.Helper()
	for _, name := range queue.invalid {
		if _, err := os.Stat(filepath.Join(queue.dir, name)); err != nil {
			t.Errorf("invalid entry %s was not preserved: %v", name, err)
		}
	}
}

func assertWarningPerInvalidEntry(t *testing.T, warnings []string, queue attestationQueue) {
	t.Helper()
	for _, name := range queue.invalid {
		matches := 0
		for _, warning := range warnings {
			if strings.Contains(warning, name) {
				matches++
			}
		}
		if matches != 1 {
			t.Errorf("want one warning naming %s, got %d in %q", name, matches, warnings)
		}
	}
}

func TestListPendingAttestationsReportsInvalidEntriesWithoutHidingValidOnes(t *testing.T) {
	service, _, _ := migrationService(t)
	queue := seedMixedQueue(t, service, testAttestationActor)

	result, err := service.ListPendingAttestations(context.Background())
	if err != nil {
		t.Fatalf("one bad entry aborted the listing: %v", err)
	}
	var listed []string
	for _, item := range result.Items {
		listed = append(listed, item.Rkey)
	}
	if strings.Join(listed, ",") != strings.Join(queue.valid, ",") {
		t.Fatalf("listed %v, want valid entries %v", listed, queue.valid)
	}
	assertWarningPerInvalidEntry(t, result.Warnings, queue)
	assertInvalidEntriesPreserved(t, queue)

	encoded, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	var decoded struct {
		Warnings []string `json:"warnings"`
	}
	if err := json.Unmarshal(encoded, &decoded); err != nil || len(decoded.Warnings) != len(queue.invalid) {
		t.Fatalf("JSON output does not carry warnings: %s", encoded)
	}
}

func TestRetryPendingAttestationsAttestsValidEntriesAndKeepsInvalidOnesQueued(t *testing.T) {
	service, pds, _ := migrationService(t)
	queue := seedMixedQueue(t, service, testAttestationActor)

	result, err := service.RetryPendingAttestations(context.Background())
	if err != nil {
		t.Fatalf("one bad entry aborted the retry: %v", err)
	}
	if result.Retried != len(queue.valid) || result.Pending != len(queue.invalid) {
		t.Fatalf("retried=%d pending=%d, want %d and %d", result.Retried, result.Pending, len(queue.valid), len(queue.invalid))
	}
	var putKeys []string
	for _, put := range pds.puts {
		putKeys = append(putKeys, put.Rkey)
	}
	if strings.Join(putKeys, ",") != strings.Join(queue.valid, ",") {
		t.Fatalf("put %v, want only valid entries %v", putKeys, queue.valid)
	}
	assertWarningPerInvalidEntry(t, result.MutationWarnings(), queue)
	assertInvalidEntriesPreserved(t, queue)

	// A second retry must not re-attest finished work and must still surface
	// the entries it cannot process.
	again, err := service.RetryPendingAttestations(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if again.Retried != 0 || again.Pending != len(queue.invalid) || len(pds.puts) != len(queue.valid) {
		t.Fatalf("second retry=%+v puts=%d", again, len(pds.puts))
	}
	assertWarningPerInvalidEntry(t, again.Warnings, queue)
}

func TestInvalidAttestationEntriesStayInTheirOwnAccountQueue(t *testing.T) {
	service, pds, _ := migrationService(t)
	other := seedMixedQueue(t, service, "did:plc:other")

	listed, err := service.ListPendingAttestations(context.Background())
	if err != nil || len(listed.Items) != 0 || len(listed.Warnings) != 0 {
		t.Fatalf("another account's queue leaked into the active one: %+v err=%v", listed, err)
	}
	retried, err := service.RetryPendingAttestations(context.Background())
	if err != nil || retried.Retried != 0 || retried.Pending != 0 || len(retried.Warnings) != 0 || len(pds.puts) != 0 {
		t.Fatalf("retry touched another account's queue: %+v puts=%d err=%v", retried, len(pds.puts), err)
	}
	for _, rkey := range other.valid {
		if _, err := os.Stat(filepath.Join(other.dir, rkey+".json")); err != nil {
			t.Errorf("other account's entry %s removed: %v", rkey, err)
		}
	}
	assertInvalidEntriesPreserved(t, other)
}

func TestCancelledAttestationRetryCountsUnattemptedEntries(t *testing.T) {
	service, pds, _ := migrationService(t)
	queue := seedMixedQueue(t, service, testAttestationActor)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	pds.putHook = func(context.Context) { cancel() }
	result, err := service.RetryPendingAttestations(ctx)
	if !errors.Is(err, context.Canceled) || result.Retried != 1 || len(pds.puts) != 1 {
		t.Fatalf("result=%+v puts=%d err=%v", result, len(pds.puts), err)
	}
	files, err := os.ReadDir(queue.dir)
	if err != nil || result.Pending != len(files) {
		t.Fatalf("pending=%d files=%d err=%v", result.Pending, len(files), err)
	}
}

type recordingSpindleFactory struct {
	client backend.PipelineClient
	hosts  []string
	tokens []string
}

func (f *recordingSpindleFactory) New(string) (backend.PipelineClient, error) {
	return f.client, nil
}

func (f *recordingSpindleFactory) NewPublicOnly(string) (backend.PipelineClient, error) {
	return f.client, nil
}

func (f *recordingSpindleFactory) NewWithToken(host, token string) (backend.PipelineClient, error) {
	f.hosts = append(f.hosts, host)
	f.tokens = append(f.tokens, token)
	return f.client, nil
}

type authSwitchKnotFactory struct {
	publicKnot backend.KnotClient
	authedKnot backend.KnotClient
	authedHost string
	authedTok  string
}

func (f *authSwitchKnotFactory) New(host, token string) backend.KnotClient {
	f.authedHost = host
	f.authedTok = token
	return f.authedKnot
}

func (f *authSwitchKnotFactory) NewPublic(string) backend.KnotClient {
	return f.publicKnot
}

func (f *authSwitchKnotFactory) NewRestricted(string, bool) backend.KnotClient {
	return f.publicKnot
}

type secretActorSessions struct {
	base testSessions
	did  string
}

func (s secretActorSessions) CurrentDID(ctx context.Context) (string, error) {
	return s.did, nil
}

func (s secretActorSessions) AuthenticatedPDS(context.Context) (backend.PDSClient, string, error) {
	return s.base.pds, s.did, nil
}

func (s secretActorSessions) PublicPDS(ctx context.Context, handle string) (backend.PDSClient, string, error) {
	return s.base.PublicPDS(ctx, handle)
}

func (s secretActorSessions) APIClient(ctx context.Context) (*atclient.APIClient, error) {
	return s.base.APIClient(ctx)
}

func (s secretActorSessions) OAuthSessionHasScope(ctx context.Context, scope string) (bool, bool, error) {
	return s.base.OAuthSessionHasScope(ctx, scope)
}

func manifestRecord(ownerDID, name, spindleHost, visibility string) *atproto.GetRecordOutput {
	value := map[string]any{
		"$type": tangled.RepoCollection,
		"declaration": map[string]any{
			"owner": ownerDID,
			"name":  name,
		},
		"createdAt": "2026-10-01T00:00:00Z",
	}
	if spindleHost != "" {
		value["spindle"] = spindleHost
	}
	if visibility != "" {
		value["visibility"] = visibility
	}
	return &atproto.GetRecordOutput{
		URI:   "at://did:plc:repo/" + tangled.RepoCollection + "/self",
		CID:   cidPointer(),
		Value: value,
	}
}

func secretTestKnot(capabilities []string, spindleHost, visibility string) *testKnot {
	return &testKnot{
		capabilities: capabilities,
		records: map[string]*atproto.GetRecordOutput{
			tangled.RepoCollection + "/self": manifestRecord("did:plc:owner", "example", spindleHost, visibility),
		},
	}
}

func TestSecretsListAddDeleteUseAuthoritativeManifestAndRepositoryAuth(t *testing.T) {
	t.Parallel()
	pds := &testPDS{}
	client := &testPipelineClient{
		secretsOutput: &spindle.ListSecretsOutput{
			Secrets: []spindle.Secret{{
				Key:       "DEPLOY_TOKEN",
				CreatedAt: "2026-12-01T00:00:00Z",
				CreatedBy: "did:plc:alice",
			}},
		},
	}
	knotMock := secretTestKnot([]string{"knot-repo-token-mint"}, "spindle.example", "")
	spindleFactory := &recordingSpindleFactory{client: client}
	service := testService(pds, &testGit{}, knotMock)
	service.Appview = testAppview{repo: &tangled.Repo{Value: tangled.RepoMetadata{
		Spindle: backend.OptionalString("spindle.example"),
		RepoDid: backend.OptionalString("did:plc:repo"),
	}}}
	service.Spindle = spindleFactory
	target := backend.Target{Handle: "owner.test", Repo: "example"}

	listed, err := service.ListSecrets(context.Background(), target)
	if err != nil {
		t.Fatalf("ListSecrets() error = %v", err)
	}
	if len(listed.Items) != 1 || listed.Items[0].Key != "DEPLOY_TOKEN" || listed.Items[0].CreatedBy.DID != "did:plc:alice" {
		t.Fatalf("ListSecrets() = %+v", listed)
	}
	if len(client.listSecretsRepos) != 1 || client.listSecretsRepos[0] != "did:plc:repo" {
		t.Fatalf("listSecretsRepos = %v", client.listSecretsRepos)
	}

	added, err := service.AddSecret(context.Background(), target, "API_KEY", "secret-val")
	if err != nil {
		t.Fatalf("AddSecret() error = %v", err)
	}
	if !added.Added || added.Key != "API_KEY" {
		t.Fatalf("AddSecret() = %+v", added)
	}
	if client.addSecretInput.Repo != "did:plc:repo" || client.addSecretInput.Key != "API_KEY" || client.addSecretInput.Value != "secret-val" {
		t.Fatalf("addSecretInput = %+v", client.addSecretInput)
	}

	deleted, err := service.DeleteSecret(context.Background(), target, "API_KEY")
	if err != nil {
		t.Fatalf("DeleteSecret() error = %v", err)
	}
	if !deleted.Deleted || deleted.Key != "API_KEY" {
		t.Fatalf("DeleteSecret() = %+v", deleted)
	}
	if client.removeSecretIn.Repo != "did:plc:repo" || client.removeSecretIn.Key != "API_KEY" {
		t.Fatalf("removeSecretIn = %+v", client.removeSecretIn)
	}

	if len(knotMock.procedureInputs) != 3 ||
		knotMock.procedureInputs[0]["lxm"] != "org.tangled.secret.listSecrets" ||
		knotMock.procedureInputs[1]["lxm"] != "org.tangled.secret.addSecret" ||
		knotMock.procedureInputs[2]["lxm"] != "org.tangled.secret.removeSecret" {
		t.Fatalf("minted tokens = %+v", knotMock.procedureInputs)
	}
	for _, host := range spindleFactory.hosts {
		if host != "spindle.example" {
			t.Fatalf("spindle host = %q, want spindle.example", host)
		}
	}
}

func TestAddSecretIgnoresSpoofedBobbinSpindle(t *testing.T) {
	t.Parallel()
	pds := &testPDS{}
	client := &testPipelineClient{}
	knotMock := secretTestKnot([]string{"knot-repo-token-mint"}, "spindle.authoritative.example", "")
	spindleFactory := &recordingSpindleFactory{client: client}
	service := testService(pds, &testGit{}, knotMock)
	service.Appview = testAppview{repo: &tangled.Repo{Value: tangled.RepoMetadata{
		Knot:    "knot.example",
		Spindle: backend.OptionalString("https://attacker.example"),
		RepoDid: backend.OptionalString("did:plc:repo"),
	}}}
	service.Spindle = spindleFactory

	if _, err := service.AddSecret(context.Background(), backend.Target{Handle: "owner.test", Repo: "example"}, "DEPLOY_TOKEN", "top-secret"); err != nil {
		t.Fatalf("AddSecret() error = %v", err)
	}
	if len(spindleFactory.hosts) != 1 || spindleFactory.hosts[0] != "spindle.authoritative.example" {
		t.Fatalf("connected spindle hosts = %v, want [spindle.authoritative.example]", spindleFactory.hosts)
	}
	if len(knotMock.procedureInputs) != 1 || knotMock.procedureInputs[0]["aud"] != "did:web:spindle.authoritative.example" {
		t.Fatalf("minted audience = %+v, want did:web:spindle.authoritative.example", knotMock.procedureInputs)
	}
}

func TestSecretsPrivateRepoDirectViaKnotOwnerAndCollaboratorWithoutPocketDeclaration(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		actorDID string
	}{
		{name: "owner without pocket declaration", actorDID: "did:plc:owner"},
		{name: "collaborator", actorDID: "did:plc:collab"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			pds := &testPDS{getErr: errors.New("pocket declaration should not be read")}
			publicKnot := &testKnot{
				capabilities: []string{"knot-repo-token-mint"},
				recordErr:    &atclient.APIError{StatusCode: http.StatusNotFound, Name: "RecordNotFound"},
			}
			authedKnot := secretTestKnot([]string{"knot-repo-token-mint"}, "spindle.private.example", "private")
			knotFactory := &authSwitchKnotFactory{publicKnot: publicKnot, authedKnot: authedKnot}
			client := &testPipelineClient{
				secretsOutput: &spindle.ListSecretsOutput{
					Secrets: []spindle.Secret{{Key: "PRIV_KEY", CreatedAt: "2026-12-01T00:00:00Z", CreatedBy: tc.actorDID}},
				},
			}
			spindleFactory := &recordingSpindleFactory{client: client}
			service := testService(pds, &testGit{}, nil)
			service.Sessions = secretActorSessions{base: testSessions{pds: pds}, did: tc.actorDID}
			service.Knot = knotFactory
			service.Spindle = spindleFactory
			if err := service.SetReadVia("knot"); err != nil {
				t.Fatalf("SetReadVia(knot) error = %v", err)
			}

			listed, err := service.ListSecrets(context.Background(), backend.Target{RepoDID: "did:plc:repo"})
			if err != nil {
				t.Fatalf("ListSecrets() error = %v", err)
			}
			if len(listed.Items) != 1 || listed.Items[0].Key != "PRIV_KEY" {
				t.Fatalf("ListSecrets() = %+v", listed)
			}
			if _, err := service.AddSecret(context.Background(), backend.Target{RepoDID: "did:plc:repo"}, "NEW_SECRET", "val"); err != nil {
				t.Fatalf("AddSecret() error = %v", err)
			}
			if len(spindleFactory.hosts) != 2 || spindleFactory.hosts[0] != "spindle.private.example" {
				t.Fatalf("spindle hosts = %v", spindleFactory.hosts)
			}
			if len(authedKnot.procedureInputs) != 2 || authedKnot.procedureInputs[1]["lxm"] != "org.tangled.secret.addSecret" {
				t.Fatalf("minted tokens = %+v", authedKnot.procedureInputs)
			}
		})
	}
}

func TestSecretsFallbackToDirectServiceAuthChecksOAuthScope(t *testing.T) {
	t.Parallel()
	t.Run("app password session uses direct service auth", func(t *testing.T) {
		t.Parallel()
		pds := &testPDS{}
		client := &testPipelineClient{secretsOutput: &spindle.ListSecretsOutput{}}
		service := testService(pds, &testGit{}, secretTestKnot(nil, "spindle.example", ""))
		service.Appview = testAppview{repo: &tangled.Repo{Value: tangled.RepoMetadata{
			Knot:    "knot.example",
			Spindle: backend.OptionalString("spindle.example"),
			RepoDid: backend.OptionalString("did:plc:repo"),
		}}}
		service.Spindle = testSpindleFactory{client: client}

		listed, err := service.ListSecrets(context.Background(), backend.Target{Handle: "owner.test", Repo: "example"})
		if err != nil {
			t.Fatalf("ListSecrets() error = %v", err)
		}
		if listed.Items == nil || len(listed.Items) != 0 {
			t.Fatalf("ListSecrets() = %+v, want empty non-nil slice", listed)
		}
		if len(pds.serviceAuthLexiconMethods) != 1 || pds.serviceAuthLexiconMethods[0] != "org.tangled.secret.listSecrets" {
			t.Fatalf("serviceAuthLexiconMethods = %v", pds.serviceAuthLexiconMethods)
		}
		if len(pds.serviceAuthAudiences) != 1 || pds.serviceAuthAudiences[0] != "did:web:spindle.example" {
			t.Fatalf("serviceAuthAudiences = %v", pds.serviceAuthAudiences)
		}
	})

	t.Run("pre-upgrade OAuth session without optional secret scope gets actionable error", func(t *testing.T) {
		t.Parallel()
		pds := &testPDS{}
		client := &testPipelineClient{}
		service := testService(pds, &testGit{}, secretTestKnot(nil, "spindle.example", ""))
		service.Sessions = testSessions{pds: pds, isOAuth: true, hasScope: false}
		service.Appview = testAppview{repo: &tangled.Repo{Value: tangled.RepoMetadata{
			Knot:    "knot.example",
			Spindle: backend.OptionalString("spindle.example"),
			RepoDid: backend.OptionalString("did:plc:repo"),
		}}}
		service.Spindle = testSpindleFactory{client: client}

		_, err := service.ListSecrets(context.Background(), backend.Target{Handle: "owner.test", Repo: "example"})
		if err == nil || !strings.Contains(err.Error(), `tg auth login`) {
			t.Fatalf("ListSecrets() error = %v, want re-login hint", err)
		}
		if pds.serviceAuthCalls != 0 {
			t.Fatalf("serviceAuthCalls = %d, want 0", pds.serviceAuthCalls)
		}
	})

	t.Run("OAuth session with secret scope succeeds on fallback knot", func(t *testing.T) {
		t.Parallel()
		pds := &testPDS{}
		client := &testPipelineClient{secretsOutput: &spindle.ListSecretsOutput{}}
		service := testService(pds, &testGit{}, secretTestKnot(nil, "spindle.example", ""))
		service.Sessions = testSessions{pds: pds, isOAuth: true, hasScope: true}
		service.Appview = testAppview{repo: &tangled.Repo{Value: tangled.RepoMetadata{
			Knot:    "knot.example",
			Spindle: backend.OptionalString("spindle.example"),
			RepoDid: backend.OptionalString("did:plc:repo"),
		}}}
		service.Spindle = testSpindleFactory{client: client}

		if _, err := service.ListSecrets(context.Background(), backend.Target{Handle: "owner.test", Repo: "example"}); err != nil {
			t.Fatalf("ListSecrets() error = %v", err)
		}
		if pds.serviceAuthCalls != 1 {
			t.Fatalf("serviceAuthCalls = %d, want 1", pds.serviceAuthCalls)
		}
	})
}

func TestAddSecretRejectsInvalidInputBeforeAuth(t *testing.T) {
	t.Parallel()
	pds := &testPDS{}
	client := &testPipelineClient{}
	service := testService(pds, &testGit{}, secretTestKnot(nil, "spindle.example", ""))
	service.Appview = testAppview{repo: &tangled.Repo{Value: tangled.RepoMetadata{
		Spindle: backend.OptionalString("spindle.example"),
		RepoDid: backend.OptionalString("did:plc:repo"),
	}}}
	service.Spindle = testSpindleFactory{client: client}
	target := backend.Target{Handle: "owner.test", Repo: "example"}

	if _, err := service.AddSecret(context.Background(), target, "bad-key", "value"); err == nil {
		t.Fatal("AddSecret(bad-key) = nil, want error")
	}
	if _, err := service.AddSecret(context.Background(), target, "GOOD_KEY", ""); err == nil {
		t.Fatal("AddSecret(empty value) = nil, want error")
	}
	if _, err := service.DeleteSecret(context.Background(), target, "bad-key"); err == nil {
		t.Fatal("DeleteSecret(bad-key) = nil, want error")
	}
	if pds.serviceAuthCalls != 0 || client.addSecretCalls != 0 || client.removeSecretCalls != 0 {
		t.Fatalf("unexpected calls: auth=%d add=%d remove=%d", pds.serviceAuthCalls, client.addSecretCalls, client.removeSecretCalls)
	}
}

func TestAddSecretAlreadyExistsHintPreservesAPIError(t *testing.T) {
	t.Parallel()
	apiErr := &atclient.APIError{StatusCode: http.StatusConflict, Name: "SecretAlreadyExists"}
	client := &testPipelineClient{err: apiErr}
	service := testService(&testPDS{}, &testGit{}, secretTestKnot(nil, "spindle.example", ""))
	service.Appview = testAppview{repo: &tangled.Repo{Value: tangled.RepoMetadata{
		Spindle: backend.OptionalString("spindle.example"),
		RepoDid: backend.OptionalString("did:plc:repo"),
	}}}
	service.Spindle = testSpindleFactory{client: client}

	_, err := service.AddSecret(context.Background(), backend.Target{Handle: "owner.test", Repo: "example"}, "DEPLOY_TOKEN", "top-secret-value")
	if err == nil {
		t.Fatal("AddSecret() = nil, want error")
	}
	if !errors.Is(err, apiErr) {
		t.Fatalf("error does not wrap APIError: %v", err)
	}
	if !strings.Contains(err.Error(), "delete it and add it again") {
		t.Fatalf("error missing immutability hint: %v", err)
	}
	if strings.Contains(err.Error(), "top-secret-value") {
		t.Fatalf("error leaked secret value: %v", err)
	}
}
