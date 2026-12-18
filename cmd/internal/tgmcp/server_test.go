package tgmcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/alyraffauf/tg/cmd/internal/backend"
	"github.com/alyraffauf/tg/cmd/internal/termui"
)

func catalog(t *testing.T) map[string]tool {
	t.Helper()
	result := map[string]tool{}
	for _, entry := range tools() {
		name := entry.spec.Name
		if _, ok := result[name]; ok {
			t.Fatalf("duplicate tool %s", name)
		}
		result[name] = entry
	}
	return result
}

// These fixtures were captured from the original Python stdio server.
func TestPythonArguments(t *testing.T) {
	entries := catalog(t)
	covered := map[string]bool{}
	data, err := os.ReadFile("testdata/arguments.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	for line := range bytes.Lines(data) {
		var tc struct {
			Tool    string          `json:"tool"`
			Input   json.RawMessage `json:"input"`
			Invalid bool            `json:"invalid"`
			Error   string          `json:"error"`
		}
		if err := json.Unmarshal(line, &tc); err != nil {
			t.Fatal(err)
		}
		entry, ok := entries[tc.Tool]
		if !ok {
			t.Fatalf("missing %s", tc.Tool)
		}
		_, err := entry.arguments(tc.Input, 30*time.Second)
		if tc.Invalid {
			if err == nil {
				t.Errorf("%s accepted %s", tc.Tool, tc.Input)
			} else if tc.Error != "" && err.Error() != tc.Error {
				t.Errorf("%s %s: got %q, want %q", tc.Tool, tc.Input, err, tc.Error)
			}
			continue
		}
		covered[tc.Tool] = true
		if err != nil {
			t.Errorf("%s %s: %v", tc.Tool, tc.Input, err)
		}
		var args map[string]json.RawMessage
		if err = json.Unmarshal(tc.Input, &args); err != nil {
			t.Fatal(err)
		}
		args["as_account"] = json.RawMessage(`"alice.example"`)
		withAccount, err := json.Marshal(args)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := entry.arguments(withAccount, 30*time.Second); err != nil {
			t.Errorf("%s with as_account: %v", tc.Tool, err)
		}
	}
	for name := range entries {
		if !covered[name] {
			t.Errorf("missing call fixture for %s", name)
		}
	}
}

func TestPythonResults(t *testing.T) {
	entries := catalog(t)
	data, err := os.ReadFile("testdata/results.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	for line := range bytes.Lines(data) {
		var tc struct {
			Tool   string          `json:"tool"`
			Output json.RawMessage `json:"output"`
			Result json.RawMessage `json:"result"`
		}
		if err := json.Unmarshal(line, &tc); err != nil {
			t.Fatal(err)
		}
		t.Run(tc.Tool, func(t *testing.T) {
			entry := entries[tc.Tool]
			typed := reflect.New(entry.resultType).Interface()
			if err := json.Unmarshal(tc.Output, typed); err != nil {
				t.Fatal(err)
			}
			result, err := entry.response(typed, 128<<20)
			if err != nil {
				t.Fatal(err)
			}
			raw, err := json.Marshal(result.StructuredContent)
			if err != nil {
				t.Fatal(err)
			}
			checkJSON(t, raw, tc.Result)
			expected := tc.Result
			if entry.resultType.Kind() == reflect.Slice {
				if result.Meta["fastmcp"] == nil {
					t.Fatal("missing result wrapper metadata")
				}
				var fields map[string]json.RawMessage
				if err := json.Unmarshal(tc.Result, &fields); err != nil {
					t.Fatal(err)
				}
				expected = fields["result"]
				if string(expected) == "null" || string(expected) == "[]" {
					if len(result.Content) != 0 {
						t.Fatalf("unexpected content %v", result.Content)
					}
					return
				}
			}
			if len(result.Content) != 1 {
				t.Fatalf("unexpected content %v", result.Content)
			}
			checkJSON(t, []byte(result.Content[0].(*mcp.TextContent).Text), expected)
		})
	}
}

func checkJSON(t *testing.T, got, want []byte) {
	t.Helper()
	a, err := decodeJSON(got)
	if err != nil {
		t.Fatal(err)
	}
	b, err := decodeJSON(want)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(a, b) {
		t.Errorf("got %s, want %s", got, want)
	}
}

