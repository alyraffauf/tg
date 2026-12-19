---
title: Configuration
description: Config file, environment variables, and flags.
---

`tg` resolves configuration values from the following sources, in increasing
precedence (later sources override earlier ones):

1. **Defaults.** `appview` is `https://api.tangled.org`. `web-url` is `https://tangled.org`. `via` is `bobbin`. `read-auth` is `viewer`. `anonymous` is `false`. `jetstream` is `wss://index.tangled.network`. Repository creation uses `knot1.tangled.sh`. `ssh-port` is `22`. `protocol` is `ssh`. `request-timeout` is `30s`. `quiet` is `false`. `verbose` is `0`. `debug` is `false`. `log` is `""`. `pager` is `["less", "-FRX"]` (`diff-pager` inherits `pager`). `editor` falls back to `nano` (or `notepad` on Windows). `interactive` is `auto`. Under `[write]`, `retries` is `1`, `backoff` is `exponential`, `retry-delay` is `250ms`, and `on-attest-failure` is `defer`. `ui.color` is `auto`. `ui.hyperlinks` is `auto`. `ui.graphics` is `auto`. `ui.theme` is `default`.
2. **Standard environment variables** — `PAGER` (for `pager`), `VISUAL` then `EDITOR` (for `editor`).
3. **Primary config file** — `$XDG_CONFIG_HOME/tg/config.toml` (or `~/.config/tg/config.toml`), replaced when `--config` or `TG_CONFIG` is set
4. **Checkout Git config** — `tangled.user` in `.git/config` (account pinning only, set via `tg auth setup-git --account`)
5. **`TG_*` environment variables** — prefixed `TG_` (e.g. `TG_APPVIEW`, `TG_PAGER`, `TG_EDITOR`, `TG_INTERACTIVE`)
6. **Additional config files** — `TG_CONFIG_FILES`, then repeatable `--config-file` flags in order
7. **Key-value overrides** — `TG_CONFIG_ITEMS`, then repeatable `--config-set` flags in order
8. **Dedicated command-line flags** — e.g. `--appview`, `--no-pager`, `--non-interactive`

The default primary config file is optional; a missing default file is not an
error. Explicitly selected files (`--config`, `TG_CONFIG`, `--config-file`, and
`TG_CONFIG_FILES`) must exist and contain valid TOML.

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
quiet = false
verbose = 0
debug = false
# log = "app=debug,http=info,indigo=warn"
pager = ["less", "-FRX"]
diff-pager = "delta"
editor = ["code", "--wait"]
interactive = "auto"

[write]
retries = 1
backoff = "exponential"
retry-delay = "250ms"
on-attest-failure = "defer"

[ui]
color = "auto"
hyperlinks = "auto"
graphics = "auto"
theme = "default"
template = "default"

