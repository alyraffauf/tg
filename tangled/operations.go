package tangled

import (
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
)

const (
	defaultAwaitBudget       = 30 * time.Second
	defaultAwaitInitialDelay = 250 * time.Millisecond
	defaultAwaitMaxDelay     = 2 * time.Second
)

func (t *Tangled) AwaitRecord(ctx context.Context, uri, cid string) error {
	params := map[string]any{"uri": uri}
	if cid != "" {
		params["cid"] = cid
	}
	budget := t.AwaitBudget
	if budget <= 0 {
		budget = defaultAwaitBudget
	}
	delay := t.AwaitInitialDelay
	if delay <= 0 {
		delay = defaultAwaitInitialDelay
	}
	maxDelay := t.AwaitMaxDelay
	if maxDelay <= 0 {
		maxDelay = defaultAwaitMaxDelay
	}
	nowFn := t.AwaitNow
	if nowFn == nil {
		nowFn = time.Now
	}
	sleepFn := t.AwaitSleep
	if sleepFn == nil {
		sleepFn = sleepAwaitContext
	}
	deadline := nowFn().Add(budget)

	for {
		var out struct {
			Status string `json:"status"`
			Detail string `json:"detail"`
		}
		err := t.Client.Get(ctx, syntax.NSID("org.tangled.bobbin.awaitRecord"), params, &out)
		if err == nil {
			if out.Status == "indexed" || out.Status == "deleted" {
				return nil
			}
			return fmt.Errorf("record rejected by Bobbin: %s", out.Detail)
		}
		if ctx.Err() != nil || !isRetryableAwaitError(err) {
			return err
		}
		remaining := deadline.Sub(nowFn())
		if remaining <= 0 {
			return err
		}
		wait := min(delay, remaining)
		if sleepErr := sleepFn(ctx, wait); sleepErr != nil {
			return sleepErr
		}
		delay = min(delay*2, maxDelay)
	}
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
