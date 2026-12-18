package tangled

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/bluesky-social/indigo/atproto/atclient"
	"github.com/bluesky-social/indigo/atproto/syntax"
)

func TestDoXRPCGetRepeatableQueryAndViewerAuth(t *testing.T) {
	var gotPath, gotAccept, gotViewer string
	var gotDids []string
	var gotLimit string

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("method = %s, want GET", r.Method)
		}
		gotPath = r.URL.Path
		gotAccept = r.Header.Get("Accept")
		gotViewer = r.Header.Get("X-Tangled-Viewer")
		gotDids = append([]string(nil), r.URL.Query()["dids"]...)
		gotLimit = r.URL.Query().Get("limit")
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_, _ = w.Write([]byte(`{"repos":[]}`))
	}))
	defer server.Close()

	client := Tangled{
		Client: &atclient.APIClient{
			Client: server.Client(),
			Host:   server.URL,
			Auth: ViewerAuth{
				Token: func(context.Context) (string, error) { return "viewer-tok", nil },
			},
		},
	}

	resp, err := client.DoXRPC(context.Background(), XRPCRequest{
		NSID:   syntax.NSID("org.tangled.repo.getReposByRepoDids"),
		Method: http.MethodGet,
		Query: []XRPCField{
			{Key: "dids", Value: "did:plc:aaa"},
			{Key: "dids", Value: "did:plc:bbb"},
			{Key: "limit", Value: "10"},
		},
	})
	if err != nil {
		t.Fatalf("DoXRPC() error = %v", err)
	}
	if gotPath != "/xrpc/org.tangled.repo.getReposByRepoDids" {
		t.Fatalf("path = %q", gotPath)
	}
	if gotAccept != "application/json" {
		t.Fatalf("Accept = %q, want application/json", gotAccept)
	}
	if gotViewer != "viewer-tok" {
		t.Fatalf("X-Tangled-Viewer = %q, want viewer-tok", gotViewer)
	}
	if !slices.Equal(gotDids, []string{"did:plc:aaa", "did:plc:bbb"}) {
		t.Fatalf("dids = %v, want [did:plc:aaa did:plc:bbb]", gotDids)
	}
	if gotLimit != "10" {
		t.Fatalf("limit = %q, want 10", gotLimit)
	}
	if resp.Status != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.Status)
	}
	if resp.ContentType != "application/json; charset=utf-8" {
		t.Fatalf("ContentType = %q", resp.ContentType)
	}
	if string(resp.Body) != `{"repos":[]}` {
		t.Fatalf("Body = %q", resp.Body)
	}
}

func TestDoXRPCPostJSONBodySkipsViewerAuth(t *testing.T) {
	var gotContentType, gotAccept, gotViewer string
	var gotBody []byte

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("method = %s, want POST", r.Method)
		}
		gotContentType = r.Header.Get("Content-Type")
		gotAccept = r.Header.Get("Accept")
		gotViewer = r.Header.Get("X-Tangled-Viewer")
		var err error
		gotBody, err = io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read body: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":{},"output":{"ready":true}}`))
	}))
	defer server.Close()

	client := Tangled{
		Client: &atclient.APIClient{
			Client: server.Client(),
			Host:   server.URL,
			Auth: ViewerAuth{
				Token: func(context.Context) (string, error) { return "viewer-tok", nil },
			},
		},
	}

	payload := []byte(`{"enrich":[],"xrpc":"org.tangled.bobbin.getCoverage"}`)
	resp, err := client.DoXRPC(context.Background(), XRPCRequest{
		NSID:   syntax.NSID("org.tangled.query.enrichResponse"),
		Method: http.MethodPost,
		Body:   payload,
	})
	if err != nil {
		t.Fatalf("DoXRPC() error = %v", err)
	}
	if gotContentType != "application/json" {
		t.Fatalf("Content-Type = %q, want application/json", gotContentType)
	}
	if gotAccept != "application/json" {
		t.Fatalf("Accept = %q, want application/json", gotAccept)
	}
	if gotViewer != "" {
		t.Fatalf("X-Tangled-Viewer = %q, want empty on POST", gotViewer)
	}
	if !bytes.Equal(gotBody, payload) {
		t.Fatalf("body = %q, want %q", gotBody, payload)
	}
	if resp.Status != http.StatusOK || string(resp.Body) != `{"data":{},"output":{"ready":true}}` {
		t.Fatalf("resp = %+v", resp)
	}
}

