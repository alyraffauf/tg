---
name: tg
description: Use the tg CLI for Tangled tasks, including repositories, remote Git reads, issues, pull requests, release artifacts, CI, actors, knots, records, and Jetstream streaming.
---

# tg

Use `tg` for Tangled operations. Consult `tg <command> --help` for other flags. Prefer boolean `--json` for structured results (or `--markdown` for raw Markdown). For scripts and non-interactive automation, pass `--non-interactive` (or set `TG_INTERACTIVE=never`) and `--no-pager` (structured output already bypasses the pager). Pass `--quiet` to suppress status messages and warnings, or `--verbose` (repeatable / `=1..3`), `--debug`, and `TG_LOG` for redacted diagnostic logs on stderr (`-v` and `--version` print the version; `-q` on list commands is `--query`).

Replace the example repository with the task's target (`handle/repo` or a bare repository DID `did:plc:...`). Replace `<key>` with an issue or PR record key (with optional leading `#`), a Tangled web URL (such as `https://tangled.org/aly.gg/tg/issues/122` or `https://tangled.org/aly.gg/tg/pulls/123/latest`), or an `org.tangled.track.ticket` `at://` URI. When passing a Tangled web URL or `at://` URI, `--repo` is optional (and conflicting `--repo` values are rejected). Web URLs identify the repository and record key from their path and always target the configured Tangled backend (`--appview` / `--via`).

## Find, inspect, and browse a repository

Search, inspect metadata/collaborators/permissions, or clone with these commands:

```bash
tg repo search 'project' --json
tg repo view alice.example.com/project --json
tg repo collaborators alice.example.com/project --json
tg repo collaborators add bob.example.com --repo alice.example.com/project --json
tg repo collaborators remove bob.example.com --repo alice.example.com/project --json
tg repo permissions alice.example.com/project --json
tg repo clone alice.example.com/project
cd project
```

Open repositories, issues, pull requests, individual comments, or pipelines in a browser with `--web` (on `repo view`, `issue view`, `pr view`, and `pipeline view [--workflow <id>]`) or `tg browse [--issue <key> | --pr <key> | --comment <key-or-at-uri> | --pipeline <id> [--workflow <id>]]`. Pass `--no-browser` (optionally with `--json`) to `tg browse` to resolve and print the canonical web URL without launching a browser.

Browse remote Git trees, files, commits, branches, and archives without cloning:

```bash
tg repo tree alice.example.com/project --path src --ref main --json
tg repo blob README.md alice.example.com/project --ref main
tg repo commits alice.example.com/project --path go.mod --limit 10 --json
tg repo branches alice.example.com/project --json
tg repo archive alice.example.com/project --ref main --format tar.gz --output /tmp/repo.tar.gz --json
```

Pass `--via knot` with a bare repository DID (`did:plc:...`) to read manifests, trees, commits, branches, archives, collaborators, labels, issues, and PRs directly from the Knot without Bobbin (`repo blob` requires Bobbin).

Manage repository label definitions (names, immutable keys, and optional hex background colors):

```bash
tg label list alice.example.com/project --json
tg label create 'needs review' --color a855f7 --json
tg label edit 'needs review' --name review --color 22c55e --json
tg label edit review --clear-color --json
tg label delete review --json
```

When creating a repository, set metadata, CI, or the default branch at creation time with `--website <url>`, repeatable `--topic <topic>`, `--spindle <host|did>`, and `--default-branch <name>`.

When editing a repository with `tg repo edit`, use `--topic` (repeatable) to replace all topics, `--no-topics` to remove all topics, or `--add-topic`/`--remove-topic` to update topics incrementally.

Run the repository-scoped recipes below inside a Git or Jujutsu (`jj`) checkout (tg detects the repository from remotes, honoring any preferred remote set via `tg repo set-default <remote>` or checking `origin` first), or supply the target explicitly:

- Persist, inspect, or unset a checkout's preferred Git remote: `tg repo set-default --json`, `tg repo set-default upstream --json`, `tg repo set-default --unset --json`.

- List/status/spindle commands take a positional target: `tg issue list alice.example.com/project --state open --json`, `tg pr list alice.example.com/project --json`, `tg pipeline status alice.example.com/project --json`.
- Single-item and write commands accept `--repo` (or resolve the repository directly from a Tangled web URL or `at://` URI): `tg pr view <key> --repo alice.example.com/project --json`, `tg issue view https://tangled.org/alice.example.com/project/issues/12 --json`, `tg issue create 'Title' --repo alice.example.com/project --body '...' --json`.

## Authenticate and control read auth

If the account is uncertain, check `tg auth status --json`. If login is needed, run `tg auth login <handle>` (pass `--no-browser` to print the OAuth URL without opening a browser, or `--no-switch` to keep the current default account). For password login with 2FA, pass `--auth-factor-token <code>` (or omit `--password-stdin` to answer the prompt).

