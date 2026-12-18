package knot

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"slices"

	"github.com/bluesky-social/indigo/atproto/atclient"
	"github.com/bluesky-social/indigo/atproto/atdata"
	"github.com/bluesky-social/indigo/atproto/syntax"
	"github.com/ipfs/go-cid"

	"github.com/alyraffauf/tg/atproto"
)

const (
	CapabilityPrivateRepos    = "knot-private-repos"
	CapabilityLink            = "knot-link"
	CapabilitySocialWrites    = "knot-social-writes"
	CapabilityRepoTokenMint   = "knot-repo-token-mint"   //nolint:gosec // knot capability identifier, not a credential
	CapabilityRepoWriteTokens = "knot-repo-write-tokens" //nolint:gosec // knot capability identifier, not a credential
)

type ContactInfo struct {
	Email string `json:"email,omitempty"`
}

type ServiceLinks struct {
	PrivacyPolicy  string `json:"privacyPolicy,omitempty"`
	TermsOfService string `json:"termsOfService,omitempty"`
}

type Description struct {
	DID          string        `json:"did"`
	Version      string        `json:"version,omitempty"`
	Capabilities []string      `json:"capabilities"`
	Contact      *ContactInfo  `json:"contact,omitempty"`
	Links        *ServiceLinks `json:"links,omitempty"`
	Legacy       bool          `json:"-"`
}

// HasCapability reports whether a non-legacy knot advertises capability.
func (d *Description) HasCapability(capability string) bool {
	return d != nil && !d.Legacy && slices.Contains(d.Capabilities, capability)
}

type Receipt struct {
	URI    string `json:"uri"`
	CID    string `json:"cid"`
	Change string `json:"x-tngl-change,omitempty"`
}

func (c *Client) DescribeKnot(ctx context.Context) (*Description, error) {
	var out Description
	err := c.Get(ctx, syntax.NSID("org.tangled.knot.describeKnot"), nil, &out)
	if err != nil {
		var e *atclient.APIError
		if !errors.As(err, &e) || e.StatusCode != http.StatusNotFound || (e.Name != "XRPCNotSupported" && e.Name != "MethodNotFound" && e.Name != "NotFound") {
			return nil, err
		}
		if err = c.Get(ctx, syntax.NSID("sh.tangled.knot.version"), nil, &out); err != nil {
			return nil, err
		}
		out.Legacy = true
	}
	if out.Capabilities == nil {
		return nil, errors.New("knot capability response is missing capabilities")
	}
	return &out, nil
}

func (c *Client) Procedure(ctx context.Context, method string, input, out any) error {
	return c.Post(ctx, syntax.NSID(method), input, out)
}

func (c *Client) GetRecord(ctx context.Context, repo, collection, rkey string) (*atproto.GetRecordOutput, error) {
	var out atproto.GetRecordOutput
	err := c.Get(ctx, syntax.NSID("com.atproto.repo.getRecord"), map[string]any{"repo": repo, "collection": collection, "rkey": rkey}, &out)
	return &out, err
}

// ListRecords lists one page of records from a repository hosted on this knot.
func (c *Client) ListRecords(ctx context.Context, repo, collection string, opts atproto.ListRecordsOpts) (*atproto.ListRecordsOutput, error) {
	return (&atproto.ATProto{Client: c.APIClient}).ListRecords(ctx, repo, collection, opts)
}

// UploadBlob uploads an attachment using the client's repository-scoped service token.
func (c *Client) UploadBlob(ctx context.Context, data []byte, mimeType string) (*atproto.Blob, error) {
	return (&atproto.ATProto{Client: c.APIClient}).UploadBlob(ctx, data, mimeType)
}

// RecordVersion identifies a change, including removals which have no CID.
type RecordVersion struct {
	ChangeID  string `json:"changeId"`
	Editor    string `json:"editor"`
	CreatedAt string `json:"createdAt"`
	CID       string `json:"cid,omitempty"`
}

type RecordVersions struct {
	URI      string          `json:"uri"`
	Versions []RecordVersion `json:"versions"`
	Cursor   string          `json:"cursor,omitempty"`
}

func (c *Client) ListRecordVersions(ctx context.Context, uri, cursor string) (*RecordVersions, error) {
	params := map[string]any{"uri": uri, "order": "desc", "limit": 500}
	if cursor != "" {
		params["cursor"] = cursor
	}
	var page RecordVersions
	if err := c.Get(ctx, syntax.NSID("org.tangled.repo.listRecordVersions"), params, &page); err != nil {
		return nil, err
	}
	if page.URI != uri {
		return nil, errors.New("history returned a different record URI")
	}
	return &page, nil
}

// GetRecordVersion reads one named block from a bounded CAR response and checks
// its content hash before decoding. No repository commit or MST is required.
func (c *Client) GetRecordVersion(ctx context.Context, uri, versionCID string) (json.RawMessage, error) {
	record, err := syntax.ParseATURI(uri)
	if err != nil {
		return nil, err
	}
	expected, err := cid.Decode(versionCID)
	if err != nil {
		return nil, err
	}
	req := atclient.NewAPIRequest("GET", syntax.NSID("com.atproto.sync.getBlocks"), nil)
	req.QueryParams.Set("did", record.Authority().String())
	req.QueryParams.Add("cids", versionCID)
	resp, err := c.Do(ctx, req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("get historical block: HTTP %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, (4<<20)+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > 4<<20 {
		return nil, errors.New("historical CAR exceeds 4 MiB")
	}
	reader := bytes.NewReader(raw)
	// CARv1 starts with a length-delimited header, then length-delimited blocks.
	if _, err := readCARSection(reader); err != nil {
		return nil, fmt.Errorf("CAR header: %w", err)
	}
	for reader.Len() > 0 {
		section, err := readCARSection(reader)
		if err != nil {
			return nil, err
		}
		count, blockCID, err := cid.CidFromBytes(section)
		if err != nil {
			return nil, err
		}
		if !blockCID.Equals(expected) {
			continue
		}
		block := section[count:]
		actual, err := expected.Prefix().Sum(block)
		if err != nil {
			return nil, err
		}
		if !actual.Equals(expected) {
			return nil, errors.New("historical block hash mismatch")
		}
		value, err := atdata.UnmarshalCBOR(block)
		if err != nil {
			return nil, err
		}

		return json.Marshal(value)
	}
	return nil, errors.New("historical block missing from CAR")
}

func readCARSection(reader *bytes.Reader) ([]byte, error) {
	size, err := binary.ReadUvarint(reader)
	if err != nil {
		return nil, err
	}
	remaining := reader.Len()
	if remaining <= 0 || size == 0 || size > math.MaxInt || size > uint64(remaining) {
		return nil, errors.New("invalid CAR section length")
	}
	section := make([]byte, int(size))
	_, err = io.ReadFull(reader, section)
	return section, err
}

// GetLatestCommit calls com.atproto.sync.getLatestCommit on the knot for a repository DID.
func (c *Client) GetLatestCommit(ctx context.Context, did string) (*atproto.LatestCommit, error) {
	return (&atproto.ATProto{Client: c.APIClient}).GetLatestCommit(ctx, did)
}
