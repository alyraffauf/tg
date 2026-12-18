"""Tickets behavior through the MCP protocol."""

import json
from pathlib import Path
from typing import Any

import pytest
from fastmcp import Client
from fastmcp.exceptions import ToolError

from tests.conftest import FakeTG


async def test_comment_view_edit_and_delete_tools(
    client: Client, fake_tg: FakeTG
) -> None:
    fake_tg.configure(
        stdout=json.dumps(
            {
                "rkey": "c1",
                "uri": "at://did:plc:repo/org.tangled.feed.comment/c1",
                "cid": "bafyold",
                "subjectUri": "at://did:plc:repo/org.tangled.track.ticket/7",
                "subjectCid": "bafyticket",
                "subjectRkey": "7",
                "subjectKind": "pull",
                "subjectTitle": "Improve comments",
                "author": {"did": "did:plc:alice", "handle": "alice.example"},
                "body": "Original comment",
                "replyTo": "at://did:plc:repo/org.tangled.feed.comment/p1",
                "commit": "a" * 40,
                "createdAt": "2026-10-02T00:00:00Z",
            }
        )
    )
    viewed = await client.call_tool(
        "view_comment", {"repo": "alice.example/repo", "rkey": "c1"}
    )
    assert viewed.structured_content is not None
    assert viewed.structured_content["subjectKind"] == "pull"
    assert viewed.structured_content["commit"] == "a" * 40
    assert fake_tg.requests[-1]["arguments"] == [
        "--json",
        "comment",
        "view",
        "--repo",
        "alice.example/repo",
        "--",
        "c1",
    ]

    fake_tg.configure(
        stdout=json.dumps(
            {
                "rkey": "c1",
                "uri": "at://did:plc:repo/org.tangled.feed.comment/c1",
                "cid": "bafynew",
            }
        )
    )
    edited = await client.call_tool(
        "edit_comment",
        {
            "repo": "alice.example/repo",
            "rkey": "c1",
            "body": "Updated body",
            "attachments": ["/tmp/shot.png", "/tmp/clip.mp4"],
            "revision": "b" * 40,
            "expected_cid": "bafyold",
        },
    )
    assert edited.structured_content == {
        "rkey": "c1",
        "uri": "at://did:plc:repo/org.tangled.feed.comment/c1",
        "cid": "bafynew",
        "warnings": [],
    }
    assert fake_tg.requests[-1]["arguments"] == [
        "--json",
        "comment",
        "edit",
        "--explicit-attachments-only",
        "--repo",
        "alice.example/repo",
        "--expected-cid=bafyold",
        "--body=Updated body",
        "--attach=/tmp/shot.png",
        "--attach=/tmp/clip.mp4",
        f"--revision={'b' * 40}",
        "--",
        "c1",
    ]

    unpinned = await client.call_tool(
        "edit_comment", {"repo": "alice.example/repo", "rkey": "c1", "unpin": True}
    )
    assert unpinned.structured_content is not None
    assert fake_tg.requests[-1]["arguments"] == [
        "--json",
        "comment",
        "edit",
        "--explicit-attachments-only",
        "--repo",
        "alice.example/repo",
        "--unpin",
        "--",
        "c1",
    ]

    with pytest.raises(ToolError):
        await client.call_tool(
            "edit_comment", {"repo": "alice.example/repo", "rkey": "c1"}
        )

    with pytest.raises(ToolError):
        await client.call_tool(
            "edit_comment",
            {
                "repo": "alice.example/repo",
                "rkey": "c1",
                "revision": "b" * 40,
                "unpin": True,
            },
        )

    fake_tg.configure(
        stdout=json.dumps(
            {
                "rkey": "c1",
                "uri": "at://did:plc:repo/org.tangled.feed.comment/c1",
                "warnings": ["Bobbin pending"],
            }
        )
    )
    deleted = await client.call_tool(
        "delete_comment",
        {"repo": "alice.example/repo", "rkey": "c1", "expected_cid": "bafynew"},
    )
    assert deleted.structured_content == {
        "rkey": "c1",
        "uri": "at://did:plc:repo/org.tangled.feed.comment/c1",
        "warnings": ["Bobbin pending"],
    }
    assert fake_tg.requests[-1]["arguments"] == [
        "--json",
        "comment",
        "delete",
        "--repo",
        "alice.example/repo",
        "--expected-cid=bafynew",
        "--",
        "c1",
    ]


