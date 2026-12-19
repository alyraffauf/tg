package backend

import (
	"encoding/json"
	"time"
)

// Author is the owner or creator of a record, resolved from a DID.
type Author struct {
	DID    string `json:"did"`
	Handle string `json:"handle"`
}

// RecordWarning describes a malformed or partially unavailable record that a
// list operation skipped while preserving its valid results.
type RecordWarning struct {
	URI   string `json:"uri,omitempty"`
	Error string `json:"error"`
}

// TicketStateCounts summarizes matching tickets by state before state filters apply.
type TicketStateCounts struct {
	Open      int64 `json:"open"`
	Closed    int64 `json:"closed"`
	Completed int64 `json:"completed"`
}

type ItemListResult struct {
	Items       []Item             `json:"items"`
	Total       *int64             `json:"total,omitempty"`
	StateCounts *TicketStateCounts `json:"stateCounts,omitempty"`
	Warnings    []RecordWarning    `json:"warnings,omitempty"`
}

type RepoListResult struct {
	Items    []RepoItem      `json:"items"`
	Warnings []RecordWarning `json:"warnings,omitempty"`
}

type StringListResult struct {
	Items    []StringItem    `json:"items"`
	Warnings []RecordWarning `json:"warnings,omitempty"`
}

type SSHKeyListResult struct {
	Items    []SSHKeyItem    `json:"items"`
	Warnings []RecordWarning `json:"warnings,omitempty"`
}

// Item is a listing entry for an issue or a pull request. Branch and patch
// round fields are only populated for pulls.
type Item struct {
	Rkey         string `json:"rkey"`
	URI          string `json:"uri"`
	Title        string `json:"title"`
	State        string `json:"state"`
	Author       Author `json:"author"`
	CreatedAt    string `json:"createdAt"`
	UpdatedAt    string `json:"updatedAt,omitempty"`
	CommentCount int64  `json:"commentCount"`
	SourceBranch string `json:"sourceBranch,omitempty"`
	TargetBranch string `json:"targetBranch,omitempty"`
	Head         string `json:"head,omitempty"`
	RoundCount   int    `json:"roundCount,omitempty"`
	// Labels is always present in JSON; an unlabeled item has [].
	Labels []Label `json:"labels"`
	// Assignees is always present in JSON; an unassigned item has [].
	Assignees []Author `json:"assignees"`
}

// RepoSource identifies the upstream repository a Tangled repo was forked or
// imported from.
type RepoSource struct {
	Kind string `json:"kind"`
	Repo string `json:"repo,omitempty"`
	URL  string `json:"url,omitempty"`
}

// RepoItem is a single repository in a listing or view.
type RepoItem struct {
	Name               string      `json:"name"`
	URI                string      `json:"uri"`
	Author             string      `json:"author"`
	Knot               string      `json:"knot"`
	Description        string      `json:"description,omitempty"`
	Website            string      `json:"website,omitempty"`
	Spindle            string      `json:"spindle,omitempty"`
	Topics             []string    `json:"topics,omitempty"`
	ContributionPolicy string      `json:"contributionPolicy,omitempty"`
	Source             *RepoSource `json:"source,omitempty"`
	CreatedAt          string      `json:"createdAt"`
	RepoDid            string      `json:"repoDid,omitempty"`
	Private            bool        `json:"private,omitempty"`
	Stars              int64       `json:"stars,omitempty"`
	Pipeline           *Pipeline   `json:"pipeline,omitempty"`
	// Labels lists the repository's label definitions. ViewRepo always sets
	// it, so JSON has [] for none; listings leave it nil and omit the field.
	Labels   []Label  `json:"labels,omitzero"`
	Warnings []string `json:"warnings,omitempty"`
}

// BrowseResult is the resolved Tangled web URL for a repository or resource.
type BrowseResult struct {
	URL string `json:"url"`
}

// Collaborator is one collaborator entry on a repository.
type Collaborator struct {
	Subject        Author `json:"subject"`
	AddedBy        Author `json:"addedBy"`
	CreatedAt      string `json:"createdAt"`
	VerifiedAt     string `json:"verifiedAt,omitempty"`
	EffectiveSince string `json:"effectiveSince"`
}

// CollaboratorListResult lists a repository's collaborators.
type CollaboratorListResult struct {
	Items    []Collaborator  `json:"items"`
	Total    *int64          `json:"total,omitempty"`
	Warnings []RecordWarning `json:"warnings,omitempty"`
}

// CollaboratorChangeResult is returned when adding or removing a repository collaborator.
type CollaboratorChangeResult struct {
	Repo    string `json:"repo"`
	RepoDID string `json:"repoDid"`
	Subject Author `json:"subject"`
	URI     string `json:"uri"`
	Action  string `json:"action"`
}

// LabelDefinition is a repository label definition with its record key,
// display name, optional hex background color, AT-URI, CID, and creation time.
type LabelDefinition struct {
	Key       string `json:"key"`
	Name      string `json:"name"`
	Color     string `json:"color,omitempty"`
	URI       string `json:"uri"`
	CID       string `json:"cid,omitempty"`
	CreatedAt string `json:"createdAt,omitempty"`
}

// LabelListResult lists a repository's label definitions.
type LabelListResult struct {
	Items    []LabelDefinition `json:"items"`
	Total    *int64            `json:"total,omitempty"`
	Warnings []RecordWarning   `json:"warnings,omitempty"`
}

// LabelMutationResult is returned when creating or editing a label definition.
type LabelMutationResult struct {
	Key       string   `json:"key"`
	Name      string   `json:"name"`
	Color     string   `json:"color,omitempty"`
	URI       string   `json:"uri"`
	CID       string   `json:"cid,omitempty"`
	CreatedAt string   `json:"createdAt,omitempty"`
	Warnings  []string `json:"warnings,omitempty"`
}

// LabelDeleteResult is returned when deleting a label definition.
type LabelDeleteResult struct {
	Key  string `json:"key"`
	Name string `json:"name,omitempty"`
	URI  string `json:"uri"`
}

