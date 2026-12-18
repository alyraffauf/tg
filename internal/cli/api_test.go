package cli

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/alyraffauf/tg/internal/app"
)

func TestAPICommandGetDefaultJSONAndMarkdown(t *testing.T) {
	var gotDids []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/xrpc/org.tangled.repo.getReposByRepoDids" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		gotDids = append([]string(nil), r.URL.Query()["dids"]...)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"repos":[{"name":"tg","url":"https://tangled.org/?a=1&b=2"}]}`))
	}))
	defer server.Close()

	t.Run("default pretty JSON preserves characters and repeats fields", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		err := ExecuteWith([]string{
			"--appview", server.URL,
			"--anonymous",
			"api",
			"org.tangled.repo.getReposByRepoDids",
			"-f", "dids=did:plc:aaa",
			"--field", "dids=did:plc:bbb",
		}, nil, &stdout, &stderr)
		if err != nil {
			t.Fatalf("ExecuteWith() error = %v stderr=%q", err, stderr.String())
		}
		if !slices.Equal(gotDids, []string{"did:plc:aaa", "did:plc:bbb"}) {
			t.Fatalf("dids = %v, want [did:plc:aaa did:plc:bbb]", gotDids)
		}
		want := "{\n  \"repos\": [\n    {\n      \"name\": \"tg\",\n      \"url\": \"https://tangled.org/?a=1&b=2\"\n    }\n  ]\n}\n"
		if stdout.String() != want {
			t.Fatalf("stdout = %q, want %q", stdout.String(), want)
		}
	})

	t.Run("--json returns structured APIResult envelope", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		err := ExecuteWith([]string{
			"--appview", server.URL,
			"--anonymous",
			"--json",
			"api",
			"org.tangled.repo.getReposByRepoDids",
			"-f", "dids=did:plc:aaa",
		}, nil, &stdout, &stderr)
		if err != nil {
			t.Fatalf("ExecuteWith(--json) error = %v stderr=%q", err, stderr.String())
		}
		var envelope app.APIResult
		if err := json.Unmarshal(stdout.Bytes(), &envelope); err != nil {
			t.Fatalf("unmarshal envelope: %v\nstdout=%s", err, stdout.String())
		}
		if envelope.NSID != "org.tangled.repo.getReposByRepoDids" || envelope.Method != http.MethodGet || envelope.Status != http.StatusOK || envelope.ContentType != "application/json" {
			t.Fatalf("envelope = %+v", envelope)
		}
		var data struct {
			Repos []struct {
				Name string `json:"name"`
				URL  string `json:"url"`
			} `json:"repos"`
		}
		if err := json.Unmarshal(envelope.Data, &data); err != nil {
			t.Fatalf("unmarshal envelope.Data: %v\ndata=%s", err, envelope.Data)
		}
		if len(data.Repos) != 1 || data.Repos[0].Name != "tg" || data.Repos[0].URL != "https://tangled.org/?a=1&b=2" {
			t.Fatalf("envelope.Data = %+v", data)
		}
	})

	t.Run("--markdown renders metadata and json code block", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		err := ExecuteWith([]string{
			"--appview", server.URL,
			"--anonymous",
			"--markdown",
			"api",
			"org.tangled.repo.getReposByRepoDids",
			"-f", "dids=did:plc:aaa",
		}, nil, &stdout, &stderr)
		if err != nil {
			t.Fatalf("ExecuteWith(--markdown) error = %v stderr=%q", err, stderr.String())
		}
		out := stdout.String()
		for _, want := range []string{
			"# XRPC Response",
			"- **NSID:** `org.tangled.repo.getReposByRepoDids`",
			"- **Method:** `GET`",
			"- **Status:** 200",
			"```json",
			`"name": "tg"`,
		} {
			if !strings.Contains(out, want) {
				t.Fatalf("markdown output missing %q:\n%s", want, out)
			}
		}
	})
}

