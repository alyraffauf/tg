"""Shared tool argument types, annotations and CLI flag builders."""

import csv
import io
from collections.abc import Sequence
from typing import Annotated, Literal

from fastmcp.exceptions import ToolError
from pydantic import Field, StrictInt

READ_ONLY = {"readOnlyHint": True, "idempotentHint": True}


WRITE = {
    "readOnlyHint": False,
    "destructiveHint": False,
    "idempotentHint": False,
}


type RepoTarget = Annotated[
    str,
    Field(
        description="Tangled repository as handle/repo (such as aly.codes/tg) or bare repository DID (did:plc:...)",
        pattern=r"^(?:[^\s/]+/[^\s/]+|did:[a-z]+:[^\s/]+)$",
    ),
]


type RecordKey = Annotated[
    str,
    Field(
        description="Record key, the final component of the record's at:// URI",
        pattern=r"^[^\s/]+$",
    ),
]


type TicketRef = Annotated[
    str,
    Field(
        description=(
            "Issue or pull request reference: record key (with optional leading '#'), "
            "Tangled web URL, or org.tangled.track.ticket at:// URI"
        ),
        pattern=r"^\s*\S+\s*$",
    ),
]


type Account = Annotated[str, Field(description="Account handle or DID", min_length=1)]


type Assignee = Annotated[
    str,
    Field(
        description='Account handle, DID, or "me" for the active account',
        min_length=1,
    ),
]


type ResultLimit = Annotated[int, Field(gt=0, le=2**63 - 1)]


type PatchVersion = Annotated[
    StrictInt,
    Field(
        description="0-based patch version index (0 is the initial patch)",
        ge=0,
        le=2**63 - 1,
    ),
]


type SortOrder = Literal["asc", "desc"]


type TicketSort = Literal["created", "relevance"]


type RecordTitle = Annotated[
    str, Field(description="Issue or pull request title", pattern=r"\S")
]


type LabelRef = Annotated[
    str,
    Field(
        description="Exact label name, definition key, or definition AT-URI on the repository",
        min_length=1,
    ),
]


type TopicName = Annotated[
    str,
    Field(
        description="Repository topic name (1-50 UTF-8 bytes)",
        pattern=r"^[^\x00]*\S[^\x00]*$",
    ),
]


type CommitSHA = Annotated[
    str,
    Field(
        description="Full 40- or 64-character hex commit SHA",
        pattern=r"^[0-9a-fA-F]{40}(?:[0-9a-fA-F]{24})?$",
    ),
]


type AbsolutePath = Annotated[
    str, Field(description="Absolute path on the server's filesystem", pattern=r"^/")
]


type SecretKey = Annotated[
    str,
    Field(
        description="CI secret environment variable name (1-50 ASCII identifier characters: letters, digits, underscores, starting with a letter or underscore)",
        pattern=r"^[a-zA-Z_][a-zA-Z0-9_]{0,49}$",
    ),
]


type NonEmptyText = Annotated[str, Field(min_length=1)]


def optional_flags(**values: str | int | None) -> list[str]:
    return [
        f"--{name.replace('_', '-')}={value}"
        for name, value in values.items()
        if value is not None
    ]


def list_flag(name: str, values: list[str] | None) -> list[str]:
    if not values:
        return []
    buffer = io.StringIO()
    csv.writer(buffer).writerow(values)
    return [f"--{name}={buffer.getvalue()[:-2]}"]


def repeated_flags(name: str, values: Sequence[str] | None) -> list[str]:
    return [f"--{name}={value}" for value in values or []]


def is_scoped_ticket_ref(ref: str) -> bool:
    return ref.strip().lower().startswith(("at://", "https://", "http://"))


def ticket_repo_flags(repo: str | None, rkey: str) -> list[str]:
    require_ticket_repo(repo, rkey)
    return ["--repo", repo] if repo is not None else []


def require_ticket_repo(repo: str | None, rkey: str) -> None:
    if repo is None and not is_scoped_ticket_ref(rkey):
        raise ToolError(
            "Provide repo when rkey is a plain record key, or pass a Tangled URL or at:// URI"
        )


def assign_ticket_arguments(
    kind: Literal["issue", "pr"],
    repo: str | None,
    rkey: str,
    *,
    add: list[str] | None,
    remove: list[str] | None,
    clear: bool,
    expected_cid: str | None,
) -> list[str]:
    if clear and remove:
        raise ToolError("Cannot combine clear with remove")
    if not clear and not add and not remove:
        raise ToolError("Provide add, remove, or clear to update assignees")
    arguments = [kind, "assign", *ticket_repo_flags(repo, rkey)]
    if expected_cid is not None:
        arguments.append(f"--expected-cid={expected_cid}")
    if clear:
        arguments.append("--clear")
    arguments.extend(repeated_flags("remove", remove))
    return [*arguments, "--", rkey, *(add or [])]


def label_edit_flags(
    add_labels: list[str] | None,
    remove_labels: list[str] | None,
    *,
    clear_labels: bool = False,
) -> list[str]:
    added = add_labels or []
    removed = remove_labels or []
    if clear_labels and removed:
        raise ToolError(
            "clear_labels cannot be combined with remove_labels in the same edit"
        )
    removed_names = set(removed)
    overlap = list(dict.fromkeys(name for name in added if name in removed_names))
    if overlap:
        raise ToolError(
            "A label cannot be added and removed in the same edit: "
            + ", ".join(overlap)
        )
    flags: list[str] = []
    if clear_labels:
        flags.append("--clear-labels")
    flags.extend(repeated_flags("add-label", added))
    flags.extend(repeated_flags("remove-label", removed))
    return flags
