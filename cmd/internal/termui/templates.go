package termui

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/cmd/internal/backend"
	"github.com/alyraffauf/tg/internal/base16"
	"github.com/alyraffauf/tg/internal/template"
)

type slotKey string

const (
	slotTicketList             slotKey = "ticket_list"
	slotTicketListHeader       slotKey = "ticket_list_header"
	SlotTicketView             slotKey = "ticket_view"
	slotRepoList               slotKey = "repo_list"
	slotRepoListHeader         slotKey = "repo_list_header"
	SlotRepoView               slotKey = "repo_view"
	slotCollaboratorList       slotKey = "collaborator_list"
	slotCollaboratorListHeader slotKey = "collaborator_list_header"
	slotPipelineList           slotKey = "pipeline_list"
	slotPipelineListHeader     slotKey = "pipeline_list_header"
	slotPipelineView           slotKey = "pipeline_view"
	slotStringList             slotKey = "string_list"
	slotStringListHeader       slotKey = "string_list_header"
	slotStringView             slotKey = "string_view"
	slotSSHKeyList             slotKey = "ssh_key_list"
	slotSSHKeyListHeader       slotKey = "ssh_key_list_header"
	SlotAuthStatus             slotKey = "auth_status"
	slotAuthStatusHeader       slotKey = "auth_status_header"
	SlotCreated                slotKey = "created"
	SlotChanged                slotKey = "changed"
	SlotDeleted                slotKey = "deleted"
)

type templateSlotMeta struct {
	Key      string
	SelfType string
	Doc      string
	IsHeader bool
}

var templateSlotCatalog = []templateSlotMeta{
	{Key: string(slotTicketList), SelfType: "Ticket", Doc: "one row of `issue list` and `pr list`"},
	{Key: string(slotTicketListHeader), SelfType: "Listing", Doc: "printed once above `issue list` and `pr list`", IsHeader: true},
	{Key: string(SlotTicketView), SelfType: "Ticket", Doc: "`issue view` and `pr view`"},
	{Key: string(slotRepoList), SelfType: "Repo", Doc: "one row of `repo list` and `repo search`"},
	{Key: string(slotRepoListHeader), SelfType: "Listing", Doc: "printed once above `repo list` and `repo search`", IsHeader: true},
	{Key: string(SlotRepoView), SelfType: "Repo", Doc: "`repo view`"},
	{Key: string(slotCollaboratorList), SelfType: "Collaborator", Doc: "one row of `repo collaborators`"},
	{Key: string(slotCollaboratorListHeader), SelfType: "Listing", Doc: "printed once above `repo collaborators`", IsHeader: true},
	{Key: string(slotPipelineList), SelfType: "Pipeline", Doc: "one row of `pipeline list` and `pr checks`"},
	{Key: string(slotPipelineListHeader), SelfType: "Listing", Doc: "printed once above `pipeline list` and `pr checks`", IsHeader: true},
	{Key: string(slotPipelineView), SelfType: "Pipeline", Doc: "`pipeline view` and `pipeline status`"},
	{Key: string(slotStringList), SelfType: "StringItem", Doc: "one row of `string list`"},
	{Key: string(slotStringListHeader), SelfType: "Listing", Doc: "printed once above `string list`", IsHeader: true},
	{Key: string(slotStringView), SelfType: "StringItem", Doc: "`string view`"},
	{Key: string(slotSSHKeyList), SelfType: "SSHKey", Doc: "one row of `ssh-key list`"},
	{Key: string(slotSSHKeyListHeader), SelfType: "Listing", Doc: "printed once above `ssh-key list`", IsHeader: true},
	{Key: string(SlotAuthStatus), SelfType: "Login", Doc: "`auth status` and one row of `auth list`"},
	{Key: string(slotAuthStatusHeader), SelfType: "Listing", Doc: "printed once above `auth list`", IsHeader: true},
	{Key: string(SlotCreated), SelfType: "Write", Doc: "output of create commands"},
	{Key: string(SlotChanged), SelfType: "Write", Doc: "output of edit, state, and merge commands"},
	{Key: string(SlotDeleted), SelfType: "Write", Doc: "output of delete commands"},
}

var templateDisplayCatalog = []templateSlotMeta{
	{Key: "id", SelfType: "Id", Doc: "how record keys are shown"},
	{Key: "state", SelfType: "State", Doc: "how ticket states are shown"},
	{Key: "account", SelfType: "Account", Doc: "how handles and DIDs are shown"},
	{Key: "label", SelfType: "Label", Doc: "how repository and ticket labels are shown"},
	{Key: "timestamp", SelfType: "Timestamp", Doc: "how timestamps are shown"},
	{Key: "comment", SelfType: "Comment", Doc: "how comments are shown inside ticket views"},
	{Key: "status", SelfType: "Status", Doc: "how CI pipeline and workflow statuses are shown"},
	{Key: "markdown", SelfType: "Markdown", Doc: "how Markdown bodies are shown"},
	{Key: "markdown_inline", SelfType: "InlineMarkdown", Doc: "how single-line Markdown titles are shown"},
}

var templateDisplayKeys = []string{
	"id",
	"state",
	"account",
	"label",
	"timestamp",
	"comment",
	"status",
	"markdown",
	"markdown_inline",
}

func validTemplateKeys() []string {
	keys := make([]string, 0, len(templateSlotCatalog)+len(templateDisplayCatalog))
	for _, s := range templateSlotCatalog {
		keys = append(keys, s.Key)
	}
	for _, d := range templateDisplayCatalog {
		keys = append(keys, d.Key)
	}
	slices.Sort(keys)
	return keys
}

func isValidTemplateKey(key string) bool {
	return slices.Contains(validTemplateKeys(), key)
}

func builtinDefaultTemplates() map[string]string {
	return map[string]string{
		"id":              `self`,
		"markdown":        `markdown(self)`,
		"markdown_inline": `markdown_inline(self)`,
		"state":           `name`,
		"account":         `name`,
		"label":           `background(self.color(), chip(name))`,
		"timestamp":       `self.ago()`,
		"status":          `symbol ++ " " ++ name`,
		"comment": `indent(if(reply_to, "    ", ""),
  heading(author) ++ " " ++ dim("·") ++ " " ++ created
  ++ " " ++ dim(id) ++ "\n"
  ++ coalesce(body, dim("no text")) ++ "\n"
)`,
		string(slotTicketList): `row(id, state, title, truncate_end(12, author, "…"), labels.join(" "))`,
		string(SlotTicketView): `heading(title) ++ " " ++ id ++ "\n\n"
++ field("state", state)
++ field("author", author)
++ field("opened", created)
++ if(target_branch, field("target", target_branch))
++ if(source_branch, field("source", source_branch))
++ if(labels, field("labels", labels.join(" ")))
++ "\n" ++ coalesce(body, dim("no description provided")) ++ "\n"
++ if(show_comments, comments.map(|c| "\n" ++ c).join(""))
++ if(url, "\n" ++ dim("view this " ++ kind ++ " on tangled: " ++ url) ++ "\n")`,
		string(slotRepoList): `row(if(owner, owner ++ "/" ++ name, name), dim(knot), truncate_end(48, description, "…"), created)`,
		string(SlotRepoView): `heading(if(owner, owner ++ "/" ++ name, name)) ++ "\n"
++ if(description, description ++ "\n")
++ "\n"
++ if(did, field("did", did))
++ field("knot", coalesce(knot, "none"))
++ if(spindle, field("spindle", spindle))
++ if(website, field("website", website))
++ if(topics, field("topics", topics.join(", ")))
++ if(source, field("source", source))
++ if(contribution_policy, field("policy", contribution_policy))
++ if(url, field("url", url))`,
		string(slotCollaboratorList): `row(user, dim(user.did()), since)`,
		string(slotPipelineList): `row(
  id,
  passed ++ "/" ++ total,
  label("status " ++ status.name(), status.symbol()),
  label("status " ++ status.name(), status.name()),
  trigger,
  dim(ref),
  if(source, dim("← " ++ source)),
  commit.shortest(8),
  created,
)`,
		string(slotPipelineView): `heading("pipeline " ++ id) ++ " " ++ status ++ "\n\n"
++ field("trigger", trigger)
++ if(ref, field("ref", ref))
++ if(source, field("source", source))
++ field("commit", commit.shortest(64))
++ field("created", created)
++ "\n"
++ workflows.map(|w| row(w.status(), w.name(), dim(w.duration()), w.error())).join("")
++ if(url, "\n" ++ dim("view this pipeline on tangled: " ++ url) ++ "\n")`,
		string(slotStringList): `row(id, filename, truncate_end(48, description, "…"), created)`,
		string(slotStringView): `heading(filename) ++ " " ++ id ++ "\n\n"
++ if(author, field("author", author))
++ if(description, field("description", description))
++ field("created", created)
++ "\n" ++ contents`,
		string(slotSSHKeyList): `row(name, dim(created), truncate_end(48, key, "…"))`,
		string(SlotAuthStatus): `row(if(current, "*", " "), user, dim(user.did()), label(if(valid, "status success", "status failed"), coalesce(status, method)))`,
		string(SlotCreated):    `"Created " ++ coalesce(if(url, link(url)), separate(" ", kind, coalesce(id, name)))`,
		string(SlotChanged):    `action.capitalize() ++ " " ++ separate(" ", kind, coalesce(id, name)) ++ if(branch, " into " ++ branch)`,
		string(SlotDeleted):    `"Deleted " ++ coalesce(id, name, uri)`,
	}
}