// Artifact is one release artifact attached to a repository commit/tag.
type Artifact struct {
	Rkey        string   `json:"rkey"`
	URI         string   `json:"uri"`
	CID         string   `json:"cid,omitempty"`
	Name        string   `json:"name"`
	Commit      string   `json:"commit"`
	Tags        []string `json:"tags,omitempty"`
	BlobCID     string   `json:"blobCid"`
	Size        int64    `json:"size"`
	MimeType    string   `json:"mimeType"`
	Author      Author   `json:"author"`
	CreatedAt   string   `json:"createdAt"`
	DownloadURL string   `json:"downloadUrl,omitempty"`
}

// ArtifactListResult lists release artifacts on a repository or tag.
type ArtifactListResult struct {
	Items    []Artifact      `json:"items"`
	Total    *int64          `json:"total,omitempty"`
	Warnings []RecordWarning `json:"warnings,omitempty"`
}

// ArtifactUploadItem describes one uploaded release artifact.
type ArtifactUploadItem struct {
	Rkey        string   `json:"rkey"`
	URI         string   `json:"uri"`
	CID         string   `json:"cid,omitempty"`
	Name        string   `json:"name"`
	Tag         string   `json:"tag"`
	Commit      string   `json:"commit"`
	BlobCID     string   `json:"blobCid"`
	Size        int64    `json:"size"`
	MimeType    string   `json:"mimeType"`
	DownloadURL string   `json:"downloadUrl,omitempty"`
	Warnings    []string `json:"warnings,omitempty"`
}

// ArtifactUploadResult describes the release artifacts created by an upload.
type ArtifactUploadResult struct {
	Tag      string               `json:"tag"`
	Commit   string               `json:"commit"`
	Items    []ArtifactUploadItem `json:"items"`
	Warnings []string             `json:"warnings,omitempty"`
}

// ArtifactDeleteResult describes a deleted release artifact.
type ArtifactDeleteResult struct {
	Rkey     string   `json:"rkey"`
	URI      string   `json:"uri"`
	Name     string   `json:"name,omitempty"`
	Tag      string   `json:"tag,omitempty"`
	Warnings []string `json:"warnings,omitempty"`
}

// RepoPermissionsResult reports the active viewer's advisory permissions on a repository.
type RepoPermissionsResult struct {
	RepoDID            string `json:"repoDid"`
	Viewer             string `json:"viewer,omitempty"`
	Role               string `json:"role"`
	CanPush            bool   `json:"canPush"`
	CanContribute      *bool  `json:"canContribute"`
	ContributionPolicy string `json:"contributionPolicy,omitempty"`
}

// Pipeline is one CI pipeline associated with a repository.
type Pipeline struct {
	ID         string             `json:"id"`
	Commit     string             `json:"commit"`
	CreatedAt  string             `json:"createdAt,omitempty"`
	Repo       string             `json:"repo,omitempty"`
	SourceRepo string             `json:"sourceRepo,omitempty"`
	Trigger    map[string]any     `json:"trigger"`
	Workflows  []PipelineWorkflow `json:"workflows"`
}

// PipelineWorkflow is one workflow executed by a pipeline.
type PipelineWorkflow struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Status     string `json:"status"`
	Error      string `json:"error,omitempty"`
	StartedAt  string `json:"startedAt,omitempty"`
	FinishedAt string `json:"finishedAt,omitempty"`
}

// PipelineStatusResult is the status of a repository's latest pipeline on a branch.
type PipelineStatusResult struct {
	Branch      string    `json:"branch,omitempty"`
	Commit      string    `json:"commit"`
	Pipeline    *Pipeline `json:"pipeline"`
	HasFailures bool      `json:"hasFailures"`
	Succeeded   bool      `json:"-"`
}

// PipelineCommitStatus is the latest pipeline state for a single commit.
type PipelineCommitStatus struct {
	Commit   string    `json:"commit"`
	State    string    `json:"state"`
	Pipeline *Pipeline `json:"pipeline"`
}

// PipelineStatusesResult contains the latest pipeline status per commit.
type PipelineStatusesResult struct {
	Items       []PipelineCommitStatus `json:"items"`
	HasFailures bool                   `json:"hasFailures"`
	Succeeded   bool                   `json:"-"`
}

// SpindleInfoResult describes a spindle service and its health probe.
type SpindleInfoResult struct {
	Host            string   `json:"host"`
	DID             string   `json:"did,omitempty"`
	Version         string   `json:"version,omitempty"`
	Capabilities    []string `json:"capabilities"`
	ContactEmail    string   `json:"contactEmail,omitempty"`
	PrivacyPolicy   string   `json:"privacyPolicy,omitempty"`
	TermsOfService  string   `json:"termsOfService,omitempty"`
	Healthy         bool     `json:"healthy"`
	HealthStatus    int      `json:"healthStatus,omitempty"`
	HealthLatencyMs int64    `json:"healthLatencyMs,omitempty"`
	HealthError     string   `json:"healthError,omitempty"`
}

// PipelineCancelResult describes a cancelled pipeline or its selected workflows.
type PipelineCancelResult struct {
	Pipeline              string   `json:"pipeline"`
	Workflows             []string `json:"workflows,omitempty"`
	CancellationRequested bool     `json:"cancellationRequested"`
}

// PipelineTriggerInput is one key/value workflow input passed to a manual pipeline trigger.
type PipelineTriggerInput struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

// PipelineTriggerOptions configures optional parameters for manual pipeline triggers.
type PipelineTriggerOptions struct {
	Ref    string
	Inputs []PipelineTriggerInput
}

// PipelineTriggerResult describes the pipelines scheduled by a manual trigger.
type PipelineTriggerResult struct {
	Pipeline  string                 `json:"pipeline"`
	Pipelines []string               `json:"pipelines,omitempty"`
	Message   string                 `json:"message,omitempty"`
	Commit    string                 `json:"commit"`
	Ref       string                 `json:"ref,omitempty"`
	Workflows []string               `json:"workflows,omitempty"`
	Inputs    []PipelineTriggerInput `json:"inputs,omitempty"`
}

