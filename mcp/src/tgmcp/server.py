"""MCP tools for the tg CLI."""

import csv
import io
import re
from typing import Annotated, Literal

from fastmcp import FastMCP
from fastmcp.exceptions import ToolError
from pydantic import BaseModel, ConfigDict, Field, StrictInt, field_validator

from tgmcp.models import (
    ActorActivityResult,
    ActorProfileResult,
    ActorSearchResult,
    APIResult,
    ArtifactDeleteResult,
    ArtifactListResult,
    ArtifactUploadResult,
    AssignResult,
    AttestationListResult,
    AttestationRetryResult,
    AuthAccountListResult,
    AuthDirResult,
    AuthStatusResult,
    CollaboratorChangeResult,
    CollaboratorListResult,
    CommentDeleteResult,
    CommentViewResult,
    ConfigListResult,
    ConfigPathResult,
    ConfigSetting,
    CreatedRecordResult,
    DeletedRecordResult,
    GitBlobResult,
    GitBranchListResult,
    GitCommitListResult,
    GitTreeResult,
    IdentityResult,
    ItemListResult,
    KnotInfoResult,
    KnotMemberListResult,
    LabelDeleteResult,
    LabelListResult,
    LabelMutationResult,
    LatestCommitResult,
    MergePullResult,
    Pipeline,
    PipelineApproveResult,
    PipelineCancelResult,
    PipelineListResult,
    PipelineLogsResult,
    PipelineRetryResult,
    PipelineStatusesResult,
    PipelineTriggerResult,
    PRCheckoutResult,
    PRCreateResult,
    PRUpdateResult,
    PullDiffResult,
    PullWatchResult,
    ReactionCreateResult,
    ReactionDeleteResult,
    RecordHistoryResult,
    RecordListResult,
    RecordResult,
    RepoCloneResult,
    RepoCreateResult,
    RepoDefaultBranchResult,
    RepoDefaultRemoteResult,
    RepoDeleteResult,
    RepoEditResult,
    RepoForkResult,
    RepoItem,
    RepoListResult,
    RepoPermissionsResult,
    SecretDeleteResult,
    SecretListResult,
    SpindleInfoResult,
    SSHKeyAddResult,
    SSHKeyListResult,
    StateResult,
    StringListResult,
    StringViewResult,
    TicketDeleteResult,
    UpdatedRecordResult,
    ViewResult,
)
from tgmcp.runner import TGConfig, TGRunner

mcp = FastMCP(
    "tgmcp",
    instructions="""Tools for Tangled, a Git forge on ATProto. Use them to manage
repositories, issues, and pull requests, inspect patches, and monitor CI pipelines.""",
)
runner = TGRunner(TGConfig.from_env())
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


@mcp.tool(annotations=READ_ONLY)
async def view_repo(repo: RepoTarget) -> RepoItem:
    """Get repository metadata, its label definitions, and its latest pipeline, if available."""
    return await runner.run_json(["repo", "view", "--", repo], RepoItem)


@mcp.tool(annotations=READ_ONLY)
async def list_collaborators(repo: RepoTarget) -> CollaboratorListResult:
    """List collaborator grants on a repository."""
    return await runner.run_json(
        ["repo", "collaborators", "--", repo], CollaboratorListResult
    )


@mcp.tool(annotations=READ_ONLY)
async def repo_permissions(repo: RepoTarget) -> RepoPermissionsResult:
    """Inspect the active account's advisory role and permissions on a repository."""
    return await runner.run_json(
        ["repo", "permissions", "--", repo], RepoPermissionsResult
    )


@mcp.tool(annotations=READ_ONLY)
async def list_repos(account: Account | None = None) -> RepoListResult:
    """List an account's repositories. Uses the tg account when omitted."""
    arguments = ["repo", "list", "--"]
    if account is not None:
        arguments.append(account)
    return await runner.run_json(arguments, RepoListResult)


@mcp.tool(annotations=READ_ONLY)
async def search_repos(
    query: Annotated[str, Field(min_length=1)], limit: ResultLimit = 50
) -> RepoListResult:
    """Search repositories indexed by Tangled."""
    return await runner.run_json(
        ["repo", "search", "--limit", str(limit), "--", query], RepoListResult
    )


def item_list_arguments(
    kind: Literal["issue", "pr"],
    repo: str,
    *,
    author: str | None,
    state: str | None,
    labels: list[str] | None,
    limit: int,
    order: SortOrder | None,
    query: str | None = None,
    since: str | None = None,
    until: str | None = None,
    sort: TicketSort | None = None,
) -> list[str]:
    arguments = [kind, "list", "--limit", str(limit)]
    for flag, value in (("author", author), ("state", state), ("order", order)):
        if value is not None:
            arguments.extend([f"--{flag}", value])
    for flag, value in (
        ("query", query),
        ("since", since),
        ("until", until),
        ("sort", sort),
    ):
        if value is not None:
            arguments.append(f"--{flag}={value}")
    arguments.extend(repeated_flags("label", labels))
    return [*arguments, "--", repo]


@mcp.tool(annotations=READ_ONLY)
async def list_issues(
    repo: RepoTarget,
    author: Account | None = None,
    state: Literal["open", "closed", "completed"] | None = None,
    labels: list[LabelRef] | None = None,
    limit: ResultLimit = 50,
    order: SortOrder | None = None,
    query: Annotated[str, Field(min_length=1)] | None = None,
    since: Annotated[str, Field(min_length=1)] | None = None,
    until: Annotated[str, Field(min_length=1)] | None = None,
    sort: TicketSort | None = None,
) -> ItemListResult:
    """List or search issues and their record keys.

    Filter by author, state, labels, free-text/qualifier query, or date range.
    Each label matches a repository definition by exact name, key, or AT-URI.
    An item must have every requested label.
    """
    arguments = item_list_arguments(
        "issue",
        repo,
        author=author,
        state=state,
        labels=labels,
        limit=limit,
        order=order,
        query=query,
        since=since,
        until=until,
        sort=sort,
    )
    return await runner.run_json(arguments, ItemListResult)


def is_scoped_ticket_ref(ref: str) -> bool:
    return ref.strip().lower().startswith(("at://", "https://", "http://"))


def ticket_repo_flags(repo: str | None, rkey: str) -> list[str]:
    if repo is not None:
        return ["--repo", repo]
    if not is_scoped_ticket_ref(rkey):
        raise ToolError(
            "Provide repo when rkey is a plain record key, or pass a Tangled URL or at:// URI"
        )
    return []


def require_ticket_repo(repo: str | None, rkey: str) -> None:
    if repo is None and not is_scoped_ticket_ref(rkey):
        raise ToolError(
            "Provide repo when rkey is a plain record key, or pass a Tangled URL or at:// URI"
        )


@mcp.tool(annotations=READ_ONLY)
async def view_issue(
    rkey: TicketRef,
    repo: RepoTarget | None = None,
    comments: bool = False,
) -> ViewResult:
    """Read an issue's body, state, and optionally its comments.

    Pass rkey as a record key (with repo), Tangled web URL, or at:// URI.
    """
    arguments = ["issue", "view", *ticket_repo_flags(repo, rkey)]
    if comments:
        arguments.append("--comments")
    return await runner.run_json([*arguments, "--", rkey], ViewResult)


@mcp.tool(annotations=WRITE)
async def create_issue(
    repo: RepoTarget,
    title: RecordTitle,
    body: str = "",
    attachments: list[AbsolutePath] | None = None,
    labels: list[LabelRef] | None = None,
    assignees: list[Assignee] | None = None,
) -> CreatedRecordResult:
    """Create an issue. The body supports Markdown.

    Pass attachments with absolute paths to local images (up to 1,000,000 bytes)
    or MP4 videos (up to 5,000,000 bytes). Attached files may be referenced in
    the body with ![alt](path) or are appended to the end of the body.
    Pass labels to apply repository labels by exact name, definition key, or
    definition AT-URI. Pass assignees as handles, DIDs, or "me" to assign
    accounts at creation time. After a timeout, check whether the issue exists
    before retrying.
    """
    return await runner.run_json(
        [
            "issue",
            "create",
            "--repo",
            repo,
            f"--body={body}",
            *repeated_flags("attach", attachments),
            *repeated_flags("label", labels),
            *repeated_flags("assign", assignees),
            "--",
            title,
        ],
        CreatedRecordResult,
    )


@mcp.tool(annotations={**WRITE, "idempotentHint": True})
async def assign_issue(
    rkey: TicketRef,
    repo: RepoTarget | None = None,
    add: list[Assignee] | None = None,
    remove: list[Assignee] | None = None,
    clear: bool = False,
    expected_cid: str | None = None,
) -> AssignResult:
    """Assign, unassign, or clear assignees on an issue.

    Pass rkey as a record key (with repo), Tangled web URL, or at:// URI.
    Each entry in add or remove may be a handle, DID, or "me". Set clear=True
    to remove all existing assignees before adding any listed in add. clear
    cannot be combined with remove. Only the repository owner and collaborators
    can change assignees.
    """
    arguments = assign_ticket_arguments(
        "issue",
        repo,
        rkey,
        add=add,
        remove=remove,
        clear=clear,
        expected_cid=expected_cid,
    )
    return await runner.run_json(arguments, AssignResult)


