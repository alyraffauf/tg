package tangled

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/bluesky-social/indigo/atproto/atclient"
	"github.com/bluesky-social/indigo/atproto/syntax"

	"github.com/alyraffauf/tg/atproto"
)

const (
	defaultAwaitBudget       = 30 * time.Second
	defaultAwaitInitialDelay = 250 * time.Millisecond
	defaultAwaitMaxDelay     = 2 * time.Second
)

type awaitPolicy struct {
	budget       time.Duration
	initialDelay time.Duration
	maxDelay     time.Duration
	now          func() time.Time
	sleep        func(context.Context, time.Duration) error
}

func (t *Tangled) awaitPolicy() awaitPolicy {
	policy := awaitPolicy{
		budget:       t.AwaitBudget,
		initialDelay: t.AwaitInitialDelay,
		maxDelay:     t.AwaitMaxDelay,
		now:          t.AwaitNow,
		sleep:        t.AwaitSleep,
	}
	if policy.budget <= 0 {
		policy.budget = defaultAwaitBudget
	}
	if policy.initialDelay <= 0 {
		policy.initialDelay = defaultAwaitInitialDelay
	}
	if policy.maxDelay <= 0 {
		policy.maxDelay = defaultAwaitMaxDelay
	}
	if policy.now == nil {
		policy.now = time.Now
	}
	if policy.sleep == nil {
		policy.sleep = sleepAwaitContext
	}
	return policy
}

func (t *Tangled) AwaitRecord(ctx context.Context, uri, cid string) error {
	params := map[string]any{"uri": uri}
	if cid != "" {
		params["cid"] = cid
	}
	policy := t.awaitPolicy()
	delay := policy.initialDelay
	pollCtx, cancel := context.WithTimeout(ctx, policy.budget)
	defer cancel()
	deadline := policy.now().Add(policy.budget)

	for {
		if err := pollCtx.Err(); err != nil {
			return err
		}
		retryable, err := t.awaitRecordOnce(pollCtx, params, cid)
		if err == nil {
			return nil
		}
		if pollCtx.Err() != nil || !retryable {
			return err
		}
		remaining := deadline.Sub(policy.now())
		if remaining <= 0 {
			return err
		}
		if sleepErr := policy.sleep(pollCtx, min(delay, remaining)); sleepErr != nil {
			return sleepErr
		}
		t.logAwaitRetry(pollCtx, uri, min(delay, remaining), err)
		if deadline.Sub(policy.now()) <= 0 {
			return err
		}
		delay = min(delay*2, policy.maxDelay)
	}
}

func (t *Tangled) logAwaitRetry(ctx context.Context, uri string, delay time.Duration, err error) {
	if t.Logger == nil {
		return
	}
	t.Logger.DebugContext(ctx, "retrying bobbin awaitRecord", "uri", uri, "delay_ms", delay.Milliseconds(), "err", err)
}

func (t *Tangled) awaitRecordOnce(ctx context.Context, params map[string]any, cid string) (bool, error) {
	var out struct {
		Status string `json:"status"`
		Detail string `json:"detail"`
	}
	if err := t.Client.Get(ctx, syntax.NSID("org.tangled.bobbin.awaitRecord"), params, &out); err != nil {
		return isRetryableAwaitError(err), err
	}
	if out.Status == "deleted" || (cid != "" && out.Status == "indexed") {
		return false, nil
	}
	if cid == "" && out.Status == "indexed" {
		return true, errors.New("record is still indexed by Bobbin")
	}
	return false, fmt.Errorf("record rejected by Bobbin: %s", out.Detail)
}

func isRetryableAwaitError(err error) bool {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	if apiErr, ok := errors.AsType[*atclient.APIError](err); ok {
		switch apiErr.StatusCode {
		case http.StatusTooManyRequests, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
			return true
		}
		name := strings.ToLower(strings.TrimSpace(apiErr.Name))
		return name == "notsettled" || name == "overloaded" || name == "ratelimitexceeded"
	}
	// Transient transport/network errors are retryable within the await budget.
	return true
}

func sleepAwaitContext(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (t *Tangled) FormatPatch(ctx context.Context, repo, base, head string) ([]byte, error) {
	req := atclient.NewAPIRequest(http.MethodGet, syntax.NSID("org.tangled.temp.git.formatPatch"), nil)
	req.QueryParams.Set("repo", repo)
	req.QueryParams.Set("from", base)
	req.QueryParams.Set("to", head)
	resp, err := t.Client.Do(ctx, req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		var body atclient.ErrorBody
		if decodeErr := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&body); decodeErr != nil {
			return nil, &atclient.APIError{StatusCode: resp.StatusCode}
		}
		return nil, body.APIError(resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, (100<<20)+1))
	if len(data) > 100<<20 {
		return nil, errors.New("patch exceeds 100 MiB")
	}
	return data, err
}

