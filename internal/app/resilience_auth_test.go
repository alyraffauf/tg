package app

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/bluesky-social/indigo/atproto/atclient"
	"github.com/bluesky-social/indigo/atproto/syntax"

	"github.com/alyraffauf/tg/knot"
	"github.com/alyraffauf/tg/tangled"
)

type versionsTestKnot struct {
	*testKnot

	versions map[string]*knot.RecordVersions
}

func (k *versionsTestKnot) ListRecordVersions(_ context.Context, uri, _ string) (*knot.RecordVersions, error) {
	if page, ok := k.versions[uri]; ok {
		return page, nil
	}
	return &knot.RecordVersions{URI: uri}, nil
}

type staticBearerAuth string

func (b staticBearerAuth) DoWithAuth(c *http.Client, req *http.Request, _ syntax.NSID) (*http.Response, error) {
	req.Header.Set("Authorization", "Bearer "+string(b))
	return c.Do(req)
}

func TestFinishWriteFallbackChangeLookup(t *testing.T) {
	pds := &testPDS{}
	receiptURI := "at://did:plc:repo/org.tangled.track.ticket/1"
	knotClient := &versionsTestKnot{
		testKnot: &testKnot{},
		versions: map[string]*knot.RecordVersions{
			receiptURI: {
				URI: receiptURI,
				Versions: []knot.RecordVersion{
					{ChangeID: "change-newest", Editor: "did:plc:owner", CID: testCID},
					{ChangeID: "change-older", Editor: "did:plc:other", CID: testCID},
				},
			},
		},
	}
	service := testService(pds, &testGit{}, &testKnot{})
	service.knot = &testKnotFactory{client: knotClient}
	service.attestationDirectory = t.TempDir()

	repoDID := "did:plc:repo"
	repo := &tangled.Repo{
		OwnerDID: "did:plc:owner",
		Value:    tangled.RepoMetadata{Knot: "knot.example", RepoDid: &repoDID},
	}
	receipt := knot.Receipt{URI: receiptURI, CID: testCID}
	warnings := service.finishWrite(context.Background(), pds, "did:plc:owner", repo, receipt)
	if len(warnings) != 0 {
		t.Fatalf("finishWrite warnings = %v, want none", warnings)
	}
	if len(pds.puts) != 1 {
		t.Fatalf("puts = %d, want 1", len(pds.puts))
	}
	record, ok := pds.puts[0].Record.(map[string]any)
	if !ok {
		t.Fatalf("record type = %T", pds.puts[0].Record)
	}
	if record["change"] != "change-newest" {
		t.Fatalf("attestation change = %v, want change-newest", record["change"])
	}

	// If the only matching CID belongs to another editor, omit change rather than misattributing it.
	pdsOther := &testPDS{}
	otherKnot := &versionsTestKnot{
		testKnot: &testKnot{},
		versions: map[string]*knot.RecordVersions{
			receiptURI: {
				URI: receiptURI,
				Versions: []knot.RecordVersion{
					{ChangeID: "change-other", Editor: "did:plc:someone-else", CID: testCID},
				},
			},
		},
	}
	service.knot = &testKnotFactory{client: otherKnot}
	warnings = service.finishWrite(context.Background(), pdsOther, "did:plc:owner", repo, receipt)
	if len(warnings) != 0 || len(pdsOther.puts) != 1 {
		t.Fatalf("warnings=%v puts=%d", warnings, len(pdsOther.puts))
	}
	otherRecord, ok := pdsOther.puts[0].Record.(map[string]any)
	if !ok {
		t.Fatalf("record type = %T", pdsOther.puts[0].Record)
	}
	if _, hasChange := otherRecord["change"]; hasChange {
		t.Fatalf("attestation misattributed another editor's change: %+v", otherRecord)
	}
}

func TestBobbinReadAuthProxiedSignedAndNone(t *testing.T) {
	var gotProxyHeader, gotAuthHeader, gotPath string
	pdsServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotProxyHeader = r.Header.Get("Atproto-Proxy")
		gotAuthHeader = r.Header.Get("Authorization")
		gotPath = r.URL.RequestURI()
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("proxied-ok"))
	}))
	defer pdsServer.Close()

	pds := &testPDS{}
	service := testService(pds, &testGit{}, &testKnot{})
	service.appviewHost = "https://api.tangled.org"
	service.sessions = testSessions{
		pds: pds,
		api: &atclient.APIClient{
			Client: pdsServer.Client(),
			Host:   pdsServer.URL,
			Auth:   staticBearerAuth("pds-access-token"),
		},
	}

	if err := service.SetReadAuth("proxied"); err != nil {
		t.Fatalf("SetReadAuth(proxied) error = %v", err)
	}
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "https://api.tangled.org/xrpc/org.tangled.repo.getRepo?repo=aly.gg/tg", http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Tangled-Viewer", "should-be-removed")
	resp, proxied, err := service.proxyBobbinRead(req, syntax.NSID("org.tangled.repo.getRepo"))
	if err != nil || !proxied {
		t.Fatalf("proxyBobbinRead() = (proxied=%v, err=%v)", proxied, err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	if string(body) != "proxied-ok" {
		t.Fatalf("body = %q, want proxied-ok", string(body))
	}
	if gotProxyHeader != "did:web:api.tangled.org#tangled_bobbin" {
		t.Fatalf("Atproto-Proxy = %q, want did:web:api.tangled.org#tangled_bobbin", gotProxyHeader)
	}
	if gotAuthHeader != "Bearer pds-access-token" {
		t.Fatalf("Authorization = %q, want Bearer pds-access-token", gotAuthHeader)
	}
	if gotPath != "/xrpc/org.tangled.repo.getRepo?repo=aly.gg/tg" {
		t.Fatalf("path = %q", gotPath)
	}

	token, err := service.bobbinReadServiceToken(context.Background(), syntax.NSID("org.tangled.repo.getRepo"))
	if err != nil {
		t.Fatalf("bobbinReadServiceToken() error = %v", err)
	}
	if token == "" {
		t.Fatal("bobbinReadServiceToken() returned empty token")
	}
	if len(pds.serviceAuthAudiences) != 1 || pds.serviceAuthAudiences[0] != "did:web:api.tangled.org#tangled_bobbin" {
		t.Fatalf("serviceAuthAudiences = %v", pds.serviceAuthAudiences)
	}

	if err := service.SetReadAuth("none"); err != nil {
		t.Fatalf("SetReadAuth(none) error = %v", err)
	}
	if service.readAuthModeValue() != tangled.ReadAuthNone {
		t.Fatalf("mode = %q, want none", service.readAuthModeValue())
	}
	if err := service.SetReadAuth("bogus"); err == nil {
		t.Fatal("SetReadAuth(bogus) succeeded, want error")
	}
}

func TestRepoPermissionsRespectsAnonymousReadAuth(t *testing.T) {
	service := testService(&testPDS{}, &testGit{}, &testKnot{})
	if err := service.SetReadAuth("none"); err != nil {
		t.Fatal(err)
	}
	perms, err := service.RepoPermissions(context.Background(), migrationTarget())
	if err != nil {
		t.Fatalf("RepoPermissions(anonymous) error = %v", err)
	}
	if perms.Role != "anonymous" || perms.Viewer != "" || perms.CanPush || perms.CanContribute == nil || *perms.CanContribute {
		t.Fatalf("perms = %+v, want anonymous viewer with canPush=false, canContribute=false", perms)
	}
}