async def test_create_issue_preserves_literal_input(
    client: Client, fake_tg: FakeTG
) -> None:
    fake_tg.configure(stdout='{"rkey":"key","uri":"at://example"}')
    result = await client.call_tool(
        "create_issue",
        {
            "repo": "alice.example/repo",
            "title": "--literal $(touch nope)",
            "body": "first\nsecond",
        },
    )
    assert result.structured_content == {
        "rkey": "key",
        "uri": "at://example",
        "cid": "",
        "warnings": [],
    }
    assert fake_tg.requests[0]["arguments"] == [
        "--json",
        "issue",
        "create",
        "--repo",
        "alice.example/repo",
        "--body=first\nsecond",
        "--",
        "--literal $(touch nope)",
    ]
    assert len(fake_tg.requests) == 1


async def test_create_issue_passes_labels(client: Client, fake_tg: FakeTG) -> None:
    fake_tg.configure(stdout='{"rkey":"key","uri":"at://example"}')
    await client.call_tool(
        "create_issue",
        {
            "repo": "alice.example/repo",
            "title": "Bug report",
            "labels": ["bug, urgent", "area-cli"],
        },
    )
    assert fake_tg.requests[0]["arguments"] == [
        "--json",
        "issue",
        "create",
        "--repo",
        "alice.example/repo",
        "--body=",
        "--label=bug, urgent",
        "--label=area-cli",
        "--",
        "Bug report",
    ]


@pytest.mark.parametrize("tool", ["edit_issue", "edit_pull_request"])
@pytest.mark.parametrize(
    "fields, expected",
    [
        ({"title": "new"}, ["--title=new"]),
        ({"body": ""}, ["--body="]),
        ({"title": None, "body": "new"}, ["--body=new"]),
    ],
)
async def test_edit_field_semantics(
    client: Client,
    fake_tg: FakeTG,
    tool: str,
    fields: dict[str, Any],
    expected: list[str],
) -> None:
    result = await client.call_tool(
        tool, {"repo": "alice.example/repo", "rkey": "key", **fields}
    )
    assert result.structured_content == {
        "rkey": "key",
        "warnings": [],
        "uri": "",
        "cid": "",
    }
    kind = "issue" if tool == "edit_issue" else "pr"
    assert fake_tg.requests[0]["arguments"] == [
        "--json",
        kind,
        "edit",
        "--repo",
        "alice.example/repo",
        *expected,
        "--",
        "key",
    ]


@pytest.mark.parametrize(
    "tool, kind", [("list_issues", "issue"), ("list_pull_requests", "pr")]
)
async def test_list_labels_filter_repeats_exact_names(
    client: Client, fake_tg: FakeTG, tool: str, kind: str
) -> None:
    labelled = {
        "rkey": "one",
        "uri": "at://example/one",
        "title": "First",
        "state": "open",
        "author": {"did": "did:plc:alice", "handle": "alice.example"},
        "createdAt": "2026-01-01T00:00:00Z",
        "commentCount": 2,
        "labels": [
            {"name": "bug", "color": "#d73a4a", "uri": "at://example/labels/bug"},
            {"name": "help wanted", "uri": "at://example/labels/help"},
        ],
    }
    unlabelled = {**labelled, "rkey": "two", "uri": "at://example/two"}
    del unlabelled["labels"]
    fake_tg.configure(stdout=json.dumps({"items": [labelled, unlabelled]}))
    result = await client.call_tool(
        tool,
        {
            "repo": "alice.example/repo",
            "author": "alice.example",
            "state": "open",
            "labels": ["bug", "help wanted"],
            "limit": 5,
            "order": "asc",
        },
    )
    assert result.structured_content is not None
    assert result.structured_content["items"][0]["labels"] == [
        {"name": "bug", "color": "#d73a4a", "uri": "at://example/labels/bug"},
        {"name": "help wanted", "color": "", "uri": "at://example/labels/help"},
    ]
    assert result.structured_content["items"][1]["labels"] == []
    assert fake_tg.requests[0]["arguments"] == [
        "--json",
        kind,
        "list",
        "--limit",
        "5",
        "--author",
        "alice.example",
        "--state",
        "open",
        "--order",
        "asc",
        "--label=bug",
        "--label=help wanted",
        "--",
        "alice.example/repo",
    ]


