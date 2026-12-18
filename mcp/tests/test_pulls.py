"""Pulls behavior through the MCP protocol."""

import json
from pathlib import Path
from typing import Any

import pytest
from fastmcp import Client
from fastmcp.exceptions import ToolError

from tests.conftest import FakeTG


async def test_create_pull_request_passes_labels(
    client: Client, fake_tg: FakeTG, tmp_path: Path
) -> None:
    fake_tg.configure(
        stdout='{"patchStatus":"submitted","uri":"at://example/1","title":"PR","base":"main","head":"feat"}'
    )
    await client.call_tool(
        "create_pull_request",
        {
            "repo": "alice.example/repo",
            "working_directory": str(tmp_path),
            "title": "PR",
            "labels": ["needs, review", "area-cli"],
        },
    )
    assert fake_tg.requests[0]["arguments"] == [
        "--json",
        "pr",
        "create",
        "--repo=alice.example/repo",
        "--title=PR",
        "--label=needs, review",
        "--label=area-cli",
    ]
    await client.call_tool(
        "create_pull_request",
        {
            "repo": "alice.example/repo",
            "working_directory": str(tmp_path),
            "fill": True,
            "labels": ["needs, review", "area-cli"],
        },
    )
    assert fake_tg.requests[1]["arguments"] == [
        "--json",
        "pr",
        "create",
        "--repo=alice.example/repo",
        "--label=needs, review",
        "--label=area-cli",
        "--fill",
    ]


async def test_update_pull_request_supports_after_source_branch_and_full_shas(
    client: Client, fake_tg: FakeTG
) -> None:
    fake_tg.configure(
        stdout='{"rkey":"key","uri":"at://example/p1","cid":"bafy","version":1}'
    )
    base_sha = "a" * 40
    head_sha = "b" * 64
    result = await client.call_tool(
        "update_pull_request",
        {
            "repo": "alice.example/repo",
            "rkey": "key",
            "base": base_sha,
            "head": head_sha,
            "source_repo": "bob.example/fork",
            "source_branch": "fix-crash",
            "after": 0,
        },
    )
    assert result.structured_content is not None
    assert result.structured_content["version"] == 1
    assert fake_tg.requests[0]["arguments"] == [
        "--json",
        "pr",
        "update",
        "--repo=alice.example/repo",
        f"--base={base_sha}",
        f"--head={head_sha}",
        "--source-repo=bob.example/fork",
        "--source-branch=fix-crash",
        "--after=0",
        "--",
        "key",
    ]


async def test_update_pull_request_without_working_directory_allows_published_tip(
    client: Client, fake_tg: FakeTG
) -> None:
    fake_tg.configure(stdout='{"rkey":"key","uri":"at://example/p1","version":2}')
    await client.call_tool(
        "update_pull_request",
        {
            "repo": "alice.example/repo",
            "rkey": "key",
            "source_branch": "fix-crash",
            "after": 1,
        },
    )
    assert fake_tg.requests[0]["arguments"] == [
        "--json",
        "pr",
        "update",
        "--repo=alice.example/repo",
        "--source-branch=fix-crash",
        "--after=1",
        "--",
        "key",
    ]


@pytest.mark.parametrize(
    "extra",
    [
        {"head": "HEAD"},
        {"base": "HEAD~1"},
    ],
)
async def test_update_pull_request_requires_working_directory_for_local_revisions(
    client: Client, fake_tg: FakeTG, extra: dict[str, Any]
) -> None:
    with pytest.raises(ToolError, match="working_directory"):
        await client.call_tool(
            "update_pull_request",
            {"repo": "alice.example/repo", "rkey": "key", **extra},
        )
    assert fake_tg.requests == []


@pytest.mark.parametrize("bad_after", [-1, False, True, "0"])
async def test_update_pull_request_rejects_invalid_after(
    client: Client, fake_tg: FakeTG, bad_after: Any
) -> None:
    with pytest.raises(ToolError):
        await client.call_tool(
            "update_pull_request",
            {"repo": "alice.example/repo", "rkey": "key", "after": bad_after},
        )
    assert fake_tg.requests == []


