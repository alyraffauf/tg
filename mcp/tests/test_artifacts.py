"""Release artifact MCP tool tests."""

import json

import pytest
from fastmcp import Client
from fastmcp.exceptions import ToolError

from tests.conftest import FakeTG


async def test_artifact_tools(client: Client, fake_tg: FakeTG) -> None:
    fake_tg.configure(
        stdout=json.dumps(
            {
                "items": [
                    {
                        "rkey": "3k1",
                        "uri": "at://did:plc:repo/org.tangled.repo.artifact/3k1",
                        "cid": "bafyreitest",
                        "name": "tg-v1.0.0.tar.gz",
                        "commit": "a" * 40,
                        "tags": ["v1.0.0"],
                        "blobCid": "bafkreitest",
                        "size": 2048,
                        "mimeType": "application/gzip",
                        "author": {"did": "did:plc:alice", "handle": "alice.example"},
                        "createdAt": "2026-12-17T00:00:00Z",
                        "downloadUrl": "https://tangled.org/alice.example/repo/artifacts/3k1",
                    }
                ],
                "total": 1,
            }
        )
    )
    listed = await client.call_tool(
        "list_artifacts",
        {
            "repo": "alice.example/repo",
            "tag": "v1.0.0",
            "limit": 10,
            "order": "asc",
        },
    )
    assert listed.structured_content is not None
    assert listed.structured_content["items"][0]["name"] == "tg-v1.0.0.tar.gz"
    assert fake_tg.requests[0]["arguments"] == [
        "--json",
        "artifact",
        "list",
        "--tag=v1.0.0",
        "--limit=10",
        "--order=asc",
        "--",
        "alice.example/repo",
    ]

    fake_tg.configure(
        stdout=json.dumps(
            {
                "tag": "v1.0.0",
                "commit": "a" * 40,
                "items": [
                    {
                        "rkey": "3k2",
                        "uri": "at://did:plc:repo/org.tangled.repo.artifact/3k2",
                        "name": "custom.tar.gz",
                        "tag": "v1.0.0",
                        "commit": "a" * 40,
                        "blobCid": "bafkreitest",
                        "size": 1024,
                        "mimeType": "application/gzip",
                        "downloadUrl": "https://tangled.org/alice.example/repo/artifacts/3k2",
                    }
                ],
            }
        )
    )
    uploaded = await client.call_tool(
        "upload_artifact",
        {
            "repo": "alice.example/repo",
            "tag": "v1.0.0",
            "files": ["/tmp/build.tar.gz"],
            "name": "custom.tar.gz",
        },
    )
    assert uploaded.structured_content is not None
    assert uploaded.structured_content["items"][0]["name"] == "custom.tar.gz"
    assert fake_tg.requests[1]["arguments"] == [
        "--json",
        "artifact",
        "upload",
        "--repo=alice.example/repo",
        "--tag=v1.0.0",
        "--name=custom.tar.gz",
        "--",
        "/tmp/build.tar.gz",
    ]

    with pytest.raises(ToolError, match="single file"):
        await client.call_tool(
            "upload_artifact",
            {
                "repo": "alice.example/repo",
                "tag": "v1.0.0",
                "files": ["/tmp/a.tar.gz", "/tmp/b.tar.gz"],
                "name": "custom.tar.gz",
            },
        )

    fake_tg.configure(
        stdout=json.dumps(
            {
                "rkey": "3k2",
                "uri": "at://did:plc:repo/org.tangled.repo.artifact/3k2",
                "name": "custom.tar.gz",
                "tag": "v1.0.0",
            }
        )
    )
    deleted = await client.call_tool(
        "delete_artifact",
        {
            "repo": "alice.example/repo",
            "tag": "v1.0.0",
            "artifact": "custom.tar.gz",
        },
    )
    assert deleted.structured_content is not None
    assert deleted.structured_content["rkey"] == "3k2"
    assert fake_tg.requests[2]["arguments"] == [
        "--json",
        "artifact",
        "delete",
        "--repo=alice.example/repo",
        "--tag=v1.0.0",
        "--",
        "custom.tar.gz",
    ]

    with pytest.raises(ToolError, match="repo is required"):
        await client.call_tool("delete_artifact", {"artifact": "3k2"})