@mcp.tool(annotations={**WRITE, "idempotentHint": True})
async def edit_issue(
    rkey: TicketRef,
    repo: RepoTarget | None = None,
    title: RecordTitle | None = None,
    body: str | None = None,
    attachments: list[AbsolutePath] | None = None,
    add_labels: list[LabelRef] | None = None,
    remove_labels: list[LabelRef] | None = None,
    clear_labels: bool = False,
    expected_cid: str | None = None,
) -> UpdatedRecordResult:
    """Edit an issue in the specified repository.

    Pass rkey as a record key (with repo), Tangled web URL, or at:// URI.
    Provide a title, body, attachments, or label change. Omitted or null fields
    stay unchanged. Set body to an empty string to clear it (unless attachments
    are provided). Pass attachments with absolute paths to local images (up to
    1,000,000 bytes) or MP4 videos (up to 5,000,000 bytes). Labels match
    repository definitions by exact name, definition key, or definition AT-URI.
    Set clear_labels=True to remove all existing labels, or combine
    clear_labels=True with add_labels to replace them. clear_labels cannot be
    combined with remove_labels. Adding a label that is already applied and
    removing one that is not applied have no effect. A label cannot be added
    and removed in the same edit.
    """
    label_flags = label_edit_flags(add_labels, remove_labels, clear_labels=clear_labels)
    attach_flags = repeated_flags("attach", attachments)
    if title is None and body is None and not attach_flags and not label_flags:
        raise ToolError("Provide title, body, attachments, or labels to edit an issue")
    arguments = ["issue", "edit", *ticket_repo_flags(repo, rkey)]
    if expected_cid is not None:
        arguments.append(f"--expected-cid={expected_cid}")
    if title is not None:
        arguments.append(f"--title={title}")
    if body is not None:
        arguments.append(f"--body={body}")
    arguments.extend(attach_flags)
    arguments.extend(label_flags)
    return await runner.run_json([*arguments, "--", rkey], UpdatedRecordResult)


@mcp.tool(annotations=WRITE)
async def comment_on_issue(
    rkey: TicketRef,
    repo: RepoTarget | None = None,
    body: str = "",
    reply_to: Annotated[str, Field(min_length=1)] | None = None,
    attachments: list[AbsolutePath] | None = None,
) -> CreatedRecordResult:
    """Comment on an issue. The body supports Markdown.

    Pass rkey as a record key (with repo), Tangled web URL, or at:// URI.
    Pass reply_to with a parent comment's rkey or AT-URI to create a threaded
    reply. Pass attachments with absolute paths to local images (up to 1,000,000
    bytes) or MP4 videos (up to 5,000,000 bytes); body may be omitted when
    attachments are provided.
    After a timeout, check whether the comment exists before retrying.
    """
    attach_flags = repeated_flags("attach", attachments)
    if not body.strip() and not attach_flags:
        raise ToolError("Provide a non-empty body or at least one attachment")
    arguments = ["issue", "comment", *ticket_repo_flags(repo, rkey)]
    if body.strip():
        arguments.append(f"--body={body}")
    arguments.extend(attach_flags)
    if reply_to is not None:
        arguments.append(f"--reply-to={reply_to}")
    return await runner.run_json([*arguments, "--", rkey], CreatedRecordResult)


@mcp.tool(annotations=WRITE)
async def close_issue(
    rkey: TicketRef,
    repo: RepoTarget | None = None,
    expected_cid: str | None = None,
) -> StateResult:
    """Close an issue identified by record key (with repo), Tangled URL, or at:// URI."""
    return await runner.run_json(
        [
            "issue",
            "close",
            *ticket_repo_flags(repo, rkey),
            *([f"--expected-cid={expected_cid}"] if expected_cid is not None else []),
            "--",
            rkey,
        ],
        StateResult,
    )


@mcp.tool(annotations=WRITE)
async def complete_issue(
    rkey: TicketRef,
    repo: RepoTarget | None = None,
    expected_cid: str | None = None,
) -> StateResult:
    """Mark an issue completed (record key with repo, Tangled URL, or at:// URI)."""
    return await runner.run_json(
        [
            "issue",
            "complete",
            *ticket_repo_flags(repo, rkey),
            *([f"--expected-cid={expected_cid}"] if expected_cid is not None else []),
            "--",
            rkey,
        ],
        StateResult,
    )


@mcp.tool(annotations=WRITE)
async def reopen_issue(
    rkey: TicketRef,
    repo: RepoTarget | None = None,
    expected_cid: str | None = None,
) -> StateResult:
    """Reopen a closed or completed issue (record key with repo, Tangled URL, or at:// URI)."""
    return await runner.run_json(
        [
            "issue",
            "reopen",
            *ticket_repo_flags(repo, rkey),
            *([f"--expected-cid={expected_cid}"] if expected_cid is not None else []),
            "--",
            rkey,
        ],
        StateResult,
    )


@mcp.tool(annotations={**WRITE, "destructiveHint": True})
async def delete_issue(
    rkey: TicketRef,
    repo: RepoTarget | None = None,
    expected_cid: Annotated[
        str,
        Field(
            description="Reject deletion unless the issue's current CID matches",
            pattern=r"\S",
        ),
    ]
    | None = None,
) -> TicketDeleteResult:
    """Permanently delete an issue from a repository.

    Pass rkey as a record key (with repo), Tangled web URL, or at:// URI.
    Only repository owners and collaborators can delete issues. Prefer
    close_issue or complete_issue unless permanent deletion is intended.
    Pass expected_cid from view_issue to reject deletion if the issue changed.
    """
    return await runner.run_json(
        [
            "issue",
            "delete",
            *ticket_repo_flags(repo, rkey),
            "--yes",
            *([f"--expected-cid={expected_cid}"] if expected_cid is not None else []),
            "--",
            rkey,
        ],
        TicketDeleteResult,
    )


@mcp.tool(annotations=READ_ONLY)
async def list_pull_requests(
    repo: RepoTarget,
    author: Account | None = None,
    state: Literal["open", "closed", "merged"] | None = None,
    labels: list[LabelRef] | None = None,
    limit: ResultLimit = 50,
    order: SortOrder | None = None,
    query: Annotated[str, Field(min_length=1)] | None = None,
    since: Annotated[str, Field(min_length=1)] | None = None,
    until: Annotated[str, Field(min_length=1)] | None = None,
    sort: TicketSort | None = None,
) -> ItemListResult:
    """List or search pull requests and their record keys.

    Filter by author, state, labels, free-text/qualifier query, or date range.
    Each label matches a repository definition by exact name, key, or AT-URI.
    An item must have every requested label.
    """
    arguments = item_list_arguments(
        "pr",
        repo,
        author=author,
        state=state,
        labels=labels,
        limit=limit,
        order=order,
        query=query,
        since=since,
        until=until,
        sort=sort,
    )
    return await runner.run_json(arguments, ItemListResult)


@mcp.tool(annotations=READ_ONLY)
async def view_pull_request(
    rkey: TicketRef | None = None,
    repo: RepoTarget | None = None,
    comments: bool = False,
    checks: bool = False,
    working_directory: AbsolutePath | None = None,
    source_repo: RepoTarget | None = None,
) -> ViewResult:
    """Read a pull request (including all patch rounds, and optionally comments and CI checks).

    Pass rkey as a record key (with repo), Tangled web URL, or at:// URI.
    Omit rkey to infer the current branch's open pull request from working_directory
    (pass repo to override target detection, and source_repo when inferring a fork
    pull request whose checkout remote is not the fork repository).
    """
    if rkey is not None:
        if source_repo is not None:
            raise ToolError(
                "source_repo is only used when omitting rkey to infer a fork pull request"
            )
        repo_flags = ticket_repo_flags(repo, rkey)
    else:
        if working_directory is None:
            raise ToolError(
                "Provide rkey, or provide an absolute working_directory containing a checkout "
                "to infer the current branch's open pull request"
            )
        repo_flags = ["--repo", repo] if repo is not None else []
    arguments = ["pr", "view", *repo_flags]
    if source_repo is not None:
        arguments.append(f"--source-repo={source_repo}")
    if comments:
        arguments.append("--comments")
    if checks:
        arguments.append("--checks")
    if rkey is not None:
        arguments.extend(["--", rkey])
    return await runner.run_json(
        arguments, ViewResult, working_directory=working_directory
    )


@mcp.tool(annotations=READ_ONLY)
async def diff_pull_request(
    rkey: TicketRef, repo: RepoTarget | None = None
) -> PullDiffResult:
    """Read the latest pull request patch for code review (record key with repo, Tangled URL, or at:// URI)."""
    return await runner.run_json(
        ["pr", "diff", *ticket_repo_flags(repo, rkey), "--", rkey], PullDiffResult
    )


@mcp.tool(annotations={**WRITE, "idempotentHint": True})
async def edit_pull_request(
    rkey: TicketRef,
    repo: RepoTarget | None = None,
    title: RecordTitle | None = None,
    body: str | None = None,
    attachments: list[AbsolutePath] | None = None,
    add_labels: list[LabelRef] | None = None,
    remove_labels: list[LabelRef] | None = None,
    clear_labels: bool = False,
    expected_cid: str | None = None,
) -> UpdatedRecordResult:
    """Change the title, body, attachments, or labels of a pull request in the specified repository.

    Pass rkey as a record key (with repo), Tangled web URL, or at:// URI.
    Null leaves a field unchanged. An empty body clears it (unless attachments
    are provided). Pass attachments with absolute paths to local images (up to
    1,000,000 bytes) or MP4 videos (up to 5,000,000 bytes). Labels match
    repository definitions by exact name, definition key, or definition AT-URI.
    Set clear_labels=True to remove all existing labels, or combine
    clear_labels=True with add_labels to replace them. clear_labels cannot be
    combined with remove_labels. Adding a label that is already applied and
    removing one that is not applied have no effect. A label cannot be added
    and removed in the same edit.
    Use update_pull_request to submit code changes.
    """
    label_flags = label_edit_flags(add_labels, remove_labels, clear_labels=clear_labels)
    attach_flags = repeated_flags("attach", attachments)
    if title is None and body is None and not attach_flags and not label_flags:
        raise ToolError(
            "Provide title, body, attachments, or labels to edit a pull request"
        )
    arguments = ["pr", "edit", *ticket_repo_flags(repo, rkey)]
    if expected_cid is not None:
        arguments.append(f"--expected-cid={expected_cid}")
    if title is not None:
        arguments.append(f"--title={title}")
    if body is not None:
        arguments.append(f"--body={body}")
    arguments.extend(attach_flags)
    arguments.extend(label_flags)
    return await runner.run_json([*arguments, "--", rkey], UpdatedRecordResult)


