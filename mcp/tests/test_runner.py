"""Command output and process lifecycle tests."""

import asyncio
import os
from pathlib import Path

import pytest

from tests.conftest import FakeTG
from tgmcp.models import UpdatedRecordResult
from tgmcp.runner import TGConfig, TGError, TGRunner


async def test_json_result(fake_tg: FakeTG) -> None:
    result = await fake_tg.runner().run_json(
        ["issue", "edit", "--", "key"], UpdatedRecordResult
    )
    assert result.rkey == "key"
    assert fake_tg.raw_requests[0]["arguments"] == [
        "--json",
        "--color=never",
        "--hyperlinks=never",
        "--graphics=none",
        "issue",
        "edit",
        "--",
        "key",
    ]


@pytest.mark.parametrize("stdout", ["not json", "{}", '{"rkey":123}'])
async def test_invalid_output(fake_tg: FakeTG, stdout: str) -> None:
    fake_tg.configure(stdout=stdout)
    with pytest.raises(TGError, match="did not match UpdatedRecordResult"):
        await fake_tg.runner().run_json([], UpdatedRecordResult)


@pytest.mark.parametrize(
    "stderr, message",
    [("permission denied", "permission denied"), ("", "exited with status 1")],
)
async def test_command_failure(fake_tg: FakeTG, stderr: str, message: str) -> None:
    fake_tg.configure(stderr=stderr, exit_code=1)
    with pytest.raises(TGError, match=message):
        await fake_tg.runner().run_json([], UpdatedRecordResult)
    assert len(fake_tg.requests) == 1


async def test_missing_executable(tmp_path: Path) -> None:
    runner = TGRunner(TGConfig(executable=str(tmp_path / "missing")))
    with pytest.raises(TGError, match="Could not start tg"):
        await runner.run_json([], UpdatedRecordResult)


async def test_configuration_cwd_and_stdin(fake_tg: FakeTG, tmp_path: Path) -> None:
    runner = fake_tg.runner(
        account="alice.example",
        config_path="/tmp/config.toml",
        config_files=("/tmp/extra1.toml", "/tmp/extra2.toml"),
        config_overrides=("protocol=https", "request-timeout=60s"),
    )
    await runner.run_json(
        ["string", "create"],
        UpdatedRecordResult,
        working_directory=str(tmp_path),
        input_data="héllo\n".encode(),
    )
    request = fake_tg.raw_requests[0]
    assert request["arguments"] == [
        "--json",
        "--color=never",
        "--hyperlinks=never",
        "--graphics=none",
        "--account",
        "alice.example",
        "--config",
        "/tmp/config.toml",
        "--config-file",
        "/tmp/extra1.toml",
        "--config-file",
        "/tmp/extra2.toml",
        "--config-set",
        "protocol=https",
        "--config-set",
        "request-timeout=60s",
        "string",
        "create",
    ]
    assert request["cwd"] == str(tmp_path)
    assert request["stdin"] == "héllo\n"
    assert request["env"] == {
        "TG_COLOR": "never",
        "TG_UI_COLOR": "never",
        "TG_HYPERLINKS": "never",
        "TG_UI_HYPERLINKS": "never",
        "TG_GRAPHICS": "none",
        "TG_UI_GRAPHICS": "none",
        "TG_INTERACTIVE": "never",
        "TG_PAGER": "",
        "TG_DIFF_PAGER": "",
    }


async def test_runner_forces_noninteractive_and_disables_pagers(
    fake_tg: FakeTG, monkeypatch: pytest.MonkeyPatch
) -> None:
    monkeypatch.setenv("TG_INTERACTIVE", "always")
    monkeypatch.setenv("TG_PAGER", "less -R")
    monkeypatch.setenv("TG_DIFF_PAGER", "delta")
    await fake_tg.runner().run_json(["auth", "status"], UpdatedRecordResult)
    assert fake_tg.requests[0]["env"] == {
        "TG_COLOR": "never",
        "TG_UI_COLOR": "never",
        "TG_HYPERLINKS": "never",
        "TG_UI_HYPERLINKS": "never",
        "TG_GRAPHICS": "none",
        "TG_UI_GRAPHICS": "none",
        "TG_INTERACTIVE": "never",
        "TG_PAGER": "",
        "TG_DIFF_PAGER": "",
    }