async def test_update_pull_request_requires_version_in_cli_output(
    client: Client, fake_tg: FakeTG
) -> None:
    fake_tg.configure(stdout='{"rkey":"key","uri":"at://example/p1"}')
    with pytest.raises(ToolError, match="did not match PRUpdateResult"):
        await client.call_tool(
            "update_pull_request",
            {"repo": "alice.example/repo", "rkey": "key"},
        )


async def test_update_pull_request_omits_rkey_to_infer_branch(
    client: Client, fake_tg: FakeTG, tmp_path: Path
) -> None:
    fake_tg.configure(
        stdout='{"rkey":"42","uri":"at://example/p1","cid":"bafy","version":1}'
    )
    result = await client.call_tool(
        "update_pull_request",
        {
            "repo": "upstream.example/repo",
            "working_directory": str(tmp_path),
            "source_repo": "alice.example/repo",
            "base": "upstream/main",
        },
    )
    assert result.structured_content is not None
    assert result.structured_content["rkey"] == "42"
    assert fake_tg.requests[0]["cwd"] == str(tmp_path)
    assert fake_tg.requests[0]["arguments"] == [
        "--json",
        "pr",
        "update",
        "--repo=upstream.example/repo",
        "--base=upstream/main",
        "--source-repo=alice.example/repo",
    ]


async def test_update_pull_request_without_rkey_requires_working_directory(
    client: Client, fake_tg: FakeTG
) -> None:
    with pytest.raises(ToolError, match="working_directory"):
        await client.call_tool(
            "update_pull_request",
            {"repo": "alice.example/repo"},
        )
    assert fake_tg.requests == []


async def test_view_pull_request_infers_branch_from_working_directory(
    client: Client, fake_tg: FakeTG, tmp_path: Path
) -> None:
    fake_tg.configure(
        stdout=json.dumps(
            {
                "rkey": "42",
                "title": "Inferred PR",
                "state": "open",
                "author": {"did": "did:plc:alice", "handle": "alice.example"},
                "createdAt": "2026-01-01T00:00:00Z",
                "sourceBranch": "feature",
                "targetBranch": "main",
            }
        )
    )
    result = await client.call_tool(
        "view_pull_request",
        {
            "repo": "upstream.example/repo",
            "working_directory": str(tmp_path),
            "source_repo": "alice.example/repo",
            "comments": True,
            "checks": True,
        },
    )
    assert result.structured_content is not None
    assert result.structured_content["rkey"] == "42"
    assert fake_tg.requests[0]["cwd"] == str(tmp_path)
    assert fake_tg.requests[0]["arguments"] == [
        "--json",
        "pr",
        "view",
        "--repo",
        "upstream.example/repo",
        "--source-repo=alice.example/repo",
        "--comments",
        "--checks",
    ]


async def test_view_pull_request_without_rkey_requires_working_directory(
    client: Client, fake_tg: FakeTG
) -> None:
    with pytest.raises(ToolError, match="working_directory"):
        await client.call_tool(
            "view_pull_request",
            {"repo": "alice.example/repo"},
        )
    assert fake_tg.requests == []


