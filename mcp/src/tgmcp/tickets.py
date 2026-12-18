"""Issue, pull request and discussion tools."""

import re
from typing import Annotated, Literal

from fastmcp import FastMCP
from fastmcp.exceptions import ToolError
from pydantic import Field

from tgmcp.arguments import (
    READ_ONLY,
    WRITE,
    AbsolutePath,
    Account,
    Assignee,
    CommitSHA,
    LabelRef,
    NonEmptyText,
    PatchVersion,
    RecordKey,
    RecordTitle,
    RepoTarget,
    ResultLimit,
    SortOrder,
    TicketRef,
    TicketSort,
    assign_ticket_arguments,
    label_edit_flags,
    optional_flags,
    repeated_flags,
    require_ticket_repo,
    ticket_repo_flags,
)
from tgmcp.models import (
    AssignResult,
    CommentDeleteResult,
    CommentViewResult,
    CreatedRecordResult,
    ItemListResult,
    MergePullResult,
    PRCheckoutResult,
    PRCreateResult,
    PRUpdateResult,
    PullDiffResult,
    PullWatchResult,
    ReactionCreateResult,
    ReactionDeleteResult,
    StateResult,
    TicketDeleteResult,
    UpdatedRecordResult,
    ViewResult,
)
from tgmcp.runner import TGRunner


def register_tickets(mcp: FastMCP, runner: TGRunner) -> None:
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
        label_flags = label_edit_flags(
            add_labels, remove_labels, clear_labels=clear_labels
        )
        attach_flags = repeated_flags("attach", attachments)
        if title is None and body is None and not attach_flags and not label_flags:
            raise ToolError(
                "Provide title, body, attachments, or labels to edit an issue"
            )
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
                *(
                    [f"--expected-cid={expected_cid}"]
                    if expected_cid is not None
                    else []
                ),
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
                *(
                    [f"--expected-cid={expected_cid}"]
                    if expected_cid is not None
                    else []
                ),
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
                *(
                    [f"--expected-cid={expected_cid}"]
                    if expected_cid is not None
                    else []
                ),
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
                *(
                    [f"--expected-cid={expected_cid}"]
                    if expected_cid is not None
                    else []
                ),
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
        label_flags = label_edit_flags(
            add_labels, remove_labels, clear_labels=clear_labels
        )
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
                *(
                    [f"--expected-cid={expected_cid}"]
                    if expected_cid is not None
                    else []
                ),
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
                *(
                    [f"--expected-cid={expected_cid}"]
                    if expected_cid is not None
                    else []
                ),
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
                *(
                    [f"--expected-cid={expected_cid}"]
                    if expected_cid is not None
                    else []
                ),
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
            [*arguments, "--", rkey],
            PRCheckoutResult,
            working_directory=working_directory,
        )

    @mcp.tool(annotations={"readOnlyHint": True, "idempotentHint": False})
    async def watch_pull_request(
        rkey: TicketRef,
        repo: RepoTarget | None = None,
        cursor: NonEmptyText | None = None,
        timeout_seconds: Annotated[
            float, Field(ge=1e-9, le=60, allow_inf_nan=False)
        ] = 20,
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
            ticket
            if ticket is not None
            else (comment if comment is not None else reaction)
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