func TestAPICommandPostPreservesCommasInFieldValues(t *testing.T) {
	var gotBody map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/xrpc/org.tangled.query.enrichResponse" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read body: %v", err)
			return
		}
		if err := json.Unmarshal(raw, &gotBody); err != nil {
			t.Errorf("unmarshal body %q: %v", raw, err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":{},"output":{"ready":true}}`))
	}))
	defer server.Close()

	var stdout, stderr bytes.Buffer
	err := ExecuteWith([]string{
		"--appview", server.URL,
		"--anonymous",
		"xrpc",
		"-X", "post",
		"org.tangled.query.enrichResponse",
		"-f", "xrpc=org.tangled.bobbin.getCoverage",
		"-f", `enrich=[{"type":"org.tangled.query.enrichResponse#count","source":"org.tangled.feed.star:subject"}]`,
	}, nil, &stdout, &stderr)
	if err != nil {
		t.Fatalf("ExecuteWith() error = %v stderr=%q", err, stderr.String())
	}
	if gotBody["xrpc"] != "org.tangled.bobbin.getCoverage" {
		t.Fatalf("xrpc = %#v", gotBody["xrpc"])
	}
	enrich, ok := gotBody["enrich"].([]any)
	if !ok || len(enrich) != 1 {
		t.Fatalf("enrich = %#v (comma inside JSON value may have been split)", gotBody["enrich"])
	}
	if !strings.Contains(stdout.String(), `"ready": true`) {
		t.Fatalf("stdout = %q", stdout.String())
	}
}

func TestAPICommandNonJSONAndEmptyResponses(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/xrpc/org.tangled.temp.git.formatPatch":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte("diff --git a/a b/a\n"))
		case "/xrpc/org.tangled.temp.empty":
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	t.Run("plain text raw default", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		err := ExecuteWith([]string{
			"--appview", server.URL,
			"--anonymous",
			"api",
			"org.tangled.temp.git.formatPatch",
		}, nil, &stdout, &stderr)
		if err != nil {
			t.Fatalf("ExecuteWith() error = %v", err)
		}
		if stdout.String() != "diff --git a/a b/a\n" {
			t.Fatalf("stdout = %q", stdout.String())
		}
	})

	t.Run("plain text --json", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		err := ExecuteWith([]string{
			"--appview", server.URL,
			"--anonymous",
			"--json",
			"api",
			"org.tangled.temp.git.formatPatch",
		}, nil, &stdout, &stderr)
		if err != nil {
			t.Fatalf("ExecuteWith(--json) error = %v", err)
		}
		var envelope app.APIResult
		if err := json.Unmarshal(stdout.Bytes(), &envelope); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if envelope.Encoding != "utf-8" || envelope.Body != "diff --git a/a b/a\n" || len(envelope.Data) != 0 {
			t.Fatalf("envelope = %+v", envelope)
		}
	})

	t.Run("empty 204 default", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		err := ExecuteWith([]string{
			"--appview", server.URL,
			"--anonymous",
			"api",
			"org.tangled.temp.empty",
		}, nil, &stdout, &stderr)
		if err != nil {
			t.Fatalf("ExecuteWith() error = %v", err)
		}
		if stdout.Len() != 0 {
			t.Fatalf("stdout = %q, want empty", stdout.String())
		}
	})
}