async def test_delete_pull_request_confirms_and_forwards_safeguards(
    client: Client, fake_tg: FakeTG
) -> None:
    uri = "at://did:plc:repo/org.tangled.track.ticket/key"
    fake_tg.configure(stdout=json.dumps({"rkey": "key", "uri": uri}))
    result = await client.call_tool(
        "delete_pull_request",
        {"repo": "alice.example/repo", "rkey": "key"},
    )
    assert result.structured_content == {"rkey": "key", "uri": uri, "warnings": []}
    assert fake_tg.requests[0]["arguments"] == [
        "--json",
        "pr",
        "delete",
        "--yes",
        "--repo",
        "alice.example/repo",
        "--",
        "key",
    ]

    fake_tg.configure(
        stdout=json.dumps(
            {
                "rkey": "key",
                "uri": uri,
                "warnings": ["Bobbin has not confirmed indexing"],
            }
        )
    )
    result = await client.call_tool(
        "delete_pull_request",
        {
            "repo": "alice.example/repo",
            "rkey": "key",
            "expected_cid": "bafycid",
            "force": True,
        },
    )
    assert result.structured_content == {
        "rkey": "key",
        "uri": uri,
        "warnings": ["Bobbin has not confirmed indexing"],
    }
    assert fake_tg.requests[1]["arguments"] == [
        "--json",
        "pr",
        "delete",
        "--yes",
        "--repo",
        "alice.example/repo",
        "--expected-cid=bafycid",
        "--force",
        "--",
        "key",
    ]

    for blank in ("", "   "):
        with pytest.raises(ToolError):
            await client.call_tool(
                "delete_pull_request",
                {"repo": "alice.example/repo", "rkey": "key", "expected_cid": blank},
            )
    assert len(fake_tg.requests) == 2


async def test_partial_merge_is_success_with_warning(
    client: Client, fake_tg: FakeTG
) -> None:
    payload = {
        "rkey": "key",
        "style": "merge",
        "merged": True,
        "statusRecorded": False,
        "warnings": ["status write failed"],
    }
    fake_tg.configure(stdout=json.dumps(payload))
    result = await client.call_tool(
        "merge_pull_request", {"repo": "alice.example/repo", "rkey": "key"}
    )
    assert result.structured_content == payload
    assert len(fake_tg.requests) == 1


@pytest.mark.parametrize(
    "arguments, expected_args, expected_stdin",
    [
        (
            {"repo": "alice.example/repo", "rkey": "key", "style": "merge"},
            [
                "--json",
                "pr",
                "merge",
                "--repo",
                "alice.example/repo",
                "--merge",
                "--",
                "key",
            ],
            "",
        ),
        (
            {
                "repo": "alice.example/repo",
                "rkey": "key",
                "style": "squash",
                "message": "Squash title\n\nDetails",
                "author": "Alice <alice@example.com>",
            },
            [
                "--json",
                "pr",
                "merge",
                "--repo",
                "alice.example/repo",
                "--squash",
                "--message=-",
                "--author=Alice <alice@example.com>",
                "--",
                "key",
            ],
            "Squash title\n\nDetails",
        ),
        (
            {"repo": "alice.example/repo", "rkey": "key", "style": "rebase"},
            [
                "--json",
                "pr",
                "merge",
                "--repo",
                "alice.example/repo",
                "--rebase",
                "--",
                "key",
            ],
            "",
        ),
        (
            {
                "repo": "alice.example/repo",
                "rkey": "key",
                "style": "squash",
                "message": "-",
            },
            [
                "--json",
                "pr",
                "merge",
                "--repo",
                "alice.example/repo",
                "--squash",
                "--message=-",
                "--",
                "key",
            ],
            "-",
        ),
        (
            {
                "repo": "alice.example/repo",
                "rkey": "key",
                "style": "merge",
                "message": "x" * 70_000,
            },
            [
                "--json",
                "pr",
                "merge",
                "--repo",
                "alice.example/repo",
                "--merge",
                "--message=-",
                "--",
                "key",
            ],
            "x" * 70_000,
        ),
    ],
)
async def test_merge_pull_request_styles_and_options(
    client: Client,
    fake_tg: FakeTG,
    arguments: dict[str, Any],
    expected_args: list[str],
    expected_stdin: str,
) -> None:
    payload = {
        "rkey": "key",
        "style": arguments.get("style", "merge"),
        "merged": True,
        "statusRecorded": True,
        "warnings": [],
    }
    fake_tg.configure(stdout=json.dumps(payload))
    result = await client.call_tool("merge_pull_request", arguments)
    assert result.structured_content == payload
    assert fake_tg.requests[0]["arguments"] == expected_args
    assert fake_tg.requests[0]["stdin"] == expected_stdin