func tgTemplateSchema() *template.Schema {
	acct := template.ObjectTypeRef("Account")
	return template.NewSchema().
		With(template.NewObjectType("Ticket", "an issue or a pull request").
			Field("id", template.ObjectTypeRef("Id"), "the ticket's record key").
			Field("title", template.ObjectTypeRef("InlineMarkdown"), "the title").
			Field("body", template.ObjectTypeRef("Markdown"), "the description (populated in views)").
			Field("state", template.ObjectTypeRef("State"), "open, closed, completed, or merged").
			Field("author", acct, "the author").
			Field("labels", template.ListType(template.ObjectTypeRef("Label")), "applied labels").
			Field("created", template.TimestampType(), "when it was opened").
			Field("updated", template.TimestampType(), "when it was last updated (listings; equals created in views)").
			Field("comments", template.ListType(template.ObjectTypeRef("Comment")), "comments on the ticket (fetched when used in views)").
			Field("comment_count", template.IntegerType(), "number of comments").
			Field("url", template.StringType(), "web link on Tangled, when the repository handle/name is known").
			Field("kind", template.StringType(), "`issue` or `pull request`").
			Field("is_pull", template.BooleanType(), "true for pull requests").
			Field("target_branch", template.StringType(), "target branch of a pull request").
			Field("source_branch", template.StringType(), "source branch of a pull request").
			Field("base", template.CommitIDType(), "base commit of a pull request (populated in views)").
			Field("head", template.CommitIDType(), "head commit of a pull request").
			Field("round_count", template.IntegerType(), "number of patch rounds on a pull request").
			Field("pipelines", template.ListType(template.ObjectTypeRef("Pipeline")), "CI pipelines for a pull request (fetched when used in `pr view`)").
			Field("repo", template.StringType(), "OWNER/NAME of the repository").
			Field("at_uri", template.StringType(), "the AT URI of the record")).
		With(template.NewDisplayType("Markdown", "Markdown text shown through the `markdown` template", "markdown")).
		With(template.NewDisplayType("InlineMarkdown", "one line of Markdown shown through the `markdown_inline` template", "markdown_inline")).
		With(template.NewDisplayType("Id", "a record key such as 42 or 3mzakfuhe2222", "id").
			Field("key", template.StringType(), "the record key without decoration")).
		With(template.NewDisplayType("State", "a ticket state", "state").
			WithLabelWithText().
			Field("name", template.StringType(), "open, closed, completed, or merged").
			Field("is_open", template.BooleanType(), "true if the ticket is open").
			Field("is_closed", template.BooleanType(), "true if the ticket is closed, completed, or merged")).
		With(template.NewDisplayType("Account", "an ATProto account", "account").
			Field("name", template.StringType(), "the handle, or the DID if the handle is unknown").
			Field("handle", template.StringType(), "the handle").
			Field("did", template.StringType(), "the DID")).
		With(template.NewDisplayType("Label", "a label on a repository or ticket", "label").
			Field("name", template.StringType(), "display name").
			Field("key", template.StringType(), "label key").
			Field("color", template.StringType(), "hex color such as #8b5cf6")).
		With(template.NewDisplayType("Comment", "a comment on an issue or pull request", "comment").
			Field("id", template.StringType(), "record key").
			Field("at_uri", template.StringType(), "the AT URI of the record").
			Field("author", acct, "the author").
			Field("body", template.ObjectTypeRef("Markdown"), "comment body").
			Field("created", template.TimestampType(), "when it was written").
			Field("reply_to", template.StringType(), "record key of the parent comment, or empty")).
		With(template.NewObjectType("Repo", "a Tangled repository").
			Field("name", template.StringType(), "repository name").
			Field("owner", acct, "owner account").
			Field("did", template.StringType(), "repository DID").
			Field("knot", template.StringType(), "host knot").
			Field("description", template.StringType(), "repository description").
			Field("website", template.StringType(), "repository website").
			Field("spindle", template.StringType(), "CI spindle host or DID").
			Field("topics", template.ListType(template.StringType()), "repository topics").
			Field("source", template.StringType(), "fork or import source").
			Field("contribution_policy", template.StringType(), "contribution policy").
			Field("private", template.BooleanType(), "true if the repository is private").
			Field("stars", template.IntegerType(), "star count (when returned by search)").
			Field("created", template.TimestampType(), "creation timestamp").
			Field("labels", template.ListType(template.ObjectTypeRef("Label")), "repository label definitions").
			Field("readme", template.ObjectTypeRef("Markdown"), "repository README (fetched when used in `repo view`)").
			Field("url", template.StringType(), "web link on Tangled").
			Field("at_uri", template.StringType(), "the AT URI of its record")).
		With(template.NewObjectType("Collaborator", "a repository collaborator").
			Field("user", acct, "the collaborator").
			Field("added_by", acct, "who granted access").
			Field("since", template.TimestampType(), "effective timestamp").
			Field("created", template.TimestampType(), "grant creation timestamp").
			Field("verified", template.TimestampType(), "verification timestamp")).
		With(template.NewObjectType("Pipeline", "a CI pipeline on a spindle").
			Field("id", template.StringType(), "pipeline ID").
			Field("status", template.ObjectTypeRef("Status"), "aggregate status across workflows").
			Field("passed", template.IntegerType(), "number of successful workflows").
			Field("total", template.IntegerType(), "total number of workflows").
			Field("commit", template.CommitIDType(), "commit SHA").
			Field("trigger", template.StringType(), "trigger kind: push, pull request, manual, schedule, or unknown").
			Field("ref", template.StringType(), "branch, tag, or target branch").
			Field("source", template.StringType(), "pull request source branch").
			Field("created", template.TimestampType(), "creation timestamp").
			Field("source_repo", template.StringType(), "source repository for fork pipelines").
			Field("workflows", template.ListType(template.ObjectTypeRef("Workflow")), "workflows in the pipeline").
			Field("url", template.StringType(), "web link on Tangled").
			Field("repo", template.StringType(), "OWNER/NAME or DID of the repository")).
		With(template.NewObjectType("Workflow", "a workflow inside a pipeline").
			Field("id", template.StringType(), "workflow ID").
			Field("name", template.StringType(), "workflow name").
			Field("status", template.ObjectTypeRef("Status"), "workflow status").
			Field("duration", template.StringType(), "formatted runtime such as 1m 39s").
			Field("duration_secs", template.IntegerType(), "runtime in seconds").
			Field("error", template.StringType(), "failure message, or empty").
			Field("started", template.TimestampType(), "start timestamp").
			Field("finished", template.TimestampType(), "finish timestamp")).
		With(template.NewDisplayType("Status", "the status of a workflow or pipeline", "status").
			WithLabelWithText().
			Field("name", template.StringType(), "pending, blocked, running, failed, timeout, cancelled, or success").
			Field("symbol", template.StringType(), "single-character indicator such as ✓ or ✗").
			Field("is_success", template.BooleanType(), "true if succeeded").
			Field("is_failed", template.BooleanType(), "true if failed or timed out").
			Field("is_running", template.BooleanType(), "true if running").
			Field("is_finished", template.BooleanType(), "true if terminal")).
		With(template.NewObjectType("StringItem", "a Tangled string snippet").
			Field("id", template.ObjectTypeRef("Id"), "record key").
			Field("filename", template.StringType(), "filename").
			Field("description", template.StringType(), "description").
			Field("contents", template.StringType(), "file contents (populated in `string view`)").
			Field("author", acct, "author (populated in `string view`)").
			Field("created", template.TimestampType(), "creation timestamp").
			Field("at_uri", template.StringType(), "the AT URI of the record")).
		With(template.NewObjectType("SSHKey", "an SSH public key").
			Field("name", template.StringType(), "key name").
			Field("key", template.StringType(), "public key string").
			Field("created", template.TimestampType(), "creation timestamp").
			Field("at_uri", template.StringType(), "the AT URI of the record")).
		With(template.NewObjectType("Login", "a logged-in account or auth status").
			Field("current", template.BooleanType(), "true for the active account").
			Field("user", acct, "the account").
			Field("method", template.StringType(), "oauth or password").
			Field("valid", template.BooleanType(), "true if authenticated").
			Field("status", template.StringType(), "session status")).
		With(template.NewObjectType("Listing", "summary metadata for list header templates").
			Field("kind", template.StringType(), "item kind such as issues, pull requests, repositories, or pipelines").
			Field("count", template.IntegerType(), "number of items")).
		With(template.NewObjectType("Write", "the result of a write command").
			Field("action", template.StringType(), "action such as created, edited, closed, merged, or deleted").
			Field("kind", template.StringType(), "resource kind such as issue, pull request, repository, string, or ssh key").
			Field("id", template.ObjectTypeRef("Id"), "record key, or empty").
			Field("name", template.StringType(), "resource name, or empty").
			Field("repo", template.StringType(), "OWNER/NAME of the repository, or empty").
			Field("uri", template.StringType(), "AT URI of the record").
			Field("url", template.StringType(), "web link when available").
			Field("cid", template.StringType(), "CID of the record").
			Field("state", template.StringType(), "resulting state when changed").
			Field("branch", template.StringType(), "branch name when applicable"))
}