@mcp.tool(annotations={**WRITE, "idempotentHint": True})
async def assign_pull_request(
    rkey: TicketRef,
    repo: RepoTarget | None = None,
    add: list[Assignee] | None = None,
    remove: list[Assignee] | None = None,
    clear: bool = False,
    expected_cid: str | None = None,
) -> AssignResult:
    """Assign, unassign, or clear assignees on a pull request.

    Pass rkey as a record key (with repo), Tangled web URL, or at:// URI.
    Each entry in add or remove may be a handle, DID, or "me". Set clear=True
    to remove all existing assignees before adding any listed in add. clear
    cannot be combined with remove. Only the repository owner and collaborators
    can change assignees.
    """
    arguments = assign_ticket_arguments(
        "pr",
        repo,
        rkey,
        add=add,
        remove=remove,
        clear=clear,
        expected_cid=expected_cid,
    )
    return await runner.run_json(arguments, AssignResult)


@mcp.tool(annotations=WRITE)
async def comment_on_pull_request(
    rkey: TicketRef,
    repo: RepoTarget | None = None,
    body: str = "",
    reply_to: Annotated[str, Field(min_length=1)] | None = None,
    commit: CommitSHA | None = None,
    attachments: list[AbsolutePath] | None = None,
) -> CreatedRecordResult:
    """Add a Markdown comment to a pull request.

    Pass rkey as a record key (with repo), Tangled web URL, or at:// URI.
    Pass reply_to with a comment rkey or AT-URI to reply, or pass commit with a
    full 40- or 64-character hex SHA to pin the comment to a commit. Pass
    attachments with absolute paths to local images (up to 1,000,000 bytes) or
    MP4 videos (up to 5,000,000 bytes); body may be omitted when attachments
    are provided.
    """
    attach_flags = repeated_flags("attach", attachments)
    if not body.strip() and not attach_flags:
        raise ToolError("Provide a non-empty body or at least one attachment")
    arguments = ["pr", "comment", *ticket_repo_flags(repo, rkey)]
    if body.strip():
        arguments.append(f"--body={body}")
    arguments.extend(attach_flags)
    if reply_to is not None:
        arguments.append(f"--reply-to={reply_to}")
    if commit is not None:
        arguments.append(f"--revision={commit}")
    return await runner.run_json([*arguments, "--", rkey], CreatedRecordResult)


@mcp.tool(annotations={**WRITE, "idempotentHint": True})
async def pin_pull_request_comment(
    repo: RepoTarget,
    rkey: RecordKey,
    commit: CommitSHA | None = None,
    unpin: bool = False,
    expected_cid: str | None = None,
) -> UpdatedRecordResult:
    """Pin a pull request comment to a commit, move its pin, or remove its pin.

    Provide either commit (a full 40- or 64-character hex SHA) or unpin=true,
    not both. Pass the comment's record key (rkey), e.g. from view_pull_request
    with comments=true.
    """
    if commit is not None and unpin:
        raise ToolError("Provide either commit or unpin=true, not both")
    if commit is None and not unpin:
        raise ToolError("Provide commit or unpin=true")
    arguments = ["pr", "comment-pin", "--repo", repo]
    if expected_cid is not None:
        arguments.append(f"--expected-cid={expected_cid}")
    if unpin:
        arguments.append("--unpin")
    elif commit is not None:
        arguments.append(f"--revision={commit}")
    return await runner.run_json([*arguments, "--", rkey], UpdatedRecordResult)


@mcp.tool(annotations=WRITE)
async def close_pull_request(
    rkey: TicketRef,
    repo: RepoTarget | None = None,
    expected_cid: str | None = None,
) -> StateResult:
    """Mark a pull request as closed (record key with repo, Tangled URL, or at:// URI)."""
    return await runner.run_json(
        [
            "pr",
            "close",
            *ticket_repo_flags(repo, rkey),
            *([f"--expected-cid={expected_cid}"] if expected_cid is not None else []),
            "--",
            rkey,
        ],
        StateResult,
    )


@mcp.tool(annotations=WRITE)
async def reopen_pull_request(
    rkey: TicketRef,
    repo: RepoTarget | None = None,
    expected_cid: str | None = None,
) -> StateResult:
    """Reopen a closed pull request (record key with repo, Tangled URL, or at:// URI)."""
    return await runner.run_json(
        [
            "pr",
            "reopen",
            *ticket_repo_flags(repo, rkey),
            *([f"--expected-cid={expected_cid}"] if expected_cid is not None else []),
            "--",
            rkey,
        ],
        StateResult,
    )


@mcp.tool(annotations=WRITE)
async def mark_pull_request_merged(
    rkey: TicketRef,
    repo: RepoTarget | None = None,
    expected_cid: str | None = None,
) -> StateResult:
    """Mark a pull request as manually merged.

    Pass rkey as a record key (with repo), Tangled web URL, or at:// URI.
    Only updates the PR status. The code must already be integrated.
    After a timeout inspect the PR status before retrying.
    """
    return await runner.run_json(
        [
            "pr",
            "mark-merged",
            *ticket_repo_flags(repo, rkey),
            *([f"--expected-cid={expected_cid}"] if expected_cid is not None else []),
            "--",
            rkey,
        ],
        StateResult,
    )


type MergeStyle = Literal["merge", "squash", "rebase"]


def _validate_merge_author(raw: str) -> str:
    if any(ch in {"\r", "\n", "\x00"} for ch in raw):
        raise ToolError('author must use "Name <email>" format')
    trimmed = raw.strip()
    name, sep, rest = trimmed.partition("<")
    if not sep or not rest.endswith(">"):
        raise ToolError('author must use "Name <email>" format')
    name = name.strip()
    email = rest[:-1].strip()
    if not name or not email or any(ch in {"<", ">"} for ch in name + email):
        raise ToolError('author must use "Name <email>" format')
    return f"{name} <{email}>"


@mcp.tool(annotations={**WRITE, "destructiveHint": True})
async def merge_pull_request(
    rkey: TicketRef,
    repo: RepoTarget | None = None,
    style: MergeStyle | None = None,
    message: Annotated[
        str,
        Field(
            description="Custom commit message for merge or squash commits (not supported with rebase)"
        ),
    ]
    | None = None,
    author: Annotated[
        str,
        Field(
            min_length=1,
            description='Custom commit author in "Name <email>" format for merge or squash commits (not supported with rebase)',
        ),
    ]
    | None = None,
) -> MergePullResult:
    """Merge a pull request into its target branch.

    Pass rkey as a record key (with repo), Tangled web URL, or at:// URI.
    style defaults to "merge" (merge commit, previously rebase); pass "squash"
    or "rebase" to choose another strategy. message and author are only
    supported for "merge" and "squash" (not "rebase").

    merged=true means the code landed, even if statusRecorded=false.
    Check warnings for a status error. Check the branch after a timeout.
    """
    if style == "rebase" and (message is not None or author is not None):
        raise ToolError("message and author are not supported with style='rebase'")
    arguments = ["pr", "merge", *ticket_repo_flags(repo, rkey)]
    if style is not None:
        arguments.append(f"--{style}")
    input_data: bytes | None = None
    if message is not None:
        if "\x00" in message:
            raise ToolError("commit message must not contain NUL bytes")
        encoded = message.encode("utf-8")
        if len(encoded) > 1_000_000:
            raise ToolError("commit message exceeds 1000000 bytes")
        arguments.append("--message=-")
        input_data = encoded
    if author is not None:
        arguments.append(f"--author={_validate_merge_author(author)}")
    return await runner.run_json(
        [*arguments, "--", rkey], MergePullResult, input_data=input_data
    )


@mcp.tool(annotations={**WRITE, "destructiveHint": True})
async def delete_pull_request(
    rkey: TicketRef,
    repo: RepoTarget | None = None,
    expected_cid: Annotated[
        str,
        Field(
            description="Reject deletion unless the pull request's current CID matches",
            pattern=r"\S",
        ),
    ]
    | None = None,
    force: bool = False,
) -> TicketDeleteResult:
    """Permanently delete a pull request from a repository.

    Pass rkey as a record key (with repo), Tangled web URL, or at:// URI.
    Deletion cannot be undone and requires owner or collaborator permissions.
    Pass expected_cid to require the current record CID before deleting.
    Merged pull requests are rejected unless force is true.
    After a timeout, inspect the pull request before retrying.
    """
    arguments = ["pr", "delete", "--yes", *ticket_repo_flags(repo, rkey)]
    if expected_cid is not None:
        arguments.append(f"--expected-cid={expected_cid}")
    if force:
        arguments.append("--force")
    return await runner.run_json([*arguments, "--", rkey], TicketDeleteResult)