@pytest.mark.parametrize(
    "tool, kind", [("view_issue", "issue"), ("view_pull_request", "pr")]
)
async def test_view_item_returns_labels(
    client: Client, fake_tg: FakeTG, tool: str, kind: str
) -> None:
    fake_tg.configure(
        stdout=json.dumps(
            {
                "rkey": "key",
                "title": "Title",
                "state": "open",
                "author": {"did": "did:plc:alice", "handle": "alice.example"},
                "createdAt": "2026-01-01T00:00:00Z",
                "labels": [
                    {
                        "name": "",
                        "uri": "at://example/labels/missing",
                    }
                ],
                "warnings": ["unresolved label at://example/labels/missing"],
            }
        )
    )
    result = await client.call_tool(tool, {"repo": "alice.example/repo", "rkey": "key"})
    assert result.structured_content is not None
    assert result.structured_content["labels"] == [
        {"name": "", "color": "", "uri": "at://example/labels/missing"}
    ]
    assert result.structured_content["warnings"] == [
        "unresolved label at://example/labels/missing"
    ]
    assert fake_tg.requests[0]["arguments"] == [
        "--json",
        kind,
        "view",
        "--repo",
        "alice.example/repo",
        "--",
        "key",
    ]


@pytest.mark.parametrize(
    "tool, kind", [("edit_issue", "issue"), ("edit_pull_request", "pr")]
)
async def test_label_only_edit_is_allowed(
    client: Client, fake_tg: FakeTG, tool: str, kind: str
) -> None:
    await client.call_tool(
        tool,
        {
            "repo": "alice.example/repo",
            "rkey": "key",
            "add_labels": ["bug", "one,two"],
            "remove_labels": ["wontfix"],
        },
    )
    assert fake_tg.requests[0]["arguments"] == [
        "--json",
        kind,
        "edit",
        "--repo",
        "alice.example/repo",
        "--add-label=bug",
        "--add-label=one,two",
        "--remove-label=wontfix",
        "--",
        "key",
    ]
    await client.call_tool(
        tool,
        {
            "repo": "alice.example/repo",
            "rkey": "key",
            "title": "New",
            "add_labels": ["bug"],
        },
    )
    assert fake_tg.requests[1]["arguments"] == [
        "--json",
        kind,
        "edit",
        "--repo",
        "alice.example/repo",
        "--title=New",
        "--add-label=bug",
        "--",
        "key",
    ]
    await client.call_tool(
        tool,
        {
            "repo": "alice.example/repo",
            "rkey": "key",
            "clear_labels": True,
        },
    )
    assert fake_tg.requests[2]["arguments"] == [
        "--json",
        kind,
        "edit",
        "--repo",
        "alice.example/repo",
        "--clear-labels",
        "--",
        "key",
    ]
    await client.call_tool(
        tool,
        {
            "repo": "alice.example/repo",
            "rkey": "key",
            "clear_labels": True,
            "add_labels": ["area-cli", "bug, urgent"],
        },
    )
    assert fake_tg.requests[3]["arguments"] == [
        "--json",
        kind,
        "edit",
        "--repo",
        "alice.example/repo",
        "--clear-labels",
        "--add-label=area-cli",
        "--add-label=bug, urgent",
        "--",
        "key",
    ]