type PipelineApproveResult struct {
	Pipeline          string `json:"pipeline"`
	ApprovalRequested bool   `json:"approvalRequested"`
}

type PipelineRetryResult struct {
	Pipeline         string   `json:"pipeline"`
	OriginalPipeline string   `json:"originalPipeline"`
	Workflows        []string `json:"workflows,omitempty"`
}

// SecretItem is metadata for one CI pipeline secret. Secret values are
// write-only and are never returned by the spindle.
type SecretItem struct {
	Key       string `json:"key"`
	CreatedAt string `json:"createdAt"`
	CreatedBy Author `json:"createdBy"`
}

// SecretListResult lists a repository's CI pipeline secret metadata.
type SecretListResult struct {
	Items []SecretItem `json:"items"`
}

// SecretAddResult reports that a CI pipeline secret was added.
type SecretAddResult struct {
	Key   string `json:"key"`
	Added bool   `json:"added"`
}

// SecretDeleteResult reports that a CI pipeline secret was deleted.
type SecretDeleteResult struct {
	Key     string `json:"key"`
	Deleted bool   `json:"deleted"`
}

// SSHKeyItem is one SSH public key in a listing.
type SSHKeyItem struct {
	Name      string `json:"name"`
	Key       string `json:"key"`
	CreatedAt string `json:"createdAt"`
	URI       string `json:"uri"`
}

// StringItem is one tangled string in a listing.
type StringItem struct {
	Rkey        string `json:"rkey"`
	URI         string `json:"uri"`
	Filename    string `json:"filename"`
	Description string `json:"description,omitempty"`
	CreatedAt   string `json:"createdAt"`
}

// StringViewResult is the full view of a single string.
type StringViewResult struct {
	Rkey        string `json:"rkey"`
	URI         string `json:"uri"`
	Filename    string `json:"filename"`
	Author      Author `json:"author"`
	Description string `json:"description,omitempty"`
	Contents    string `json:"contents"`
	CreatedAt   string `json:"createdAt"`
}

// CommentCommit describes the Git commit a pull request comment is pinned to.
type CommentCommit struct {
	Repo   string `json:"repo,omitempty"`
	OID    string `json:"oid"`
	Change string `json:"change,omitempty"`
}

// Comment is a single discussion comment on an issue or pull request.
type Comment struct {
	Rkey      string         `json:"rkey"`
	URI       string         `json:"uri"`
	CID       string         `json:"cid,omitempty"`
	Author    Author         `json:"author"`
	Body      string         `json:"body"`
	ReplyTo   string         `json:"replyTo,omitempty"`
	Commit    *CommentCommit `json:"commit,omitempty"`
	CreatedAt string         `json:"createdAt"`
}

// CommentViewResult is the full view of a single discussion comment on an
// issue or pull request.
type CommentViewResult struct {
	Rkey         string `json:"rkey"`
	URI          string `json:"uri"`
	CID          string `json:"cid,omitempty"`
	SubjectURI   string `json:"subjectUri"`
	SubjectCID   string `json:"subjectCid,omitempty"`
	SubjectRkey  string `json:"subjectRkey,omitempty"`
	SubjectKind  string `json:"subjectKind,omitempty"`
	SubjectTitle string `json:"subjectTitle,omitempty"`
	Author       Author `json:"author"`
	Body         string `json:"body"`
	ReplyTo      string `json:"replyTo,omitempty"`
	Commit       string `json:"commit,omitempty"`
	CreatedAt    string `json:"createdAt"`
}

// PatchRound is one submitted patch revision of a pull request.
type PatchRound struct {
	Rkey         string  `json:"rkey"`
	URI          string  `json:"uri"`
	CID          string  `json:"cid,omitempty"`
	Base         string  `json:"base"`
	Head         string  `json:"head"`
	SourceRepo   string  `json:"sourceRepo,omitempty"`
	SourceBranch string  `json:"sourceBranch,omitempty"`
	Editor       *Author `json:"editor,omitempty"`
	CreatedAt    string  `json:"createdAt"`
}

// ViewResult is a single issue or pull request. Branch and patch round fields
// are only populated for pulls.
type ViewResult struct {
	CID          string       `json:"cid,omitempty"`
	URI          string       `json:"uri,omitempty"`
	Rkey         string       `json:"rkey"`
	Title        string       `json:"title"`
	State        string       `json:"state"`
	Body         string       `json:"body,omitempty"`
	Author       Author       `json:"author"`
	CreatedAt    string       `json:"createdAt"`
	SourceBranch string       `json:"sourceBranch,omitempty"`
	TargetBranch string       `json:"targetBranch,omitempty"`
	Base         string       `json:"base,omitempty"`
	Head         string       `json:"head,omitempty"`
	RoundCID     string       `json:"roundCid,omitempty"`
	RoundCount   int          `json:"roundCount,omitempty"`
	Rounds       []PatchRound `json:"rounds,omitempty"`
	// Labels is always present in JSON; an unlabeled ticket has [].
	Labels []Label `json:"labels"`
	// Assignees is always present in JSON; an unassigned ticket has [].
	Assignees []Author   `json:"assignees"`
	Comments  []Comment  `json:"comments,omitzero"`
	Pipelines []Pipeline `json:"pipelines,omitzero"`
	Warnings  []string   `json:"warnings,omitempty"`
}

// CreatedRecordResult is returned by any operation that creates a record.
type CreatedRecordResult struct {
	CID      string   `json:"cid,omitempty"`
	Warnings []string `json:"warnings,omitempty"`
	Rkey     string   `json:"rkey"`
	URI      string   `json:"uri"`
}

// DeletedRecordResult is returned by any operation that deletes a record.
type DeletedRecordResult struct {
	Rkey string `json:"rkey"`
}

// CommentDeleteResult is returned by deleting an individual issue or PR comment.
type CommentDeleteResult struct {
	Rkey     string   `json:"rkey"`
	URI      string   `json:"uri"`
	Warnings []string `json:"warnings,omitempty"`
}