@mcp.tool(annotations=READ_ONLY)
async def list_strings(account: Account | None = None) -> StringListResult:
    """List an account's strings. Uses the tg account when omitted."""
    arguments = ["string", "list", "--"]
    if account is not None:
        arguments.append(account)
    return await runner.run_json(arguments, StringListResult)


@mcp.tool(annotations=READ_ONLY)
async def view_string(
    rkey: RecordKey, account: Account | None = None
) -> StringViewResult:
    """Read a string. Uses the tg account when omitted."""
    arguments = ["string", "view", "--", rkey]
    if account is not None:
        arguments.append(account)
    return await runner.run_json(arguments, StringViewResult)


@mcp.tool(annotations=READ_ONLY)
async def list_ssh_keys(account: Account | None = None) -> SSHKeyListResult:
    """List public SSH keys. Uses the tg account when omitted."""
    arguments = ["ssh-key", "list", "--"]
    if account is not None:
        arguments.append(account)
    return await runner.run_json(arguments, SSHKeyListResult)


type PipelineTriggerKind = Literal[
    "push",
    "pr",
    "pull",
    "pull-request",
    "manual",
    "schedule",
    "org.tangled.event.push",
    "org.tangled.event.pullRequest",
    "org.tangled.ci.trigger.manual",
    "org.tangled.ci.trigger.schedule",
]


@mcp.tool(annotations=READ_ONLY)
async def list_pipelines(
    repo: RepoTarget,
    commits: list[CommitSHA] | None = None,
    revisions: list[Annotated[str, Field(pattern=r"\S")]] | None = None,
    triggers: list[PipelineTriggerKind] | None = None,
    limit: ResultLimit | None = None,
    working_directory: AbsolutePath | None = None,
) -> PipelineListResult:
    """Find pipeline IDs for view_pipeline, pipeline_logs, or cancel_pipeline.

    Optionally filter by full commit SHAs, revisions (HEAD, branch/tag names,
    full refs, commit SHAs, or local Git/jj revisions when working_directory is
    provided), trigger kinds, or a result limit.
    """
    arguments = ["pipeline", "list"]
    arguments.extend(repeated_flags("commit", commits))
    arguments.extend(repeated_flags("revision", revisions))
    arguments.extend(repeated_flags("trigger", triggers))
    if limit is not None:
        arguments.extend(["--limit", str(limit)])
    return await runner.run_json(
        [*arguments, "--", repo],
        PipelineListResult,
        working_directory=working_directory,
    )


@mcp.tool(annotations=READ_ONLY)
async def view_pipeline(
    repo: RepoTarget, pipeline_id: Annotated[str, Field(min_length=1)]
) -> Pipeline:
    """Get a pipeline and its workflow results."""
    return await runner.run_json(
        ["pipeline", "view", "--repo", repo, "--", pipeline_id], Pipeline
    )


@mcp.tool(annotations=READ_ONLY)
async def pipeline_status(
    repo: RepoTarget,
    branch: Annotated[str, Field(pattern=r"\S")] | None = None,
) -> Pipeline:
    """Get a branch's latest pipeline (defaults to the repository's default branch). Failed workflows are included."""
    arguments = ["pipeline", "status"]
    if branch is not None:
        arguments.append(f"--branch={branch}")
    # Accept silent exit 1 for compatibility with older tg binaries that exited
    # non-zero on failed workflows without --exit-status.
    return await runner.run_json(
        [*arguments, "--", repo],
        Pipeline,
        expected_failure=(1, ""),
    )


@mcp.tool(annotations=READ_ONLY)
async def pipeline_statuses(
    repo: RepoTarget,
    commits: Annotated[list[CommitSHA], Field(min_length=1)],
) -> PipelineStatusesResult:
    """Batch-query the latest CI pipeline status for one or more commits."""
    arguments = ["pipeline", "status", *repeated_flags("commit", commits), "--", repo]
    return await runner.run_json(
        arguments,
        PipelineStatusesResult,
        expected_failure=(1, ""),
    )


@mcp.tool(annotations=READ_ONLY)
async def spindle_info(
    repo: RepoTarget | None = None,
    host: Annotated[str, Field(min_length=1)] | None = None,
) -> SpindleInfoResult:
    """Describe a repository's CI spindle (or an explicit spindle host/DID) and probe its health."""
    if repo is None and host is None:
        raise ToolError("Provide either repo or host")
    if repo is not None and host is not None:
        raise ToolError("Provide only one of repo or host")
    arguments = ["pipeline", "spindle", "--public-only"]
    if host is not None:
        arguments.append(f"--host={host}")
    else:
        arguments.extend(["--", repo])
    return await runner.run_json(arguments, SpindleInfoResult)


@mcp.tool(annotations=READ_ONLY)
async def auth_status() -> AuthStatusResult:
    """Check whether the tg account is logged in. Ask the user to run tg auth login <handle> if needed."""
    return await runner.run_json(["auth", "status"], AuthStatusResult)


@mcp.tool(annotations=READ_ONLY)
async def list_accounts() -> AuthAccountListResult:
    """List accounts saved in tg."""
    return await runner.run_json(["auth", "list"], AuthAccountListResult)


@mcp.tool(annotations=READ_ONLY)
async def auth_dir() -> AuthDirResult:
    """Inspect the directory where tg stores file-backed (--insecure) credentials."""
    return await runner.run_json(["auth", "dir"], AuthDirResult)


@mcp.tool(annotations=READ_ONLY)
async def list_config(
    key: Annotated[str, Field(min_length=1)] | None = None,
    include_defaults: bool = False,
) -> ConfigListResult:
    """List effective tg configuration settings and their origins."""
    arguments = ["config", "list"]
    if include_defaults:
        arguments.append("--include-defaults")
    if key is not None:
        arguments.extend(["--", key])
    return await runner.run_json(arguments, ConfigListResult)


@mcp.tool(annotations=READ_ONLY)
async def get_config(
    key: Annotated[str, Field(min_length=1)],
) -> ConfigSetting:
    """Get the effective value and origin of one tg configuration setting."""
    return await runner.run_json(["config", "get", "--", key], ConfigSetting)


@mcp.tool(annotations=READ_ONLY)
async def config_path() -> ConfigPathResult:
    """Inspect the resolved path to tg's configuration file."""
    return await runner.run_json(["config", "path"], ConfigPathResult)


@mcp.tool(annotations=READ_ONLY)
async def actor_profile(
    actor: Annotated[str, Field(min_length=1)] | None = None,
) -> ActorProfileResult:
    """View a Tangled user or organization profile. Omit actor for the active logged-in account."""
    arguments = ["actor", "profile"]
    if actor is not None:
        arguments.extend(["--", actor])
    return await runner.run_json(arguments, ActorProfileResult)


@mcp.tool(annotations=READ_ONLY)
async def actor_activity(
    actor: Annotated[str, Field(min_length=1)] | None = None,
    months: Annotated[int, Field(ge=1, le=12)] = 6,
) -> ActorActivityResult:
    """View an actor's monthly contribution activity graph (commits, issues, PRs, repos)."""
    arguments = ["actor", "activity", f"--months={months}"]
    if actor is not None:
        arguments.extend(["--", actor])
    return await runner.run_json(arguments, ActorActivityResult)


@mcp.tool(annotations=READ_ONLY)
async def search_actors(
    prefix: Annotated[str, Field(min_length=1, max_length=254)],
    limit: Annotated[int, Field(ge=1, le=100)] = 10,
) -> ActorSearchResult:
    """Search Tangled handles by prefix using Bobbin's typeahead endpoint."""
    return await runner.run_json(
        ["actor", "search", f"--limit={limit}", "--", prefix],
        ActorSearchResult,
    )


@mcp.tool(annotations=READ_ONLY)
async def latest_commit(
    target: Annotated[str, Field(min_length=1)] | None = None,
) -> LatestCommitResult:
    """Get the latest ATProto commit CID, rev, and timestamp for an account or repository."""
    arguments = ["actor", "latest-commit", "--public-only"]
    if target is not None:
        arguments.extend(["--", target])
    return await runner.run_json(arguments, LatestCommitResult)


@mcp.tool(annotations=READ_ONLY)
async def knot_info(
    knot: Annotated[str, Field(min_length=1)],
) -> KnotInfoResult:
    """Describe a Knot server (DID, version, capabilities) and probe its health."""
    return await runner.run_json(
        ["knot", "info", "--public-only", "--", knot], KnotInfoResult
    )


@mcp.tool(annotations=READ_ONLY)
async def knot_members(
    knot: Annotated[str, Field(min_length=1)],
    limit: Annotated[int, Field(ge=1, le=100)] = 50,
    cursor: Annotated[str, Field(min_length=1)] | None = None,
) -> KnotMemberListResult:
    """List one page of org.tangled.knot.member entries from a Knot server's did:web repository."""
    arguments = ["knot", "members", "--public-only", f"--limit={limit}"]
    if cursor is not None:
        arguments.append(f"--cursor={cursor}")
    arguments.extend(["--", knot])
    return await runner.run_json(arguments, KnotMemberListResult)


@mcp.tool(annotations=READ_ONLY)
async def inspect_identity(
    identifier: Annotated[str, Field(min_length=1)],
) -> IdentityResult:
    """Resolve a DID or handle and classify it as account, repo, knot, or spindle."""
    return await runner.run_json(["identity", "--", identifier], IdentityResult)


