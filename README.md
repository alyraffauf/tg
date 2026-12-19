<div align="center">
    <h1>tg</h1>
    <p>A command-line client for <a href="https://tangled.org">Tangled</a>, the git forge built on atproto.</p>
</div>

![A tg terminal session listing and viewing labeled issues on tangled.org/core, browsing and inspecting pull requests, searching repositories across Knots, and checking Spindle pipeline status.](assets/demo.gif)

`tg` is an analogue to the GitHub CLI (`gh`). It reads from the Bobbin appview and writes through authenticated PDS records and Knot RPCs.

- **Issues and pull requests.** List, search, filter, view with comments and checks, reply in threads, react with emoji on tickets and comments, watch live over Jetstream, check out, and merge tickets and pull requests with ruled tables, label badges, and rendered Markdown.
- **Repositories and pipelines.** Clone by `handle/repo` or repository DID, browse remote Git trees, blobs, commits, branches, and archives without cloning, manage collaborators and inspect permissions, manage forks, labels, release artifacts, strings, SSH keys, and CI pipeline secrets, and inspect Spindle pipelines, batch commit statuses, health, and live logs.
- **Actors, knots, records, and streaming.** Inspect profiles and activity graphs, classify identities, check knot health and members, read directly from Knots (`--via knot`), verify record edit history and PDS attestations, call appview XRPC methods directly (`tg api`), and stream live Jetstream events (`tg stream`).
- **Structured output.** Pass `--json` for highlighted terminal JSON (or plain JSON when piped) and `--markdown` for raw GitHub-flavored Markdown on any command.
- **Agent integration.** Expose Tangled tools to coding agents through the [tgmcp](mcp/README.md) MCP server or the bundled [agent skill](SKILL.md) (`tg skill show`, `tg skill path`).

## Install

### Homebrew (stable, recommended, macOS and Linux)

```bash
brew tap alyraffauf/tap
brew trust alyraffauf/tap
brew install alyraffauf/tap/tg
```

### Nix (latest dev release)

```bash
nix profile add github:alyraffauf/tg
```

### From source

```bash
go install github.com/alyraffauf/tg/cmd/tg@latest
```

## Quick start

```bash
# Log in (OAuth, or pass an app password for headless use)
tg auth login alice.example.com

# View a repository and its README in terminal scrollback
tg repo view aly.gg/tg --no-pager

# Clone a repository
tg repo clone microcosm.blue/microcosm-rs

# Clone by repository DID
tg repo clone did:plc:example

# Work with issues and pull requests (by record key, Tangled web URL, or at:// URI)
tg issue list
tg issue view https://tangled.org/aly.gg/tg/issues/122
tg issue create --body "Details" "Bug report"
tg pr create --title "Add feature" --base main
tg pr merge <rkey>                  # merge commit (default; pass --rebase for previous rebase default or --squash)
```

Inside a cloned Tangled Git or Jujutsu (`jj`) repository (colocated, internal Git-backed, or secondary workspace), `tg` detects the target from configured remotes, checking `origin` first unless you choose a preferred remote for the checkout with `tg repo set-default <remote>` (stored in local Git config as `remote.<name>.tangled-resolved`, compatible with the official `tangled` CLI). It recognizes remotes that identify a repository by `handle/repo` or by repository DID. Hosted Tangled remotes support SSH, Git, HTTP, and HTTPS URLs. Custom Knot remotes support SSH and HTTPS URLs, and `tg` verifies a custom Knot against the repository record before accepting it. In `jj` workspaces, `tg pr create`, `tg pr update`, `tg pipeline status`, `tg pipeline list --revision`, and `tg pipeline trigger` also resolve `jj` bookmarks and revisions (such as `@`, `@-`, `HEAD`, and `bookmark@remote`).

When a repository record contains a repository DID, `tg` writes that DID into new Git remotes. Automatically selected Knots use the `tangled.org` proxy. An explicitly configured Knot uses a direct remote and its configured SSH port. DID remotes stay valid after handle changes, repository renames, and transfers. If `tg` cannot resolve the repository record for an SSH clone, it creates a `handle/repo` remote and prints the resolution error as a warning.

### Terminal output

`tg issue list` and `tg pr list` keep the same column order as you move between pages. Use `--columns rkey,state,title,author,labels` to choose the fields and their order.

On supported terminals, `tg repo view` displays standalone Markdown images from the repository. Kitty and Ghostty 1.4 or later can play GIFs after `tg` exits. Use `--graphics static` for still images and avatars, or `--graphics none` for text only.

## MCP server

Run `tg mcp` to serve Tangled tools over stdio. The standalone `tgmcp` binary runs the same Go server. See the [client configuration and install instructions](mcp/README.md).

## Documentation

- [Agent skill](SKILL.md) for using `tg` with a coding agent (also bundled in the binary via `tg skill show` and `tg skill path`)
- [Command reference](https://tgcli.wisp.place/reference/commands/tg/), also available via `tg <command> --help` and the man pages installed by the Nix package (`man tg`, `man tg-issue-list`)
- [Authentication](https://tgcli.wisp.place/cookbooks/authentication/) covering OAuth and app-password login, multiple accounts, and keyring token storage
- [Configuration](https://tgcli.wisp.place/cookbooks/configuration/) covering the config file, environment variables, and flags

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md) for the development workflow and an overview of the codebase.

## License

See [LICENSE](LICENSE.md).
