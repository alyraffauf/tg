---
title: Inspecting & streaming Tangled
description: Browse remote Git trees and archives without cloning, query directly from Knots, inspect actors/knots/records, and stream Jetstream events.
---

## Remote Git reads without cloning

Inspect trees, commits, branches, and downloadable archives through Bobbin or
directly from a Knot without cloning. File contents (`repo blob` and `repo cat`)
require Bobbin:

```bash
# List a directory at any branch, tag, or commit OID
tg repo tree aly.gg/tg --path cmd/internal/app --ref master

# Print raw file contents (or use --json / --markdown for metadata)
tg repo blob go.mod aly.gg/tg
tg repo cat cmd/tg/main.go aly.gg/tg --ref master

# Inspect commit history (including Jujutsu Change-Id headers when present)
tg repo commits aly.gg/tg --path go.mod --limit 10

# List branches and default branch
tg repo branches aly.gg/tg

# Download a tar.gz or zip archive (or stream to stdout with --output -)
tg repo archive aly.gg/tg --ref master --format tar.gz --output tg.tar.gz
tg repo archive aly.gg/tg --ref master --output - | tar -tzf -
```

## Direct Knot mode (`--via knot`)

Pass `--via knot` (or `TG_VIA=knot`) with a bare repository DID (`did:plc:...`)
to resolve the repository via PLC directly to its Knot and bypass Bobbin
completely:

```bash
tg --via knot repo view did:plc:g5uweck3xar3m745g43giuhr
tg --via knot repo tree did:plc:g5uweck3xar3m745g43giuhr --path cmd
tg --via knot repo commits did:plc:g5uweck3xar3m745g43giuhr --limit 5
tg --via knot repo branches did:plc:g5uweck3xar3m745g43giuhr
tg --via knot repo archive did:plc:g5uweck3xar3m745g43giuhr --output repo.tar.gz
tg --via knot repo collaborators did:plc:g5uweck3xar3m745g43giuhr
tg --via knot label list did:plc:g5uweck3xar3m745g43giuhr
tg --via knot issue list did:plc:g5uweck3xar3m745g43giuhr --state open
tg --via knot pr view 114 -R did:plc:g5uweck3xar3m745g43giuhr
```

File blob reads (`repo blob`), ticket comments (`--comments`), and PR CI checks
(`--checks`) require Bobbin and return an explicit error under `--via knot`.

## Actors, knots, identities, and records

```bash
# Actor profile, monthly activity graph, handle typeahead, and latest ATProto commit
tg actor profile aly.gg
tg actor activity aly.gg --months 6
tg actor search aly --limit 10
tg actor latest-commit aly.gg/tg

# Knot metadata, health probe, and paginated member listing
tg knot info knot1.tangled.sh
tg knot members knot1.tangled.sh --limit 50

# Spindle metadata and health probe
tg pipeline spindle aly.gg/tg

# Classify any DID or handle as account, repo, knot, or spindle
tg identity did:plc:g5uweck3xar3m745g43giuhr
tg identity did:web:knot1.tangled.sh

# Inspect ATProto records (auto-routing repo DIDs to Knots and accounts to PDSes)
tg record get at://did:plc:g5uweck3xar3m745g43giuhr/org.tangled.repo.manifest/self
tg record list aly.gg org.tangled.repo.declaration --limit 25

# Inspect a Knot record's edit history and verify each editor's PDS attestation
tg record history at://did:plc:g5uweck3xar3m745g43giuhr/org.tangled.track.ticket/114 --values
```

## Generic appview XRPC calls (`tg api`)

Call Bobbin XRPC GET queries and unauthenticated POST procedures directly with `tg api` (alias `tg xrpc`):

```bash
# Unparameterized GET
tg api org.tangled.bobbin.getCoverage

# GET with repeatable query fields (repeat a key for array parameters)
tg api org.tangled.repo.listIssues -f subject=did:plc:g5uweck3xar3m745g43giuhr -f state=open -f limit=10
tg api org.tangled.repo.getReposByRepoDids -f dids=did:plc:g5uweck3xar3m745g43giuhr -f dids=did:plc:j5hmlfdrwkvtxm7cjmu7j2is

# Unauthenticated POST with JSON body fields (valid JSON values stay typed; other values become strings)
tg api -X post org.tangled.query.enrichResponse \
  -f xrpc=org.tangled.bobbin.getCoverage \
  -f enrich='[]'

# Wrap the response with HTTP status and content type metadata
tg api org.tangled.bobbin.getCoverage --json
```

