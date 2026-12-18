"""Repositories behavior through the MCP protocol."""

import json
from pathlib import Path
from typing import Any

import pytest
from fastmcp import Client
from fastmcp.exceptions import ToolError

from tests.conftest import FakeTG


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