@mcp.tool(annotations=READ_ONLY)
async def get_record(
    uri: Annotated[str, Field(min_length=1, pattern=r"^at://")],
) -> RecordResult:
    """Fetch an ATProto record by AT-URI, routing repo DIDs to their Knot and accounts to their PDS."""
    return await runner.run_json(
        ["record", "get", "--public-only", "--", uri], RecordResult
    )


@mcp.tool(annotations=READ_ONLY)
async def list_records(
    did: Annotated[str, Field(min_length=1)],
    collection: Annotated[str, Field(min_length=1)],
    limit: Annotated[int, Field(ge=1, le=100)] = 50,
    cursor: Annotated[str, Field(min_length=1)] | None = None,
) -> RecordListResult:
    """List one page of ATProto records for a DID/handle and collection from its Knot or PDS."""
    arguments = ["record", "list", "--public-only", f"--limit={limit}"]
    if cursor is not None:
        arguments.append(f"--cursor={cursor}")
    arguments.extend(["--", did, collection])
    return await runner.run_json(arguments, RecordListResult)


@mcp.tool(annotations=READ_ONLY)
async def record_history(
    uri: Annotated[str, Field(min_length=1, pattern=r"^at://")],
    include_values: bool = False,
) -> RecordHistoryResult:
    """List Knot revision history for a record and verify each editor's PDS attestation."""
    arguments = ["record", "history", "--public-only"]
    if include_values:
        arguments.append("--values")
    arguments.extend(["--", uri])
    return await runner.run_json(arguments, RecordHistoryResult)


type XRPCNSID = Annotated[
    str,
    Field(
        description="ATProto XRPC NSID, such as org.tangled.repo.listIssues",
        max_length=317,
        pattern=r"^[a-zA-Z](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?(?:\.[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?)+\.[a-zA-Z][a-zA-Z0-9]{0,62}$",
    ),
]
type APIField = Annotated[
    str,
    Field(
        description="Query parameter for GET or top-level JSON field for POST as KEY=VALUE",
        pattern=r"^[^=]+=[\s\S]*$",
    ),
]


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


def repeated_flags(name: str, values: list[str] | None) -> list[str]:
    return [f"--{name}={value}" for value in values or []]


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


@mcp.tool(annotations=READ_ONLY)
async def view_comment(
    repo: RepoTarget,
    rkey: RecordKey,
) -> CommentViewResult:
    """View an individual issue or pull request comment by its record key."""
    return await runner.run_json(
        ["comment", "view", "--repo", repo, "--", rkey], CommentViewResult
    )


@mcp.tool(annotations=WRITE)
async def edit_comment(
    repo: RepoTarget,
    rkey: RecordKey,
    body: str | None = None,
    attachments: list[AbsolutePath] | None = None,
    revision: CommitSHA | None = None,
    unpin: bool = False,
    expected_cid: str | None = None,
) -> UpdatedRecordResult:
    """Edit an issue or pull request comment's body, attachments, or PR commit pin.

    Provide at least one of body, attachments, revision, or unpin. Attachments
    are absolute paths on the server host to images or MP4 videos; files
    referenced in body are replaced in place and unreferenced files are appended.
    Existing attachments still referenced in body are kept. Pass revision (a full
    commit SHA) or unpin=True to manage a PR comment's commit pin, not both.
    """
    if revision is not None and unpin:
        raise ToolError("revision and unpin cannot be used together")
    if body is None and not attachments and revision is None and not unpin:
        raise ToolError(
            "Provide body, attachments, revision, or unpin=True to edit a comment"
        )
    if body is not None and not body.strip() and not attachments:
        raise ToolError("comment body must not be empty")
    arguments = ["comment", "edit", "--explicit-attachments-only", "--repo", repo]
    if expected_cid is not None:
        arguments.append(f"--expected-cid={expected_cid}")
    if body is not None:
        arguments.append(f"--body={body}")
    arguments.extend(repeated_flags("attach", attachments))
    if revision is not None:
        arguments.append(f"--revision={revision}")
    if unpin:
        arguments.append("--unpin")
    return await runner.run_json([*arguments, "--", rkey], UpdatedRecordResult)


@mcp.tool(annotations={**WRITE, "destructiveHint": True})
async def delete_comment(
    repo: RepoTarget,
    rkey: RecordKey,
    expected_cid: str | None = None,
) -> CommentDeleteResult:
    """Delete an individual issue or pull request comment."""
    arguments = ["comment", "delete", "--repo", repo]
    if expected_cid is not None:
        arguments.append(f"--expected-cid={expected_cid}")
    return await runner.run_json([*arguments, "--", rkey], CommentDeleteResult)


@mcp.tool(annotations=WRITE)
async def clone_repo(repo: RepoTarget, destination: AbsolutePath) -> RepoCloneResult:
    """Clone a repository to an absolute path on the server. Check warnings for setup problems."""
    return await runner.run_json(
        ["repo", "clone", "--", repo, destination], RepoCloneResult
    )


@mcp.tool(annotations=WRITE)
async def create_repo(
    name: RecordKey,
    description: str = "",
    website: NonEmptyText | None = None,
    topics: list[NonEmptyText] | None = None,
    knot: NonEmptyText | None = None,
    spindle: NonEmptyText | None = None,
    default_branch: NonEmptyText | None = None,
    private: bool = False,
    clone: bool = False,
    working_directory: AbsolutePath | None = None,
    push_path: AbsolutePath | None = None,
    remote: NonEmptyText = "origin",
    ssh_port: Annotated[int, Field(ge=1, le=65535)] | None = None,
    contribution_policy: Literal["anyone", "members", "collaborators"] | None = None,
) -> RepoCreateResult:
    """Create a repository under the tg account.

    website sets the repository website URI.
    topics sets up to 50 repository topics (each up to 50 bytes).
    private creates a private repository on a Knot that supports private repositories.
    clone creates a checkout inside working_directory.
    push_path uploads an existing local repository.
    Check cloned, pushed, and warnings for the setup result.
    """
    if clone and working_directory is None:
        raise ToolError(
            "Provide an absolute working_directory where tg can clone the new repository"
        )
    arguments = [
        "repo",
        "create",
        *optional_flags(
            description=description,
            website=website,
            knot=knot,
            spindle=spindle,
            default_branch=default_branch,
            push=push_path,
            remote=remote,
            ssh_port=ssh_port,
            contribution_policy=contribution_policy,
        ),
        *repeated_flags("topic", topics),
    ]
    if private:
        arguments.append("--private")
    if clone:
        arguments.append("--clone")
    return await runner.run_json(
        [*arguments, "--", name], RepoCreateResult, working_directory=working_directory
    )


@mcp.tool(annotations={**WRITE, "destructiveHint": True})
async def delete_repo(repo: RepoTarget) -> RepoDeleteResult:
    """Permanently delete a repository and its Git data."""
    return await runner.run_json(
        ["repo", "delete", "--yes", "--", repo], RepoDeleteResult
    )


@mcp.tool(annotations={**WRITE, "idempotentHint": True})
async def edit_repo(
    repo: RepoTarget,
    description: str | None = None,
    website: str | None = None,
    spindle: str | None = None,
    visibility: Literal["public", "private"] | None = None,
    topics: list[TopicName] | None = None,
    add_topics: list[TopicName] | None = None,
    remove_topics: list[TopicName] | None = None,
    add_labels: list[NonEmptyText] | None = None,
    remove_labels: list[NonEmptyText] | None = None,
    contribution_policy: Literal["anyone", "members", "collaborators"] | None = None,
) -> RepoEditResult:
    """Change repository metadata, visibility, or topics.

    Omit or pass null to leave a field unchanged. Pass an empty string to clear
    description, website, or spindle.
    Pass topics to replace all repository topics, or pass an empty list ([]) to
    clear all topics. Cannot combine topics with add_topics, remove_topics,
    add_labels, or remove_labels.
    Omit visibility to keep the current visibility. Set it to public to publish
    a private repository. Use private only for a repository that is already
    private. Publishing a private repository is permanent. By default,
    publishing lets anyone contribute. Set contribution_policy to choose a
    different policy.
    Use add_topics and remove_topics (or legacy aliases add_labels and
    remove_labels) to add or remove individual repository topics. They do not
    change the labels applied to issues or pull requests.
    """
    has_incremental_topics = bool(
        add_topics or remove_topics or add_labels or remove_labels
    )
    if topics is not None and has_incremental_topics:
        raise ToolError(
            "Cannot combine topics with add_topics, remove_topics, add_labels, or remove_labels"
        )
    if any("\x00" in value for value in (add_labels or []) + (remove_labels or [])):
        raise ToolError("Topic values cannot contain NUL characters")
    flags = optional_flags(
        description=description,
        website=website,
        spindle=spindle,
        visibility=visibility,
        contribution_policy=contribution_policy,
    )
    if topics is not None:
        if topics:
            flags += repeated_flags("topic", topics)
        else:
            flags.append("--no-topics")
    flags += repeated_flags("add-topic", add_topics) + repeated_flags(
        "remove-topic", remove_topics
    )
    flags += list_flag("add-label", add_labels) + list_flag(
        "remove-label", remove_labels
    )
    if not flags:
        raise ToolError("Provide a repository field or topic to update")
    return await runner.run_json(["repo", "edit", *flags, "--", repo], RepoEditResult)