- Select an existing login per command with `--account <handle-or-did>`.
- Act on behalf of an organization persistently with `tg auth act-as <handle-or-did>` and `tg auth exit-org` (requires a keyring-backed controller), or per command with `--act-as <handle-or-did>`.
- Control Bobbin read authentication with `--read-auth viewer|proxied|signed|none` or `--anonymous` (shorthand for `--read-auth none`).
- Inspect effective settings and paths with `tg config list --include-defaults --show-origin --json`, `tg config get <key> --json`, `tg config path --json`, and `tg auth dir --json`.

## Read, search, and file issues

List or search issues, then inspect a returned key (with `--comments` to include discussion):

```bash
tg issue list --state open --query 'oauth' --sort relevance --json
tg issue list --author alice.example.com --since 2026-01-01 --json
tg issue view <key> --comments --json
```

To file an issue, assign it, or comment on one (optionally replying to a parent comment with `--reply-to <rkey-or-uri>`), supply the text explicitly:

```bash
tg issue create 'Clone fails' --body 'Steps to reproduce...' --label bug --assign me --json
tg issue label <key> bug --remove wontfix --json
tg issue label <key> --clear documentation --json
tg issue assign <key> me alice.example.com --json
tg issue assign <key> --remove alice.example.com --json
tg issue assign <key> --clear --json
tg issue comment <key> --body 'Reproduced on Linux.' --reply-to <parent-key> --json
tg comment view <comment-key-uri-or-url> --json
tg comment edit <comment-key-uri-or-url> --body 'Updated note.' --attach shot.png --json
tg comment delete <comment-key-uri-or-url> --json
```

Labels accept exact names, definition keys, or definition AT-URIs across `create`, `edit`, `label`, and `list`.

For multiline create or comment bodies, use `--body-file <path>`. Pass a real file path. `--body-file -` reads a file named `-`. `tg comment edit` also supports `--revision <rev>` and `--unpin` for pull request comment commit pins.

To permanently delete an issue (owner or collaborator only; prefer `tg issue close` unless permanent removal is intended), pass `--yes` and optionally `--expected-cid <cid>`:

```bash
tg issue delete <key> --expected-cid <cid> --yes --json
```

To add or remove emoji reactions (`thumbs_up`, `thumbs_down`, `laugh`, `hooray`, `confused`, `heart`, `rocket`, `eyes`, or the emoji directly) on issues, pull requests, or comments:

```bash
tg reaction create rocket --on <key> --json
tg reaction create 👍 --on-comment <comment-key> --json
tg reaction delete <reaction-key-or-at-uri> --json
tg reaction delete rocket --on <key> --json
```

## Review, watch, and submit pull requests

Find a PR and inspect its patch, comments, and CI checks:

```bash
tg pr list --state open --json
tg pr view [key] --comments --checks --json
tg pr checks <key> --json
tg pr diff <key>
tg pr comment <key> --body 'Check this commit.' --revision HEAD --json
tg pr comment-pin <comment-key> --revision <sha-or-rev> --json
tg pr comment-pin <comment-key> --unpin --json
tg pr watch <key> --batch --timeout 20s --json
```

Omit `<key>` in `tg pr view` or `tg pr update` inside a Git or Jujutsu (`jj`) checkout to infer the open PR for the current branch or `jj` bookmark and checkout repository (pass `--source-repo` to override fork detection).

Push your source branch (or `jj git push --bookmark <name>`), write the description to `body.md`, then create the PR (or pass `--fill` to populate the title and body from the last commit on the source branch):

```bash
tg pr create --title 'Fix clone failure' --body-file body.md --label bugfix --assign me --json
tg pr create --fill --label bugfix --assign me --json
tg pr assign <key> alice.example.com --remove me --json
```

In a `jj` workspace, `tg pr create` detects the bookmark on `@` or its ancestors above the target branch (skipping stacked bookmarks that already have open PRs) and accepts `bookmark@remote` for `--base`. tg submits a published commit range. For forks, set `--repo` to the target and `--source-repo` to the fork. Fetch the target branch, then pass that remote-tracking branch as `--base`.

To submit revised commits, push first and run `tg pr update` (or `tg pr update <key>`). By default it submits the published tip of the PR's recorded source branch against the merge base with the target branch (including for forks). Override revisions with `--head <rev>` and `--base <rev>` (full commit hashes or local Git revisions), change the branch with `--source-branch <branch>`, and add a client-side pre-submit snapshot check with `--after <version>` (0-based latest observed patch version).

Issue edits, PR edits, `issue label`/`pr label`, `issue assign`/`pr assign`, PR updates, and PR deletes accept `--repo` (`handle/repo`, or a repository DID when using `--via knot`) or detect the repository from the checkout. For edits, use `--title`, `--body`, `--add-label`, `--remove-label`, or `--clear-labels`. Permanent PR deletion requires `--yes` (and `--force` for merged PRs) and owner or collaborator permissions: `tg pr delete <key> --yes --json` (pass `--expected-cid <cid>` to guard against concurrent edits).