@pytest.mark.parametrize("tool", ["edit_issue", "edit_pull_request"])
@pytest.mark.parametrize(
    "fields",
    [
        {"add_labels": ["bug"], "remove_labels": ["other", "bug"]},
        {"clear_labels": True, "remove_labels": ["bug"]},
        {"add_labels": [], "remove_labels": []},
        {"add_labels": []},
    ],
)
async def test_label_edit_without_a_change_does_not_launch_tg(
    client: Client, fake_tg: FakeTG, tool: str, fields: dict[str, Any]
) -> None:
    with pytest.raises(ToolError):
        await client.call_tool(
            tool, {"repo": "alice.example/repo", "rkey": "key", **fields}
        )
    assert not fake_tg.requests


async def test_delete_issue_confirms_cli_deletion_and_passes_expected_cid(
    client: Client, fake_tg: FakeTG
) -> None:
    fake_tg.configure(
        stdout=json.dumps(
            {
                "rkey": "42",
                "uri": "at://did:plc:repo/org.tangled.track.ticket/42",
                "warnings": ["Bobbin has not confirmed indexing"],
            }
        )
    )
    result = await client.call_tool(
        "delete_issue",
        {
            "repo": "alice.example/repo",
            "rkey": "42",
            "expected_cid": "bafycid",
        },
    )
    assert result.structured_content == {
        "rkey": "42",
        "uri": "at://did:plc:repo/org.tangled.track.ticket/42",
        "warnings": ["Bobbin has not confirmed indexing"],
    }
    assert fake_tg.requests[0]["arguments"] == [
        "--json",
        "issue",
        "delete",
        "--repo",
        "alice.example/repo",
        "--yes",
        "--expected-cid=bafycid",
        "--",
        "42",
    ]


async def test_delete_issue_omits_expected_cid_when_unset_and_rejects_blank(
    client: Client, fake_tg: FakeTG
) -> None:
    fake_tg.configure(
        stdout='{"rkey":"42","uri":"at://did:plc:repo/org.tangled.track.ticket/42"}'
    )
    result = await client.call_tool(
        "delete_issue", {"repo": "alice.example/repo", "rkey": "42"}
    )
    assert result.structured_content == {
        "rkey": "42",
        "uri": "at://did:plc:repo/org.tangled.track.ticket/42",
        "warnings": [],
    }
    assert fake_tg.requests[0]["arguments"] == [
        "--json",
        "issue",
        "delete",
        "--repo",
        "alice.example/repo",
        "--yes",
        "--",
        "42",
    ]

    with pytest.raises(ToolError):
        await client.call_tool(
            "delete_issue",
            {"repo": "alice.example/repo", "rkey": "42", "expected_cid": "   "},
        )
    assert len(fake_tg.requests) == 1

    fake_tg.configure(stdout='{"rkey":"str1"}')
    deleted_string = await client.call_tool("delete_string", {"rkey": "str1"})
    assert deleted_string.structured_content == {"rkey": "str1"}


async def test_issue_limit_exceeding_cli_int64_is_rejected(
    client: Client, fake_tg: FakeTG
) -> None:
    fake_tg.configure(stdout='{"items":[]}')
    with pytest.raises(ToolError):
        await client.call_tool(
            "list_issues", {"repo": "alice.example/repo", "limit": 2**63}
        )
    assert not fake_tg.requests