@mcp.tool(annotations=WRITE)
async def fork_repo(
    repo: RepoTarget,
    name: RecordKey | None = None,
    knot: NonEmptyText | None = None,
    private: bool = False,
) -> RepoForkResult:
    """Fork a repository under the tg account.

    Set private to make the fork private. Forks of private repositories are
    always private. If the fork fails after its repository exists, the error
    includes the partial result. declared=false means tg could not confirm the
    owner declaration.
    """
    arguments = ["repo", "fork", *optional_flags(knot=knot)]
    if private:
        arguments.append("--private")
    arguments.extend(["--", repo])
    if name is not None:
        arguments.append(name)
    return await runner.run_json(arguments, RepoForkResult)


@mcp.tool(annotations={**WRITE, "idempotentHint": True})
async def set_repo_default_branch(
    repo: RepoTarget, branch: NonEmptyText
) -> RepoDefaultBranchResult:
    """Set a repository's default branch."""
    return await runner.run_json(
        ["repo", "set-default-branch", "--", branch, repo], RepoDefaultBranchResult
    )


@mcp.tool(annotations=READ_ONLY)
async def inspect_repo_default_remote(
    working_directory: AbsolutePath,
) -> RepoDefaultRemoteResult:
    """Inspect the checkout's preferred Git remote and candidate Tangled remotes."""
    return await runner.run_json(
        ["repo", "set-default"],
        RepoDefaultRemoteResult,
        working_directory=working_directory,
    )


@mcp.tool(annotations={**WRITE, "idempotentHint": True})
async def set_repo_default_remote(
    working_directory: AbsolutePath,
    remote: NonEmptyText | None = None,
    unset: bool = False,
) -> RepoDefaultRemoteResult:
    """Persist or unset the preferred Git remote for repository detection in a checkout.

    Provide remote to persist a remote name in local Git config
    (remote.<name>.tangled-resolved), or set unset=True to clear it.
    """
    if unset and remote is not None:
        raise ToolError("Provide either remote or unset=True, not both")
    if not unset and remote is None:
        raise ToolError(
            "Provide remote to persist a preferred Git remote, or unset=True to clear it"
        )
    arguments = (
        ["repo", "set-default", "--unset"]
        if unset
        else ["repo", "set-default", "--", remote]
    )
    return await runner.run_json(
        arguments, RepoDefaultRemoteResult, working_directory=working_directory
    )


@mcp.tool(annotations={**WRITE, "idempotentHint": True})
async def add_collaborator(
    repo: RepoTarget, account: Account
) -> CollaboratorChangeResult:
    """Grant collaborator access to an account on a repository you own."""
    return await runner.run_json(
        ["repo", "collaborators", "add", *optional_flags(repo=repo), "--", account],
        CollaboratorChangeResult,
    )


@mcp.tool(annotations={**WRITE, "destructiveHint": True, "idempotentHint": True})
async def remove_collaborator(
    repo: RepoTarget, account: Account
) -> CollaboratorChangeResult:
    """Revoke collaborator access from an account on a repository you own."""
    return await runner.run_json(
        ["repo", "collaborators", "remove", *optional_flags(repo=repo), "--", account],
        CollaboratorChangeResult,
    )


@mcp.tool(annotations=WRITE)
async def create_pull_request(
    repo: RepoTarget,
    working_directory: AbsolutePath,
    title: RecordTitle | None = None,
    body: str | None = None,
    fill: bool = False,
    base: NonEmptyText | None = None,
    head: NonEmptyText | None = None,
    source_repo: RepoTarget | None = None,
    attachments: list[AbsolutePath] | None = None,
    labels: list[LabelRef] | None = None,
    assignees: list[Assignee] | None = None,
) -> PRCreateResult:
    """Create a pull request using published commits from a local Git or jj checkout.

    Provide title, or set fill=True to populate title and body from the last
    commit on the source branch. Explicit title or body values override the
    filled commit message. Commit-derived bodies from fill=True are not scanned
    for local Markdown images; explicit attachments are appended. Pass
    attachments with absolute paths to local images (up to 1,000,000 bytes) or
    MP4 videos (up to 5,000,000 bytes). head defaults to the current Git branch
    or nearest jj bookmark on @ or its ancestors above the target branch. For a
    fork, provide source_repo and base. base selects the target branch using a
    local or remote-tracking branch or bookmark (including bookmark@remote in
    jj). Fetch the target remote first; tg uses the target's published tip.
    Pass labels to apply repository labels by exact name, definition key, or
    definition AT-URI. Pass assignees as handles, DIDs, or "me" to assign
    accounts at creation time. Use an existing checkout as working_directory.
    Unservable patches are rejected before the PR is created. If patch
    submission fails after the ticket exists, the error includes the partial
    result; patch_status reports whether the patch was rejected or may have
    been saved.
    """
    if not fill and title is None:
        raise ToolError(
            "Provide title, or set fill=True to populate from the last commit."
        )
    arguments = [
        "pr",
        "create",
        *optional_flags(
            repo=repo,
            title=title,
            body=body,
            base=base,
            head=head,
            source_repo=source_repo,
        ),
        *repeated_flags("attach", attachments),
        *repeated_flags("label", labels),
        *repeated_flags("assign", assignees),
    ]
    if fill:
        arguments.append("--fill")
    return await runner.run_json(
        arguments, PRCreateResult, working_directory=working_directory
    )


@mcp.tool(annotations=WRITE)
async def update_pull_request(
    rkey: TicketRef | None = None,
    repo: RepoTarget | None = None,
    working_directory: AbsolutePath | None = None,
    base: NonEmptyText | None = None,
    head: NonEmptyText | None = None,
    source_repo: RepoTarget | None = None,
    source_branch: NonEmptyText | None = None,
    after: PatchVersion | None = None,
) -> PRUpdateResult:
    """Submit published commits as a new patch round for a PR.

    Pass rkey as a record key (with repo), Tangled web URL, or at:// URI, or omit
    rkey to infer the current branch's open pull request from working_directory.
    base and head accept full 40- or 64-character commit SHAs or local Git
    revisions (local revisions require working_directory). Omit head to use
    the published tip of source_branch (defaulting to the latest round's
    source branch, or the inferred branch when omitting rkey). Omit base to
    compute the merge base with the PR's target branch. Set after to perform a
    client-side pre-submit snapshot check against the expected 0-based latest
    patch version. Use edit_pull_request for title or body changes.
    """
    if rkey is not None:
        require_ticket_repo(repo, rkey)
    elif working_directory is None:
        raise ToolError(
            "Provide rkey, or provide an absolute working_directory containing a checkout "
            "to infer the current branch's open pull request"
        )
    if working_directory is None:
        for name, revision in (("base", base), ("head", head)):
            if (
                revision is not None
                and re.fullmatch(
                    r"(?:[0-9a-fA-F]{40}|[0-9a-fA-F]{64})", revision.strip()
                )
                is None
            ):
                raise ToolError(
                    f"Provide an absolute working_directory containing a checkout to "
                    f"resolve {name}, or pass a full 40- or 64-character commit SHA"
                )
    arguments = [
        "pr",
        "update",
        *optional_flags(
            repo=repo,
            base=base,
            head=head,
            source_repo=source_repo,
            source_branch=source_branch,
            after=after,
        ),
    ]
    if rkey is not None:
        arguments.extend(["--", rkey])
    return await runner.run_json(
        arguments, PRUpdateResult, working_directory=working_directory
    )


@mcp.tool(annotations={**WRITE, "destructiveHint": True})
async def checkout_pull_request(
    rkey: TicketRef,
    working_directory: AbsolutePath,
    repo: RepoTarget | None = None,
    branch: NonEmptyText | None = None,
    force: bool = False,
) -> PRCheckoutResult:
    """Apply a pull request's latest patch to a local branch.

    Pass rkey as a record key (with repo), Tangled web URL, or at:// URI.
    force resets an existing checkout branch.
    Use a checkout of the target repository as working_directory.
    Use diff_pull_request to review the patch without applying it.
    """
    require_ticket_repo(repo, rkey)
    arguments = ["pr", "checkout", *optional_flags(repo=repo, branch=branch)]
    if force:
        arguments.append("--force")
    return await runner.run_json(
        [*arguments, "--", rkey], PRCheckoutResult, working_directory=working_directory
    )


type PipelineRef = Annotated[
    str,
    Field(
        description="Explicit branch or tag ref the commit came from, such as main or refs/tags/v1",
        min_length=1,
    ),
]


def normalize_pipeline_ref(raw: str | None) -> str | None:
    if raw is None:
        return None
    trimmed = raw.strip()
    if (
        not trimmed
        or trimmed.startswith("/")
        or trimmed.endswith("/")
        or any(ch.isspace() or ch == "\x00" for ch in trimmed)
    ):
        raise ToolError(f"Invalid ref {raw!r}")
    return trimmed


class PipelineInputArg(BaseModel):
    """One repeatable key/value workflow input for trigger_pipeline."""

    model_config = ConfigDict(extra="forbid", strict=True)

    key: Annotated[
        str,
        Field(
            description="Input name exposed to workflows as TANGLED_INPUT_<KEY>",
            min_length=1,
            pattern=r"^[^\s=\x00]+$",
        ),
    ]
    value: Annotated[str, Field(description="Input value")]

    @field_validator("value")
    @classmethod
    def _reject_nul(cls, value: str) -> str:
        if "\x00" in value:
            raise ValueError("Input value cannot contain NUL bytes")
        return value


