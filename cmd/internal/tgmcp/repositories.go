package tgmcp

import (
	"cmp"
	"context"
	"errors"
	"strconv"
	"strings"

	"github.com/alyraffauf/tg/cmd/internal/app"
	"github.com/alyraffauf/tg/cmd/internal/backend"
)

func repoTools() []tool {
	return []tool{
		define("view_repo", readOnly, "repo view", (*call).viewRepo,
			`Get repository metadata, its label definitions, and its latest pipeline, if available.`,
			param{"repo", repoTarget},
		),
		define("list_collaborators", readOnly, "repo collaborators", (*call).listCollaborators,
			`List collaborator grants on a repository.`,
			param{"repo", repoTarget},
		),
		define("repo_permissions", readOnly, "repo permissions", (*call).repoPermissions,
			`Inspect the active account's advisory role and permissions on a repository.`,
			param{"repo", repoTarget},
		),
		define("list_repos", readOnly, "repo list", (*call).listRepos,
			`List an account's repositories. Uses the tg account when omitted.`,
			param{"account", optional(account)},
		),
		define("search_repos", readOnly, "repo search", (*call).searchRepos,
			`Search repositories indexed by Tangled.`,
			param{"query", nonempty},
			param{"limit", withDefault(resultLimit, 50)},
		),
		define("clone_repo", write, "repo clone", (*call).cloneRepo,
			`Clone a repository to an absolute path on the server. Check warnings for setup problems.`,
			param{"repo", repoTarget},
			param{"destination", absolutePath},
		),
		checked("create_repo", write, "repo create", (*call).createRepo, checkCreateRepo,
			`Create a repository under the tg account.

website sets the repository website URI.
topics sets up to 50 repository topics (each up to 50 bytes).
private creates a private repository on a Knot that supports private repositories.
clone creates a checkout inside working_directory.
push_path uploads an existing local repository.
Check cloned, pushed, and warnings for the setup result.`,
			param{"name", recordKey},
			param{"description", withDefault(textValue, "")},
			param{"website", optional(nonempty)},
			param{"topics", optional(arrayOf(nonempty))},
			param{"knot", optional(nonempty)},
			param{"spindle", optional(nonempty)},
			param{"default_branch", optional(nonempty)},
			param{"private", boolean},
			param{"clone", boolean},
			param{"working_directory", optional(absolutePath)},
			param{"push_path", optional(absolutePath)},
			param{"remote", withDefault(nonempty, "origin")},
			param{"ssh_port", optional(positiveInt(65535))},
			param{"contribution_policy", optional(contributionPolicy)},
		),
		define("delete_repo", destructive, "repo delete", (*call).deleteRepo,
			`Permanently delete a repository and its Git data.`,
			param{"repo", repoTarget},
		),
		checked("edit_repo", idempotentWrite, "repo edit", (*call).editRepo, checkEditRepo,
			`Change repository metadata, visibility, or topics.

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
change the labels applied to issues or pull requests.`,
			param{"repo", repoTarget},
			param{"description", optional(textValue)},
			param{"website", optional(textValue)},
			param{"spindle", optional(textValue)},
			param{"visibility", optional(choice("public", "private"))},
			param{"topics", optional(arrayOf(topicName))},
			param{"add_topics", optional(arrayOf(topicName))},
			param{"remove_topics", optional(arrayOf(topicName))},
			param{"add_labels", optional(arrayOf(nonempty))},
			param{"remove_labels", optional(arrayOf(nonempty))},
			param{"contribution_policy", optional(contributionPolicy)},
		),
		define("fork_repo", write, "repo fork", (*call).forkRepo,
			`Fork a repository under the tg account.

Set private to make the fork private. Forks of private repositories are
always private. If the fork fails after its repository exists, the error
includes the partial result. declared=false means tg could not confirm the
owner declaration.`,
			param{"repo", repoTarget},
			param{"name", optional(recordKey)},
			param{"knot", optional(nonempty)},
			param{"private", boolean},
		),
		define("set_repo_default_branch", idempotentWrite, "repo set-default-branch", (*call).setRepoDefaultBranch,
			`Set a repository's default branch.`,
			param{"repo", repoTarget},
			param{"branch", nonempty},
		),
		define("inspect_repo_default_remote", readOnly, "repo set-default", (*call).inspectRepoDefaultRemote,
			`Inspect the checkout's preferred Git remote and candidate Tangled remotes.`,
			param{"working_directory", absolutePath},
		),
		checked("set_repo_default_remote", idempotentWrite, "repo set-default", (*call).setRepoDefaultRemote, checkRemote,
			`Persist or unset the preferred Git remote for repository detection in a checkout.

Provide remote to persist a remote name in local Git config
(remote.<name>.tangled-resolved), or set unset=True to clear it.`,
			param{"working_directory", absolutePath},
			param{"remote", optional(nonempty)},
			param{"unset", boolean},
		),
		define("add_collaborator", idempotentWrite, "repo collaborators add", (*call).addCollaborator,
			`Grant collaborator access to an account on a repository you own.`,
			param{"repo", repoTarget},
			param{"account", account},
		),
		define("remove_collaborator", idempotentDelete, "repo collaborators remove", (*call).removeCollaborator,
			`Revoke collaborator access from an account on a repository you own.`,
			param{"repo", repoTarget},
			param{"account", account},
		),
		define("list_labels", readOnly, "label list", (*call).listLabels,
			`List label definitions on a repository.`,
			param{"repo", repoTarget},
			param{"limit", optional(resultLimit)},
			param{"order", optional(sortOrder)},
		),
		define("create_label", write, "label create", (*call).createLabel,
			`Create a repository label definition.

When key is omitted, tg derives a lowercase slug from name. Keys are
immutable and cannot be reclaimed once deleted. Color is a hex value such
as a855f7 or #a855f7.`,
			param{"repo", repoTarget},
			param{"name", nonempty},
			param{"key", optional(nonempty)},
			param{"color", optional(nonempty)},
		),
		checked("edit_label", write, "label edit", (*call).editLabel, checkEditLabel,
			`Modify a repository label definition's display name or background color.

Select the label by its display name, key, or AT-URI. Pass clear_color=True
or color="" to remove the background color. Label keys are immutable.`,
			param{"repo", repoTarget},
			param{"label", nonempty},
			param{"name", optional(nonempty)},
			param{"color", optional(textValue)},
			param{"clear_color", boolean},
			param{"expected_cid", optional(nonempty)},
		),
		define("delete_label", destructive, "label delete", (*call).deleteLabel,
			`Delete a repository label definition by name, key, or AT-URI.

Tickets carrying the label retain its key reference, and deleted keys are
permanently retired and cannot be reused.`,
			param{"repo", repoTarget},
			param{"label", nonempty},
			param{"expected_cid", optional(nonempty)},
		),
		define("repo_tree", readOnly, "repo tree", (*call).repoTree,
			`List files and directories in a remote repository without cloning.`,
			param{"repo", repoTarget},
			param{"ref", withDefault(nonempty, "HEAD")},
			param{"path", withDefault(textValue, "")},
		),
		define("repo_blob", readOnly, "repo blob", (*call).repoBlob,
			`Read a remote file's contents from Bobbin without cloning.`,
			param{"repo", repoTarget},
			param{"path", nonempty},
			param{"ref", withDefault(nonempty, "HEAD")},
		),
		define("repo_commits", readOnly, "repo commits", (*call).repoCommits,
			`List remote repository commits without cloning.`,
			param{"repo", repoTarget},
			param{"ref", withDefault(nonempty, "HEAD")},
			param{"path", withDefault(textValue, "")},
			param{"limit", withDefault(positiveInt(100), 20)},
		),
		define("repo_branches", readOnly, "repo branches", (*call).repoBranches,
			`List remote repository branches without cloning.`,
			param{"repo", repoTarget},
			param{"limit", withDefault(positiveInt(100), 50)},
		),
		define("list_artifacts", readOnly, "artifact list", (*call).listArtifacts,
			`List release artifacts on a repository, optionally filtered to one tag.`,
			param{"repo", repoTarget},
			param{"tag", optional(nonempty)},
			param{"limit", optional(positiveInt(1000))},
			param{"order", optional(sortOrder)},
		),
		checked("upload_artifact", write, "artifact upload", (*call).uploadArtifact, checkUpload,
			`Upload one or more local files to a repository knot and attach them to a tag.

If a multi-file upload fails after earlier files succeeded, the error
includes the partial JSON result with completed receipts.`,
			param{"repo", repoTarget},
			param{"tag", nonempty},
			param{"files", oneOrMore(absolutePath)},
			param{"name", optional(nonempty)},
		),
		checked("delete_artifact", destructive, "artifact delete", (*call).deleteArtifact, checkArtifact,
			`Delete a release artifact by record key, AT URI, or filename on a tag.`,
			param{"artifact", nonempty},
			param{"repo", optional(repoTarget)},
			param{"tag", optional(nonempty)},
		),
	}
}