async def test_complete_issue_preserves_cid_guard_and_receipt(
    client: Client, fake_tg: FakeTG
) -> None:
    fake_tg.configure(
        stdout=json.dumps(
            {
                "rkey": "key",
                "state": "completed",
                "uri": "at://example",
                "cid": "cid",
                "warnings": ["attestation pending"],
            }
        )
    )
    result = await client.call_tool(
        "complete_issue",
        {
            "repo": "alice.example/repo",
            "rkey": "key",
            "expected_cid": "expected",
        },
    )
    assert not result.is_error
    assert result.structured_content == {
        "rkey": "key",
        "state": "completed",
        "uri": "at://example",
        "cid": "cid",
        "warnings": ["attestation pending"],
    }
    assert fake_tg.requests[0]["arguments"] == [
        "--json",
        "issue",
        "complete",
        "--repo",
        "alice.example/repo",
        "--expected-cid=expected",
        "--",
        "key",
    ]


async def test_ticket_search_comments_checks_and_replies(
    client: Client, fake_tg: FakeTG
) -> None:
    fake_tg.configure(
        stdout=json.dumps(
            {
                "items": [],
                "total": 4,
                "stateCounts": {"open": 1, "closed": 2, "completed": 1},
            }
        )
    )
    listed = await client.call_tool(
        "list_issues",
        {
            "repo": "alice.example/repo",
            "query": "jetstream",
            "since": "2026-01-01",
            "until": "2026-12-31",
            "sort": "relevance",
        },
    )
    assert listed.structured_content is not None
    assert listed.structured_content["total"] == 4
    assert listed.structured_content["stateCounts"] == {
        "open": 1,
        "closed": 2,
        "completed": 1,
    }
    assert fake_tg.requests[0]["arguments"] == [
        "--json",
        "issue",
        "list",
        "--limit",
        "50",
        "--query=jetstream",
        "--since=2026-01-01",
        "--until=2026-12-31",
        "--sort=relevance",
        "--",
        "alice.example/repo",
    ]

    fake_tg.configure(
        stdout=json.dumps(
            {
                "rkey": "7",
                "title": "PR",
                "state": "open",
                "author": {"did": "did:plc:alice", "handle": "alice.example"},
                "createdAt": "2026-01-01T00:00:00Z",
                "labels": [],
                "rounds": [
                    {
                        "rkey": "r1",
                        "uri": "at://did:plc:repo/org.tangled.review.patch/r1",
                        "base": "111",
                        "head": "222",
                        "createdAt": "2026-01-01T00:00:00Z",
                    }
                ],
                "comments": [
                    {
                        "rkey": "c1",
                        "uri": "at://did:plc:repo/org.tangled.feed.comment/c1",
                        "author": {"did": "did:plc:bob", "handle": "bob.example"},
                        "body": "Hi",
                        "createdAt": "2026-01-02T00:00:00Z",
                    }
                ],
                "pipelines": [],
            }
        )
    )
    viewed = await client.call_tool(
        "view_pull_request",
        {
            "repo": "alice.example/repo",
            "rkey": "7",
            "comments": True,
            "checks": True,
        },
    )
    assert viewed.structured_content is not None
    assert len(viewed.structured_content["rounds"]) == 1
    assert len(viewed.structured_content["comments"]) == 1
    assert viewed.structured_content["pipelines"] == []
    assert fake_tg.requests[1]["arguments"] == [
        "--json",
        "pr",
        "view",
        "--repo",
        "alice.example/repo",
        "--comments",
        "--checks",
        "--",
        "7",
    ]

    fake_tg.configure(
        stdout=json.dumps(
            {
                "rkey": "c2",
                "uri": "at://did:plc:repo/org.tangled.feed.comment/c2",
            }
        )
    )
    await client.call_tool(
        "comment_on_issue",
        {
            "repo": "alice.example/repo",
            "rkey": "7",
            "body": "Reply",
            "reply_to": "c1",
        },
    )
    assert fake_tg.requests[2]["arguments"] == [
        "--json",
        "issue",
        "comment",
        "--repo",
        "alice.example/repo",
        "--body=Reply",
        "--reply-to=c1",
        "--",
        "7",
    ]


