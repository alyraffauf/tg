package tgmcp

import (
	"context"
	"strings"

	"github.com/alyraffauf/tg/cmd/internal/backend"
)

func accountTools() []tool {
	return []tool{
		define("list_strings", readOnly, "string list", (*call).listStrings,
			`List an account's strings. Uses the tg account when omitted.`,
			param{"account", optional(account)},
		),
		define("view_string", readOnly, "string view", (*call).viewString,
			`Read a string. Uses the tg account when omitted.`,
			param{"rkey", recordKey},
			param{"account", optional(account)},
		),
		define("list_ssh_keys", readOnly, "ssh-key list", (*call).listSSHKeys,
			`List public SSH keys. Uses the tg account when omitted.`,
			param{"account", optional(account)},
		),
		define("auth_status", readOnly, "auth status", (*call).authStatus,
			`Check whether the tg account is logged in. Ask the user to run tg auth login <handle> if needed.`,
		),
		define("list_accounts", readOnly, "auth list", (*call).listAccounts,
			`List locally saved handles and DIDs for as_account. Use the DID if a handle has changed or appears more than once. Active marks the CLI default. Use auth_status to check the effective identity.`,
		),
		define("auth_dir", readOnly, "auth dir", (*call).authDir,
			`Inspect the directory where tg stores file-backed (--insecure) credentials.`,
		),
		define("list_config", readOnly, "config list", (*call).listConfig,
			`List effective tg configuration settings and their origins.`,
			param{"key", optional(nonempty)},
			param{"include_defaults", boolean},
		),
		define("get_config", readOnly, "config get", (*call).getConfig,
			`Get the effective value and origin of one tg configuration setting.`,
			param{"key", nonempty},
		),
		define("config_path", readOnly, "config path", (*call).configPath,
			`Inspect the resolved path to tg's configuration file.`,
		),
		define("actor_profile", readOnly, "actor profile", (*call).actorProfile,
			`View a Tangled user or organization profile. Omit actor for the active logged-in account.`,
			param{"actor", optional(nonempty)},
		),
		define("actor_activity", readOnly, "actor activity", (*call).actorActivity,
			`View an actor's monthly contribution activity graph (commits, issues, PRs, repos).`,
			param{"actor", optional(nonempty)},
			param{"months", withDefault(positiveInt(12), 6)},
		),
		define("search_actors", readOnly, "actor search", (*call).searchActors,
			`Search Tangled handles by prefix using Bobbin's typeahead endpoint.`,
			param{"prefix", property{"type": "string", "maxLength": 254, "minLength": 1}},
			param{"limit", withDefault(positiveInt(100), 10)},
		),
		define("latest_commit", readOnly, "actor latest-commit", (*call).latestCommit,
			`Get the latest ATProto commit CID, rev, and timestamp for an account or repository.`,
			param{"target", optional(nonempty)},
		),
		define("knot_info", readOnly, "knot info", (*call).knotInfo,
			`Describe a Knot server (DID, version, capabilities) and probe its health.`,
			param{"knot", nonempty},
		),
		define("knot_members", readOnly, "knot members", (*call).knotMembers,
			`List one page of org.tangled.knot.member entries from a Knot server's did:web repository.`,
			param{"knot", nonempty},
			param{"limit", withDefault(positiveInt(100), 50)},
			param{"cursor", optional(nonempty)},
		),
		define("inspect_identity", readOnly, "identity", (*call).inspectIdentity,
			`Resolve a DID or handle and classify it as account, repo, knot, or spindle.`,
			param{"identifier", nonempty},
		),
		define("get_record", readOnly, "record get", (*call).getRecord,
			`Fetch an ATProto record by AT-URI, routing repo DIDs to their Knot and accounts to their PDS.`,
			param{"uri", property{"type": "string", "minLength": 1, "pattern": `^at://`}},
		),
		define("list_records", readOnly, "record list", (*call).listRecords,
			`List one page of ATProto records for a DID/handle and collection from its Knot or PDS.`,
			param{"did", nonempty},
			param{"collection", nonempty},
			param{"limit", withDefault(positiveInt(100), 50)},
			param{"cursor", optional(nonempty)},
		),
		define("record_history", readOnly, "record history", (*call).recordHistory,
			`List Knot revision history for a record and verify each editor's PDS attestation.`,
			param{"uri", property{"type": "string", "minLength": 1, "pattern": `^at://`}},
			param{"include_values", boolean},
		),
		define("create_string", write, "string create", (*call).createString,
			`Publish a Tangled string. Pass a display filename and the text as contents.`,
			param{"filename", nonempty},
			param{"contents", nonempty},
			param{"description", withDefault(textValue, "")},
		),
		define("delete_string", destructive, "string delete", (*call).deleteString,
			`Delete a string owned by the tg account.`,
			param{"rkey", recordKey},
		),
		define("add_ssh_key", write, "ssh-key add", (*call).addSSHKey,
			`Register one OpenSSH public key from a regular file of at most 1 MiB. Use an absolute path on the server. Options are rejected and comments stay local.`,
			param{"key_file", absolutePath},
			param{"title", optional(nonempty)},
		),
		define("delete_ssh_key", destructive, "ssh-key delete", (*call).deleteSSHKey,
			`Remove a public SSH key from the tg account.`,
			param{"rkey", recordKey},
		),
		define("list_pending_attestations", readOnly, "auth attestations list", (*call).listPendingAttestations,
			`List deferred knot changes awaiting an attestation from the active account.`,
		),
		define("retry_pending_attestations", idempotentWrite, "auth attestations retry", (*call).retryPendingAttestations,
			`Flush queued attestations without repeating the original knot mutations.`,
		),
		define("appview_xrpc", write, "api", (*call).appviewXRPC,
			`Call a generic GET or POST XRPC method on the configured Tangled appview.`,
			param{"nsid", property{"type": "string", "description": "ATProto XRPC NSID, such as org.tangled.repo.listIssues", "maxLength": 317, "pattern": `^[a-zA-Z](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?(?:\.[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?)+\.[a-zA-Z][a-zA-Z0-9]{0,62}$`}},
			param{"method", withDefault(choice("get", "post"), "get")},
			param{"fields", optional(arrayOf(property{"type": "string", "description": "Query parameter for GET or top-level JSON field for POST as KEY=VALUE", "pattern": `^[^=]+=[\s\S]*$`}))},
		),
	}
}