func TestDoXRPCRedirectPolicies(t *testing.T) {
	t.Run("anonymous POST refuses cross-origin 307 redirect", func(t *testing.T) {
		var secondHit bool
		second := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			secondHit = true
			w.WriteHeader(http.StatusOK)
		}))
		defer second.Close()

		first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, second.URL+"/xrpc/steal", http.StatusTemporaryRedirect)
		}))
		defer first.Close()

		client := Tangled{
			Client: &atclient.APIClient{
				Client: NewViewerHTTPClient(first.Client()),
				Host:   first.URL,
			},
		}
		_, err := client.DoXRPC(context.Background(), XRPCRequest{
			NSID:   syntax.NSID("org.tangled.query.enrichResponse"),
			Method: http.MethodPost,
			Body:   []byte(`{"secret":"payload"}`),
		})
		if err == nil || !strings.Contains(err.Error(), "refusing cross-origin redirect") {
			t.Fatalf("err = %v, want cross-origin redirect refusal", err)
		}
		if secondHit {
			t.Fatal("POST body was redirected to another origin")
		}
	})

	t.Run("archive GET follows cross-origin redirect and strips auth", func(t *testing.T) {
		var mirrorViewer, mirrorAuth string
		mirror := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mirrorViewer = r.Header.Get("X-Tangled-Viewer")
			mirrorAuth = r.Header.Get("Authorization")
			w.Header().Set("Content-Type", "application/gzip")
			_, _ = w.Write([]byte("archive-bytes"))
		}))
		defer mirror.Close()

		appview := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("X-Tangled-Viewer") != "viewer-tok" {
				t.Errorf("appview did not receive viewer token")
			}
			http.Redirect(w, r, mirror.URL+"/archive.tar.gz", http.StatusFound)
		}))
		defer appview.Close()

		client := Tangled{
			Client: &atclient.APIClient{
				Client: NewViewerHTTPClient(appview.Client()),
				Host:   appview.URL,
				Auth: ViewerAuth{
					Token: func(context.Context) (string, error) { return "viewer-tok", nil },
				},
			},
		}
		resp, err := client.DoXRPC(context.Background(), XRPCRequest{
			NSID:   syntax.NSID(archiveNSID),
			Method: http.MethodGet,
			Query:  []XRPCField{{Key: "repo", Value: "did:plc:repo"}},
		})
		if err != nil {
			t.Fatalf("DoXRPC(getArchive) error = %v", err)
		}
		if string(resp.Body) != "archive-bytes" {
			t.Fatalf("Body = %q", resp.Body)
		}
		if mirrorViewer != "" || mirrorAuth != "" {
			t.Fatalf("auth leaked on cross-origin archive redirect: viewer=%q auth=%q", mirrorViewer, mirrorAuth)
		}
	})
}

func TestViewerAuthProxiedDoesNotProxyNonAppviewNSID(t *testing.T) {
	var proxyCalled bool
	var appviewPath string
	appview := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		appviewPath = r.URL.Path
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":"MethodNotFound","message":"unknown"}`))
	}))
	defer appview.Close()

	client := Tangled{
		Client: &atclient.APIClient{
			Client: appview.Client(),
			Host:   appview.URL,
			Auth: ViewerAuth{
				Mode: func() ReadAuthMode { return ReadAuthProxied },
				Proxy: func(*http.Request, syntax.NSID) (*http.Response, bool, error) {
					proxyCalled = true
					return nil, false, errors.New("proxy must not be called for com.atproto.*")
				},
			},
		},
	}

	_, err := client.DoXRPC(context.Background(), XRPCRequest{
		NSID:   syntax.NSID("com.atproto.server.getSession"),
		Method: http.MethodGet,
	})
	if err == nil {
		t.Fatal("expected 404 error from appview")
	}
	if proxyCalled {
		t.Fatal("PDS proxy was invoked for PDS-local NSID com.atproto.server.getSession")
	}
	if appviewPath != "/xrpc/com.atproto.server.getSession" {
		t.Fatalf("appviewPath = %q, want /xrpc/com.atproto.server.getSession", appviewPath)
	}
}