// TicketDeleteResult is returned by deleting an issue or pull request.
type TicketDeleteResult struct {
	Rkey     string   `json:"rkey"`
	URI      string   `json:"uri"`
	Warnings []string `json:"warnings,omitempty"`
}

// ReactionCreateResult is returned when a reaction is created on a ticket or comment.
type ReactionCreateResult struct {
	Rkey     string   `json:"rkey"`
	URI      string   `json:"uri"`
	CID      string   `json:"cid,omitempty"`
	Subject  string   `json:"subject"`
	Reaction string   `json:"reaction"`
	Warnings []string `json:"warnings,omitempty"`
}

// ReactionDeleteResult is returned when a reaction is deleted.
type ReactionDeleteResult struct {
	Rkey     string   `json:"rkey"`
	URI      string   `json:"uri"`
	Warnings []string `json:"warnings,omitempty"`
}

type UpdatedRecordResult struct {
	CID      string   `json:"cid,omitempty"`
	URI      string   `json:"uri,omitempty"`
	Warnings []string `json:"warnings,omitempty"`
	Rkey     string   `json:"rkey"`
}

// PRUpdateResult is returned by submitting a new patch round for a pull request.
type PRUpdateResult struct {
	CID      string   `json:"cid,omitempty"`
	URI      string   `json:"uri,omitempty"`
	Version  int      `json:"version"`
	Warnings []string `json:"warnings,omitempty"`
	Rkey     string   `json:"rkey"`
}

// StateResult is returned by issue/PR state changes.
type StateResult struct {
	CID      string   `json:"cid,omitempty"`
	URI      string   `json:"uri,omitempty"`
	Warnings []string `json:"warnings,omitempty"`
	Rkey     string   `json:"rkey"`
	State    string   `json:"state"`
}

// AssignResult is returned by issue/PR assignee changes.
type AssignResult struct {
	CID       string   `json:"cid,omitempty"`
	URI       string   `json:"uri,omitempty"`
	Warnings  []string `json:"warnings,omitempty"`
	Rkey      string   `json:"rkey"`
	Assignees []Author `json:"assignees"`
}

// MergePullResult reports the two durable effects of merging a pull request.
// A merge cannot be undone when recording its ATProto status fails, so that
// failure is returned as a warning.
type MergePullResult struct {
	Rkey           string   `json:"rkey"`
	Style          string   `json:"style,omitempty"`
	Merged         bool     `json:"merged"`
	StatusRecorded bool     `json:"statusRecorded"`
	Warnings       []string `json:"warnings,omitempty"`
}

type AccessTokenResult struct {
	Token string `json:"token"`
}

// RepoCreateResult is returned by repository creation.
type RepoCreateResult struct {
	RepoDID       string   `json:"repoDid"`
	Declared      bool     `json:"declared"`
	Private       bool     `json:"private,omitempty"`
	Handle        string   `json:"handle"`
	Name          string   `json:"name"`
	URI           string   `json:"uri"`
	Knot          string   `json:"knot"`
	Cloned        bool     `json:"cloned"`
	Pushed        bool     `json:"pushed"`
	DefaultBranch string   `json:"defaultBranch,omitempty"`
	Warnings      []string `json:"warnings,omitempty"`
}

// RepoCloneResult is returned by repository cloning.
type RepoCloneResult struct {
	Handle      string   `json:"handle"`
	Repo        string   `json:"repo"`
	RepoDID     string   `json:"repoDid,omitempty"`
	Destination string   `json:"destination"`
	Warnings    []string `json:"warnings,omitempty"`
}

// RepoEditResult is returned by repository edits.
type RepoEditResult struct {
	Warnings    []string `json:"warnings,omitempty"`
	URI         string   `json:"uri"`
	Description string   `json:"description"`
}

// RepoDeleteResult is returned by repository deletion.
type RepoDeleteResult struct {
	URI string `json:"uri"`
}

// RepoDefaultBranchResult is returned by setting a repo's default branch.
type RepoDefaultBranchResult struct {
	Warnings []string `json:"warnings,omitempty"`
	URI      string   `json:"uri"`
	Branch   string   `json:"branch"`
}

// RepoDefaultRemoteCandidate describes a Git remote candidate in the current
// checkout that can be persisted as the preferred remote for repository detection.
type RepoDefaultRemoteCandidate struct {
	Remote    string `json:"remote"`
	Target    string `json:"target"`
	Host      string `json:"host"`
	URL       string `json:"url"`
	Preferred bool   `json:"preferred"`
}

// RepoDefaultRemoteResult reports the checkout's preferred Git remote after
// inspecting, setting, or unsetting it.
type RepoDefaultRemoteResult struct {
	Action     string                       `json:"action"`
	Remote     string                       `json:"remote,omitempty"`
	Target     string                       `json:"target,omitempty"`
	Host       string                       `json:"host,omitempty"`
	URL        string                       `json:"url,omitempty"`
	Cleared    []string                     `json:"cleared,omitempty"`
	Candidates []RepoDefaultRemoteCandidate `json:"candidates,omitzero"`
	Warnings   []string                     `json:"warnings,omitempty"`
}

// RepoForkResult is returned by repository forking. A failed fork can still
// return a result when the Knot repository exists; Declared reports whether
// the owner declaration was written.
type RepoForkResult struct {
	RepoDID      string   `json:"repoDid"`
	Declared     bool     `json:"declared"`
	Private      bool     `json:"private,omitempty"`
	ImportStatus string   `json:"importStatus,omitempty"`
	ImportReason string   `json:"importReason,omitempty"`
	Warnings     []string `json:"warnings,omitempty"`
	Handle       string   `json:"handle"`
	Name         string   `json:"name"`
	URI          string   `json:"uri"`
	Knot         string   `json:"knot"`
}

// Patch submission outcomes for a pull request ticket.
const (
	PatchSubmitted = "submitted"
	// PatchRejected means the Knot refused the patch and the ticket remains.
	PatchRejected = "rejected"
	// PatchUnknown means the submission may or may not have been saved.
	PatchUnknown = "unknown"
)

