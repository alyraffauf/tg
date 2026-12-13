package knot

import (
	"context"
	"errors"
	"net/http"
	"slices"

	"github.com/bluesky-social/indigo/atproto/atclient"
	"github.com/bluesky-social/indigo/atproto/syntax"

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