func TestDoXRPCErrors(t *testing.T) {
	t.Run("structured xrpc error sanitizes controls", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"InvalidRequest","message":"bad \u001b[31mparam\u001b[0m\u009b2J"}`))
		}))
		defer server.Close()

		client := Tangled{Client: &atclient.APIClient{Client: server.Client(), Host: server.URL}}
		_, err := client.DoXRPC(context.Background(), XRPCRequest{
			NSID:   syntax.NSID("org.tangled.repo.listIssues"),
			Method: http.MethodGet,
		})
		if err == nil {
			t.Fatal("expected error, got nil")
		}
		var apiErr *atclient.APIError
		if !errors.As(err, &apiErr) {
			t.Fatalf("expected *atclient.APIError, got %T (%v)", err, err)
		}
		if apiErr.StatusCode != http.StatusBadRequest || apiErr.Name != "InvalidRequest" {
			t.Fatalf("apiErr = %+v", apiErr)
		}
		if strings.ContainsAny(err.Error(), "\x1b\u009b") {
			t.Fatalf("error leaked raw control characters: %q", err.Error())
		}
		if !strings.Contains(err.Error(), `\x1b[31mparam`) {
			t.Fatalf("error = %q, want escaped control sequence", err.Error())
		}
	})

	t.Run("plain text error sanitizes controls", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = w.Write([]byte("invalid \x1b]0;pwn\x07json body\n"))
		}))
		defer server.Close()

		client := Tangled{Client: &atclient.APIClient{Client: server.Client(), Host: server.URL}}
		_, err := client.DoXRPC(context.Background(), XRPCRequest{
			NSID:   syntax.NSID("org.tangled.query.enrichResponse"),
			Method: http.MethodPost,
			Body:   []byte(`{}`),
		})
		if err == nil || !strings.Contains(err.Error(), "json body") {
			t.Fatalf("err = %v, want plain text body included", err)
		}
		if strings.ContainsAny(err.Error(), "\x1b\x07") {
			t.Fatalf("err leaked raw terminal controls: %q", err.Error())
		}
	})

	t.Run("unsupported method, invalid nsid, and missing client", func(t *testing.T) {
		var nilClient *Tangled
		if _, err := nilClient.DoXRPC(context.Background(), XRPCRequest{NSID: "org.tangled.bobbin.getCoverage", Method: http.MethodGet}); err == nil {
			t.Fatal("nil client should fail")
		}
		client := Tangled{Client: &atclient.APIClient{Host: "https://api.example"}}
		if _, err := client.DoXRPC(context.Background(), XRPCRequest{NSID: "org.tangled.bobbin.getCoverage", Method: http.MethodDelete}); err == nil {
			t.Fatal("DELETE should fail")
		}
		if _, err := client.DoXRPC(context.Background(), XRPCRequest{Method: http.MethodGet}); err == nil {
			t.Fatal("empty NSID should fail")
		}
		if _, err := client.DoXRPC(context.Background(), XRPCRequest{NSID: "../_ready", Method: http.MethodGet}); err == nil {
			t.Fatal("path traversal NSID should fail at transport boundary")
		}
	})
}

func TestListIssuesRejectsUnexpectedRecordType(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/xrpc/org.tangled.repo.listIssues" {
			t.Fatalf("unexpected request path %q", request.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"items":[{"uri":"at://did:plc:repo/sh.tangled.repo.issue/abc","value":{"$type":"sh.tangled.repo.pull"},"state":"open","commentCount":0}]}`))
	}))
	defer server.Close()

	client := Tangled{Client: &atclient.APIClient{Client: server.Client(), Host: server.URL}}
	result, err := client.ListIssues(context.Background(), "did:plc:repo", ListOpts{})
	if err != nil {
		t.Fatalf("ListIssues error = %v", err)
	}
	if len(result.Items) != 0 || len(result.Warnings) != 1 {
		t.Fatalf("ListIssues() = %+v, want one warning and no items", result)
	}
}

