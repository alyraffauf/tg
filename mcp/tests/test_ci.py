"""Ci behavior through the MCP protocol."""

import json
from pathlib import Path
from typing import Any

import pytest
from fastmcp import Client
from fastmcp.exceptions import ToolError

from tests.conftest import FakeTG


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
