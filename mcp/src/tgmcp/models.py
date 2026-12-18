"""Models for tg JSON output, matching cmd/internal/backend/domain_types.go.

Timestamps and ATProto identifiers stay as strings to preserve CLI values.
Go nil slices and maps can appear as JSON null. Omitted scalar fields use
their Go zero values. Unknown fields are ignored for forward compatibility.
"""

from typing import Annotated, Literal

from pydantic import BaseModel, ConfigDict, Field, JsonValue, RootModel, WithJsonSchema
from pydantic.alias_generators import to_camel


class TGOutput(BaseModel):
    """Read Python field names or tg JSON keys. Write tg JSON keys."""

    model_config = ConfigDict(
        alias_generator=to_camel,
        populate_by_name=True,
        serialize_by_alias=True,
        strict=True,
    )


class Author(TGOutput):
    did: str
    handle: str


class RecordWarning(TGOutput):
    uri: str = ""
    error: str


class Label(TGOutput):
    """A label definition, or a label applied to an issue or pull request."""

    name: str
    color: str = ""
    uri: str


class LabelDefinition(TGOutput):
    """A repository label definition with its key, display name, and optional hex color."""

    key: str
    name: str
    color: str = ""
    uri: str
    cid: str = ""
    created_at: str = ""


class LabelListResult(TGOutput):
    items: list[LabelDefinition] = Field(default_factory=list)
    total: int | None = None
    warnings: list[RecordWarning] = Field(default_factory=list)


class LabelMutationResult(TGOutput):
    key: str
    name: str
    color: str = ""
    uri: str
    cid: str = ""
    created_at: str = ""
    warnings: list[str] = Field(default_factory=list)


class LabelDeleteResult(TGOutput):
    key: str
    name: str = ""
    uri: str


class Item(TGOutput):
    """Issue or pull request listing entry."""

    rkey: str
    uri: str
    title: str
    state: str
    author: Author
    created_at: str
    updated_at: str = ""
    comment_count: int
    source_branch: str = ""
    target_branch: str = ""
    head: str = ""
    round_count: int = 0
    labels: list[Label] = Field(default_factory=list)
    assignees: list[Author] = Field(default_factory=list)


class PipelineWorkflow(TGOutput):
    id: str
    name: str
    status: str
    error: str = ""
    started_at: str = ""
    finished_at: str = ""


class Pipeline(TGOutput):
    id: str
    commit: str
    created_at: str = ""
    repo: str = ""
    source_repo: str = ""
    trigger: (
        dict[
            str,
            Annotated[JsonValue, WithJsonSchema({"description": "Spindle JSON value"})],
        ]
        | None
    ) = Field(
        description="Trigger metadata supplied by the spindle",
    )
    workflows: list[PipelineWorkflow] | None


class RepoSource(TGOutput):
    kind: str
    repo: str = ""
    url: str = ""


class RepoItem(TGOutput):
    name: str
    uri: str
    author: str
    knot: str
    description: str = ""
    website: str = ""
    spindle: str = ""
    topics: list[str] = Field(default_factory=list)
    contribution_policy: str = ""
    source: RepoSource | None = None
    created_at: str
    repo_did: str = ""
    private: bool = False
    stars: int = 0
    pipeline: Pipeline | None = None
    labels: list[Label] = Field(default_factory=list)
    warnings: list[str] = Field(default_factory=list)


class Collaborator(TGOutput):
    subject: Author
    added_by: Author
    created_at: str
    verified_at: str = ""
    effective_since: str


class CollaboratorListResult(TGOutput):
    items: list[Collaborator] = Field(default_factory=list)
    total: int | None = None
    warnings: list[RecordWarning] = Field(default_factory=list)


class CollaboratorChangeResult(TGOutput):
    repo: str
    repo_did: str
    subject: Author
    uri: str
    action: Literal["added", "removed"]


class RepoPermissionsResult(TGOutput):
    repo_did: str
    viewer: str = ""
    role: str
    can_push: bool
    can_contribute: bool | None = None
    contribution_policy: str = ""


class StringItem(TGOutput):
    rkey: str
    uri: str
    filename: str
    description: str = ""
    created_at: str


class SSHKeyItem(TGOutput):
    name: str
    key: str
    created_at: str
    uri: str