Merge an open PR with a merge commit (default, previously rebase), `--squash`, or `--rebase`. Pass `--rebase` to preserve linear rebase merges. Merge and squash commits accept `-m`/`--message` (pass `-` to read from stdin) and `--author "Name <email>"`:

```bash
tg pr merge <key> --squash -m 'Add feature' --author 'Alice <alice@example.com>' --json
tg pr merge <key> --rebase --json
```

## Manage release artifacts

List, upload, or delete tag release artifacts (each file must be a non-empty regular file up to 50 MiB):

```bash
tg artifact list --tag v1.2.0 --json
tg artifact upload --tag v1.2.0 dist/app-linux.tar.gz dist/app-linux.tar.gz.sha256 --json
tg artifact upload --tag v1.2.0 --name app-v1.2.0.tar.gz dist/build.tar.gz --json
tg artifact delete --tag v1.2.0 app-v1.2.0.tar.gz --json
tg artifact delete <key-or-at-uri> --json
```

`--name` overrides the artifact filename when uploading a single file. Pass `--via knot` with a repository DID to list artifacts directly from the Knot.

## Inspect CI and Spindles

Filter pipelines, batch-check commits, inspect the configured Spindle, stream logs, trigger manual runs, or manage CI secrets:

```bash
tg pipeline list --revision HEAD --trigger push --limit 10 --json
tg pipeline list --commit <40-char-sha> --json
tg pipeline status --branch main --json
tg pipeline status --commit <sha1> --commit <sha2> --json
tg pipeline status --exit-status
tg pipeline status --commit <sha1> --commit <sha2> --exit-status
tg pipeline spindle --json
tg pipeline view <id> --json
tg pipeline logs <id> --json
tg pipeline logs <id> --exit-status
tg pipeline trigger <revision> --ref main -w deploy.yml -i ENVIRONMENT=staging --json
tg pipeline retry <id> --failed --json
tg secret list --json
tg secret delete DEPLOY_TOKEN --json
```

Parse logs as one JSON event per line. Without an ID, logs select the default branch's latest pipeline. Without `--branch`, `tg pipeline status` checks the checked-out Git branch or nearest `jj` bookmark above the default branch in a local checkout and falls back to the repository's default branch (or uses the default branch when a repository is passed explicitly). Both `tg pipeline status` and `tg pipeline logs` exit 0 by default; pass `--exit-status` (in branch or `--commit` mode) to exit with status 1 when a pipeline or any selected workflow did not succeed.

`tg secret list` returns secret keys and metadata only (never values) and requires owner or collaborator auth. To add a secret without placing its value on the command line, pipe stdin (`printf '%s\n' "$TOKEN" | tg secret add DEPLOY_TOKEN`, which strips one trailing newline) or run `tg secret add DEPLOY_TOKEN` in a terminal for a hidden prompt. Secrets are immutable: delete and add again to rotate.

## Inspect actors, knots, identities, records, and live streams

```bash
tg actor profile alice.example.com --json
tg actor activity alice.example.com --months 6 --json
tg actor search ali --limit 10 --json
tg actor latest-commit alice.example.com/project --json

tg knot info knot1.tangled.sh --json
tg knot members knot1.tangled.sh --limit 50 --json
tg identity did:plc:example --json

tg record get at://did:plc:example/org.tangled.repo.manifest/self --json
tg record list alice.example.com org.tangled.repo.declaration --limit 50 --json
tg record history at://did:plc:example/org.tangled.track.ticket/1 --values --json

tg api org.tangled.bobbin.getCoverage
tg api org.tangled.repo.listIssues -f subject=did:plc:example -f state=open -f limit=10
tg api -X post org.tangled.query.enrichResponse -f xrpc=org.tangled.bobbin.getCoverage -f enrich='[]'

tg stream --repo alice.example.com/project --pr <key> --since 2026-12-01T00:00:00Z --limit 20 --json
tg stream --repo alice.example.com/project --collection refs,ticket,comment --timeout 30s --no-reconnect --pretty
```

`tg api` prints the raw JSON response by default (or a structured metadata envelope with `--json`). Repeatable `-f key=value` sends query parameters on GET and builds a JSON object on POST (parsing JSON literals like numbers, booleans, arrays, and objects, and encoding other values as strings). GET follows `--read-auth` / `--anonymous`; POST is unauthenticated (procedures requiring viewer or service auth need a dedicated command).

`tg stream --collection` accepts shorthands (`refs`, `ticket`, `comment`, `reaction`, `artifact`, `patch`), full NSIDs, or `prefix.*` patterns (repeatable or comma-separated). `--timeout` exits with status 8 if the stream does not finish in time; `--no-reconnect` exits when the connection closes; `--pretty` prints indented JSON (and implies `--json`).

If a write loses its connection, inspect remote state before retrying. The server may have accepted the request.