@pytest.mark.parametrize(
    "arguments",
    [
        {"repo": "alice.example/repo", "rkey": "key", "style": "fast-forward"},
        {
            "repo": "alice.example/repo",
            "rkey": "key",
            "style": "rebase",
            "message": "Custom",
        },
        {
            "repo": "alice.example/repo",
            "rkey": "key",
            "style": "rebase",
            "author": "Alice <alice@example.com>",
        },
        {
            "repo": "alice.example/repo",
            "rkey": "key",
            "style": "squash",
            "author": "not-an-author",
        },
        {
            "repo": "alice.example/repo",
            "rkey": "key",
            "style": "merge",
            "message": "bad\x00msg",
        },
    ],
)
async def test_merge_pull_request_invalid_options_do_not_launch_tg(
    client: Client, fake_tg: FakeTG, arguments: dict[str, Any]
) -> None:
    with pytest.raises(ToolError):
        await client.call_tool("merge_pull_request", arguments)
    assert not fake_tg.requests


async def test_record_manual_merge_updates_status(
    client: Client, fake_tg: FakeTG
) -> None:
    fake_tg.configure(
        stdout=json.dumps(
            {
                "rkey": "key",
                "state": "merged",
                "uri": "at://example",
                "cid": "cid",
                "warnings": ["attestation pending"],
            }
        )
    )
    result = await client.call_tool(
        "mark_pull_request_merged",
        {
            "repo": "alice.example/repo",
            "rkey": "key",
            "expected_cid": "expected",
        },
    )
    assert not result.is_error
    assert result.structured_content == {
        "rkey": "key",
        "state": "merged",
        "uri": "at://example",
        "cid": "cid",
        "warnings": ["attestation pending"],
    }
    assert fake_tg.requests[0]["arguments"] == [
        "--json",
        "pr",
        "mark-merged",
        "--repo",
        "alice.example/repo",
        "--expected-cid=expected",
        "--",
        "key",
    ]


async def test_watch_pull_request_preserves_cursor_events_and_limits(
    client: Client, fake_tg: FakeTG
) -> None:
    event = {
        "version": 1,
        "id": "session:1",
        "type": "ticket.updated",
        "pr": "at://repo/ticket/99",
        "source": "knot",
        "observedAt": "2026-11-24T00:00:00Z",
        "actor": "did:plc:editor",
        "data": {"changeId": "change", "value": {"state": "closed"}},
        "cursor": "next",
    }
    fake_tg.configure(
        stdout=json.dumps(
            {
                "events": [event],
                "cursor": "next",
                "stopReason": "event_limit",
                "errors": [],
                "coverage": {"spindle": "unconfigured"},
            }
        )
    )
    result = await client.call_tool(
        "watch_pull_request",
        {
            "repo": "alice.example/repo",
            "rkey": "99",
            "cursor": "previous",
            "timeout_seconds": 1,
            "max_events": 1,
            "max_bytes": 10000,
        },
    )
    assert result.structured_content is not None
    assert result.structured_content["events"][0]["data"] == event["data"]
    assert result.structured_content["cursor"] == "next"
    assert result.structured_content["stopReason"] == "event_limit"
    arguments = fake_tg.requests[0]["arguments"]
    assert arguments == [
        "--json",
        "pr",
        "watch",
        "--batch",
        "--repo=alice.example/repo",
        "--cursor=previous",
        "--timeout=1000000000ns",
        "--max-events=1",
        "--max-bytes=10000",
        "--",
        "99",
    ]