[colors]
heading = { fg = "#F0F6FC", bold = true }
identifier = "cyan"
"state open" = "green"
"state closed" = "red"
```

`web-url` sets the base URL for generated Tangled web links, including the
repository URL in `tg repo view`, links opened by `tg browse`, and hosted URLs
for uploaded Markdown images. Trailing slashes are normalized away.
On a terminal, `tg repo view` shows the repository page separately from the
project website. Redirected text and `--json` keep the AT URI.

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

`quiet` silences routine status confirmations, non-fatal warnings, summary
footers, and successful Git progress output. Errors (including sanitized Git
stderr details when a Git command fails), partial-failure diagnostics, primary
read output, `--json`, `--markdown`, and `--version` are never silenced.

`verbose`, `debug`, and `log` control redacted diagnostic logs written to
`stderr` (never `stdout`, so `--json` and pipes remain clean):

- `--verbose` (`verbose = 1`): prints `INFO` logs for HTTP/Indigo and `DEBUG`
  logs from `tg` itself (command setup, target/auth routing, and HTTP request
  summaries).
- `--verbose --verbose`, `--verbose=2`, or `--debug` (`debug = true`): prints
  `TRACE` logs from `tg` and `DEBUG` logs from HTTP/Indigo, including HTTP
  retries and redacted request/response headers.
- `--verbose --verbose --verbose` or `--verbose=3`: prints `TRACE` logs
  everywhere, including bounded redacted previews of replayable request bodies
  and complete textual/JSON/form response bodies (skipping binary, streaming,
  and incomplete structured bodies).
- `TG_LOG` (or `log` in config): sets a comma-separated filter such as
  `debug` or `app=debug,http=trace,indigo=warn` (components: `tg`, `cli`,
  `app`, `atproto`, `tangled`, `knot`, `spindle`, `git`, `http`, `indigo`).
  `TG_LOG` works on its own; when `--verbose` or `--debug` is active, the
  graduated verbosity levels take precedence.

Diagnostic logs (and captured quiet-mode Git failure details) automatically
redact tokens, passwords, `Authorization`, `DPoP`, `X-Tangled-Viewer`, cookies,
URL userinfo, OAuth codes, JWK private fields, and PEM private keys before
writing to `stderr`. Ordinary command errors and direct non-quiet Git stderr
output are written as returned by the underlying operation.

To preserve existing CLI flags, `-v` and `--version` continue to print the `tg`
version, and `-q` remains shorthand for `--query` on `issue list` and `pr list`.
Use the long flags `--quiet`, `--verbose`, and `--debug` globally.

`pager` configures the pager used for human-readable read output when stdout is
a terminal (`--json`, `--markdown`, streaming commands, and piped stdout bypass
the pager). Set it to a command string (`"less -R"`), an argv array
(`["less", "-FRX"]`), `true` (default `less -FRX`), or `false` / `""` / `"cat"`
to disable paging. When `LESS` is unset, `tg` sets `LESS=FRX` for the pager
process. If the pager cannot start or exits non-zero, `tg` prints a warning to
stderr and writes the output directly.

`diff-pager` configures the pager used for diff output (`tg pr diff`). When
unset, it inherits `pager`. Set it to a diff viewer such as `"delta"` or
`["delta", "--side-by-side"]`, or disable diff paging independently with
`diff-pager = false`. Passing `--no-pager` disables both `pager` and
`diff-pager`.

`editor` configures the editor used when composing or editing issues, pull
requests, comments, and strings interactively. Set it to a command string
(`"code --wait"`) or an argv array (`["code", "--wait"]`). It overrides
`VISUAL` and `EDITOR`, and can itself be overridden by `TG_EDITOR` or
`--editor`.

`interactive` controls whether `tg` opens editors and interactive prompts:
`auto` (default — allows prompts and editors only on an interactive terminal,
and requires an explicit editor when `TERM=dumb`), `always`, or `never`
(disables editor launches, OAuth browser login, and interactive 2FA prompts).
For compatibility with the official `tangled` CLI, `pager`, `diff-pager`,
`editor`, and `interactive` are also read from a `[ui]` table in `config.toml`
when the corresponding top-level key is not set.

The `[write]` section controls bounded retries, backoff, and attestation
failure handling for knot writes, merges, and attestations:

- `retries` sets the maximum attempts per write step (`1` disables retries;
  bounded to `1`–`10`). Non-idempotent creates, patch submissions, and merges
  are retried only on positive pre-execution failures (such as dial/DNS/TLS
  errors before sending, HTTP `429 RateLimitExceeded`, or HTTP `503 Overloaded`
  / `Warming`) to prevent duplicate writes; ambiguous failures (including proxy
  `503`s or cancellations after dispatch) return an error without retrying.
  CAS-guarded `putRecord` edits verify that an earlier attempt actually landed
  with the active account as editor before resolving a swap conflict, and
  attestations reuse the same deterministic TID record key across retries.
- `backoff` selects how delays between retries grow: `exponential` (default,
  jittered and capped at `8s`, or at `retry-delay` when `retry-delay` exceeds
  `8s`), `constant`, or `none`. Server `Retry-After` headers are honored up to
  `30s` (longer waits fail fast).
- `retry-delay` sets the initial delay before the first retry, accepted as a Go
  duration (such as `"250ms"`) or integer milliseconds (such as `250`, matching
  the official `tangled` CLI). Bounded to `0s`–`30s`.
- `on-attest-failure` chooses what happens when a knot write succeeds but
  writing its PDS or Pocket attestation fails after retries:
  - `defer` (default): persist the receipt to disk immediately and queue the
    attestation for `tg auth attestations retry` (alias `flush`).
  - `rollback`: read back the attestation key on ambiguous failures before
    undoing, then undo the knot write when safe (delete created records/patches
    or restore the pre-edit snapshot for atomic `putRecord` edits, retrying
    rollback at least twice) and return an error. Irreversible or
    side-effecting manifest changes (such as publishing a private repository or
    changing `contributionPolicy`/`spindle`) skip rollback and queue a
    recoverable pending attestation instead.
  - `keep`: keep the knot write without queuing the attestation, emitting a
    warning.

`[ui] template` sets the default output template (`default`, `json`, `markdown`,
a named template from `[templates.<name>]`, or an inline template expression).
See the [Output Templates & Aliases](/cookbooks/templates/) cookbook and
`tg config templates` for `[templates.*]`, `[template-aliases]`, and `[colors]`.

Replace the primary config file location with `--config /path/to/config.toml`.

## Layered config files and per-command overrides

Layer additional TOML files on top of the primary config and `TG_*` environment
variables with repeatable `--config-file` flags or the path-list
`TG_CONFIG_FILES` variable (`:`-separated on Unix, `;`-separated on Windows):

```bash
tg --config-file ./team.toml --config-file ./local.toml issue list
```

Later files override earlier ones, and nested TOML tables merge recursively.

Override individual options for a single command with repeatable `--config-set`
flags or newline-separated `TG_CONFIG_ITEMS` entries:

```bash
tg --config-set protocol=https repo clone alice.example/project
tg --config-set knot=knot.example --config-set ssh-port=2222 repo create demo --clone
tg --config-set request-timeout=90s --config-set anonymous=true issue list
```

Each entry takes `KEY=VALUE`. Keys follow TOML key syntax, including dotted and
quoted segments. Values are parsed as TOML literals when valid (booleans,
integers, quoted strings, arrays, inline tables) and fall back to bare strings
otherwise, so unquoted URLs and durations like `request-timeout=90s` work
without extra quoting. Arbitrary nested TOML tables merge recursively across
layers, while commands consume the `tg` keys listed on this page. Dedicated
flags such as `--appview` or `--request-timeout` still take precedence over
`--config-set`.

## Terminal output (`[ui]`, `[base16]`, and `[colors]`)

Terminal tables generally start with the ID or name used in the next
command. State and descriptive text follow, then the author and other
details. Dates appear at the right. Redirected tables retain their existing
column order.

On a terminal, `tg issue list` and `tg pr list` use the same columns across
pages. At 60 columns and wider, both show the author and labels, with `—` for
missing values. At 92 columns they add the updated date. At 118 columns PRs
also show the branch. In a 36–59 column split, both show ID, state and title.
Use `--columns` to choose your own fields and order at any width.

```sh
tg issue list --columns rkey,state,title,labels
tg pr list --columns rkey,title,author,branch
```

Configure interactive colors, Base16 themes, styles, OSC 8 hyperlinks, and Kitty terminal graphics under `[ui]`, `[base16]`, and `[colors]`:

- **`ui.color`** (`auto`, `always`, `never`) — Controls ANSI colors and styling. Under `auto` (default), colors are enabled on interactive terminals unless `NO_COLOR` is non-empty, `TERM=dumb`, or the terminal lacks color support. `always` forces styled, colorized output even when piped (e.g. `tg issue list --color=always | less -R`) or when `NO_COLOR` is set. `never` disables colors everywhere, including TTY JSON highlighting and `tg pr diff`.
- **`ui.hyperlinks`** (`auto`, `always`, `never`) — Controls OSC 8 clickable terminal hyperlinks for URLs (such as profile links, repository websites, login URLs, and browse output). Under `auto` (default), hyperlinks are emitted on interactive terminals unless `NO_COLOR` is set or `TERM=dumb`. Only `http://` and `https://` URLs without control characters are linked.
- **`ui.graphics`** (`auto`, `kitty`, `static`, `none`) — Controls README images in `repo view` and inline circular actor avatars using the Kitty graphics protocol with Unicode placeholders (`U=1`) in views such as `actor profile`, `issue view`, `pr view`, `issue list`, `pr list`, `repo collaborators`, and `auth status`. Under `auto` (default), graphics enable automatically on capable TrueColor terminals (`TERM=xterm-kitty`, `TERM=xterm-ghostty`, or `TERM_PROGRAM=ghostty`/`rex`) outside `tmux`. Avatars are fetched from the actor's PDS (`org.tangled.actor.profile`), cropped and cached as 48×48 PNGs under `$XDG_CACHE_HOME/tg/avatars` for 7 days, with a deterministic circular gradient fallback when no avatar is set.
  - `tg repo view aly.gg/tg --no-pager` shows standalone Markdown images from the repository alongside their alt text. PNG and JPEG images display inline. The preview tries up to four images with a four-second shared fetch timeout and skips files larger than 4 MiB. External URLs and local files are never opened.
  - In Kitty and Ghostty 1.4 or later, GIFs play in scrollback after `tg` exits. In `auto` mode, older Ghostty releases, sessions without `TERM_PROGRAM_VERSION` in Ghostty, and other supported terminals show a still. Use `--graphics static` or `ui.graphics = "static"` to keep images and avatars without motion. Use `--graphics kitty` to force Kitty support, including animation.
  - Animations are limited to 240 frames, 16 million pixels across frame updates and 8 MiB of terminal commands per GIF. Larger clips fall back to a still from a long pause near the beginning.
  - When a preview is available, `tg` prints it directly to terminal scrollback and skips the default pager. Explicit pagers, pipes, and `--graphics none` keep text output. Use `--no-pager` to see images if you set `PAGER`.
