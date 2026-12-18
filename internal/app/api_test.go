package app

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/alyraffauf/tg/tangled"
)

func TestCallAPIGetRepeatableFields(t *testing.T) {
	var gotReq tangled.XRPCRequest
	service := &Service{
		appview: testAppview{
			xrpcHook: func(req tangled.XRPCRequest) (*tangled.XRPCResponse, error) {
				gotReq = req
				return &tangled.XRPCResponse{
					Status:      http.StatusOK,
					ContentType: "application/json",
					Body:        []byte(`{"repos":[{"name":"tg"}]}`),
				}, nil
			},
		},
	}

	result, err := service.CallAPI(context.Background(), APIOptions{
		NSID:   "org.tangled.repo.getReposByRepoDids",
		Method: "GET",
		Fields: []string{
			"dids=did:plc:one",
			"dids=did:plc:two",
			"filter=a=b",
			"empty=",
		},
	})
	if err != nil {
		t.Fatalf("CallAPI() error = %v", err)
	}
	if gotReq.NSID != "org.tangled.repo.getReposByRepoDids" || gotReq.Method != http.MethodGet {
		t.Fatalf("req = %+v", gotReq)
	}
	wantQuery := []tangled.XRPCField{
		{Key: "dids", Value: "did:plc:one"},
		{Key: "dids", Value: "did:plc:two"},
		{Key: "filter", Value: "a=b"},
		{Key: "empty", Value: ""},
	}
	if !slices.Equal(gotReq.Query, wantQuery) {
		t.Fatalf("query = %+v, want %+v", gotReq.Query, wantQuery)
	}
	if result.NSID != "org.tangled.repo.getReposByRepoDids" || result.Method != http.MethodGet || result.Status != http.StatusOK {
		t.Fatalf("result = %+v", result)
	}
	if string(result.Data) != `{"repos":[{"name":"tg"}]}` {
		t.Fatalf("Data = %s", result.Data)
	}
	if result.Body != "" || result.Encoding != "" {
		t.Fatalf("unexpected non-JSON fields: encoding=%q body=%q", result.Encoding, result.Body)
	}
}

func TestCallAPIPostJSONValueCoercionAndDuplicates(t *testing.T) {
	var gotBody []byte
	service := &Service{
		appview: testAppview{
			xrpcHook: func(req tangled.XRPCRequest) (*tangled.XRPCResponse, error) {
				if req.Method != http.MethodPost {
					t.Errorf("method = %q, want POST", req.Method)
				}
				gotBody = req.Body
				return &tangled.XRPCResponse{
					Status:      http.StatusOK,
					ContentType: "application/json",
					Body:        []byte(`{"data":{},"output":{"ready":true}}`),
				}, nil
			},
		},
	}

	result, err := service.CallAPI(context.Background(), APIOptions{
		NSID:   "org.tangled.query.enrichResponse",
		Method: "post",
		Fields: []string{
			"xrpc=org.tangled.bobbin.getCoverage",
			`enrich=[{"type":"org.tangled.query.enrichResponse#count","source":"org.tangled.feed.star:subject"}]`,
			"limit=10",
			"bigInt=9007199254740993",
			"active=true",
			"nullable=null",
			`quoted="42"`,
			"blank=",
			"spaces=   ",
			"dup=first",
			"dup=second",
		},
	})
	if err != nil {
		t.Fatalf("CallAPI() error = %v", err)
	}
	if result.Method != http.MethodPost || result.Status != http.StatusOK {
		t.Fatalf("result = %+v", result)
	}

	// Verify exact JSON encoding, including 64-bit integer precision.
	dec := json.NewDecoder(strings.NewReader(string(gotBody)))
	dec.UseNumber()
	var parsed map[string]any
	if err := dec.Decode(&parsed); err != nil {
		t.Fatalf("decode POST body %q: %v", gotBody, err)
	}
	if parsed["xrpc"] != "org.tangled.bobbin.getCoverage" {
		t.Fatalf("xrpc = %#v", parsed["xrpc"])
	}
	if parsed["limit"] != json.Number("10") {
		t.Fatalf("limit = %#v", parsed["limit"])
	}
	if parsed["bigInt"] != json.Number("9007199254740993") {
		t.Fatalf("bigInt = %#v", parsed["bigInt"])
	}
	if active, ok := parsed["active"].(bool); !ok || !active {
		t.Fatalf("active = %#v", parsed["active"])
	}
	if val, exists := parsed["nullable"]; !exists || val != nil {
		t.Fatalf("nullable = %#v (exists=%v)", val, exists)
	}
	if parsed["quoted"] != "42" {
		t.Fatalf("quoted = %#v", parsed["quoted"])
	}
	if parsed["blank"] != "" {
		t.Fatalf("blank = %#v", parsed["blank"])
	}
	if parsed["spaces"] != "   " {
		t.Fatalf("spaces = %#v", parsed["spaces"])
	}
	if parsed["dup"] != "second" {
		t.Fatalf("dup = %#v, want last-wins 'second'", parsed["dup"])
	}
	enrichList, ok := parsed["enrich"].([]any)
	if !ok || len(enrichList) != 1 {
		t.Fatalf("enrich = %#v", parsed["enrich"])
	}
}

