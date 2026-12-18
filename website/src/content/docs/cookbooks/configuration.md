---
title: Configuration
description: Config file, environment variables, and flags.
---

`tg` resolves configuration values from the following sources, in increasing
precedence (later sources override earlier ones):

1. **Defaults.** `appview` is `https://api.tangled.org`. `web-url` is `https://tangled.org`. `via` is `bobbin`. `read-auth` is `viewer`. `anonymous` is `false`. `jetstream` is `wss://index.tangled.network`. Repository creation uses `knot1.tangled.sh`. `ssh-port` is `22`. `protocol` is `ssh`. `request-timeout` is `30s`.
2. **Config file** — `$XDG_CONFIG_HOME/tg/config.toml` (or `~/.config/tg/config.toml`)
3. **Checkout Git config** — `tangled.user` in `.git/config` (account pinning only, set via `tg auth setup-git --account`)
4. **Environment variables** — prefixed `TG_` (e.g. `TG_APPVIEW`)
5. **Command-line flags** — e.g. `--appview`

The config file is optional; a missing file is not an error.

## Config file

```toml
# ~/.config/tg/config.toml
appview = "https://api.tangled.org"
web-url = "https://tangled.org"
via = "bobbin"
read-auth = "viewer"
jetstream = "wss://index.tangled.network"
knot = "knot.example.com"
ssh-port = 2222
protocol = "ssh"
request-timeout = "30s"
```

`web-url` sets the base URL for generated Tangled web links, such as `tg browse`
and hosted URLs for uploaded Markdown images. Trailing slashes are normalized
away.

`via` selects where repository reads go: `bobbin` (the default) or `knot` to
resolve repository DIDs directly to their Knot without Bobbin.

`read-auth` configures how signed-in Bobbin reads authenticate: `viewer`
(default), `proxied`, `signed`, or `none`. Setting `anonymous = true` (or
`--anonymous` / `TG_ANONYMOUS=1`) is shorthand for `read-auth = "none"`.

`jetstream` sets the WebSocket URL for `tg stream` and live public `tg pr watch`
events. Set `TG_JETSTREAM=""` or `--jetstream=""` to disable Jetstream and force
polling in `tg pr watch`.

`knot` selects where `tg repo create` provisions a repository. If you select a
Knot explicitly, or if the repository is private, new repository DID remotes
connect directly to that Knot. `ssh-port` sets the port for direct SSH clone and
push remotes. Public repositories on automatically selected Knots use the
`tangled.org` proxy on SSH port 22.

`protocol` selects the URL used by `tg repo clone` and `tg repo create --clone`.
Set it to `ssh` (the default) or `https`. If the repository record contains a
repository DID, `tg` uses the DID in the remote. An explicitly selected Knot or
a private repository uses a direct remote. Public HTTPS clones that fall back to
`handle/repo` use the repository's recorded Knot.

`request-timeout` sets the Go duration deadline (such as `60s` or `2m`) for
network requests and atproto identity resolution. Increase it on slow or
high-latency connections.

Override the config file location with `--config /path/to/config.toml`.

## Environment variables

| Variable             | Config key        | Purpose                                                                 |
| -------------------- | ----------------- | ----------------------------------------------------------------------- |
| `TG_CONFIG`          | —                 | Path to config file                                                     |
| `TG_APPVIEW`         | `appview`         | Appview host URL                                                        |
| `TG_WEB_URL`         | `web-url`         | Base URL for generated web links                                        |
| `TG_ACCOUNT`         | `account`         | Account handle or DID                                                   |
| `TG_ACT_AS`          | `act-as`          | Organization handle or DID to act on behalf of                          |
| `TG_READ_AUTH`       | `read-auth`       | Bobbin read auth mode (`viewer`, `proxied`, `signed`, or `none`)        |
| `TG_ANONYMOUS`       | `anonymous`       | Read publicly without viewer auth (shorthand for `read-auth = "none"`)  |
| `TG_VIA`             | `via`             | Repository read source (`bobbin` or `knot`)                             |
| `TG_JETSTREAM`       | `jetstream`       | Jetstream WebSocket URL (empty string disables Jetstream in `pr watch`) |
| `TG_FOSTER_KNOT`     | `foster-knot`     | Foster knot origin for legacy social history reads                      |
| `TG_KNOT`            | `knot`            | Knot host for repo creation                                             |
| `TG_SSH_PORT`        | `ssh-port`        | SSH port for an explicitly selected Knot                                |
| `TG_PROTOCOL`        | `protocol`        | Clone URL protocol (`ssh` or `https`)                                   |
| `TG_REQUEST_TIMEOUT` | `request-timeout` | Timeout for network requests and handle resolution                      |

