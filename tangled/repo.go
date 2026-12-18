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

// RepoMetadata is normalized repository metadata, independent of record storage.
type RepoMetadata struct {
	Name        *string
	Knot        string
	RepoDid     *string
	Spindle     *string
	Description *string
	Website     *string
	Topics      []string
	CreatedAt   string
}

type Repo struct {
	URI            string       `json:"uri"`
	CID            string       `json:"cid"`
	OwnerDID       string       `json:"ownerDid"`
	DeclarationURI string       `json:"declarationUri"`
	GitURL         string       `json:"gitUrl"`
	RecordURL      string       `json:"recordUrl"`
	DefaultBranch  string       `json:"defaultBranch"`
	Value          RepoMetadata `json:"value"`
	Manifest       Manifest     `json:"manifest"`
}

// IsPrivate reports whether the repository manifest marks it private.
func (r *Repo) IsPrivate() bool {
	return r != nil && r.Manifest.Visibility == "private"
}

func (r *Repo) UnmarshalJSON(data []byte) error {
	var wire struct {
		URI           string   `json:"uri"`
		CID           string   `json:"cid"`
		Value         Manifest `json:"value"`
		Knot          string   `json:"knot"`
		DefaultBranch string   `json:"defaultBranch"`
		Git           *struct {
			DefaultBranch string `json:"defaultBranch"`
		} `json:"git"`
	}
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	uri, err := syntax.ParseATURI(wire.URI)
	if err != nil || uri.Collection().String() != RepoCollection || uri.RecordKey().String() != "self" || wire.Value.Type != RepoCollection {
		return fmt.Errorf("invalid repository manifest %q", wire.URI)
	}
	if _, err := syntax.ParseDID(uri.Authority().String()); err != nil {
		return err
	}
	if _, err := syntax.ParseDID(wire.Value.Declaration.Owner); err != nil {
		return fmt.Errorf("invalid manifest owner: %w", err)
	}
	if _, err := syntax.ParseRecordKey(wire.Value.Declaration.Name); err != nil {
		return fmt.Errorf("invalid manifest name: %w", err)
	}
	did := uri.Authority().String()
	*r = Repo{URI: wire.URI, CID: wire.CID, OwnerDID: wire.Value.Declaration.Owner, Manifest: wire.Value, DefaultBranch: wire.DefaultBranch}
	if wire.Git != nil {
		r.DefaultBranch = wire.Git.DefaultBranch
	}
	r.DeclarationURI = "at://" + r.OwnerDID + "/" + DeclarationCollection + "/" + strings.ToLower(wire.Value.Declaration.Name)
	r.Value = RepoMetadata{Name: &r.Manifest.Declaration.Name, Knot: wire.Knot, RepoDid: &did, Description: wire.Value.Description, Website: wire.Value.Website, Spindle: wire.Value.Spindle, Topics: wire.Value.Topics, CreatedAt: wire.Value.CreatedAt}
	return nil
}

// GetRepo resolves an owner's declaration by its name through Bobbin.
func (t *Tangled) GetRepo(ctx context.Context, reference string) (*Repo, error) {
	uri, err := syntax.ParseATURI(reference)
	if err != nil {
		return nil, err
	}
	params := map[string]any{"owner": uri.Authority().String(), "name": uri.RecordKey().String()}
	if uri.Collection().String() == RepoCollection {
		return t.GetRepoByDID(ctx, uri.Authority().String())
	}
	var result Repo
	if err := t.Client.Get(ctx, syntax.NSID("org.tangled.temp.repo.getRepoByName"), params, &result); err != nil {
		return nil, fmt.Errorf("resolve repository %q: %w", reference, err)
	}
	return &result, nil
}

func (t *Tangled) GetRepoByDID(ctx context.Context, did string) (*Repo, error) {
	var result Repo
	if err := t.Client.Get(ctx, syntax.NSID("org.tangled.repo.getRepoByRepoDid"), map[string]any{"repoDid": did}, &result); err != nil {
		return nil, fmt.Errorf("get repository %q: %w", did, err)
	}
	return &result, nil
}

