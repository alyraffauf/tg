package tgmcp

import (
	"math"
)

func ticketTools() []tool {
	return []tool{
		define("list_issues", readOnly, "issue list", (*call).listIssues,
			`List or search issues and their record keys.

Filter by author, state, labels, free-text/qualifier query, or date range.
Each label matches a repository definition by exact name, key, or AT-URI.
An item must have every requested label.`,
			param{"repo", repoTarget},
			param{"author", optional(account)},
			param{"state", optional(choice("open", "closed", "completed"))},
			param{"labels", optional(arrayOf(labelRef))},
			param{"limit", withDefault(resultLimit, 50)},
			param{"order", optional(sortOrder)},
			param{"query", optional(nonempty)},
			param{"since", optional(nonempty)},
			param{"until", optional(nonempty)},
			param{"sort", optional(choice("created", "relevance"))},
		),
		checked("view_issue", readOnly, "issue view", (*call).viewIssue, (*call).requireTicket,
			`Read an issue's body, state, and optionally its comments.

Pass rkey as a record key (with repo), Tangled web URL, or at:// URI.`,
			param{"rkey", ticketRef},
			param{"repo", optional(repoTarget)},
			param{"comments", boolean},
		),
		define("create_issue", write, "issue create", (*call).createIssue,
			`Create an issue. The body supports Markdown.

Pass attachments with absolute paths to local images (up to 1,000,000 bytes)
or MP4 videos (up to 5,000,000 bytes). Attached files may be referenced in
the body with ![alt](path) or are appended to the end of the body.
Pass labels to apply repository labels by exact name, definition key, or
definition AT-URI. Pass assignees as handles, DIDs, or "me" to assign
accounts at creation time. After a timeout, check whether the issue exists
before retrying.`,
			param{"repo", repoTarget},
			param{"title", recordTitle},
			param{"body", withDefault(textValue, "")},
			param{"attachments", optional(arrayOf(absolutePath))},
			param{"labels", optional(arrayOf(labelRef))},
			param{"assignees", optional(arrayOf(assignee))},
		),
		checked("assign_issue", idempotentWrite, "issue assign", (*call).assignIssue, checkAssign,
			`Assign, unassign, or clear assignees on an issue.

Pass rkey as a record key (with repo), Tangled web URL, or at:// URI.
Each entry in add or remove may be a handle, DID, or "me". Set clear=True
to remove all existing assignees before adding any listed in add. clear
cannot be combined with remove. Only the repository owner and collaborators
can change assignees.`,
			param{"rkey", ticketRef},
			param{"repo", optional(repoTarget)},
			param{"add", optional(arrayOf(assignee))},
			param{"remove", optional(arrayOf(assignee))},
			param{"clear", boolean},
			param{"expected_cid", optional(textValue)},
		),
		checked("edit_issue", idempotentWrite, "issue edit", (*call).editIssue, checkEdit,
			`Edit an issue in the specified repository.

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
and removed in the same edit.`,
			param{"rkey", ticketRef},
			param{"repo", optional(repoTarget)},
			param{"title", optional(recordTitle)},
			param{"body", optional(textValue)},
			param{"attachments", optional(arrayOf(absolutePath))},
			param{"add_labels", optional(arrayOf(labelRef))},
			param{"remove_labels", optional(arrayOf(labelRef))},
			param{"clear_labels", boolean},
			param{"expected_cid", optional(textValue)},
		),
		checked("comment_on_issue", write, "issue comment", (*call).commentOnIssue, checkComment,
			`Comment on an issue. The body supports Markdown.

Pass rkey as a record key (with repo), Tangled web URL, or at:// URI.
Pass reply_to with a parent comment's rkey or AT-URI to create a threaded
reply. Pass attachments with absolute paths to local images (up to 1,000,000
bytes) or MP4 videos (up to 5,000,000 bytes); body may be omitted when
attachments are provided.
After a timeout, check whether the comment exists before retrying.`,
			param{"rkey", ticketRef},
			param{"repo", optional(repoTarget)},
			param{"body", withDefault(textValue, "")},
			param{"reply_to", optional(nonempty)},
			param{"attachments", optional(arrayOf(absolutePath))},
		),
		checked("close_issue", write, "issue close", (*call).closeIssue, (*call).requireTicket,
			`Close an issue identified by record key (with repo), Tangled URL, or at:// URI.`,
			param{"rkey", ticketRef},
			param{"repo", optional(repoTarget)},
			param{"expected_cid", optional(textValue)},
		),
		checked("complete_issue", write, "issue complete", (*call).completeIssue, (*call).requireTicket,
			`Mark an issue completed (record key with repo, Tangled URL, or at:// URI).`,
			param{"rkey", ticketRef},
			param{"repo", optional(repoTarget)},
			param{"expected_cid", optional(textValue)},
		),
		checked("reopen_issue", write, "issue reopen", (*call).reopenIssue, (*call).requireTicket,
			`Reopen a closed or completed issue (record key with repo, Tangled URL, or at:// URI).`,
			param{"rkey", ticketRef},
			param{"repo", optional(repoTarget)},
			param{"expected_cid", optional(textValue)},
		),
		checked("delete_issue", destructive, "issue delete", (*call).deleteIssue, (*call).requireTicket,
			`Permanently delete an issue from a repository.

Pass rkey as a record key (with repo), Tangled web URL, or at:// URI.
Only repository owners and collaborators can delete issues. Prefer
close_issue or complete_issue unless permanent deletion is intended.
Pass expected_cid from view_issue to reject deletion if the issue changed.`,
			param{"rkey", ticketRef},
			param{"repo", optional(repoTarget)},
			param{"expected_cid", optional(property{"type": "string", "description": "Reject deletion unless the issue's current CID matches", "pattern": `\S`})},
		),
		define("list_pull_requests", readOnly, "pr list", (*call).listPullRequests,
			`List or search pull requests and their record keys.

Filter by author, state, labels, free-text/qualifier query, or date range.
Each label matches a repository definition by exact name, key, or AT-URI.
An item must have every requested label.`,
			param{"repo", repoTarget},
			param{"author", optional(account)},
			param{"state", optional(choice("open", "closed", "merged"))},
			param{"labels", optional(arrayOf(labelRef))},
			param{"limit", withDefault(resultLimit, 50)},
			param{"order", optional(sortOrder)},
			param{"query", optional(nonempty)},
			param{"since", optional(nonempty)},
			param{"until", optional(nonempty)},
			param{"sort", optional(choice("created", "relevance"))},
		),
		checked("view_pull_request", readOnly, "pr view", (*call).viewPullRequest, checkView,
			`Read a pull request (including all patch rounds, and optionally comments and CI checks).

Pass rkey as a record key (with repo), Tangled web URL, or at:// URI.
Omit rkey to infer the current branch's open pull request from working_directory
(pass repo to override target detection, and source_repo when inferring a fork
pull request whose checkout remote is not the fork repository).`,
			param{"rkey", optional(ticketRef)},
			param{"repo", optional(repoTarget)},
			param{"comments", boolean},
			param{"checks", boolean},
			param{"working_directory", optional(absolutePath)},
			param{"source_repo", optional(repoTarget)},
		),
		checked("diff_pull_request", readOnly, "pr diff", (*call).diffPullRequest, (*call).requireTicket,
			`Read the latest pull request patch for code review (record key with repo, Tangled URL, or at:// URI).`,
			param{"rkey", ticketRef},
			param{"repo", optional(repoTarget)},
		),
		checked("edit_pull_request", idempotentWrite, "pr edit", (*call).editPullRequest, checkEdit,
			`Change the title, body, attachments, or labels of a pull request in the specified repository.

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
Use update_pull_request to submit code changes.`,
			param{"rkey", ticketRef},
			param{"repo", optional(repoTarget)},
			param{"title", optional(recordTitle)},
			param{"body", optional(textValue)},
			param{"attachments", optional(arrayOf(absolutePath))},
			param{"add_labels", optional(arrayOf(labelRef))},
			param{"remove_labels", optional(arrayOf(labelRef))},
			param{"clear_labels", boolean},
			param{"expected_cid", optional(textValue)},
		),
		checked("assign_pull_request", idempotentWrite, "pr assign", (*call).assignPullRequest, checkAssign,
			`Assign, unassign, or clear assignees on a pull request.

Pass rkey as a record key (with repo), Tangled web URL, or at:// URI.
Each entry in add or remove may be a handle, DID, or "me". Set clear=True
to remove all existing assignees before adding any listed in add. clear
cannot be combined with remove. Only the repository owner and collaborators
can change assignees.`,
			param{"rkey", ticketRef},
			param{"repo", optional(repoTarget)},
			param{"add", optional(arrayOf(assignee))},
			param{"remove", optional(arrayOf(assignee))},
			param{"clear", boolean},
			param{"expected_cid", optional(textValue)},
		),
		checked("comment_on_pull_request", write, "pr comment", (*call).commentOnPullRequest, checkComment,
			`Add a Markdown comment to a pull request.

Pass rkey as a record key (with repo), Tangled web URL, or at:// URI.
Pass reply_to with a comment rkey or AT-URI to reply, or pass commit with a
full 40- or 64-character hex SHA to pin the comment to a commit. Pass
attachments with absolute paths to local images (up to 1,000,000 bytes) or
MP4 videos (up to 5,000,000 bytes); body may be omitted when attachments
are provided.`,
			param{"rkey", ticketRef},
			param{"repo", optional(repoTarget)},
			param{"body", withDefault(textValue, "")},
			param{"reply_to", optional(nonempty)},
			param{"commit", optional(commitSHA)},
			param{"attachments", optional(arrayOf(absolutePath))},
		),
		checked("pin_pull_request_comment", idempotentWrite, "pr comment-pin", (*call).pinPullRequestComment, checkPin,
			`Pin a pull request comment to a commit, move its pin, or remove its pin.

Provide either commit (a full 40- or 64-character hex SHA) or unpin=true,
not both. Pass the comment's record key (rkey), e.g. from view_pull_request
with comments=true.`,
			param{"repo", repoTarget},
			param{"rkey", recordKey},
			param{"commit", optional(commitSHA)},
			param{"unpin", boolean},
			param{"expected_cid", optional(textValue)},
		),
		checked("close_pull_request", write, "pr close", (*call).closePullRequest, (*call).requireTicket,
			`Mark a pull request as closed (record key with repo, Tangled URL, or at:// URI).`,
			param{"rkey", ticketRef},
			param{"repo", optional(repoTarget)},
			param{"expected_cid", optional(textValue)},
		),
		checked("reopen_pull_request", write, "pr reopen", (*call).reopenPullRequest, (*call).requireTicket,
			`Reopen a closed pull request (record key with repo, Tangled URL, or at:// URI).`,
			param{"rkey", ticketRef},
			param{"repo", optional(repoTarget)},
			param{"expected_cid", optional(textValue)},
		),
		checked("mark_pull_request_merged", write, "pr mark-merged", (*call).markPullRequestMerged, (*call).requireTicket,
			`Mark a pull request as manually merged.

Pass rkey as a record key (with repo), Tangled web URL, or at:// URI.
Only updates the PR status. The code must already be integrated.
After a timeout inspect the PR status before retrying.`,
			param{"rkey", ticketRef},
			param{"repo", optional(repoTarget)},
			param{"expected_cid", optional(textValue)},
		),
		checked("merge_pull_request", destructive, "pr merge", (*call).mergePullRequest, checkMerge,
			`Merge a pull request into its target branch.

Pass rkey as a record key (with repo), Tangled web URL, or at:// URI.
style defaults to "merge" (merge commit, previously rebase); pass "squash"
or "rebase" to choose another strategy. message and author are only
supported for "merge" and "squash" (not "rebase").

merged=true means the code landed, even if statusRecorded=false.
Check warnings for a status error. Check the branch after a timeout.`,
			param{"rkey", ticketRef},
			param{"repo", optional(repoTarget)},
			param{"style", optional(choice("merge", "squash", "rebase"))},
			param{"message", optional(property{"type": "string", "description": "Custom commit message for merge or squash commits (not supported with rebase)"})},
			param{"author", optional(property{"type": "string", "description": "Custom commit author in \"Name <email>\" format for merge or squash commits (not supported with rebase)", "minLength": 1})},
		),
		checked("delete_pull_request", destructive, "pr delete", (*call).deletePullRequest, (*call).requireTicket,
			`Permanently delete a pull request from a repository.

Pass rkey as a record key (with repo), Tangled web URL, or at:// URI.
Deletion cannot be undone and requires owner or collaborator permissions.
Pass expected_cid to require the current record CID before deleting.
Merged pull requests are rejected unless force is true.
After a timeout, inspect the pull request before retrying.`,
			param{"rkey", ticketRef},
			param{"repo", optional(repoTarget)},
			param{"expected_cid", optional(property{"type": "string", "description": "Reject deletion unless the pull request's current CID matches", "pattern": `\S`})},
			param{"force", boolean},
		),
		define("view_comment", readOnly, "comment view", (*call).viewComment,
			`View an individual issue or pull request comment by its record key.`,
			param{"repo", repoTarget},
			param{"rkey", recordKey},
		),
		checked("edit_comment", write, "comment edit", (*call).editComment, checkEditComment,
			`Edit an issue or pull request comment's body, attachments, or PR commit pin.

Provide at least one of body, attachments, revision, or unpin. Attachments
are absolute paths on the server host to images or MP4 videos; files
referenced in body are replaced in place and unreferenced files are appended.
Existing attachments still referenced in body are kept. Pass revision (a full
commit SHA) or unpin=True to manage a PR comment's commit pin, not both.`,
			param{"repo", repoTarget},
			param{"rkey", recordKey},
			param{"body", optional(textValue)},
			param{"attachments", optional(arrayOf(absolutePath))},
			param{"revision", optional(commitSHA)},
			param{"unpin", boolean},
			param{"expected_cid", optional(textValue)},
		),
		define("delete_comment", destructive, "comment delete", (*call).deleteComment,
			`Delete an individual issue or pull request comment.`,
			param{"repo", repoTarget},
			param{"rkey", recordKey},
			param{"expected_cid", optional(textValue)},
		),
		checked("create_pull_request", write, "pr create", (*call).createPullRequest, checkCreatePull,
			`Create a pull request using published commits from a local Git or jj checkout.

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
been saved.`,
			param{"repo", repoTarget},
			param{"working_directory", absolutePath},
			param{"title", optional(recordTitle)},
			param{"body", optional(textValue)},
			param{"fill", boolean},
			param{"base", optional(nonempty)},
			param{"head", optional(nonempty)},
			param{"source_repo", optional(repoTarget)},
			param{"attachments", optional(arrayOf(absolutePath))},
			param{"labels", optional(arrayOf(labelRef))},
			param{"assignees", optional(arrayOf(assignee))},
		),
		checked("update_pull_request", write, "pr update", (*call).updatePullRequest, checkUpdate,
			`Submit published commits as a new patch round for a PR.

Pass rkey as a record key (with repo), Tangled web URL, or at:// URI, or omit
rkey to infer the current branch's open pull request from working_directory.
base and head accept full 40- or 64-character commit SHAs or local Git
revisions (local revisions require working_directory). Omit head to use
the published tip of source_branch (defaulting to the latest round's
source branch, or the inferred branch when omitting rkey). Omit base to
compute the merge base with the PR's target branch. Set after to perform a
client-side pre-submit snapshot check against the expected 0-based latest
patch version. Use edit_pull_request for title or body changes.`,
			param{"rkey", optional(ticketRef)},
			param{"repo", optional(repoTarget)},
			param{"working_directory", optional(absolutePath)},
			param{"base", optional(nonempty)},
			param{"head", optional(nonempty)},
			param{"source_repo", optional(repoTarget)},
			param{"source_branch", optional(nonempty)},
			param{"after", optional(property{"type": "integer", "description": "0-based patch version index (0 is the initial patch)", "maximum": int64(math.MaxInt64), "minimum": 0})},
		),
		checked("checkout_pull_request", destructive, "pr checkout", (*call).checkoutPullRequest, (*call).requireTicket,
			`Apply a pull request's latest patch to a local branch.

Pass rkey as a record key (with repo), Tangled web URL, or at:// URI.
force resets an existing checkout branch.
Use a checkout of the target repository as working_directory.
Use diff_pull_request to review the patch without applying it.`,
			param{"rkey", ticketRef},
			param{"working_directory", absolutePath},
			param{"repo", optional(repoTarget)},
			param{"branch", optional(nonempty)},
			param{"force", boolean},
		),
		checked("watch_pull_request", watch, "pr watch", (*call).watchPullRequest, (*call).requireTicket,
			`Collect PR activity in a bounded, resumable batch.

Pass rkey as a record key (with repo), Tangled web URL, or at:// URI.
Omit cursor to start a snapshot. Continue with the returned cursor on this host.
Events cover known record revisions, comments on all rounds, and observed CI
transitions. Collection only runs during calls; transient CI states and comments
erased before discovery can be missed. Logs are separate. Reusing a cursor
replays retained event IDs. Sessions expire after seven days or fail explicitly
at capacity. Source errors preserve checkpoints. event_too_large does not
advance past the event. max_bytes bounds encoded events, not result metadata.`,
			param{"rkey", ticketRef},
			param{"repo", optional(repoTarget)},
			param{"cursor", optional(nonempty)},
			param{"timeout_seconds", withDefault(property{"type": "number", "maximum": 60, "minimum": 1e-09}, 20)},
			param{"max_events", withDefault(positiveInt(10000), 100)},
			param{"max_bytes", withDefault(positiveInt(16777216), 1048576)},
		),
		checked("create_reaction", idempotentWrite, "reaction create", (*call).createReaction, checkReaction,
			`Add an emoji reaction to a ticket (issue or pull request) or comment.

Pass exactly one of ticket or comment (a record key, AT-URI, or Tangled URL).
Omit repo only when ticket or comment is an AT-URI or Tangled URL.`,
			param{"reaction", property{"type": "string", "description": "Emoji or reaction name: 👍/thumbs_up, 👎/thumbs_down, 😆/laugh, 🎉/hooray, 🫤/confused, ❤️/heart, 🚀/rocket, 👀/eyes", "minLength": 1}},
			param{"repo", optional(repoTarget)},
			param{"ticket", optional(nonempty)},
			param{"comment", optional(nonempty)},
		),
		checked("delete_reaction", destructive, "reaction delete", (*call).deleteReaction, checkReaction,
			`Remove an emoji reaction from a ticket or comment.

Pass a reaction record key or AT-URI directly, or pass an emoji/name together
with ticket or comment to remove the active account's matching reaction.`,
			param{"reaction", property{"type": "string", "description": "Reaction record key or AT-URI when deleting directly, or emoji/name when paired with ticket or comment", "minLength": 1}},
			param{"repo", optional(repoTarget)},
			param{"ticket", optional(nonempty)},
			param{"comment", optional(nonempty)},
		),
	}
}