// PRCreateResult is returned by pull request creation. A failed creation can
// still return a result when the ticket exists; PatchStatus then reports
// whether its patch was saved.
type PRCreateResult struct {
	PatchStatus string   `json:"patchStatus"`
	CID         string   `json:"cid,omitempty"`
	Warnings    []string `json:"warnings,omitempty"`
	URI         string   `json:"uri"`
	Title       string   `json:"title"`
	Base        string   `json:"base"`
	Head        string   `json:"head"`
}

// PRCheckoutResult is returned by pull request checkout.
type PRCheckoutResult struct {
	Rkey   string `json:"rkey"`
	Branch string `json:"branch"`
}

// PullDiffResult contains the latest pull request patch as text.
type PullDiffResult struct {
	Patch string `json:"patch"`
}

// SSHKeyAddResult is returned by SSH key addition.
type SSHKeyAddResult struct {
	Name string `json:"name"`
	URI  string `json:"uri"`
}

// AuthStatusResult is returned by an auth status probe.
type AuthStatusResult struct {
	Authenticated    bool   `json:"authenticated"`
	Status           string `json:"status,omitempty"`
	DID              string `json:"did,omitempty"`
	Handle           string `json:"handle,omitempty"`
	Pinned           bool   `json:"pinned,omitempty"`
	ControllerDID    string `json:"controllerDid,omitempty"`
	ControllerHandle string `json:"controllerHandle,omitempty"`
}

// AuthDelegationResult is returned when entering or leaving organization delegation.
type AuthDelegationResult struct {
	Active           bool   `json:"active"`
	DID              string `json:"did"`
	Handle           string `json:"handle"`
	Method           string `json:"method"`
	ControllerDID    string `json:"controllerDid,omitempty"`
	ControllerHandle string `json:"controllerHandle,omitempty"`
	ExitedOrgDID     string `json:"exitedOrgDid,omitempty"`
}

// AuthLogoutResult is returned by logout. WasLoggedIn reports whether a
// session existed and was cleared; it is false when there was nothing to
// log out (not a failure — the command still exits 0).
type AuthLogoutResult struct {
	WasLoggedIn bool `json:"wasLoggedIn"`
}

// AuthAccountResult is one account in an account listing or switch.
type AuthAccountResult struct {
	Active   bool     `json:"active"`
	Pinned   bool     `json:"pinned,omitempty"`
	DID      string   `json:"did"`
	Handle   string   `json:"handle"`
	Method   string   `json:"method"`
	Warnings []string `json:"warnings,omitempty"`
}

// AuthSetupGitResult is returned by `tg auth setup-git`.
type AuthSetupGitResult struct {
	Repo               string   `json:"repo"`
	Knot               string   `json:"knot"`
	CredentialConfig   string   `json:"credentialConfig"`
	UseHTTPPathConfig  string   `json:"useHttpPathConfig,omitempty"`
	CredentialConfigs  []string `json:"credentialConfigs,omitempty"`
	UseHTTPPathConfigs []string `json:"useHttpPathConfigs,omitempty"`
	Helper             string   `json:"helper"`
	PinnedDID          string   `json:"pinnedDid,omitempty"`
	PinnedHandle       string   `json:"pinnedHandle,omitempty"`
	Warnings           []string `json:"warnings,omitempty"`
}

// AuthDirResult describes the directory where tg stores file-backed credentials.
type AuthDirResult struct {
	Path            string `json:"path"`
	Exists          bool   `json:"exists"`
	CredentialsFile string `json:"credentialsFile"`
	DefaultStorage  string `json:"defaultStorage"`
}

// Config origin source constants.
const (
	ConfigSourceDefault = "default"
	ConfigSourceConfig  = "config"
	ConfigSourceGit     = "git"
	ConfigSourceEnv     = "env"
	ConfigSourceFlag    = "flag"
)

// ConfigSetting describes one resolved configuration setting and its origin.
type ConfigSetting struct {
	Key       string `json:"key"`
	Value     string `json:"value"`
	Default   string `json:"default"`
	IsDefault bool   `json:"isDefault"`
	Source    string `json:"source"`
	Origin    string `json:"origin,omitempty"`
}

// ConfigListResult is returned by config list.
type ConfigListResult struct {
	ConfigPath string          `json:"configPath,omitempty"`
	Items      []ConfigSetting `json:"items"`
}

// ConfigPathResult is returned by config path.
type ConfigPathResult struct {
	Path   string `json:"path"`
	Exists bool   `json:"exists"`
	Source string `json:"source"`
	Origin string `json:"origin,omitempty"`
}

// ThemeInfo describes one available terminal color theme.
type ThemeInfo struct {
	Slug    string   `json:"slug"`
	Name    string   `json:"name"`
	Variant string   `json:"variant"`
	Source  string   `json:"source"`
	Author  string   `json:"author,omitempty"`
	Path    string   `json:"path,omitempty"`
	Palette []string `json:"palette,omitempty"`
}

// ThemeListResult is returned by `tg config themes`.
type ThemeListResult struct {
	ActiveTheme string      `json:"activeTheme"`
	ThemesDir   string      `json:"themesDir,omitempty"`
	Items       []ThemeInfo `json:"items"`
}

// GitCredentialResult contains credentials for a Git HTTPS request.
// MatchesRequestedHost is false when the request is not for the current
// repository's recorded Knot.
type GitCredentialResult struct {
	Token                string
	Handle               string
	MatchesRequestedHost bool
}

// PipelineLogControl marks the start or end of a workflow step.
type PipelineLogControl struct {
	Outcome  string  `json:"outcome,omitempty"`
	Kind     string  `json:"kind"`
	Step     int64   `json:"step"`
	Time     string  `json:"time"`
	Status   string  `json:"status,omitempty"`
	Content  string  `json:"content"`
	Workflow string  `json:"workflow"`
	Command  *string `json:"command,omitempty"`
}

