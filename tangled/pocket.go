package tangled

import (
	"context"
	"encoding/json"

	"github.com/bluesky-social/indigo/atproto/syntax"
)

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