GET requests honor `--read-auth` and `--anonymous`. POST requests are sent without viewer or service auth, so authenticated procedures (such as viewer-scoped enrichment or Pocket writes) require a dedicated command or authenticated client.

## Live Jetstream streaming

`tg stream` connects to Tangled's Jetstream firehose
(`wss://index.tangled.network` by default) with optional repository, actor,
ticket, collection, cursor replay, timeout, and reconnect controls:

```bash
# Stream all org.tangled.* events as compact NDJSON (or use --pretty for indented JSON)
tg stream --json
tg stream --pretty

# Replay and follow events for a repository since a timestamp
tg stream --repo aly.gg/tg --since 2026-12-13T00:00:00Z --limit 20 --json

# Follow a single issue or PR (ticket edits, patches, comments, reactions, attestations)
tg stream --repo aly.gg/tg --pr 114 --since 2026-12-13T00:00:00Z
tg stream --pr https://tangled.org/aly.gg/tg/pulls/114 --since 2026-12-13T00:00:00Z

# Filter by collection shorthands (refs, ticket, comment, reaction, artifact, patch)
# or full NSIDs / prefix.* patterns (repeatable or comma-separated)
tg stream --repo aly.gg/tg --collection refs,ticket --collection comment
tg stream --actor aly.gg --collection 'org.tangled.graph.*'

# Wait up to 30s for one event (exits with status 8 on timeout) without reconnecting on close
tg stream --repo aly.gg/tg --collection comment,reaction --limit 1 --timeout 30s --no-reconnect --pretty
```

Collection shorthands expand to their ATProto NSIDs:

- `refs` → `org.tangled.git.refs`
- `ticket` → `org.tangled.track.ticket`
- `comment` → `org.tangled.feed.comment`
- `reaction` → `org.tangled.feed.reaction`
- `artifact` → `org.tangled.repo.artifact`
- `patch` → `org.tangled.review.patch`

`--pretty` emits a stream of indented multiline JSON objects (with syntax
highlighting on interactive color terminals) and implies `--json`, so it cannot
be combined with `--markdown`. `--timeout` bounds how long `tg stream` waits for
the stream to finish (including repository resolution and handshake) and exits
with status `8` if the deadline elapses first. `--no-reconnect` exits
immediately when the server closes the connection instead of reconnecting with
backoff. When combined with `--issue` or `--pr`, `--collection` narrows the
subscription before ticket-scoped matching runs (for example,
`--pr 114 --collection refs` matches no events because `org.tangled.git.refs`
records are not ticket-scoped).

Jetstream is public-only; `tg stream` rejects private repositories explicitly.

## Opening resources in a browser

Open repositories, issues, pull requests, individual comments, or CI pipelines
on `tangled.org` with `--web` (`-w`) or `tg browse`:

```bash
# Open a repository, issue, pull request, or pipeline workflow directly
tg repo view aly.gg/tg --web
tg issue view 109 -R aly.gg/tg --web
tg pr view 123 -R aly.gg/tg --web
tg pipeline view 3n4vbepgd4m22 -R aly.gg/tg --web
tg pipeline view 3n4vbepgd4m22 -R aly.gg/tg --web --workflow test.yml

# Open any resource (including an individual comment) via tg browse
tg browse aly.gg/tg
tg browse aly.gg/tg --issue 109
tg browse aly.gg/tg --pr 123
tg browse aly.gg/tg --comment 3n45dvaryg4uu
tg browse --comment at://did:plc:g5uweck3xar3m745g43giuhr/org.tangled.feed.comment/3n45dvaryg4uu
tg browse aly.gg/tg --pipeline 3n4vbepgd4m22 --workflow test.yml

# Print the resolved URL instead of launching a browser (supports --json)
tg browse aly.gg/tg --comment 3n45dvaryg4uu --no-browser
tg browse aly.gg/tg --comment 3n45dvaryg4uu --no-browser --json
```

Comment links resolve the comment record on the repository's Knot and anchor to
`#comment-<rkey>` on its parent issue or pull request. Pipeline links open the
selected workflow (or the first workflow by default, falling back to
`/<owner>/<repo>/pipelines` when a pipeline has no workflows).