// --- Domain struct to template.Value converters ---

func idObject(rkey string) template.Value {
	return template.ObjectValue(template.NewObject("Id", rkey).With("key", template.StringValue(rkey)))
}

func stateObject(state string) template.Value {
	norm := strings.ToLower(strings.TrimSpace(state))
	if norm == "" {
		norm = "open"
	}
	return template.ObjectValue(template.NewObject("State", norm).
		With("name", template.StringValue(norm)).
		With("is_open", template.BoolValue(norm == "open")).
		With("is_closed", template.BoolValue(norm != "open")))
}

func accountObject(author backend.Author) template.Value {
	name := author.Handle
	if name == "" {
		name = author.DID
	}
	return template.ObjectValue(template.NewObject("Account", name).
		With("name", template.StringValue(name)).
		With("handle", template.StringValue(author.Handle)).
		With("did", template.StringValue(author.DID)))
}

func accountFromHandleOrDID(raw string) template.Value {
	if strings.HasPrefix(raw, "did:") {
		return accountObject(backend.Author{DID: raw})
	}
	return accountObject(backend.Author{Handle: raw})
}

func labelObjects(labels []backend.Label) template.Value {
	vals := make([]template.Value, len(labels))
	for i, lbl := range labels {
		name := lbl.Name
		key := ShortRecordKey(lbl.URI)
		if name == "" {
			name = key
		}
		if key == "" {
			key = name
		}
		vals[i] = template.ObjectValue(template.NewObject("Label", name).
			With("name", template.StringValue(name)).
			With("key", template.StringValue(key)).
			With("color", template.StringValue(lbl.Color)))
	}
	return template.ListValue(vals)
}

func commentObjects(comments []backend.Comment) template.Value {
	vals := make([]template.Value, len(comments))
	for i, c := range comments {
		vals[i] = template.ObjectValue(template.NewObject("Comment", c.Body).
			With("id", template.StringValue(c.Rkey)).
			With("at_uri", template.StringValue(c.URI)).
			With("author", accountObject(c.Author)).
			With("body", template.ObjectValue(template.NewObject("Markdown", c.Body))).
			With("created", template.TimeValue(template.ParseTimestamp(c.CreatedAt))).
			With("reply_to", template.StringValue(ShortRecordKey(c.ReplyTo))))
	}
	return template.ListValue(vals)
}

func effectiveWebURL(base string) string {
	if base == "" {
		return backend.DefaultWebURL
	}
	if normalized, err := backend.ValidateWebURL(base); err == nil {
		return normalized
	}
	return backend.DefaultWebURL
}

func ticketWebURL(webBase, repo string, isPull bool, rkey string) string {
	owner, name, ok := strings.Cut(repo, "/")
	if !ok || owner == "" || name == "" || rkey == "" {
		return ""
	}
	section := "issues"
	if isPull {
		section = "pulls"
	}
	return fmt.Sprintf("%s/%s/%s/%s/%s", effectiveWebURL(webBase), url.PathEscape(owner), url.PathEscape(name), section, url.PathEscape(rkey))
}

func repoWebURL(webBase, owner, name string) string {
	if owner == "" || name == "" || strings.HasPrefix(owner, "did:") {
		return ""
	}
	return fmt.Sprintf("%s/%s/%s", effectiveWebURL(webBase), url.PathEscape(owner), url.PathEscape(name))
}

func pipelineWebURL(webBase, repo, id string) string {
	owner, name, ok := strings.Cut(repo, "/")
	if !ok || owner == "" || name == "" || id == "" {
		return ""
	}
	return fmt.Sprintf("%s/%s/%s/pipelines/%s", effectiveWebURL(webBase), url.PathEscape(owner), url.PathEscape(name), url.PathEscape(id))
}

func itemToTicketValue(item backend.Item, headCommit template.CommitID, meta TemplateMeta) template.Value {
	isPull := meta.IsPull || item.SourceBranch != "" || item.TargetBranch != "" || item.RoundCount > 0
	kind := "issue"
	if isPull {
		kind = "pull request"
	}
	updated := item.UpdatedAt
	if updated == "" {
		updated = item.CreatedAt
	}
	return template.ObjectValue(template.NewObject("Ticket", item.Title).
		With("id", idObject(item.Rkey)).
		With("title", template.ObjectValue(template.NewObject("InlineMarkdown", item.Title))).
		With("body", template.ObjectValue(template.NewObject("Markdown", ""))).
		With("state", stateObject(item.State)).
		With("author", accountObject(item.Author)).
		With("labels", labelObjects(item.Labels)).
		With("created", template.TimeValue(template.ParseTimestamp(item.CreatedAt))).
		With("updated", template.TimeValue(template.ParseTimestamp(updated))).
		With("comments", template.ListValue(nil)).
		With("comment_count", template.IntValue(item.CommentCount)).
		With("url", template.StringValue(ticketWebURL(meta.webURL, meta.Repo, isPull, item.Rkey))).
		With("kind", template.StringValue(kind)).
		With("is_pull", template.BoolValue(isPull)).
		With("target_branch", template.StringValue(item.TargetBranch)).
		With("source_branch", template.StringValue(item.SourceBranch)).
		With("base", template.CommitValue(template.CommitID{})).
		With("head", template.CommitValue(headCommit)).
		With("round_count", template.IntValue(int64(item.RoundCount))).
		With("pipelines", template.ListValue(nil)).
		With("repo", template.StringValue(meta.Repo)).
		With("at_uri", template.StringValue(item.URI)))
}

