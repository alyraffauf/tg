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
tg repo tree aly.gg/tg --path internal/app --ref master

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

## Live Jetstream streaming

`tg stream` connects to Tangled's Jetstream firehose
(`wss://index.tangled.network` by default) with optional repository, actor,
ticket, collection, and cursor replay filters:

```bash
# Stream all org.tangled.* events as NDJSON
tg stream --json

# Replay and follow events for a repository since a timestamp
tg stream --repo aly.gg/tg --since 2026-12-13T00:00:00Z --limit 20 --json

# Follow a single issue or PR (ticket edits, patches, comments, reactions, attestations)
tg stream --repo aly.gg/tg --pr 114 --since 2026-12-13T00:00:00Z

# Stream events for one or more actors or custom collection prefixes
tg stream --actor aly.gg --collection 'org.tangled.graph.*'
```

Jetstream is public-only; `tg stream` rejects private repositories explicitly.