Keys containing `.` or `-` map to `TG_`-prefixed underscore-separated names
(e.g. `foo.bar` → `TG_FOO_BAR`).

## Flags

| Flag                | Purpose                                                                   |
| ------------------- | ------------------------------------------------------------------------- |
| `--config`          | Path to config file                                                       |
| `--appview`         | Appview host URL (overrides config file and `TG_APPVIEW`)                 |
| `--web-url`         | Base URL for generated web links (overrides config file and `TG_WEB_URL`) |
| `--account`         | Account handle or DID for this command                                    |
| `--act-as`          | Organization handle or DID to act on behalf of for this command           |
| `--read-auth`       | Bobbin read auth mode: `viewer`, `proxied`, `signed`, or `none`           |
| `--anonymous`       | Read Bobbin publicly without viewer authentication (`--read-auth none`)   |
| `--via`             | Repository read source: `bobbin` (default) or `knot`                      |
| `--jetstream`       | Jetstream WebSocket URL (empty to force polling in `pr watch`)            |
| `--foster-knot`     | Foster knot origin for legacy social history reads                        |
| `--request-timeout` | Timeout for network requests and identity resolution (e.g. `60s`)         |

## Repository creation host

Repository creation uses `knot1.tangled.sh` by default. Select another host with
`knot` in your config, `TG_KNOT`, or `tg repo create --knot`.

## Shell completions

Put the relevant `tg completion` command in your shell config to source the
completions on startup _or_ pipe the generated completions to a file somewhere
your shell will source on startup.

Generated completions include dynamic Tangled handle typeahead (backed by
`org.tangled.actor.searchActorsTypeahead`) for handle arguments and flags such
as `actor profile`, `identity`, `record list`, `repo list`, `auth login`,
`auth act-as`, `--act-as`, `issue/pr list --author`, and `stream --actor`.

### Bash

This goes in your config and increases shell startup latency because of command
invocation overhead, but doesn't require updating later

```bash
source <(tg completion bash)
```

Run these to generate completions that'll later need updating. They depend on
`bash-completion`.

```bash
mkdir -p "${XDG_DATA_HOME:-$HOME/.local/share}/bash-completion/completions"
# run to generate, rerun to update
tg completion bash > "${XDG_DATA_HOME:-$HOME/.local/share}/bash-completion/completions/tg.bash"
```

### Zsh

This goes in your config and increases shell startup latency because of command
invocation overhead, but doesn't require updating later. Put it somewhere
_after_ loading your Zsh framework or `compinit`.

```zsh
source <(tg completion zsh)
```

Run these to generate completions that'll later need updating

```zsh
mkdir -p "${XDG_DATA_HOME:-$HOME/.local/share}/zsh/site-functions"
# run to generate, rerun to update
tg completion zsh > "${XDG_DATA_HOME:-$HOME/.local/share}/zsh/site-functions/_tg"
```

Sourcing the generated completions automatically requires this somewhere in your
config _before_ loading your Zsh framework or `compinit`.

```zsh
fpath=("${XDG_DATA_HOME:-$HOME/.local/share}/zsh/site-functions" $fpath)
```

### Fish

This goes in your config and increases shell startup latency because of command
invocation overhead, but doesn't require updating later

```fish
tg completion fish | source
```

Run these to generate completions that'll later need updating

```fish
mkdir -p "$__fish_config_dir/completions"
# run to generate, rerun to update
tg completion fish > "$__fish_config_dir/completions/tg.fish"
```

### PowerShell

This goes in your PowerShell profile and increases shell startup latency because
of command invocation overhead, but doesn't require updating later

```powershell
tg completion powershell | Out-String | Invoke-Expression
```

Run these to generate completions that'll later need updating

```powershell
New-Item -ItemType Directory -Force -Path (Split-Path -Parent $PROFILE) | Out-Null
# run to generate, rerun to update
tg completion powershell | Set-Content -Encoding utf8 -Path (Join-Path (Split-Path -Parent $PROFILE) "tg-completion.ps1")
```

Then add this to your PowerShell profile:

```powershell
. (Join-Path (Split-Path -Parent $PROFILE) "tg-completion.ps1")
```
