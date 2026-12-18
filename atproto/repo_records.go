package atproto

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

	"github.com/alyraffauf/tg/internal/tangledlex"
)

// ATProto wraps an atproto PDS client. The client may be authenticated (from
// AuthManager.APIClient) or a plain public client for read-only queries.
type ATProto struct {
	Client *atclient.APIClient
}

type PutRecordInput struct {
	Repo       string      `json:"repo"`
	Collection string      `json:"collection"`
	Rkey       string      `json:"rkey"`
	Record     any         `json:"record"`
	SwapRecord *syntax.CID `json:"swapRecord,omitempty"`
}

type DeleteRecordInput struct {
	SwapRecord *syntax.CID `json:"swapRecord,omitempty"`
	Repo       string      `json:"repo"`
	Collection string      `json:"collection"`
	Rkey       string      `json:"rkey"`
}

// Blob is the blob reference returned by com.atproto.repo.uploadBlob.
type Blob struct {
	Type     string `json:"$type"`
	Ref      any    `json:"ref"`
	MimeType string `json:"mimeType"`
	Size     int64  `json:"size"`
}

type GetRecordOutput struct {
	URI   string      `json:"uri"`
	CID   *syntax.CID `json:"cid,omitempty"`
	Value any         `json:"value"`
}

// RecordItem is a single record in a listRecords response.
type RecordItem struct {
	URI   string `json:"uri"`
	CID   string `json:"cid,omitempty"`
	Value any    `json:"value"`
}

type ListRecordsOutput struct {
	Records []RecordItem `json:"records"`
	Cursor  *string      `json:"cursor,omitempty"`
}

type ListRecordsOpts struct {
	Limit   int64
	Cursor  string
	Reverse bool
}

// maxRecordPages caps how many pages ListAllRecords will follow, as a
// safety net against a server that never returns an empty cursor.
const maxRecordPages = 1000

// PutRecord writes a record to the PDS, returning its at:// URI and CID.
func (a *ATProto) PutRecord(ctx context.Context, in PutRecordInput) (uri, cid string, err error) {
	if strings.HasPrefix(in.Collection, "org.tangled.") {
		if err := tangledlex.ValidateRecord(in.Collection, in.Record); err != nil {
			return "", "", fmt.Errorf("validate %s record: %w", in.Collection, err)
		}
	}
	var out struct {
		URI string `json:"uri"`
		CID string `json:"cid,omitempty"`
	}
	if err := a.Client.Post(ctx, syntax.NSID("com.atproto.repo.putRecord"), in, &out); err != nil {
		return "", "", fmt.Errorf("put %s/%s record: %w", in.Collection, in.Rkey, err)
	}
	return out.URI, out.CID, nil
}

// DeleteRecord removes a record from the authenticated user's repository.
func (a *ATProto) DeleteRecord(ctx context.Context, in DeleteRecordInput) error {
	if err := a.Client.Post(ctx, syntax.NSID("com.atproto.repo.deleteRecord"), in, nil); err != nil {
		return fmt.Errorf("delete %s/%s record: %w", in.Collection, in.Rkey, err)
	}
	return nil
}

