package knot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/bluesky-social/indigo/atproto/syntax"
	lexutil "github.com/bluesky-social/indigo/lex/util"
)

type CreateRepoInput struct {
	Name           string   `json:"name"`
	Source         string   `json:"-"`
	ExternalSource string   `json:"-"`
	Description    string   `json:"description,omitempty"`
	Website        string   `json:"website,omitempty"`
	Topics         []string `json:"topics,omitempty"`
	DefaultBranch  string   `json:"defaultBranch,omitempty"`
	Spindle        string   `json:"spindle,omitempty"`
	Private        bool     `json:"private,omitempty"`
}

func (c *Client) CreateRepo(ctx context.Context, in CreateRepoInput) (string, error) {
	input := map[string]any{"name": in.Name}
	if in.ExternalSource != "" {
		input["source"] = map[string]string{"$type": "org.tangled.repo.defs#sourceExternal", "uri": in.ExternalSource}
	} else if in.Source != "" {
		input["source"] = map[string]string{"$type": "org.tangled.repo.defs#sourceTangled", "did": in.Source}
	}
	if in.Description != "" {
		input["description"] = in.Description
	}
	if in.Website != "" {
		input["website"] = in.Website
	}
	if len(in.Topics) > 0 {
		input["topics"] = in.Topics
	}
	if in.DefaultBranch != "" {
		input["defaultBranch"] = in.DefaultBranch
	}
	if in.Spindle != "" {
		input["spindle"] = in.Spindle
	}
	if in.Private {
		input["private"] = true
	}
	var out struct {
		DID string `json:"did"`
	}
	if err := c.Post(ctx, syntax.NSID("org.tangled.repo.createRepo"), input, &out); err != nil {
		return "", err
	}
	if _, err := syntax.ParseDID(out.DID); err != nil {
		return "", fmt.Errorf("knot returned no valid repository DID: %w", err)
	}
	return out.DID, nil
}

// DeleteRepoInput is the argument to org.tangled.repo.deleteRepo.
type DeleteRepoInput struct {
	Repo string `json:"repo"` // repository DID
}

// DeleteRepo removes a repository from the knot.
func (c *Client) DeleteRepo(ctx context.Context, input DeleteRepoInput) error {
	if err := c.Post(ctx, syntax.NSID("org.tangled.repo.deleteRepo"), input, nil); err != nil {
		return fmt.Errorf("delete repo on knot: %w", err)
	}
	return nil
}

type ImportStatus struct {
	Status string `json:"status,omitempty"`
	Reason string `json:"reason,omitempty"`
}

func (c *Client) GetImportStatus(ctx context.Context, repo string) (*ImportStatus, error) {
	var out ImportStatus
	if err := c.Get(ctx, syntax.NSID("org.tangled.repo.getImportStatus"), map[string]any{"repo": repo}, &out); err != nil {
		return nil, err
	}
	switch out.Status {
	case "", "fetching", "present", "partial", "failed":
	default:
		return nil, fmt.Errorf("unknown import status %q", out.Status)
	}
	return &out, nil
}

type DefaultBranch struct {
	Name string `json:"name"`
	Hash string `json:"hash"`
}

// GitRefs holds a repository's default branch name and its advertised refs
// snapshot from org.tangled.git.refs.
type GitRefs struct {
	DefaultBranch string
	Refs          map[string]string
}

// BranchHash returns the commit OID for branch under refs/heads/.
func (r *GitRefs) BranchHash(branch string) (string, bool) {
	if r == nil || branch == "" {
		return "", false
	}
	hash, found := r.Refs["refs/heads/"+branch]
	return hash, found && hash != ""
}

// GetGitRefs reads the org.tangled.git.refs record for repo from the Knot.
func (c *Client) GetGitRefs(ctx context.Context, repo string) (*GitRefs, error) {
	record, err := c.GetRecord(ctx, repo, "org.tangled.git.refs", "self")
	if err != nil {
		return nil, err
	}
	var refs struct {
		DefaultBranch string           `json:"defaultBranch"`
		Refs          lexutil.LexBytes `json:"refs"`
	}
	data, err := json.Marshal(record.Value)
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(data, &refs); err != nil {
		return nil, err
	}
	if refs.DefaultBranch == "" || refs.Refs == nil {
		return nil, errors.New("git refs record omitted its default branch or refs bytes")
	}
	parsed := make(map[string]string)
	for line := range strings.SplitSeq(string(refs.Refs), "\n") {
		line = strings.TrimRight(line, "\r")
		oid, ref, found := strings.Cut(line, " ")
		if found && oid != "" && ref != "" {
			parsed[ref] = oid
		}
	}
	return &GitRefs{DefaultBranch: refs.DefaultBranch, Refs: parsed}, nil
}

func (c *Client) GetDefaultBranch(ctx context.Context, repo string) (*DefaultBranch, error) {
	refs, err := c.GetGitRefs(ctx, repo)
	if err != nil {
		return nil, err
	}
	hash, _ := refs.BranchHash(refs.DefaultBranch)
	return &DefaultBranch{Name: refs.DefaultBranch, Hash: hash}, nil
}

// SetDefaultBranchInput is the argument to org.tangled.git.setDefaultBranch.
type SetDefaultBranchInput struct {
	Repo          string `json:"repo"` // repository DID
	DefaultBranch string `json:"branch"`
}

// SetDefaultBranch repoints the default branch (bare repo HEAD) on the knot.
func (c *Client) SetDefaultBranch(ctx context.Context, input SetDefaultBranchInput) error {
	if err := c.Post(ctx, syntax.NSID("org.tangled.git.setDefaultBranch"), input, nil); err != nil {
		return fmt.Errorf("set default branch to %q: %w", input.DefaultBranch, err)
	}
	return nil
}