func viewToTicketValue(view *backend.ViewResult, meta TemplateMeta) template.Value {
	isPull := meta.IsPull || view.SourceBranch != "" || view.TargetBranch != "" || view.RoundCount > 0 || view.Head != ""
	kind := "issue"
	if isPull {
		kind = "pull request"
	}
	pipeVals := pipelineValues(view.Pipelines, meta.Repo, meta.webURL)
	return template.ObjectValue(template.NewObject("Ticket", view.Title).
		With("id", idObject(view.Rkey)).
		With("title", template.ObjectValue(template.NewObject("InlineMarkdown", view.Title))).
		With("body", template.ObjectValue(template.NewObject("Markdown", view.Body))).
		With("state", stateObject(view.State)).
		With("author", accountObject(view.Author)).
		With("labels", labelObjects(view.Labels)).
		With("created", template.TimeValue(template.ParseTimestamp(view.CreatedAt))).
		With("updated", template.TimeValue(template.ParseTimestamp(view.CreatedAt))).
		With("comments", commentObjects(view.Comments)).
		With("comment_count", template.IntValue(int64(len(view.Comments)))).
		With("url", template.StringValue(ticketWebURL(meta.webURL, meta.Repo, isPull, view.Rkey))).
		With("kind", template.StringValue(kind)).
		With("is_pull", template.BoolValue(isPull)).
		With("target_branch", template.StringValue(view.TargetBranch)).
		With("source_branch", template.StringValue(view.SourceBranch)).
		With("base", template.CommitValue(template.NewCommitID(view.Base, 7))).
		With("head", template.CommitValue(template.NewCommitID(view.Head, 7))).
		With("round_count", template.IntValue(int64(view.RoundCount))).
		With("pipelines", template.ListValue(pipeVals)).
		With("repo", template.StringValue(meta.Repo)).
		With("at_uri", template.StringValue(view.URI)))
}

func repoItemValue(repo backend.RepoItem, readme, webBase string) template.Value {
	topics := make([]template.Value, len(repo.Topics))
	for i, topic := range repo.Topics {
		topics[i] = template.StringValue(topic)
	}
	return template.ObjectValue(template.NewObject("Repo", repo.Name).
		With("name", template.StringValue(repo.Name)).
		With("owner", accountFromHandleOrDID(repo.Author)).
		With("did", template.StringValue(repo.RepoDid)).
		With("knot", template.StringValue(repo.Knot)).
		With("description", template.StringValue(repo.Description)).
		With("website", template.StringValue(repo.Website)).
		With("spindle", template.StringValue(repo.Spindle)).
		With("topics", template.ListValue(topics)).
		With("source", template.StringValue(FormatRepoSource(repo.Source))).
		With("contribution_policy", template.StringValue(repo.ContributionPolicy)).
		With("private", template.BoolValue(repo.Private)).
		With("stars", template.IntValue(repo.Stars)).
		With("created", template.TimeValue(template.ParseTimestamp(repo.CreatedAt))).
		With("labels", labelObjects(repo.Labels)).
		With("readme", template.ObjectValue(template.NewObject("Markdown", readme))).
		With("url", template.StringValue(repoWebURL(webBase, repo.Author, repo.Name))).
		With("at_uri", template.StringValue(repo.URI)))
}

func collaboratorValue(c backend.Collaborator) template.Value {
	since := c.EffectiveSince
	if since == "" {
		since = c.CreatedAt
	}
	return template.ObjectValue(template.NewObject("Collaborator", c.Subject.Handle).
		With("user", accountObject(c.Subject)).
		With("added_by", accountObject(c.AddedBy)).
		With("since", template.TimeValue(template.ParseTimestamp(since))).
		With("created", template.TimeValue(template.ParseTimestamp(c.CreatedAt))).
		With("verified", template.TimeValue(template.ParseTimestamp(c.VerifiedAt))))
}

func statusObject(raw string) template.Value {
	name := strings.ToLower(strings.TrimSpace(raw))
	if name == "" {
		name = "pending"
	}
	sym := statusSymbol(name)
	return template.ObjectValue(template.NewObject("Status", name).
		With("name", template.StringValue(name)).
		With("symbol", template.StringValue(sym)).
		With("is_success", template.BoolValue(name == "success")).
		With("is_failed", template.BoolValue(name == "failed" || name == "timeout")).
		With("is_running", template.BoolValue(name == "running")).
		With("is_finished", template.BoolValue(name == "success" || name == "failed" || name == "timeout" || name == "cancelled")))
}

func statusSymbol(name string) string {
	switch name {
	case "success":
		return "✓"
	case "failed":
		return "✗"
	case "timeout":
		return "⏱"
	case "running":
		return "●"
	case "cancelled":
		return "⊘"
	default:
		return "○"
	}
}

func aggregatePipelineStatus(workflows []backend.PipelineWorkflow) (status string, passed int64) {
	if len(workflows) == 0 {
		return "pending", 0
	}
	priority := map[string]int{
		"failed":    6,
		"timeout":   5,
		"running":   4,
		"blocked":   3,
		"pending":   2,
		"cancelled": 1,
		"success":   0,
	}
	worst := "success"
	worstScore := -1
	for _, wf := range workflows {
		st := strings.ToLower(strings.TrimSpace(wf.Status))
		if st == "success" {
			passed++
		}
		score, ok := priority[st]
		if !ok {
			score = 2
			st = "pending"
		}
		if score > worstScore {
			worstScore = score
			worst = st
		}
	}
	return worst, passed
}

func pipelineValues(pipelines []backend.Pipeline, repo, webBase string) []template.Value {
	hexes := make([]string, len(pipelines))
	for i, p := range pipelines {
		hexes[i] = p.Commit
	}
	commits := template.UniqueCommitIDs(hexes)
	vals := make([]template.Value, len(pipelines))
	for i, p := range pipelines {
		vals[i] = pipelineValue(p, commits[i], repo, webBase)
	}
	return vals
}

func pipelineValue(p backend.Pipeline, commit template.CommitID, repo, webBase string) template.Value {
	agg, passed := aggregatePipelineStatus(p.Workflows)
	triggerKind, ref, source := parsePipelineTriggerParts(p.Trigger)
	wfs := make([]template.Value, len(p.Workflows))
	for i, wf := range p.Workflows {
		durText, durSecs := formatWorkflowDuration(wf.StartedAt, wf.FinishedAt)
		wfs[i] = template.ObjectValue(template.NewObject("Workflow", wf.Name).
			With("id", template.StringValue(wf.ID)).
			With("name", template.StringValue(wf.Name)).
			With("status", statusObject(wf.Status)).
			With("duration", template.StringValue(durText)).
			With("duration_secs", template.IntValue(durSecs)).
			With("error", template.StringValue(wf.Error)).
			With("started", template.TimeValue(template.ParseTimestamp(wf.StartedAt))).
			With("finished", template.TimeValue(template.ParseTimestamp(wf.FinishedAt))))
	}
	targetRepo := repo
	if targetRepo == "" {
		targetRepo = p.Repo
	}
	return template.ObjectValue(template.NewObject("Pipeline", p.ID).
		With("id", template.StringValue(p.ID)).
		With("status", statusObject(agg)).
		With("passed", template.IntValue(passed)).
		With("total", template.IntValue(int64(len(p.Workflows)))).
		With("commit", template.CommitValue(commit)).
		With("trigger", template.StringValue(triggerKind)).
		With("ref", template.StringValue(ref)).
		With("source", template.StringValue(source)).
		With("created", template.TimeValue(template.ParseTimestamp(p.CreatedAt))).
		With("source_repo", template.StringValue(p.SourceRepo)).
		With("workflows", template.ListValue(wfs)).
		With("url", template.StringValue(pipelineWebURL(webBase, targetRepo, p.ID))).
		With("repo", template.StringValue(targetRepo)))
}

//nolint:forbidigo // backend.Pipeline.Trigger is an untyped JSON trigger payload
func parsePipelineTriggerParts(trigger map[string]any) (kind, ref, source string) {
	triggerType, _ := trigger["$type"].(string)
	ref, _ = trigger["ref"].(string)
	switch triggerType {
	case "org.tangled.event.push":
		return "push", ref, ""
	case "org.tangled.event.pullRequest":
		src, _ := trigger["sourceBranch"].(string)
		tgt, _ := trigger["targetBranch"].(string)
		return "pull request", tgt, src
	case "org.tangled.ci.trigger.manual":
		return "manual", ref, ""
	case "org.tangled.ci.trigger.schedule":
		return "schedule", ref, ""
	default:
		return "unknown", ref, ""
	}
}

