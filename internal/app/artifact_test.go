package app

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bluesky-social/indigo/atproto/identity"
	"github.com/bluesky-social/indigo/atproto/syntax"

	"github.com/alyraffauf/tg/atproto"
	"github.com/alyraffauf/tg/knot"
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
	service := &Service{appview: appview, resolver: resolver}

	t.Run("unfiltered attaches tags and warns on malformed record", func(t *testing.T) {
		res, err := service.ListArtifacts(context.Background(), Target{Handle: "aly.gg", Repo: "tg"}, ArtifactListOptions{Order: "newest"})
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
		res, err := service.ListArtifacts(context.Background(), Target{Handle: "aly.gg", Repo: "tg"}, ArtifactListOptions{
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
		aliasRes, err := service.ListArtifacts(context.Background(), Target{Handle: "aly.gg", Repo: "tg"}, ArtifactListOptions{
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
		_, err := service.ListArtifacts(context.Background(), Target{Handle: "aly.gg", Repo: "tg"}, ArtifactListOptions{Tag: "v9.9.9"})
		if err == nil || !strings.Contains(err.Error(), "not found") {
			t.Fatalf("expected tag not found error, got %v", err)
		}
	})

	t.Run("validation errors", func(t *testing.T) {
		if _, err := service.ListArtifacts(context.Background(), Target{Handle: "aly.gg", Repo: "tg"}, ArtifactListOptions{Order: "random"}); err == nil {
			t.Fatal("expected invalid order error")
		}
		if _, err := service.ListArtifacts(context.Background(), Target{Handle: "aly.gg", Repo: "tg"}, ArtifactListOptions{Limit: 1001}); err == nil {
			t.Fatal("expected limit > 1000 error")
		}
	})
}

func TestListArtifactsWarnsWhenTagsUnavailable(t *testing.T) {
	commit := strings.Repeat("3", 40)
	service := &Service{
		appview: testAppview{
			repo:       testArtifactRepo(),
			gitTagsErr: errors.New("mirror down"),
			artifacts: &tangled.ArtifactList{
				Items: []tangled.ArtifactListItem{
					{URI: "at://did:plc:repo/org.tangled.repo.artifact/3k1", CID: testCID, Value: makeArtifactRaw("bin.tar.gz", commit, "application/gzip", "2026-12-17T00:00:00Z", "", 100)},
				},
			},
		},
		resolver: testResolver{},
	}

	res, err := service.ListArtifacts(context.Background(), Target{Handle: "aly.gg", Repo: "tg"}, ArtifactListOptions{})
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
	service := &Service{
		appview: testAppview{
			repo: privateRepo,
			gitTags: &tangled.GitTagList{
				Tags: []tangled.GitTag{{Name: "v1.0.0", OID: commit, Artifacts: []tangled.ArtifactListItem{
					{URI: "at://did:plc:repo/org.tangled.repo.artifact/3k1", CID: testCID, Value: makeArtifactRaw("secret.tar.gz", commit, "application/gzip", "2026-12-17T00:00:00Z", "", 100)},
				}}},
			},
		},
		resolver: testResolver{},
	}

	res, err := service.ListArtifacts(context.Background(), Target{Handle: "aly.gg", Repo: "tg"}, ArtifactListOptions{Tag: "v1.0.0"})
	if err != nil {
		t.Fatalf("ListArtifacts() error = %v", err)
	}
	if len(res.Items) != 1 || res.Items[0].DownloadURL != "" {
		t.Fatalf("private repo artifact DownloadURL = %q, want empty", res.Items[0].DownloadURL)
	}

	if err = service.SetWebURL("https://staging.example.com/forge"); err != nil {
		t.Fatalf("SetWebURL() error = %v", err)
	}
	res, err = service.ListArtifacts(context.Background(), Target{Handle: "aly.gg", Repo: "tg"}, ArtifactListOptions{Tag: "v1.0.0"})
	if err != nil {
		t.Fatalf("ListArtifacts(custom web URL) error = %v", err)
	}
	if len(res.Items) != 1 || res.Items[0].DownloadURL != "" {
		t.Fatalf("private repo artifact DownloadURL with custom web URL = %q, want empty", res.Items[0].DownloadURL)
	}
}

func TestArtifactDownloadURLRespectsWebURLAndFallbacks(t *testing.T) {
	commit := strings.Repeat("8", 40)
	service := &Service{
		appview: testAppview{
			repo: testArtifactRepo(),
			gitTags: &tangled.GitTagList{
				Tags: []tangled.GitTag{{Name: "v1.0.0", OID: commit, Artifacts: []tangled.ArtifactListItem{
					{URI: "at://did:plc:repo/org.tangled.repo.artifact/3k1", CID: testCID, Value: makeArtifactRaw("app.tar.gz", commit, "application/gzip", "2026-12-17T00:00:00Z", "", 100)},
				}}},
			},
		},
		resolver: testResolver{},
	}
	if err := service.SetWebURL("https://Staging.Example.com/forge///"); err != nil {
		t.Fatalf("SetWebURL() error = %v", err)
	}

	listed, err := service.ListArtifacts(context.Background(), Target{Handle: "aly.gg", Repo: "tg"}, ArtifactListOptions{Tag: "v1.0.0"})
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
	fallback := service.artifactDownloadURL(repoNoName, "", "", "did:plc:repo", "3k1", testCID)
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
	service := &Service{
		readVia: "knot",
		knot:    &testKnotFactory{client: knotClient},
		resolver: testResolver{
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

	res, err := service.ListArtifacts(context.Background(), Target{RepoDID: "did:plc:repo"}, ArtifactListOptions{Tag: "v0.12.0"})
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

	newUploadService := func() (*Service, *testPDS, *testKnot) {
		pds := &testPDS{}
		knotClient := &testKnot{
			capabilities: []string{knot.CapabilitySocialWrites},
		}
		service := &Service{
			appview: testAppview{
				repo: testArtifactRepo(),
				gitTags: &tangled.GitTagList{
					Tags: []tangled.GitTag{{Name: "v1.2.0", OID: commit}},
				},
			},
			sessions: testSessions{pds: pds},
			knot:     &testKnotFactory{client: knotClient},
			resolver: testResolver{},
		}
		return service, pds, knotClient
	}

	t.Run("single file with name override", func(t *testing.T) {
		service, pds, knotClient := newUploadService()
		res, err := service.UploadArtifacts(context.Background(), Target{Handle: "aly.gg", Repo: "tg"}, ArtifactUploadOptions{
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
		res, err := service.UploadArtifacts(context.Background(), Target{Handle: "aly.gg", Repo: "tg"}, ArtifactUploadOptions{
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
		res, err := service.UploadArtifacts(context.Background(), Target{Handle: "aly.gg", Repo: "tg"}, ArtifactUploadOptions{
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
		res, err := service.UploadArtifacts(context.Background(), Target{Handle: "aly.gg", Repo: "tg"}, ArtifactUploadOptions{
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
			opts ArtifactUploadOptions
		}{
			{"missing tag", ArtifactUploadOptions{Files: []string{tarPath}}},
			{"no files", ArtifactUploadOptions{Tag: "v1.2.0"}},
			{"name with multiple files", ArtifactUploadOptions{Tag: "v1.2.0", Name: "one.tar.gz", Files: []string{tarPath, htmlPath}}},
			{"name with slash", ArtifactUploadOptions{Tag: "v1.2.0", Name: "sub/file.tar.gz", Files: []string{tarPath}}},
			{"name over 255 bytes", ArtifactUploadOptions{Tag: "v1.2.0", Name: strings.Repeat("a", 256), Files: []string{tarPath}}},
			{"empty file", ArtifactUploadOptions{Tag: "v1.2.0", Files: []string{emptyPath}}},
			{"directory", ArtifactUploadOptions{Tag: "v1.2.0", Files: []string{dir}}},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				if _, err := service.UploadArtifacts(context.Background(), Target{Handle: "aly.gg", Repo: "tg"}, tc.opts); err == nil {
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
	newDeleteService := func(items []tangled.ArtifactListItem, awaitErr error) (*Service, *testKnot) {
		pds := &testPDS{}
		knotClient := &testKnot{
			capabilities: []string{knot.CapabilitySocialWrites},
		}
		service := &Service{
			appview: testAppview{
				repo:      testArtifactRepo(),
				repoByDID: testArtifactRepo(),
				awaitErr:  awaitErr,
				gitTags: &tangled.GitTagList{
					Tags: []tangled.GitTag{{Name: "v1.2.0", OID: commit, Artifacts: items}},
				},
				artifacts: &tangled.ArtifactList{Items: items},
			},
			sessions: testSessions{pds: pds},
			knot:     &testKnotFactory{client: knotClient},
			resolver: testResolver{},
		}
		return service, knotClient
	}

	t.Run("delete by rkey", func(t *testing.T) {
		service, knotClient := newDeleteService(nil, nil)
		res, err := service.DeleteArtifact(context.Background(), Target{Handle: "aly.gg", Repo: "tg"}, ArtifactDeleteOptions{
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
	})

	t.Run("delete by AT URI without target resolves repo from URI", func(t *testing.T) {
		service, knotClient := newDeleteService(nil, errors.New("indexer lagging"))
		uri := "at://did:plc:repo/org.tangled.repo.artifact/3m2zq4c6pmk2a"
		res, err := service.DeleteArtifact(context.Background(), Target{}, ArtifactDeleteOptions{
			Artifact: uri,
		})
		if err != nil {
			t.Fatalf("DeleteArtifact() error = %v", err)
		}
		if res.URI != uri || len(res.Warnings) != 1 {
			t.Fatalf("result = %+v", res)
		}
		if len(knotClient.procedureInputs) != 1 || knotClient.procedureInputs[0]["rkey"] != "3m2zq4c6pmk2a" {
			t.Fatalf("procedureInputs = %+v", knotClient.procedureInputs)
		}
	})

	t.Run("delete by tag and unique filename passes swapRecord and resolves repo once", func(t *testing.T) {
		var getRepoCalls int
		service, knotClient := newDeleteService([]tangled.ArtifactListItem{
			{URI: "at://did:plc:repo/org.tangled.repo.artifact/3m2zq4c6pmk2a", CID: testCID, Value: makeArtifactRaw("tg.tar.gz", commit, "application/gzip", "2026-12-17T00:00:00Z", "did:plc:owner", 128)},
		}, nil)
		av := service.appview.(testAppview)
		av.getRepoHook = func(string) { getRepoCalls++ }
		service.appview = av

		res, err := service.DeleteArtifact(context.Background(), Target{Handle: "aly.gg", Repo: "tg"}, ArtifactDeleteOptions{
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

	t.Run("delete by tag rejects mismatched repo DID in matched artifact URI", func(t *testing.T) {
		service, knotClient := newDeleteService([]tangled.ArtifactListItem{
			{URI: "at://did:plc:other/org.tangled.repo.artifact/3m2zq4c6pmk2a", CID: testCID, Value: makeArtifactRaw("tg.tar.gz", commit, "application/gzip", "2026-12-17T00:00:00Z", "did:plc:owner", 128)},
		}, nil)
		_, err := service.DeleteArtifact(context.Background(), Target{Handle: "aly.gg", Repo: "tg"}, ArtifactDeleteOptions{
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
		_, err := service.DeleteArtifact(context.Background(), Target{Handle: "aly.gg", Repo: "tg"}, ArtifactDeleteOptions{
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
		_, err := service.DeleteArtifact(context.Background(), Target{Handle: "aly.gg", Repo: "tg"}, ArtifactDeleteOptions{
			Artifact: "at://did:plc:other/org.tangled.repo.artifact/3m2zq4c6pmk2a",
		})
		if err == nil || !strings.Contains(err.Error(), "targets did:plc:other") {
			t.Fatalf("expected mismatch error, got %v", err)
		}
	})
}
