# tgmcp

Run the Tangled MCP server over stdio with `tg mcp` or the standalone
`tgmcp` binary. Both use the same Go code and share tg's configuration and
credentials. Run `tg auth login <handle>` before using authenticated tools.

## Run

If you already have `tg`, add this to your MCP client configuration.

```json
{
  "mcpServers": {
    "tangled": {
      "command": "tg",
      "args": ["mcp"]
    }
  }
}
```

For the standalone server, use `"command": "tgmcp"` with no arguments.
Install it with `go install github.com/alyraffauf/tg/cmd/tgmcp@latest` or run
`nix run .#tgmcp` from this checkout. The Nix package includes Git and SSH.

Tools call tg's Go services directly. The standalone server needs no separate
`tg` executable. Remove `TGMCP_EXECUTABLE` from older client configurations.

## Accounts

Use `list_accounts` to find the handles and DIDs saved on the host. A saved
handle can differ from the current public handle shown by `tg auth list`.
Use the DID if a handle has changed or appears more than once. The `active`
field marks the CLI default and `pinned` marks the account configured in the
server's checkout. Use `auth_status` to check which account a call will use.

Every tool accepts an optional `as_account` handle or DID. For example,
`list_repos` with these arguments uses Alice's credentials to list Bob's
repositories.

```json
{ "as_account": "alice.example", "account": "bob.example" }
```

`as_account` selects the identity for one call, overriding `--account`,
`TGMCP_ACCOUNT`, checkout pins and organization delegation. It leaves the
saved active account and all other calls unchanged. A client can select any
account saved on the server host.

When omitted, `--account` takes precedence over `TGMCP_ACCOUNT`, followed
by tg's usual configuration and account selection. Tools with a
`working_directory` use that checkout for Git and its `tangled.user` pin.
Other tools use the server's startup directory. Run `tg auth switch <handle-or-did>`
on the host to change the CLI default. Calls that use the default pick up the
change without restarting MCP. In-flight calls keep their selected identity.

## Configuration

| Variable                 | Purpose                                                                                        |
| ------------------------ | ---------------------------------------------------------------------------------------------- |
| `TGMCP_ACCOUNT`          | Set the server's default account                                                               |
| `TGMCP_CONFIG`           | Override tg's primary config path                                                              |
| `TGMCP_CONFIG_FILES`     | Path-list (`:` on Unix, `;` on Windows) of additional TOML config files (`--config-file`)      |
| `TGMCP_CONFIG_ITEMS`     | Newline-separated `KEY=VALUE` config overrides (`--config-set`)                                |
| `TGMCP_TIMEOUT_SECONDS`  | Tool timeout, defaults to 30 seconds                                                           |
| `TGMCP_MAX_OUTPUT_BYTES` | Limit measured as `tg --json` output, defaults to 128 MiB. Pipeline logs use their own limits. |

The server inherits tg's environment and credentials, including write retry,
backoff, and attestation failure settings (`TG_WRITE_RETRIES`,
`TG_WRITE_BACKOFF`, `TG_WRITE_RETRY_DELAY`, `TG_WRITE_ON_ATTEST_FAILURE`, or
`[write]` in `TGMCP_CONFIG`). Local Git tools need absolute paths on the
server's filesystem.

## Development

From the repository root, run `go build ./cmd/tgmcp` or `nix build .#tgmcp`.
Run the server tests with `go test ./cmd/internal/tgmcp ./cmd/tgmcp`. The tests
use local fixtures, an in-memory keyring, temporary Git repositories and a
local HTTP server.

## Watch pull requests

`watch_pull_request(rkey, repo?, cursor?, timeout_seconds=20, max_events=100,
max_bytes=1048576)` returns a bounded batch of PR activity. Issue and PR tools
accept `rkey` as a plain record key (with `repo`), a Tangled web URL, or an
`org.tangled.track.ticket` `at://` URI (in which case `repo` may be omitted).
Pass the returned
cursor to the next call on the same host. Raise `max_bytes` up to 16 MiB to
recover an oversized event. Events cover ticket revisions, comments
on the ticket and all known patch rounds, new rounds, and observed CI changes.

The first call establishes a snapshot. Reusing a cursor replays retained event IDs.
When resuming with `cursor`, pass the same repository spelling and `repo` value
used to start the session (for example, do not start with a web URL and resume
with an `at://` URI).
The local journal saves events and source checkpoints together, so an interrupted
response with a known cursor does not skip pending events. Sessions expire after
seven days and fail explicitly at storage limits. `errors` and `coverage` report
source outages, partial scans, and unsupported history. Collection runs only during
calls; short-lived undiscovered comments and intermediate CI transitions can be
missed. Use `pipeline_logs` separately for build output.