// Collaborator is one collaborator grant returned by org.tangled.repo.listCollaborators.
type Collaborator struct {
	URI            string `json:"uri,omitempty"`
	CID            string `json:"cid,omitempty"`
	Subject        string `json:"subject"`
	AddedBy        string `json:"addedBy"`
	CreatedAt      string `json:"createdAt"`
	VerifiedAt     string `json:"verifiedAt,omitempty"`
	EffectiveSince string `json:"effectiveSince"`
}

// CollaboratorList is the full set of collaborators for a repository.
type CollaboratorList struct {
	Items    []Collaborator  `json:"items"`
	Total    *int64          `json:"total,omitempty"`
	Warnings []RecordWarning `json:"warnings,omitempty"`
}

// ListCollaborators follows every page of org.tangled.repo.listCollaborators
// for repoDID, skipping malformed rows as warnings.
func (t *Tangled) ListCollaborators(ctx context.Context, repoDID string) (*CollaboratorList, error) {
	var warnings []RecordWarning
	var total *int64
	items, err := fetchAllPages(ctx, 0, func(ctx context.Context, cursor string) ([]Collaborator, *string, error) {
		params := map[string]any{"subject": repoDID, "limit": int64(100)}
		if cursor != "" {
			params["cursor"] = cursor
		}
		var page struct {
			Items  []json.RawMessage `json:"items"`
			Cursor *string           `json:"cursor"`
			Total  *int64            `json:"total"`
		}
		if err := t.Client.Get(ctx, syntax.NSID("org.tangled.repo.listCollaborators"), params, &page); err != nil {
			return nil, nil, err
		}
		if total == nil && page.Total != nil {
			v := *page.Total
			total = &v
		}
		decoded, pageWarnings := decodeCollaboratorPage(page.Items)
		warnings = append(warnings, pageWarnings...)
		return decoded, page.Cursor, nil
	})
	if err != nil {
		return nil, fmt.Errorf("list collaborators for %q: %w", repoDID, err)
	}
	return &CollaboratorList{Items: items, Total: total, Warnings: warnings}, nil
}

func decodeCollaboratorPage(rawItems []json.RawMessage) ([]Collaborator, []RecordWarning) {
	decoded := make([]Collaborator, 0, len(rawItems))
	var warnings []RecordWarning
	for _, raw := range rawItems {
		var item Collaborator
		if err := json.Unmarshal(raw, &item); err != nil {
			warnings = append(warnings, RecordWarning{Error: fmt.Sprintf("decode collaborator: %v", err)})
			continue
		}
		if err := validateCollaborator(item); err != nil {
			warnings = append(warnings, RecordWarning{URI: item.URI, Error: err.Error()})
			continue
		}
		decoded = append(decoded, item)
	}
	return decoded, warnings
}

func validateCollaborator(item Collaborator) error {
	if _, err := syntax.ParseDID(item.Subject); err != nil {
		return fmt.Errorf("invalid collaborator subject %q: %w", item.Subject, err)
	}
	if _, err := syntax.ParseDID(item.AddedBy); err != nil {
		return fmt.Errorf("invalid collaborator addedBy %q: %w", item.AddedBy, err)
	}
	if _, err := syntax.ParseDatetime(item.CreatedAt); err != nil {
		return fmt.Errorf("invalid collaborator createdAt %q: %w", item.CreatedAt, err)
	}
	if _, err := syntax.ParseDatetime(item.EffectiveSince); err != nil {
		return fmt.Errorf("invalid collaborator effectiveSince %q: %w", item.EffectiveSince, err)
	}
	if item.VerifiedAt != "" {
		if _, err := syntax.ParseDatetime(item.VerifiedAt); err != nil {
			return fmt.Errorf("invalid collaborator verifiedAt %q: %w", item.VerifiedAt, err)
		}
	}
	return nil
}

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

