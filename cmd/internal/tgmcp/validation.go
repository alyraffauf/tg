package tgmcp

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/alyraffauf/tg/cmd/internal/app"
	"github.com/alyraffauf/tg/cmd/internal/backend"
)

func scoped(ref string) bool {
	ref = strings.ToLower(strings.TrimSpace(ref))
	return strings.HasPrefix(ref, "at://") || strings.HasPrefix(ref, "https://") || strings.HasPrefix(ref, "http://")
}

func (c *call) requireTicket() error {
	if !c.has("rkey") {
		if !c.has("working_directory") {
			return toolError("Provide rkey, or provide an absolute working_directory containing a checkout to infer the current branch's open pull request")
		}
	} else if !c.has("repo") && !scoped(c.str("rkey")) {
		return toolError("Provide repo when rkey is a plain record key, or pass a Tangled URL or at:// URI")
	}
	return nil
}

func checkView(c *call) error {
	if c.has("rkey") && c.has("source_repo") {
		return toolError("source_repo is only used when omitting rkey to infer a fork pull request")
	}
	return c.requireTicket()
}

func checkAssign(c *call) error {
	add, remove := c.list("add"), c.list("remove")
	if c.enabled("clear") && len(remove) > 0 {
		return toolError("Cannot combine clear with remove")
	}
	if !c.enabled("clear") && len(add)+len(remove) == 0 {
		return toolError("Provide add, remove, or clear to update assignees")
	}
	return c.requireTicket()
}

func checkEdit(c *call) error {
	added, removed := c.list("add_labels"), c.list("remove_labels")
	if c.enabled("clear_labels") && len(removed) > 0 {
		return toolError("clear_labels cannot be combined with remove_labels in the same edit")
	}
	var overlap []string
	for _, s := range added {
		if slices.Contains(removed, s) && !slices.Contains(overlap, s) {
			overlap = append(overlap, s)
		}
	}
	if len(overlap) > 0 {
		return toolError("A label cannot be added and removed in the same edit: " + strings.Join(overlap, ", "))
	}
	if !c.has("title") && !c.has("body") && !c.enabled("clear_labels") && len(added)+len(removed)+len(c.list("attachments")) == 0 {
		if c.name == "edit_issue" {
			return toolError("Provide title, body, attachments, or labels to edit an issue")
		}
		return toolError("Provide title, body, attachments, or labels to edit a pull request")
	}
	return c.requireTicket()
}

func checkComment(c *call) error {
	hasBody := strings.TrimSpace(c.str("body")) != ""
	if !hasBody && len(c.list("attachments")) == 0 {
		return toolError("Provide a non-empty body or at least one attachment")
	}
	return c.requireTicket()
}

func checkPin(c *call) error {
	if c.has("commit") && c.enabled("unpin") {
		return toolError("Provide either commit or unpin=true, not both")
	}
	if !c.has("commit") && !c.enabled("unpin") {
		return toolError("Provide commit or unpin=true")
	}
	return nil
}

func checkEditComment(c *call) error {
	if c.has("revision") && c.enabled("unpin") {
		return toolError("revision and unpin cannot be used together")
	}
	if len(c.list("attachments")) == 0 {
		if !c.has("body") && !c.has("revision") && !c.enabled("unpin") {
			return toolError("Provide body, attachments, revision, or unpin=True to edit a comment")
		}
		if c.has("body") && strings.TrimSpace(c.str("body")) == "" {
			return toolError("comment body must not be empty")
		}
	}
	return nil
}

func checkCreatePull(c *call) error {
	if !c.enabled("fill") && !c.has("title") {
		return toolError("Provide title, or set fill=True to populate from the last commit.")
	}
	return nil
}

func checkUpdate(c *call) error {
	if err := c.requireTicket(); err != nil {
		return err
	}
	if !c.has("working_directory") {
		for _, key := range []string{"base", "head"} {
			if c.has(key) && !backend.IsFullCommitSHA(strings.TrimSpace(c.str(key))) {
				return toolErrorf("Provide an absolute working_directory containing a checkout to resolve %s, or pass a full 40- or 64-character commit SHA", key)
			}
		}
	}
	return nil
}

func checkReaction(c *call) error {
	if strings.TrimSpace(c.str("reaction")) == "" {
		return toolError("reaction must not be blank.")
	}
	ticket, comment := c.str("ticket"), c.str("comment")
	subject := cmp.Or(ticket, comment)
	if c.name == "create_reaction" {
		if err := c.validateCreateReaction(subject); err != nil {
			return err
		}
	} else if err := c.validateDeleteReaction(ticket, comment, subject); err != nil {
		return err
	}
	return nil
}

func (c *call) validateCreateReaction(subject string) error {
	if c.has("ticket") == c.has("comment") {
		return toolError("Pass exactly one of ticket or comment.")
	}
	if strings.TrimSpace(subject) == "" {
		return toolError("ticket or comment must not be blank.")
	}
	if !c.has("repo") && !scoped(subject) {
		return toolError("Pass repo when ticket or comment is a bare record key.")
	}
	return nil
}

func (c *call) validateDeleteReaction(ticket, comment, subject string) error {
	if c.has("ticket") && strings.TrimSpace(ticket) == "" {
		return toolError("ticket must not be blank.")
	}
	if c.has("comment") && strings.TrimSpace(comment) == "" {
		return toolError("comment must not be blank.")
	}
	if c.has("ticket") && c.has("comment") {
		return toolError("Pass at most one of ticket or comment.")
	}
	if !c.has("repo") && !scoped(cmp.Or(subject, c.str("reaction"))) {
		return toolError("Pass repo unless deleting by AT-URI or Tangled URL.")
	}
	return nil
}

func checkMerge(c *call) error {
	if c.str("style") == "rebase" && (c.has("message") || c.has("author")) {
		return toolError("message and author are not supported with style='rebase'")
	}
	if err := c.requireTicket(); err != nil {
		return err
	}
	if c.has("message") {
		msg := c.str("message")
		if strings.ContainsRune(msg, '\x00') {
			return toolError("commit message must not contain NUL bytes")
		}
		if len(msg) > app.MaxMergeCommitMessageBytes {
			return fmt.Errorf("commit message exceeds %d bytes", app.MaxMergeCommitMessageBytes)
		}
	}
	if c.has("author") {
		_, err := app.ParseMergeAuthor(c.str("author"))
		return err
	}
	return nil
}