class TicketStateCounts(TGOutput):
    open: int
    closed: int
    completed: int


class ItemListResult(TGOutput):
    items: list[Item] | None
    total: int | None = None
    state_counts: TicketStateCounts | None = None
    warnings: list[RecordWarning] = Field(default_factory=list)


class RepoListResult(TGOutput):
    items: list[RepoItem] | None
    warnings: list[RecordWarning] = Field(default_factory=list)


class StringListResult(TGOutput):
    items: list[StringItem] | None
    warnings: list[RecordWarning] = Field(default_factory=list)


class SSHKeyListResult(TGOutput):
    items: list[SSHKeyItem] | None
    warnings: list[RecordWarning] = Field(default_factory=list)


class CommentCommit(TGOutput):
    repo: str = ""
    oid: str
    change: str = ""


class Comment(TGOutput):
    rkey: str
    uri: str
    cid: str = ""
    author: Author
    body: str
    reply_to: str = ""
    commit: CommentCommit | None = None
    created_at: str


class CommentViewResult(TGOutput):
    rkey: str
    uri: str
    cid: str = ""
    subject_uri: str
    subject_cid: str = ""
    subject_rkey: str = ""
    subject_kind: str = ""
    subject_title: str = ""
    author: Author
    body: str
    reply_to: str = ""
    commit: str = ""
    created_at: str


class PatchRound(TGOutput):
    rkey: str
    uri: str
    cid: str = ""
    base: str
    head: str
    source_repo: str = ""
    source_branch: str = ""
    editor: Author | None = None
    created_at: str


class ViewResult(TGOutput):
    cid: str = ""
    uri: str = ""
    """Issue or pull request detail."""

    rkey: str
    title: str
    state: str
    body: str = ""
    author: Author
    created_at: str
    source_branch: str = ""
    target_branch: str = ""
    base: str = ""
    head: str = ""
    round_cid: str = ""
    round_count: int = 0
    rounds: list[PatchRound] = Field(default_factory=list)
    labels: list[Label] = Field(default_factory=list)
    assignees: list[Author] = Field(default_factory=list)
    comments: list[Comment] | None = None
    pipelines: list[Pipeline] | None = None
    warnings: list[str] = Field(default_factory=list)


class StringViewResult(TGOutput):
    rkey: str
    uri: str
    filename: str
    author: Author
    description: str = ""
    contents: str
    created_at: str


class CreatedRecordResult(TGOutput):
    cid: str = ""
    warnings: list[str] = Field(default_factory=list)
    rkey: str = Field(description="Record key for view or edit calls")
    uri: str = Field(description="ATProto record URI. The final component is the rkey.")


class DeletedRecordResult(TGOutput):
    rkey: str


class CommentDeleteResult(TGOutput):
    rkey: str
    uri: str
    warnings: list[str] = Field(default_factory=list)


class TicketDeleteResult(TGOutput):
    rkey: str
    uri: str
    warnings: list[str] = Field(default_factory=list)


class ReactionCreateResult(TGOutput):
    rkey: str = Field(description="Reaction record key")
    uri: str = Field(description="ATProto reaction record URI")
    cid: str = ""
    subject: str = Field(description="AT-URI of the reacted ticket or comment")
    reaction: str = Field(description="Canonical emoji reaction")
    warnings: list[str] = Field(default_factory=list)


class ReactionDeleteResult(TGOutput):
    rkey: str = Field(description="Deleted reaction record key")
    uri: str = Field(description="Deleted reaction record URI")
    warnings: list[str] = Field(default_factory=list)


class UpdatedRecordResult(TGOutput):
    cid: str = ""
    uri: str = ""
    warnings: list[str] = Field(default_factory=list)
    """Record key returned after an edit."""

    rkey: str = Field(
        description="Updated record key. Use a view tool to read the result."
    )


class PRUpdateResult(TGOutput):
    cid: str = ""
    uri: str = ""
    version: int
    warnings: list[str] = Field(default_factory=list)
    """Record key and 0-based patch version returned after updating a pull request."""

    rkey: str = Field(
        description="Updated pull request record key. Use view_pull_request to read the result."
    )