@pytest.mark.parametrize("seconds,nanoseconds", [(0.00001, 10000), (1e-9, 1)])
async def test_watch_timeout_uses_go_nanoseconds_and_supports_large_batches(
    client: Client, fake_tg: FakeTG, seconds: float, nanoseconds: int
) -> None:
    fake_tg.configure(
        stdout=json.dumps(
            {
                "events": [],
                "cursor": "retained",
                "stopReason": "timeout",
                "errors": [],
                "coverage": {},
            }
        )
    )
    result = await client.call_tool(
        "watch_pull_request",
        {
            "repo": "alice.example/repo",
            "rkey": "99",
            "cursor": "retained",
            "timeout_seconds": seconds,
            "max_bytes": 16777216,
        },
    )
    assert result.structured_content is not None
    assert result.structured_content["cursor"] == "retained"
    arguments = fake_tg.requests[0]["arguments"]
    assert f"--timeout={nanoseconds}ns" in arguments
    assert "--max-bytes=16777216" in arguments


async def test_pr_comment_pin_tools(client: Client, fake_tg: FakeTG) -> None:
    sha1 = "a" * 40
    sha2 = "b" * 40
    fake_tg.configure(
        stdout=json.dumps(
            {
                "rkey": "7",
                "title": "Pinned PR",
                "state": "open",
                "author": {"did": "did:plc:alice", "handle": "alice.example"},
                "createdAt": "2026-01-01T00:00:00Z",
                "comments": [
                    {
                        "rkey": "c1",
                        "uri": "at://did:plc:repo/org.tangled.feed.comment/c1",
                        "author": {"did": "did:plc:bob", "handle": "bob.example"},
                        "body": "Pinned note",
                        "commit": {
                            "repo": "did:plc:repo",
                            "oid": sha1,
                            "change": "qpvuntsmwlqt",
                        },
                        "createdAt": "2026-01-02T00:00:00Z",
                    }
                ],
            }
        )
    )
    viewed = await client.call_tool(
        "view_pull_request",
        {"repo": "alice.example/repo", "rkey": "7", "comments": True},
    )
    assert viewed.structured_content is not None
    assert viewed.structured_content["comments"][0]["commit"] == {
        "repo": "did:plc:repo",
        "oid": sha1,
        "change": "qpvuntsmwlqt",
    }

    fake_tg.configure(
        stdout=json.dumps(
            {
                "rkey": "c2",
                "uri": "at://did:plc:repo/org.tangled.feed.comment/c2",
            }
        )
    )
    await client.call_tool(
        "comment_on_pull_request",
        {
            "repo": "alice.example/repo",
            "rkey": "7",
            "body": "Pinned comment",
            "commit": sha1,
        },
    )
    assert fake_tg.requests[1]["arguments"] == [
        "--json",
        "pr",
        "comment",
        "--repo",
        "alice.example/repo",
        "--body=Pinned comment",
        f"--revision={sha1}",
        "--",
        "7",
    ]

    fake_tg.configure(
        stdout=json.dumps(
            {
                "rkey": "c2",
                "uri": "at://did:plc:repo/org.tangled.feed.comment/c2",
                "cid": "bafynew",
            }
        )
    )
    pinned = await client.call_tool(
        "pin_pull_request_comment",
        {
            "repo": "alice.example/repo",
            "rkey": "c2",
            "commit": sha2,
            "expected_cid": "bafyold",
        },
    )
    assert pinned.structured_content == {
        "rkey": "c2",
        "uri": "at://did:plc:repo/org.tangled.feed.comment/c2",
        "cid": "bafynew",
        "warnings": [],
    }
    assert fake_tg.requests[2]["arguments"] == [
        "--json",
        "pr",
        "comment-pin",
        "--repo",
        "alice.example/repo",
        "--expected-cid=bafyold",
        f"--revision={sha2}",
        "--",
        "c2",
    ]

    await client.call_tool(
        "pin_pull_request_comment",
        {"repo": "alice.example/repo", "rkey": "c2", "unpin": True},
    )
    assert fake_tg.requests[3]["arguments"] == [
        "--json",
        "pr",
        "comment-pin",
        "--repo",
        "alice.example/repo",
        "--unpin",
        "--",
        "c2",
    ]

    with pytest.raises(ToolError, match="commit or unpin"):
        await client.call_tool(
            "pin_pull_request_comment",
            {"repo": "alice.example/repo", "rkey": "c2"},
        )
    with pytest.raises(ToolError, match="not both"):
        await client.call_tool(
            "pin_pull_request_comment",
            {
                "repo": "alice.example/repo",
                "rkey": "c2",
                "commit": sha1,
                "unpin": True,
            },
        )