func TestAPICommandValidationAndFlagCompletion(t *testing.T) {
	t.Run("rejects conflicting output flags", func(t *testing.T) {
		var stderr bytes.Buffer
		err := ExecuteWith([]string{"api", "--json", "--markdown", "org.tangled.bobbin.getCoverage"}, nil, &bytes.Buffer{}, &stderr)
		if err == nil || !strings.Contains(err.Error(), "--json and --markdown") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("rejects invalid field and method", func(t *testing.T) {
		if err := ExecuteWith([]string{"api", "org.tangled.bobbin.getCoverage", "-f", "bad"}, nil, &bytes.Buffer{}, &bytes.Buffer{}); err == nil {
			t.Fatal("expected error for invalid field")
		}
		if err := ExecuteWith([]string{"api", "org.tangled.bobbin.getCoverage", "-X", "put"}, nil, &bytes.Buffer{}, &bytes.Buffer{}); err == nil {
			t.Fatal("expected error for invalid method")
		}
	})

	t.Run("method flag completion", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		if err := ExecuteWith([]string{"__complete", "api", "--method", ""}, nil, &stdout, &stderr); err != nil {
			t.Fatalf("completion error = %v stderr=%q", err, stderr.String())
		}
		out := stdout.String()
		if !strings.Contains(out, "get\n") || !strings.Contains(out, "post\n") {
			t.Fatalf("completion output = %q", out)
		}
	})
}

func TestAPICommandTerminalSafetyAndBoundedJSON(t *testing.T) {
	t.Run("non-JSON escapes controls on interactive terminal and preserves raw bytes when piped", func(t *testing.T) {
		raw := []byte("hello \x1b[31mred\x1b[0m\u009b2J\n")
		res := &app.APIResult{
			NSID:        "org.tangled.temp.git.formatPatch",
			Method:      http.MethodGet,
			Status:      http.StatusOK,
			ContentType: "text/plain",
			Encoding:    "utf-8",
			Body:        string(raw),
			Raw:         raw,
		}

		var interactive bytes.Buffer
		if err := renderAPIResultWithCaps(&interactive, terminalCaps{interactive: true}, terminalCaps{}, res); err != nil {
			t.Fatalf("interactive render error = %v", err)
		}
		if strings.ContainsAny(interactive.String(), "\x1b\u009b") {
			t.Fatalf("interactive output leaked raw controls: %q", interactive.String())
		}
		if !strings.Contains(interactive.String(), `\x1b[31mred`) {
			t.Fatalf("interactive output = %q", interactive.String())
		}

		var piped bytes.Buffer
		if err := renderAPIResultWithCaps(&piped, terminalCaps{interactive: false}, terminalCaps{}, res); err != nil {
			t.Fatalf("piped render error = %v", err)
		}
		if !bytes.Equal(piped.Bytes(), raw) {
			t.Fatalf("piped output = %q, want raw %q", piped.Bytes(), raw)
		}

		var md bytes.Buffer
		if err := renderAPIResultMarkdown(&md, res); err != nil {
			t.Fatalf("markdown render error = %v", err)
		}
		if strings.ContainsAny(md.String(), "\x1b\u009b") {
			t.Fatalf("markdown output leaked raw controls: %q", md.String())
		}
	})

	t.Run("interactive JSON escapes C1 controls while remaining valid JSON", func(t *testing.T) {
		res := &app.APIResult{
			NSID:        "org.tangled.bobbin.getCoverage",
			Method:      http.MethodGet,
			Status:      http.StatusOK,
			ContentType: "application/json",
			Data:        json.RawMessage("{\"msg\":\"hi\u009b2J\"}"),
		}
		var out bytes.Buffer
		if err := renderAPIResultWithCaps(&out, terminalCaps{interactive: true}, terminalCaps{}, res); err != nil {
			t.Fatalf("render error = %v", err)
		}
		if strings.Contains(out.String(), "\u009b") {
			t.Fatalf("interactive JSON leaked C1 control: %q", out.String())
		}
		var decoded map[string]string
		if err := json.Unmarshal(out.Bytes(), &decoded); err != nil {
			t.Fatalf("interactive JSON is not valid JSON: %v\nout=%q", err, out.String())
		}
		if decoded["msg"] != "hi\u009b2J" {
			t.Fatalf("decoded = %+v", decoded)
		}
	})

	t.Run("deeply nested JSON falls back to compact in default, --json, and --markdown", func(t *testing.T) {
		nested := strings.Repeat("[", 500) + "1" + strings.Repeat("]", 500)
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(nested))
		}))
		defer server.Close()

		for _, tc := range []struct {
			name string
			flag string
		}{
			{name: "default"},
			{name: "json", flag: "--json"},
			{name: "markdown", flag: "--markdown"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				args := []string{"--appview", server.URL, "--anonymous"}
				if tc.flag != "" {
					args = append(args, tc.flag)
				}
				args = append(args, "api", "org.tangled.bobbin.getCoverage")
				var stdout, stderr bytes.Buffer
				if err := ExecuteWith(args, nil, &stdout, &stderr); err != nil {
					t.Fatalf("ExecuteWith(%s) error = %v stderr=%q", tc.name, err, stderr.String())
				}
				if stdout.Len() > 4096 {
					t.Fatalf("%s output expanded to %d bytes (expected bounded compact fallback)", tc.name, stdout.Len())
				}
				if tc.flag != "--markdown" && !json.Valid(stdout.Bytes()) {
					t.Fatalf("%s output is not valid JSON: %q", tc.name, stdout.String())
				}
			})
		}
	})
}
