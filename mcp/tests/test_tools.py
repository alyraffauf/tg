"""Tool behavior through the MCP protocol."""

import csv
import io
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


async def test_view_repo_lists_label_definitions(
    client: Client, fake_tg: FakeTG
) -> None:
    fake_tg.configure(
        stdout=json.dumps(
            {
                "name": "repo",
                "uri": "at://example/repo",
                "author": "alice.example",
                "knot": "knot.example",
                "createdAt": "2026-01-01T00:00:00Z",
                "labels": [{"name": "bug", "uri": "at://example/labels/bug"}],
                "warnings": ["label definitions unavailable"],
            }
        )
    )
    result = await client.call_tool("view_repo", {"repo": "alice.example/repo"})
    assert result.structured_content is not None
    assert result.structured_content["labels"] == [
        {"name": "bug", "color": "", "uri": "at://example/labels/bug"}
    ]
    assert result.structured_content["warnings"] == ["label definitions unavailable"]
    assert fake_tg.requests[0]["arguments"] == [
        "--json",
        "repo",
        "view",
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


@pytest.mark.parametrize(
    "tool, arguments",
    [
        ("edit_issue", {"rkey": "key"}),
        ("edit_pull_request", {"rkey": "key", "title": None, "body": None}),
        ("create_issue", {"repo": "alice.example/repo", "title": "  "}),
        ("view_repo", {"repo": "not-a-target"}),
        (
            "checkout_pull_request",
            {
                "repo": "alice.example/repo",
                "rkey": "key",
                "working_directory": "relative",
            },
        ),
        ("trigger_pipeline", {"repo": "alice.example/repo", "revision": "main"}),
        ("pipeline_status", {"repo": "alice.example/repo", "branch": "   "}),
        ("list_pipelines", {"repo": "alice.example/repo", "revisions": ["  "]}),
    ],
)
async def test_invalid_inputs_do_not_launch_tg(
    client: Client, fake_tg: FakeTG, tool: str, arguments: dict[str, Any]
) -> None:
    with pytest.raises(ToolError):
        await client.call_tool(tool, arguments)
    assert not fake_tg.requests


async def test_string_uses_utf8_stdin(client: Client, fake_tg: FakeTG) -> None:
    fake_tg.configure(stdout='{"rkey":"key","uri":"at://example"}')
    await client.call_tool(
        "create_string", {"filename": "hello.txt", "contents": "héllo\n世界"}
    )
    request = fake_tg.requests[0]
    assert request["stdin"] == "héllo\n世界"
    assert request["arguments"] == [
        "--json",
        "string",
        "create",
        "--filename=hello.txt",
        "--description=",
        "--",
        "-",
    ]


async def test_git_tool_uses_cwd(
    client: Client, fake_tg: FakeTG, tmp_path: Path
) -> None:
    fake_tg.configure(stdout='{"rkey":"key","uri":"at://example/p1","version":1}')
    await client.call_tool(
        "update_pull_request",
        {
            "repo": "alice.example/repo",
            "rkey": "key",
            "working_directory": str(tmp_path),
            "base": "main",
        },
    )
    assert fake_tg.requests[0]["cwd"] == str(tmp_path)
    assert fake_tg.requests[0]["arguments"] == [
        "--json",
        "pr",
        "update",
        "--repo=alice.example/repo",
        "--base=main",
        "--",
        "key",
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


async def test_view_pull_request_rejects_source_repo_with_rkey(
    client: Client, fake_tg: FakeTG
) -> None:
    with pytest.raises(ToolError, match="source_repo"):
        await client.call_tool(
            "view_pull_request",
            {
                "repo": "upstream.example/repo",
                "rkey": "42",
                "source_repo": "alice.example/repo",
            },
        )
    assert fake_tg.requests == []


async def test_view_pull_request_without_rkey_requires_working_directory(
    client: Client, fake_tg: FakeTG
) -> None:
    with pytest.raises(ToolError, match="working_directory"):
        await client.call_tool(
            "view_pull_request",
            {"repo": "alice.example/repo"},
        )
    assert fake_tg.requests == []


async def test_pr_infer_without_rkey_or_repo_uses_working_directory(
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
    view_res = await client.call_tool(
        "view_pull_request", {"working_directory": str(tmp_path)}
    )
    assert view_res.structured_content is not None
    assert view_res.structured_content["rkey"] == "42"
    assert fake_tg.requests[0]["cwd"] == str(tmp_path)
    assert fake_tg.requests[0]["arguments"] == ["--json", "pr", "view"]

    fake_tg.configure(
        stdout='{"rkey":"42","uri":"at://example/p1","cid":"bafy","version":1}'
    )
    update_res = await client.call_tool(
        "update_pull_request", {"working_directory": str(tmp_path)}
    )
    assert update_res.structured_content is not None
    assert update_res.structured_content["rkey"] == "42"
    assert fake_tg.requests[1]["cwd"] == str(tmp_path)
    assert fake_tg.requests[1]["arguments"] == ["--json", "pr", "update"]

    with pytest.raises(ToolError, match="source_repo"):
        await client.call_tool(
            "view_pull_request",
            {
                "rkey": "https://tangled.org/upstream.example/repo/pulls/42",
                "source_repo": "alice.example/repo",
            },
        )
    assert len(fake_tg.requests) == 2


@pytest.mark.parametrize(
    "tool, arguments, flag, values, payload",
    [
        (
            "edit_repo",
            {"repo": "alice.example/repo", "add_labels": ["one,two", 'say "hi"']},
            "add-label",
            ["one,two", 'say "hi"'],
            {"uri": "at://example", "description": ""},
        ),
        (
            "cancel_pipeline",
            {
                "repo": "alice.example/repo",
                "pipeline_id": "pipeline",
                "workflows": ["build,docs", "test"],
            },
            "workflow",
            ["build,docs", "test"],
            {"pipeline": "pipeline", "cancellationRequested": True},
        ),
    ],
)
async def test_list_flags_preserve_values(
    client: Client,
    fake_tg: FakeTG,
    tool: str,
    arguments: dict[str, Any],
    flag: str,
    values: list[str],
    payload: dict[str, Any],
) -> None:
    fake_tg.configure(stdout=json.dumps(payload))
    await client.call_tool(tool, arguments)
    encoded = next(
        arg.split("=", 1)[1]
        for arg in fake_tg.requests[0]["arguments"]
        if arg.startswith(f"--{flag}=")
    )
    assert next(csv.reader(io.StringIO(encoded))) == values


async def test_delete_repo_confirms_cli_deletion(
    client: Client, fake_tg: FakeTG
) -> None:
    fake_tg.configure(stdout='{"uri":"at://example"}')
    await client.call_tool("delete_repo", {"repo": "alice.example/repo"})
    assert fake_tg.requests[0]["arguments"] == [
        "--json",
        "repo",
        "delete",
        "--yes",
        "--",
        "alice.example/repo",
    ]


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


@pytest.mark.parametrize(
    "code, stderr, valid",
    [(0, "", True), (1, "", True), (2, "", False), (1, "network failed", False)],
)
async def test_failed_pipeline_exit_contract(
    client: Client,
    fake_tg: FakeTG,
    pipeline_json: str,
    code: int,
    stderr: str,
    valid: bool,
) -> None:
    fake_tg.configure(stdout=pipeline_json, exit_code=code, stderr=stderr)
    arguments = {"repo": "alice.example/repo"}
    if valid:
        result = await client.call_tool("pipeline_status", arguments)
        assert result.structured_content is not None
        assert result.structured_content["workflows"][0]["status"] == "failed"
        assert (
            result.structured_content["trigger"]["$type"]
            == "sh.tangled.ci.trigger#push"
        )
    else:
        with pytest.raises(ToolError):
            await client.call_tool("pipeline_status", arguments)


async def test_silent_failure_still_requires_valid_json(
    client: Client, fake_tg: FakeTG
) -> None:
    fake_tg.configure(stdout="{}", exit_code=1)
    with pytest.raises(ToolError, match="did not match Pipeline"):
        await client.call_tool("pipeline_status", {"repo": "alice.example/repo"})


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


async def test_write_failure_is_not_retried(client: Client, fake_tg: FakeTG) -> None:
    fake_tg.configure(stderr="permission denied", exit_code=1)
    with pytest.raises(ToolError, match="permission denied"):
        await client.call_tool(
            "create_issue", {"repo": "alice.example/repo", "title": "new"}
        )
    assert len(fake_tg.requests) == 1


def check_schema(schema: Any, path: str) -> None:
    if not isinstance(schema, dict):
        return
    assert schema, f"Empty schema at {path}"
    for keyword in ("properties", "$defs", "patternProperties"):
        for name, child in schema.get(keyword, {}).items():
            check_schema(child, f"{path}.{keyword}.{name}")
    for keyword in (
        "items",
        "additionalProperties",
        "contains",
        "not",
        "if",
        "then",
        "else",
    ):
        if keyword in schema:
            check_schema(schema[keyword], f"{path}.{keyword}")
    for keyword in ("anyOf", "oneOf", "allOf", "prefixItems"):
        for index, child in enumerate(schema.get(keyword, [])):
            check_schema(child, f"{path}.{keyword}[{index}]")


async def test_discovery_schemas_and_annotations(client: Client) -> None:
    tools = {tool.name: tool for tool in await client.list_tools()}
    assert len(tools) == 95
    for tool in tools.values():
        check_schema(tool.input_schema, f"{tool.name}.input")
        check_schema(tool.output_schema, f"{tool.name}.output")
    add_collab = tools["add_collaborator"].annotations
    remove_collab = tools["remove_collaborator"].annotations
    assert add_collab is not None and remove_collab is not None
    assert add_collab.read_only_hint is False
    assert add_collab.destructive_hint is False
    assert add_collab.idempotent_hint is True
    assert remove_collab.read_only_hint is False
    assert remove_collab.destructive_hint is True
    assert remove_collab.idempotent_hint is True
    for assign_name in ("assign_issue", "assign_pull_request"):
        assign_annotations = tools[assign_name].annotations
        assert assign_annotations is not None
        assert assign_annotations.read_only_hint is False
        assert assign_annotations.idempotent_hint is True
    read = tools["view_repo"].annotations
    write = tools["create_issue"].annotations
    delete = tools["delete_repo"].annotations
    delete_issue = tools["delete_issue"].annotations
    delete_pr = tools["delete_pull_request"].annotations
    merge = tools["merge_pull_request"].annotations
    create_rx = tools["create_reaction"].annotations
    delete_rx = tools["delete_reaction"].annotations
    assert read is not None and write is not None
    assert (
        delete is not None
        and delete_issue is not None
        and delete_pr is not None
        and merge is not None
    )
    assert create_rx is not None and delete_rx is not None
    assert read.read_only_hint is True
    assert read.idempotent_hint is True
    assert write.read_only_hint is False
    assert write.idempotent_hint is False
    assert delete.destructive_hint is True
    assert delete_issue.destructive_hint is True
    assert delete_issue.read_only_hint is False
    assert delete_issue.idempotent_hint is False
    assert delete_pr.read_only_hint is False
    assert delete_pr.idempotent_hint is False
    assert delete_pr.destructive_hint is True
    assert merge.destructive_hint is True
    assert tools["list_labels"].annotations is not None
    assert tools["list_labels"].annotations.read_only_hint is True
    assert tools["create_label"].annotations is not None
    assert tools["create_label"].annotations.read_only_hint is False
    assert tools["edit_label"].annotations is not None
    assert tools["edit_label"].annotations.read_only_hint is False
    assert tools["edit_label"].annotations.idempotent_hint is False
    assert tools["delete_label"].annotations is not None
    assert tools["delete_label"].annotations.destructive_hint is True
    assert create_rx.read_only_hint is False
    assert create_rx.idempotent_hint is True
    assert delete_rx.destructive_hint is True
    manual_merge = tools["mark_pull_request_merged"].annotations
    assert manual_merge is not None
    assert manual_merge.read_only_hint is False
    assert manual_merge.idempotent_hint is False
    assert tools["approve_pipeline"].annotations is not None
    assert tools["approve_pipeline"].annotations.read_only_hint is False
    assert tools["retry_pipeline"].output_schema is not None
    assert tools["pipeline_logs"].output_schema is not None
    assert "stopReason" in tools["pipeline_logs"].output_schema["properties"]
    assert tools["list_secrets"].annotations is not None
    assert tools["list_secrets"].annotations.read_only_hint is True
    assert tools["delete_secret"].annotations is not None
    assert tools["delete_secret"].annotations.destructive_hint is True


async def test_list_and_delete_secrets(client: Client, fake_tg: FakeTG) -> None:
    fake_tg.configure(
        stdout=json.dumps(
            {
                "items": [
                    {
                        "key": "DEPLOY_TOKEN",
                        "createdAt": "2026-12-01T00:00:00Z",
                        "createdBy": {
                            "did": "did:plc:alice",
                            "handle": "alice.example",
                        },
                    }
                ]
            }
        )
    )
    listed = await client.call_tool("list_secrets", {"repo": "alice.example/repo"})
    assert listed.structured_content == {
        "items": [
            {
                "key": "DEPLOY_TOKEN",
                "createdAt": "2026-12-01T00:00:00Z",
                "createdBy": {"did": "did:plc:alice", "handle": "alice.example"},
            }
        ]
    }
    assert fake_tg.requests[0]["arguments"] == [
        "--json",
        "secret",
        "list",
        "--",
        "alice.example/repo",
    ]

    fake_tg.configure(stdout=json.dumps({"key": "DEPLOY_TOKEN", "deleted": True}))
    deleted = await client.call_tool(
        "delete_secret", {"repo": "alice.example/repo", "key": "DEPLOY_TOKEN"}
    )
    assert deleted.structured_content == {"key": "DEPLOY_TOKEN", "deleted": True}
    assert fake_tg.requests[1]["arguments"] == [
        "--json",
        "secret",
        "delete",
        "--repo=alice.example/repo",
        "--",
        "DEPLOY_TOKEN",
    ]


async def test_delete_secret_rejects_invalid_key(
    client: Client, fake_tg: FakeTG
) -> None:
    with pytest.raises(ToolError):
        await client.call_tool(
            "delete_secret", {"repo": "alice.example/repo", "key": "bad-key"}
        )
    assert len(fake_tg.requests) == 0


async def test_pending_attestation_tools(client: Client, fake_tg: FakeTG) -> None:
    fake_tg.configure(
        stdout='{"items":[],"warnings":["invalid queue entry left in place"]}'
    )
    listed = await client.call_tool("list_pending_attestations", {})
    assert listed.structured_content == {
        "items": [],
        "warnings": ["invalid queue entry left in place"],
    }
    assert fake_tg.requests[0]["arguments"] == [
        "--json",
        "auth",
        "attestations",
        "list",
    ]
    fake_tg.configure(stdout='{"retried":1,"pending":1,"warnings":["PDS unavailable"]}')
    retried = await client.call_tool("retry_pending_attestations", {})
    assert retried.structured_content is not None
    assert retried.structured_content["pending"] == 1
    assert fake_tg.requests[-1]["arguments"] == [
        "--json",
        "auth",
        "attestations",
        "retry",
    ]


async def test_saved_write_preserves_warning(client: Client, fake_tg: FakeTG) -> None:
    fake_tg.configure(
        stdout='{"rkey":"key","uri":"at://saved","warnings":["attestation pending"]}'
    )
    result = await client.call_tool(
        "create_issue", {"repo": "alice.example/repo", "title": "Saved"}
    )
    assert result.structured_content is not None
    assert result.structured_content["warnings"] == ["attestation pending"]
    assert len(fake_tg.requests) == 1


async def test_rolled_back_write_surfaces_error_without_retry(
    client: Client, fake_tg: FakeTG
) -> None:
    fake_tg.configure(
        exit_code=1,
        stderr="attestation failed for at://did:plc:repo/org.tangled.track.ticket/k and the knot write was rolled back: PDS offline",
    )
    with pytest.raises(ToolError, match="rolled back"):
        await client.call_tool(
            "create_issue", {"repo": "alice.example/repo", "title": "Rolled back"}
        )
    assert len(fake_tg.requests) == 1


@pytest.mark.parametrize(
    "tool, payload, expected_command",
    [
        (
            "approve_pipeline",
            {"pipeline": "opaque-id", "approvalRequested": True},
            "approve",
        ),
        (
            "retry_pipeline",
            {"pipeline": "new-id", "originalPipeline": "opaque-id"},
            "retry",
        ),
    ],
)
async def test_pipeline_approval_and_retry_tools(
    client: Client,
    fake_tg: FakeTG,
    tool: str,
    payload: dict[str, Any],
    expected_command: str,
) -> None:
    fake_tg.configure(stdout=json.dumps(payload))
    await client.call_tool(
        tool, {"repo": "alice.example/repo", "pipeline_id": "opaque-id"}
    )
    assert fake_tg.requests[0]["arguments"] == [
        "--json",
        "pipeline",
        expected_command,
        "--repo=alice.example/repo",
        "--",
        "opaque-id",
    ]


async def test_retry_pipeline_failed_flag(client: Client, fake_tg: FakeTG) -> None:
    fake_tg.configure(
        stdout=json.dumps(
            {
                "pipeline": "new-id",
                "originalPipeline": "opaque-id",
                "workflows": ["ci.yml", "lint.yml"],
            }
        )
    )
    result = await client.call_tool(
        "retry_pipeline",
        {"repo": "alice.example/repo", "pipeline_id": "opaque-id", "failed": True},
    )
    assert fake_tg.requests[0]["arguments"] == [
        "--json",
        "pipeline",
        "retry",
        "--repo=alice.example/repo",
        "--failed",
        "--",
        "opaque-id",
    ]
    assert result.structured_content == {
        "pipeline": "new-id",
        "originalPipeline": "opaque-id",
        "workflows": ["ci.yml", "lint.yml"],
    }


async def test_retry_pipeline_rejects_failed_with_workflows(
    client: Client, fake_tg: FakeTG
) -> None:
    with pytest.raises(ToolError, match="failed cannot be combined with workflows"):
        await client.call_tool(
            "retry_pipeline",
            {
                "repo": "alice.example/repo",
                "pipeline_id": "opaque-id",
                "workflows": ["ci.yml"],
                "failed": True,
            },
        )
    assert fake_tg.requests == []


async def test_trigger_pipeline_accepts_sha256_without_checkout(
    client: Client, fake_tg: FakeTG
) -> None:
    commit = "a" * 64
    fake_tg.configure(stdout=json.dumps({"pipeline": "opaque-id", "commit": commit}))
    await client.call_tool(
        "trigger_pipeline", {"repo": "alice.example/repo", "revision": commit}
    )
    assert fake_tg.requests[0]["arguments"][-1] == commit


@pytest.mark.parametrize("tool", ["edit_issue", "edit_pull_request"])
async def test_expected_cid_is_passed_to_edit(
    client: Client, fake_tg: FakeTG, tool: str
) -> None:
    fake_tg.configure(stdout='{"rkey":"key","cid":"version","uri":"at://example"}')
    result = await client.call_tool(
        tool,
        {
            "repo": "alice.example/repo",
            "rkey": "key",
            "title": "New",
            "expected_cid": "version",
        },
    )
    assert "--expected-cid=version" in fake_tg.requests[0]["arguments"]
    assert result.structured_content is not None
    assert result.structured_content["cid"] == "version"


async def test_trigger_pipeline_preserves_all_scheduled_pipelines(
    client: Client, fake_tg: FakeTG
) -> None:
    commit = "a" * 64
    fake_tg.configure(
        stdout=json.dumps(
            {
                "pipeline": "first",
                "pipelines": ["first", "second"],
                "message": "Started verification",
                "commit": commit,
            }
        )
    )
    result = await client.call_tool(
        "trigger_pipeline", {"repo": "alice.example/repo", "revision": commit}
    )
    assert result.structured_content is not None
    assert result.structured_content["pipeline"] == "first"
    assert result.structured_content["pipelines"] == ["first", "second"]
    assert result.structured_content["message"] == "Started verification"


async def test_trigger_pipeline_passes_explicit_ref_and_repeatable_inputs(
    client: Client, fake_tg: FakeTG
) -> None:
    commit = "a" * 40
    inputs = [
        {"key": "ENVIRONMENT", "value": "staging"},
        {"key": "TAGS", "value": "alpha,beta=gamma"},
        {"key": "ENVIRONMENT", "value": "production"},
    ]
    fake_tg.configure(
        stdout=json.dumps(
            {
                "pipeline": "first",
                "pipelines": ["first"],
                "commit": commit,
                "ref": "refs/tags/v1.0.0",
                "workflows": ["deploy.yml"],
                "inputs": inputs,
            }
        )
    )
    result = await client.call_tool(
        "trigger_pipeline",
        {
            "repo": "alice.example/repo",
            "revision": commit,
            "ref": "refs/tags/v1.0.0",
            "workflows": ["deploy.yml"],
            "inputs": inputs,
        },
    )
    assert fake_tg.requests[0]["arguments"] == [
        "--json",
        "pipeline",
        "trigger",
        "--repo=alice.example/repo",
        "--ref=refs/tags/v1.0.0",
        "--workflow=deploy.yml",
        "--input=ENVIRONMENT=staging",
        "--input=TAGS=alpha,beta=gamma",
        "--input=ENVIRONMENT=production",
        "--",
        commit,
    ]
    assert result.structured_content is not None
    assert result.structured_content["ref"] == "refs/tags/v1.0.0"
    assert result.structured_content["inputs"] == inputs


async def test_trigger_pipeline_trims_explicit_ref(
    client: Client, fake_tg: FakeTG
) -> None:
    commit = "a" * 40
    fake_tg.configure(
        stdout=json.dumps(
            {
                "pipeline": "first",
                "pipelines": ["first"],
                "commit": commit,
                "ref": "refs/heads/main",
            }
        )
    )
    await client.call_tool(
        "trigger_pipeline",
        {"repo": "alice.example/repo", "revision": commit, "ref": " main "},
    )
    assert "--ref=main" in fake_tg.requests[0]["arguments"]


@pytest.mark.parametrize(
    "bad_args",
    [
        {"ref": "   "},
        {"ref": "bad ref"},
        {"ref": "bad\u00a0ref"},
        {"ref": "/main"},
        {"ref": "refs/heads/"},
        {"inputs": [{"key": "", "value": "x"}]},
        {"inputs": [{"key": "A=B", "value": "x"}]},
        {"inputs": [{"key": "BAD KEY", "value": "x"}]},
        {"inputs": [{"key": "A\u00a0B", "value": "x"}]},
        {"inputs": [{"key": "KEY", "value": "bad\x00val"}]},
    ],
)
async def test_trigger_pipeline_rejects_invalid_ref_or_inputs(
    client: Client, fake_tg: FakeTG, bad_args: dict[str, Any]
) -> None:
    with pytest.raises(ToolError):
        await client.call_tool(
            "trigger_pipeline",
            {"repo": "alice.example/repo", "revision": "a" * 40, **bad_args},
        )
    assert fake_tg.requests == []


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


async def test_issue_limit_exceeding_cli_int64_is_rejected(
    client: Client, fake_tg: FakeTG
) -> None:
    fake_tg.configure(stdout='{"items":[]}')
    with pytest.raises(ToolError):
        await client.call_tool(
            "list_issues", {"repo": "alice.example/repo", "limit": 2**63}
        )
    assert not fake_tg.requests


async def test_pipeline_preserves_trigger_object(
    client: Client, fake_tg: FakeTG
) -> None:
    trigger = {"ref": None, "source_branch": "main", "details": {"attempt": 2}}
    fake_tg.configure(
        stdout=json.dumps(
            {
                "id": "p",
                "commit": "c",
                "workflows": [],
                "trigger": trigger,
            }
        )
    )
    result = await client.call_tool("pipeline_status", {"repo": "alice.example/repo"})
    assert result.structured_content is not None
    assert result.structured_content["trigger"] == trigger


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


async def test_private_repo_create_edit_and_fork(
    client: Client, fake_tg: FakeTG
) -> None:
    fake_tg.configure(
        stdout=json.dumps(
            {
                "repoDid": "did:plc:priv",
                "declared": True,
                "private": True,
                "handle": "alice.example",
                "name": "secret",
                "uri": "at://did:plc:priv/org.tangled.repo.manifest/self",
                "knot": "knot.priv.example",
                "cloned": False,
                "pushed": False,
            }
        )
    )
    created = await client.call_tool(
        "create_repo",
        {"name": "secret", "knot": "knot.priv.example", "private": True},
    )
    assert created.structured_content is not None
    assert created.structured_content["private"] is True
    create_args = fake_tg.requests[0]["arguments"]
    assert create_args[:3] == ["--json", "repo", "create"]
    assert "--knot=knot.priv.example" in create_args
    assert "--private" in create_args
    assert create_args[-2:] == ["--", "secret"]

    fake_tg.configure(
        stdout=json.dumps(
            {
                "uri": "at://did:plc:priv/org.tangled.repo.manifest/self",
                "description": "",
            }
        )
    )
    await client.call_tool(
        "edit_repo", {"repo": "alice.example/secret", "visibility": "public"}
    )
    assert fake_tg.requests[1]["arguments"] == [
        "--json",
        "repo",
        "edit",
        "--visibility=public",
        "--",
        "alice.example/secret",
    ]

    fake_tg.configure(
        stdout=json.dumps(
            {
                "repoDid": "did:plc:fork",
                "declared": True,
                "private": True,
                "importStatus": "present",
                "handle": "alice.example",
                "name": "secret-fork",
                "uri": "at://did:plc:fork/org.tangled.repo.manifest/self",
                "knot": "knot.priv.example",
            }
        )
    )
    forked = await client.call_tool(
        "fork_repo",
        {"repo": "alice.example/secret", "name": "secret-fork", "private": True},
    )
    assert forked.structured_content is not None
    assert forked.structured_content["private"] is True
    assert fake_tg.requests[2]["arguments"] == [
        "--json",
        "repo",
        "fork",
        "--private",
        "--",
        "alice.example/secret",
        "secret-fork",
    ]


async def test_pipeline_filters_statuses_and_spindle_info(
    client: Client, fake_tg: FakeTG
) -> None:
    commit = "a" * 40
    fake_tg.configure(stdout="[]")
    await client.call_tool(
        "list_pipelines",
        {
            "repo": "alice.example/repo",
            "commits": [commit],
            "revisions": ["main", "v0.12.0"],
            "triggers": ["pr", "manual"],
            "limit": 5,
        },
    )
    assert fake_tg.requests[0]["arguments"] == [
        "--json",
        "pipeline",
        "list",
        f"--commit={commit}",
        "--revision=main",
        "--revision=v0.12.0",
        "--trigger=pr",
        "--trigger=manual",
        "--limit",
        "5",
        "--",
        "alice.example/repo",
    ]

    fake_tg.configure(
        stdout=json.dumps(
            {"id": "p-branch", "commit": commit, "trigger": {}, "workflows": []}
        ),
        exit_code=0,
    )
    branch_status = await client.call_tool(
        "pipeline_status",
        {"repo": "alice.example/repo", "branch": "feat/ci"},
    )
    assert branch_status.structured_content is not None
    assert branch_status.structured_content["id"] == "p-branch"
    assert fake_tg.requests[1]["arguments"] == [
        "--json",
        "pipeline",
        "status",
        "--branch=feat/ci",
        "--",
        "alice.example/repo",
    ]

    fake_tg.configure(
        stdout=json.dumps({"items": [], "hasFailures": False}),
        exit_code=0,
    )
    statuses = await client.call_tool(
        "pipeline_statuses",
        {"repo": "alice.example/repo", "commits": [commit]},
    )
    assert statuses.structured_content == {"items": [], "hasFailures": False}
    assert fake_tg.requests[2]["arguments"] == [
        "--json",
        "pipeline",
        "status",
        f"--commit={commit}",
        "--",
        "alice.example/repo",
    ]

    fake_tg.configure(
        stdout=json.dumps(
            {
                "host": "https://spindle.example",
                "did": "did:web:spindle.example",
                "version": "1.0.0",
                "capabilities": ["tangled1.0"],
                "healthy": True,
                "healthStatus": 200,
                "healthLatencyMs": 10,
            }
        )
    )
    info = await client.call_tool("spindle_info", {"host": "spindle.example"})
    assert info.structured_content is not None
    assert info.structured_content["healthy"] is True
    assert fake_tg.requests[3]["arguments"] == [
        "--json",
        "pipeline",
        "spindle",
        "--public-only",
        "--host=spindle.example",
    ]


@pytest.mark.parametrize(
    "tool, extra_args, payload, expected_prefix",
    [
        (
            "view_issue",
            {},
            {
                "rkey": "122",
                "title": "Bug",
                "state": "open",
                "author": {"did": "did:plc:alice", "handle": "alice.example"},
                "createdAt": "2026-01-01T00:00:00Z",
            },
            ["--json", "issue", "view"],
        ),
        (
            "edit_issue",
            {"title": "Updated"},
            {"rkey": "122", "uri": "at://did:plc:repo/org.tangled.track.ticket/122"},
            ["--json", "issue", "edit", "--title=Updated"],
        ),
        (
            "comment_on_issue",
            {"body": "Hello"},
            {"rkey": "c1", "uri": "at://did:plc:repo/org.tangled.feed.comment/c1"},
            ["--json", "issue", "comment", "--body=Hello"],
        ),
        (
            "close_issue",
            {},
            {"rkey": "122", "state": "closed"},
            ["--json", "issue", "close"],
        ),
        (
            "complete_issue",
            {},
            {"rkey": "122", "state": "completed"},
            ["--json", "issue", "complete"],
        ),
        (
            "reopen_issue",
            {},
            {"rkey": "122", "state": "open"},
            ["--json", "issue", "reopen"],
        ),
        (
            "delete_issue",
            {},
            {
                "rkey": "122",
                "uri": "at://did:plc:repo/org.tangled.track.ticket/122",
                "deleted": True,
            },
            ["--json", "issue", "delete", "--yes"],
        ),
    ],
)
@pytest.mark.parametrize(
    "ref",
    [
        "https://tangled.org/aly.gg/tg/issues/122",
        "at://did:plc:repo/org.tangled.track.ticket/122",
    ],
)
async def test_issue_tools_accept_url_and_at_uri_without_repo(
    client: Client,
    fake_tg: FakeTG,
    tool: str,
    extra_args: dict[str, Any],
    payload: dict[str, Any],
    expected_prefix: list[str],
    ref: str,
) -> None:
    fake_tg.configure(stdout=json.dumps(payload))
    await client.call_tool(tool, {"rkey": ref, **extra_args})
    assert fake_tg.requests[0]["arguments"] == [*expected_prefix, "--", ref]


@pytest.mark.parametrize(
    "tool, extra_args, payload, expected_prefix",
    [
        (
            "view_pull_request",
            {},
            {
                "rkey": "123",
                "title": "PR",
                "state": "open",
                "author": {"did": "did:plc:alice", "handle": "alice.example"},
                "createdAt": "2026-01-01T00:00:00Z",
            },
            ["--json", "pr", "view"],
        ),
        (
            "diff_pull_request",
            {},
            {"patch": "diff --git a/a b/a\n"},
            ["--json", "pr", "diff"],
        ),
        (
            "edit_pull_request",
            {"title": "Updated"},
            {"rkey": "123", "uri": "at://did:plc:repo/org.tangled.track.ticket/123"},
            ["--json", "pr", "edit", "--title=Updated"],
        ),
        (
            "comment_on_pull_request",
            {"body": "LGTM"},
            {"rkey": "c1", "uri": "at://did:plc:repo/org.tangled.feed.comment/c1"},
            ["--json", "pr", "comment", "--body=LGTM"],
        ),
        (
            "close_pull_request",
            {},
            {"rkey": "123", "state": "closed"},
            ["--json", "pr", "close"],
        ),
        (
            "reopen_pull_request",
            {},
            {"rkey": "123", "state": "open"},
            ["--json", "pr", "reopen"],
        ),
        (
            "mark_pull_request_merged",
            {},
            {"rkey": "123", "state": "merged"},
            ["--json", "pr", "mark-merged"],
        ),
        (
            "merge_pull_request",
            {},
            {"rkey": "123", "merged": True, "statusRecorded": True},
            ["--json", "pr", "merge"],
        ),
        (
            "delete_pull_request",
            {"expected_cid": "bafycid", "force": True},
            {"rkey": "123", "uri": "at://did:plc:repo/org.tangled.track.ticket/123"},
            ["--json", "pr", "delete", "--yes", "--expected-cid=bafycid", "--force"],
        ),
    ],
)
@pytest.mark.parametrize(
    "ref",
    [
        "https://tangled.org/aly.gg/tg/pulls/123/latest",
        "at://did:plc:repo/org.tangled.track.ticket/123",
    ],
)
async def test_pull_tools_accept_url_and_at_uri_without_repo(
    client: Client,
    fake_tg: FakeTG,
    tool: str,
    extra_args: dict[str, Any],
    payload: dict[str, Any],
    expected_prefix: list[str],
    ref: str,
) -> None:
    fake_tg.configure(stdout=json.dumps(payload))
    await client.call_tool(tool, {"rkey": ref, **extra_args})
    assert fake_tg.requests[0]["arguments"] == [*expected_prefix, "--", ref]


async def test_mcp_accepts_uppercase_url_scheme_and_surrounding_whitespace(
    client: Client, fake_tg: FakeTG
) -> None:
    payload = {
        "rkey": "122",
        "title": "Bug",
        "state": "open",
        "author": {"did": "did:plc:alice", "handle": "alice.example"},
        "createdAt": "2026-01-01T00:00:00Z",
    }
    for ref in (
        "HTTPS://tangled.org/aly.gg/tg/issues/122",
        "  https://tangled.org/aly.gg/tg/issues/122  ",
    ):
        fake_tg.configure(stdout=json.dumps(payload))
        await client.call_tool("view_issue", {"rkey": ref})
    assert fake_tg.requests[0]["arguments"] == [
        "--json",
        "issue",
        "view",
        "--",
        "HTTPS://tangled.org/aly.gg/tg/issues/122",
    ]
    assert fake_tg.requests[1]["arguments"] == [
        "--json",
        "issue",
        "view",
        "--",
        "  https://tangled.org/aly.gg/tg/issues/122  ",
    ]


async def test_git_and_watch_pr_tools_accept_url_without_repo_and_reject_plain_rkey_without_repo(
    client: Client, fake_tg: FakeTG, tmp_path: Path
) -> None:
    url = "https://tangled.org/aly.gg/tg/pulls/123/latest"
    fake_tg.configure(
        stdout='{"rkey":"123","uri":"at://did:plc:repo/org.tangled.review.patch/1","version":1}'
    )
    await client.call_tool(
        "update_pull_request", {"rkey": url, "working_directory": str(tmp_path)}
    )
    assert fake_tg.requests[0]["arguments"] == ["--json", "pr", "update", "--", url]

    fake_tg.configure(stdout='{"rkey":"123","branch":"pr-123"}')
    await client.call_tool(
        "checkout_pull_request", {"rkey": url, "working_directory": str(tmp_path)}
    )
    assert fake_tg.requests[1]["arguments"] == ["--json", "pr", "checkout", "--", url]

    fake_tg.configure(
        stdout='{"events":[],"cursor":"cur","stopReason":"timeout","errors":[],"coverage":{}}'
    )
    await client.call_tool("watch_pull_request", {"rkey": url})
    assert "--repo" not in " ".join(fake_tg.requests[2]["arguments"])
    assert fake_tg.requests[2]["arguments"][-2:] == ["--", url]

    # Plain rkey without repo must fail before launching tg.
    before = len(fake_tg.requests)
    for tool, args in (
        ("view_issue", {"rkey": "122"}),
        ("delete_issue", {"rkey": "122"}),
        ("view_pull_request", {"rkey": "123"}),
        ("delete_pull_request", {"rkey": "123"}),
        ("update_pull_request", {"rkey": "123", "working_directory": str(tmp_path)}),
        ("checkout_pull_request", {"rkey": "123", "working_directory": str(tmp_path)}),
        ("watch_pull_request", {"rkey": "123"}),
    ):
        with pytest.raises(ToolError, match="Provide repo"):
            await client.call_tool(tool, args)
    assert len(fake_tg.requests) == before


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


async def test_collaborators_permissions_bare_did_and_create_options(
    client: Client, fake_tg: FakeTG
) -> None:
    fake_tg.configure(
        stdout=json.dumps(
            {
                "items": [
                    {
                        "subject": {"did": "did:plc:bob", "handle": "bob.example"},
                        "addedBy": {"did": "did:plc:alice", "handle": "alice.example"},
                        "createdAt": "2026-01-01T00:00:00Z",
                        "effectiveSince": "2026-01-01T00:00:00Z",
                    }
                ],
                "total": 1,
            }
        )
    )
    collabs = await client.call_tool("list_collaborators", {"repo": "did:plc:repo123"})
    assert collabs.structured_content is not None
    assert collabs.structured_content["total"] == 1
    assert fake_tg.requests[0]["arguments"] == [
        "--json",
        "repo",
        "collaborators",
        "--",
        "did:plc:repo123",
    ]

    fake_tg.configure(
        stdout=json.dumps(
            {
                "repoDid": "did:plc:repo123",
                "viewer": "did:plc:bob",
                "role": "collaborator",
                "canPush": True,
                "canContribute": True,
                "contributionPolicy": "members",
            }
        )
    )
    perms = await client.call_tool("repo_permissions", {"repo": "did:plc:repo123"})
    assert perms.structured_content is not None
    assert perms.structured_content["role"] == "collaborator"
    assert fake_tg.requests[1]["arguments"] == [
        "--json",
        "repo",
        "permissions",
        "--",
        "did:plc:repo123",
    ]

    fake_tg.configure(
        stdout=json.dumps(
            {
                "repoDid": "did:plc:new",
                "declared": True,
                "handle": "alice.example",
                "name": "demo",
                "uri": "at://did:plc:new/org.tangled.repo.manifest/self",
                "knot": "knot1.tangled.sh",
                "cloned": False,
                "pushed": False,
                "defaultBranch": "main",
            }
        )
    )
    await client.call_tool(
        "create_repo",
        {
            "name": "demo",
            "spindle": "spindle.example",
            "default_branch": "main",
        },
    )
    assert fake_tg.requests[2]["arguments"] == [
        "--json",
        "repo",
        "create",
        "--description=",
        "--spindle=spindle.example",
        "--default-branch=main",
        "--remote=origin",
        "--",
        "demo",
    ]

    fake_tg.configure(
        stdout=json.dumps(
            {
                "repoDid": "did:plc:meta",
                "declared": True,
                "handle": "alice.example",
                "name": "meta",
                "uri": "at://did:plc:meta/org.tangled.repo.manifest/self",
                "knot": "knot1.tangled.sh",
                "cloned": False,
                "pushed": False,
            }
        )
    )
    await client.call_tool(
        "create_repo",
        {
            "name": "meta",
            "website": "https://example.com/meta",
            "topics": ["go", "atproto", "a,b"],
        },
    )
    assert fake_tg.requests[3]["arguments"] == [
        "--json",
        "repo",
        "create",
        "--description=",
        "--website=https://example.com/meta",
        "--remote=origin",
        "--topic=go",
        "--topic=atproto",
        "--topic=a,b",
        "--",
        "meta",
    ]


async def test_add_and_remove_collaborator(client: Client, fake_tg: FakeTG) -> None:
    fake_tg.configure(
        stdout=json.dumps(
            {
                "repo": "alice.example/repo",
                "repoDid": "did:plc:repo123",
                "subject": {"did": "did:plc:bob", "handle": "bob.example"},
                "uri": "at://did:plc:repo123/org.tangled.graph.collaborator/did:plc:bob",
                "action": "added",
            }
        )
    )
    added = await client.call_tool(
        "add_collaborator", {"repo": "alice.example/repo", "account": "bob.example"}
    )
    assert added.structured_content == {
        "repo": "alice.example/repo",
        "repoDid": "did:plc:repo123",
        "subject": {"did": "did:plc:bob", "handle": "bob.example"},
        "uri": "at://did:plc:repo123/org.tangled.graph.collaborator/did:plc:bob",
        "action": "added",
    }
    assert fake_tg.requests[0]["arguments"] == [
        "--json",
        "repo",
        "collaborators",
        "add",
        "--repo=alice.example/repo",
        "--",
        "bob.example",
    ]

    fake_tg.configure(
        stdout=json.dumps(
            {
                "repo": "alice.example/repo",
                "repoDid": "did:plc:repo123",
                "subject": {"did": "did:plc:bob", "handle": "bob.example"},
                "uri": "at://did:plc:repo123/org.tangled.graph.collaborator/did:plc:bob",
                "action": "removed",
            }
        )
    )
    removed = await client.call_tool(
        "remove_collaborator", {"repo": "did:plc:repo123", "account": "did:plc:bob"}
    )
    assert removed.structured_content is not None
    assert removed.structured_content["action"] == "removed"
    assert fake_tg.requests[1]["arguments"] == [
        "--json",
        "repo",
        "collaborators",
        "remove",
        "--repo=did:plc:repo123",
        "--",
        "did:plc:bob",
    ]


async def test_actor_profile_activity_search_and_latest_commit(
    client: Client, fake_tg: FakeTG
) -> None:
    fake_tg.configure(
        stdout=json.dumps(
            {
                "did": "did:plc:alice",
                "handle": "alice.test",
                "hasProfile": True,
                "uri": "at://did:plc:alice/org.tangled.actor.profile/self",
                "description": "Builder",
                "location": "NYC",
            }
        )
    )
    prof = await client.call_tool("actor_profile", {"actor": "alice.test"})
    assert prof.structured_content is not None
    assert prof.structured_content["hasProfile"] is True
    assert fake_tg.requests[0]["arguments"] == [
        "--json",
        "actor",
        "profile",
        "--",
        "alice.test",
    ]

    fake_tg.configure(
        stdout=json.dumps(
            {
                "did": "did:plc:alice",
                "handle": "alice.test",
                "months": [
                    {
                        "start": "2026-10-01T00:00:00Z",
                        "commits": 4,
                        "commitRepoCount": 1,
                    }
                ],
                "truncated": False,
            }
        )
    )
    act = await client.call_tool("actor_activity", {"actor": "alice.test", "months": 3})
    assert act.structured_content is not None
    assert act.structured_content["months"][0]["commits"] == 4
    assert fake_tg.requests[1]["arguments"] == [
        "--json",
        "actor",
        "activity",
        "--months=3",
        "--",
        "alice.test",
    ]

    fake_tg.configure(
        stdout=json.dumps(
            {
                "actors": [
                    {
                        "did": "did:plc:alice",
                        "handle": "alice.test",
                        "uri": "at://did:plc:alice/org.tangled.actor.profile/self",
                    }
                ]
            }
        )
    )
    found = await client.call_tool("search_actors", {"prefix": "ali", "limit": 5})
    assert found.structured_content is not None
    assert len(found.structured_content["actors"]) == 1
    assert fake_tg.requests[2]["arguments"] == [
        "--json",
        "actor",
        "search",
        "--limit=5",
        "--",
        "ali",
    ]

    fake_tg.configure(
        stdout=json.dumps(
            {
                "did": "did:plc:alice",
                "hostKind": "pds",
                "host": "https://pds.example",
                "cid": "bafycid",
                "rev": "3m7k6x2abc222",
                "time": "2026-10-01T00:00:00Z",
            }
        )
    )
    commit = await client.call_tool("latest_commit", {"target": "alice.test"})
    assert commit.structured_content is not None
    assert commit.structured_content["hostKind"] == "pds"
    assert fake_tg.requests[3]["arguments"] == [
        "--json",
        "actor",
        "latest-commit",
        "--public-only",
        "--",
        "alice.test",
    ]


async def test_knot_identity_and_record_inspection_tools(
    client: Client, fake_tg: FakeTG
) -> None:
    fake_tg.configure(
        stdout=json.dumps(
            {
                "host": "knot1.example",
                "did": "did:web:knot1.example",
                "capabilities": ["knot-social-writes"],
                "healthy": True,
                "healthStatus": 200,
            }
        )
    )
    kinfo = await client.call_tool("knot_info", {"knot": "knot1.example"})
    assert kinfo.structured_content is not None
    assert kinfo.structured_content["healthy"] is True
    assert fake_tg.requests[0]["arguments"] == [
        "--json",
        "knot",
        "info",
        "--public-only",
        "--",
        "knot1.example",
    ]

    fake_tg.configure(
        stdout=json.dumps(
            {
                "host": "knot1.example",
                "knotDid": "did:web:knot1.example",
                "items": [{"did": "did:plc:alice", "handle": "alice.test"}],
                "cursor": "next-member",
            }
        )
    )
    kmembers = await client.call_tool(
        "knot_members", {"knot": "knot1.example", "limit": 25, "cursor": "c1"}
    )
    assert kmembers.structured_content is not None
    assert len(kmembers.structured_content["items"]) == 1
    assert kmembers.structured_content["cursor"] == "next-member"
    assert fake_tg.requests[1]["arguments"] == [
        "--json",
        "knot",
        "members",
        "--public-only",
        "--limit=25",
        "--cursor=c1",
        "--",
        "knot1.example",
    ]

    fake_tg.configure(
        stdout=json.dumps(
            {
                "did": "did:plc:repo",
                "kind": "repo",
                "knot": "knot1.example",
                "services": [],
            }
        )
    )
    ident = await client.call_tool("inspect_identity", {"identifier": "did:plc:repo"})
    assert ident.structured_content is not None
    assert ident.structured_content["kind"] == "repo"
    assert fake_tg.requests[2]["arguments"] == [
        "--json",
        "identity",
        "--",
        "did:plc:repo",
    ]

    uri = "at://did:plc:repo/org.tangled.track.ticket/1"
    fake_tg.configure(
        stdout=json.dumps(
            {
                "uri": uri,
                "cid": "bafy1",
                "hostKind": "knot",
                "host": "https://knot1.example",
                "value": {"title": "hi"},
            }
        )
    )
    rec = await client.call_tool("get_record", {"uri": uri})
    assert rec.structured_content is not None
    assert rec.structured_content["hostKind"] == "knot"
    assert fake_tg.requests[3]["arguments"] == [
        "--json",
        "record",
        "get",
        "--public-only",
        "--",
        uri,
    ]

    fake_tg.configure(
        stdout=json.dumps(
            {
                "did": "did:plc:repo",
                "collection": "org.tangled.track.ticket",
                "hostKind": "knot",
                "host": "https://knot1.example",
                "items": [],
            }
        )
    )
    listed = await client.call_tool(
        "list_records",
        {"did": "did:plc:repo", "collection": "org.tangled.track.ticket", "limit": 20},
    )
    assert listed.structured_content is not None
    assert fake_tg.requests[4]["arguments"] == [
        "--json",
        "record",
        "list",
        "--public-only",
        "--limit=20",
        "--",
        "did:plc:repo",
        "org.tangled.track.ticket",
    ]

    fake_tg.configure(
        stdout=json.dumps(
            {
                "uri": uri,
                "host": "https://knot1.example",
                "versions": [
                    {
                        "changeId": "c1",
                        "editor": "did:plc:alice",
                        "createdAt": "2026-10-01T00:00:00Z",
                        "cid": "bafy1",
                        "attested": True,
                    }
                ],
            }
        )
    )
    hist = await client.call_tool(
        "record_history", {"uri": uri, "include_values": True}
    )
    assert hist.structured_content is not None
    assert hist.structured_content["versions"][0]["attested"] is True
    assert fake_tg.requests[5]["arguments"] == [
        "--json",
        "record",
        "history",
        "--public-only",
        "--values",
        "--",
        uri,
    ]


async def test_remote_git_read_tools(client: Client, fake_tg: FakeTG) -> None:
    fake_tg.configure(
        stdout=json.dumps(
            {
                "repo": "did:plc:repo",
                "source": "bobbin",
                "ref": "HEAD",
                "path": "src",
                "entries": [
                    {
                        "name": "main.go",
                        "path": "src/main.go",
                        "kind": "file",
                        "size": 42,
                    }
                ],
            }
        )
    )
    tree = await client.call_tool(
        "repo_tree", {"repo": "alice.example/repo", "ref": "main", "path": "src"}
    )
    assert tree.structured_content is not None
    assert fake_tg.requests[0]["arguments"] == [
        "--json",
        "repo",
        "tree",
        "--ref=main",
        "--path=src",
        "--",
        "alice.example/repo",
    ]

    fake_tg.configure(
        stdout=json.dumps(
            {
                "repo": "did:plc:repo",
                "ref": "main",
                "path": "README.md",
                "size": 5,
                "encoding": "utf-8",
                "content": "hello",
            }
        )
    )
    blob = await client.call_tool(
        "repo_blob", {"repo": "alice.example/repo", "path": "README.md", "ref": "main"}
    )
    assert blob.structured_content is not None
    assert blob.structured_content["content"] == "hello"

    fake_tg.configure(
        stdout=json.dumps(
            {
                "repo": "did:plc:repo",
                "source": "bobbin",
                "ref": "main",
                "commits": [
                    {
                        "oid": "a" * 40,
                        "subject": "init",
                        "message": "init",
                        "author": {
                            "name": "Alice",
                            "email": "a@example.com",
                            "when": "2026-10-01T00:00:00Z",
                        },
                        "committer": {
                            "name": "Alice",
                            "email": "a@example.com",
                            "when": "2026-10-01T00:00:00Z",
                        },
                    }
                ],
            }
        )
    )
    commits = await client.call_tool(
        "repo_commits", {"repo": "alice.example/repo", "ref": "main", "limit": 5}
    )
    assert commits.structured_content is not None
    assert len(commits.structured_content["commits"]) == 1

    fake_tg.configure(
        stdout=json.dumps(
            {
                "repo": "did:plc:repo",
                "source": "bobbin",
                "defaultBranch": "main",
                "branches": [{"name": "main", "head": "a" * 40, "default": True}],
            }
        )
    )
    branches = await client.call_tool("repo_branches", {"repo": "alice.example/repo"})
    assert branches.structured_content is not None
    assert branches.structured_content["defaultBranch"] == "main"


async def test_edit_repo_topics_replace_clear_and_incremental(
    client: Client, fake_tg: FakeTG
) -> None:
    payload = json.dumps(
        {
            "uri": "at://did:plc:repo/org.tangled.repo.manifest/self",
            "description": "",
        }
    )

    fake_tg.configure(stdout=payload)
    await client.call_tool(
        "edit_repo",
        {
            "repo": "alice.example/repo",
            "topics": ["go", "one,two", 'say "hi"'],
        },
    )
    assert fake_tg.requests[0]["arguments"] == [
        "--json",
        "repo",
        "edit",
        "--topic=go",
        "--topic=one,two",
        '--topic=say "hi"',
        "--",
        "alice.example/repo",
    ]

    fake_tg.configure(stdout=payload)
    await client.call_tool("edit_repo", {"repo": "alice.example/repo", "topics": []})
    assert fake_tg.requests[1]["arguments"] == [
        "--json",
        "repo",
        "edit",
        "--no-topics",
        "--",
        "alice.example/repo",
    ]

    fake_tg.configure(stdout=payload)
    await client.call_tool(
        "edit_repo",
        {
            "repo": "alice.example/repo",
            "add_topics": ["go", "one,two"],
            "remove_topics": ["old"],
        },
    )
    assert fake_tg.requests[2]["arguments"] == [
        "--json",
        "repo",
        "edit",
        "--add-topic=go",
        "--add-topic=one,two",
        "--remove-topic=old",
        "--",
        "alice.example/repo",
    ]


@pytest.mark.parametrize(
    "arguments",
    [
        {"repo": "alice.example/repo"},
        {"repo": "alice.example/repo", "topics": ["go"], "add_topics": ["cli"]},
        {"repo": "alice.example/repo", "topics": ["go"], "remove_topics": ["cli"]},
        {"repo": "alice.example/repo", "topics": ["go"], "add_labels": ["cli"]},
        {"repo": "alice.example/repo", "topics": ["go"], "remove_labels": ["cli"]},
        {"repo": "alice.example/repo", "topics": [], "add_topics": ["cli"]},
        {"repo": "alice.example/repo", "topics": [], "remove_labels": ["cli"]},
        {"repo": "alice.example/repo", "topics": ["   "]},
        {"repo": "alice.example/repo", "topics": ["go\x00bad"]},
        {"repo": "alice.example/repo", "add_topics": ["go\x00bad"]},
        {"repo": "alice.example/repo", "remove_topics": ["go\x00bad"]},
        {"repo": "alice.example/repo", "add_labels": ["go\x00bad"]},
        {"repo": "alice.example/repo", "remove_labels": ["go\x00bad"]},
    ],
)
async def test_edit_repo_topics_validation_errors(
    client: Client, fake_tg: FakeTG, arguments: dict[str, Any]
) -> None:
    with pytest.raises(ToolError):
        await client.call_tool("edit_repo", arguments)
    assert fake_tg.requests == []


async def test_auth_status_and_list_accounts_pinned(
    client: Client, fake_tg: FakeTG
) -> None:
    from tgmcp.models import AuthSetupGitResult

    fake_tg.configure(
        stdout=json.dumps(
            {
                "authenticated": True,
                "status": "active",
                "did": "did:plc:alice",
                "handle": "alice.example",
                "pinned": True,
            }
        )
    )
    status = await client.call_tool("auth_status", {})
    assert status.structured_content is not None
    assert status.structured_content["pinned"] is True

    fake_tg.configure(
        stdout=json.dumps(
            [
                {
                    "active": False,
                    "pinned": True,
                    "did": "did:plc:alice",
                    "handle": "alice.example",
                    "method": "oauth",
                }
            ]
        )
    )
    accounts = await client.call_tool("list_accounts", {})
    assert accounts.structured_content is not None
    assert accounts.structured_content["result"][0]["pinned"] is True

    parsed = AuthSetupGitResult.model_validate_json(
        json.dumps(
            {
                "repo": "alice.example/project",
                "knot": "knot1.tangled.sh",
                "credentialConfig": "credential.https://knot1.tangled.sh.helper",
                "useHttpPathConfig": "credential.https://knot1.tangled.sh.useHttpPath",
                "credentialConfigs": [
                    "credential.https://knot1.tangled.sh.helper",
                    "credential.https://tangled.org.helper",
                ],
                "useHttpPathConfigs": [
                    "credential.https://knot1.tangled.sh.useHttpPath",
                    "credential.https://tangled.org.useHttpPath",
                ],
                "helper": "!tg auth git-credential",
                "pinnedDid": "did:plc:alice",
                "pinnedHandle": "alice.example",
                "warnings": ['remote "origin" pushes over SSH'],
            }
        )
    )
    assert parsed.pinned_did == "did:plc:alice"
    assert parsed.credential_config == "credential.https://knot1.tangled.sh.helper"
    assert parsed.credential_configs == [
        "credential.https://knot1.tangled.sh.helper",
        "credential.https://tangled.org.helper",
    ]
    assert (
        parsed.use_http_path_config == "credential.https://knot1.tangled.sh.useHttpPath"
    )
    assert parsed.use_http_path_configs == [
        "credential.https://knot1.tangled.sh.useHttpPath",
        "credential.https://tangled.org.useHttpPath",
    ]
    assert parsed.warnings == ['remote "origin" pushes over SSH']


async def test_appview_xrpc_get_post_and_validation(
    client: Client, fake_tg: FakeTG
) -> None:
    fake_tg.configure(
        stdout=json.dumps(
            {
                "nsid": "org.tangled.repo.getReposByRepoDids",
                "method": "GET",
                "status": 200,
                "contentType": "application/json",
                "data": {"repos": [{"name": "tg"}]},
            }
        )
    )
    get_res = await client.call_tool(
        "appview_xrpc",
        {
            "nsid": "org.tangled.repo.getReposByRepoDids",
            "fields": ["dids=did:plc:aaa", "dids=did:plc:bbb"],
        },
    )
    assert get_res.structured_content is not None
    assert get_res.structured_content["status"] == 200
    assert get_res.structured_content["data"] == {"repos": [{"name": "tg"}]}
    assert fake_tg.requests[0]["arguments"] == [
        "--json",
        "api",
        "--method=get",
        "--field=dids=did:plc:aaa",
        "--field=dids=did:plc:bbb",
        "--",
        "org.tangled.repo.getReposByRepoDids",
    ]

    fake_tg.configure(
        stdout=json.dumps(
            {
                "nsid": "org.tangled.query.enrichResponse",
                "method": "POST",
                "status": 200,
                "contentType": "application/json",
                "data": {"data": {}, "output": {"ready": True}},
            }
        )
    )
    post_res = await client.call_tool(
        "appview_xrpc",
        {
            "nsid": "org.tangled.query.enrichResponse",
            "method": "post",
            "fields": [
                "xrpc=org.tangled.bobbin.getCoverage",
                'enrich=[{"type":"org.tangled.query.enrichResponse#count","source":"org.tangled.feed.star:subject"}]',
            ],
        },
    )
    assert post_res.structured_content is not None
    assert post_res.structured_content["method"] == "POST"
    assert post_res.structured_content["data"] == {
        "data": {},
        "output": {"ready": True},
    }
    assert fake_tg.requests[1]["arguments"] == [
        "--json",
        "api",
        "--method=post",
        "--field=xrpc=org.tangled.bobbin.getCoverage",
        '--field=enrich=[{"type":"org.tangled.query.enrichResponse#count","source":"org.tangled.feed.star:subject"}]',
        "--",
        "org.tangled.query.enrichResponse",
    ]

    fake_tg.configure(
        stdout=json.dumps(
            {
                "nsid": "org.tangled.temp.git.formatPatch",
                "method": "GET",
                "status": 200,
                "contentType": "text/plain",
                "encoding": "utf-8",
                "body": "diff --git a/a b/a\n",
            }
        )
    )
    text_res = await client.call_tool(
        "appview_xrpc",
        {"nsid": "org.tangled.temp.git.formatPatch"},
    )
    assert text_res.structured_content is not None
    assert text_res.structured_content["encoding"] == "utf-8"
    assert text_res.structured_content["body"] == "diff --git a/a b/a\n"

    with pytest.raises(ToolError):
        await client.call_tool("appview_xrpc", {"nsid": "../_ready"})
    with pytest.raises(ToolError):
        await client.call_tool(
            "appview_xrpc",
            {"nsid": ".".join(["a" * 60] * 5 + ["b" * 20])},
        )
    with pytest.raises(ToolError):
        await client.call_tool(
            "appview_xrpc",
            {"nsid": "org.tangled.bobbin.getCoverage", "method": "delete"},
        )
    with pytest.raises(ToolError):
        await client.call_tool(
            "appview_xrpc",
            {"nsid": "org.tangled.bobbin.getCoverage", "fields": ["missing-equals"]},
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


async def test_repo_default_remote_tools(
    client: Client, fake_tg: FakeTG, tmp_path: Path
) -> None:
    checkout = str(tmp_path)

    fake_tg.configure(
        stdout=json.dumps(
            {
                "action": "inspect",
                "remote": "upstream",
                "target": "tangled.org/core",
                "host": "tangled.org",
                "url": "https://tangled.org/tangled.org/core",
                "candidates": [
                    {
                        "remote": "upstream",
                        "target": "tangled.org/core",
                        "host": "tangled.org",
                        "url": "https://tangled.org/tangled.org/core",
                        "preferred": True,
                    }
                ],
            }
        )
    )
    inspected = await client.call_tool(
        "inspect_repo_default_remote", {"working_directory": checkout}
    )
    assert inspected.structured_content is not None
    assert inspected.structured_content["remote"] == "upstream"
    assert inspected.structured_content["candidates"][0]["preferred"] is True
    assert fake_tg.requests[0]["arguments"] == ["--json", "repo", "set-default"]
    assert fake_tg.requests[0]["cwd"] == checkout

    fake_tg.configure(
        stdout=json.dumps(
            {
                "action": "set",
                "remote": "upstream",
                "target": "tangled.org/core",
                "host": "tangled.org",
                "url": "https://tangled.org/tangled.org/core",
                "cleared": ["origin"],
            }
        )
    )
    persisted = await client.call_tool(
        "set_repo_default_remote",
        {"working_directory": checkout, "remote": "upstream"},
    )
    assert persisted.structured_content is not None
    assert persisted.structured_content["cleared"] == ["origin"]
    assert fake_tg.requests[1]["arguments"] == [
        "--json",
        "repo",
        "set-default",
        "--",
        "upstream",
    ]
    assert fake_tg.requests[1]["cwd"] == checkout

    fake_tg.configure(stdout=json.dumps({"action": "unset", "cleared": ["upstream"]}))
    cleared = await client.call_tool(
        "set_repo_default_remote",
        {"working_directory": checkout, "unset": True},
    )
    assert cleared.structured_content is not None
    assert cleared.structured_content["action"] == "unset"
    assert cleared.structured_content["cleared"] == ["upstream"]
    assert fake_tg.requests[2]["arguments"] == [
        "--json",
        "repo",
        "set-default",
        "--unset",
    ]
    assert fake_tg.requests[2]["cwd"] == checkout

    with pytest.raises(ToolError, match="not both"):
        await client.call_tool(
            "set_repo_default_remote",
            {"working_directory": checkout, "remote": "upstream", "unset": True},
        )
    with pytest.raises(ToolError, match="Provide remote"):
        await client.call_tool(
            "set_repo_default_remote", {"working_directory": checkout}
        )
    assert len(fake_tg.requests) == 3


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
    "tool, kind, ref",
    [
        ("edit_issue", "issue", "https://tangled.org/aly.gg/tg/issues/122"),
        ("edit_pull_request", "pr", "https://tangled.org/aly.gg/tg/pulls/130/latest"),
        ("edit_issue", "issue", "at://did:plc:repo/org.tangled.track.ticket/122"),
        ("edit_pull_request", "pr", "at://did:plc:repo/org.tangled.track.ticket/130"),
    ],
)
async def test_edit_labels_accept_ticket_url_and_at_uri_without_repo(
    client: Client, fake_tg: FakeTG, tool: str, kind: str, ref: str
) -> None:
    fake_tg.configure(stdout=json.dumps({"rkey": "130", "uri": "at://example/130"}))
    await client.call_tool(
        tool,
        {
            "rkey": ref,
            "clear_labels": True,
            "add_labels": ["area-cli"],
        },
    )
    assert fake_tg.requests[0]["arguments"] == [
        "--json",
        kind,
        "edit",
        "--clear-labels",
        "--add-label=area-cli",
        "--",
        ref,
    ]

    with pytest.raises(ToolError, match="Provide repo"):
        await client.call_tool(tool, {"rkey": "130", "clear_labels": True})
    assert len(fake_tg.requests) == 1


async def test_pipeline_status_passes_branch_flag(
    client: Client, fake_tg: FakeTG
) -> None:
    fake_tg.configure(
        stdout=json.dumps(
            {
                "id": "pipe-1",
                "commit": "a" * 40,
                "createdAt": "2026-10-01T00:00:00Z",
                "trigger": {"$type": "org.tangled.event.push"},
                "workflows": [],
            }
        )
    )
    result = await client.call_tool(
        "pipeline_status", {"repo": "alice.example/repo", "branch": "feat/jj"}
    )
    assert result.structured_content is not None
    assert result.structured_content["id"] == "pipe-1"
    assert fake_tg.requests[0]["arguments"] == [
        "--json",
        "pipeline",
        "status",
        "--branch=feat/jj",
        "--",
        "alice.example/repo",
    ]


async def test_list_pipelines_passes_revisions_and_working_directory(
    client: Client, fake_tg: FakeTG, tmp_path: Path
) -> None:
    fake_tg.configure(stdout=json.dumps([]))
    result = await client.call_tool(
        "list_pipelines",
        {
            "repo": "alice.example/repo",
            "revisions": ["@-", "main"],
            "working_directory": str(tmp_path),
        },
    )
    assert result.structured_content is not None
    assert fake_tg.requests[0]["arguments"] == [
        "--json",
        "pipeline",
        "list",
        "--revision=@-",
        "--revision=main",
        "--",
        "alice.example/repo",
    ]
    assert fake_tg.requests[0]["cwd"] == str(tmp_path)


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


@pytest.mark.parametrize(
    "tool, kind, ref",
    [
        ("assign_issue", "issue", "https://tangled.org/aly.gg/tg/issues/122"),
        ("assign_pull_request", "pr", "https://tangled.org/aly.gg/tg/pulls/153/latest"),
        ("assign_issue", "issue", "at://did:plc:repo/org.tangled.track.ticket/122"),
        ("assign_pull_request", "pr", "at://did:plc:repo/org.tangled.track.ticket/153"),
    ],
)
async def test_assign_accepts_ticket_url_and_at_uri_without_repo(
    client: Client, fake_tg: FakeTG, tool: str, kind: str, ref: str
) -> None:
    fake_tg.configure(
        stdout=json.dumps(
            {
                "rkey": "153",
                "uri": "at://did:plc:repo/org.tangled.track.ticket/153",
                "cid": "bafynew",
                "assignees": [{"did": "did:plc:alice", "handle": "alice.example"}],
                "warnings": [],
            }
        )
    )
    await client.call_tool(tool, {"rkey": ref, "add": ["me"]})
    assert fake_tg.requests[0]["arguments"] == [
        "--json",
        kind,
        "assign",
        "--",
        ref,
        "me",
    ]

    with pytest.raises(ToolError, match="Provide repo"):
        await client.call_tool(tool, {"rkey": "153", "add": ["me"]})
    assert len(fake_tg.requests) == 1


async def test_config_and_auth_dir_tools(client: Client, fake_tg: FakeTG) -> None:
    fake_tg.configure(
        stdout=json.dumps(
            {
                "configPath": "/home/alice/.config/tg/config.toml",
                "items": [
                    {
                        "key": "appview",
                        "value": "https://api.tangled.org",
                        "default": "https://api.tangled.org",
                        "isDefault": True,
                        "source": "default",
                    }
                ],
            }
        )
    )
    listed = await client.call_tool(
        "list_config", {"key": "appview", "include_defaults": True}
    )
    assert listed.structured_content == {
        "configPath": "/home/alice/.config/tg/config.toml",
        "items": [
            {
                "key": "appview",
                "value": "https://api.tangled.org",
                "default": "https://api.tangled.org",
                "isDefault": True,
                "source": "default",
                "origin": "",
            }
        ],
    }
    assert fake_tg.requests[-1]["arguments"] == [
        "--json",
        "config",
        "list",
        "--include-defaults",
        "--",
        "appview",
    ]

    fake_tg.configure(
        stdout=json.dumps(
            {
                "key": "protocol",
                "value": "https",
                "default": "ssh",
                "isDefault": False,
                "source": "env",
                "origin": "TG_PROTOCOL",
            }
        )
    )
    got = await client.call_tool("get_config", {"key": "protocol"})
    assert got.structured_content == {
        "key": "protocol",
        "value": "https",
        "default": "ssh",
        "isDefault": False,
        "source": "env",
        "origin": "TG_PROTOCOL",
    }
    assert fake_tg.requests[-1]["arguments"] == [
        "--json",
        "config",
        "get",
        "--",
        "protocol",
    ]

    fake_tg.configure(
        stdout=json.dumps(
            {
                "path": "/home/alice/.config/tg/config.toml",
                "exists": True,
                "source": "default",
            }
        )
    )
    cfg_path = await client.call_tool("config_path", {})
    assert cfg_path.structured_content == {
        "path": "/home/alice/.config/tg/config.toml",
        "exists": True,
        "source": "default",
        "origin": "",
    }
    assert fake_tg.requests[-1]["arguments"] == ["--json", "config", "path"]

    fake_tg.configure(
        stdout=json.dumps(
            {
                "path": "/home/alice/.local/share/tg",
                "exists": True,
                "credentialsFile": "/home/alice/.local/share/tg/credentials.json",
                "defaultStorage": "keyring",
            }
        )
    )
    auth_directory = await client.call_tool("auth_dir", {})
    assert auth_directory.structured_content == {
        "path": "/home/alice/.local/share/tg",
        "exists": True,
        "credentialsFile": "/home/alice/.local/share/tg/credentials.json",
        "defaultStorage": "keyring",
    }
    assert fake_tg.requests[-1]["arguments"] == ["--json", "auth", "dir"]