class StateResult(TGOutput):
    cid: str = ""
    uri: str = ""
    warnings: list[str] = Field(default_factory=list)
    rkey: str
    state: str


class AssignResult(TGOutput):
    cid: str = ""
    uri: str = ""
    warnings: list[str] = Field(default_factory=list)
    rkey: str
    assignees: list[Author] = Field(default_factory=list)


class MergePullResult(TGOutput):
    """Merge result, including whether tg recorded the ATProto status."""

    rkey: str
    style: str = ""
    merged: bool = Field(description="True when the code landed on the target branch")
    status_recorded: bool = Field(
        description="Whether tg recorded the PR status. Check merged to see whether the code landed."
    )
    warnings: list[str] = Field(
        default_factory=list,
        description="Status recording errors after the code landed",
    )


class RepoCreateResult(TGOutput):
    repo_did: str = ""
    declared: bool = False
    private: bool = False
    handle: str
    name: str
    uri: str
    knot: str
    cloned: bool = Field(description="Whether the requested local clone succeeded")
    pushed: bool = Field(description="Whether the requested push succeeded")
    default_branch: str = ""
    warnings: list[str] = Field(
        default_factory=list,
        description="Registration or setup warnings. Check the repository before retrying.",
    )


class RepoCloneResult(TGOutput):
    handle: str
    repo: str
    repo_did: str = ""
    destination: str
    warnings: list[str] = Field(default_factory=list)


class RepoEditResult(TGOutput):
    warnings: list[str] = Field(default_factory=list)
    uri: str
    description: str


class RepoDeleteResult(TGOutput):
    uri: str


class RepoDefaultBranchResult(TGOutput):
    warnings: list[str] = Field(default_factory=list)
    uri: str
    branch: str


class RepoDefaultRemoteCandidate(TGOutput):
    remote: str
    target: str
    host: str
    url: str
    preferred: bool = False


class RepoDefaultRemoteResult(TGOutput):
    action: Literal["inspect", "set", "unset"]
    remote: str = ""
    target: str = ""
    host: str = ""
    url: str = ""
    cleared: list[str] = Field(default_factory=list)
    candidates: list[RepoDefaultRemoteCandidate] | None = None
    warnings: list[str] = Field(default_factory=list)


class RepoForkResult(TGOutput):
    repo_did: str = ""
    declared: bool = Field(
        default=False,
        description="Whether the owner declaration for the fork was written",
    )
    private: bool = False
    import_status: str = ""
    import_reason: str = ""
    warnings: list[str] = Field(default_factory=list)
    handle: str
    name: str
    uri: str
    knot: str


class PRCreateResult(TGOutput):
    patch_status: Literal["submitted", "rejected", "unknown"] = Field(
        default="submitted",
        description="Whether the ticket's patch was saved. Anything other than "
        "submitted is only reported in a failed call's partial output.",
    )
    cid: str = ""
    warnings: list[str] = Field(default_factory=list)
    uri: str = Field(
        description="Created PR record URI. The final component is the rkey."
    )
    title: str
    base: str
    head: str


class PRCheckoutResult(TGOutput):
    rkey: str
    branch: str


class PullDiffResult(TGOutput):
    patch: str


class SSHKeyAddResult(TGOutput):
    name: str
    uri: str


class AuthStatusResult(TGOutput):
    authenticated: bool
    status: str = ""
    did: str = ""
    handle: str = ""
    pinned: bool = False
    controller_did: str = ""
    controller_handle: str = ""


class AuthLogoutResult(TGOutput):
    was_logged_in: bool


class AuthAccountResult(TGOutput):
    active: bool
    pinned: bool = False
    did: str
    handle: str
    method: str
    warnings: list[str] | None = Field(default_factory=list)


class AuthSetupGitResult(TGOutput):
    repo: str
    knot: str
    credential_config: str
    use_http_path_config: str = ""
    credential_configs: list[str] | None = Field(default_factory=list)
    use_http_path_configs: list[str] | None = Field(default_factory=list)
    helper: str
    pinned_did: str = ""
    pinned_handle: str = ""
    warnings: list[str] | None = Field(default_factory=list)


class AuthAccountListResult(RootModel[list[AuthAccountResult] | None]):
    """Top-level array returned by tg auth list."""


