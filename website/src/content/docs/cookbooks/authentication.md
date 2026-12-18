---
title: Authentication
description: OAuth and app-password login, multiple accounts, and keyring token storage.
---

`tg` authenticates against your atproto PDS. Log in interactively with OAuth:

```bash
tg auth login alice.example.com
```

To print the login URL without launching a browser (for example, to open it in a
specific browser profile or on another device), pass `--no-browser`:

```bash
tg auth login alice.example.com --no-browser
```

If `tg` signs you out after an upgrade because OAuth permissions changed, run
`tg auth login <handle>` again.

For headless use, pass an atproto app password as the second argument:

```bash
tg auth login alice.example.com xxxx-xxxx-xxxx-xxxx
```

To avoid exposing the app password in shell history, pass it on standard input:

```bash
printf '%s\n' "$ATPROTO_APP_PASSWORD" | tg auth login alice.example.com --password-stdin
```

If your PDS requires a two-factor authentication code (`AuthFactorTokenRequired`),
`tg` prompts for the code interactively. When using `--password-stdin` or non-interactive
scripts, pass it explicitly with `--auth-factor-token`:

```bash
printf '%s\n' "$ATPROTO_APP_PASSWORD" | tg auth login alice.example.com --password-stdin --auth-factor-token 123456
```

## Multiple accounts & organization delegation

Multiple accounts can be stored at once. Logging in adds or replaces that
account and selects it as the default unless you pass `--no-switch`:

```bash
tg auth login bob.example.com --no-switch
```

- `tg auth list` — list stored accounts (marking the active account and any checkout-pinned account)
- `tg auth switch <handle-or-did>` — select the default account
- `tg auth status` — show the active account (including whether it is pinned in this checkout, or the controller account when acting as an organization)
- `tg auth setup-git` — configure local Git HTTPS credentials and optionally pin an account to this checkout
- `tg auth logout` — remove the selected account (`--all` removes every account)

Use `--account <handle-or-did>` (or `TG_ACCOUNT`) for a one-command override of
the default or checkout-pinned account.

## HTTPS Git credentials & per-checkout account pinning

To push to a Tangled repository over HTTPS without managing SSH keys, run
`tg auth setup-git` inside the checkout:

```bash
tg auth setup-git
git push origin main
```

This writes `credential.https://<knot>.helper` and
`credential.https://<knot>.useHttpPath = true` in the repository's local Git
config (and also configures `https://tangled.org` for public repositories on
the default Knot or checkouts using hosted `https://tangled.org/...` remotes),
clearing any inherited credential helpers for those hosts and configuring
`!tg auth git-credential`. On each push, `tg` verifies the repository (using the
request path when pushing to non-default remotes) and requests a fresh
short-lived `org.tangled.git.receivePack` service-auth token from your PDS
without storing it. If your Tangled remote currently pushes over SSH, `tg`
prints a warning with the HTTPS `git remote set-url` command.

If you use multiple accounts, pass `--account` (or `TG_ACCOUNT`) to pin a
logged-in account to the current checkout:

```bash
cd ~/code/personal-project
tg auth setup-git --account alice.tngl.sh

cd ~/code/work-project
tg auth setup-git --account alice.work.example.com
```

This stores the account's canonical DID under `tangled.user` in the
repository's local Git config (shared with the official `tangled` CLI). Because
`tg` reads and writes `tangled.user` using Git's `--local` config, the pin is
shared across linked worktrees of the same clone. Subsequent `tg` commands and
HTTPS pushes automatically use the pinned account.

Account selection precedence (highest to lowest):

1. `--account` flag
2. `TG_ACCOUNT` environment variable
3. `.git/config` `tangled.user` (per-checkout pin)
4. `account` in `$XDG_CONFIG_HOME/tg/config.toml`
5. Active account selected by `tg auth login` or `tg auth switch`

To unpin an account from a checkout, run:

```bash
git config --local --unset tangled.user
```

If the checkout has no Tangled remote yet (or has multiple remotes), specify
the repository explicitly with `-R`/`--repo`:

```bash
tg auth setup-git --repo alice.example/project --account alice.example
```

To act on behalf of a stored organization account while remembering your personal
controller account:

```bash
# Persist organization delegation until you exit
tg auth act-as org.example.com
tg auth status
tg auth exit-org

# Or delegate for a single command
tg --act-as org.example.com repo list
```

Persistent `tg auth act-as` requires a keyring-backed controller account.

## Bobbin read authentication

When signed in, `tg` authenticates Bobbin appview reads according to `--read-auth`
(or `TG_READ_AUTH` / `read-auth` in `config.toml`):

- `viewer` (default) — exchanges a PDS service-auth token for a short-lived Bobbin viewer token (`X-Tangled-Viewer`)
- `proxied` — sends Bobbin reads through your PDS using `atproto-proxy`
- `signed` — sends direct Bobbin reads with a PDS-minted service-auth `Bearer` token
- `none` — reads publicly without viewer authentication (shorthand: `--anonymous` or `TG_ANONYMOUS=1`)

Use `--anonymous` when you want to verify public visibility or anonymous permissions
(`tg --anonymous repo permissions alice.example.com/project`) without logging out.

## Token storage

`tg` stores OAuth and app-password sessions in the system keyring: macOS
Keychain or the Secret Service on Linux (GNOME Keyring / KWallet). The keyring
unlocks with your login session, so no separate passphrase is needed.

The keyring is accessed on first use (not at startup), so authentication only
fails once you run a command that needs a session. On Linux this requires a
Secret Service provider to be running; on a headless system without a D-Bus
session bus (e.g. a server or container), install and start
`gnome-keyring-daemon` or `kwalletd`, or set `DBUS_SESSION_BUS_ADDRESS`.

### Insecure file storage (`--insecure`)

For OAuth login without a keyring, use `--insecure`:

```bash
tg auth login alice.example.com --insecure
```

If the browser cannot be opened, open the printed authorization URL on another
device. After authorizing, paste the full callback URL from the browser address
bar into the terminal. The callback page may fail to load on that device; copy
its URL anyway.

App-password login also supports `--insecure`:

```bash
tg auth login alice.example.com xxxx-xxxx-xxxx-xxxx --insecure
```

This stores one account in plaintext at `$XDG_DATA_HOME/tg/credentials.json`
(default `~/.local/share/tg/credentials.json`); logging in again overwrites it.
The directory and file are created with `0700` and `0600` permissions. Run
`tg auth dir` to print this directory path (or `tg auth dir --json` for the
directory, credentials file path, and default storage mode).

Use the keyring when available. `--insecure` stores OAuth tokens and signing
keys, or the app-password session, in plaintext. Later commands read the saved
credentials without requiring the flag. OAuth token refreshes update the same
file.

See the [command reference](/reference/commands/tg_auth/) for the full `tg auth`
subcommand list.