- **`ui.theme`** — Selects the color theme applied across terminal UI chrome, Markdown rendering, JSON highlighting, diffs, template output, and pipeline log streams:
  - **`default`** (default) — Built-in adaptive light/dark palette.
  - **Built-in Base16 presets** — Run `tg config themes` to list all curated built-in schemes (including Catppuccin, Dracula, Everforest, Gruvbox, Kanagawa, Nord, One Dark/Light, Rosé Pine, Solarized, and Tokyo Night).
  - **Custom theme files** — Drop any Base16 (or Base24) YAML or TOML scheme file into `$XDG_CONFIG_HOME/tg/themes/<name>.{yaml,yml,toml}` (overrides a built-in preset of the same name) and select it by name, or pass a file path directly (e.g. `ui.theme = "/path/to/scheme.yaml"`). Supports both Tinted Theming spec 0.11 (`palette: { base00..base0F }`) and legacy flat `base00`–`base0F` YAML files.
  - **`base16` / inline `[base16]` table** — Define `base00`–`base0F` directly under `[base16]` (or `[base16.palette]`) in `config.toml` with optional `name`, `author`, and `variant` (`dark` or `light`, inferred from `base00` luminance when omitted). An inline `[base16]` table activates automatically when `ui.theme` is unset; pass `--theme default` to bypass it temporarily or `ui.theme = "base16"` to select it explicitly.