func (c *call) listStrings(ctx context.Context) (*backend.StringListResult, error) {
	handle, err := c.accountHandle(ctx)
	if err != nil {
		return nil, err
	}
	return c.service.ListStrings(ctx, handle)
}

func (c *call) viewString(ctx context.Context) (*backend.StringViewResult, error) {
	handle, err := c.accountHandle(ctx)
	if err != nil {
		return nil, err
	}
	return c.service.ViewString(ctx, handle, c.str("rkey"))
}

func (c *call) listSSHKeys(ctx context.Context) (*backend.SSHKeyListResult, error) {
	handle, err := c.accountHandle(ctx)
	if err != nil {
		return nil, err
	}
	return c.service.ListSSHKeys(ctx, handle)
}

func (c *call) authStatus(ctx context.Context) (*backend.AuthStatusResult, error) {
	return c.service.AuthStatus(ctx)
}

func (c *call) listAccounts(ctx context.Context) (*accountList, error) {
	accounts, err := c.service.SavedAuthAccounts(ctx)
	if err != nil {
		return nil, err
	}
	return new(accountList(accounts)), nil
}

func (c *call) authDir(ctx context.Context) (*backend.AuthDirResult, error) {
	return c.service.AuthDir()
}

func (c *call) listConfig(ctx context.Context) (*backend.ConfigListResult, error) {
	return c.config.List(c.str("key"), c.enabled("include_defaults"))
}

func (c *call) getConfig(ctx context.Context) (*backend.ConfigSetting, error) {
	setting, err := c.config.Get(c.str("key"))
	if err != nil {
		return nil, err
	}
	return &setting, nil
}