func (t *Tangled) GetRef(ctx context.Context, repo, ref string) (string, error) {
	var out struct {
		OID string `json:"oid"`
		Ref struct {
			OID string `json:"oid"`
		} `json:"ref"`
	}
	err := t.Client.Get(ctx, syntax.NSID("org.tangled.temp.git.getRef"), map[string]any{"repo": repo, "ref": ref}, &out)
	if err != nil {
		return "", err
	}
	if out.OID == "" {
		out.OID = out.Ref.OID
	}
	if out.OID == "" {
		return "", fmt.Errorf("ref %q response has no commit", ref)
	}
	return out.OID, nil
}

func (t *Tangled) GetMergeBase(ctx context.Context, repos []string, base, head string) (string, error) {
	var out struct {
		Commit string `json:"commit"`
	}
	err := t.Client.Get(ctx, syntax.NSID("org.tangled.temp.git.getMergeBase"), map[string]any{
		"repos": repos,
		"base":  base,
		"head":  head,
	}, &out)
	if err != nil {
		return "", err
	}
	if out.Commit == "" {
		return "", errors.New("merge base response has no commit")
	}
	return out.Commit, nil
}

func (t *Tangled) Merge(ctx context.Context, token string, input any) error {
	client := *t.Client
	client.Auth = serviceBearer(token)
	return client.Post(ctx, syntax.NSID("org.tangled.temp.git.mergeCommit"), input, nil)
}

type serviceBearer string

func (b serviceBearer) DoWithAuth(c *http.Client, r *http.Request, _ syntax.NSID) (*http.Response, error) {
	r.Header.Set("Authorization", "Bearer "+string(b))
	return c.Do(r) //nolint:gosec // appview host URL is configured by the caller
}

// DefaultPocketDID is the default service DID for Tangled's Pocket store.
const DefaultPocketDID = "did:web:tangled.org"

// DefaultPocketAudience is the service-auth audience for Pocket RPC calls.
const DefaultPocketAudience = DefaultPocketDID + "#tangled_pocket"

// PocketRecord is the response payload from com.bad-example.pocket.getRecord.
type PocketRecord struct {
	Value json.RawMessage `json:"value"`
}