class AuthDirResult(TGOutput):
    path: str
    exists: bool
    credentials_file: str
    default_storage: str


class ConfigSetting(TGOutput):
    key: str
    value: str
    default: str
    is_default: bool
    source: str
    origin: str = ""


class ConfigListResult(TGOutput):
    config_path: str = ""
    items: list[ConfigSetting] = Field(default_factory=list)


class ConfigPathResult(TGOutput):
    path: str
    exists: bool
    source: str
    origin: str = ""


class PipelineListResult(RootModel[list[Pipeline] | None]):
    """Top-level array returned by tg pipeline list."""


class PipelineStatusResult(TGOutput):
    branch: str = ""
    commit: str
    pipeline: Pipeline | None
    has_failures: bool


class PipelineCommitStatus(TGOutput):
    commit: str
    state: str
    pipeline: Pipeline | None = None


class PipelineStatusesResult(TGOutput):
    items: list[PipelineCommitStatus] = Field(default_factory=list)
    has_failures: bool = False


class SpindleInfoResult(TGOutput):
    host: str
    did: str = ""
    version: str = ""
    capabilities: list[str] = Field(default_factory=list)
    contact_email: str = ""
    privacy_policy: str = ""
    terms_of_service: str = ""
    healthy: bool = False
    health_status: int = 0
    health_latency_ms: int = 0
    health_error: str = ""


class PipelineCancelResult(TGOutput):
    pipeline: str
    workflows: list[str] = Field(default_factory=list)
    cancellation_requested: bool


class PipelineTriggerInput(TGOutput):
    key: str
    value: str


class PipelineTriggerResult(TGOutput):
    pipeline: str
    pipelines: list[str] = Field(default_factory=list)
    message: str = ""
    commit: str
    ref: str = ""
    workflows: list[str] = Field(default_factory=list)
    inputs: list[PipelineTriggerInput] = Field(default_factory=list)


class PipelineLogControl(TGOutput):
    outcome: str = ""
    kind: str
    step: int
    time: str
    status: str = ""
    content: str
    workflow: str
    command: str | None = None


class PipelineLogData(TGOutput):
    step: int
    time: str
    stream: str
    content: str
    workflow: str


class PipelineLogEvent(TGOutput):
    """One JSON line emitted by tg pipeline logs --json."""

    type: str
    control: PipelineLogControl | None = None
    data: PipelineLogData | None = None


class PipelineLogsResult(TGOutput):
    """Collected log events and why collection stopped."""

    events: list[PipelineLogEvent] = Field(default_factory=list)
    stop_reason: Literal[
        "complete", "timeout", "event_limit", "byte_limit", "error"
    ] = Field(
        description="Why collection stopped. complete means the stream ended successfully."
    )
    error: str | None = Field(
        default=None,
        description="Stream error. Collected events remain available.",
    )


class AttestationSubject(TGOutput):
    uri: str
    cid: str


class AttestationEntry(TGOutput):
    rkey: str
    subject: AttestationSubject
    change: str = ""
    private: bool = Field(
        default=False,
        description="True when the attestation belongs to a private repository. Retries write it to Pocket.",
    )
    created_at: str


class AttestationListResult(TGOutput):
    items: list[AttestationEntry]
    warnings: list[str] = Field(default_factory=list)


class AttestationRetryResult(TGOutput):
    retried: int
    pending: int
    warnings: list[str] = Field(default_factory=list)


class PipelineApproveResult(TGOutput):
    pipeline: str
    approval_requested: bool


class PipelineRetryResult(TGOutput):
    pipeline: str
    original_pipeline: str
    workflows: list[str] = Field(default_factory=list)


class SecretItem(TGOutput):
    key: str
    created_at: str
    created_by: Author


class SecretListResult(TGOutput):
    items: list[SecretItem] = Field(default_factory=list)


class SecretAddResult(TGOutput):
    key: str
    added: bool


class SecretDeleteResult(TGOutput):
    key: str
    deleted: bool


class PullWatchEvent(TGOutput):
    version: int
    id: str
    type: str
    pr: str
    source: str
    observed_at: str
    occurred_at: str = ""
    actor: str = ""
    data: Annotated[
        JsonValue,
        WithJsonSchema({"description": "PR activity payload selected by event type"}),
    ]
    cursor: str