async def test_create_and_delete_reaction(client: Client, fake_tg: FakeTG) -> None:
    fake_tg.configure(
        stdout=json.dumps(
            {
                "rkey": "rx1",
                "uri": "at://did:plc:repo/org.tangled.feed.reaction/rx1",
                "cid": "bafycid1",
                "subject": "at://did:plc:repo/org.tangled.track.ticket/42",
                "reaction": "🚀",
            }
        )
    )
    created = await client.call_tool(
        "create_reaction",
        {
            "repo": "alice.example/repo",
            "ticket": "42",
            "reaction": "rocket",
        },
    )
    assert created.structured_content == {
        "rkey": "rx1",
        "uri": "at://did:plc:repo/org.tangled.feed.reaction/rx1",
        "cid": "bafycid1",
        "subject": "at://did:plc:repo/org.tangled.track.ticket/42",
        "reaction": "🚀",
        "warnings": [],
    }
    assert fake_tg.requests[-1]["arguments"] == [
        "--json",
        "reaction",
        "create",
        "--repo=alice.example/repo",
        "--on=42",
        "--",
        "rocket",
    ]

    # Comment AT-URI works without repo.
    await client.call_tool(
        "create_reaction",
        {
            "comment": "at://did:plc:repo/org.tangled.feed.comment/c1",
            "reaction": "👍",
        },
    )
    assert fake_tg.requests[-1]["arguments"] == [
        "--json",
        "reaction",
        "create",
        "--on-comment=at://did:plc:repo/org.tangled.feed.comment/c1",
        "--",
        "👍",
    ]

    fake_tg.configure(
        stdout=json.dumps(
            {
                "rkey": "rx1",
                "uri": "at://did:plc:repo/org.tangled.feed.reaction/rx1",
            }
        )
    )
    deleted = await client.call_tool(
        "delete_reaction",
        {"reaction": "at://did:plc:repo/org.tangled.feed.reaction/rx1"},
    )
    assert deleted.structured_content == {
        "rkey": "rx1",
        "uri": "at://did:plc:repo/org.tangled.feed.reaction/rx1",
        "warnings": [],
    }
    assert fake_tg.requests[-1]["arguments"] == [
        "--json",
        "reaction",
        "delete",
        "--",
        "at://did:plc:repo/org.tangled.feed.reaction/rx1",
    ]

    await client.call_tool(
        "delete_reaction",
        {
            "repo": "alice.example/repo",
            "comment": "c1",
            "reaction": "thumbs_up",
        },
    )
    assert fake_tg.requests[-1]["arguments"] == [
        "--json",
        "reaction",
        "delete",
        "--repo=alice.example/repo",
        "--on-comment=c1",
        "--",
        "thumbs_up",
    ]


@pytest.mark.parametrize(
    "tool, args",
    [
        ("create_reaction", {"repo": "alice.example/repo", "reaction": "rocket"}),
        (
            "create_reaction",
            {
                "repo": "alice.example/repo",
                "ticket": "42",
                "comment": "c1",
                "reaction": "rocket",
            },
        ),
        ("create_reaction", {"ticket": "42", "reaction": "rocket"}),
        (
            "delete_reaction",
            {
                "repo": "alice.example/repo",
                "ticket": "42",
                "comment": "c1",
                "reaction": "rocket",
            },
        ),
        ("delete_reaction", {"reaction": "rx1"}),
        ("delete_reaction", {"ticket": "42", "reaction": "rocket"}),
        (
            "delete_reaction",
            {"repo": "alice.example/repo", "ticket": "   ", "reaction": "rx1"},
        ),
        (
            "delete_reaction",
            {"repo": "alice.example/repo", "comment": "   ", "reaction": "rx1"},
        ),
        (
            "create_reaction",
            {"repo": "alice.example/repo", "ticket": "   ", "reaction": "rocket"},
        ),
        (
            "create_reaction",
            {"repo": "alice.example/repo", "ticket": "42", "reaction": "   "},
        ),
    ],
)
async def test_reaction_validation_errors(
    client: Client, fake_tg: FakeTG, tool: str, args: dict[str, Any]
) -> None:
    with pytest.raises(ToolError):
        await client.call_tool(tool, args)
    assert fake_tg.requests == []


