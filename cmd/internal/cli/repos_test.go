package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/gorilla/websocket"

	"github.com/alyraffauf/tg/cmd/internal/app"
	"github.com/alyraffauf/tg/cmd/internal/backend"
	"github.com/alyraffauf/tg/cmd/internal/commands"
	"github.com/alyraffauf/tg/cmd/internal/termui"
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
		var envelope backend.APIResult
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
		var envelope backend.APIResult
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
		res := &backend.APIResult{
			NSID:        "org.tangled.temp.git.formatPatch",
			Method:      http.MethodGet,
			Status:      http.StatusOK,
			ContentType: "text/plain",
			Encoding:    "utf-8",
			Body:        string(raw),
			Raw:         raw,
		}

		var interactive bytes.Buffer
		if err := commands.RenderAPIResultWithCaps(&interactive, termui.TerminalCaps{Interactive: true}, termui.TerminalCaps{}, res); err != nil {
			t.Fatalf("interactive render error = %v", err)
		}
		if strings.ContainsAny(interactive.String(), "\x1b\u009b") {
			t.Fatalf("interactive output leaked raw controls: %q", interactive.String())
		}
		if !strings.Contains(interactive.String(), `\x1b[31mred`) {
			t.Fatalf("interactive output = %q", interactive.String())
		}

		var piped bytes.Buffer
		if err := commands.RenderAPIResultWithCaps(&piped, termui.TerminalCaps{Interactive: false}, termui.TerminalCaps{}, res); err != nil {
			t.Fatalf("piped render error = %v", err)
		}
		if !bytes.Equal(piped.Bytes(), raw) {
			t.Fatalf("piped output = %q, want raw %q", piped.Bytes(), raw)
		}

		var md bytes.Buffer
		if err := termui.RenderAPIResultMarkdown(&md, res); err != nil {
			t.Fatalf("markdown render error = %v", err)
		}
		if strings.ContainsAny(md.String(), "\x1b\u009b") {
			t.Fatalf("markdown output leaked raw controls: %q", md.String())
		}
	})

	t.Run("interactive JSON escapes C1 controls while remaining valid JSON", func(t *testing.T) {
		res := &backend.APIResult{
			NSID:        "org.tangled.bobbin.getCoverage",
			Method:      http.MethodGet,
			Status:      http.StatusOK,
			ContentType: "application/json",
			Data:        json.RawMessage("{\"msg\":\"hi\u009b2J\"}"),
		}
		var out bytes.Buffer
		if err := commands.RenderAPIResultWithCaps(&out, termui.TerminalCaps{Interactive: true}, termui.TerminalCaps{}, res); err != nil {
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

func TestArtifactCommandRegistered(t *testing.T) {
	root := NewRoot(&app.Service{})
	for _, path := range [][]string{
		{"artifact", "list"},
		{"artifact", "ls"},
		{"artifact", "upload"},
		{"artifact", "delete"},
		{"artifact", "rm"},
	} {
		if _, _, err := root.Find(path); err != nil {
			t.Fatalf("root.Find(%v) error = %v", path, err)
		}
	}
}

func TestRepoCollaboratorsCommandTreeAndAliases(t *testing.T) {
	root := NewRoot(&app.Service{})

	for _, tc := range []struct {
		path     []string
		wantName string
	}{
		{[]string{"repo", "collaborators"}, "collaborators"},
		{[]string{"repo", "collaborator"}, "collaborators"},
		{[]string{"repo", "collab"}, "collaborators"},
		{[]string{"repo", "collaborators", "list"}, "list"},
		{[]string{"repo", "collaborators", "ls"}, "list"},
		{[]string{"repo", "collaborator", "list"}, "list"},
		{[]string{"repo", "collab", "ls"}, "list"},
		{[]string{"repo", "collaborators", "add"}, "add"},
		{[]string{"repo", "collaborator", "add"}, "add"},
		{[]string{"repo", "collab", "add"}, "add"},
		{[]string{"repo", "collaborators", "remove"}, "remove"},
		{[]string{"repo", "collaborators", "rm"}, "remove"},
		{[]string{"repo", "collaborator", "remove"}, "remove"},
		{[]string{"repo", "collab", "rm"}, "remove"},
	} {
		cmd, _, err := root.Find(tc.path)
		if err != nil {
			t.Fatalf("Find(%v) error = %v", tc.path, err)
		}
		if cmd.Name() != tc.wantName {
			t.Fatalf("Find(%v) command = %q, want %q", tc.path, cmd.Name(), tc.wantName)
		}
	}

	// Verify existing positional repo listing form still routes to parent collaborators command.
	for _, path := range [][]string{
		{"repo", "collaborators", "aly.gg/tg"},
		{"repo", "collaborators", "--", "aly.gg/tg"},
		{"repo", "collaborators", "did:plc:repo123"},
		{"repo", "collaborators", "--", "did:plc:repo123"},
	} {
		cmd, remaining, err := root.Find(path)
		if err != nil {
			t.Fatalf("Find(%v) error = %v", path, err)
		}
		if cmd.Name() != "collaborators" {
			t.Fatalf("Find(%v) command = %q, want collaborators", path, cmd.Name())
		}
		if len(remaining) == 0 {
			t.Fatalf("Find(%v) remaining args empty", path)
		}
	}
}

func TestRepoCollaboratorsIndependentFlagState(t *testing.T) {
	first := NewRoot(&app.Service{})
	second := NewRoot(&app.Service{})

	firstAdd, _, err := first.Find([]string{"repo", "collaborators", "add"})
	if err != nil {
		t.Fatalf("find first add: %v", err)
	}
	secondAdd, _, err := second.Find([]string{"repo", "collaborators", "add"})
	if err != nil {
		t.Fatalf("find second add: %v", err)
	}
	if err := firstAdd.ParseFlags([]string{"--repo", "first/repo"}); err != nil {
		t.Fatalf("parse first repo flag: %v", err)
	}
	if err := secondAdd.ParseFlags(nil); err != nil {
		t.Fatalf("parse second flags: %v", err)
	}
	if got := secondAdd.InheritedFlags().Lookup("repo").Value.String(); got != "" {
		t.Fatalf("second root inherited repo %q", got)
	}
}

func TestRepoCollaboratorsRejectsBothRepoFlagAndPositional(t *testing.T) {
	for _, args := range [][]string{
		{"repo", "collaborators", "-R", "alice.test/demo", "bob.test/other"},
		{"repo", "collaborators", "list", "--repo", "alice.test/demo", "bob.test/other"},
		{"repo", "collaborators", "add", "--repo", "alice.test/demo", "bob.test", "bob.test/other"},
		{"repo", "collaborators", "add", "--repo=", "bob.test", "bob.test/other"},
		{"repo", "collaborators", "remove", "-R", "alice.test/demo", "bob.test", "bob.test/other"},
		{"repo", "collaborators", "remove", "--repo=", "bob.test", "bob.test/other"},
	} {
		var stderr bytes.Buffer
		err := ExecuteWith(args, nil, &bytes.Buffer{}, &stderr)
		if err == nil || !strings.Contains(err.Error(), "not both") {
			t.Fatalf("ExecuteWith(%v) error = %v, want conflict error", args, err)
		}
	}
}

func TestRepoCollaboratorsRejectsExplicitEmptyRepoFlag(t *testing.T) {
	for _, args := range [][]string{
		{"repo", "collaborators", "--repo="},
		{"repo", "collaborators", "list", "--repo="},
		{"repo", "collaborators", "add", "--repo=", "bob.test"},
		{"repo", "collaborators", "remove", "--repo=", "bob.test"},
	} {
		var stderr bytes.Buffer
		err := ExecuteWith(args, nil, &bytes.Buffer{}, &stderr)
		if err == nil || !strings.Contains(err.Error(), `expected handle/repo or repository DID, got ""`) {
			t.Fatalf("ExecuteWith(%v) error = %v, want empty target parse error", args, err)
		}
	}
}

func TestBrowseCommandRespectsWebURLFlag(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("TG_WEB_URL", "")
	originalOpen := commands.OpenBrowseURL
	var opened string
	commands.OpenBrowseURL = func(_ context.Context, rawURL string) error {
		opened = rawURL
		return nil
	}
	t.Cleanup(func() { commands.OpenBrowseURL = originalOpen })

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

func TestRepoSetDefaultEndToEndInGitCheckout(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	repoDir := t.TempDir()
	for _, args := range [][]string{
		{"init", "-q"},
		{"remote", "add", "origin", "git@tangled.org:alice.example/fork"},
		{"remote", "add", "upstream", "https://tangled.org/aly.gg/tg"},
	} {
		cmd := exec.CommandContext(t.Context(), "git", args...) //nolint:gosec // test helper invokes git with fixed arguments
		cmd.Dir = repoDir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	t.Chdir(repoDir)

	var outBuf, errBuf bytes.Buffer
	if err := ExecuteWith([]string{"repo", "set-default", "upstream", "--json"}, nil, &outBuf, &errBuf); err != nil {
		t.Fatalf("set-default upstream error = %v (stderr=%s)", err, errBuf.String())
	}
	var setRes backend.RepoDefaultRemoteResult
	if err := json.Unmarshal(outBuf.Bytes(), &setRes); err != nil {
		t.Fatalf("unmarshal set result: %v\n%s", err, outBuf.String())
	}
	if setRes.Action != app.DefaultRemoteActionSet || setRes.Remote != "upstream" || setRes.Target != "aly.gg/tg" {
		t.Fatalf("setRes = %+v", setRes)
	}

	outBuf.Reset()
	errBuf.Reset()
	if err := ExecuteWith([]string{"repo", "set-default", "--json"}, nil, &outBuf, &errBuf); err != nil {
		t.Fatalf("inspect error = %v (stderr=%s)", err, errBuf.String())
	}
	var inspectRes backend.RepoDefaultRemoteResult
	if err := json.Unmarshal(outBuf.Bytes(), &inspectRes); err != nil {
		t.Fatalf("unmarshal inspect result: %v\n%s", err, outBuf.String())
	}
	if inspectRes.Remote != "upstream" || len(inspectRes.Candidates) != 2 || !inspectRes.Candidates[0].Preferred {
		t.Fatalf("inspectRes = %+v", inspectRes)
	}

	outBuf.Reset()
	errBuf.Reset()
	if err := ExecuteWith([]string{"repo", "set-default", "--unset", "--json"}, nil, &outBuf, &errBuf); err != nil {
		t.Fatalf("unset error = %v (stderr=%s)", err, errBuf.String())
	}
	var unsetRes backend.RepoDefaultRemoteResult
	if err := json.Unmarshal(outBuf.Bytes(), &unsetRes); err != nil {
		t.Fatalf("unmarshal unset result: %v\n%s", err, outBuf.String())
	}
	if unsetRes.Action != app.DefaultRemoteActionUnset || !slices.Equal(unsetRes.Cleared, []string{"upstream"}) {
		t.Fatalf("unsetRes = %+v", unsetRes)
	}
}

func TestRepoSetDefaultStripsCredentialsInAllOutputModes(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	repoDir := t.TempDir()
	for _, args := range [][]string{
		{"init", "-q"},
		{"remote", "add", "origin", "ssh://git:SYNTHETIC_SSH_SECRET@tangled.org/aly.gg/tg"},
		{"remote", "add", "mirror", "http://user:SYNTHETIC_HTTP_SECRET@tangled.org/aly.gg/tg"},
	} {
		cmd := exec.CommandContext(t.Context(), "git", args...) //nolint:gosec // test helper invokes git with fixed arguments
		cmd.Dir = repoDir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	t.Chdir(repoDir)

	commands := [][]string{
		{"repo", "set-default", "--json"},
		{"repo", "set-default", "--markdown"},
		{"repo", "set-default", "origin", "--json"},
		{"repo", "set-default", "origin", "--markdown"},
		{"repo", "set-default", "mirror", "--json"},
		{"repo", "set-default", "mirror", "--markdown"},
	}
	for _, args := range commands {
		var outBuf, errBuf bytes.Buffer
		if err := ExecuteWith(args, nil, &outBuf, &errBuf); err != nil {
			t.Fatalf("ExecuteWith(%v) error = %v (stderr=%s)", args, err, errBuf.String())
		}
		combined := outBuf.String() + "\n" + errBuf.String()
		for _, secret := range []string{"SYNTHETIC_SSH_SECRET", "SYNTHETIC_HTTP_SECRET"} {
			if strings.Contains(combined, secret) {
				t.Fatalf("ExecuteWith(%v) leaked %s:\n%s", args, secret, combined)
			}
		}
	}
}

func TestStreamCommandPrettyJSONAndShorthands(t *testing.T) {
	const frame = `{"did":"did:plc:ewvi7nxzyoun6zhxrhs64oiz","time_us":1760000000000000,"kind":"commit","commit":{"operation":"create","collection":"org.tangled.feed.comment","rkey":"3k2a","cid":"bafyreihdwdcefgh4dqkjv67uzcmw7ojee6xedzdetojuzjevtenxquvyku","record":{"body":{"text":"hi"}}}}`
	upgrader := websocket.Upgrader{}
	var mu sync.Mutex
	var gotCollections []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		gotCollections = append([]string(nil), r.URL.Query()["wantedCollections"]...)
		mu.Unlock()
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		_ = conn.WriteMessage(websocket.TextMessage, []byte(frame))
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				return
			}
		}
	}))
	defer server.Close()
	wsURL := "ws" + strings.TrimPrefix(server.URL, "http")

	// --pretty implies indented JSON even without --json and expands comma-separated + repeated shorthands.
	var stdout, stderr bytes.Buffer
	err := ExecuteWith([]string{
		"--jetstream", wsURL,
		"stream",
		"--collection", "refs,comment",
		"--collection", "artifact",
		"--limit", "1",
		"--pretty",
	}, nil, &stdout, &stderr)
	if err != nil {
		t.Fatalf("ExecuteWith(--pretty) error = %v stderr = %q", err, stderr.String())
	}
	mu.Lock()
	wantCollections := []string{"org.tangled.git.refs", "org.tangled.feed.comment", "org.tangled.repo.artifact"}
	if !slices.Equal(gotCollections, wantCollections) {
		mu.Unlock()
		t.Fatalf("wantedCollections = %v, want %v", gotCollections, wantCollections)
	}
	mu.Unlock()
	if !strings.Contains(stdout.String(), "\n  \"cursor\":") {
		t.Fatalf("expected pretty-printed JSON, got:\n%s", stdout.String())
	}
	var decoded backend.StreamEvent
	if err := json.Unmarshal(stdout.Bytes(), &decoded); err != nil {
		t.Fatalf("pretty output is not valid JSON: %v\n%s", err, stdout.String())
	}
	if decoded.Collection != "org.tangled.feed.comment" || decoded.RKey != "3k2a" {
		t.Fatalf("decoded = %+v", decoded)
	}

	// --json without --pretty stays compact NDJSON (single line).
	stdout.Reset()
	stderr.Reset()
	if err := ExecuteWith([]string{
		"--jetstream", wsURL,
		"--json",
		"stream",
		"--collection", "comment",
		"--limit", "1",
	}, nil, &stdout, &stderr); err != nil {
		t.Fatalf("ExecuteWith(--json) error = %v stderr = %q", err, stderr.String())
	}
	lines := strings.Split(strings.TrimSuffix(stdout.String(), "\n"), "\n")
	if len(lines) != 1 {
		t.Fatalf("compact --json emitted %d lines, want 1:\n%s", len(lines), stdout.String())
	}
}

func TestStreamCommandTimeoutNoReconnectAndValidation(t *testing.T) {
	t.Run("timeout exits with status 8", func(t *testing.T) {
		upgrader := websocket.Upgrader{}
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			conn, err := upgrader.Upgrade(w, r, nil)
			if err != nil {
				return
			}
			defer func() { _ = conn.Close() }()
			for {
				if _, _, err := conn.ReadMessage(); err != nil {
					return
				}
			}
		}))
		defer server.Close()
		wsURL := "ws" + strings.TrimPrefix(server.URL, "http")

		var stdout, stderr bytes.Buffer
		err := ExecuteWith([]string{"--jetstream", wsURL, "stream", "--timeout", "30ms"}, nil, &stdout, &stderr)
		if !errors.Is(err, backend.ErrStreamTimeout) {
			t.Fatalf("error = %v, want ErrStreamTimeout (stderr=%q)", err, stderr.String())
		}
		if code := termui.ExitCode(err); code != 8 {
			t.Fatalf("ExitCode = %d, want 8", code)
		}
		if !strings.Contains(stderr.String(), "stream timed out") {
			t.Fatalf("stderr = %q, want timeout diagnostic", stderr.String())
		}
	})

	t.Run("stalled handshake timeout exits with status 8", func(t *testing.T) {
		release := make(chan struct{})
		server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			select {
			case <-release:
			case <-r.Context().Done():
			}
		}))
		defer func() {
			close(release)
			server.Close()
		}()
		wsURL := "ws" + strings.TrimPrefix(server.URL, "http")

		var stdout, stderr bytes.Buffer
		err := ExecuteWith([]string{"--jetstream", wsURL, "stream", "--timeout", "40ms"}, nil, &stdout, &stderr)
		if !errors.Is(err, backend.ErrStreamTimeout) {
			t.Fatalf("error = %v, want ErrStreamTimeout (stderr=%q)", err, stderr.String())
		}
		if code := termui.ExitCode(err); code != 8 {
			t.Fatalf("ExitCode = %d, want 8", code)
		}
	})

	t.Run("no-reconnect stops after first server close", func(t *testing.T) {
		upgrader := websocket.Upgrader{}
		var attempts atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			attempts.Add(1)
			conn, err := upgrader.Upgrade(w, r, nil)
			if err != nil {
				return
			}
			defer func() { _ = conn.Close() }()
			_ = conn.WriteMessage(websocket.TextMessage, []byte(`{"did":"did:plc:ewvi7nxzyoun6zhxrhs64oiz","time_us":1000,"kind":"identity","identity":{"handle":"alice.test"}}`))
			_ = conn.WriteMessage(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseGoingAway, "bye"))
		}))
		defer server.Close()
		wsURL := "ws" + strings.TrimPrefix(server.URL, "http")

		var stdout, stderr bytes.Buffer
		err := ExecuteWith([]string{"--jetstream", wsURL, "--json", "stream", "--no-reconnect"}, nil, &stdout, &stderr)
		if err == nil {
			t.Fatal("expected disconnect error with --no-reconnect")
		}
		if code := termui.ExitCode(err); code != 1 {
			t.Fatalf("ExitCode = %d, want 1", code)
		}
		if attempts.Load() != 1 {
			t.Fatalf("attempts = %d, want 1", attempts.Load())
		}
		if !strings.Contains(stdout.String(), `"alice.test"`) {
			t.Fatalf("stdout = %q, want streamed event before close", stdout.String())
		}
	})

	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{name: "pretty conflicts with markdown", args: []string{"--markdown", "stream", "--pretty"}, want: "--pretty and --markdown"},
		{name: "zero timeout rejected", args: []string{"stream", "--timeout", "0s"}, want: "--timeout must be greater than zero"},
		{name: "negative timeout rejected", args: []string{"stream", "--timeout", "-1s"}, want: "--timeout must be greater than zero"},
		{name: "unknown collection shorthand rejected", args: []string{"stream", "--collection", "nope"}, want: "invalid collection filter"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			err := ExecuteWith(tc.args, nil, &stdout, &stderr)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want substring %q (stderr=%q)", err, tc.want, stderr.String())
			}
		})
	}
}