func (c *call) viewRepo(ctx context.Context) (*backend.RepoItem, error) {
	repo, err := c.service.ViewRepo(ctx, c.repo)
	if err != nil {
		return nil, err
	}
	if status, statusErr := c.service.PipelineStatus(ctx, c.repo); statusErr == nil {
		repo.Pipeline = status.Pipeline
	}
	return repo, nil
}

func (c *call) listCollaborators(ctx context.Context) (*backend.CollaboratorListResult, error) {
	return c.service.ListCollaborators(ctx, c.repo)
}

func (c *call) repoPermissions(ctx context.Context) (*backend.RepoPermissionsResult, error) {
	return c.service.RepoPermissions(ctx, c.repo)
}

func (c *call) listRepos(ctx context.Context) (*backend.RepoListResult, error) {
	target, err := c.service.AccountOrSelf(ctx, c.str("account"))
	if err != nil {
		return nil, err
	}
	return c.service.ListRepos(ctx, target)
}

func (c *call) searchRepos(ctx context.Context) (*backend.RepoListResult, error) {
	return c.service.SearchRepos(ctx, c.str("query"), c.integer("limit"))
}

func (c *call) cloneRepo(ctx context.Context) (*backend.RepoCloneResult, error) {
	return c.service.CloneRepo(ctx, app.CloneRepoInput{Protocol: c.config.Settings.Protocol, Handle: c.repo.Handle, Repo: c.repo.Repo, RepoDID: c.repo.RepoDID, Destination: c.str("destination")})
}