func formatWorkflowDuration(startedRaw, finishedRaw string) (string, int64) {
	start := template.ParseTimestamp(startedRaw)
	end := template.ParseTimestamp(finishedRaw)
	if start.IsZero() || end.IsZero() || end.Before(start) {
		return "", 0
	}
	secs := int64(end.Sub(start).Round(time.Second).Seconds())
	if secs < 60 {
		return fmt.Sprintf("%ds", secs), secs
	}
	mins := secs / 60
	rem := secs % 60
	if mins < 60 {
		return fmt.Sprintf("%dm %ds", mins, rem), secs
	}
	hours := mins / 60
	return fmt.Sprintf("%dh %dm", hours, mins%60), secs
}

func stringItemValue(item backend.StringItem) template.Value {
	return template.ObjectValue(template.NewObject("StringItem", item.Filename).
		With("id", idObject(item.Rkey)).
		With("filename", template.StringValue(item.Filename)).
		With("description", template.StringValue(item.Description)).
		With("contents", template.StringValue("")).
		With("author", accountObject(backend.Author{})).
		With("created", template.TimeValue(template.ParseTimestamp(item.CreatedAt))).
		With("at_uri", template.StringValue(item.URI)))
}

func stringViewValue(view *backend.StringViewResult) template.Value {
	return template.ObjectValue(template.NewObject("StringItem", view.Filename).
		With("id", idObject(view.Rkey)).
		With("filename", template.StringValue(view.Filename)).
		With("description", template.StringValue(view.Description)).
		With("contents", template.StringValue(view.Contents)).
		With("author", accountObject(view.Author)).
		With("created", template.TimeValue(template.ParseTimestamp(view.CreatedAt))).
		With("at_uri", template.StringValue(view.URI)))
}

func sshKeyValue(k backend.SSHKeyItem) template.Value {
	return template.ObjectValue(template.NewObject("SSHKey", k.Name).
		With("name", template.StringValue(k.Name)).
		With("key", template.StringValue(k.Key)).
		With("created", template.TimeValue(template.ParseTimestamp(k.CreatedAt))).
		With("at_uri", template.StringValue(k.URI)))
}

func authAccountValue(a backend.AuthAccountResult) template.Value {
	return template.ObjectValue(template.NewObject("Login", a.Handle).
		With("current", template.BoolValue(a.Active)).
		With("user", accountObject(backend.Author{Handle: a.Handle, DID: a.DID})).
		With("method", template.StringValue(a.Method)).
		With("valid", template.BoolValue(true)).
		With("status", template.StringValue(a.Method)))
}

func authStatusValue(s *backend.AuthStatusResult) template.Value {
	st := s.Status
	if st == "" {
		if s.Authenticated {
			st = "authenticated"
		} else {
			st = "not authenticated"
		}
	}
	return template.ObjectValue(template.NewObject("Login", s.Handle).
		With("current", template.BoolValue(s.Authenticated)).
		With("user", accountObject(backend.Author{Handle: s.Handle, DID: s.DID})).
		With("method", template.StringValue("")).
		With("valid", template.BoolValue(s.Authenticated)).
		With("status", template.StringValue(st)))
}

func listingValue(kind string, count int) template.Value {
	return template.ObjectValue(template.NewObject("Listing", kind).
		With("kind", template.StringValue(kind)).
		With("count", template.IntValue(int64(count))))
}

func writeValue(action, kind, rkey, name, repo, uri, webURL, cid, state, branch string) template.Value {
	return template.ObjectValue(template.NewObject("Write", action).
		With("action", template.StringValue(action)).
		With("kind", template.StringValue(kind)).
		With("id", idObject(rkey)).
		With("name", template.StringValue(name)).
		With("repo", template.StringValue(repo)).
		With("uri", template.StringValue(uri)).
		With("url", template.StringValue(webURL)).
		With("cid", template.StringValue(cid)).
		With("state", template.StringValue(state)).
		With("branch", template.StringValue(branch)))
}

var ErrConflictingTemplateFormat = errors.New("--template cannot be used with --json or --markdown")

type (
	templateContextKey struct{}
	templateMetaKey    struct{}
)

type TemplateRuntime struct {
	Config TemplateConfig
	WebURL string
}

type TemplateMeta struct {
	Repo         string
	webURL       string
	IsPull       bool
	ShowComments bool
	ShowChecks   bool
	Readme       string
	WriteAction  string
	WriteKind    string
	WriteName    string
}

func WithTemplateRuntime(ctx context.Context, rt TemplateRuntime) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, templateContextKey{}, rt)
}

func TemplateRuntimeFromContext(ctx context.Context) TemplateRuntime {
	if ctx != nil {
		if rt, ok := ctx.Value(templateContextKey{}).(TemplateRuntime); ok {
			return rt
		}
	}
	return TemplateRuntime{Config: TemplateConfig{Default: "default"}}
}

func SetTemplateMeta(cmd *cobra.Command, meta TemplateMeta) {
	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	cmd.SetContext(context.WithValue(ctx, templateMetaKey{}, meta))
}

func templateMetaFromCommand(cmd *cobra.Command) TemplateMeta {
	if cmd != nil && cmd.Context() != nil {
		if meta, ok := cmd.Context().Value(templateMetaKey{}).(TemplateMeta); ok {
			return meta
		}
	}
	return TemplateMeta{}
}

type outputKind int

const (
	OutputHuman outputKind = iota
	OutputJSON
	OutputMarkdown
	OutputTemplate
)

type ResolvedOutputMode struct {
	Kind       outputKind
	Choice     string
	named      bool
	Inline     bool
	explicitMD bool
	config     TemplateConfig
}

func ResolveOutputMode(cmd *cobra.Command) (ResolvedOutputMode, error) {
	jsonOutput, _ := cmd.Flags().GetBool("json")
	markdownOutput, _ := cmd.Flags().GetBool("markdown")
	templateFlag, _ := cmd.Flags().GetString("template")
	templateChanged := cmd.Flags().Changed("template")

	if jsonOutput && markdownOutput {
		return ResolvedOutputMode{}, ErrConflictingOutputFormats
	}
	if templateChanged && (jsonOutput || markdownOutput) {
		return ResolvedOutputMode{}, ErrConflictingTemplateFormat
	}

	cfg := TemplateRuntimeFromContext(cmd.Context()).Config
	if mode, ok := resolveExplicitStructuredMode(jsonOutput, markdownOutput, templateChanged, templateFlag, cfg); ok {
		return mode, nil
	}
	if cfg.LoadErr != nil {
		return ResolvedOutputMode{}, cfg.LoadErr
	}

	choice := cfg.Default
	if templateChanged {
		choice = templateFlag
	}
	if choice == "" && !templateChanged {
		choice = "default"
	}
	return resolveTemplateChoice(choice, cfg), nil
}

func resolveExplicitStructuredMode(jsonOutput, markdownOutput, templateChanged bool, templateFlag string, cfg TemplateConfig) (ResolvedOutputMode, bool) {
	if jsonOutput || (templateChanged && templateFlag == "json") {
		return ResolvedOutputMode{Kind: OutputJSON, Choice: "json", config: cfg}, true
	}
	if markdownOutput {
		return ResolvedOutputMode{Kind: OutputMarkdown, Choice: "markdown", explicitMD: true, config: cfg}, true
	}
	if templateChanged && templateFlag == "markdown" {
		return ResolvedOutputMode{Kind: OutputMarkdown, Choice: "markdown", named: true, config: cfg}, true
	}
	return ResolvedOutputMode{}, false
}

func resolveTemplateChoice(choice string, cfg TemplateConfig) ResolvedOutputMode {
	switch choice {
	case "json":
		return ResolvedOutputMode{Kind: OutputJSON, Choice: "json", config: cfg}
	case "markdown":
		return ResolvedOutputMode{Kind: OutputMarkdown, Choice: "markdown", named: true, config: cfg}
	case "default":
		return ResolvedOutputMode{Kind: OutputHuman, Choice: "default", named: true, config: cfg}
	default:
		if cfg.hasNamedFormat(choice) {
			return ResolvedOutputMode{Kind: OutputTemplate, Choice: choice, named: true, config: cfg}
		}
		return ResolvedOutputMode{Kind: OutputTemplate, Choice: choice, Inline: true, config: cfg}
	}
}