def test_config_from_env_parses_layered_files_and_overrides(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    monkeypatch.setenv(
        "TGMCP_CONFIG_FILES",
        f"{os.pathsep}/tmp/a.toml{os.pathsep}{os.pathsep}/tmp/b.toml{os.pathsep}",
    )
    monkeypatch.setenv(
        "TGMCP_CONFIG_ITEMS",
        '\n  \nprotocol=https\r\nrequest-timeout=90s\naccount="alice\u2028example"\n\n',
    )
    cfg = TGConfig.from_env()
    assert cfg.config_files == ("/tmp/a.toml", "/tmp/b.toml")
    assert cfg.config_overrides == (
        "protocol=https",
        "request-timeout=90s",
        'account="alice\u2028example"',
    )


def test_config_rejects_empty_layered_entries() -> None:
    with pytest.raises(ValueError, match="TGMCP_CONFIG_FILES"):
        TGConfig(config_files=("",))
    with pytest.raises(ValueError, match="TGMCP_CONFIG_ITEMS"):
        TGConfig(config_overrides=("   ",))


async def test_relative_cwd_rejected(fake_tg: FakeTG) -> None:
    with pytest.raises(TGError, match="absolute path"):
        await fake_tg.runner().run_json(
            [], UpdatedRecordResult, working_directory="relative"
        )
    assert not fake_tg.requests


async def test_timeout_stops_process_tree(fake_tg: FakeTG) -> None:
    fake_tg.configure(stall=True, spawn_child=True)
    with pytest.raises(TGError, match="timed out"):
        await asyncio.wait_for(
            fake_tg.runner(timeout_seconds=1).run_json([], UpdatedRecordResult), 5
        )
    assert fake_tg.requests
    await fake_tg.assert_stopped()


async def test_cancellation_stops_process_tree(fake_tg: FakeTG) -> None:
    fake_tg.configure(stall=True, spawn_child=True)
    task = asyncio.create_task(fake_tg.runner().run_json([], UpdatedRecordResult))
    try:
        await fake_tg.wait_ready()
        task.cancel()
        with pytest.raises(asyncio.CancelledError):
            await asyncio.wait_for(task, 5)
        await fake_tg.assert_stopped()
    finally:
        task.cancel()
        await asyncio.gather(task, return_exceptions=True)


async def test_output_limit_stops_process_tree(fake_tg: FakeTG) -> None:
    fake_tg.configure(stdout="x" * (2 << 20), spawn_child=True, stall=True)
    with pytest.raises(TGError, match="operation may have succeeded"):
        await asyncio.wait_for(
            fake_tg.runner(max_output_bytes=4096).run_json([], UpdatedRecordResult), 5
        )
    await fake_tg.assert_stopped()


async def test_output_at_byte_limit_succeeds(fake_tg: FakeTG) -> None:
    payload = '{"rkey":"café"}'
    fake_tg.configure(stdout=payload)
    result = await fake_tg.runner(max_output_bytes=len(payload.encode())).run_json(
        [], UpdatedRecordResult
    )
    assert result.rkey == "café"


async def test_verbose_stderr_does_not_abort_success(fake_tg: FakeTG) -> None:
    fake_tg.configure(stderr="x" * (2 << 20))
    result = await fake_tg.runner().run_json([], UpdatedRecordResult)
    assert result.rkey == "key"


async def test_large_failure_diagnostics_are_truncated(fake_tg: FakeTG) -> None:
    fake_tg.configure(stderr="x" * (2 << 20), stdout="", exit_code=1)
    with pytest.raises(TGError) as caught:
        await fake_tg.runner().run_json([], UpdatedRecordResult)
    assert "truncated" in str(caught.value)
    assert len(str(caught.value)) < (64 << 10) + 200


async def test_failure_preserves_partial_creation_receipt(fake_tg: FakeTG) -> None:
    fake_tg.configure(
        stdout='{"repoDid":"did:plc:repo","uri":"at://did:plc:repo/org.tangled.repo.manifest/self","declared":false}',
        stderr="policy setup could not be confirmed",
        exit_code=1,
    )
    with pytest.raises(TGError) as caught:
        await fake_tg.runner().run_json(["repo", "create"], UpdatedRecordResult)
    message = str(caught.value)
    assert "did:plc:repo" in message
    assert '"declared":false' in message
    assert "policy setup" in message
    assert "may have succeeded" in message


async def test_runner_disables_terminal_decorations(
    fake_tg: FakeTG, monkeypatch: pytest.MonkeyPatch
) -> None:
    monkeypatch.setenv("TG_COLOR", "always")
    monkeypatch.setenv("TG_UI_COLOR", "always")
    monkeypatch.setenv("TG_HYPERLINKS", "always")
    monkeypatch.setenv("TG_GRAPHICS", "kitty")

    await fake_tg.runner(
        config_files=("/tmp/force-color.toml",),
        config_overrides=(
            "ui.color=always",
            "ui.hyperlinks=always",
            "ui.graphics=kitty",
        ),
    ).run_json(["issue", "edit", "--", "key"], UpdatedRecordResult)

    assert fake_tg.raw_requests[0]["arguments"] == [
        "--json",
        "--color=never",
        "--hyperlinks=never",
        "--graphics=none",
        "--config-file",
        "/tmp/force-color.toml",
        "--config-set",
        "ui.color=always",
        "--config-set",
        "ui.hyperlinks=always",
        "--config-set",
        "ui.graphics=kitty",
        "issue",
        "edit",
        "--",
        "key",
    ]
    assert fake_tg.raw_requests[0]["env"] == {
        "TG_COLOR": "never",
        "TG_UI_COLOR": "never",
        "TG_HYPERLINKS": "never",
        "TG_UI_HYPERLINKS": "never",
        "TG_GRAPHICS": "none",
        "TG_UI_GRAPHICS": "none",
        "TG_INTERACTIVE": "never",
        "TG_PAGER": "",
        "TG_DIFF_PAGER": "",
    }