func (c *call) createRepo(ctx context.Context) (*backend.RepoCreateResult, error) {
	cfg := c.config.Settings
	knot := cmp.Or(c.str("knot"), cfg.Knot)
	sshPort := cfg.SSHPort
	if c.has("ssh_port") {
		sshPort = strconv.Itoa(c.number("ssh_port"))
	}
	port, err := app.ParseRepoCreateSSHPort(sshPort, knot, cfg.Protocol, c.enabled("clone"), c.str("push_path"))
	if err != nil {
		return nil, err
	}
	if c.has("website") && strings.TrimSpace(c.str("website")) == "" {
		return nil, errors.New("website URI must not be empty")
	}
	return c.service.CreateRepo(ctx, app.CreateRepoInput{
		ContributionPolicy: c.str("contribution_policy"), KnotHost: knot, SSHPort: port,
		Name: c.str("name"), Description: c.str("description"), Website: c.str("website"), Topics: c.list("topics"),
		DefaultBranch: c.str("default_branch"), Spindle: c.str("spindle"), Private: c.enabled("private"),
		Clone: c.enabled("clone"), CloneProtocol: cfg.Protocol, PushPath: c.str("push_path"), RemoteName: c.str("remote"),
	})
}

func (c *call) deleteRepo(ctx context.Context) (*backend.RepoDeleteResult, error) {
	return c.service.DeleteRepo(ctx, c.repo)
}

func (c *call) editRepo(ctx context.Context) (*backend.RepoEditResult, error) {
	return c.service.EditRepo(ctx, c.repo, c.repoEdit())
}

func (c *call) forkRepo(ctx context.Context) (*backend.RepoForkResult, error) {
	return c.service.ForkRepoWithOptions(ctx, app.ForkRepoInput{Source: c.repo, Name: cmp.Or(c.str("name"), c.repo.Repo), KnotHost: c.str("knot"), Private: c.enabled("private")})
}

func (c *call) setRepoDefaultBranch(ctx context.Context) (*backend.RepoDefaultBranchResult, error) {
	return c.service.SetRepoDefaultBranch(ctx, c.repo, c.str("branch"))
}

func (c *call) inspectRepoDefaultRemote(ctx context.Context) (*backend.RepoDefaultRemoteResult, error) {
	return c.service.InspectDefaultRemote(ctx)
}

func (c *call) setRepoDefaultRemote(ctx context.Context) (*backend.RepoDefaultRemoteResult, error) {
	if c.enabled("unset") {
		return c.service.UnsetDefaultRemote(ctx)
	}
	return c.service.SetDefaultRemote(ctx, c.str("remote"))
}

func (c *call) addCollaborator(ctx context.Context) (*backend.CollaboratorChangeResult, error) {
	return c.service.AddCollaborator(ctx, c.repo, c.str("account"))
}

func (c *call) removeCollaborator(ctx context.Context) (*backend.CollaboratorChangeResult, error) {
	return c.service.RemoveCollaborator(ctx, c.repo, c.str("account"))
}

func (c *call) listLabels(ctx context.Context) (*backend.LabelListResult, error) {
	return c.service.ListLabels(ctx, c.repo, app.LabelListOptions{Limit: c.integer("limit"), Order: c.str("order")})
}

func (c *call) createLabel(ctx context.Context) (*backend.LabelMutationResult, error) {
	return c.service.CreateLabel(ctx, app.CreateLabelInput{Target: c.repo, Name: c.str("name"), Key: c.str("key"), Color: c.str("color")})
}