func TestCallAPIPostEmptyBodySendsEmptyObject(t *testing.T) {
	var gotBody []byte
	service := &Service{
		appview: testAppview{
			xrpcHook: func(req tangled.XRPCRequest) (*tangled.XRPCResponse, error) {
				gotBody = req.Body
				return &tangled.XRPCResponse{Status: http.StatusNoContent}, nil
			},
		},
	}

	result, err := service.CallAPI(context.Background(), APIOptions{
		NSID:   "org.tangled.query.enrichResponse",
		Method: "post",
	})
	if err != nil {
		t.Fatalf("CallAPI() error = %v", err)
	}
	if string(gotBody) != "{}" {
		t.Fatalf("body = %q, want {}", gotBody)
	}
	if result.Status != http.StatusNoContent || len(result.Data) != 0 || result.Body != "" || result.Encoding != "" {
		t.Fatalf("result = %+v", result)
	}
}

func TestCallAPIResponseVariants(t *testing.T) {
	cases := []struct {
		name         string
		contentType  string
		body         []byte
		wantData     string
		wantEncoding string
		wantBody     string
	}{
		{
			name:        "json with plus-json media type",
			contentType: "application/did+json; charset=utf-8",
			body:        []byte(`  {"id":"did:web:api.tangled.org"}  `),
			wantData:    `{"id":"did:web:api.tangled.org"}`,
		},
		{
			name:        "json without content-type header",
			contentType: "",
			body:        []byte(`[1,2,3]`),
			wantData:    `[1,2,3]`,
		},
		{
			name:         "plain text not treated as json",
			contentType:  "text/plain",
			body:         []byte(`{"literal":"text"}`),
			wantEncoding: "utf-8",
			wantBody:     `{"literal":"text"}`,
		},
		{
			name:         "binary response base64 encoded",
			contentType:  "application/octet-stream",
			body:         []byte{0x00, 0x01, 0xff, 'a'},
			wantEncoding: "base64",
			wantBody:     base64.StdEncoding.EncodeToString([]byte{0x00, 0x01, 0xff, 'a'}),
		},
		{
			name:         "malformed json falls back to utf-8 body",
			contentType:  "application/json",
			body:         []byte("not-json"),
			wantEncoding: "utf-8",
			wantBody:     "not-json",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			service := &Service{
				appview: testAppview{
					xrpcHook: func(tangled.XRPCRequest) (*tangled.XRPCResponse, error) {
						return &tangled.XRPCResponse{
							Status:      http.StatusOK,
							ContentType: tc.contentType,
							Body:        tc.body,
						}, nil
					},
				},
			}
			result, err := service.CallAPI(context.Background(), APIOptions{NSID: "org.tangled.bobbin.getCoverage"})
			if err != nil {
				t.Fatalf("CallAPI() error = %v", err)
			}
			if string(result.Data) != tc.wantData {
				t.Fatalf("Data = %q, want %q", result.Data, tc.wantData)
			}
			if result.Encoding != tc.wantEncoding || result.Body != tc.wantBody {
				t.Fatalf("encoding=%q body=%q, want %q %q", result.Encoding, result.Body, tc.wantEncoding, tc.wantBody)
			}
		})
	}
}

func TestCallAPIValidationErrors(t *testing.T) {
	service := &Service{appview: testAppview{}}
	cases := []struct {
		name string
		opts APIOptions
	}{
		{name: "empty nsid", opts: APIOptions{NSID: ""}},
		{name: "path traversal nsid", opts: APIOptions{NSID: "../_ready"}},
		{name: "query injection nsid", opts: APIOptions{NSID: "org.tangled.bobbin.getCoverage?x=1"}},
		{name: "too few segments", opts: APIOptions{NSID: "org.tangled"}},
		{name: "unsupported method", opts: APIOptions{NSID: "org.tangled.bobbin.getCoverage", Method: "delete"}},
		{name: "field missing equals", opts: APIOptions{NSID: "org.tangled.bobbin.getCoverage", Fields: []string{"nope"}}},
		{name: "field empty key", opts: APIOptions{NSID: "org.tangled.bobbin.getCoverage", Fields: []string{"=val"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := service.CallAPI(context.Background(), tc.opts); err == nil {
				t.Fatalf("CallAPI(%+v) succeeded, want error", tc.opts)
			}
		})
	}
}

func TestCallAPIEndToEndWithProductionService(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/xrpc/org.tangled.bobbin.getCoverage":
			_, _ = w.Write([]byte(`{"ready":true}`))
		case r.Method == http.MethodPost && r.URL.Path == "/xrpc/org.tangled.query.enrichResponse":
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			_, _ = w.Write([]byte(`{"data":{},"output":{"ready":true}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	service := NewWithOptions(server.URL, Options{})
	if err := service.SetReadAuth("none"); err != nil {
		t.Fatal(err)
	}

	got, err := service.CallAPI(context.Background(), APIOptions{
		NSID: "org.tangled.bobbin.getCoverage",
	})
	if err != nil {
		t.Fatalf("GET CallAPI() error = %v", err)
	}
	if string(got.Data) != `{"ready":true}` {
		t.Fatalf("GET Data = %s", got.Data)
	}

	posted, err := service.CallAPI(context.Background(), APIOptions{
		NSID:   "org.tangled.query.enrichResponse",
		Method: "post",
		Fields: []string{"xrpc=org.tangled.bobbin.getCoverage", "enrich=[]"},
	})
	if err != nil {
		t.Fatalf("POST CallAPI() error = %v", err)
	}
	if string(posted.Data) != `{"data":{},"output":{"ready":true}}` {
		t.Fatalf("POST Data = %s", posted.Data)
	}
}