@mcp.tool(annotations=WRITE)
async def trigger_pipeline(
    repo: RepoTarget,
    revision: NonEmptyText,
    ref: PipelineRef | None = None,
    workflows: list[NonEmptyText] | None = None,
    inputs: list[PipelineInputArg] | None = None,
    working_directory: AbsolutePath | None = None,
) -> PipelineTriggerResult:
    """Start CI for a commit, branch, or jj bookmark/revset. Non-SHA revisions need a local checkout.

    Pass ref (such as main or refs/tags/v1) to attach an explicit branch or tag
    ref. Pass inputs as repeatable {key, value} entries exposed to workflows as
    TANGLED_INPUT_<KEY>.
    """
    normalized_ref = normalize_pipeline_ref(ref)
    if (
        working_directory is None
        and re.fullmatch(r"(?:[0-9a-fA-F]{40}|[0-9a-fA-F]{64})", revision) is None
    ):
        raise ToolError(
            "Provide an absolute working_directory containing a checkout to resolve "
            "the revision, or pass a full 40- or 64-character commit SHA"
        )
    arguments = [
        "pipeline",
        "trigger",
        *optional_flags(repo=repo, ref=normalized_ref),
        *list_flag("workflow", workflows),
        *repeated_flags(
            "input",
            [f"{entry.key}={entry.value}" for entry in inputs] if inputs else None,
        ),
        "--",
        revision,
    ]
    return await runner.run_json(
        arguments, PipelineTriggerResult, working_directory=working_directory
    )


@mcp.tool(annotations=WRITE)
async def cancel_pipeline(
    repo: RepoTarget,
    pipeline_id: NonEmptyText,
    workflows: list[NonEmptyText] | None = None,
) -> PipelineCancelResult:
    """Cancel blocked, pending or running workflows. Omit workflows to cancel all."""
    arguments = [
        "pipeline",
        "cancel",
        *optional_flags(repo=repo),
        *list_flag("workflow", workflows),
        "--",
        pipeline_id,
    ]
    return await runner.run_json(arguments, PipelineCancelResult)


@mcp.tool(annotations=READ_ONLY)
async def pipeline_logs(
    repo: RepoTarget,
    pipeline_id: NonEmptyText | None = None,
    workflows: list[NonEmptyText] | None = None,
    max_events: Annotated[int, Field(ge=1, le=10000)] = 500,
    max_bytes: Annotated[int, Field(ge=1, le=1048576)] = 262144,
    timeout_seconds: Annotated[float, Field(gt=0, le=60, allow_inf_nan=False)] = 10,
) -> PipelineLogsResult:
    """Read pipeline logs within time and output limits.

    Omit pipeline_id for the latest pipeline. stopReason explains why collection ended.
    Earlier events remain available if the stream fails. The server timeout also applies.
    A limit or timeout can leave logs incomplete. Filter workflows to narrow the output.
    """
    arguments = [
        "pipeline",
        "logs",
        *optional_flags(repo=repo),
        *list_flag("workflow", workflows),
        "--",
    ]
    if pipeline_id is not None:
        arguments.append(pipeline_id)
    return await runner.collect_logs(
        arguments,
        max_events=max_events,
        max_bytes=max_bytes,
        timeout_seconds=timeout_seconds,
    )


@mcp.tool(annotations=WRITE)
async def create_string(
    filename: NonEmptyText,
    contents: Annotated[str, Field(min_length=1)],
    description: str = "",
) -> CreatedRecordResult:
    """Publish a Tangled string. Pass a display filename and the text as contents."""
    arguments = [
        "string",
        "create",
        *optional_flags(filename=filename, description=description),
        "--",
        "-",
    ]
    return await runner.run_json(
        arguments, CreatedRecordResult, input_data=contents.encode("utf-8")
    )


@mcp.tool(annotations={**WRITE, "destructiveHint": True})
async def delete_string(rkey: RecordKey) -> DeletedRecordResult:
    """Delete a string owned by the tg account."""
    return await runner.run_json(["string", "delete", "--", rkey], DeletedRecordResult)


@mcp.tool(annotations=WRITE)
async def add_ssh_key(
    key_file: AbsolutePath, title: NonEmptyText | None = None
) -> SSHKeyAddResult:
    """Register a public SSH key from an absolute file path on the server."""
    return await runner.run_json(
        ["ssh-key", "add", *optional_flags(title=title), "--", key_file],
        SSHKeyAddResult,
    )


@mcp.tool(annotations={**WRITE, "destructiveHint": True})
async def delete_ssh_key(rkey: RecordKey) -> DeletedRecordResult:
    """Remove a public SSH key from the tg account."""
    return await runner.run_json(["ssh-key", "delete", "--", rkey], DeletedRecordResult)


@mcp.tool(annotations=READ_ONLY)
async def list_labels(
    repo: RepoTarget,
    limit: ResultLimit | None = None,
    order: SortOrder | None = None,
) -> LabelListResult:
    """List label definitions on a repository."""
    arguments = ["label", "list"]
    if limit is not None:
        arguments.extend(["--limit", str(limit)])
    if order is not None:
        arguments.extend(["--order", order])
    return await runner.run_json([*arguments, "--", repo], LabelListResult)


@mcp.tool(annotations=WRITE)
async def create_label(
    repo: RepoTarget,
    name: NonEmptyText,
    key: NonEmptyText | None = None,
    color: NonEmptyText | None = None,
) -> LabelMutationResult:
    """Create a repository label definition.

    When key is omitted, tg derives a lowercase slug from name. Keys are
    immutable and cannot be reclaimed once deleted. Color is a hex value such
    as a855f7 or #a855f7.
    """
    arguments = ["label", "create", "--repo", repo]
    if key is not None:
        arguments.append(f"--key={key}")
    if color is not None:
        arguments.append(f"--color={color}")
    return await runner.run_json([*arguments, "--", name], LabelMutationResult)


@mcp.tool(annotations=WRITE)
async def edit_label(
    repo: RepoTarget,
    label: NonEmptyText,
    name: NonEmptyText | None = None,
    color: str | None = None,
    clear_color: bool = False,
    expected_cid: NonEmptyText | None = None,
) -> LabelMutationResult:
    """Modify a repository label definition's display name or background color.

    Select the label by its display name, key, or AT-URI. Pass clear_color=True
    or color="" to remove the background color. Label keys are immutable.
    """
    if name is None and color is None and not clear_color:
        raise ToolError("Provide name, color, or clear_color to edit a label")
    if color is not None and clear_color:
        raise ToolError("Cannot combine color and clear_color")
    arguments = ["label", "edit", "--repo", repo]
    if expected_cid is not None:
        arguments.append(f"--expected-cid={expected_cid}")
    if name is not None:
        arguments.append(f"--name={name}")
    if color is not None:
        arguments.append(f"--color={color}")
    if clear_color:
        arguments.append("--clear-color")
    return await runner.run_json([*arguments, "--", label], LabelMutationResult)


@mcp.tool(annotations={**WRITE, "destructiveHint": True})
async def delete_label(
    repo: RepoTarget,
    label: NonEmptyText,
    expected_cid: NonEmptyText | None = None,
) -> LabelDeleteResult:
    """Delete a repository label definition by name, key, or AT-URI.

    Tickets carrying the label retain its key reference, and deleted keys are
    permanently retired and cannot be reused.
    """
    arguments = ["label", "delete", "--repo", repo]
    if expected_cid is not None:
        arguments.append(f"--expected-cid={expected_cid}")
    return await runner.run_json([*arguments, "--", label], LabelDeleteResult)


@mcp.tool(annotations=READ_ONLY)
async def list_pending_attestations() -> AttestationListResult:
    """List deferred knot changes awaiting an attestation from the active account."""
    return await runner.run_json(
        ["auth", "attestations", "list"], AttestationListResult
    )


@mcp.tool(annotations={**WRITE, "idempotentHint": True})
async def retry_pending_attestations() -> AttestationRetryResult:
    """Flush queued attestations without repeating the original knot mutations."""
    return await runner.run_json(
        ["auth", "attestations", "retry"], AttestationRetryResult
    )


@mcp.tool(annotations=WRITE)
async def approve_pipeline(
    repo: RepoTarget,
    pipeline_id: NonEmptyText,
) -> PipelineApproveResult:
    """Allow blocked workflows to run. Review the pipeline's source first."""
    return await runner.run_json(
        ["pipeline", "approve", *optional_flags(repo=repo), "--", pipeline_id],
        PipelineApproveResult,
    )


@mcp.tool(annotations=WRITE)
async def retry_pipeline(
    repo: RepoTarget,
    pipeline_id: NonEmptyText,
    workflows: list[NonEmptyText] | None = None,
    failed: bool = False,
) -> PipelineRetryResult:
    """Rerun a pipeline's stored specification, optionally selecting workflows.

    Set failed=true to rerun only workflows that failed, timed out, or were
    cancelled. failed cannot be combined with workflows. A blocked pipeline
    must be approved before it can be retried.
    """
    if failed and workflows:
        raise ToolError("failed cannot be combined with workflows")
    arguments = [
        "pipeline",
        "retry",
        *optional_flags(repo=repo),
        *list_flag("workflow", workflows),
    ]
    if failed:
        arguments.append("--failed")
    return await runner.run_json(
        [*arguments, "--", pipeline_id],
        PipelineRetryResult,
    )


@mcp.tool(annotations=READ_ONLY)
async def list_secrets(repo: RepoTarget) -> SecretListResult:
    """List CI pipeline secret keys and metadata (values are never returned).

    Requires owner or collaborator authentication on the repository. To add a
    secret without passing its value through the model, ask the user to run
    `tg secret add <key> --repo <repo>` on the host.
    """
    return await runner.run_json(["secret", "list", "--", repo], SecretListResult)


