package cli

import (
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/alyraffauf/tg/internal/app"
	"github.com/alyraffauf/tg/internal/template"
)

type slotKey string

const (
	slotTicketList             slotKey = "ticket_list"
	slotTicketListHeader       slotKey = "ticket_list_header"
	slotTicketView             slotKey = "ticket_view"
	slotRepoList               slotKey = "repo_list"
	slotRepoListHeader         slotKey = "repo_list_header"
	slotRepoView               slotKey = "repo_view"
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
	slotAuthStatus             slotKey = "auth_status"
	slotAuthStatusHeader       slotKey = "auth_status_header"
	slotCreated                slotKey = "created"
	slotChanged                slotKey = "changed"
	slotDeleted                slotKey = "deleted"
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
	{Key: string(slotTicketView), SelfType: "Ticket", Doc: "`issue view` and `pr view`"},
	{Key: string(slotRepoList), SelfType: "Repo", Doc: "one row of `repo list` and `repo search`"},
	{Key: string(slotRepoListHeader), SelfType: "Listing", Doc: "printed once above `repo list` and `repo search`", IsHeader: true},
	{Key: string(slotRepoView), SelfType: "Repo", Doc: "`repo view`"},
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
	{Key: string(slotAuthStatus), SelfType: "Login", Doc: "`auth status` and one row of `auth list`"},
	{Key: string(slotAuthStatusHeader), SelfType: "Listing", Doc: "printed once above `auth list`", IsHeader: true},
	{Key: string(slotCreated), SelfType: "Write", Doc: "output of create commands"},
	{Key: string(slotChanged), SelfType: "Write", Doc: "output of edit, state, and merge commands"},
	{Key: string(slotDeleted), SelfType: "Write", Doc: "output of delete commands"},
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
		string(slotTicketView): `heading(title) ++ " " ++ id ++ "\n\n"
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
		string(slotRepoView): `heading(if(owner, owner ++ "/" ++ name, name)) ++ "\n"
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
		string(slotAuthStatus): `row(if(current, "*", " "), user, dim(user.did()), label(if(valid, "status success", "status failed"), coalesce(status, method)))`,
		string(slotCreated):    `"Created " ++ coalesce(if(url, link(url)), separate(" ", kind, coalesce(id, name)))`,
		string(slotChanged):    `action.capitalize() ++ " " ++ separate(" ", kind, coalesce(id, name)) ++ if(branch, " into " ++ branch)`,
		string(slotDeleted):    `"Deleted " ++ coalesce(id, name, uri)`,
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
		With(template.NewObjectType("Markdown", "Markdown text shown through the `markdown` template").
			WithDisplay("markdown")).
		With(template.NewObjectType("InlineMarkdown", "one line of Markdown shown through the `markdown_inline` template").
			WithDisplay("markdown_inline")).
		With(template.NewObjectType("Id", "a record key such as 42 or 3mzakfuhe2222").
			WithDisplay("id").
			Field("key", template.StringType(), "the record key without decoration")).
		With(template.NewObjectType("State", "a ticket state").
			WithDisplay("state").
			WithLabelWithText().
			Field("name", template.StringType(), "open, closed, completed, or merged").
			Field("is_open", template.BooleanType(), "true if the ticket is open").
			Field("is_closed", template.BooleanType(), "true if the ticket is closed, completed, or merged")).
		With(template.NewObjectType("Account", "an ATProto account").
			WithDisplay("account").
			Field("name", template.StringType(), "the handle, or the DID if the handle is unknown").
			Field("handle", template.StringType(), "the handle").
			Field("did", template.StringType(), "the DID")).
		With(template.NewObjectType("Label", "a label on a repository or ticket").
			WithDisplay("label").
			Field("name", template.StringType(), "display name").
			Field("key", template.StringType(), "label key").
			Field("color", template.StringType(), "hex color such as #8b5cf6")).
		With(template.NewObjectType("Comment", "a comment on an issue or pull request").
			WithDisplay("comment").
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
		With(template.NewObjectType("Status", "the status of a workflow or pipeline").
			WithDisplay("status").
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

func accountObject(author app.Author) template.Value {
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
		return accountObject(app.Author{DID: raw})
	}
	return accountObject(app.Author{Handle: raw})
}

func labelObjects(labels []app.Label) template.Value {
	vals := make([]template.Value, len(labels))
	for i, lbl := range labels {
		name := lbl.Name
		key := shortRecordKey(lbl.URI)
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

func commentObjects(comments []app.Comment) template.Value {
	vals := make([]template.Value, len(comments))
	for i, c := range comments {
		vals[i] = template.ObjectValue(template.NewObject("Comment", c.Body).
			With("id", template.StringValue(c.Rkey)).
			With("at_uri", template.StringValue(c.URI)).
			With("author", accountObject(c.Author)).
			With("body", template.ObjectValue(template.NewObject("Markdown", c.Body))).
			With("created", template.TimeValue(template.ParseTimestamp(c.CreatedAt))).
			With("reply_to", template.StringValue(shortRecordKey(c.ReplyTo))))
	}
	return template.ListValue(vals)
}

func effectiveWebURL(base string) string {
	if base == "" {
		return app.DefaultWebURL
	}
	if normalized, err := app.ValidateWebURL(base); err == nil {
		return normalized
	}
	return app.DefaultWebURL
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

func itemToTicketValue(item app.Item, headCommit template.CommitID, meta templateMeta) template.Value {
	isPull := meta.isPull || item.SourceBranch != "" || item.TargetBranch != "" || item.RoundCount > 0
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
		With("url", template.StringValue(ticketWebURL(meta.webURL, meta.repo, isPull, item.Rkey))).
		With("kind", template.StringValue(kind)).
		With("is_pull", template.BoolValue(isPull)).
		With("target_branch", template.StringValue(item.TargetBranch)).
		With("source_branch", template.StringValue(item.SourceBranch)).
		With("base", template.CommitValue(template.CommitID{})).
		With("head", template.CommitValue(headCommit)).
		With("round_count", template.IntValue(int64(item.RoundCount))).
		With("pipelines", template.ListValue(nil)).
		With("repo", template.StringValue(meta.repo)).
		With("at_uri", template.StringValue(item.URI)))
}

func viewToTicketValue(view *app.ViewResult, meta templateMeta) template.Value {
	isPull := meta.isPull || view.SourceBranch != "" || view.TargetBranch != "" || view.RoundCount > 0 || view.Head != ""
	kind := "issue"
	if isPull {
		kind = "pull request"
	}
	pipeVals := pipelineValues(view.Pipelines, meta.repo, meta.webURL)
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
		With("url", template.StringValue(ticketWebURL(meta.webURL, meta.repo, isPull, view.Rkey))).
		With("kind", template.StringValue(kind)).
		With("is_pull", template.BoolValue(isPull)).
		With("target_branch", template.StringValue(view.TargetBranch)).
		With("source_branch", template.StringValue(view.SourceBranch)).
		With("base", template.CommitValue(template.NewCommitID(view.Base, 7))).
		With("head", template.CommitValue(template.NewCommitID(view.Head, 7))).
		With("round_count", template.IntValue(int64(view.RoundCount))).
		With("pipelines", template.ListValue(pipeVals)).
		With("repo", template.StringValue(meta.repo)).
		With("at_uri", template.StringValue(view.URI)))
}

func repoItemValue(repo app.RepoItem, readme, webBase string) template.Value {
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
		With("source", template.StringValue(formatRepoSource(repo.Source))).
		With("contribution_policy", template.StringValue(repo.ContributionPolicy)).
		With("private", template.BoolValue(repo.Private)).
		With("stars", template.IntValue(repo.Stars)).
		With("created", template.TimeValue(template.ParseTimestamp(repo.CreatedAt))).
		With("labels", labelObjects(repo.Labels)).
		With("readme", template.ObjectValue(template.NewObject("Markdown", readme))).
		With("url", template.StringValue(repoWebURL(webBase, repo.Author, repo.Name))).
		With("at_uri", template.StringValue(repo.URI)))
}

func collaboratorValue(c app.Collaborator) template.Value {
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

func aggregatePipelineStatus(workflows []app.PipelineWorkflow) (status string, passed int64) {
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

func pipelineValues(pipelines []app.Pipeline, repo, webBase string) []template.Value {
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

func pipelineValue(p app.Pipeline, commit template.CommitID, repo, webBase string) template.Value {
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

//nolint:forbidigo // app.Pipeline.Trigger is an untyped JSON trigger payload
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

func stringItemValue(item app.StringItem) template.Value {
	return template.ObjectValue(template.NewObject("StringItem", item.Filename).
		With("id", idObject(item.Rkey)).
		With("filename", template.StringValue(item.Filename)).
		With("description", template.StringValue(item.Description)).
		With("contents", template.StringValue("")).
		With("author", accountObject(app.Author{})).
		With("created", template.TimeValue(template.ParseTimestamp(item.CreatedAt))).
		With("at_uri", template.StringValue(item.URI)))
}

func stringViewValue(view *app.StringViewResult) template.Value {
	return template.ObjectValue(template.NewObject("StringItem", view.Filename).
		With("id", idObject(view.Rkey)).
		With("filename", template.StringValue(view.Filename)).
		With("description", template.StringValue(view.Description)).
		With("contents", template.StringValue(view.Contents)).
		With("author", accountObject(view.Author)).
		With("created", template.TimeValue(template.ParseTimestamp(view.CreatedAt))).
		With("at_uri", template.StringValue(view.URI)))
}

func sshKeyValue(k app.SSHKeyItem) template.Value {
	return template.ObjectValue(template.NewObject("SSHKey", k.Name).
		With("name", template.StringValue(k.Name)).
		With("key", template.StringValue(k.Key)).
		With("created", template.TimeValue(template.ParseTimestamp(k.CreatedAt))).
		With("at_uri", template.StringValue(k.URI)))
}

func authAccountValue(a app.AuthAccountResult) template.Value {
	return template.ObjectValue(template.NewObject("Login", a.Handle).
		With("current", template.BoolValue(a.Active)).
		With("user", accountObject(app.Author{Handle: a.Handle, DID: a.DID})).
		With("method", template.StringValue(a.Method)).
		With("valid", template.BoolValue(true)).
		With("status", template.StringValue(a.Method)))
}

func authStatusValue(s *app.AuthStatusResult) template.Value {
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
		With("user", accountObject(app.Author{Handle: s.Handle, DID: s.DID})).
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
