---
title: Watch pull request activity
description: Stream discussion, record revisions, patch rounds, and CI changes.
---

These examples watch PR `4829` in `tangled.org/core`. Substitute your pull
request record key and repository, or pass a Tangled pull request URL or
`org.tangled.track.ticket` `at://` URI directly without `--repo`. Run the
watcher until you interrupt it:

```sh
tg pr watch 4829 --repo tangled.org/core
tg pr watch https://tangled.org/tangled.org/core/pulls/4829/latest
```

Add `--json` for one JSON event per line. Each event includes its type, source,
observation time, payload, stable ID, and a cursor that resumes after that event.
Source-provided edit times and actors appear when available. Delivery order is
observation order, not a global ordering across Knot, Bobbin, and Spindle.

```sh
tg pr watch 4829 --repo tangled.org/core --json
```

The initial snapshot discovers the ticket, patch rounds, comments on the ticket
and its rounds, and associated pipelines. `*.baseline` events establish the
latest authoritative record versions. For public repositories, subsequent
ticket, patch round, comment, reaction, and editor PDS attestation events stream
live over Jetstream (default `wss://index.tangled.network`; override with
`--jetstream` / `TG_JETSTREAM`, or set empty to force polling), while Spindle CI
status polls on `--interval`. Set `--jetstream` or `TG_JETSTREAM` before
starting a new watch session: sessions pin their initial Jetstream endpoint, so
resuming with `--cursor` under a different Jetstream URL falls back to polling
instead of connecting to the new endpoint (start without `--cursor` to switch
endpoints). Private repositories and Jetstream outages also fall back
automatically to Bobbin and Knot polling, where Knot history reads recover
edits, reverts, and authoritative removals of known records. `*.observed` events
report current-state changes when history is unavailable. Missing listing rows
never count as deletion.

The watcher continues after a PR closes or merges. It observes comments on old
rounds and active pipelines from earlier submissions. Pipeline association requires
the target repository and the PR URI; sharing a commit does not establish a match.
Spindle reports observed workflow changes. It does not supply every intermediate
transition, approver identity, or retry lineage. Read build output separately with
`tg pipeline logs`.

## Read bounded batches

Use `--batch` to return one JSON object with `events`, `cursor`, `stopReason`,
`errors`, and `coverage`. Continue with its cursor on the same machine:

```sh
tg pr watch 4829 --repo tangled.org/core --json --batch --timeout=20s --max-events=100

tg pr watch 4829 --repo tangled.org/core --json --batch --cursor='<returned cursor>'
```

`--interval` defaults to five seconds between collection passes. Pending journal
events are delivered before another pass. Timeout returns the current cursor even
if no new events arrive. `--max-bytes` bounds encoded event bytes, excluding result
metadata. If one event does not fit, `event_too_large` identifies it and leaves the
cursor before it. Retry with a larger limit, up to 16 MiB.

The `watch_pull_request` MCP tool uses this bounded mode. Pass its returned cursor
to the next call. The tool shortens its collection deadline when needed to leave
time for serialization before the MCP subprocess deadline.

## Resume and interpret coverage

Sessions keep an atomic journal and source checkpoints under
`$XDG_STATE_HOME/tg/pr-watch`, defaulting to `~/.local/state/tg/pr-watch`. Reusing a
cursor replays retained event IDs for public repositories, including during
repository lookup outages. For private repositories, resuming requires the same
signed-in account and verifies current repository access before returning saved
events. Consumers should deduplicate by ID. Sessions pin the repository endpoints and
require the same target and appview configuration when resuming — reuse the same
repository spelling and `--repo` flag (for example, do not start a session with
a web URL and resume it with an `at://` URI). An interrupted
response does not consume journal entries. A lost initial response
without a cursor requires starting another snapshot.

Sessions expire seven days after creation. Each retains at most 16 MiB, with
32 retained sessions per state directory. Capacity, expiration, cursor mismatch,
and concurrent use of the same session fail explicitly. Expired sessions are
cleaned up when a new session starts. Starting another session establishes a new
baseline; it does not carry the old journal forward.

`source.error` and `source.recovered` events describe source outages. The result's
`coverage` reports unavailable history, unconfigured CI, and partial scans of
large discussions or histories. A failed source retains its last good checkpoint.

Collection only runs while the CLI or MCP call is active. Knot history can recover
revisions of known hosted records between calls, but comments created and erased
before discovery can be missed. CI transitions between observations can also be
missed. During a Jetstream outage or on private repositories, polling fallback
cannot discover new reactions or attestations; live Jetstream streaming delivers
them for public repositories. Formal review verdicts and pipeline log
continuation remain outside `pr watch` coverage.

For general-purpose Jetstream streaming across arbitrary accounts, repositories,
collections, or issues, see [`tg stream`](/cookbooks/inspecting-and-streaming/#live-jetstream-streaming).