// UploadBlob stores data in the authenticated user's PDS and returns its blob
// reference for embedding in a record.
func (a *ATProto) UploadBlob(ctx context.Context, data []byte, mimeType string) (*Blob, error) {
	req := atclient.NewAPIRequest(http.MethodPost, syntax.NSID("com.atproto.repo.uploadBlob"), bytes.NewReader(data))
	req.Headers.Set("Accept", "application/json")
	req.Headers.Set("Content-Type", mimeType)

	resp, err := a.Client.Do(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("upload blob: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		const maxDiagnosticBytes = 64 << 10
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxDiagnosticBytes+1))
		if readErr != nil {
			return nil, fmt.Errorf("upload blob: PDS returned HTTP %d", resp.StatusCode)
		}
		if len(body) > maxDiagnosticBytes {
			body = append(body[:maxDiagnosticBytes], []byte(" [truncated]")...)
		}
		return nil, fmt.Errorf("upload blob: PDS returned HTTP %d: %s", resp.StatusCode, string(body))
	}

	var out struct {
		Blob Blob `json:"blob"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, fmt.Errorf("decode uploaded blob: %w", err)
	}
	return &out.Blob, nil
}

func (a *ATProto) GetRecord(ctx context.Context, repo, collection, rkey string) (*GetRecordOutput, error) {
	var out GetRecordOutput
	params := map[string]any{
		"repo":       repo,
		"collection": collection,
		"rkey":       rkey,
	}
	if err := a.Client.Get(ctx, syntax.NSID("com.atproto.repo.getRecord"), params, &out); err != nil {
		return nil, fmt.Errorf("get %s/%s record for %q: %w", collection, rkey, repo, err)
	}
	return &out, nil
}

func (a *ATProto) ListRecords(ctx context.Context, repo, collection string, opts ListRecordsOpts) (*ListRecordsOutput, error) {
	params := map[string]any{
		"repo":       repo,
		"collection": collection,
	}
	if opts.Limit > 0 {
		params["limit"] = opts.Limit
	}
	if opts.Cursor != "" {
		params["cursor"] = opts.Cursor
	}
	if opts.Reverse {
		params["reverse"] = true
	}
	var out ListRecordsOutput
	if err := a.Client.Get(ctx, syntax.NSID("com.atproto.repo.listRecords"), params, &out); err != nil {
		return nil, fmt.Errorf("list %s records for %q: %w", collection, repo, err)
	}
	return &out, nil
}

// ListAllRecords fetches every record in collection for repo, following
// pagination cursors until the listing is exhausted. opts.Limit sets the
// page size; opts.Cursor is ignored since pagination always starts from
// the first page.
func (a *ATProto) ListAllRecords(ctx context.Context, repo, collection string, opts ListRecordsOpts) ([]RecordItem, error) {
	var all []RecordItem
	cursor := ""

	for range maxRecordPages {
		opts.Cursor = cursor
		out, err := a.ListRecords(ctx, repo, collection, opts)
		if err != nil {
			return nil, err
		}
		all = append(all, out.Records...)

		if out.Cursor == nil || *out.Cursor == "" {
			return all, nil
		}
		cursor = *out.Cursor
	}

	return nil, fmt.Errorf("exceeded %d pages listing %s records for %q", maxRecordPages, collection, repo)
}

func (a *ATProto) CreateRecord(ctx context.Context, in PutRecordInput) (string, string, error) {
	if strings.HasPrefix(in.Collection, "org.tangled.") {
		if err := tangledlex.ValidateRecord(in.Collection, in.Record); err != nil {
			return "", "", err
		}
	}
	var out struct {
		URI string `json:"uri"`
		CID string `json:"cid"`
	}
	if err := a.Client.Post(ctx, syntax.NSID("com.atproto.repo.createRecord"), in, &out); err != nil {
		return "", "", err
	}
	if out.URI == "" || out.CID == "" {
		return "", "", errors.New("create record accepted without receipt; inspect before retrying")
	}
	return out.URI, out.CID, nil
}

const ServiceAuthTTL = 60 * time.Second

// GetServiceAuth mints a short-lived service-auth JWT scoped to one lexicon
// method on one audience (e.g. a knot's did:web). Present it to that audience
// as a Bearer token.
func (a *ATProto) GetServiceAuth(ctx context.Context, audience, lexiconMethod string) (string, error) {
	var out struct {
		Token string `json:"token"`
	}
	params := map[string]any{
		"aud": audience,
		"exp": time.Now().Add(ServiceAuthTTL).Unix(),
		"lxm": lexiconMethod,
	}
	if err := a.Client.Get(ctx, syntax.NSID("com.atproto.server.getServiceAuth"), params, &out); err != nil {
		return "", fmt.Errorf("get service auth for %q: %w", audience, err)
	}
	if out.Token == "" {
		return "", fmt.Errorf("PDS returned an empty service auth token for %q", audience)
	}
	return out.Token, nil
}

const maxBlobSize = 100 << 20

// ErrBlobTooLarge is returned when a downloaded blob exceeds the configured byte limit.
var ErrBlobTooLarge = errors.New("blob exceeds size limit")

// NewPublic returns an unauthenticated PDS client.
func NewPublic(host string, httpClient *http.Client) *ATProto {
	return &ATProto{Client: &atclient.APIClient{Client: httpClient, Host: host}}
}

// GetBlob downloads a blob from a PDS.
func (a *ATProto) GetBlob(ctx context.Context, did, cid string) ([]byte, error) {
	return a.GetBlobWithLimit(ctx, did, cid, maxBlobSize)
}

// GetBlobWithLimit downloads a blob from a PDS, enforcing limit while reading
// the response body so oversized responses are rejected without full buffering.
func (a *ATProto) GetBlobWithLimit(ctx context.Context, did, cid string, limit int64) ([]byte, error) {
	if limit <= 0 || limit > maxBlobSize {
		limit = maxBlobSize
	}
	request := atclient.NewAPIRequest(http.MethodGet, syntax.NSID("com.atproto.sync.getBlob"), nil)
	request.QueryParams = map[string][]string{"did": {did}, "cid": {cid}}
	response, err := a.Client.Do(ctx, request)
	if err != nil {
		return nil, fmt.Errorf("get blob: %w", err)
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		return nil, &atclient.APIError{
			StatusCode: response.StatusCode,
			Message:    fmt.Sprintf("get blob: PDS returned HTTP %d", response.StatusCode),
		}
	}
	contents, err := io.ReadAll(io.LimitReader(response.Body, limit+1))
	if err != nil {
		return nil, fmt.Errorf("read blob: %w", err)
	}
	if int64(len(contents)) > limit {
		return nil, fmt.Errorf("read blob: %w (%d bytes)", ErrBlobTooLarge, limit)
	}
	return contents, nil
}

// LatestCommit is returned by com.atproto.sync.getLatestCommit.
type LatestCommit struct {
	CID  string
	Rev  string
	Time string
}

// GetLatestCommit calls com.atproto.sync.getLatestCommit for did and parses the
// TID revision into an RFC3339Nano UTC timestamp.
func (a *ATProto) GetLatestCommit(ctx context.Context, did string) (*LatestCommit, error) {
	if _, err := syntax.ParseDID(did); err != nil {
		return nil, fmt.Errorf("invalid DID %q: %w", did, err)
	}
	var out struct {
		CID string `json:"cid"`
		Rev string `json:"rev"`
	}
	if err := a.Client.Get(ctx, syntax.NSID("com.atproto.sync.getLatestCommit"), map[string]any{"did": did}, &out); err != nil {
		return nil, fmt.Errorf("get latest commit for %q: %w", did, err)
	}
	if _, err := syntax.ParseCID(out.CID); err != nil {
		return nil, fmt.Errorf("invalid commit CID %q: %w", out.CID, err)
	}
	tid, err := syntax.ParseTID(out.Rev)
	if err != nil {
		return nil, fmt.Errorf("invalid commit rev %q: %w", out.Rev, err)
	}
	return &LatestCommit{
		CID:  out.CID,
		Rev:  out.Rev,
		Time: tid.Time().UTC().Format(time.RFC3339Nano),
	}, nil
}
