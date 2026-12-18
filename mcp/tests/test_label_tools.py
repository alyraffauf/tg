"""MCP tests for repository label definition tools."""

import json

import pytest
from fastmcp import Client
from fastmcp.exceptions import ToolError

from tests.conftest import FakeTG


async def test_label_definition_tools(client: Client, fake_tg: FakeTG) -> None:
    fake_tg.configure(
        stdout=json.dumps(
            {
                "items": [
                    {
                        "key": "needs-review",
                        "name": "Needs Review",
                        "color": "#A855F7",
                        "uri": "at://did:plc:repo/org.tangled.label.definition/needs-review",
                        "cid": "bafy1",
                        "createdAt": "2026-10-01T00:00:00Z",
                    }
                ],
                "total": 1,
            }
        )
    )
    listed = await client.call_tool(
        "list_labels",
        {"repo": "alice.example/repo", "limit": 10, "order": "desc"},
    )
    assert listed.structured_content is not None
    assert listed.structured_content["items"] == [
        {
            "key": "needs-review",
            "name": "Needs Review",
            "color": "#A855F7",
            "uri": "at://did:plc:repo/org.tangled.label.definition/needs-review",
            "cid": "bafy1",
            "createdAt": "2026-10-01T00:00:00Z",
        }
    ]
    assert fake_tg.requests[-1]["arguments"] == [
        "--json",
        "label",
        "list",
        "--limit",
        "10",
        "--order",
        "desc",
        "--",
        "alice.example/repo",
    ]

    fake_tg.configure(
        stdout=json.dumps(
            {
                "key": "needs-review",
                "name": "Needs Review",
                "color": "#A855F7",
                "uri": "at://did:plc:repo/org.tangled.label.definition/needs-review",
                "cid": "bafy1",
            }
        )
    )
    created = await client.call_tool(
        "create_label",
        {
            "repo": "alice.example/repo",
            "name": "Needs Review",
            "key": "needs-review",
            "color": "a855f7",
        },
    )
    assert created.structured_content is not None
    assert created.structured_content["key"] == "needs-review"
    assert created.structured_content["createdAt"] == ""
    assert fake_tg.requests[-1]["arguments"] == [
        "--json",
        "label",
        "create",
        "--repo",
        "alice.example/repo",
        "--key=needs-review",
        "--color=a855f7",
        "--",
        "Needs Review",
    ]

    fake_tg.configure(
        stdout=json.dumps(
            {
                "key": "needs-review",
                "name": "review",
                "uri": "at://did:plc:repo/org.tangled.label.definition/needs-review",
                "cid": "bafy2",
            }
        )
    )
    edited = await client.call_tool(
        "edit_label",
        {
            "repo": "alice.example/repo",
            "label": "Needs Review",
            "name": "review",
            "clear_color": True,
            "expected_cid": "bafy1",
        },
    )
    assert edited.structured_content is not None
    assert edited.structured_content["name"] == "review"
    assert fake_tg.requests[-1]["arguments"] == [
        "--json",
        "label",
        "edit",
        "--repo",
        "alice.example/repo",
        "--expected-cid=bafy1",
        "--name=review",
        "--clear-color",
        "--",
        "Needs Review",
    ]

    with pytest.raises(ToolError):
        await client.call_tool(
            "edit_label",
            {"repo": "alice.example/repo", "label": "review"},
        )
    with pytest.raises(ToolError):
        await client.call_tool(
            "edit_label",
            {
                "repo": "alice.example/repo",
                "label": "review",
                "color": "22c55e",
                "clear_color": True,
            },
        )

    fake_tg.configure(
        stdout=json.dumps(
            {
                "key": "needs-review",
                "name": "review",
                "uri": "at://did:plc:repo/org.tangled.label.definition/needs-review",
            }
        )
    )
    deleted = await client.call_tool(
        "delete_label",
        {
            "repo": "alice.example/repo",
            "label": "review",
            "expected_cid": "bafy2",
        },
    )
    assert deleted.structured_content == {
        "key": "needs-review",
        "name": "review",
        "uri": "at://did:plc:repo/org.tangled.label.definition/needs-review",
    }
    assert fake_tg.requests[-1]["arguments"] == [
        "--json",
        "label",
        "delete",
        "--repo",
        "alice.example/repo",
        "--expected-cid=bafy2",
        "--",
        "review",
    ]