// PipelineLogData is one line of workflow output.
type PipelineLogData struct {
	Step     int64  `json:"step"`
	Time     string `json:"time"`
	Stream   string `json:"stream"`
	Content  string `json:"content"`
	Workflow string `json:"workflow"`
}

// PipelineLogEvent is one event from a log subscription.
type PipelineLogEvent struct {
	Type    string              `json:"type"`
	Control *PipelineLogControl `json:"control,omitempty"`
	Data    *PipelineLogData    `json:"data,omitempty"`
}

func (r *CreatedRecordResult) MutationWarnings() []string { return r.Warnings }

func (r *TicketDeleteResult) MutationWarnings() []string { return r.Warnings }

func (r *CommentDeleteResult) MutationWarnings() []string { return r.Warnings }

func (r *ReactionCreateResult) MutationWarnings() []string { return r.Warnings }

func (r *ReactionDeleteResult) MutationWarnings() []string { return r.Warnings }

func (r *UpdatedRecordResult) MutationWarnings() []string { return r.Warnings }

func (r *PRUpdateResult) MutationWarnings() []string { return r.Warnings }

func (r *StateResult) MutationWarnings() []string { return r.Warnings }

func (r *AssignResult) MutationWarnings() []string { return r.Warnings }

func (r *MergePullResult) MutationWarnings() []string { return r.Warnings }

func (r *RepoCreateResult) MutationWarnings() []string { return r.Warnings }

func (r *RepoCloneResult) MutationWarnings() []string { return r.Warnings }

func (r *RepoEditResult) MutationWarnings() []string { return r.Warnings }

func (r *RepoDefaultBranchResult) MutationWarnings() []string { return r.Warnings }

func (r *RepoDefaultRemoteResult) MutationWarnings() []string { return r.Warnings }

func (r *RepoForkResult) MutationWarnings() []string { return r.Warnings }

func (r *PRCreateResult) MutationWarnings() []string { return r.Warnings }

func (r *AuthAccountResult) MutationWarnings() []string { return r.Warnings }

func (r *AuthSetupGitResult) MutationWarnings() []string { return r.Warnings }

func (r *LabelMutationResult) MutationWarnings() []string { return r.Warnings }

// MutationWarnings lets the CLI print read degradations, such as label
// definitions that could not be resolved, with the same warning path.
func (r *ViewResult) MutationWarnings() []string { return r.Warnings }

func (r *RepoItem) MutationWarnings() []string { return r.Warnings }

func (r *ArtifactUploadResult) MutationWarnings() []string { return r.Warnings }

func (r *ArtifactDeleteResult) MutationWarnings() []string { return r.Warnings }

// PullWatchEvent is one journal entry. Order is observation order across sources,
// not a claim of a globally ordered upstream history.
type PullWatchEvent struct {
	Version    int             `json:"version"`
	ID         string          `json:"id"`
	Type       string          `json:"type"`
	PR         string          `json:"pr"`
	Source     string          `json:"source"`
	ObservedAt string          `json:"observedAt"`
	OccurredAt string          `json:"occurredAt,omitempty"`
	Actor      string          `json:"actor,omitempty"`
	Data       json.RawMessage `json:"data"`
	// Cursor resumes after this event, on the same machine and state directory.
	Cursor string `json:"cursor"`
}

type PullWatchError struct {
	Source  string `json:"source"`
	Code    string `json:"code"`
	Message string `json:"message"`
	EventID string `json:"eventId,omitempty"`
}

type PullWatchResult struct {
	Events     []PullWatchEvent  `json:"events"`
	Cursor     string            `json:"cursor"`
	StopReason string            `json:"stopReason"`
	Errors     []PullWatchError  `json:"errors"`
	Coverage   map[string]string `json:"coverage"`
}

type PullWatchInput struct {
	Target    Target
	Rkey      string
	Cursor    string
	Timeout   time.Duration
	Interval  time.Duration
	MaxEvents int
	MaxBytes  int
}

// ActorProfileResult is returned by ActorProfile.
type ActorProfileResult struct {
	Labels             []string `json:"labels,omitempty"`
	DID                string   `json:"did"`
	Handle             string   `json:"handle,omitempty"`
	HasProfile         bool     `json:"hasProfile"`
	URI                string   `json:"uri,omitempty"`
	CID                string   `json:"cid,omitempty"`
	Description        string   `json:"description,omitempty"`
	Location           string   `json:"location,omitempty"`
	Pronouns           string   `json:"pronouns,omitempty"`
	Links              []string `json:"links,omitempty"`
	PinnedRepositories []string `json:"pinnedRepositories,omitempty"`
	PreferredHandle    string   `json:"preferredHandle,omitempty"`
	Stats              []string `json:"stats,omitempty"`
	IsOrganization     bool     `json:"isOrganization,omitempty"`
}

// ActorActivityRepoRef identifies a repository referenced by profile activity.
type ActorActivityRepoRef struct {
	DID         string `json:"did,omitempty"`
	Name        string `json:"name"`
	OwnerDID    string `json:"ownerDid"`
	OwnerHandle string `json:"ownerHandle"`
	URI         string `json:"uri"`
}

// ActorActivityCommit is a recent commit in a profile activity month.
type ActorActivityCommit struct {
	SHA     string `json:"sha"`
	Subject string `json:"subject"`
}

// ActorActivityCommitRepo groups commits for one repository in a month.
type ActorActivityCommitRepo struct {
	Commits int                   `json:"commits"`
	Recent  []ActorActivityCommit `json:"recent"`
	Repo    ActorActivityRepoRef  `json:"repo"`
}

// ActorActivityTicket is an issue or pull request entry in a profile activity month.
type ActorActivityTicket struct {
	CommentCount int                  `json:"commentCount"`
	CreatedAt    string               `json:"createdAt"`
	Repo         ActorActivityRepoRef `json:"repo"`
	State        string               `json:"state"`
	Title        string               `json:"title"`
	URI          string               `json:"uri"`
}