class PullWatchError(TGOutput):
    source: str
    code: str
    message: str
    event_id: str = ""


class PullWatchResult(TGOutput):
    events: list[PullWatchEvent]
    cursor: str
    stop_reason: str
    errors: list[PullWatchError]
    coverage: dict[str, str]


class ActorProfileResult(TGOutput):
    did: str
    handle: str = ""
    has_profile: bool = False
    uri: str = ""
    cid: str = ""
    description: str = ""
    location: str = ""
    pronouns: str = ""
    links: list[str] = Field(default_factory=list)
    pinned_repositories: list[str] = Field(default_factory=list)
    preferred_handle: str = ""
    stats: list[str] = Field(default_factory=list)
    is_organization: bool = False


class ActorActivityRepoRef(TGOutput):
    did: str = ""
    name: str
    owner_did: str
    owner_handle: str
    uri: str


class ActorActivityCommit(TGOutput):
    sha: str
    subject: str


class ActorActivityCommitRepo(TGOutput):
    commits: int
    recent: list[ActorActivityCommit] = Field(default_factory=list)
    repo: ActorActivityRepoRef


class ActorActivityTicket(TGOutput):
    comment_count: int
    created_at: str
    repo: ActorActivityRepoRef
    state: str
    title: str
    uri: str


class ActorActivityRepo(TGOutput):
    description: str = ""
    kind: str
    repo: ActorActivityRepoRef


class ActorActivityMonth(TGOutput):
    start: str
    commits: int
    commit_repo_count: int
    commit_repos: list[ActorActivityCommitRepo] = Field(default_factory=list)
    issues: list[ActorActivityTicket] = Field(default_factory=list)
    pulls: list[ActorActivityTicket] = Field(default_factory=list)
    repos: list[ActorActivityRepo] = Field(default_factory=list)


class ActorActivityResult(TGOutput):
    did: str
    handle: str = ""
    months: list[ActorActivityMonth] = Field(default_factory=list)
    truncated: bool = False


class ActorSearchMatch(TGOutput):
    did: str
    handle: str
    uri: str = ""


class ActorSearchResult(TGOutput):
    actors: list[ActorSearchMatch] = Field(default_factory=list)


class LatestCommitResult(TGOutput):
    did: str
    host_kind: str
    host: str
    cid: str
    rev: str
    time: str


class KnotInfoResult(TGOutput):
    host: str
    did: str = ""
    version: str = ""
    capabilities: list[str] = Field(default_factory=list)
    legacy: bool = False
    contact_email: str = ""
    privacy_policy: str = ""
    terms_of_service: str = ""
    healthy: bool = False
    health_status: int = 0
    health_latency_ms: int = 0
    health_error: str = ""


class KnotMember(TGOutput):
    did: str
    handle: str = ""
    created_at: str = ""


class KnotMemberListResult(TGOutput):
    host: str
    knot_did: str
    items: list[KnotMember] = Field(default_factory=list)
    cursor: str = ""


class IdentityService(TGOutput):
    id: str
    type: str
    endpoint: str


class IdentityResult(TGOutput):
    did: str
    kind: str
    handle: str = ""
    pds: str = ""
    knot: str = ""
    spindle: str = ""
    services: list[IdentityService] = Field(default_factory=list)


class RecordResult(TGOutput):
    uri: str
    cid: str = ""
    host_kind: str
    host: str
    value: Annotated[
        JsonValue,
        WithJsonSchema({"description": "JSON value of the ATProto record"}),
    ] = None


class RecordListResult(TGOutput):
    did: str
    collection: str
    host_kind: str
    host: str
    items: list[RecordResult] = Field(default_factory=list)
    cursor: str = ""


class RecordHistoryEntry(TGOutput):
    change_id: str
    editor: str
    created_at: str
    cid: str = ""
    deleted: bool = False
    value: Annotated[
        JsonValue,
        WithJsonSchema({"description": "Optional JSON value of this revision"}),
    ] = None
    attested: bool = False
    attestation_uri: str = ""


class RecordHistoryUnread(TGOutput):
    editor: str
    error: str


class RecordHistoryResult(TGOutput):
    uri: str
    host: str
    versions: list[RecordHistoryEntry] = Field(default_factory=list)
    unread_editors: list[RecordHistoryUnread] = Field(default_factory=list)