async def test_create_pull_request_fill(
    client: Client, fake_tg: FakeTG, tmp_path: Path
) -> None:
    response = json.dumps(
        {
            "uri": "at://did:plc:repo/org.tangled.track.ticket/key",
            "cid": "bafy123",
            "title": "From commit",
            "base": "main",
            "head": "feature",
            "patchStatus": "submitted",
        }
    )
    fake_tg.configure(stdout=response)
    result = await client.call_tool(
        "create_pull_request",
        {
            "repo": "alice.example/repo",
            "working_directory": str(tmp_path),
            "fill": True,
        },
    )
    assert result.structured_content is not None
    assert result.structured_content["title"] == "From commit"
    assert fake_tg.requests[0]["arguments"] == [
        "--json",
        "pr",
        "create",
        "--repo=alice.example/repo",
        "--fill",
    ]
    assert fake_tg.requests[0]["cwd"] == str(tmp_path)

    fake_tg.configure(stdout=response)
    await client.call_tool(
        "create_pull_request",
        {
            "repo": "alice.example/repo",
            "working_directory": str(tmp_path),
            "fill": True,
            "title": "Override title",
        },
    )
    assert fake_tg.requests[1]["arguments"] == [
        "--json",
        "pr",
        "create",
        "--repo=alice.example/repo",
        "--title=Override title",
        "--fill",
    ]

    fake_tg.configure(stdout=response)
    await client.call_tool(
        "create_pull_request",
        {
            "repo": "alice.example/repo",
            "working_directory": str(tmp_path),
            "fill": True,
            "body": "",
        },
    )
    assert fake_tg.requests[2]["arguments"] == [
        "--json",
        "pr",
        "create",
        "--repo=alice.example/repo",
        "--body=",
        "--fill",
    ]

    with pytest.raises(ToolError, match="Provide title, or set fill=True"):
        await client.call_tool(
            "create_pull_request",
            {
                "repo": "alice.example/repo",
                "working_directory": str(tmp_path),
            },
        )
    assert len(fake_tg.requests) == 3


async def test_create_issue_and_pr_pass_repeatable_attachments(
    client: Client, fake_tg: FakeTG, tmp_path: Path
) -> None:
    fake_tg.configure(stdout='{"rkey":"key","uri":"at://example/issue"}')
    await client.call_tool(
        "create_issue",
        {
            "repo": "alice.example/repo",
            "title": "Bug",
            "body": "See media",
            "attachments": ["/tmp/shot,1.png", "/tmp/demo.mp4"],
        },
    )
    assert fake_tg.requests[0]["arguments"] == [
        "--json",
        "issue",
        "create",
        "--repo",
        "alice.example/repo",
        "--body=See media",
        "--attach=/tmp/shot,1.png",
        "--attach=/tmp/demo.mp4",
        "--",
        "Bug",
    ]

    fake_tg.configure(
        stdout=json.dumps(
            {
                "patchStatus": "submitted",
                "uri": "at://example/pr",
                "title": "Fix",
                "base": "main",
                "head": "feat",
            }
        )
    )
    await client.call_tool(
        "create_pull_request",
        {
            "repo": "alice.example/repo",
            "working_directory": str(tmp_path),
            "title": "Fix",
            "attachments": ["/tmp/before.png", "/tmp/clip.mp4"],
        },
    )
    assert fake_tg.requests[1]["arguments"] == [
        "--json",
        "pr",
        "create",
        "--repo=alice.example/repo",
        "--title=Fix",
        "--attach=/tmp/before.png",
        "--attach=/tmp/clip.mp4",
    ]

    fake_tg.configure(
        stdout=json.dumps(
            {
                "patchStatus": "submitted",
                "uri": "at://example/pr-fill",
                "title": "From commit",
                "base": "main",
                "head": "feat",
            }
        )
    )
    await client.call_tool(
        "create_pull_request",
        {
            "repo": "alice.example/repo",
            "working_directory": str(tmp_path),
            "fill": True,
            "attachments": ["/tmp/before.png", "/tmp/clip.mp4"],
        },
    )
    assert fake_tg.requests[2]["arguments"] == [
        "--json",
        "pr",
        "create",
        "--repo=alice.example/repo",
        "--attach=/tmp/before.png",
        "--attach=/tmp/clip.mp4",
        "--fill",
    ]