func buildTemplateEngine(cfg TemplateConfig, formatName string, meta TemplateMeta) (*template.Engine, *template.Palette, bool) {
	engine := template.NewEngine(tgTemplateSchema())
	for _, a := range template.DefaultAliases() {
		_ = engine.AddAlias(a.Declaration, a.Definition)
	}
	for decl, def := range cfg.Aliases {
		_ = engine.AddAlias(decl, def)
	}
	sources := mergedTemplateSources(cfg, formatName)
	for _, key := range templateDisplayKeys {
		if src, ok := sources[key]; ok {
			engine.SetDisplay(key, src)
		}
	}
	engine.SetConstant("show_comments", template.BoolValue(meta.ShowComments))
	engine.SetConstant("show_checks", template.BoolValue(meta.ShowChecks))

	palette := buildTemplatePalette(cfg.Colors, cfg.Base16)
	allowColor := true
	if def, ok := cfg.Formats[formatName]; ok && def.Color != nil {
		allowColor = *def.Color
	} else if formatName == "markdown" {
		allowColor = false
	}
	return engine, palette, allowColor
}

var uiColorKeyAliases = map[string]string{
	"identifier": "id",
	"muted":      "punct",
	"subtle":     "rest",
	"accent":     "prefix",
	"warning":    "warning heading",
	"error":      "error heading",
}

func buildTemplatePalette(colors map[string]template.StyleSpec, b16 *base16.Palette) *template.Palette {
	var palette *template.Palette
	if b16 != nil {
		palette = base16.TemplatePalette(b16)
	} else {
		palette = template.DefaultPalette()
	}
	normalized := make(map[string]struct{}, len(colors))
	for key := range colors {
		normalized[normalizeStyleKey(key)] = struct{}{}
	}
	for _, key := range slices.Sorted(maps.Keys(colors)) {
		spec := colors[key]
		if target, ok := uiColorKeyAliases[normalizeStyleKey(key)]; ok {
			if _, explicit := normalized[target]; !explicit {
				_ = palette.AddRule(target, spec)
			}
		}
		_ = palette.AddRule(key, spec)
	}
	return palette
}

func mergedTemplateSources(cfg TemplateConfig, formatName string) map[string]template.Source {
	sources := make(map[string]template.Source)
	for key, text := range builtinDefaultTemplates() {
		sources[key] = template.Source{Text: text, Origin: "templates.default." + key}
	}
	for _, layer := range []string{"default", formatName} {
		if layer == "" {
			continue
		}
		if def, ok := cfg.Formats[layer]; ok {
			for key, text := range def.Slots {
				sources[key] = template.Source{Text: text, Origin: fmt.Sprintf("templates.%s.%s", layer, key)}
			}
		}
	}
	return sources
}

// PreflightWriteTemplate compiles the active template for a write slot before
// performing a mutation, so a bad inline expression or named slot fails without
// leaving a side effect behind.
func PreflightWriteTemplate(cmd *cobra.Command, slot slotKey) error {
	return PreflightSlottedTemplate(cmd, slot, "Write")
}

// PreflightSlottedTemplate compiles the active template for slot against
// typeName before performing a mutation.
func PreflightSlottedTemplate(cmd *cobra.Command, slot slotKey, typeName string) error {
	mode, err := ResolveOutputMode(cmd)
	if err != nil {
		return err
	}
	if mode.Kind == OutputJSON {
		return nil
	}
	if mode.Kind == OutputHuman && !mode.config.hasUserOverrideForSlot("default", slot, "") {
		return nil
	}
	if mode.Kind == OutputMarkdown && (mode.explicitMD || !mode.config.hasUserOverrideForSlot("markdown", slot, "")) {
		return nil
	}
	formatName := "default"
	if mode.named {
		formatName = mode.Choice
	}
	engine, _, _ := buildTemplateEngine(mode.config, formatName, TemplateMeta{})
	src := template.Source{Text: mode.Choice, Origin: "-T template"}
	if !mode.Inline {
		sources := mergedTemplateSources(mode.config, formatName)
		s, ok := sources[string(slot)]
		if !ok {
			return fmt.Errorf("template %q has no %q definition", formatName, slot)
		}
		src = s
	}
	_, err = engine.Compile(src, typeName)
	return err
}

// PreflightDynamicTemplate compiles an inline -T expression against zero's
// static Go type before running a non-slotted mutation command.
//
//nolint:forbidigo // generic boundary validates inline template against typed domain struct
func PreflightDynamicTemplate[T any](cmd *cobra.Command, zero T) error {
	mode, err := ResolveOutputMode(cmd)
	if err != nil {
		return err
	}
	if mode.Kind != OutputTemplate || !mode.Inline {
		return nil
	}
	typeName := dynamicTypeName(zero)
	schema, rootType, _, _, err := template.DynamicFromJSON(tgTemplateSchema(), typeName, zero)
	if err != nil {
		return err
	}
	engine := buildDynamicEngine(schema, mode.config, TemplateMeta{})
	_, err = engine.Compile(template.Source{Text: mode.Choice, Origin: "-T template"}, rootType)
	return err
}

// TemplateUsesField reports whether the active template for slot references field on typeName.
// Returns false for default/json/markdown modes when no custom template override applies.
func TemplateUsesField(cmd *cobra.Command, slot slotKey, typeName, field string) bool {
	mode, err := ResolveOutputMode(cmd)
	if err != nil {
		return false
	}
	if mode.Kind == OutputJSON {
		return false
	}
	if mode.Kind == OutputHuman && !mode.config.hasUserOverrideForSlot("default", slot, "") {
		return false
	}
	if mode.Kind == OutputMarkdown && (mode.explicitMD || !mode.config.hasUserOverrideForSlot("markdown", slot, "")) {
		return false
	}
	meta := templateMetaFromCommand(cmd)
	formatName := "default"
	if mode.named {
		formatName = mode.Choice
	}
	engine, _, _ := buildTemplateEngine(mode.config, formatName, meta)
	src := template.Source{Text: mode.Choice, Origin: "-T template"}
	if !mode.Inline {
		sources := mergedTemplateSources(mode.config, formatName)
		s, ok := sources[string(slot)]
		if !ok {
			return false
		}
		src = s
	}
	tpl, err := engine.Compile(src, typeName)
	if err != nil {
		return false
	}
	return tpl.Uses(typeName, field)
}

type templatePayload struct {
	slot       slotKey
	headerSlot slotKey
	thisType   string
	values     []template.Value
	listing    template.Value
	isList     bool
	warnings   []backend.RecordWarning
}

//nolint:forbidigo // dispatches domain results into typed template payloads
func extractTemplatePayload(data any, meta TemplateMeta) (templatePayload, bool) {
	if p, ok := extractTicketAndRepoPayload(data, meta); ok {
		return p, true
	}
	if p, ok := extractPipelineAndMiscPayload(data, meta); ok {
		return p, true
	}
	return extractWritePayload(data, meta)
}

//nolint:forbidigo // dispatches ticket and repo domain types
func extractTicketAndRepoPayload(data any, meta TemplateMeta) (templatePayload, bool) {
	switch v := data.(type) {
	case *backend.ItemListResult:
		hexes := make([]string, len(v.Items))
		for i, item := range v.Items {
			hexes[i] = item.Head
		}
		commits := template.UniqueCommitIDs(hexes)
		vals := make([]template.Value, len(v.Items))
		for i, item := range v.Items {
			vals[i] = itemToTicketValue(item, commits[i], meta)
		}
		kind := "issues"
		if meta.IsPull {
			kind = "pull requests"
		}
		return templatePayload{
			slot:       slotTicketList,
			headerSlot: slotTicketListHeader,
			thisType:   "Ticket",
			values:     vals,
			listing:    listingValue(kind, len(vals)),
			isList:     true,
			warnings:   v.Warnings,
		}, true
	case *backend.ViewResult:
		return templatePayload{
			slot:     SlotTicketView,
			thisType: "Ticket",
			values:   []template.Value{viewToTicketValue(v, meta)},
		}, true
	case *backend.RepoListResult:
		vals := make([]template.Value, len(v.Items))
		for i, item := range v.Items {
			vals[i] = repoItemValue(item, "", meta.webURL)
		}
		return templatePayload{
			slot:       slotRepoList,
			headerSlot: slotRepoListHeader,
			thisType:   "Repo",
			values:     vals,
			listing:    listingValue("repositories", len(vals)),
			isList:     true,
			warnings:   v.Warnings,
		}, true
	case *backend.RepoItem:
		return templatePayload{
			slot:     SlotRepoView,
			thisType: "Repo",
			values:   []template.Value{repoItemValue(*v, meta.Readme, meta.webURL)},
		}, true
	case *backend.CollaboratorListResult:
		vals := make([]template.Value, len(v.Items))
		for i, c := range v.Items {
			vals[i] = collaboratorValue(c)
		}
		return templatePayload{
			slot:       slotCollaboratorList,
			headerSlot: slotCollaboratorListHeader,
			thisType:   "Collaborator",
			values:     vals,
			listing:    listingValue("collaborators", len(vals)),
			isList:     true,
			warnings:   v.Warnings,
		}, true
	default:
		return templatePayload{}, false
	}
}