- **`[colors]`** — Overrides semantic styles when colors are enabled (layered on top of `default` or the active Base16 theme). Each entry accepts either a color string (sets foreground) or a style table with any combination of `fg`, `bg`, `bold`, `dim`, `italic`, `underline`, `reverse`, and `strikethrough`.
  - **Color values:** `"default"`, `#RGB`, `#RRGGBB`, `ansi-color-0` through `ansi-color-255`, standard 16 ANSI color names (`black`, `red`, `green`, `yellow`, `blue`, `magenta`, `cyan`, `white`, with optional `bright ` prefix), or Base16 palette tokens (`base00`–`base0F`) when a Base16 theme is active.
  - **Supported keys:** built-in semantic keys (`heading`, `title`, `bold`, `identifier` (`id`), `muted` (`punct`), `subtle` (`rest`), `rule`, `accent` (`prefix`), `active`, `warning` (`warning heading`), `error` (`error heading`), `link` (`hyperlink`), `directory`, `commit` (`commit-hash`), `symlink`, `submodule`, `state open`, `state closed`, `state completed`, `state merged`, `state draft`, `status success`, `status failed`, `status timeout`, `status running`, `status pending`, `status blocked`, `status cancelled`, `json key`, `json string`, `json number`, `json bool`, `json null`, `json punct`, `diff header`, `diff hunk`, `diff added`, `diff removed`) as well as any custom space-separated label selector used with `label("...", expr)` in [Output Templates & Aliases](/cookbooks/templates/).

