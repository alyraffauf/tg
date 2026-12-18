# AGENTS.md

`tg` is a Go 1.27+ CLI for Tangled (git forge on atproto), built with Cobra + Viper. Entry point: `cmd/tg/main.go`.

## Verify changes (in order)

1. `nix fmt` — treefmt wrapper (gofumpt, goimports, go-mod, prettier, alejandra, shfmt/shellcheck, statix, deadnix). Without Nix, run those formatters directly.
2. Mandatory lints — `nix build .#checks.$(nix eval --raw --impure --expr builtins.currentSystem).go-lint .#checks.$(nix eval --raw --impure --expr builtins.currentSystem).go-deadcode .#checks.$(nix eval --raw --impure --expr builtins.currentSystem).deslop-please` (runs `golangci-lint run ./...`, `go vet ./...`, and `deadcode -test ./...`, plus `deslop-please` for the Go module and website). Fix all findings, including tests and generated code, without suppressions.
3. `nix build` — the real gate: compiles, runs `go test ./...`, and generates man pages + shell completions. **`go build` passing is not enough.**
4. Quick iteration only: `go build ./cmd/tg`, `go test ./...`.

## MCP server

- `tg mcp` and `cmd/tgmcp` share the Go stdio server in `cmd/internal/tgmcp/`. Tool handlers call `app.Service` and backend methods directly. Each request has its own service, account selection and Git working directory.
- Define tools alongside related handlers in that package. Output schemas derive from `cmd/internal/backend/domain_types.go`. Keep the argument and result fixtures in `cmd/internal/tgmcp/testdata/` current.
- `go test ./...` includes the MCP tests. `nix build .#tgmcp` builds the standalone server.

## Nix gotchas

- Changing `go.mod`/`go.sum` invalidates `vendorHash` in `nix/tg.nix`. `nix build` fails with a hash mismatch; copy the `got:` hash into `vendorHash` and rebuild. Don't commit dependency changes until the build passes with the updated hash.
- Man pages are generated at build time by the hidden `tg man` command (invoked from `nix/tg.nix`).
- Docs are the Astro site in `website/`: hand-written pages in `website/src/content/docs/` (the `reference/commands/` pages are generated and gitignored, produced from help text by `website/scripts/gen-commands.mjs`, which needs `tg` built first). Build with `cd website && bun install && bun run build`.

## CI

Tangled pipelines in `.tangled/workflows/` (nixery engine), not GitHub Actions: `nix build .#tg`, `go test ./...`, and the website build (`.tangled/workflows/website.yml`). Default branch is `master`.

## Architecture

- `cmd/internal/backend/` — dependency clients, shared domain types, read operations, write policies and target resolution.
- `cmd/internal/app/` — `app.Service` embeds `backend.Client` and coordinates repository, ticket, discussion and watch operations.
- `cmd/internal/cli/` — builds the root command. `cmd/internal/commands/` registers subcommands by feature. `cmd/internal/termui/` handles configuration and output.
- `tangled/` — read-only client for the Bobbin appview XRPC API (default `https://api.tangled.org`; override via `--appview`/`TG_APPVIEW`).
- Writes go two ways: PDS record mutations with the user's session (`atproto/`), and knot server RPCs (`knot/`) authed with a PDS-minted service-auth JWT. The application and backend packages coordinate both paths.
- `atproto/` — handle↔DID resolution, PDS discovery, OAuth + app-password sessions stored in the OS keyring.
- `cmd/internal/gitutil/` — git subprocesses (clone, fetch, patch apply); its tests need `git` in PATH.

## Conventions

- Add operations to the application or backend layer, then add a thin Cobra command in `cmd/internal/commands/`. Register it with its parent command or in `cmd/internal/cli/root.go` for top-level commands.
- Commands returning data must support `--json` via `termui.Output(cmd, data, human)` in `cmd/internal/termui/output.go`. The canonical JSON types live in `cmd/internal/backend/domain_types.go`.
- Repo-targeting commands accept `handle/repo` or auto-detect from the `origin` remote. See `cmd/internal/backend/target.go` and `termui.ResolveTarget` / `termui.ResolveTargetFlag`.
- Config is Viper: flag > `TG_` env var > `$XDG_CONFIG_HOME/tg/config.toml` > default.
- Tests are plain unit tests with table-driven style; keyring tests use an in-memory fake, no real keyring needed. Keep focused tests in their package and cross-operation tests with shared fakes in `cmd/internal/scenarios/`.
- Commit messages: lowercase `<area>: <change>`, area = package/command path (e.g. `app:`, `cli:`, `atproto/auth:`, `nix/tg:`, `gitutil:`).