@pytest.mark.parametrize(
    "tool, kind", [("edit_issue", "issue"), ("edit_pull_request", "pr")]
)
async def test_edit_supports_attachment_only_and_rejects_empty(
    client: Client, fake_tg: FakeTG, tool: str, kind: str
) -> None:
    with pytest.raises(ToolError):
        await client.call_tool(tool, {"repo": "alice.example/repo", "rkey": "key"})

    await client.call_tool(
        tool,
        {
            "repo": "alice.example/repo",
            "rkey": "key",
            "attachments": ["/tmp/shot.png", "/tmp/demo.mp4"],
        },
    )
    assert fake_tg.requests[0]["arguments"] == [
        "--json",
        kind,
        "edit",
        "--repo",
        "alice.example/repo",
        "--attach=/tmp/shot.png",
        "--attach=/tmp/demo.mp4",
        "--",
        "key",
    ]


@pytest.mark.parametrize(
    "tool, kind", [("comment_on_issue", "issue"), ("comment_on_pull_request", "pr")]
)
async def test_comment_and_reply_support_attachments(
    client: Client, fake_tg: FakeTG, tool: str, kind: str
) -> None:
    fake_tg.configure(
        stdout=json.dumps(
            {
                "rkey": "c2",
                "uri": "at://did:plc:repo/org.tangled.feed.comment/c2",
            }
        )
    )
    with pytest.raises(ToolError):
        await client.call_tool(
            tool, {"repo": "alice.example/repo", "rkey": "key", "body": "   "}
        )

    await client.call_tool(
        tool,
        {
            "repo": "alice.example/repo",
            "rkey": "key",
            "reply_to": "c1",
            "attachments": ["/tmp/repro.mp4"],
        },
    )
    assert fake_tg.requests[0]["arguments"] == [
        "--json",
        kind,
        "comment",
        "--repo",
        "alice.example/repo",
        "--attach=/tmp/repro.mp4",
        "--reply-to=c1",
        "--",
        "key",
    ]

    await client.call_tool(
        tool,
        {
            "repo": "alice.example/repo",
            "rkey": "key",
            "body": "See ![clip](/tmp/repro.mp4)",
            "attachments": ["/tmp/shot.png", "/tmp/repro.mp4"],
        },
    )
    assert fake_tg.requests[1]["arguments"] == [
        "--json",
        kind,
        "comment",
        "--repo",
        "alice.example/repo",
        "--body=See ![clip](/tmp/repro.mp4)",
        "--attach=/tmp/shot.png",
        "--attach=/tmp/repro.mp4",
        "--",
        "key",
    ]


