package tangled

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/bluesky-social/indigo/atproto/atclient"
	"github.com/bluesky-social/indigo/atproto/syntax"
)

// GitSignature is a git commit author or committer identity.
type GitSignature struct {
	Name  string `json:"name"`
	Email string `json:"email"`
	When  string `json:"when"`
}

// GitExtraHeader is an extra git commit header (such as Jujutsu's change-id).
type GitExtraHeader struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

// GitCommit is a commit returned by Bobbin or Knot git query endpoints.
type GitCommit struct {
	OID          string           `json:"oid,omitempty"`
	Hash         string           `json:"hash,omitempty"`
	Message      string           `json:"message"`
	Author       GitSignature     `json:"author"`
	Committer    GitSignature     `json:"committer"`
	Parents      []string         `json:"parents,omitempty"`
	ExtraHeaders []GitExtraHeader `json:"extraHeaders,omitempty"`
}

// EffectiveOID returns the commit's hex OID from either oid or hash.
func (c GitCommit) EffectiveOID() string {
	if c.OID != "" {
		return c.OID
	}
	return c.Hash
}

// GitTreeEntry is one entry in a remote directory tree listing.
type GitTreeEntry struct {
	Name       string     `json:"name"`
	Mode       string     `json:"mode"`
	Size       int64      `json:"size"`
	LastCommit *GitCommit `json:"lastCommit,omitempty"`
}

// GitTree is the output of org.tangled.temp.git.getTree / org.tangled.git.getTree.
type GitTree struct {
	Entries    []GitTreeEntry `json:"entries"`
	LastCommit *GitCommit     `json:"lastCommit,omitempty"`
}

// GitCommitList is the output of listCommitsByRef / listCommits.
type GitCommitList struct {
	Commits []GitCommit `json:"commits"`
	Cursor  string      `json:"cursor,omitempty"`
}

// GitBranch is one branch entry from listBranches.
type GitBranch struct {
	Name      string       `json:"name"`
	OID       string       `json:"oid"`
	Message   string       `json:"message,omitempty"`
	Author    GitSignature `json:"author"`
	Committer GitSignature `json:"committer"`
}

// GitBranchList is the output of listBranches.
type GitBranchList struct {
	Branches      []GitBranch `json:"branches"`
	DefaultBranch string      `json:"defaultBranch,omitempty"`
	Total         int         `json:"total,omitempty"`
	Cursor        string      `json:"cursor,omitempty"`
}

// GitTagAnnotation is optional tagger metadata for an annotated git tag.
type GitTagAnnotation struct {
	Tagger  *GitSignature `json:"tagger,omitempty"`
	Message string        `json:"message"`
	OID     string        `json:"oid,omitempty"`
}

// GitTag is one tag entry from org.tangled.temp.git.listTags.
type GitTag struct {
	Name       string             `json:"name"`
	OID        string             `json:"oid"`
	Message    string             `json:"message,omitempty"`
	Author     GitSignature       `json:"author"`
	Annotation *GitTagAnnotation  `json:"annotation,omitempty"`
	Artifacts  []ArtifactListItem `json:"artifacts,omitempty"`
}

// GitTagList is the output of org.tangled.temp.git.listTags.
type GitTagList struct {
	Tags   []GitTag `json:"tags"`
	Total  int      `json:"total,omitempty"`
	Cursor string   `json:"cursor,omitempty"`
}

// GetTree lists a directory tree in a repository via Bobbin's git mirror.
func (t *Tangled) GetTree(ctx context.Context, repoDID, ref, path string) (*GitTree, error) {
	if ref == "" {
		ref = "HEAD"
	}
	params := map[string]any{
		"repo":              repoDID,
		"ref":               ref,
		"includeLastCommit": true,
	}
	if path != "" {
		params["path"] = path
	}
	var out GitTree
	if err := t.Client.Get(ctx, syntax.NSID("org.tangled.temp.git.getTree"), params, &out); err != nil {
		return nil, fmt.Errorf("get tree %q: %w", path, err)
	}
	return &out, nil
}