func (c *call) editLabel(ctx context.Context) (*backend.LabelMutationResult, error) {
	return c.service.EditLabel(ctx, app.EditLabelInput{Target: c.repo, Selector: c.str("label"), Name: c.optional("name"), Color: c.optional("color"), ClearColor: c.enabled("clear_color"), ExpectedCID: c.str("expected_cid")})
}

func (c *call) deleteLabel(ctx context.Context) (*backend.LabelDeleteResult, error) {
	return c.service.DeleteLabel(ctx, app.DeleteLabelInput{Target: c.repo, Selector: c.str("label"), ExpectedCID: c.str("expected_cid")})
}

func (c *call) repoTree(ctx context.Context) (*backend.GitTreeResult, error) {
	return c.service.RepoTree(ctx, c.repo, c.str("ref"), c.str("path"))
}

func (c *call) repoBlob(ctx context.Context) (*backend.GitBlobResult, error) {
	return c.service.RepoBlob(ctx, c.repo, c.str("ref"), c.str("path"))
}

func (c *call) repoCommits(ctx context.Context) (*backend.GitCommitListResult, error) {
	return c.service.RepoCommits(ctx, c.repo, c.str("ref"), c.str("path"), c.number("limit"))
}

func (c *call) repoBranches(ctx context.Context) (*backend.GitBranchListResult, error) {
	return c.service.RepoBranches(ctx, c.repo, c.number("limit"))
}

func (c *call) listArtifacts(ctx context.Context) (*backend.ArtifactListResult, error) {
	return c.service.ListArtifacts(ctx, c.repo, app.ArtifactListOptions{Tag: c.str("tag"), Limit: c.integer("limit"), Order: c.str("order")})
}

func (c *call) uploadArtifact(ctx context.Context) (*backend.ArtifactUploadResult, error) {
	return c.service.UploadArtifacts(ctx, c.repo, app.ArtifactUploadOptions{Tag: c.str("tag"), Name: c.str("name"), Files: c.list("files")})
}

func (c *call) deleteArtifact(ctx context.Context) (*backend.ArtifactDeleteResult, error) {
	return c.service.DeleteArtifact(ctx, c.repo, app.ArtifactDeleteOptions{Tag: c.str("tag"), Artifact: c.str("artifact")})
}

func checkCreateRepo(c *call) error {
	if c.enabled("clone") && !c.has("working_directory") {
		return toolError("Provide an absolute working_directory where tg can clone the new repository")
	}
	return nil
}

func (c *call) repoEdit() app.EditRepoInput {
	input := app.EditRepoInput{
		Description: c.optional("description"), Website: c.optional("website"), Spindle: c.optional("spindle"),
		Visibility: c.optional("visibility"), ContributionPolicy: c.optional("contribution_policy"),
		AddLabels:    append(c.list("add_topics"), c.list("add_labels")...),
		RemoveLabels: append(c.list("remove_topics"), c.list("remove_labels")...),
	}
	if c.has("topics") {
		input.Topics = new(c.list("topics"))
	}
	return input
}

func checkEditRepo(c *call) error {
	in := c.repoEdit()
	changes := len(in.AddLabels) + len(in.RemoveLabels)
	if in.Topics != nil && changes > 0 {
		return toolError("Cannot combine topics with add_topics, remove_topics, add_labels, or remove_labels")
	}
	for _, label := range append(c.list("add_labels"), c.list("remove_labels")...) {
		if strings.ContainsRune(label, 0) {
			return toolError("Topic values cannot contain NUL characters")
		}
	}
	if changes == 0 && in.Topics == nil && in.Description == nil && in.Website == nil && in.Spindle == nil && in.Visibility == nil && in.ContributionPolicy == nil {
		return toolError("Provide a repository field or topic to update")
	}
	return nil
}

func checkRemote(c *call) error {
	if c.enabled("unset") && c.has("remote") {
		return toolError("Provide either remote or unset=True, not both")
	}
	if !c.enabled("unset") && !c.has("remote") {
		return toolError("Provide remote to persist a preferred Git remote, or unset=True to clear it")
	}
	return nil
}

func checkEditLabel(c *call) error {
	if !c.has("name") && !c.has("color") && !c.enabled("clear_color") {
		return toolError("Provide name, color, or clear_color to edit a label")
	}
	if c.has("color") && c.enabled("clear_color") {
		return toolError("Cannot combine color and clear_color")
	}
	return nil
}

func checkUpload(c *call) error {
	if c.has("name") && len(c.list("files")) > 1 {
		return toolError("name can only be used when uploading a single file")
	}
	return nil
}

func checkArtifact(c *call) error {
	if !c.has("repo") && (c.has("tag") || !strings.HasPrefix(c.str("artifact"), "at://")) {
		return toolError("repo is required unless deleting by an at:// URI without tag")
	}
	return nil
}