func TestValidation(t *testing.T) {
	entries := catalog(t)
	for _, input := range []string{`""`, `"  "`, `"@"`, `" \u00a0@  "`, `"a b"`, `123`, `true`} {
		if _, err := entries["auth_status"].arguments([]byte(`{"as_account":`+input+`}`), time.Minute); err == nil {
			t.Errorf("accepted as_account %s", input)
		}
	}
	for name, input := range map[string]string{
		"view_repo":           `{"repo":"a/b","unknown":true}`,
		"create_issue":        `{"repo":"a/b","title":"\u00a0"}`,
		"update_pull_request": `{"rkey":"x","repo":"a/b","after":0.0}`,
		"list_issues":         `{"repo":"a/b","labels":[42]}`,
		"trigger_pipeline":    `{"repo":"a/b","revision":"main","working_directory":"/tmp","inputs":[{"key":"key","value":123}]}`,
	} {
		if _, err := entries[name].arguments([]byte(input), time.Minute); err == nil {
			t.Errorf("accepted %s %s", name, input)
		}
	}
	for _, accounts := range []accountList{nil, {}} {
		result, err := entries["list_accounts"].response(&accounts, 1024)
		if err != nil || len(result.Content) != 0 {
			t.Fatalf("empty list: %v, %v", result, err)
		}
	}
	c, err := entries["list_issues"].arguments([]byte(`{"repo":"a/b","limit":9223372036854775807}`), time.Minute)
	if err != nil || c.listOptions().Limit != math.MaxInt64 {
		t.Fatalf("integer precision: %v %v", c, err)
	}
	c, err = entries["watch_pull_request"].arguments([]byte(`{"repo":"a/b","rkey":"x"}`), 5*time.Second)
	if err != nil || c.watchInput(c.repo, "x").Timeout != 3*time.Second {
		t.Fatalf("watch deadline: %v %v", c, err)
	}
}

func TestIntegerStringLimits(t *testing.T) {
	entry := catalog(t)["list_issues"]
	for _, tc := range []struct {
		limit string
		want  int64
	}{
		{"9007199254740993.0", 9007199254740993},
		{"9_223_372_036_854_775_807.00", 9223372036854775807},
		{"1.00000000000000001", 0},
		{"1e2", 0},
	} {
		c, err := entry.arguments([]byte(`{"repo":"a/b","limit":"`+tc.limit+`"}`), time.Minute)
		if tc.want == 0 {
			if err == nil {
				t.Errorf("accepted invalid limit %q", tc.limit)
			}
			continue
		}
		if err != nil {
			t.Errorf("limit %q: %v", tc.limit, err)
		} else if got := c.listOptions().Limit; got != tc.want {
			t.Errorf("limit %q became %d, want %d", tc.limit, got, tc.want)
		}
	}
}

func TestOutputLimitMatchesCLI(t *testing.T) {
	entry := catalog(t)["config_path"]
	result := &backend.ConfigPathResult{Path: "/tmp/config.toml"}
	var cli bytes.Buffer
	if err := termui.RenderJSON(&cli, result); err != nil {
		t.Fatal(err)
	}
	if _, err := entry.response(result, cli.Len()); err != nil {
		t.Fatal(err)
	}
	if _, err := entry.response(result, cli.Len()-1); err == nil {
		t.Fatal("limit ignored the trailing newline")
	}
}

func TestPartialOutputLimit(t *testing.T) {
	cfg := localSettings(t)
	entry := catalog(t)["create_pull_request"]
	receipt := &backend.PRCreateResult{PatchStatus: backend.PatchUnknown, URI: "at://did:example:bob/org.tangled.track.ticket/key"}
	entry.run = func(*call, context.Context) (any, error) { return receipt, errors.New("submit patch failed") }
	var cli bytes.Buffer
	if err := termui.RenderJSON(&cli, receipt); err != nil {
		t.Fatal(err)
	}
	raw := []byte(fmt.Sprintf(`{"repo":"a/b","working_directory":%q,"title":"PR"}`, t.TempDir()))
	cfg.maxBytes = cli.Len()
	if _, err := entry.invoke(t.Context(), cfg, raw); err == nil || !strings.Contains(err.Error(), receipt.URI) {
		t.Fatalf("missing partial output: %v", err)
	}
	cfg.maxBytes--
	if _, err := entry.invoke(t.Context(), cfg, raw); err == nil || !strings.Contains(err.Error(), "exceeded the byte limit") || strings.Contains(err.Error(), receipt.URI) {
		t.Fatalf("expected output limit: %v", err)
	}
}

