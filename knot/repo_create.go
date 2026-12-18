package knot

import (
	"context"
	"fmt"

	"github.com/bluesky-social/indigo/atproto/syntax"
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