// ListCommitsByRef lists commits reachable from ref via Bobbin's git mirror.
func (t *Tangled) ListCommitsByRef(ctx context.Context, repoDID, ref, path string, limit int) (*GitCommitList, error) {
	if ref == "" {
		ref = "HEAD"
	}
	if limit <= 0 {
		limit = 20
	}
	params := map[string]any{
		"repo":   repoDID,
		"ranges": []string{ref},
		"limit":  limit,
	}
	if path != "" {
		params["path"] = path
	}
	var out GitCommitList
	if err := t.Client.Get(ctx, syntax.NSID("org.tangled.temp.git.listCommitsByRef"), params, &out); err != nil {
		return nil, fmt.Errorf("list commits for %q: %w", ref, err)
	}
	return &out, nil
}

// ListBranches lists branches in a repository via Bobbin's git mirror.
func (t *Tangled) ListBranches(ctx context.Context, repoDID string, limit int) (*GitBranchList, error) {
	if limit <= 0 {
		limit = 50
	}
	var out GitBranchList
	if err := t.Client.Get(ctx, syntax.NSID("org.tangled.temp.git.listBranches"), map[string]any{
		"repo":  repoDID,
		"limit": limit,
	}, &out); err != nil {
		return nil, fmt.Errorf("list branches: %w", err)
	}
	return &out, nil
}

// ListTags lists one page of git tags in a repository via Bobbin's git mirror.
func (t *Tangled) ListTags(ctx context.Context, repoDID string, limit int, cursor string) (*GitTagList, error) {
	if limit <= 0 {
		limit = 100
	}
	params := map[string]any{
		"repo":  repoDID,
		"limit": limit,
	}
	if cursor != "" {
		params["cursor"] = cursor
	}
	var out GitTagList
	if err := t.Client.Get(ctx, syntax.NSID("org.tangled.temp.git.listTags"), params, &out); err != nil {
		return nil, fmt.Errorf("list tags: %w", err)
	}
	return &out, nil
}

// GetArchive streams a repository archive via Bobbin's git mirror.
// Cross-origin redirects strip authentication headers and refuse HTTPS downgrades.
func (t *Tangled) GetArchive(ctx context.Context, repoDID, ref, format, prefix string) (io.ReadCloser, error) {
	if ref == "" {
		ref = "HEAD"
	}
	if format == "" {
		format = "tar.gz"
	}
	request := atclient.NewAPIRequest(http.MethodGet, syntax.NSID("org.tangled.temp.git.getArchive"), nil)
	request.QueryParams = map[string][]string{
		"repo":   {repoDID},
		"ref":    {ref},
		"format": {format},
		"prefix": {prefix},
	}

	clientCopy := *t.Client
	clientCopy.Client = newArchiveHTTPClient(t.Client.Client)
	response, err := clientCopy.Do(ctx, request)
	if err != nil {
		return nil, fmt.Errorf("get archive: %w", err)
	}
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		defer func() { _ = response.Body.Close() }()
		var body atclient.ErrorBody
		if decodeErr := json.NewDecoder(io.LimitReader(response.Body, 64<<10)).Decode(&body); decodeErr == nil && body.Name != "" {
			return nil, fmt.Errorf("get archive: %w", body.APIError(response.StatusCode))
		}
		return nil, fmt.Errorf("get archive: HTTP %d", response.StatusCode)
	}
	return response.Body, nil
}

func newArchiveHTTPClient(base *http.Client) *http.Client {
	client := &http.Client{}
	if base != nil {
		*client = *base
	}
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return errors.New("stopped after 10 redirects")
		}
		if len(via) > 0 {
			previous := via[len(via)-1]
			if strings.EqualFold(previous.URL.Scheme, "https") && !strings.EqualFold(req.URL.Scheme, "https") {
				return fmt.Errorf("refusing HTTPS downgrade redirect to %s://%s", req.URL.Scheme, req.URL.Host)
			}
			origin := via[0]
			if !strings.EqualFold(origin.URL.Scheme, req.URL.Scheme) || !strings.EqualFold(origin.URL.Host, req.URL.Host) {
				req.Header.Del("Authorization")
				req.Header.Del("X-Tangled-Viewer")
				req.Header.Del("Atproto-Proxy")
			}
		}
		return nil
	}
	return client
}