## Inspecting configuration

Use `tg config` to inspect the active config file path and effective settings:

```bash
# Print the resolved config file path
tg config path

# List explicitly configured settings with their origins
tg config list --show-origin

# List every setting, including built-in defaults
tg config list --include-defaults --show-origin

# Filter a dotted section (such as [ui] or [write])
tg config list ui --include-defaults --show-origin
tg config list write --include-defaults --show-origin

# Print one effective setting
tg config get appview
tg config get ui.color
tg config get ui.theme
tg config get write.retries

# List built-in and custom Base16 themes
tg config themes
```

Pass `--json` to `tg config list` or `tg config get` for structured output
including each setting's effective value, default value, source (`default`,
`config`, `git`, `env`, or `flag`), and origin. Pass `--json` to `tg config path`
for the resolved path, whether the file exists, and its source/origin. An empty
`knot` value means repository creation selects `knot1.tangled.sh` automatically
through the `tangled.org` proxy.

## Environment variables

| Variable                             | Config key                | Purpose                                                                                                          |
| ------------------------------------ | ------------------------- | ---------------------------------------------------------------------------------------------------------------- |
| `TG_CONFIG`                          | —                         | Path to primary config file                                                                                      |
| `TG_CONFIG_FILES`                    | —                         | OS path-list of additional TOML config files layered after `TG_*` variables                                      |
| `TG_CONFIG_ITEMS`                    | —                         | Newline-separated `KEY=VALUE` overrides layered after `--config-file`                                            |
| `TG_APPVIEW`                         | `appview`                 | Appview host URL                                                                                                 |
| `TG_WEB_URL`                         | `web-url`                 | Base URL for generated web links                                                                                 |
| `TG_ACCOUNT`                         | `account`                 | Account handle or DID                                                                                            |
| `TG_ACT_AS`                          | `act-as`                  | Organization handle or DID to act on behalf of                                                                   |
| `TG_READ_AUTH`                       | `read-auth`               | Bobbin read auth mode (`viewer`, `proxied`, `signed`, or `none`)                                                 |
| `TG_ANONYMOUS`                       | `anonymous`               | Read publicly without viewer auth (shorthand for `read-auth = "none"`)                                           |
| `TG_VIA`                             | `via`                     | Repository read source (`bobbin` or `knot`)                                                                      |
| `TG_JETSTREAM`                       | `jetstream`               | Jetstream WebSocket URL (empty string disables Jetstream in `pr watch`)                                          |
| `TG_FOSTER_KNOT`                     | `foster-knot`             | Foster knot origin for legacy social history reads                                                               |
| `TG_KNOT`                            | `knot`                    | Knot host for repo creation                                                                                      |
| `TG_SSH_PORT`                        | `ssh-port`                | SSH port for an explicitly selected Knot                                                                         |
| `TG_PROTOCOL`                        | `protocol`                | Clone URL protocol (`ssh` or `https`)                                                                            |
| `TG_REQUEST_TIMEOUT`                 | `request-timeout`         | Timeout for network requests and handle resolution                                                               |
| `TG_QUIET`                           | `quiet`                   | Silence status messages, warnings, and hints                                                                     |
| `TG_VERBOSE`                         | `verbose`                 | Graduated diagnostic logging level on stderr (`0`–`3` or boolean)                                                |
| `TG_DEBUG`                           | `debug`                   | Enable debug diagnostic logs on stderr (shorthand for `verbose = 2`)                                             |
| `TG_LOG`                             | `log`                     | Fine-grained diagnostic log filter (e.g. `app=debug,http=trace`)                                                 |
| `TG_WRITE_RETRIES`                   | `write.retries`           | Maximum attempts per write step (`1`–`10`; `1` disables retries)                                                 |
| `TG_WRITE_BACKOFF`                   | `write.backoff`           | Retry backoff strategy (`none`, `constant`, or `exponential`)                                                    |
| `TG_WRITE_RETRY_DELAY`               | `write.retry-delay`       | Initial retry delay (`250ms` or integer milliseconds such as `250`)                                              |
| `TG_WRITE_ON_ATTEST_FAILURE`         | `write.on-attest-failure` | Attestation failure policy (`defer`, `rollback`, or `keep`)                                                      |
| `TG_COLOR` / `TG_UI_COLOR`           | `ui.color`                | Color output mode (`auto`, `always`, or `never`)                                                                 |
| `TG_HYPERLINKS` / `TG_UI_HYPERLINKS` | `ui.hyperlinks`           | OSC 8 hyperlink mode (`auto`, `always`, or `never`)                                                              |
| `TG_GRAPHICS` / `TG_UI_GRAPHICS`     | `ui.graphics`             | Terminal graphics protocol for avatars and README images (`auto`, `kitty`, `static`, or `none`)                  |
| `TG_THEME` / `TG_UI_THEME`           | `ui.theme`                | Color theme (`default`, `base16`, built-in/custom Base16 name, or YAML/TOML scheme path)                         |
| `TG_UI_TEMPLATE`                     | `ui.template`             | Default output template (`default`, `json`, `markdown`, name, or expr)                                           |
| `TG_TEMPLATE`                        | `template`                | Fallback default output template when `TG_UI_TEMPLATE` is unset                                                  |
| `NO_COLOR`                           | —                         | When non-empty, disables colors under `ui.color = "auto"` and disables hyperlinks under `ui.hyperlinks = "auto"` |
| `TG_PAGER`                           | `pager`                   | Pager command for terminal output (`false`, `cat`, or empty to disable)                                          |
| `TG_DIFF_PAGER`                      | `diff-pager`              | Pager command for diff output (defaults to `pager`)                                                              |
| `TG_EDITOR`                          | `editor`                  | Editor command for composing drafts (overrides `VISUAL` and `EDITOR`)                                            |
| `TG_INTERACTIVE`                     | `interactive`             | Interactive mode (`auto`, `always`, or `never`)                                                                  |
| `PAGER`                              | `pager`                   | Standard fallback pager (lower precedence than `config.toml`)                                                    |
| `VISUAL`, `EDITOR`                   | `editor`                  | Standard fallback editor (lower precedence than `config.toml`)                                                   |