async def test_create_and_edit_combine_attachments_and_labels(
    client: Client, fake_tg: FakeTG, tmp_path: Path
) -> None:
    fake_tg.configure(stdout=json.dumps({"rkey": "i1", "uri": "at://example/i1"}))
    await client.call_tool(
        "create_issue",
        {
            "repo": "alice.example/repo",
            "title": "Issue",
            "attachments": ["/tmp/shot.png"],
            "labels": ["bug", "area-cli"],
        },
    )
    assert fake_tg.requests[0]["arguments"] == [
        "--json",
        "issue",
        "create",
        "--repo",
        "alice.example/repo",
        "--body=",
        "--attach=/tmp/shot.png",
        "--label=bug",
        "--label=area-cli",
        "--",
        "Issue",
    ]

    fake_tg.configure(
        stdout=json.dumps(
            {
                "patchStatus": "submitted",
                "uri": "at://example/pr1",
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
            "attachments": ["/tmp/shot.png", "/tmp/clip.mp4"],
            "labels": ["area-cli", "bug"],
        },
    )
    assert fake_tg.requests[1]["arguments"] == [
        "--json",
        "pr",
        "create",
        "--repo=alice.example/repo",
        "--attach=/tmp/shot.png",
        "--attach=/tmp/clip.mp4",
        "--label=area-cli",
        "--label=bug",
        "--fill",
    ]

    fake_tg.configure(stdout=json.dumps({"rkey": "key", "uri": "at://example/key"}))
    for index, (tool, kind) in enumerate(
        [("edit_issue", "issue"), ("edit_pull_request", "pr")], start=2
    ):
        await client.call_tool(
            tool,
            {
                "repo": "alice.example/repo",
                "rkey": "key",
                "attachments": ["/tmp/shot.png"],
                "clear_labels": True,
                "add_labels": ["docs"],
            },
        )
        assert fake_tg.requests[index]["arguments"] == [
            "--json",
            kind,
            "edit",
            "--repo",
            "alice.example/repo",
            "--attach=/tmp/shot.png",
            "--clear-labels",
            "--add-label=docs",
            "--",
            "key",
        ]


@pytest.mark.parametrize(
    "tool, kind", [("assign_issue", "issue"), ("assign_pull_request", "pr")]
)
async def test_assign_ticket_add_remove_clear(
    client: Client, fake_tg: FakeTG, tool: str, kind: str
) -> None:
    payload = {
        "rkey": "42",
        "uri": "at://did:plc:repo/org.tangled.track.ticket/42",
        "cid": "bafynew",
        "assignees": [{"did": "did:plc:alice", "handle": "alice.example"}],
        "warnings": [],
    }
    fake_tg.configure(stdout=json.dumps(payload))

    added = await client.call_tool(
        tool,
        {
            "repo": "alice.example/repo",
            "rkey": "42",
            "add": ["me", "bob.example"],
            "remove": ["carol.example"],
            "expected_cid": "bafyold",
        },
    )
    assert added.structured_content == payload
    assert fake_tg.requests[0]["arguments"] == [
        "--json",
        kind,
        "assign",
        "--repo",
        "alice.example/repo",
        "--expected-cid=bafyold",
        "--remove=carol.example",
        "--",
        "42",
        "me",
        "bob.example",
    ]

    cleared = await client.call_tool(
        tool,
        {
            "repo": "alice.example/repo",
            "rkey": "42",
            "clear": True,
            "add": ["alice.example"],
        },
    )
    assert cleared.structured_content == payload
    assert fake_tg.requests[1]["arguments"] == [
        "--json",
        kind,
        "assign",
        "--repo",
        "alice.example/repo",
        "--clear",
        "--",
        "42",
        "alice.example",
    ]

    with pytest.raises(ToolError, match="Cannot combine clear with remove"):
        await client.call_tool(
            tool,
            {
                "repo": "alice.example/repo",
                "rkey": "42",
                "clear": True,
                "remove": ["me"],
            },
        )

    with pytest.raises(ToolError, match="Provide add, remove, or clear"):
        await client.call_tool(tool, {"repo": "alice.example/repo", "rkey": "42"})
    assert len(fake_tg.requests) == 2


@pytest.mark.parametrize(
    "tool, kind", [("view_issue", "issue"), ("view_pull_request", "pr")]
)
async def test_view_item_returns_assignees(
    client: Client, fake_tg: FakeTG, tool: str, kind: str
) -> None:
    fake_tg.configure(
        stdout=json.dumps(
            {
                "rkey": "key",
                "title": "Title",
                "state": "open",
                "author": {"did": "did:plc:alice", "handle": "alice.example"},
                "createdAt": "2026-01-01T00:00:00Z",
                "labels": [],
                "assignees": [{"did": "did:plc:bob", "handle": "bob.example"}],
            }
        )
    )
    result = await client.call_tool(tool, {"repo": "alice.example/repo", "rkey": "key"})
    assert result.structured_content is not None
    assert result.structured_content["assignees"] == [
        {"did": "did:plc:bob", "handle": "bob.example"}
    ]
    assert fake_tg.requests[0]["arguments"][:3] == ["--json", kind, "view"]