//nolint:forbidigo // dispatches pipeline, string, ssh-key, and auth domain types
func extractPipelineAndMiscPayload(data any, meta TemplateMeta) (templatePayload, bool) {
	switch v := data.(type) {
	case []backend.Pipeline:
		vals := pipelineValues(v, meta.Repo, meta.webURL)
		return templatePayload{
			slot:       slotPipelineList,
			headerSlot: slotPipelineListHeader,
			thisType:   "Pipeline",
			values:     vals,
			listing:    listingValue("pipelines", len(vals)),
			isList:     true,
		}, true
	case *backend.Pipeline:
		return templatePayload{
			slot:     slotPipelineView,
			thisType: "Pipeline",
			values:   []template.Value{pipelineValue(*v, template.NewCommitID(v.Commit, 8), meta.Repo, meta.webURL)},
		}, true
	case *backend.StringListResult:
		vals := make([]template.Value, len(v.Items))
		for i, s := range v.Items {
			vals[i] = stringItemValue(s)
		}
		return templatePayload{
			slot:       slotStringList,
			headerSlot: slotStringListHeader,
			thisType:   "StringItem",
			values:     vals,
			listing:    listingValue("strings", len(vals)),
			isList:     true,
			warnings:   v.Warnings,
		}, true
	case *backend.StringViewResult:
		return templatePayload{
			slot:     slotStringView,
			thisType: "StringItem",
			values:   []template.Value{stringViewValue(v)},
		}, true
	case *backend.SSHKeyListResult:
		vals := make([]template.Value, len(v.Items))
		for i, k := range v.Items {
			vals[i] = sshKeyValue(k)
		}
		return templatePayload{
			slot:       slotSSHKeyList,
			headerSlot: slotSSHKeyListHeader,
			thisType:   "SSHKey",
			values:     vals,
			listing:    listingValue("ssh keys", len(vals)),
			isList:     true,
			warnings:   v.Warnings,
		}, true
	case []backend.AuthAccountResult:
		vals := make([]template.Value, len(v))
		for i, a := range v {
			vals[i] = authAccountValue(a)
		}
		return templatePayload{
			slot:       SlotAuthStatus,
			headerSlot: slotAuthStatusHeader,
			thisType:   "Login",
			values:     vals,
			listing:    listingValue("accounts", len(vals)),
			isList:     true,
		}, true
	case *backend.AuthStatusResult:
		return templatePayload{
			slot:     SlotAuthStatus,
			thisType: "Login",
			values:   []template.Value{authStatusValue(v)},
		}, true
	default:
		return templatePayload{}, false
	}
}

//nolint:forbidigo // dispatches write mutation domain types
func extractWritePayload(data any, meta TemplateMeta) (templatePayload, bool) {
	if p, ok := extractRecordWritePayload(data, meta); ok {
		return p, true
	}
	return extractRepoWritePayload(data, meta)
}

//nolint:forbidigo // dispatches record and ticket write mutation domain types
func extractRecordWritePayload(data any, meta TemplateMeta) (templatePayload, bool) {
	switch v := data.(type) {
	case *backend.CreatedRecordResult:
		kind := coalesceStr(meta.WriteKind, "record")
		action := coalesceStr(meta.WriteAction, "created")
		return writePayload(SlotCreated, action, kind, v.Rkey, meta.WriteName, meta.Repo, v.URI, writeTicketWebURL(meta.webURL, kind, meta.Repo, v.Rkey), v.CID, "", ""), true
	case *backend.UpdatedRecordResult:
		kind := coalesceStr(meta.WriteKind, "record")
		action := coalesceStr(meta.WriteAction, "updated")
		return writePayload(SlotChanged, action, kind, v.Rkey, meta.WriteName, meta.Repo, v.URI, writeTicketWebURL(meta.webURL, kind, meta.Repo, v.Rkey), v.CID, "", ""), true
	case backend.UpdatedRecordResult:
		kind := coalesceStr(meta.WriteKind, "record")
		action := coalesceStr(meta.WriteAction, "updated")
		return writePayload(SlotChanged, action, kind, v.Rkey, meta.WriteName, meta.Repo, v.URI, writeTicketWebURL(meta.webURL, kind, meta.Repo, v.Rkey), v.CID, "", ""), true
	case *backend.DeletedRecordResult:
		kind := coalesceStr(meta.WriteKind, "record")
		action := coalesceStr(meta.WriteAction, "deleted")
		return writePayload(SlotDeleted, action, kind, v.Rkey, meta.WriteName, meta.Repo, "", "", "", "", ""), true
	case *backend.TicketDeleteResult:
		kind := coalesceStr(meta.WriteKind, "ticket")
		action := coalesceStr(meta.WriteAction, "deleted")
		return writePayload(SlotDeleted, action, kind, v.Rkey, meta.WriteName, meta.Repo, v.URI, "", "", "", ""), true
	case *backend.CommentDeleteResult:
		kind := coalesceStr(meta.WriteKind, "comment")
		action := coalesceStr(meta.WriteAction, "deleted")
		return writePayload(SlotDeleted, action, kind, v.Rkey, meta.WriteName, meta.Repo, v.URI, "", "", "", ""), true
	case *backend.PRUpdateResult:
		return writePayload(SlotChanged, "updated", "pull request", v.Rkey, meta.WriteName, meta.Repo, v.URI, ticketWebURL(meta.webURL, meta.Repo, true, v.Rkey), v.CID, "", ""), true
	case *backend.StateResult:
		kind := coalesceStr(meta.WriteKind, "ticket")
		action := coalesceStr(meta.WriteAction, v.State)
		return writePayload(SlotChanged, action, kind, v.Rkey, meta.WriteName, meta.Repo, v.URI, writeTicketWebURL(meta.webURL, kind, meta.Repo, v.Rkey), v.CID, v.State, ""), true
	case *backend.MergePullResult:
		return writePayload(SlotChanged, "merged", "pull request", v.Rkey, "", meta.Repo, "", ticketWebURL(meta.webURL, meta.Repo, true, v.Rkey), "", "merged", ""), true
	case *backend.PRCreateResult:
		rkey := ShortRecordKey(v.URI)
		return writePayload(SlotCreated, "created", "pull request", rkey, v.Title, meta.Repo, v.URI, ticketWebURL(meta.webURL, meta.Repo, true, rkey), v.CID, "", v.Head), true
	case *backend.SSHKeyAddResult:
		return writePayload(SlotCreated, "added", "ssh key", ShortRecordKey(v.URI), v.Name, "", v.URI, "", "", "", ""), true
	default:
		return templatePayload{}, false
	}
}

func writeTicketWebURL(webBase, kind, repo, rkey string) string {
	if kind != "issue" && kind != "pull request" {
		return ""
	}
	return ticketWebURL(webBase, repo, kind == "pull request", rkey)
}

//nolint:forbidigo // dispatches repository write mutation domain types
func extractRepoWritePayload(data any, meta TemplateMeta) (templatePayload, bool) {
	switch v := data.(type) {
	case *backend.RepoCreateResult:
		full := v.Handle + "/" + v.Name
		return writePayload(SlotCreated, "created", "repository", "", full, full, v.URI, repoWebURL(meta.webURL, v.Handle, v.Name), "", "", v.DefaultBranch), true
	case *backend.RepoForkResult:
		full := v.Handle + "/" + v.Name
		return writePayload(SlotCreated, "forked", "repository", "", full, full, v.URI, repoWebURL(meta.webURL, v.Handle, v.Name), "", "", ""), true
	case *backend.RepoEditResult:
		return writePayload(SlotChanged, "edited", "repository", "", meta.Repo, meta.Repo, v.URI, repoWebURLFromString(meta.webURL, meta.Repo), "", "", ""), true
	case *backend.RepoDeleteResult:
		return writePayload(SlotDeleted, "deleted", "repository", "", meta.Repo, meta.Repo, v.URI, "", "", "", ""), true
	case *backend.RepoDefaultBranchResult:
		return writePayload(SlotChanged, "updated", "repository", "", meta.Repo, meta.Repo, v.URI, repoWebURLFromString(meta.webURL, meta.Repo), "", "", v.Branch), true
	default:
		return templatePayload{}, false
	}
}

