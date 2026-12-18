# Contributing

## Before committing

- [ ] `nix fmt` — everything is formatted
- [ ] `nix build ".#checks.$(nix eval --raw --impure --expr builtins.currentSystem).deslop-please"` passes for production code, tests and generated sources
- [ ] `nix build` passes — compiles, runs `go test ./...`, builds completions and man pages
- [ ] If `go.mod`/`go.sum` changed: `vendorHash` in `nix/tg.nix` is updated and the build passes with it (see [Updating `vendorHash`](#updating-vendorhash))
- [ ] Help text (`Short`, `Long`, flag descriptions) is accurate for any new or changed commands
- [ ] README and docs updated if user-facing behavior changed

## Development

```bash
# Build
go build ./cmd/tg

# Test
go test ./...
```

Run upstream integration tests against a disposable Tangled localinfra stack with
the `upstream_integration` build tag and `TG_UPSTREAM_INTEGRATION=1`.

## Nix

Nix is a first-class citizen: the flake builds the package, runs the tests,
and generates the shell completions and man pages. `go build` passing is not
enough — verify changes with `nix build` before committing.

```bash
# Full package build (also runs go test ./...)
nix build

# Dev shell with Go and the treefmt formatters
nix develop

# Format Go, Nix, Markdown, and shell files
nix fmt
```

Without Nix, run the formatters `nix fmt` wraps directly: `gofmt -w .` for Go
(ships with the Go toolchain), `prettier --write .` for Markdown, and
`alejandra .` for Nix files.

### Architecture lint

The development shell provides [deslop-please](https://github.com/deterministic-machines/deslop-please).
The Go module, Python package and website each have a separate project root.
For quick feedback in `nix develop`, run all three scans from the repository root.

```sh
deslop-please --lang go
(cd mcp && deslop-please --lang python)
(cd website && bun install --frozen-lockfile && deslop-please --lang typescript)
```

CI and `just release` run the pinned Nix check. Fix every finding without
allowlists or ignored rules. For generated code, update the generator and
run `go generate ./internal/tangledlex`.

### Updating `vendorHash`

The Nix package pins a `vendorHash` of the Go module dependencies in
`nix/tg.nix`. Any change to `go.mod` or `go.sum` — adding, removing, or
bumping a dependency — invalidates it, and `nix build` fails with a hash
mismatch:

```
error: hash mismatch in fixed-output derivation:
         specified: sha256-AAAA...
            got:    sha256-BBBB...
```

Copy the `got:` hash into `vendorHash` in `nix/tg.nix` and re-run `nix build`.
Do not commit dependency changes until the Nix build passes with the updated
hash.

## Documentation

Docs are the Astro site in `website/`: hand-written pages in
`website/src/content/docs/` (the `reference/commands/` pages are generated and
gitignored, produced from help text by `website/scripts/gen-commands.mjs`,
which needs the `tg` binary built first). Keep help text accurate. Build
locally with `cd website && bun install && bun run build`.

## Architecture

- `cmd/tg/` — CLI entry point
- `cmd/internal/cli/` and `cmd/internal/commands/` — Cobra command tree and command implementations
- `cmd/internal/termui/` — Viper-backed configuration and output rendering
- `cmd/internal/app/` and `cmd/internal/backend/` — service operations, shared clients and domain types
- `cmd/internal/scenarios/` — application tests that share fake service dependencies
- `cmd/internal/gitutil/` — Git operations (clone, fetch, patch apply)
- `tangled/` — Typed client for the Bobbin API (`api.tangled.org`)
- `atproto/` — Identity resolution (handle ↔ DID, PDS discovery); OAuth session storage (system keyring)

## Generated code

`internal/tangledlex/*_gen.go` files are generated from the Tangled lexicons.
Do not edit them by hand. They are produced by
`internal/tangledlex/generate-lexicons.sh` and carry `// Code generated ...`
headers. To add or update lexicons, modify `schemas.txt` (and the CBOR generator
list in `cborgen/main.go` if needed) and run the update script. See
`internal/tangledlex/README.md` for the full workflow.

## Dependencies

- Go 1.27+
- `git` and `ssh` (for clone and PR checkout)
- [`github.com/bluesky-social/indigo`](https://github.com/bluesky-social/indigo) — atproto SDK
- [`github.com/spf13/cobra`](https://github.com/spf13/cobra) — CLI framework
- [`github.com/spf13/viper`](https://github.com/spf13/viper) — configuration
- [`github.com/zalando/go-keyring`](https://github.com/zalando/go-keyring) — platform keyring access