// ActorActivityRepo is a created or forked repository in a profile activity month.
type ActorActivityRepo struct {
	Description string               `json:"description,omitempty"`
	Kind        string               `json:"kind"`
	Repo        ActorActivityRepoRef `json:"repo"`
}

// ActorActivityMonth summarizes one UTC calendar month of actor activity.
type ActorActivityMonth struct {
	Start           string                    `json:"start"`
	Commits         int                       `json:"commits"`
	CommitRepoCount int                       `json:"commitRepoCount"`
	CommitRepos     []ActorActivityCommitRepo `json:"commitRepos"`
	Issues          []ActorActivityTicket     `json:"issues"`
	Pulls           []ActorActivityTicket     `json:"pulls"`
	Repos           []ActorActivityRepo       `json:"repos"`
}

// ActorActivityResult is returned by ActorActivity.
type ActorActivityResult struct {
	DID       string               `json:"did"`
	Handle    string               `json:"handle,omitempty"`
	Months    []ActorActivityMonth `json:"months"`
	Truncated bool                 `json:"truncated"`
}

// ActorSearchMatch is one handle match from SearchActors.
type ActorSearchMatch struct {
	DID    string `json:"did"`
	Handle string `json:"handle"`
	URI    string `json:"uri,omitempty"`
}

// ActorSearchResult is returned by SearchActors.
type ActorSearchResult struct {
	Actors []ActorSearchMatch `json:"actors"`
}

// LatestCommitResult is returned by LatestCommit.
type LatestCommitResult struct {
	DID      string `json:"did"`
	HostKind string `json:"hostKind"`
	Host     string `json:"host"`
	CID      string `json:"cid"`
	Rev      string `json:"rev"`
	Time     string `json:"time"`
}

// KnotInfoResult is returned by KnotInfo.
type KnotInfoResult struct {
	Host            string   `json:"host"`
	DID             string   `json:"did,omitempty"`
	Version         string   `json:"version,omitempty"`
	Capabilities    []string `json:"capabilities"`
	Legacy          bool     `json:"legacy,omitempty"`
	ContactEmail    string   `json:"contactEmail,omitempty"`
	PrivacyPolicy   string   `json:"privacyPolicy,omitempty"`
	TermsOfService  string   `json:"termsOfService,omitempty"`
	Healthy         bool     `json:"healthy"`
	HealthStatus    int      `json:"healthStatus,omitempty"`
	HealthLatencyMs int64    `json:"healthLatencyMs,omitempty"`
	HealthError     string   `json:"healthError,omitempty"`
}

// KnotMember is one member entry on a Knot.
type KnotMember struct {
	DID       string `json:"did"`
	Handle    string `json:"handle,omitempty"`
	CreatedAt string `json:"createdAt,omitempty"`
}

// KnotMemberListResult is returned by KnotMembers.
type KnotMemberListResult struct {
	Host    string       `json:"host"`
	KnotDID string       `json:"knotDid"`
	Items   []KnotMember `json:"items"`
	Cursor  string       `json:"cursor,omitempty"`
}

// IdentityService describes one service endpoint in a DID document.
type IdentityService struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Endpoint string `json:"endpoint"`
}

// IdentityResult is returned by InspectIdentity.
type IdentityResult struct {
	DID      string            `json:"did"`
	Kind     string            `json:"kind"`
	Handle   string            `json:"handle,omitempty"`
	PDS      string            `json:"pds,omitempty"`
	Knot     string            `json:"knot,omitempty"`
	Spindle  string            `json:"spindle,omitempty"`
	Services []IdentityService `json:"services"`
}

// RecordResult is returned by GetRecord and as items of ListRecords.
type RecordResult struct {
	URI      string          `json:"uri"`
	CID      string          `json:"cid,omitempty"`
	HostKind string          `json:"hostKind"`
	Host     string          `json:"host"`
	Value    json.RawMessage `json:"value"`
}

// RecordListResult is returned by ListRecords.
type RecordListResult struct {
	DID        string         `json:"did"`
	Collection string         `json:"collection"`
	HostKind   string         `json:"hostKind"`
	Host       string         `json:"host"`
	Items      []RecordResult `json:"items"`
	Cursor     string         `json:"cursor,omitempty"`
}

// RecordHistoryEntry pairs one Knot record version with optional value and PDS attestation.
type RecordHistoryEntry struct {
	ChangeID       string          `json:"changeId"`
	Editor         string          `json:"editor"`
	CreatedAt      string          `json:"createdAt"`
	CID            string          `json:"cid,omitempty"`
	Deleted        bool            `json:"deleted,omitempty"`
	Value          json.RawMessage `json:"value,omitempty"`
	Attested       bool            `json:"attested"`
	AttestationURI string          `json:"attestationUri,omitempty"`
}

// RecordHistoryUnread reports an editor whose PDS could not be checked for attestations.
type RecordHistoryUnread struct {
	Editor string `json:"editor"`
	Error  string `json:"error"`
}

// RecordHistoryResult is returned by RecordHistory.
type RecordHistoryResult struct {
	URI           string                `json:"uri"`
	Host          string                `json:"host"`
	Versions      []RecordHistoryEntry  `json:"versions"`
	UnreadEditors []RecordHistoryUnread `json:"unreadEditors,omitempty"`
}

// GitSignature is a git commit author or committer identity.
type GitSignature struct {
	Name  string `json:"name"`
	Email string `json:"email"`
	When  string `json:"when"`
}

// GitCommitSummary is the last-commit summary attached to a tree entry.
type GitCommitSummary struct {
	OID       string       `json:"oid"`
	Subject   string       `json:"subject"`
	Committer GitSignature `json:"committer"`
}

// GitTreeEntry is one entry in a remote repository tree listing.
type GitTreeEntry struct {
	Name       string            `json:"name"`
	Path       string            `json:"path"`
	Kind       string            `json:"kind"`
	Size       int64             `json:"size"`
	LastCommit *GitCommitSummary `json:"lastCommit,omitempty"`
}