async def test_comment_on_pull_request_commit_pin_with_attachments(
    client: Client, fake_tg: FakeTG
) -> None:
    sha = "0123456789abcdef0123456789abcdef01234567"
    fake_tg.configure(
        stdout=json.dumps(
            {
                "rkey": "c3",
                "uri": "at://did:plc:repo/org.tangled.feed.comment/c3",
            }
        )
    )
    await client.call_tool(
        "comment_on_pull_request",
        {
            "repo": "alice.example/repo",
            "rkey": "key",
            "commit": sha,
            "attachments": ["/tmp/shot.png", "/tmp/repro.mp4"],
        },
    )
    assert fake_tg.requests[0]["arguments"] == [
        "--json",
        "pr",
        "comment",
        "--repo",
        "alice.example/repo",
        "--attach=/tmp/shot.png",
        "--attach=/tmp/repro.mp4",
        f"--revision={sha}",
        "--",
        "key",
    ]

    await client.call_tool(
        "comment_on_pull_request",
        {
            "repo": "alice.example/repo",
            "rkey": "key",
            "body": "See repro",
            "reply_to": "c1",
            "commit": sha,
            "attachments": ["/tmp/repro.mp4"],
        },
    )
    assert fake_tg.requests[1]["arguments"] == [
        "--json",
        "pr",
        "comment",
        "--repo",
        "alice.example/repo",
        "--body=See repro",
        "--attach=/tmp/repro.mp4",
        "--reply-to=c1",
        f"--revision={sha}",
        "--",
        "key",
    ]


async def test_create_issue_and_pr_forward_assignees(
    client: Client, fake_tg: FakeTG, tmp_path: Path
) -> None:
    fake_tg.configure(stdout='{"rkey":"key","uri":"at://example"}')
    await client.call_tool(
        "create_issue",
        {
            "repo": "alice.example/repo",
            "title": "Triage bug",
            "body": "Details",
            "assignees": ["me", "bob.example"],
        },
    )
    assert fake_tg.requests[0]["arguments"] == [
        "--json",
        "issue",
        "create",
        "--repo",
        "alice.example/repo",
        "--body=Details",
        "--assign=me",
        "--assign=bob.example",
        "--",
        "Triage bug",
    ]

    fake_tg.configure(
        stdout=json.dumps(
            {
                "patchStatus": "submitted",
                "uri": "at://example/1",
                "title": "Fix bug",
                "base": "main",
                "head": "fix",
            }
        )
    )
    await client.call_tool(
        "create_pull_request",
        {
            "repo": "alice.example/repo",
            "working_directory": str(tmp_path),
            "title": "Fix bug",
            "assignees": ["me", "did:plc:bob"],
        },
    )
    assert fake_tg.requests[1]["arguments"] == [
        "--json",
        "pr",
        "create",
        "--repo=alice.example/repo",
        "--title=Fix bug",
        "--assign=me",
        "--assign=did:plc:bob",
    ]

    await client.call_tool(
        "create_pull_request",
        {
            "repo": "alice.example/repo",
            "working_directory": str(tmp_path),
            "fill": True,
            "assignees": ["me"],
        },
    )
    assert fake_tg.requests[2]["arguments"] == [
        "--json",
        "pr",
        "create",
        "--repo=alice.example/repo",
        "--assign=me",
        "--fill",
    ]
