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