// GetPocketRecord reads a private record from the caller's Pocket via Bobbin.
func (t *Tangled) GetPocketRecord(ctx context.Context, token, collection, rkey string) (*PocketRecord, error) {
	client := *t.Client
	client.Auth = serviceBearer(token)
	var out PocketRecord
	params := map[string]any{"collection": collection, "rkey": rkey}
	if err := client.Get(ctx, syntax.NSID("com.bad-example.pocket.getRecord"), params, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// PutPocketRecord creates or replaces a private record in the caller's Pocket via Bobbin.
func (t *Tangled) PutPocketRecord(ctx context.Context, token, collection, rkey string, record any) error {
	client := *t.Client
	client.Auth = serviceBearer(token)
	input := map[string]any{"collection": collection, "rkey": rkey, "record": record}
	return client.Post(ctx, syntax.NSID("com.bad-example.pocket.putRecord"), input, nil)
}

// DeletePocketRecord removes a private record from the caller's Pocket via Bobbin.
func (t *Tangled) DeletePocketRecord(ctx context.Context, token, collection, rkey string) error {
	client := *t.Client
	client.Auth = serviceBearer(token)
	input := map[string]any{"collection": collection, "rkey": rkey}
	return client.Post(ctx, syntax.NSID("com.bad-example.pocket.deleteRecord"), input, nil)
}

const (
	FeedCommentCollection     = "org.tangled.feed.comment"
	FeedReactionCollection    = "org.tangled.feed.reaction"
	RefsCollection            = "org.tangled.git.refs"
	IssueCollection           = "org.tangled.track.ticket"
	PullCollection            = IssueCollection
	PatchCollection           = "org.tangled.review.patch"
	ArtifactCollection        = "org.tangled.repo.artifact"
	StringCollection          = "org.tangled.snippet.string"
	SSHKeyCollection          = "org.tangled.key.sshKey"
	RepoCollection            = "org.tangled.repo.manifest"
	DeclarationCollection     = "org.tangled.repo.declaration"
	AttestationCollection     = "org.tangled.graph.attestation"
	CollaboratorCollection    = "org.tangled.graph.collaborator"
	LabelDefinitionCollection = "org.tangled.label.definition"
	ActorProfileCollection    = "org.tangled.actor.profile"

	GitOIDType = "org.tangled.git.oid"

	// LabelTokenType is the only tangledLabels union member tg understands.
	LabelTokenType = "org.tangled.label.defs#labelToken" //nolint:gosec // lexicon type identifier, not a credential

	ImageEmbedType = "org.tangled.markup.embed.image"
	VideoEmbedType = "org.tangled.markup.embed.video"
)

type Markdown struct {
	Type  string       `json:"$type"`
	Text  string       `json:"text"`
	Blobs []MediaEmbed `json:"blobs,omitempty"`
}

// MediaEmbed is a union member in org.tangled.markup.markdown#main.blobs,
// holding either an image or an MP4 video blob.
type MediaEmbed struct {
	Type  string        `json:"$type"`
	Image *atproto.Blob `json:"image,omitempty"`
	Video *atproto.Blob `json:"video,omitempty"`
}

type Ticket struct {
	Assignees    []string  `json:"assignees,omitempty"`
	Type         string    `json:"$type"`
	Title        Markdown  `json:"title"`
	Body         *Markdown `json:"body,omitempty"`
	State        string    `json:"state"`
	TargetBranch string    `json:"targetBranch,omitempty"`
	// TangledLabels are repository label applications, not ATProto self-labels.
	TangledLabels []LabelToken `json:"tangledLabels,omitempty"`
	CreatedAt     string       `json:"createdAt"`
}

// LabelToken applies a label definition to a ticket. Key is the record key of
// an org.tangled.label.definition in the ticket's repository.
type LabelToken struct {
	Type string `json:"$type"`
	Key  string `json:"key"`
}

// UnmarshalJSON accepts historical knot tickets whose title predates inline markup.
// Marshaling always uses the current structured title.
func (t *Ticket) UnmarshalJSON(data []byte) error {
	type ticketFields Ticket
	var fields ticketFields
	var wire struct {
		*ticketFields

		Title json.RawMessage `json:"title"`
	}
	wire.ticketFields = &fields
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	wire.Title = bytes.TrimSpace(wire.Title)
	var text string
	if len(wire.Title) > 0 && wire.Title[0] == '"' {
		if err := json.Unmarshal(wire.Title, &text); err != nil {
			return err
		}
		fields.Title = Markdown{Type: "org.tangled.markup.markdown#inline", Text: text}
	} else if len(wire.Title) > 0 {
		if err := json.Unmarshal(wire.Title, &fields.Title); err != nil {
			return err
		}
	}
	*t = Ticket(fields)
	return nil
}

// ManifestSource describes the upstream repository a Tangled repository was
// forked or imported from.
type ManifestSource struct {
	Type string `json:"$type"`
	DID  string `json:"did,omitempty"`
	URI  string `json:"uri,omitempty"`
}

type Manifest struct {
	Type        string `json:"$type"`
	Declaration struct {
		Owner string `json:"owner"`
		Name  string `json:"name"`
	} `json:"declaration"`
	Description        *string         `json:"description,omitempty"`
	Website            *string         `json:"website,omitempty"`
	Spindle            *string         `json:"spindle,omitempty"`
	Topics             []string        `json:"topics,omitempty"`
	Source             *ManifestSource `json:"source,omitempty"`
	Visibility         string          `json:"visibility,omitempty"`
	ContributionPolicy string          `json:"contributionPolicy,omitempty"`
	CreatedAt          string          `json:"createdAt"`
}

type Patch struct {
	URI   string `json:"uri"`
	CID   string `json:"cid"`
	Value struct {
		Ticket string `json:"ticket"`
		Base   struct {
			OID string `json:"oid"`
		} `json:"base"`
		Head struct {
			OID string `json:"oid"`
		} `json:"head"`
		Source *struct {
			Repo   string `json:"repo"`
			Branch string `json:"branch"`
		} `json:"source,omitempty"`
		Editor    string `json:"x-tngl-editor,omitempty"`
		CreatedAt string `json:"createdAt"`
	} `json:"value"`
}

// GitOID identifies a git commit or tag object in an org.tangled.git.oid union.
type GitOID struct {
	Type string `json:"$type"`
	OID  string `json:"oid"`
}

// Artifact is an org.tangled.repo.artifact record attached to a git object.
type Artifact struct {
	Type      string        `json:"$type"`
	Subject   GitOID        `json:"subject"`
	Name      string        `json:"name"`
	Artifact  *atproto.Blob `json:"artifact"`
	CreatedAt string        `json:"createdAt"`
	Editor    string        `json:"x-tngl-editor,omitempty"`
}