func (c *call) configPath(ctx context.Context) (*backend.ConfigPathResult, error) {
	return &c.config.Path, c.config.PathErr
}

func (c *call) actorProfile(ctx context.Context) (*backend.ActorProfileResult, error) {
	return c.service.ActorProfile(ctx, c.str("actor"))
}

func (c *call) actorActivity(ctx context.Context) (*backend.ActorActivityResult, error) {
	return c.service.ActorActivity(ctx, c.str("actor"), c.number("months"))
}

func (c *call) searchActors(ctx context.Context) (*backend.ActorSearchResult, error) {
	return c.service.SearchActors(ctx, c.str("prefix"), c.number("limit"))
}

func (c *call) latestCommit(ctx context.Context) (*backend.LatestCommitResult, error) {
	return c.service.LatestCommit(ctx, c.str("target"), backend.LatestCommitOptions{PublicOnly: true})
}

func (c *call) knotInfo(ctx context.Context) (*backend.KnotInfoResult, error) {
	return c.service.KnotInfo(ctx, c.str("knot"), backend.KnotProbeOptions{PublicOnly: true})
}

func (c *call) knotMembers(ctx context.Context) (*backend.KnotMemberListResult, error) {
	return c.service.KnotMembers(ctx, c.str("knot"), backend.KnotProbeOptions{PublicOnly: true, Limit: c.number("limit"), Cursor: c.str("cursor")})
}

func (c *call) inspectIdentity(ctx context.Context) (*backend.IdentityResult, error) {
	return c.service.InspectIdentity(ctx, c.str("identifier"))
}

func (c *call) getRecord(ctx context.Context) (*backend.RecordResult, error) {
	return c.service.GetRecord(ctx, c.str("uri"), backend.RecordProbeOptions{PublicOnly: true})
}

func (c *call) listRecords(ctx context.Context) (*backend.RecordListResult, error) {
	return c.service.ListRecords(ctx, c.str("did"), c.str("collection"), c.number("limit"), c.str("cursor"), backend.RecordProbeOptions{PublicOnly: true})
}

func (c *call) recordHistory(ctx context.Context) (*backend.RecordHistoryResult, error) {
	return c.service.RecordHistory(ctx, c.str("uri"), backend.RecordHistoryOptions{PublicOnly: true, IncludeValues: c.enabled("include_values")})
}

func (c *call) createString(ctx context.Context) (*backend.CreatedRecordResult, error) {
	return c.service.CreateString(ctx, backend.CreateStringInput{Filename: c.str("filename"), Contents: c.str("contents"), Description: c.str("description")})
}

func (c *call) deleteString(ctx context.Context) (*backend.DeletedRecordResult, error) {
	return c.service.DeleteString(ctx, c.str("rkey"))
}

func (c *call) addSSHKey(ctx context.Context) (*backend.SSHKeyAddResult, error) {
	return c.service.AddSSHKeyFile(ctx, c.str("key_file"), c.str("title"))
}

func (c *call) deleteSSHKey(ctx context.Context) (*backend.DeletedRecordResult, error) {
	return c.service.DeleteSSHKey(ctx, c.str("rkey"))
}

func (c *call) listPendingAttestations(ctx context.Context) (*backend.AttestationListResult, error) {
	return c.service.ListPendingAttestations(ctx)
}

func (c *call) retryPendingAttestations(ctx context.Context) (*backend.AttestationRetryResult, error) {
	return c.service.RetryPendingAttestations(ctx)
}

func (c *call) appviewXRPC(ctx context.Context) (*backend.APIResult, error) {
	return c.service.CallAPI(ctx, backend.APIOptions{NSID: c.str("nsid"), Method: c.str("method"), Fields: c.list("fields")})
}

func (c *call) accountHandle(ctx context.Context) (string, error) {
	if c.has("account") {
		return strings.TrimPrefix(c.str("account"), "@"), nil
	}
	return c.service.HandleOrSelf(ctx, "")
}