func TestTicketAuthorFilterAppliesBeforeLimitAcrossPages(t *testing.T) {
	pages := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		pages++
		if r.URL.Path != "/xrpc/org.tangled.repo.listIssues" || r.URL.Query().Get("author") != "" {
			t.Errorf("request=%s", r.URL)
		}
		author := "did:plc:other"
		cursor := ",\"cursor\":\"next\""
		key := "first"
		if pages == 2 {
			author = "did:plc:alice"
			cursor = ""
			key = "second"
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"items":[{"uri":"at://did:plc:repo/org.tangled.track.ticket/%s","cid":"cid","author":"%s","state":"open","value":{"$type":"org.tangled.track.ticket","title":{"$type":"org.tangled.markup.markdown#inline","text":"Title"},"state":"open","createdAt":"2026-10-01T00:00:00Z"}}]%s}`, key, author, cursor)
	}))
	defer server.Close()
	client := Tangled{Client: &atclient.APIClient{Host: server.URL, Client: server.Client()}}
	result, err := client.ListIssues(context.Background(), "did:plc:repo", ListOpts{Author: "did:plc:alice", MaxItems: 1})
	if err != nil || pages != 2 || len(result.Items) != 1 || result.Items[0].Author != "did:plc:alice" {
		t.Fatalf("result=%+v pages=%d err=%v", result, pages, err)
	}
}

func TestTicketMatchAppliesBeforeLimitAcrossPages(t *testing.T) {
	pages := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		pages++
		labels := ""
		cursor := ",\"cursor\":\"next\""
		if pages == 2 {
			labels = `,"tangledLabels":[{"$type":"org.tangled.label.defs#labelToken","key":"bug"}]`
			cursor = ""
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"items":[{"uri":"at://did:plc:repo/org.tangled.track.ticket/t%d","cid":"cid","author":"did:plc:alice","state":"open","value":{"$type":"org.tangled.track.ticket","title":{"text":"Title"},"state":"open"%s,"createdAt":"2026-10-01T00:00:00Z"}}]%s}`, pages, labels, cursor)
	}))
	defer server.Close()
	client := Tangled{Client: &atclient.APIClient{Host: server.URL, Client: server.Client()}}
	hasBug := func(ticket Ticket) bool {
		return len(ticket.TangledLabels) == 1 && ticket.TangledLabels[0].Key == "bug"
	}
	result, err := client.ListIssues(context.Background(), "did:plc:repo", ListOpts{MaxItems: 1, Match: hasBug})
	if err != nil || pages != 2 || len(result.Items) != 1 || result.Items[0].URI != "at://did:plc:repo/org.tangled.track.ticket/t2" {
		t.Fatalf("result=%+v pages=%d err=%v", result, pages, err)
	}
}

func TestPullFilterMapsMergedToCompletedStatus(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("status") != "completed" || r.URL.Query().Get("state") != "" {
			t.Errorf("query=%s", r.URL.RawQuery)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"items":[{"uri":"at://did:plc:repo/org.tangled.track.ticket/key","author":"did:plc:alice","state":"completed","value":{"$type":"org.tangled.track.ticket","targetBranch":"main","title":{"text":"Title"},"state":"completed"}}]}`)
	}))
	defer server.Close()
	client := Tangled{Client: &atclient.APIClient{Host: server.URL, Client: server.Client()}}
	result, err := client.ListPulls(context.Background(), "did:plc:repo", ListOpts{State: "merged"})
	if err != nil || len(result.Items) != 1 || result.Items[0].State != "merged" {
		t.Fatalf("result=%+v err=%v", result, err)
	}
}

func TestDetailedTicketUsesInitialAuthor(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/xrpc/org.tangled.track.getTicketView" || r.URL.Query().Get("uri") == "" {
			t.Errorf("request=%s", r.URL)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"uri":"at://did:plc:repo/org.tangled.track.ticket/key","cid":"cid","author":{"did":"did:plc:alice"},"title":{"text":"Title"},"state":"closed","createdAt":"2026-10-01T00:00:00Z"}`)
	}))
	defer server.Close()
	client := Tangled{Client: &atclient.APIClient{Host: server.URL, Client: server.Client()}}
	item, err := client.GetTicket(context.Background(), "at://did:plc:repo/org.tangled.track.ticket/key")
	if err != nil || item.Author != "did:plc:alice" || item.URI != "at://did:plc:repo/org.tangled.track.ticket/key" || item.CID != "cid" {
		t.Fatalf("item=%+v err=%v", item, err)
	}
}