class GitSignature(TGOutput):
    name: str
    email: str
    when: str


class GitCommitSummary(TGOutput):
    oid: str
    subject: str
    committer: GitSignature


class GitTreeEntry(TGOutput):
    name: str
    path: str
    kind: str
    size: int
    last_commit: GitCommitSummary | None = None


class GitTreeResult(TGOutput):
    repo: str
    source: str
    ref: str
    path: str
    entries: list[GitTreeEntry] = Field(default_factory=list)


class GitBlobResult(TGOutput):
    repo: str
    ref: str
    path: str
    size: int
    encoding: str
    content: str


class GitCommit(TGOutput):
    oid: str
    subject: str
    message: str
    author: GitSignature
    committer: GitSignature
    parents: list[str] = Field(default_factory=list)
    change_id: str = ""


class GitCommitListResult(TGOutput):
    repo: str
    source: str
    ref: str
    path: str = ""
    commits: list[GitCommit] = Field(default_factory=list)


class GitBranch(TGOutput):
    name: str
    head: str
    default: bool
    committed_at: str = ""


class GitBranchListResult(TGOutput):
    repo: str
    source: str
    default_branch: str = ""
    branches: list[GitBranch] = Field(default_factory=list)


class APIResult(TGOutput):
    nsid: str
    method: str
    status: int
    content_type: str = ""
    data: Annotated[
        JsonValue,
        WithJsonSchema(
            {"description": "Parsed JSON response payload, when applicable"}
        ),
    ] = None
    encoding: str = ""
    body: str = ""


class TemplateSlotDoc(TGOutput):
    key: str
    self_type: str
    doc: str


class TemplateFieldDoc(TGOutput):
    name: str
    type: str
    doc: str


class TemplateTypeDoc(TGOutput):
    name: str
    doc: str
    display: str = ""
    fields: list[TemplateFieldDoc] = Field(default_factory=list)


class TemplateEntryDoc(TGOutput):
    signature: str
    doc: str


class TemplateMethodGroupDoc(TGOutput):
    type: str
    methods: list[TemplateEntryDoc] = Field(default_factory=list)


class TemplateAliasDoc(TGOutput):
    declaration: str
    definition: str
    doc: str = ""
    source: str


class NamedTemplateDoc(TGOutput):
    name: str
    source: str
    color: bool | None = None
    slots: list[str] = Field(default_factory=list)


class TemplateDocsResult(TGOutput):
    active_template: str
    named_templates: list[NamedTemplateDoc] = Field(default_factory=list)
    slots: list[TemplateSlotDoc] = Field(default_factory=list)
    displays: list[TemplateSlotDoc] = Field(default_factory=list)
    aliases: list[TemplateAliasDoc] = Field(default_factory=list)
    types: list[TemplateTypeDoc] = Field(default_factory=list)
    functions: list[TemplateEntryDoc] = Field(default_factory=list)
    methods: list[TemplateMethodGroupDoc] = Field(default_factory=list)
    operators: str


class Artifact(TGOutput):
    """A release artifact attached to a repository commit/tag."""

    rkey: str
    uri: str
    cid: str = ""
    name: str
    commit: str
    tags: list[str] = Field(default_factory=list)
    blob_cid: str
    size: int
    mime_type: str
    author: Author
    created_at: str
    download_url: str = ""


class ArtifactListResult(TGOutput):
    items: list[Artifact] = Field(default_factory=list)
    total: int | None = None
    warnings: list[RecordWarning] = Field(default_factory=list)


class ArtifactUploadItem(TGOutput):
    rkey: str
    uri: str
    cid: str = ""
    name: str
    tag: str
    commit: str
    blob_cid: str
    size: int
    mime_type: str
    download_url: str = ""
    warnings: list[str] = Field(default_factory=list)


class ArtifactUploadResult(TGOutput):
    tag: str
    commit: str
    items: list[ArtifactUploadItem] = Field(default_factory=list)
    warnings: list[str] = Field(default_factory=list)


class ArtifactDeleteResult(TGOutput):
    rkey: str
    uri: str
    name: str = ""
    tag: str = ""
    warnings: list[str] = Field(default_factory=list)