@mcp.tool(annotations={**WRITE, "destructiveHint": True})
async def delete_secret(repo: RepoTarget, key: SecretKey) -> SecretDeleteResult:
    """Delete a CI pipeline secret from a repository's spindle."""
    return await runner.run_json(
        ["secret", "delete", *optional_flags(repo=repo), "--", key],
        SecretDeleteResult,
    )


@mcp.tool(annotations={"readOnlyHint": True, "idempotentHint": False})
async def watch_pull_request(
    rkey: TicketRef,
    repo: RepoTarget | None = None,
    cursor: NonEmptyText | None = None,
    timeout_seconds: Annotated[float, Field(ge=1e-9, le=60, allow_inf_nan=False)] = 20,
    max_events: Annotated[int, Field(ge=1, le=10000)] = 100,
    max_bytes: Annotated[int, Field(ge=1, le=16777216)] = 1048576,
) -> PullWatchResult:
    """Collect PR activity in a bounded, resumable batch.

    Pass rkey as a record key (with repo), Tangled web URL, or at:// URI.
    Omit cursor to start a snapshot. Continue with the returned cursor on this host.
    Events cover known record revisions, comments on all rounds, and observed CI
    transitions. Collection only runs during calls; transient CI states and comments
    erased before discovery can be missed. Logs are separate. Reusing a cursor
    replays retained event IDs. Sessions expire after seven days or fail explicitly
    at capacity. Source errors preserve checkpoints. event_too_large does not
    advance past the event. max_bytes bounds encoded events, not result metadata.
    """
    require_ticket_repo(repo, rkey)
    # Leave time for Go to commit the journal and serialize before the runner kills it.
    deadline = min(timeout_seconds, runner.config.timeout_seconds * 0.6)
    deadline_ns = max(1, int(deadline * 1_000_000_000))
    arguments = [
        "pr",
        "watch",
        "--batch",
        *optional_flags(repo=repo, cursor=cursor),
        f"--timeout={deadline_ns}ns",
        f"--max-events={max_events}",
        f"--max-bytes={max_bytes}",
        "--",
        rkey,
    ]
    return await runner.run_json(arguments, PullWatchResult)


@mcp.tool(annotations=READ_ONLY)
async def repo_tree(
    repo: RepoTarget,
    ref: NonEmptyText = "HEAD",
    path: str = "",
) -> GitTreeResult:
    """List files and directories in a remote repository without cloning."""
    arguments = ["repo", "tree", *optional_flags(ref=ref)]
    if path:
        arguments.append(f"--path={path}")
    arguments.extend(["--", repo])
    return await runner.run_json(arguments, GitTreeResult)


@mcp.tool(annotations=READ_ONLY)
async def repo_blob(
    repo: RepoTarget,
    path: NonEmptyText,
    ref: NonEmptyText = "HEAD",
) -> GitBlobResult:
    """Read a remote file's contents from Bobbin without cloning."""
    return await runner.run_json(
        ["repo", "blob", *optional_flags(ref=ref), "--", path, repo],
        GitBlobResult,
    )


@mcp.tool(annotations=READ_ONLY)
async def repo_commits(
    repo: RepoTarget,
    ref: NonEmptyText = "HEAD",
    path: str = "",
    limit: Annotated[int, Field(ge=1, le=100)] = 20,
) -> GitCommitListResult:
    """List remote repository commits without cloning."""
    arguments = ["repo", "commits", *optional_flags(ref=ref, limit=limit)]
    if path:
        arguments.append(f"--path={path}")
    arguments.extend(["--", repo])
    return await runner.run_json(arguments, GitCommitListResult)


@mcp.tool(annotations=READ_ONLY)
async def repo_branches(
    repo: RepoTarget,
    limit: Annotated[int, Field(ge=1, le=100)] = 50,
) -> GitBranchListResult:
    """List remote repository branches without cloning."""
    return await runner.run_json(
        ["repo", "branches", *optional_flags(limit=limit), "--", repo],
        GitBranchListResult,
    )


@mcp.tool(annotations=WRITE)
async def appview_xrpc(
    nsid: XRPCNSID,
    method: Literal["get", "post"] = "get",
    fields: list[APIField] | None = None,
) -> APIResult:
    """Call a generic GET or POST XRPC method on the configured Tangled appview."""
    arguments = [
        "api",
        f"--method={method}",
        *repeated_flags("field", fields),
        "--",
        nsid,
    ]
    return await runner.run_json(arguments, APIResult)


@mcp.tool(annotations=READ_ONLY)
async def list_artifacts(
    repo: RepoTarget,
    tag: NonEmptyText | None = None,
    limit: Annotated[int, Field(ge=1, le=1000)] | None = None,
    order: SortOrder | None = None,
) -> ArtifactListResult:
    """List release artifacts on a repository, optionally filtered to one tag."""
    arguments = [
        "artifact",
        "list",
        *optional_flags(tag=tag, limit=limit, order=order),
        "--",
        repo,
    ]
    return await runner.run_json(arguments, ArtifactListResult)


@mcp.tool(annotations=WRITE)
async def upload_artifact(
    repo: RepoTarget,
    tag: NonEmptyText,
    files: Annotated[list[AbsolutePath], Field(min_length=1)],
    name: NonEmptyText | None = None,
) -> ArtifactUploadResult:
    """Upload one or more local files to a repository knot and attach them to a tag.

    If a multi-file upload fails after earlier files succeeded, the error
    includes the partial JSON result with completed receipts.
    """
    if name is not None and len(files) > 1:
        raise ToolError("name can only be used when uploading a single file")
    arguments = [
        "artifact",
        "upload",
        *optional_flags(repo=repo, tag=tag, name=name),
        "--",
        *files,
    ]
    return await runner.run_json(arguments, ArtifactUploadResult)


@mcp.tool(annotations={**WRITE, "destructiveHint": True})
async def delete_artifact(
    artifact: NonEmptyText,
    repo: RepoTarget | None = None,
    tag: NonEmptyText | None = None,
) -> ArtifactDeleteResult:
    """Delete a release artifact by record key, AT URI, or filename on a tag."""
    if repo is None and (tag is not None or not artifact.startswith("at://")):
        raise ToolError("repo is required unless deleting by an at:// URI without tag")
    arguments = [
        "artifact",
        "delete",
        *optional_flags(repo=repo, tag=tag),
        "--",
        artifact,
    ]
    return await runner.run_json(arguments, ArtifactDeleteResult)


def _reaction_target_implies_repo(value: str) -> bool:
    lower = value.strip().lower()
    return lower.startswith(("at://", "https://", "http://"))


@mcp.tool(annotations={**WRITE, "idempotentHint": True})
async def create_reaction(
    reaction: Annotated[
        str,
        Field(
            description=(
                "Emoji or reaction name: 👍/thumbs_up, 👎/thumbs_down, 😆/laugh, "
                "🎉/hooray, 🫤/confused, ❤️/heart, 🚀/rocket, 👀/eyes"
            ),
            min_length=1,
        ),
    ],
    repo: RepoTarget | None = None,
    ticket: NonEmptyText | None = None,
    comment: NonEmptyText | None = None,
) -> ReactionCreateResult:
    """Add an emoji reaction to a ticket (issue or pull request) or comment.

    Pass exactly one of ticket or comment (a record key, AT-URI, or Tangled URL).
    Omit repo only when ticket or comment is an AT-URI or Tangled URL.
    """
    if not reaction.strip():
        raise ToolError("reaction must not be blank.")
    if (ticket is None) == (comment is None):
        raise ToolError("Pass exactly one of ticket or comment.")
    subject = ticket if ticket is not None else comment
    assert subject is not None
    if not subject.strip():
        raise ToolError("ticket or comment must not be blank.")
    if repo is None and not _reaction_target_implies_repo(subject):
        raise ToolError("Pass repo when ticket or comment is a bare record key.")
    arguments = [
        "reaction",
        "create",
        *optional_flags(repo=repo, on=ticket, on_comment=comment),
        "--",
        reaction,
    ]
    return await runner.run_json(arguments, ReactionCreateResult)


@mcp.tool(annotations={**WRITE, "destructiveHint": True})
async def delete_reaction(
    reaction: Annotated[
        str,
        Field(
            description=(
                "Reaction record key or AT-URI when deleting directly, or emoji/name "
                "when paired with ticket or comment"
            ),
            min_length=1,
        ),
    ],
    repo: RepoTarget | None = None,
    ticket: NonEmptyText | None = None,
    comment: NonEmptyText | None = None,
) -> ReactionDeleteResult:
    """Remove an emoji reaction from a ticket or comment.

    Pass a reaction record key or AT-URI directly, or pass an emoji/name together
    with ticket or comment to remove the active account's matching reaction.
    """
    if not reaction.strip():
        raise ToolError("reaction must not be blank.")
    if ticket is not None and not ticket.strip():
        raise ToolError("ticket must not be blank.")
    if comment is not None and not comment.strip():
        raise ToolError("comment must not be blank.")
    if ticket is not None and comment is not None:
        raise ToolError("Pass at most one of ticket or comment.")
    implied = (
        ticket if ticket is not None else (comment if comment is not None else reaction)
    )
    if repo is None and not _reaction_target_implies_repo(implied):
        raise ToolError("Pass repo unless deleting by AT-URI or Tangled URL.")
    arguments = [
        "reaction",
        "delete",
        *optional_flags(repo=repo, on=ticket, on_comment=comment),
        "--",
        reaction,
    ]
    return await runner.run_json(arguments, ReactionDeleteResult)
