"""Tools behavior through the MCP protocol."""

import csv
import io
import json
from typing import Any

import pytest
from fastmcp import Client
from fastmcp.exceptions import ToolError

from tests.conftest import FakeTG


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


async def test_silent_failure_still_requires_valid_json(
    client: Client, fake_tg: FakeTG
) -> None:
    fake_tg.configure(stdout="{}", exit_code=1)
    with pytest.raises(ToolError, match="did not match Pipeline"):
        await client.call_tool("pipeline_status", {"repo": "alice.example/repo"})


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