func TestConfiguration(t *testing.T) {
	t.Setenv("TGMCP_ACCOUNT", "alice")
	t.Setenv("TGMCP_CONFIG", "config.toml")
	t.Setenv("TGMCP_CONFIG_FILES", strings.Join([]string{"", "a", "", "b", ""}, string(os.PathListSeparator)))
	t.Setenv("TGMCP_CONFIG_ITEMS", "\n  \nprotocol=https\r\nrequest-timeout=90s\n")
	t.Setenv("TGMCP_TIMEOUT_SECONDS", "1.25")
	t.Setenv("TGMCP_MAX_OUTPUT_BYTES", "500")
	r, err := fromEnv(termui.FlagSettings{})
	if err != nil {
		t.Fatal(err)
	}
	if r.flags.Account != "alice" || r.flags.ConfigPath != "config.toml" || !slices.Equal(r.flags.ConfigFiles, []string{"a", "b"}) ||
		!slices.Equal(r.flags.ConfigOverrides, []string{"protocol=https", "request-timeout=90s"}) || r.timeout != 1250*time.Millisecond || r.maxBytes != 500 {
		t.Fatalf("got %+v", r)
	}
	for k, v := range map[string]string{"TGMCP_TIMEOUT_SECONDS": "NaN", "TGMCP_MAX_OUTPUT_BYTES": "0"} {
		t.Run(k, func(t *testing.T) {
			t.Setenv(k, v)
			if _, err := fromEnv(termui.FlagSettings{}); err == nil {
				t.Errorf("accepted %s=%q", k, v)
			}
		})
	}
}

func TestToolRequest(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil || r.Method != http.MethodPost || r.URL.Path != "/xrpc/org.example.demo" || strings.TrimSpace(string(body)) != "{\"flag\":true,\"text\":\"a,b\"}" {
			t.Errorf("unexpected request %s %s %s, %v", r.Method, r.URL, body, err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":9007199254740993}`)
	}))
	defer server.Close()
	cfg := localSettings(t)
	cfg.flags.Appview, cfg.flags.AppviewSet = server.URL, true
	entry := catalog(t)["appview_xrpc"]
	raw := json.RawMessage(`{"nsid":"org.example.demo","method":"post","fields":["flag=true","text=a,b"]}`)
	got, err := entry.invoke(t.Context(), cfg, raw)
	if err != nil {
		t.Fatal(err)
	}
	if text := got.Content[0].(*mcp.TextContent).Text; !strings.Contains(text, `"id":9007199254740993`) {
		t.Fatal(text)
	}
	cfg.maxBytes = 1
	if _, err = entry.invoke(t.Context(), cfg, raw); err == nil || !strings.Contains(err.Error(), "may have succeeded") {
		t.Fatalf("output limit: %v", err)
	}
}

func localSettings(t *testing.T) settings {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte("protocol='https'\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return settings{flags: termui.FlagSettings{ConfigPath: path, ConfigSet: true, Account: "test.example", AccountSet: true}, timeout: 5 * time.Second, maxBytes: 1 << 20}
}

func TestCallCancellation(t *testing.T) {
	started := make(chan struct{})
	stopped := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-r.Context().Done()
		close(stopped)
	}))
	defer server.Close()
	cfg := localSettings(t)
	cfg.flags.Appview, cfg.flags.AppviewSet = server.URL, true
	cfg.flags.Anonymous, cfg.flags.AnonymousSet = true, true
	entry := catalog(t)["appview_xrpc"]
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := entry.invoke(ctx, cfg, json.RawMessage(`{"nsid":"org.example.demo"}`))
		done <- err
	}()
	select {
	case <-started:
		cancel()
	case err := <-done:
		t.Fatalf("returned before request: %v", err)
	}
	if err := <-done; err == nil {
		t.Fatal("canceled request succeeded")
	}
	<-stopped
}

func TestBoundedLogs(t *testing.T) {
	event := backend.PipelineLogEvent{Type: "data"}
	line, marshalErr := json.Marshal(event)
	if marshalErr != nil {
		t.Fatal(marshalErr)
	}
	for _, tc := range []struct {
		reason       string
		count, limit int
		failure      error
	}{
		{"complete", 2, 4096, nil},
		{"byte_limit", 2, len(line) + 1, nil},
		{"event_limit", 1, 4096, nil},
		{"error", 2, 4096, errors.New("spindle offline")},
	} {
		t.Run(tc.reason, func(t *testing.T) {
			l := logCollector{remaining: tc.limit, maxEvents: tc.count}
			err := l.collect(event)
			if tc.reason == "byte_limit" && err == nil {
				err = l.collect(event)
			}
			if err == nil {
				err = tc.failure
			}
			batch, err := l.finish(t.Context(), err)
			if err != nil || batch.StopReason != tc.reason || len(batch.Events) != 1 || (batch.Error != nil) != (tc.failure != nil) {
				t.Fatalf("got %+v, %v", batch, err)
			}
		})
	}
	ctx, cancel := context.WithTimeout(t.Context(), 0)
	defer cancel()
	batch, err := new(logCollector).finish(ctx, ctx.Err())
	if err != nil || batch.StopReason != "timeout" {
		t.Fatalf("got %v, %v", batch, err)
	}
}