func repoWebURLFromString(webBase, repo string) string {
	owner, name, ok := strings.Cut(repo, "/")
	if !ok {
		return ""
	}
	return repoWebURL(webBase, owner, name)
}

func TicketStateAction(use, state string) string {
	switch use {
	case "close":
		return "closed"
	case "complete":
		return "completed"
	case "reopen":
		return "reopened"
	default:
		return state
	}
}

func writePayload(slot slotKey, action, kind, rkey, name, repo, uri, webURL, cid, state, branch string) templatePayload {
	return templatePayload{
		slot:     slot,
		thisType: "Write",
		values:   []template.Value{writeValue(action, kind, rkey, name, repo, uri, webURL, cid, state, branch)},
	}
}

func coalesceStr(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

// maybeRenderTemplate checks whether data should be rendered via the template engine.
// Returns (true, err) if handled, or (false, nil) to fall back to the caller's built-in human/markdown renderer.
//
//nolint:forbidigo // generic output boundary forwards domain values to template engine
func maybeRenderTemplate(cmd *cobra.Command, mode ResolvedOutputMode, data any) (bool, error) {
	meta := templateMetaFromCommand(cmd)
	if meta.webURL == "" {
		meta.webURL = effectiveWebURL(TemplateRuntimeFromContext(cmd.Context()).WebURL)
	}
	payload, hasSlot := extractTemplatePayload(data, meta)

	switch mode.Kind {
	case OutputJSON:
		return false, nil
	case OutputHuman:
		if !hasSlot || !mode.config.hasUserOverrideForSlot("default", payload.slot, payload.headerSlot) {
			return false, nil
		}
		return true, renderSlottedTemplate(cmd, mode, "default", payload, meta)
	case OutputMarkdown:
		if mode.explicitMD || !hasSlot || !mode.config.hasUserOverrideForSlot("markdown", payload.slot, payload.headerSlot) {
			return false, nil
		}
		return true, renderSlottedTemplate(cmd, mode, "markdown", payload, meta)
	case OutputTemplate:
		if hasSlot {
			formatName := "default"
			if mode.named {
				formatName = mode.Choice
			}
			return true, renderSlottedTemplate(cmd, mode, formatName, payload, meta)
		}
		if mode.Inline {
			return true, RenderDynamicInlineTemplate(cmd, mode, data, meta)
		}
		// Named template on a command without a dedicated slot falls back to default human rendering.
		return false, nil
	}
	return false, nil
}

func renderSlottedTemplate(cmd *cobra.Command, mode ResolvedOutputMode, formatName string, payload templatePayload, meta TemplateMeta) error {
	engine, palette, allowColor := buildTemplateEngine(mode.config, formatName, meta)
	sources := mergedTemplateSources(mode.config, formatName)

	var itemSrc template.Source
	if mode.Inline {
		itemSrc = template.Source{Text: mode.Choice, Origin: "-T template"}
	} else {
		var ok bool
		itemSrc, ok = sources[string(payload.slot)]
		if !ok {
			return fmt.Errorf("template %q has no %q definition", formatName, payload.slot)
		}
	}
	itemTpl, err := engine.Compile(itemSrc, payload.thisType)
	if err != nil {
		return err
	}

	var headerTpl *template.Template
	if !mode.Inline && payload.isList && payload.headerSlot != "" {
		if hSrc, ok := sources[string(payload.headerSlot)]; ok {
			headerTpl, err = engine.Compile(hSrc, "Listing")
			if err != nil {
				return err
			}
		}
	}

	RenderRecordWarnings(cmd.ErrOrStderr(), payload.warnings)
	return writeRenderedTemplate(cmd.OutOrStdout(), headerTpl, itemTpl, payload.listing, payload.values, payload.isList, palette, allowColor)
}

//nolint:forbidigo // dynamic JSON reflection fallback for non-slotted commands
func dynamicTypeName(data any) string {
	typeName := "Value"
	if t := reflect.TypeOf(data); t != nil {
		for t.Kind() == reflect.Pointer {
			t = t.Elem()
		}
		if t.Name() != "" {
			typeName = t.Name()
		}
	}
	return typeName
}

func buildDynamicEngine(schema *template.Schema, cfg TemplateConfig, meta TemplateMeta) *template.Engine {
	engine := template.NewEngine(schema)
	for _, a := range template.DefaultAliases() {
		_ = engine.AddAlias(a.Declaration, a.Definition)
	}
	for decl, def := range cfg.Aliases {
		_ = engine.AddAlias(decl, def)
	}
	for _, key := range templateDisplayKeys {
		if text, ok := builtinDefaultTemplates()[key]; ok {
			engine.SetDisplay(key, template.Source{Text: text, Origin: "templates.default." + key})
		}
	}
	engine.SetConstant("show_comments", template.BoolValue(meta.ShowComments))
	engine.SetConstant("show_checks", template.BoolValue(meta.ShowChecks))
	return engine
}

//nolint:forbidigo // dynamic JSON reflection fallback for non-slotted commands
func RenderDynamicInlineTemplate(cmd *cobra.Command, mode ResolvedOutputMode, data any, meta TemplateMeta) error {
	schema, rootType, values, isList, err := template.DynamicFromJSON(tgTemplateSchema(), dynamicTypeName(data), data)
	if err != nil {
		return err
	}
	engine := buildDynamicEngine(schema, mode.config, meta)
	tpl, err := engine.Compile(template.Source{Text: mode.Choice, Origin: "-T template"}, rootType)
	if err != nil {
		return err
	}
	palette := buildTemplatePalette(mode.config.Colors, mode.config.Base16)
	return writeRenderedTemplate(cmd.OutOrStdout(), nil, tpl, template.Value{}, values, isList, palette, true)
}

func writeRenderedTemplate(
	writer io.Writer,
	headerTpl, itemTpl *template.Template,
	listing template.Value,
	values []template.Value,
	isList bool,
	palette *template.Palette,
	allowColor bool,
) error {
	var doc template.Styled
	if isList {
		if len(values) > 0 {
			if headerTpl != nil {
				doc = doc.Append(headerTpl.Render(listing))
			}
			for _, v := range values {
				rendered := itemTpl.Render(v)
				needsNL := !rendered.EndsWithNewline()
				doc = doc.Append(rendered)
				if needsNL {
					doc = doc.AppendString("\n")
				}
			}
		}
	} else if len(values) > 0 {
		rendered := itemTpl.Render(values[0])
		doc = doc.Append(rendered)
		if !rendered.EndsWithNewline() {
			doc = doc.AppendString("\n")
		}
	}

	caps := DetectTerminalCaps(writer)
	opts := template.RenderOptions{
		Color: allowColor && caps.ColorEnabled,
		Links: allowColor && caps.hyperlinksEnabled,
		Width: caps.Width,
		Gap:   2,
	}
	rendered := template.Render(doc, palette, opts)
	_, err := io.WriteString(writer, rendered)
	return err
}

func ValidateExplicitTemplateSyntax(cmd *cobra.Command) error {
	mode, err := ResolveOutputMode(cmd)
	if err != nil {
		return err
	}
	if !mode.Inline {
		return nil
	}
	engine, _, _ := buildTemplateEngine(mode.config, "default", TemplateMeta{})
	return engine.ValidateSyntax(template.Source{Text: mode.Choice, Origin: "-T template"})
}

func CompleteTemplateFlag(cmd *cobra.Command, _ []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	cfg := TemplateRuntimeFromContext(cmd.Context()).Config
	var matches []string
	for _, name := range cfg.formatNames() {
		if strings.HasPrefix(name, toComplete) {
			matches = append(matches, name)
		}
	}
	return matches, cobra.ShellCompDirectiveNoFileComp
}
