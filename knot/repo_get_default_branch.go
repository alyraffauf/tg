package knot

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	lexutil "github.com/bluesky-social/indigo/lex/util"
)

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