func TestFormatPatchStreamsTextAndMergeUsesCurrentEndpoint(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			if r.URL.Path != "/xrpc/org.tangled.temp.git.formatPatch" || r.URL.Query().Get("from") != "base" || r.URL.Query().Get("to") != "head" {
				t.Errorf("request=%s", r.URL)
			}
			_, _ = fmt.Fprint(w, "From commit Mon Sep 17 00:00:00 2001\n")
			return
		}
		if r.URL.Path != "/xrpc/org.tangled.temp.git.mergeCommit" || r.Header.Get("Authorization") != "Bearer push-token" {
			t.Errorf("merge=%s auth=%s", r.URL, r.Header.Get("Authorization"))
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{}`)
	}))
	defer server.Close()
	client := Tangled{Client: &atclient.APIClient{Host: server.URL, Client: server.Client()}}
	patch, err := client.FormatPatch(context.Background(), "did:plc:repo", "base", "head")
	if err != nil || len(patch) == 0 {
		t.Fatalf("patch=%q err=%v", patch, err)
	}
	if err := client.Merge(context.Background(), "push-token", map[string]any{"style": map[string]any{"$type": "org.tangled.temp.git.mergeCommit#mergeStyleRebase"}}); err != nil {
		t.Fatal(err)
	}
}

func FuzzManifestResponse(f *testing.F) {
	f.Add([]byte(`{"uri":"at://did:plc:repo/org.tangled.repo.manifest/self","value":{"$type":"org.tangled.repo.manifest","declaration":{"owner":"did:plc:alice","name":"Repo"}}}`))
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 1<<20 {
			t.Skip()
		}
		var repo Repo
		_ = json.Unmarshal(data, &repo)
	})
}

func TestFormatPatchPreservesMirrorLagError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_, _ = fmt.Fprint(w, `{"error":"RevisionNotFound","message":"head is not mirrored yet"}`)
	}))
	defer server.Close()
	client := Tangled{Client: &atclient.APIClient{Host: server.URL, Client: server.Client()}}
	_, err := client.FormatPatch(context.Background(), "did:plc:fork", "base", "head")
	var apiError *atclient.APIError
	if !errors.As(err, &apiError) || apiError.Name != "RevisionNotFound" || apiError.StatusCode != http.StatusNotFound {
		t.Fatalf("err=%v", err)
	}
}

func TestIssueLimitSkipsPullBeforeCounting(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Query().Get("cursor") == "" {
			_, _ = fmt.Fprint(w, `{"items":[{"uri":"pull","value":{"$type":"org.tangled.track.ticket","targetBranch":"main"}}],"cursor":"next"}`)
			return
		}
		_, _ = fmt.Fprint(w, `{"items":[{"uri":"issue","value":{"$type":"org.tangled.track.ticket"}}]}`)
	}))
	defer server.Close()
	client := Tangled{Client: &atclient.APIClient{Host: server.URL, Client: server.Client()}}
	result, err := client.ListIssues(t.Context(), "did:plc:repo", ListOpts{MaxItems: 1})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Items) != 1 || result.Items[0].URI != "issue" || len(result.Warnings) != 1 || result.Warnings[0].URI != "pull" {
		t.Fatalf("unexpected listing: %+v", result)
	}
}

func TestGetMergeBaseEncodesReposAndValidatesResponse(t *testing.T) {
	t.Run("cross-repo merge base", func(t *testing.T) {
		var gotRepos []string
		var gotBase, gotHead string
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/xrpc/org.tangled.temp.git.getMergeBase" {
				t.Errorf("path=%s", r.URL.Path)
			}
			gotRepos = r.URL.Query()["repos"]
			gotBase = r.URL.Query().Get("base")
			gotHead = r.URL.Query().Get("head")
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprint(w, `{"commit":"0123456789abcdef0123456789abcdef01234567"}`)
		}))
		defer server.Close()
		client := Tangled{Client: &atclient.APIClient{Host: server.URL, Client: server.Client()}}
		commit, err := client.GetMergeBase(t.Context(), []string{"did:plc:fork", "did:plc:repo"}, "base-sha", "head-sha")
		if err != nil {
			t.Fatalf("GetMergeBase() error = %v", err)
		}
		if commit != "0123456789abcdef0123456789abcdef01234567" {
			t.Fatalf("commit = %q", commit)
		}
		if len(gotRepos) != 2 || gotRepos[0] != "did:plc:fork" || gotRepos[1] != "did:plc:repo" || gotBase != "base-sha" || gotHead != "head-sha" {
			t.Fatalf("query repos=%v base=%q head=%q", gotRepos, gotBase, gotHead)
		}
	})

	t.Run("empty commit rejected", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprint(w, `{}`)
		}))
		defer server.Close()
		client := Tangled{Client: &atclient.APIClient{Host: server.URL, Client: server.Client()}}
		if _, err := client.GetMergeBase(t.Context(), []string{"did:plc:repo"}, "base", "head"); err == nil {
			t.Fatal("expected error for empty commit")
		}
	})
}

func TestViewerAuthAttachesHeaderOnlyToUnauthedGET(t *testing.T) {
	cases := []struct {
		name           string
		method         string
		existingAuth   string
		token          string
		tokenErr       error
		wantHeader     string
		wantTokenCalls int
	}{
		{name: "get without auth", method: http.MethodGet, token: "viewer-jwt", wantHeader: "viewer-jwt", wantTokenCalls: 1},
		{name: "get with existing auth", method: http.MethodGet, existingAuth: "Bearer svc", token: "viewer-jwt", wantHeader: "", wantTokenCalls: 0},
		{name: "post skipped", method: http.MethodPost, token: "viewer-jwt", wantHeader: "", wantTokenCalls: 0},
		{name: "empty token ignored", method: http.MethodGet, token: "", wantHeader: "", wantTokenCalls: 1},
		{name: "token error ignored", method: http.MethodGet, tokenErr: errors.New("logged out"), wantHeader: "", wantTokenCalls: 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var gotHeader string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotHeader = r.Header.Get("X-Tangled-Viewer")
				w.WriteHeader(http.StatusOK)
			}))
			defer server.Close()

			calls := 0
			auth := ViewerAuth{Token: func(context.Context) (string, error) {
				calls++
				return tc.token, tc.tokenErr
			}}
			req, err := http.NewRequestWithContext(context.Background(), tc.method, server.URL, http.NoBody)
			if err != nil {
				t.Fatal(err)
			}
			if tc.existingAuth != "" {
				req.Header.Set("Authorization", tc.existingAuth)
			}
			resp, err := auth.DoWithAuth(server.Client(), req, syntax.NSID("org.tangled.repo.getRepoByRepoDid"))
			if err != nil {
				t.Fatalf("DoWithAuth() error = %v", err)
			}
			_ = resp.Body.Close()
			if gotHeader != tc.wantHeader {
				t.Fatalf("x-tangled-viewer = %q, want %q", gotHeader, tc.wantHeader)
			}
			if calls != tc.wantTokenCalls {
				t.Fatalf("token calls = %d, want %d", calls, tc.wantTokenCalls)
			}
		})
	}
}

func TestCreateViewerTokenAndPocketCRUD(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer svc-token" {
			t.Errorf("Authorization = %q, want Bearer svc-token", got)
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/xrpc/org.tangled.temp.viewer.createToken":
			if r.Method != http.MethodPost {
				t.Errorf("method = %s, want POST", r.Method)
			}
			_, _ = w.Write([]byte(`{"token":"vt-123","issuedAt":"2026-12-03T19:00:00Z","expiresAt":"2026-12-03T20:00:00Z"}`))
		case "/xrpc/com.bad-example.pocket.getRecord":
			if r.URL.Query().Get("collection") != DeclarationCollection || r.URL.Query().Get("rkey") != "secret" {
				t.Errorf("query = %s", r.URL.RawQuery)
			}
			_, _ = w.Write([]byte(`{"value":{"$type":"org.tangled.repo.declaration","repo":"did:plc:priv"}}`))
		case "/xrpc/com.bad-example.pocket.putRecord":
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
			}
			if body["collection"] != DeclarationCollection || body["rkey"] != "secret" {
				t.Errorf("put body = %+v", body)
			}
			_, _ = w.Write([]byte(`{}`))
		case "/xrpc/com.bad-example.pocket.deleteRecord":
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
			}
			if body["collection"] != DeclarationCollection || body["rkey"] != "secret" {
				t.Errorf("delete body = %+v", body)
			}
			_, _ = w.Write([]byte(`{}`))
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	client := Tangled{Client: &atclient.APIClient{Client: server.Client(), Host: server.URL}}
	vt, err := client.CreateViewerToken(context.Background(), "svc-token")
	if err != nil || vt.Token != "vt-123" || vt.IssuedAt != "2026-12-03T19:00:00Z" || vt.ExpiresAt != "2026-12-03T20:00:00Z" {
		t.Fatalf("CreateViewerToken() = %+v, %v", vt, err)
	}
	rec, err := client.GetPocketRecord(context.Background(), "svc-token", DeclarationCollection, "secret")
	if err != nil {
		t.Fatalf("GetPocketRecord() error = %v", err)
	}
	var decl map[string]any
	if err := json.Unmarshal(rec.Value, &decl); err != nil || decl["repo"] != "did:plc:priv" {
		t.Fatalf("GetPocketRecord() = %s, %v", rec.Value, err)
	}
	if err := client.PutPocketRecord(context.Background(), "svc-token", DeclarationCollection, "secret", map[string]any{"repo": "did:plc:priv"}); err != nil {
		t.Fatalf("PutPocketRecord() error = %v", err)
	}
	if err := client.DeletePocketRecord(context.Background(), "svc-token", DeclarationCollection, "secret"); err != nil {
		t.Fatalf("DeletePocketRecord() error = %v", err)
	}
}

func TestRepoUnmarshalPreservesPrivateVisibility(t *testing.T) {
	raw := `{"uri":"at://did:plc:repository/org.tangled.repo.manifest/self","knot":"knot.priv.example","value":{"$type":"org.tangled.repo.manifest","declaration":{"owner":"did:plc:owner","name":"Secret"},"visibility":"private","createdAt":"2026-12-03T00:00:00Z"}}`
	var repo Repo
	if err := json.Unmarshal([]byte(raw), &repo); err != nil {
		t.Fatalf("Unmarshal() error = %v", err)
	}
	if !repo.IsPrivate() || repo.Manifest.Visibility != "private" {
		t.Fatalf("repo visibility not preserved: manifest=%q isPrivate=%v", repo.Manifest.Visibility, repo.IsPrivate())
	}
}

func TestNewViewerHTTPClientBlocksCrossOriginRedirectWithViewerHeader(t *testing.T) {
	var secondSawToken string
	second := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		secondSawToken = r.Header.Get("X-Tangled-Viewer")
		w.WriteHeader(http.StatusOK)
	}))
	defer second.Close()

	first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, second.URL+"/leak", http.StatusFound)
	}))
	defer first.Close()

	client := NewViewerHTTPClient(first.Client())
	auth := ViewerAuth{Token: func(context.Context) (string, error) { return "secret-viewer-jwt", nil }}
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, first.URL+"/xrpc/org.tangled.repo.getRepoByRepoDid", http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := auth.DoWithAuth(client, req, syntax.NSID("org.tangled.repo.getRepoByRepoDid"))
	if resp != nil {
		_ = resp.Body.Close()
	}
	if err == nil {
		t.Fatalf("expected cross-origin redirect error, got nil")
	}
	if secondSawToken != "" {
		t.Fatalf("second server received leaked viewer token %q", secondSawToken)
	}
}
