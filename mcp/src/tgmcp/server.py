"""MCP tools for the tg CLI."""

import re
from typing import Annotated, Literal

from fastmcp import FastMCP
from fastmcp.exceptions import ToolError
from pydantic import BaseModel, ConfigDict, Field, field_validator

from tgmcp.arguments import (
    READ_ONLY,
    WRITE,
    AbsolutePath,
    Account,
    CommitSHA,
    NonEmptyText,
    RecordKey,
    RepoTarget,
    ResultLimit,
    SecretKey,
    SortOrder,
    TopicName,
    list_flag,
    optional_flags,
    repeated_flags,
)
from tgmcp.models import (
    ActorActivityResult,
    ActorProfileResult,
    ActorSearchResult,
    APIResult,
    ArtifactDeleteResult,
    ArtifactListResult,
    ArtifactUploadResult,
    AttestationListResult,
    AttestationRetryResult,
    AuthAccountListResult,
    AuthDirResult,
    AuthStatusResult,
    CollaboratorChangeResult,
    CollaboratorListResult,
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
    KnotInfoResult,
    KnotMemberListResult,
    LabelDeleteResult,
    LabelListResult,
    LabelMutationResult,
    LatestCommitResult,
    Pipeline,
    PipelineApproveResult,
    PipelineCancelResult,
    PipelineListResult,
    PipelineLogsResult,
    PipelineRetryResult,
    PipelineStatusesResult,
    PipelineTriggerResult,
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
    StringListResult,
    StringViewResult,
)
from tgmcp.runner import TGConfig, TGRunner
from tgmcp.tickets import register_tickets

mcp = FastMCP(
    "tgmcp",
    instructions="""Tools for Tangled, a Git forge on ATProto. Use them to manage
repositories, issues, and pull requests, inspect patches, and monitor CI pipelines.""",
)
runner = TGRunner(TGConfig.from_env())
register_tickets(mcp, runner)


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
    elif repo is not None:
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
        if remote is None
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