## Flags

| Flag                  | Purpose                                                                                        |
| --------------------- | ---------------------------------------------------------------------------------------------- |
| `--config`            | Path to primary config file                                                                    |
| `--config-file`       | Additional TOML config file layered after primary config (repeatable)                          |
| `--config-set`        | Per-command `KEY=VALUE` config override (repeatable)                                           |
| `--appview`           | Appview host URL (overrides config files, env vars, and `--config-set`)                        |
| `--web-url`           | Base URL for generated web links (overrides config files, env, `--config-set`)                 |
| `--account`           | Account handle or DID for this command                                                         |
| `--act-as`            | Organization handle or DID to act on behalf of for this command                                |
| `--read-auth`         | Bobbin read auth mode: `viewer`, `proxied`, `signed`, or `none`                                |
| `--anonymous`         | Read Bobbin publicly without viewer authentication (`--read-auth none`)                        |
| `--via`               | Repository read source: `bobbin` (default) or `knot`                                           |
| `--jetstream`         | Jetstream WebSocket URL (empty to force polling in `pr watch`)                                 |
| `--foster-knot`       | Foster knot origin for legacy social history reads                                             |
| `--request-timeout`   | Timeout for network requests and identity resolution (e.g. `60s`)                              |
| `--quiet`             | Silence status messages, warnings, and hints                                                   |
| `--verbose`           | Print redacted diagnostic logs to stderr; repeat or pass `=1..3`                               |
| `--debug`             | Enable debug diagnostic logs on stderr (shorthand for `--verbose=2`)                           |
| `--write-retries`     | Maximum attempts per write step (`1`–`10`; `1` disables retries)                               |
| `--write-backoff`     | Retry backoff strategy for writes: `none`, `constant`, or `exponential`                        |
| `--write-retry-delay` | Initial delay before retrying a write (e.g. `250ms`)                                           |
| `--on-attest-failure` | Action when write attestation fails after retries: `defer`, `rollback`, or `keep`              |
| `--color`             | When to colorize output: `auto`, `always`, or `never`                                          |
| `--hyperlinks`        | When to emit OSC 8 terminal hyperlinks: `auto`, `always`, or `never`                           |
| `--graphics`          | Terminal graphics protocol for avatars and README images: `auto`, `kitty`, `static`, or `none` |
| `--theme`             | Color theme: `default`, `base16`, built-in/custom Base16 name, or scheme path                  |
| `-T`, `--template`    | Output template: `default`, `json`, `markdown`, named template, or expr                        |
| `--pager`             | Pager command for terminal output (`false`, `cat`, or empty to disable)                        |
| `--diff-pager`        | Pager command for diff output (defaults to `pager`)                                            |
| `--no-pager`          | Disable output paging (overrides `pager` and `diff-pager`)                                     |
| `--editor`            | Editor command for composing drafts                                                            |
| `--interactive`       | Interactive mode: `auto`, `always`, or `never`                                                 |
| `--non-interactive`   | Disable interactive prompts and editor launches (`--interactive never`)                        |

## Repository creation host

Repository creation uses `knot1.tangled.sh` by default. Select another host with
`knot` in your config, `TG_KNOT`, or `tg repo create --knot`.

## Preferred Git remote

Inside a Git checkout, `tg` detects the Tangled repository from your Git
remotes, checking `origin` first. When a checkout has multiple Tangled remotes
(for example, a fork on `origin` and the canonical repository on `upstream`),
you can persist a preferred remote per checkout:

```bash
# Inspect the current preference and candidate Tangled remotes
tg repo set-default

# Persist a preferred remote for this checkout
tg repo set-default upstream

# Clear the persisted preference
tg repo set-default --unset
```

The choice is stored in local Git config (`.git/config`, which is shared across
linked worktrees) as `remote.<name>.tangled-resolved = base`, matching the
official `tangled` CLI. When set, repository auto-detection uses only that
remote (passing an explicit `handle/repo`, repository DID, or `--repo` flag
still overrides it).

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