const maxBlobSize = 10 << 20

func (t *Tangled) GetBlob(ctx context.Context, repoDID, path string) ([]byte, error) {
	return t.GetBlobAt(ctx, repoDID, "", path)
}

func (t *Tangled) GetBlobAt(ctx context.Context, repoDID, ref, path string) ([]byte, error) {
	request := atclient.NewAPIRequest(http.MethodGet, syntax.NSID("org.tangled.temp.git.getBlob"), nil)
	request.QueryParams = map[string][]string{"repo": {repoDID}, "path": {path}}
	if ref != "" {
		request.QueryParams["ref"] = []string{ref}
	}

	response, err := t.Client.Do(ctx, request)
	if err != nil {
		return nil, fmt.Errorf("get blob %q: %w", path, err)
	}
	defer func() { _ = response.Body.Close() }()

	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		var body atclient.ErrorBody
		if decodeErr := json.NewDecoder(response.Body).Decode(&body); decodeErr == nil && body.Name != "" {
			return nil, fmt.Errorf("get blob %q: %w", path, body.APIError(response.StatusCode))
		}
		return nil, fmt.Errorf("get blob %q: HTTP %d", path, response.StatusCode)
	}

	contents, err := io.ReadAll(io.LimitReader(response.Body, maxBlobSize+1))
	if err != nil {
		return nil, fmt.Errorf("read blob %q: %w", path, err)
	}
	if int64(len(contents)) > maxBlobSize {
		return nil, fmt.Errorf("read blob %q: response exceeds %d bytes", path, maxBlobSize)
	}
	return contents, nil
}

// IsNotFound reports whether err is an appview 404.
func IsNotFound(err error) bool {
	var apiErr *atclient.APIError
	return errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusNotFound
}

// ArtifactListItem is one item in an org.tangled.repo.listArtifacts response.
type ArtifactListItem struct {
	URI   string          `json:"uri"`
	CID   string          `json:"cid,omitempty"`
	Value json.RawMessage `json:"value"`
}

// ArtifactList is a collection of release artifact records returned by Bobbin.
type ArtifactList struct {
	Items    []ArtifactListItem `json:"items"`
	Cursor   *string            `json:"cursor,omitempty"`
	Total    *int64             `json:"total,omitempty"`
	Warnings []RecordWarning    `json:"warnings,omitempty"`
}

// ArtifactListOpts configures org.tangled.repo.listArtifacts pagination and order.
type ArtifactListOpts struct {
	Limit    int64  // page size: 1-1000, default 50
	MaxItems int64  // maximum results to return; zero returns every item
	Order    string // "asc" or "desc"
}

func (o ArtifactListOpts) limit() int64 {
	limit := int64(50)
	if o.Limit > 0 {
		limit = o.Limit
	}
	if o.MaxItems > 0 && o.MaxItems < limit {
		return o.MaxItems
	}
	return limit
}

// ListArtifacts lists release artifacts for a repository DID via Bobbin.
func (t *Tangled) ListArtifacts(ctx context.Context, subject string, opts ArtifactListOpts) (*ArtifactList, error) {
	var total *int64
	items, err := fetchAllPages(ctx, opts.MaxItems, func(ctx context.Context, cursor string) ([]ArtifactListItem, *string, error) {
		params := map[string]any{
			"subject": subject,
			"limit":   opts.limit(),
		}
		if opts.Order != "" {
			params["order"] = opts.Order
		}
		if cursor != "" {
			params["cursor"] = cursor
		}
		var page ArtifactList
		if err := t.Client.Get(ctx, syntax.NSID("org.tangled.repo.listArtifacts"), params, &page); err != nil {
			return nil, nil, fmt.Errorf("list artifacts for %q: %w", subject, err)
		}
		if total == nil && page.Total != nil {
			value := *page.Total
			total = &value
		}
		return page.Items, page.Cursor, nil
	})
	if err != nil {
		return nil, err
	}
	return &ArtifactList{Items: items, Total: total}, nil
}