// GitTreeResult is returned by RepoTree.
type GitTreeResult struct {
	Repo    string         `json:"repo"`
	Source  string         `json:"source"`
	Ref     string         `json:"ref"`
	Path    string         `json:"path"`
	Entries []GitTreeEntry `json:"entries"`
}

// GitBlobResult is returned by RepoBlob.
type GitBlobResult struct {
	Repo     string `json:"repo"`
	Ref      string `json:"ref"`
	Path     string `json:"path"`
	Size     int    `json:"size"`
	Encoding string `json:"encoding"`
	Content  string `json:"content"`
	Raw      []byte `json:"-"`
}

// GitCommit is one commit returned by RepoCommits.
type GitCommit struct {
	OID       string       `json:"oid"`
	Subject   string       `json:"subject"`
	Message   string       `json:"message"`
	Author    GitSignature `json:"author"`
	Committer GitSignature `json:"committer"`
	Parents   []string     `json:"parents,omitempty"`
	ChangeID  string       `json:"changeId,omitempty"`
}

// GitCommitListResult is returned by RepoCommits.
type GitCommitListResult struct {
	Repo    string      `json:"repo"`
	Source  string      `json:"source"`
	Ref     string      `json:"ref"`
	Path    string      `json:"path,omitempty"`
	Commits []GitCommit `json:"commits"`
}

// GitBranch is one branch returned by RepoBranches.
type GitBranch struct {
	Name        string `json:"name"`
	Head        string `json:"head"`
	Default     bool   `json:"default"`
	CommittedAt string `json:"committedAt,omitempty"`
}

// GitBranchListResult is returned by RepoBranches.
type GitBranchListResult struct {
	Repo          string      `json:"repo"`
	Source        string      `json:"source"`
	DefaultBranch string      `json:"defaultBranch,omitempty"`
	Branches      []GitBranch `json:"branches"`
}

// GitArchiveResult summarizes a downloaded repository archive.
type GitArchiveResult struct {
	Repo   string `json:"repo"`
	Source string `json:"source"`
	Ref    string `json:"ref"`
	Format string `json:"format"`
	Prefix string `json:"prefix"`
	Output string `json:"output"`
	Bytes  int64  `json:"bytes"`
}

// StreamEvent is one event emitted by the standalone Jetstream stream command.
type StreamEvent struct {
	Cursor     int64           `json:"cursor"`
	Time       string          `json:"time,omitempty"`
	DID        string          `json:"did"`
	Kind       string          `json:"kind"`
	Operation  string          `json:"operation,omitempty"`
	Collection string          `json:"collection,omitempty"`
	RKey       string          `json:"rkey,omitempty"`
	URI        string          `json:"uri,omitempty"`
	CID        string          `json:"cid,omitempty"`
	Handle     string          `json:"handle,omitempty"`
	Active     *bool           `json:"active,omitempty"`
	Status     string          `json:"status,omitempty"`
	Record     json.RawMessage `json:"record,omitempty"`
}

// SkillShowResult holds the bundled agent skill content for this version of tg.
type SkillShowResult struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	Content string `json:"content"`
}

// SkillPathResult holds the on-disk path of the materialized agent skill.
type SkillPathResult struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	Path    string `json:"path"`
}

// APIResult is returned by CallAPI for a generic appview XRPC request.
type APIResult struct {
	NSID        string          `json:"nsid"`
	Method      string          `json:"method"`
	Status      int             `json:"status"`
	ContentType string          `json:"contentType,omitempty"`
	Data        json.RawMessage `json:"data,omitempty"`
	Encoding    string          `json:"encoding,omitempty"`
	Body        string          `json:"body,omitempty"`
	Raw         []byte          `json:"-"`
}

// TemplateSlotDoc documents one named slot or display key in a [templates.NAME] table.
type TemplateSlotDoc struct {
	Key      string `json:"key"`
	SelfType string `json:"selfType"`
	Doc      string `json:"doc"`
}

// TemplateFieldDoc documents one field on a template object type.
type TemplateFieldDoc struct {
	Name string `json:"name"`
	Type string `json:"type"`
	Doc  string `json:"doc"`
}

// TemplateTypeDoc documents one object type exposed to template expressions.
type TemplateTypeDoc struct {
	Name    string             `json:"name"`
	Doc     string             `json:"doc"`
	Display string             `json:"display,omitempty"`
	Fields  []TemplateFieldDoc `json:"fields"`
}

// TemplateEntryDoc documents one built-in template function or method.
type TemplateEntryDoc struct {
	Signature string `json:"signature"`
	Doc       string `json:"doc"`
}

// TemplateMethodGroupDoc groups built-in template methods by receiver type.
type TemplateMethodGroupDoc struct {
	Type    string             `json:"type"`
	Methods []TemplateEntryDoc `json:"methods"`
}

// TemplateAliasDoc documents one built-in or user-configured template alias.
type TemplateAliasDoc struct {
	Declaration string `json:"declaration"`
	Definition  string `json:"definition"`
	Doc         string `json:"doc,omitempty"`
	Source      string `json:"source"`
}

// NamedTemplateDoc summarizes one built-in or user-configured named template.
type NamedTemplateDoc struct {
	Name   string   `json:"name"`
	Source string   `json:"source"`
	Color  *bool    `json:"color,omitempty"`
	Slots  []string `json:"slots,omitempty"`
}

// TemplateDocsResult is returned by `tg config templates`.
type TemplateDocsResult struct {
	ActiveTemplate string                   `json:"activeTemplate"`
	NamedTemplates []NamedTemplateDoc       `json:"namedTemplates"`
	Slots          []TemplateSlotDoc        `json:"slots"`
	Displays       []TemplateSlotDoc        `json:"displays"`
	Aliases        []TemplateAliasDoc       `json:"aliases"`
	Types          []TemplateTypeDoc        `json:"types"`
	Functions      []TemplateEntryDoc       `json:"functions"`
	Methods        []TemplateMethodGroupDoc `json:"methods"`
	Operators      string                   `json:"operators"`
}
