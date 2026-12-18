package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/alyraffauf/tg/cmd/internal/termui"
)

// Exercise the real stdio entry point with an empty PATH.
func TestMain(m *testing.M) {
	if os.Getenv("TGMCP_TEST_SERVER") == "1" {
		main()
		return
	}
	os.Exit(m.Run())
}

func TestStdio(t *testing.T) {
	path, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	config := filepath.Join(home, "config.toml")
	if err = os.WriteFile(config, []byte("protocol = \"https\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, args := range map[string][]string{"standalone": nil, "override": {"--config-set", "protocol=ssh"}} {
		t.Run(name, func(t *testing.T) {
			cmd := (termui.ProgramSpec{Name: path, Args: args}).CommandContext(t.Context())
			cmd.Env = []string{"HOME=" + home, "PATH=" + home, "TGMCP_TEST_SERVER=1", "TGMCP_CONFIG=" + config, "GORACE=atexit_sleep_ms=0"}
			cmd.Dir = home
			client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
			session, err := client.Connect(t.Context(), &mcp.CommandTransport{Command: cmd}, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if closeErr := session.Close(); closeErr != nil {
					t.Error(closeErr)
				}
			}()
			if info := session.InitializeResult().ServerInfo; info.Name != "tgmcp" || info.Version != termui.Version {
				t.Errorf("unexpected server info: %+v", info)
			}
			listed, err := session.ListTools(t.Context(), nil)
			if err != nil {
				t.Fatal(err)
			}
			if len(listed.Tools) != 95 || listed.NextCursor != "" {
				t.Fatalf("listed %d tools, cursor %q", len(listed.Tools), listed.NextCursor)
			}
			for _, tool := range listed.Tools {
				if tool.Description == "" || tool.InputSchema == nil || tool.OutputSchema == nil || tool.Annotations == nil {
					t.Errorf("incomplete tool %s", tool.Name)
				}
				switch tool.Name {
				case "view_repo":
					if !tool.Annotations.ReadOnlyHint || !tool.Annotations.IdempotentHint {
						t.Errorf("unexpected view hints: %+v", tool.Annotations)
					}
				case "delete_repo":
					if tool.Annotations.DestructiveHint == nil || !*tool.Annotations.DestructiveHint || tool.Annotations.ReadOnlyHint {
						t.Errorf("unexpected delete hints: %+v", tool.Annotations)
					}
				}
			}
			result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "get_config", Arguments: map[string]string{"key": "protocol"}})
			if err != nil {
				t.Fatal(err)
			}
			want := "https"
			if name == "override" {
				want = "ssh"
			}
			values, ok := result.StructuredContent.(map[string]any)
			if result.IsError || !ok || values["value"] != want {
				t.Fatalf("get_config: %+v, expected protocol %s", result, want)
			}
			invalid, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "view_issue", Arguments: map[string]string{"rkey": "key"}})
			if err != nil || !invalid.IsError {
				t.Fatalf("invalid arguments: %v, %v", invalid, err)
			}
		})
	}
}
