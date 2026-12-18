package tgmcp

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/bluesky-social/indigo/atproto/atclient"
	"github.com/bluesky-social/indigo/atproto/identity"
	"github.com/bluesky-social/indigo/atproto/syntax"
	"github.com/zalando/go-keyring"

	"github.com/alyraffauf/tg/atproto"
	"github.com/alyraffauf/tg/cmd/internal/backend"
	"github.com/alyraffauf/tg/cmd/internal/termui"
)

func testCheckout(t *testing.T, handle string) string {
	t.Helper()
	dir := t.TempDir()
	for _, p := range []string{"objects", "refs"} {
		if err := os.MkdirAll(filepath.Join(dir, ".git", p), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	config := "[tangled]\nuser = " + handle + "\n[remote \"origin\"]\nurl = https://tangled.org/" + handle + "/demo\ntangled-resolved = base\n"
	for name, data := range map[string]string{".git/config": config, ".git/HEAD": "ref: refs/heads/main\n", "settings.toml": "account = 'default.example'\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func setupAccounts(t *testing.T) (*atproto.KeyringStore, map[string]string) {
	t.Helper()
	keyring.MockInit()
	t.Setenv("HOME", t.TempDir())
	t.Cleanup(keyring.MockInit)
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	for _, key := range []string{"TG_ACCOUNT", "TG_ACT_AS", "TG_CONFIG_FILES", "TG_CONFIG_ITEMS", "TGMCP_ACCOUNT", "TGMCP_CONFIG_FILES", "TGMCP_CONFIG_ITEMS"} {
		t.Setenv(key, "")
	}
	store := atproto.NewKeyringStore()
	accounts := map[string]string{"alice.example": "did:example:alice", "bob.example": "did:example:bob"}
	for handle, did := range accounts {
		if err := store.SavePasswordSession(t.Context(), atclient.PasswordSessionData{AccountDID: syntax.DID(did), Host: "https://pds.example"}); err != nil {
			t.Fatal(err)
		}
		if err := store.SetAccountHandle(did, handle); err != nil {
			t.Fatal(err)
		}
	}
	return store, accounts
}

func TestPerCallAccount(t *testing.T) {
	store, accounts := setupAccounts(t)
	t.Chdir(testCheckout(t, "bob.example"))
	t.Setenv("TGMCP_ACCOUNT", "bob.example")
	t.Setenv("TGMCP_CONFIG", "settings.toml")
	if _, err := store.SelectAccount("alice.example"); err != nil {
		t.Fatal(err)
	}
	entries := catalog(t)
	for _, tc := range []struct {
		name     string
		flags    termui.FlagSettings
		selector string
		want     string
	}{
		{"server environment", termui.FlagSettings{}, "@alice.example", "alice.example"},
		{"server flag", termui.FlagSettings{AccountSet: true, Account: "alice.example"}, accounts["bob.example"], "bob.example"},
		{"delegation", termui.FlagSettings{ActAsSet: true, ActAs: "bob.example"}, "alice.example", "alice.example"},
		{"default after override", termui.FlagSettings{}, "", "bob.example"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := fromEnv(tc.flags)
			if err != nil {
				t.Fatal(err)
			}
			args := map[string]string{"account": "carol.example"}
			if tc.selector != "" {
				args["as_account"] = tc.selector
			}
			raw, err := json.Marshal(args)
			if err != nil {
				t.Fatal(err)
			}
			c, err := entries["list_repos"].arguments(raw, cfg.timeout)
			if err != nil {
				t.Fatal(err)
			}
			if err = c.configure(t.Context(), cfg.flags); err != nil {
				t.Fatal(err)
			}
			if got, actorErr := c.service.CurrentDID(t.Context()); actorErr != nil || got != accounts[tc.want] {
				t.Errorf("actor %q, want %q, %v", got, tc.want, actorErr)
			}
			if got, targetErr := c.service.AccountOrSelf(t.Context(), c.str("account")); targetErr != nil || got != "carol.example" {
				t.Errorf("target %q, %v", got, targetErr)
			}
		})
	}
	if _, active, err := store.Accounts(); err != nil || active != accounts["alice.example"] {
		t.Fatalf("saved account changed to %q, %v", active, err)
	}
}

func TestAccountDiscoveryAndStatus(t *testing.T) {
	store, accounts := setupAccounts(t)
	t.Chdir(testCheckout(t, "bob.example"))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/xrpc/com.atproto.server.getSession" || r.Header.Get("Authorization") != "Bearer bob.example" {
			t.Error("unexpected session probe")
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	for handle, did := range accounts {
		session := atclient.PasswordSessionData{AccountDID: syntax.DID(did), Host: server.URL, AccessToken: handle}
		if err := store.SavePasswordSession(t.Context(), session); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.SelectAccount("alice.example"); err != nil {
		t.Fatal(err)
	}
	cfg := localSettings(t)
	cfg.flags.Account = "alice.example"
	entries := catalog(t)
	status, err := entries["auth_status"].invoke(t.Context(), cfg, json.RawMessage(`{"as_account":"bob.example"}`))
	if err != nil {
		t.Fatal(err)
	}
	if got := status.StructuredContent.(map[string]any); got["did"] != accounts["bob.example"] || got["status"] != "active" {
		t.Fatalf("unexpected status %v", got)
	}
	missing, err := entries["auth_status"].invoke(t.Context(), cfg, json.RawMessage(`{"as_account":"unknown.example"}`))
	if err != nil || missing.StructuredContent.(map[string]any)["authenticated"].(bool) {
		t.Fatalf("unknown account fell back to a saved login: %v, %v", missing, err)
	}
	list, err := entries["list_accounts"].invoke(t.Context(), cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	items := list.StructuredContent.(map[string]any)["result"].([]any)
	if len(items) != len(accounts) {
		t.Fatalf("got %d accounts", len(items))
	}
	for _, item := range items {
		row := item.(map[string]any)
		handle := row["handle"].(string)
		if row["did"] != accounts[handle] || row["active"] != (handle == "alice.example") || row["pinned"] != (handle == "bob.example") {
			t.Errorf("unexpected account %v", row)
		}
	}
}

func TestAccountSelectionBetweenCalls(t *testing.T) {
	store, accounts := setupAccounts(t)
	t.Chdir(t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("TG_CONFIG", "")
	t.Setenv("TGMCP_CONFIG", "")
	settingsFor := func(flags termui.FlagSettings) termui.FlagSettings {
		t.Helper()
		cfg, err := fromEnv(flags)
		if err != nil {
			t.Fatal(err)
		}
		return cfg.flags
	}
	start := func(flags termui.FlagSettings, dir string) *call {
		t.Helper()
		c := &call{values: map[string]any{"working_directory": dir}}
		if err := c.configure(t.Context(), flags); err != nil {
			t.Fatal(err)
		}
		return c
	}
	check := func(c *call, handle string) {
		t.Helper()
		if actor, err := c.service.CurrentDID(t.Context()); err != nil || actor != accounts[handle] {
			t.Fatalf("expected %s, got %q, %v", handle, actor, err)
		}
	}
	flags := settingsFor(termui.FlagSettings{})
	if _, err := store.SelectAccount("alice.example"); err != nil {
		t.Fatal(err)
	}
	current := start(flags, "")
	check(current, "alice.example")
	if _, err := store.SelectAccount("bob.example"); err != nil {
		t.Fatal(err)
	}
	check(current, "alice.example")
	check(start(flags, ""), "bob.example")

	dir := testCheckout(t, "bob.example")
	t.Setenv("TGMCP_ACCOUNT", "alice.example")
	check(start(settingsFor(termui.FlagSettings{}), dir), "alice.example")
	check(start(settingsFor(termui.FlagSettings{AccountSet: true, Account: "bob.example"}), dir), "bob.example")
}

func TestListAccountsReturnsSavedSelectorsAfterRename(t *testing.T) {
	_, accounts := setupAccounts(t)
	t.Chdir(t.TempDir())
	cfg := localSettings(t)
	var list call
	if err := list.configure(t.Context(), cfg.flags); err != nil {
		t.Fatal(err)
	}
	// Alice's new public handle is still saved locally for Bob.
	directory := identity.NewMockDirectory()
	directory.Insert(identity.Identity{DID: syntax.DID(accounts["alice.example"]), Handle: "bob.example"})
	list.service.Resolver = &atproto.Resolver{Directory: directory}
	display, err := list.service.AuthAccounts(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range display {
		if row.DID == accounts["alice.example"] && row.Handle != "bob.example" {
			t.Fatalf("CLI did not resolve the current handle: %+v", row)
		}
	}
	saved, err := list.listAccounts(t.Context())
	if err != nil || len(*saved) != len(accounts) {
		t.Fatalf("list_accounts = %v, %v", saved, err)
	}
	for _, row := range *saved {
		next := call{values: map[string]any{"as_account": row.Handle}}
		if err := next.configure(t.Context(), cfg.flags); err != nil {
			t.Fatal(err)
		}
		if did, err := next.service.CurrentDID(t.Context()); err != nil || did != row.DID {
			t.Errorf("as_account %q selected %q, want %q: %v", row.Handle, did, row.DID, err)
		}
	}
}

func TestCheckoutAccountIsolation(t *testing.T) {
	_, accounts := setupAccounts(t)
	t.Setenv("TGMCP_CONFIG", "settings.toml")
	entry := catalog(t)["inspect_repo_default_remote"]
	cfg, err := fromEnv(termui.FlagSettings{})
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for handle, did := range accounts {
		dir := testCheckout(t, handle)
		raw, err := json.Marshal(map[string]string{"working_directory": dir})
		if err != nil {
			t.Fatal(err)
		}
		c, err := entry.arguments(raw, cfg.timeout)
		if err != nil {
			t.Fatal(err)
		}
		wg.Go(func() {
			if configureErr := c.configure(t.Context(), cfg.flags); configureErr != nil {
				t.Error(configureErr)
				return
			}
			if actor, actorErr := c.service.CurrentDID(t.Context()); actorErr != nil || actor != did {
				t.Errorf("actor %q, %v", actor, actorErr)
			}
			if !c.service.Auth.IsPinnedAccount() {
				t.Error("expected checkout pin")
			}
			result, remoteErr := c.inspectRepoDefaultRemote(t.Context())
			if remoteErr != nil || result.Target != handle+"/demo" {
				t.Errorf("remote %+v, %v", result, remoteErr)
			}
			setting, configErr := c.config.Get("account")
			if configErr != nil || setting.Source != backend.ConfigSourceGit || setting.Value != handle {
				t.Errorf("account %+v, %v", setting, configErr)
			}
		})
	}
	wg.Wait()
}

func TestListReposByAccountDID(t *testing.T) {
	setupAccounts(t)
	t.Chdir(t.TempDir())
	appview := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/xrpc/org.tangled.feed.countStars" {
			switch r.URL.Query().Get("subject") {
			case "did:example:repo":
				_, _ = w.Write([]byte(`{"count":405,"distinctAuthors":401}`))
			case "did:example:other":
				http.Error(w, "unavailable", http.StatusServiceUnavailable)
			default:
				t.Errorf("unexpected star query %s", r.URL)
			}
			return
		}
		if r.URL.Path != "/xrpc/org.tangled.repo.listRepos" || r.URL.Query().Get("subject") != "did:example:bob" {
			t.Errorf("unexpected repo query %s", r.URL)
		}
		_, _ = w.Write([]byte(`{"items":[{
			"uri":"at://did:example:repo/org.tangled.repo.manifest/self",
			"value":{"$type":"org.tangled.repo.manifest","declaration":{"owner":"did:example:bob","name":"demo"}}
		},{
			"uri":"at://did:example:other/org.tangled.repo.manifest/self",
			"value":{"$type":"org.tangled.repo.manifest","declaration":{"owner":"did:example:bob","name":"other"}}
		}]}`))
	}))
	defer appview.Close()
	cfg := localSettings(t)
	cfg.flags.Appview, cfg.flags.AppviewSet = appview.URL, true
	cfg.flags.Anonymous, cfg.flags.AnonymousSet = true, true
	entry := catalog(t)["list_repos"]
	for _, args := range []string{
		`{"as_account":"alice.example","account":"did:example:bob"}`,
		`{"as_account":"did:example:bob"}`,
	} {
		result, err := entry.invoke(t.Context(), cfg, json.RawMessage(args))
		if err != nil {
			t.Fatal(err)
		}
		output := result.StructuredContent.(map[string]any)
		items := output["items"].([]any)
		if len(items) != 2 || items[0].(map[string]any)["author"] != "did:example:bob" || items[0].(map[string]any)["stars"] != int64(401) {
			t.Fatalf("unexpected repositories %v", items)
		}
		var warned bool
		for _, value := range output["warnings"].([]any) {
			warning := value.(map[string]any)
			if warning["uri"] == items[1].(map[string]any)["uri"] && strings.Contains(warning["error"].(string), "count stars") {
				warned = true
			}
		}
		if !warned {
			t.Fatalf("missing star count warning for second repository: %v", output["warnings"])
		}
	}
}
