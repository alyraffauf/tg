# tgmcp

A Tangled MCP server using FastMCP, Pydantic, and the `tg` CLI.

## Run

`nix run .#tgmcp` from the repository root starts the stdio server with `tg`, Git, and SSH included.
From `mcp/`, run `uv run tgmcp` with `tg` on your PATH.
Log in with `tg auth login <handle>` before using authenticated tools.

Point your MCP client at the checkout:

```json
{
  "mcpServers": {
    "tangled": {
      "command": "nix",
      "args": ["run", "/path/to/tg#tgmcp"]
    }
  }
}
```

## Configuration

| Variable                 | Purpose                                                                                      |
| ------------------------ | -------------------------------------------------------------------------------------------- |
| `TGMCP_EXECUTABLE`       | Override the `tg` executable                                                                 |
| `TGMCP_ACCOUNT`          | Override tg's active account                                                                 |
| `TGMCP_CONFIG`           | Override tg's primary config path                                                            |
| `TGMCP_CONFIG_FILES`     | Path-list (`:` on Unix, `;` on Windows) of additional TOML config files (`--config-file`)    |
| `TGMCP_CONFIG_ITEMS`     | Newline-separated `KEY=VALUE` config overrides (`--config-set`)                              |
| `TGMCP_TIMEOUT_SECONDS`  | Command timeout, defaults to 30 seconds                                                      |
| `TGMCP_MAX_OUTPUT_BYTES` | Maximum stdout per command, defaults to 128 MiB. Stderr diagnostics are truncated at 64 KiB. |

The server inherits tg's environment and credentials, including write retry,
backoff, and attestation failure settings (`TG_WRITE_RETRIES`,
`TG_WRITE_BACKOFF`, `TG_WRITE_RETRY_DELAY`, `TG_WRITE_ON_ATTEST_FAILURE`, or
`[write]` in `TGMCP_CONFIG`). Local Git tools need absolute paths on the
server's filesystem.

## Development

Enter `nix develop` from the repository root, then `cd mcp` and run `uv sync`.

- `nix build .#tgmcp` builds the package from the repository root.
- `nix fmt` formats the code from the repository root.
- `uv run pytest` runs local tests with a fake `tg`, without an account or network.
- `uv run fastmcp dev inspector` opens MCP Inspector.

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
