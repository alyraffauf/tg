package app

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/bluesky-social/indigo/atproto/atclient"
	"github.com/bluesky-social/indigo/atproto/syntax"

	"github.com/alyraffauf/tg/atproto"
	"github.com/alyraffauf/tg/knot"
	"github.com/alyraffauf/tg/tangled"
)

const testSecondCID = "bafyreihdwdcefgh4dqkjv67uzcmw7ojee6xedzdetojuzjevtenxquvyku"

func secondCIDPointer() *syntax.CID {
	cid := syntax.CID(testSecondCID)
	return &cid
}

type scriptedKnot struct {
	*testKnot

	handler func(ctx context.Context, method string, input, out any) error
}

func (k *scriptedKnot) Procedure(ctx context.Context, method string, input, out any) error {
	if k.handler != nil {
		return k.handler(ctx, method, input, out)
	}
	return k.testKnot.Procedure(ctx, method, input, out)
}

type scriptedPDS struct {
	*testPDS

	authHandler func(ctx context.Context, audience, method string) (string, error)
	putHandler  func(ctx context.Context, input atproto.PutRecordInput) (string, string, error)
}

func (p *scriptedPDS) GetServiceAuth(ctx context.Context, audience, method string) (string, error) {
	if p.authHandler != nil {
		return p.authHandler(ctx, audience, method)
	}
	return p.testPDS.GetServiceAuth(ctx, audience, method)
}

func (p *scriptedPDS) PutRecord(ctx context.Context, input atproto.PutRecordInput) (string, string, error) {
	if p.putHandler != nil {
		return p.putHandler(ctx, input)
	}
	return p.testPDS.PutRecord(ctx, input)
}

type scriptedAppview struct {
	testAppview

	mergeHandler func(ctx context.Context, token string, input any) error
	putPocket    func(ctx context.Context, token, collection, rkey string, record any) error
}

func (a *scriptedAppview) Merge(ctx context.Context, token string, input any) error {
	if a.mergeHandler != nil {
		return a.mergeHandler(ctx, token, input)
	}
	return a.testAppview.Merge(ctx, token, input)
}

func (a *scriptedAppview) PutPocketRecord(ctx context.Context, token, collection, rkey string, record any) error {
	if a.putPocket != nil {
		return a.putPocket(ctx, token, collection, rkey, record)
	}
	return a.testAppview.PutPocketRecord(ctx, token, collection, rkey, record)
}

type httpProcedureKnot struct {
	*testKnot

	client *atclient.APIClient
}

func (k *httpProcedureKnot) Procedure(ctx context.Context, method string, input, out any) error {
	return k.client.Post(ctx, syntax.NSID(method), input, out)
}

func TestValidateWritePolicyBounds(t *testing.T) {
	valid := DefaultWritePolicy()
	if err := ValidateWritePolicy(valid); err != nil {
		t.Fatalf("DefaultWritePolicy() invalid: %v", err)
	}

	for _, tc := range []struct {
		name   string
		mutate func(*WritePolicy)
	}{
		{"zero retries", func(p *WritePolicy) { p.Attempts = 0 }},
		{"negative retries", func(p *WritePolicy) { p.Attempts = -1 }},
		{"excessive retries", func(p *WritePolicy) { p.Attempts = MaxWriteAttempts + 1 }},
		{"unknown backoff", func(p *WritePolicy) { p.Backoff = "linear" }},
		{"negative retry delay", func(p *WritePolicy) { p.RetryDelay = -time.Millisecond }},
		{"excessive retry delay", func(p *WritePolicy) { p.RetryDelay = MaxWriteRetryDelay + time.Millisecond }},
		{"negative max backoff", func(p *WritePolicy) { p.MaxBackoff = -time.Second }},
		{"negative max wait", func(p *WritePolicy) { p.MaxWait = -time.Second }},
		{"unknown on-attest-failure", func(p *WritePolicy) { p.OnAttestFailure = "ignore" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			policy := DefaultWritePolicy()
			tc.mutate(&policy)
			if err := ValidateWritePolicy(policy); err == nil {
				t.Fatalf("ValidateWritePolicy(%+v) = nil, want error", policy)
			}
		})
	}
}

func TestWriteBackoffSchedules(t *testing.T) {
	service := &Service{
		writeRandFloat: func() float64 { return 1.0 }, // upper edge of [delay/2, delay]
	}

	nonePolicy := WritePolicy{Attempts: 4, Backoff: BackoffNone, RetryDelay: 250 * time.Millisecond, MaxBackoff: 8 * time.Second, MaxWait: 30 * time.Second, OnAttestFailure: OnAttestFailureDefer}
	if got := service.computedBackoff(nonePolicy, 0); got != 0 {
		t.Fatalf("none backoff = %v, want 0", got)
	}

	constPolicy := nonePolicy
	constPolicy.Backoff = BackoffConstant
	for i := range 3 {
		if got := service.computedBackoff(constPolicy, i); got != 250*time.Millisecond {
			t.Fatalf("constant backoff[%d] = %v, want 250ms", i, got)
		}
	}

	expPolicy := nonePolicy
	expPolicy.Backoff = BackoffExponential
	expPolicy.MaxBackoff = time.Second
	wantFull := []time.Duration{250 * time.Millisecond, 500 * time.Millisecond, time.Second, time.Second}
	for i, want := range wantFull {
		if got := service.computedBackoff(expPolicy, i); got != want {
			t.Fatalf("exponential backoff[%d] (jitter=1.0) = %v, want %v", i, got, want)
		}
	}

	service.writeRandFloat = func() float64 { return 0.0 } // lower edge of [delay/2, delay]
	wantHalf := []time.Duration{125 * time.Millisecond, 250 * time.Millisecond, 500 * time.Millisecond, 500 * time.Millisecond}
	for i, want := range wantHalf {
		if got := service.computedBackoff(expPolicy, i); got != want {
			t.Fatalf("exponential backoff[%d] (jitter=0.0) = %v, want %v", i, got, want)
		}
	}
}

func TestCreateIssueRetriesSafeFailuresAndHonorsBackoff(t *testing.T) {
	for _, tc := range []struct {
		name     string
		firstErr error
	}{
		{"429 rate limited", &atclient.APIError{StatusCode: http.StatusTooManyRequests, Name: "RateLimitExceeded"}},
		{"503 overloaded", &atclient.APIError{StatusCode: http.StatusServiceUnavailable, Name: "Overloaded"}},
		{"dial refused before send", &net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			service, _, origin := migrationService(t)
			var waits []time.Duration
			service.writeSleep = func(_ context.Context, d time.Duration) error {
				waits = append(waits, d)
				return nil
			}
			if err := service.SetWritePolicy(WritePolicy{
				Attempts:        3,
				Backoff:         BackoffConstant,
				RetryDelay:      200 * time.Millisecond,
				OnAttestFailure: OnAttestFailureDefer,
			}); err != nil {
				t.Fatal(err)
			}

			calls := 0
			service.knot = &testKnotFactory{client: &scriptedKnot{
				testKnot: origin,
				handler: func(ctx context.Context, method string, input, out any) error {
					calls++
					if calls <= 2 {
						return tc.firstErr
					}
					return origin.Procedure(ctx, method, input, out)
				},
			}}

			result, err := service.CreateIssue(context.Background(), migrationTarget(), "Retried", "Body")
			if err != nil {
				t.Fatalf("CreateIssue() error = %v", err)
			}
			if result.URI == "" || calls != 3 {
				t.Fatalf("result=%+v calls=%d, want 3 calls", result, calls)
			}
			if !reflect.DeepEqual(waits, []time.Duration{200 * time.Millisecond, 200 * time.Millisecond}) {
				t.Fatalf("waits = %v, want [200ms 200ms]", waits)
			}
		})
	}
}

func TestCreateIssueRetriesTransientServiceAuthFailure(t *testing.T) {
	service, pds, origin := migrationService(t)
	service.writeSleep = func(context.Context, time.Duration) error { return nil }
	if err := service.SetWritePolicy(WritePolicy{
		Attempts:        3,
		Backoff:         BackoffNone,
		RetryDelay:      0,
		OnAttestFailure: OnAttestFailureDefer,
	}); err != nil {
		t.Fatal(err)
	}
	authCalls := 0
	wrappedPDS := &scriptedPDS{
		testPDS: pds,
		authHandler: func(ctx context.Context, audience, method string) (string, error) {
			authCalls++
			if authCalls == 1 {
				return "", &atclient.APIError{StatusCode: http.StatusInternalServerError, Name: "InternalServerError"}
			}
			return pds.GetServiceAuth(ctx, audience, method)
		},
	}
	service.sessions = testSessions{pds: wrappedPDS}

	result, err := service.CreateIssue(context.Background(), migrationTarget(), "Auth Retry", "")
	if err != nil {
		t.Fatalf("CreateIssue() error = %v", err)
	}
	if authCalls != 2 || len(origin.procedureMethods) != 1 || result.URI == "" {
		t.Fatalf("authCalls=%d procedures=%v result=%+v", authCalls, origin.procedureMethods, result)
	}
}

func TestCreateIssueRefusesRetryOnMaybeWrittenFailure(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
	}{
		{"500 internal error", &atclient.APIError{StatusCode: http.StatusInternalServerError, Name: "InternalServerError"}},
		{"504 gateway timeout", &atclient.APIError{StatusCode: http.StatusGatewayTimeout, Name: "GatewayTimeout"}},
		{"bare proxy 503 without pre-execution XRPC code", &atclient.APIError{StatusCode: http.StatusServiceUnavailable, Name: "Service Unavailable"}},
		{"unexpected EOF after send", io.ErrUnexpectedEOF},
	} {
		t.Run(tc.name, func(t *testing.T) {
			service, _, origin := migrationService(t)
			service.writeSleep = func(context.Context, time.Duration) error {
				t.Fatal("must not sleep or retry uncertain createRecord")
				return nil
			}
			if err := service.SetWritePolicy(WritePolicy{
				Attempts:        4,
				Backoff:         BackoffConstant,
				RetryDelay:      100 * time.Millisecond,
				OnAttestFailure: OnAttestFailureDefer,
			}); err != nil {
				t.Fatal(err)
			}

			calls := 0
			service.knot = &testKnotFactory{client: &scriptedKnot{
				testKnot: origin,
				handler: func(context.Context, string, any, any) error {
					calls++
					return tc.err
				},
			}}

			_, err := service.CreateIssue(context.Background(), migrationTarget(), "No Duplicate", "")
			var maybe *MaybeWrittenError
			if !errors.As(err, &maybe) || !errors.Is(err, tc.err) {
				t.Fatalf("err = %v, want MaybeWrittenError wrapping %v", err, tc.err)
			}
			if calls != 1 {
				t.Fatalf("calls = %d, want 1 (must not duplicate createRecord)", calls)
			}
		})
	}
}

func TestCreateIssueHTTPTransportTracksSentAndRetryAfter(t *testing.T) {
	t.Run("honors Retry-After on 429 and retries safely", func(t *testing.T) {
		var attempts atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			n := attempts.Add(1)
			if n == 1 {
				w.Header().Set("Retry-After", "2")
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write([]byte(`{"error":"RateLimitExceeded","message":"slow down"}`))
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"uri":"at://did:plc:repo/org.tangled.track.ticket/3m2zq4c6pmk2a","cid":"` + testCID + `"}`))
		}))
		defer server.Close()

		service, _, origin := migrationService(t)
		var waits []time.Duration
		service.writeSleep = func(_ context.Context, d time.Duration) error {
			waits = append(waits, d)
			return nil
		}
		if err := service.SetWritePolicy(WritePolicy{
			Attempts:        3,
			Backoff:         BackoffConstant,
			RetryDelay:      100 * time.Millisecond,
			MaxWait:         10 * time.Second,
			OnAttestFailure: OnAttestFailureDefer,
		}); err != nil {
			t.Fatal(err)
		}

		apiClient := &atclient.APIClient{
			Client: &http.Client{Transport: &atproto.RetryTransport{Base: server.Client().Transport}},
			Host:   server.URL,
		}
		service.knot = &testKnotFactory{client: &httpProcedureKnot{testKnot: origin, client: apiClient}}

		result, err := service.CreateIssue(context.Background(), migrationTarget(), "HTTP RetryAfter", "")
		if err != nil {
			t.Fatalf("CreateIssue() error = %v", err)
		}
		if result.URI == "" || attempts.Load() != 2 {
			t.Fatalf("attempts=%d result=%+v, want 2 attempts", attempts.Load(), result)
		}
		if !reflect.DeepEqual(waits, []time.Duration{2 * time.Second}) {
			t.Fatalf("waits = %v, want [2s]", waits)
		}
	})

	t.Run("stops retrying when Retry-After exceeds MaxWait", func(t *testing.T) {
		var attempts atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			attempts.Add(1)
			w.Header().Set("Retry-After", "60")
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":"RateLimitExceeded"}`))
		}))
		defer server.Close()

		service, _, origin := migrationService(t)
		service.writeSleep = func(context.Context, time.Duration) error {
			t.Fatal("must not sleep when Retry-After exceeds MaxWait")
			return nil
		}
		if err := service.SetWritePolicy(WritePolicy{
			Attempts:        3,
			Backoff:         BackoffConstant,
			RetryDelay:      100 * time.Millisecond,
			MaxWait:         30 * time.Second,
			OnAttestFailure: OnAttestFailureDefer,
		}); err != nil {
			t.Fatal(err)
		}

		apiClient := &atclient.APIClient{
			Client: &http.Client{Transport: &atproto.RetryTransport{Base: server.Client().Transport}},
			Host:   server.URL,
		}
		service.knot = &testKnotFactory{client: &httpProcedureKnot{testKnot: origin, client: apiClient}}

		_, err := service.CreateIssue(context.Background(), migrationTarget(), "Long RetryAfter", "")
		if err == nil || attempts.Load() != 1 {
			t.Fatalf("attempts=%d err=%v, want 1 attempt with 429 error", attempts.Load(), err)
		}
		if _, ok := errors.AsType[*MaybeWrittenError](err); ok {
			t.Fatalf("429 should not be classified as MaybeWrittenError: %v", err)
		}
	})

	t.Run("does not retry when server drops connection after receiving request", func(t *testing.T) {
		var attempts atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			attempts.Add(1)
			hj, ok := w.(http.Hijacker)
			if !ok {
				t.Error("response writer does not support hijacking")
				return
			}
			conn, _, err := hj.Hijack()
			if err != nil {
				return
			}
			_ = conn.Close()
		}))
		defer server.Close()

		service, _, origin := migrationService(t)
		service.writeSleep = func(context.Context, time.Duration) error {
			t.Fatal("must not retry after server received request")
			return nil
		}
		if err := service.SetWritePolicy(WritePolicy{
			Attempts:        3,
			Backoff:         BackoffNone,
			RetryDelay:      0,
			OnAttestFailure: OnAttestFailureDefer,
		}); err != nil {
			t.Fatal(err)
		}

		apiClient := &atclient.APIClient{
			Client: &http.Client{Transport: &atproto.RetryTransport{Base: server.Client().Transport}},
			Host:   server.URL,
		}
		service.knot = &testKnotFactory{client: &httpProcedureKnot{testKnot: origin, client: apiClient}}

		_, err := service.CreateIssue(context.Background(), migrationTarget(), "Dropped", "")
		var maybe *MaybeWrittenError
		if !errors.As(err, &maybe) || attempts.Load() != 1 {
			t.Fatalf("attempts=%d err=%v, want 1 attempt with MaybeWrittenError", attempts.Load(), err)
		}
	})
}

func TestEditIssueDetectsLandedWriteOnRetryConflict(t *testing.T) {
	service, pds, origin := migrationService(t)
	service.writeSleep = func(context.Context, time.Duration) error { return nil }
	if err := service.SetWritePolicy(WritePolicy{
		Attempts:        3,
		Backoff:         BackoffNone,
		RetryDelay:      0,
		OnAttestFailure: OnAttestFailureDefer,
	}); err != nil {
		t.Fatal(err)
	}

	origValue := map[string]any{
		"$type":         tangled.IssueCollection,
		"title":         map[string]any{"$type": "org.tangled.markup.markdown#inline", "text": "Original"},
		"state":         "open",
		"createdAt":     "2026-10-01T00:00:00Z",
		"x-tngl-editor": "did:plc:someone-else",
	}
	origin.records = map[string]*atproto.GetRecordOutput{
		tangled.IssueCollection + "/ticket": {
			URI:   "at://did:plc:repo/" + tangled.IssueCollection + "/ticket",
			CID:   cidPointer(),
			Value: origValue,
		},
	}

	calls := 0
	service.knot = &testKnotFactory{client: &scriptedKnot{
		testKnot: origin,
		handler: func(_ context.Context, method string, input, _ any) error {
			calls++
			if calls == 1 {
				// Simulate the knot committing the write before returning a transient 500.
				in := input.(map[string]any)
				encoded, marshalErr := json.Marshal(in["record"])
				if marshalErr != nil {
					t.Errorf("marshal landed record: %v", marshalErr)
				}
				var landed map[string]any
				_ = json.Unmarshal(encoded, &landed)
				landed["x-tngl-editor"] = "did:plc:owner"
				origin.records[tangled.IssueCollection+"/ticket"] = &atproto.GetRecordOutput{
					URI:   "at://did:plc:repo/" + tangled.IssueCollection + "/ticket",
					CID:   secondCIDPointer(),
					Value: landed,
				}
				return &atclient.APIError{StatusCode: http.StatusInternalServerError, Name: "InternalServerError"}
			}
			// On retry, swapRecord is now stale because attempt 1 landed.
			return &atclient.APIError{StatusCode: http.StatusConflict, Name: "InvalidSwap"}
		},
	}}

	title := "Updated"
	result, err := service.EditIssue(context.Background(), EditTicketInput{Target: migrationTarget(), Rkey: "ticket", Title: &title})
	if err != nil {
		t.Fatalf("EditIssue() error = %v", err)
	}
	if calls != 2 || result.CID != testSecondCID {
		t.Fatalf("calls=%d result=%+v, want 2 calls and landed CID %s", calls, result, testSecondCID)
	}
	if len(pds.puts) != 1 || pds.puts[0].Collection != tangled.AttestationCollection {
		t.Fatalf("attestations = %+v, want 1 attestation for landed write", pds.puts)
	}
}

func TestEditIssueRejectsConcurrentConflictOnRetryMismatch(t *testing.T) {
	service, _, origin := migrationService(t)
	service.writeSleep = func(context.Context, time.Duration) error { return nil }
	if err := service.SetWritePolicy(WritePolicy{
		Attempts:        3,
		Backoff:         BackoffNone,
		RetryDelay:      0,
		OnAttestFailure: OnAttestFailureDefer,
	}); err != nil {
		t.Fatal(err)
	}

	origin.records = map[string]*atproto.GetRecordOutput{
		tangled.IssueCollection + "/ticket": {
			URI: "at://did:plc:repo/" + tangled.IssueCollection + "/ticket",
			CID: cidPointer(),
			Value: map[string]any{
				"$type":     tangled.IssueCollection,
				"title":     map[string]any{"$type": "org.tangled.markup.markdown#inline", "text": "Original"},
				"state":     "open",
				"createdAt": "2026-10-01T00:00:00Z",
			},
		},
	}

	calls := 0
	service.knot = &testKnotFactory{client: &scriptedKnot{
		testKnot: origin,
		handler: func(_ context.Context, _ string, _, _ any) error {
			calls++
			if calls == 1 {
				// Concurrent edit changed the title to something else.
				origin.records[tangled.IssueCollection+"/ticket"] = &atproto.GetRecordOutput{
					URI: "at://did:plc:repo/" + tangled.IssueCollection + "/ticket",
					CID: secondCIDPointer(),
					Value: map[string]any{
						"$type":     tangled.IssueCollection,
						"title":     map[string]any{"$type": "org.tangled.markup.markdown#inline", "text": "Edited By Someone Else"},
						"state":     "open",
						"createdAt": "2026-10-01T00:00:00Z",
					},
				}
				return &atclient.APIError{StatusCode: http.StatusInternalServerError, Name: "InternalServerError"}
			}
			return &atclient.APIError{StatusCode: http.StatusConflict, Name: "InvalidSwap"}
		},
	}}

	title := "My Edit"
	_, err := service.EditIssue(context.Background(), EditTicketInput{Target: migrationTarget(), Rkey: "ticket", Title: &title})
	var apiErr *atclient.APIError
	if !errors.As(err, &apiErr) || apiErr.Name != "InvalidSwap" || calls != 2 {
		t.Fatalf("calls=%d err=%v, want InvalidSwap after 2 calls", calls, err)
	}
}

func TestAttestationRetriesReuseSameRkeyWithoutDuplicates(t *testing.T) {
	service, pds, _ := migrationService(t)
	service.writeSleep = func(context.Context, time.Duration) error { return nil }
	if err := service.SetWritePolicy(WritePolicy{
		Attempts:        3,
		Backoff:         BackoffConstant,
		RetryDelay:      50 * time.Millisecond,
		OnAttestFailure: OnAttestFailureDefer,
	}); err != nil {
		t.Fatal(err)
	}

	attempt := 0
	wrappedPDS := &scriptedPDS{
		testPDS: pds,
		putHandler: func(ctx context.Context, input atproto.PutRecordInput) (string, string, error) {
			attempt++
			pds.puts = append(pds.puts, input)
			if attempt < 3 {
				return "", "", &atclient.APIError{StatusCode: http.StatusServiceUnavailable, Name: "Unavailable"}
			}
			return "at://" + input.Repo + "/" + input.Collection + "/" + input.Rkey, testCID, nil
		},
	}
	service.sessions = testSessions{pds: wrappedPDS}

	result, err := service.CreateIssue(context.Background(), migrationTarget(), "Attest Retry", "")
	if err != nil {
		t.Fatalf("CreateIssue() error = %v", err)
	}
	if len(result.Warnings) != 0 || len(pds.puts) != 3 {
		t.Fatalf("warnings=%v puts=%d, want 0 warnings and 3 attempts", result.Warnings, len(pds.puts))
	}
	if pds.puts[0].Rkey != pds.puts[1].Rkey || pds.puts[1].Rkey != pds.puts[2].Rkey {
		t.Fatalf("attestation retries minted different rkeys: %q, %q, %q", pds.puts[0].Rkey, pds.puts[1].Rkey, pds.puts[2].Rkey)
	}
	pending, err := service.ListPendingAttestations(context.Background())
	if err != nil || len(pending.Items) != 0 {
		t.Fatalf("pending = %+v err=%v, want empty queue after eventual success", pending, err)
	}
}

func TestOnAttestFailureKeepLeavesWriteWithoutQueueing(t *testing.T) {
	service, pds, origin := migrationService(t)
	pds.putErr = &atclient.APIError{StatusCode: http.StatusServiceUnavailable, Name: "Unavailable"}
	if err := service.SetWritePolicy(WritePolicy{
		Attempts:        1,
		Backoff:         BackoffNone,
		RetryDelay:      0,
		OnAttestFailure: OnAttestFailureKeep,
	}); err != nil {
		t.Fatal(err)
	}

	result, err := service.CreateIssue(context.Background(), migrationTarget(), "Keep Write", "")
	if err != nil {
		t.Fatalf("CreateIssue() error = %v", err)
	}
	if result.URI == "" || len(result.Warnings) != 1 || !strings.Contains(result.Warnings[0], "without an attestation") {
		t.Fatalf("result = %+v, want keep warning", result)
	}
	if countMethod(origin.procedureMethods, "com.atproto.repo.deleteRecord") != 0 {
		t.Fatalf("keep mode must not roll back: %v", origin.procedureMethods)
	}
	pending, err := service.ListPendingAttestations(context.Background())
	if err != nil || len(pending.Items) != 0 {
		t.Fatalf("keep mode must not queue pending attestations: %+v err=%v", pending, err)
	}
}

func TestOnAttestFailureRollbackErasesCreatedRecordWithUndoRetry(t *testing.T) {
	service, pds, origin := migrationService(t)
	service.writeSleep = func(context.Context, time.Duration) error { return nil }
	pds.putErr = &atclient.APIError{StatusCode: http.StatusServiceUnavailable, Name: "Overloaded"}
	if err := service.SetWritePolicy(WritePolicy{
		Attempts:        1,
		Backoff:         BackoffNone,
		RetryDelay:      0,
		OnAttestFailure: OnAttestFailureRollback,
	}); err != nil {
		t.Fatal(err)
	}

	deleteCalls := 0
	var lastDeleteInput map[string]any
	origin.recordErr = &atclient.APIError{StatusCode: http.StatusBadRequest, Name: "RecordNotFound"}
	service.knot = &testKnotFactory{client: &scriptedKnot{
		testKnot: origin,
		handler: func(ctx context.Context, method string, input, out any) error {
			if method == "com.atproto.repo.deleteRecord" {
				deleteCalls++
				lastDeleteInput = input.(map[string]any)
				if deleteCalls == 1 {
					// Ambiguous 500 after delete may have landed on the knot.
					return &atclient.APIError{StatusCode: http.StatusInternalServerError, Name: "InternalServerError"}
				}
				// Retry observes RecordNotFound and GetRecord confirms the record is gone.
				return &atclient.APIError{StatusCode: http.StatusNotFound, Name: "RecordNotFound"}
			}
			return origin.Procedure(ctx, method, input, out)
		},
	}}

	_, err := service.CreateIssue(context.Background(), migrationTarget(), "Rollback Create", "")
	if _, ok := errors.AsType[*AttestationRolledBackError](err); !ok {
		t.Fatalf("err = %v, want AttestationRolledBackError", err)
	}
	if deleteCalls != 2 || lastDeleteInput["collection"] != tangled.IssueCollection || lastDeleteInput["swapRecord"] != testCID {
		t.Fatalf("deleteCalls=%d input=%+v", deleteCalls, lastDeleteInput)
	}
	pending, err := service.ListPendingAttestations(context.Background())
	if err != nil || len(pending.Items) != 0 {
		t.Fatalf("rollback mode must not queue pending attestations: %+v err=%v", pending, err)
	}
}

func TestOnAttestFailureRollbackFailedReportsBothErrors(t *testing.T) {
	service, pds, origin := migrationService(t)
	service.writeSleep = func(context.Context, time.Duration) error { return nil }
	pds.putErr = &atclient.APIError{StatusCode: http.StatusServiceUnavailable, Name: "Overloaded"}
	if err := service.SetWritePolicy(WritePolicy{
		Attempts:        1,
		Backoff:         BackoffNone,
		RetryDelay:      0,
		OnAttestFailure: OnAttestFailureRollback,
	}); err != nil {
		t.Fatal(err)
	}

	undoErr := &atclient.APIError{StatusCode: http.StatusConflict, Name: "InvalidSwap"}
	service.knot = &testKnotFactory{client: &scriptedKnot{
		testKnot: origin,
		handler: func(ctx context.Context, method string, input, out any) error {
			if method == "com.atproto.repo.deleteRecord" {
				return undoErr
			}
			return origin.Procedure(ctx, method, input, out)
		},
	}}

	_, err := service.CreateIssue(context.Background(), migrationTarget(), "Rollback Fails", "")
	var failed *AttestationRollbackFailedError
	if !errors.As(err, &failed) || !errors.Is(err, pds.putErr) || !errors.Is(err, undoErr) {
		t.Fatalf("err = %v, want AttestationRollbackFailedError wrapping cause and rollback error", err)
	}
	if failed.URI == "" || failed.CID != testCID {
		t.Fatalf("failed = %+v, want URI and CID", failed)
	}
}

func TestOnAttestFailureRollbackRestoresEditedTicketAndManifest(t *testing.T) {
	t.Run("restores edited ticket without x-tngl-editor", func(t *testing.T) {
		service, pds, origin := migrationService(t)
		service.writeSleep = func(context.Context, time.Duration) error { return nil }
		pds.putErr = &atclient.APIError{StatusCode: http.StatusServiceUnavailable, Name: "Overloaded"}
		if err := service.SetWritePolicy(WritePolicy{
			Attempts:        1,
			Backoff:         BackoffNone,
			RetryDelay:      0,
			OnAttestFailure: OnAttestFailureRollback,
		}); err != nil {
			t.Fatal(err)
		}

		origin.records = map[string]*atproto.GetRecordOutput{
			tangled.IssueCollection + "/ticket": {
				URI: "at://did:plc:repo/" + tangled.IssueCollection + "/ticket",
				CID: cidPointer(),
				Value: map[string]any{
					"$type":         tangled.IssueCollection,
					"title":         map[string]any{"$type": "org.tangled.markup.markdown#inline", "text": "Original Title"},
					"state":         "open",
					"createdAt":     "2026-10-01T00:00:00Z",
					"x-tngl-editor": "did:plc:previous",
				},
			},
		}

		var putInputs []map[string]any
		service.knot = &testKnotFactory{client: &scriptedKnot{
			testKnot: origin,
			handler: func(ctx context.Context, method string, input, out any) error {
				if method == "com.atproto.repo.putRecord" {
					copied := map[string]any{}
					data, _ := json.Marshal(input)
					_ = json.Unmarshal(data, &copied)
					putInputs = append(putInputs, copied)
					if len(putInputs) == 1 {
						receipt := out.(*knot.Receipt)
						*receipt = knot.Receipt{URI: "at://did:plc:repo/" + tangled.IssueCollection + "/ticket", CID: testSecondCID}
						return nil
					}
					receipt := out.(*knot.Receipt)
					*receipt = knot.Receipt{URI: "at://did:plc:repo/" + tangled.IssueCollection + "/ticket", CID: testCID}
					return nil
				}
				return origin.Procedure(ctx, method, input, out)
			},
		}}

		newTitle := "New Title"
		_, err := service.EditIssue(context.Background(), EditTicketInput{Target: migrationTarget(), Rkey: "ticket", Title: &newTitle})
		if _, ok := errors.AsType[*AttestationRolledBackError](err); !ok {
			t.Fatalf("err = %v, want AttestationRolledBackError", err)
		}
		if len(putInputs) != 2 {
			t.Fatalf("putInputs = %d, want 2 (edit + restore)", len(putInputs))
		}
		restore := putInputs[1]
		if restore["swapRecord"] != testSecondCID {
			t.Fatalf("restore swapRecord = %v, want %s", restore["swapRecord"], testSecondCID)
		}
		restoredRec := restore["record"].(map[string]any)
		if _, hasEditor := restoredRec["x-tngl-editor"]; hasEditor {
			t.Fatalf("restore leaked x-tngl-editor: %+v", restoredRec)
		}
		if restoredRec["title"].(map[string]any)["text"] != "Original Title" {
			t.Fatalf("restored title = %+v, want Original Title", restoredRec["title"])
		}
	})

	t.Run("restores edited repository manifest", func(t *testing.T) {
		service, pds, origin := migrationService(t)
		service.writeSleep = func(context.Context, time.Duration) error { return nil }
		pds.putErr = &atclient.APIError{StatusCode: http.StatusServiceUnavailable, Name: "Overloaded"}
		if err := service.SetWritePolicy(WritePolicy{
			Attempts:        1,
			Backoff:         BackoffNone,
			RetryDelay:      0,
			OnAttestFailure: OnAttestFailureRollback,
		}); err != nil {
			t.Fatal(err)
		}

		manifest := manifestValue()
		manifest["description"] = "Before"
		manifest["x-tngl-editor"] = "did:plc:previous"
		origin.records = map[string]*atproto.GetRecordOutput{
			tangled.RepoCollection + "/self": {
				URI:   "at://did:plc:repo/" + tangled.RepoCollection + "/self",
				CID:   cidPointer(),
				Value: manifest,
			},
		}

		var putInputs []map[string]any
		service.knot = &testKnotFactory{client: &scriptedKnot{
			testKnot: origin,
			handler: func(ctx context.Context, method string, input, out any) error {
				if method == "com.atproto.repo.putRecord" {
					copied := map[string]any{}
					data, _ := json.Marshal(input)
					_ = json.Unmarshal(data, &copied)
					putInputs = append(putInputs, copied)
					receipt := out.(*knot.Receipt)
					if len(putInputs) == 1 {
						*receipt = knot.Receipt{URI: "at://did:plc:repo/" + tangled.RepoCollection + "/self", CID: testSecondCID}
					} else {
						*receipt = knot.Receipt{URI: "at://did:plc:repo/" + tangled.RepoCollection + "/self", CID: testCID}
					}
					return nil
				}
				return origin.Procedure(ctx, method, input, out)
			},
		}}

		after := "After"
		_, err := service.EditRepo(context.Background(), migrationTarget(), EditRepoInput{Description: &after})
		if _, ok := errors.AsType[*AttestationRolledBackError](err); !ok {
			t.Fatalf("err = %v, want AttestationRolledBackError", err)
		}
		if len(putInputs) != 2 {
			t.Fatalf("putInputs = %d, want 2 (edit + restore)", len(putInputs))
		}
		restored := putInputs[1]["record"].(map[string]any)
		if restored["description"] != "Before" {
			t.Fatalf("restored description = %v, want Before", restored["description"])
		}
		if _, hasEditor := restored["x-tngl-editor"]; hasEditor {
			t.Fatalf("restore leaked x-tngl-editor: %+v", restored)
		}
	})
}

func TestCreatePullCleansUpTicketWhenPatchAttestationRollsBack(t *testing.T) {
	service, pds, origin := migrationService(t)
	service.writeSleep = func(context.Context, time.Duration) error { return nil }
	if err := service.SetWritePolicy(WritePolicy{
		Attempts:        1,
		Backoff:         BackoffNone,
		RetryDelay:      0,
		OnAttestFailure: OnAttestFailureRollback,
	}); err != nil {
		t.Fatal(err)
	}

	attestCalls := 0
	wrappedPDS := &scriptedPDS{
		testPDS: pds,
		putHandler: func(ctx context.Context, input atproto.PutRecordInput) (string, string, error) {
			attestCalls++
			if attestCalls == 2 {
				// Fail attestation for the patch, after the ticket attestation succeeded.
				return "", "", &atclient.APIError{StatusCode: http.StatusServiceUnavailable, Name: "Overloaded"}
			}
			return pds.PutRecord(ctx, input)
		},
	}
	service.sessions = testSessions{pds: wrappedPDS}

	var deletedCollections []string
	service.knot = &testKnotFactory{client: &scriptedKnot{
		testKnot: origin,
		handler: func(ctx context.Context, method string, input, out any) error {
			if method == "com.atproto.repo.deleteRecord" {
				deletedCollections = append(deletedCollections, input.(map[string]any)["collection"].(string))
			}
			return origin.Procedure(ctx, method, input, out)
		},
	}}

	result, err := service.CreatePull(context.Background(), CreatePullInput{Target: migrationTarget(), Title: "Rollback PR"})
	var rolledBack *AttestationRolledBackError
	if !errors.As(err, &rolledBack) || result != nil {
		t.Fatalf("result=%+v err=%v, want nil result and AttestationRolledBackError", result, err)
	}
	wantDeletes := []string{"org.tangled.review.patch", tangled.IssueCollection}
	if !reflect.DeepEqual(deletedCollections, wantDeletes) {
		t.Fatalf("deletedCollections = %v, want %v", deletedCollections, wantDeletes)
	}
}

func TestCreatePullPreservesTicketWhenPatchRollbackFails(t *testing.T) {
	service, pds, origin := migrationService(t)
	service.writeSleep = func(context.Context, time.Duration) error { return nil }
	if err := service.SetWritePolicy(WritePolicy{
		Attempts:        1,
		Backoff:         BackoffNone,
		RetryDelay:      0,
		OnAttestFailure: OnAttestFailureRollback,
	}); err != nil {
		t.Fatal(err)
	}

	attestCalls := 0
	wrappedPDS := &scriptedPDS{
		testPDS: pds,
		putHandler: func(ctx context.Context, input atproto.PutRecordInput) (string, string, error) {
			attestCalls++
			if attestCalls == 2 {
				return "", "", &atclient.APIError{StatusCode: http.StatusForbidden, Name: "Forbidden"}
			}
			return pds.PutRecord(ctx, input)
		},
	}
	service.sessions = testSessions{pds: wrappedPDS}

	service.knot = &testKnotFactory{client: &scriptedKnot{
		testKnot: origin,
		handler: func(ctx context.Context, method string, input, out any) error {
			if method == "com.atproto.repo.deleteRecord" {
				return &atclient.APIError{StatusCode: http.StatusConflict, Name: "InvalidSwap"}
			}
			return origin.Procedure(ctx, method, input, out)
		},
	}}

	result, err := service.CreatePull(context.Background(), CreatePullInput{Target: migrationTarget(), Title: "Retain PR"})
	if _, ok := errors.AsType[*AttestationRollbackFailedError](err); !ok {
		t.Fatalf("err = %v, want AttestationRollbackFailedError", err)
	}
	if result == nil || result.PatchStatus != PatchUnknown {
		t.Fatalf("result = %+v, want retained ticket with PatchUnknown", result)
	}
}

func TestPrivateRepoRollbackNeverTouchesPublicPDS(t *testing.T) {
	service, pds, origin := migrationService(t)
	service.writeSleep = func(context.Context, time.Duration) error { return nil }
	if err := service.SetWritePolicy(WritePolicy{
		Attempts:        2,
		Backoff:         BackoffNone,
		RetryDelay:      0,
		OnAttestFailure: OnAttestFailureRollback,
	}); err != nil {
		t.Fatal(err)
	}

	baseView := service.appview.(testAppview)
	baseView.repo = privateTestRepo()
	baseView.pocket = map[string]json.RawMessage{
		tangled.DeclarationCollection + "/secret": json.RawMessage(`{"$type":"org.tangled.repo.declaration","repo":"did:plc:repo","createdAt":"2026-12-03T00:00:00Z"}`),
	}
	pocketCalls := 0
	service.appview = &scriptedAppview{
		testAppview: baseView,
		putPocket: func(context.Context, string, string, string, any) error {
			pocketCalls++
			return &atclient.APIError{StatusCode: http.StatusServiceUnavailable, Name: "Overloaded"}
		},
	}

	_, err := service.CreateIssue(context.Background(), Target{Handle: "owner.test", Repo: "secret"}, "Private Rollback", "")
	if _, ok := errors.AsType[*AttestationRolledBackError](err); !ok {
		t.Fatalf("err = %v, want AttestationRolledBackError", err)
	}
	if pocketCalls != 2 {
		t.Fatalf("pocketCalls = %d, want 2 attempts", pocketCalls)
	}
	if len(pds.puts) != 0 {
		t.Fatalf("private repo attestation touched public PDS: %+v", pds.puts)
	}
	if countMethod(origin.procedureMethods, "com.atproto.repo.deleteRecord") != 1 {
		t.Fatalf("expected rollback deleteRecord on knot: %v", origin.procedureMethods)
	}
}

func TestMergePullRetrySafety(t *testing.T) {
	setupMerge := func(t *testing.T) (*Service, *scriptedAppview) {
		t.Helper()
		service, _, origin := migrationService(t)
		service.writeSleep = func(context.Context, time.Duration) error { return nil }
		if err := service.SetWritePolicy(WritePolicy{
			Attempts:        3,
			Backoff:         BackoffNone,
			RetryDelay:      0,
			OnAttestFailure: OnAttestFailureDefer,
		}); err != nil {
			t.Fatal(err)
		}
		view := service.appview.(testAppview)
		view.ticket = &ticketList(true).Items[0]
		origin.records = map[string]*atproto.GetRecordOutput{
			tangled.IssueCollection + "/3m2zq4c6pmk2a": {
				URI:   "at://did:plc:repo/" + tangled.IssueCollection + "/3m2zq4c6pmk2a",
				CID:   cidPointer(),
				Value: ticketRecord("PR", "", "main"),
			},
		}
		scripted := &scriptedAppview{testAppview: view}
		service.appview = scripted
		return service, scripted
	}

	t.Run("retries 503 safely and succeeds", func(t *testing.T) {
		service, scripted := setupMerge(t)
		calls := 0
		scripted.mergeHandler = func(context.Context, string, any) error {
			calls++
			if calls == 1 {
				return &atclient.APIError{StatusCode: http.StatusServiceUnavailable, Name: "Overloaded"}
			}
			return nil
		}

		result, err := service.MergePull(context.Background(), MergePullInput{Target: migrationTarget(), Rkey: "3m2zq4c6pmk2a"})
		if err != nil || !result.Merged || calls != 2 {
			t.Fatalf("calls=%d result=%+v err=%v", calls, result, err)
		}
	})

	t.Run("does not retry 500 and returns MaybeWrittenError", func(t *testing.T) {
		service, scripted := setupMerge(t)
		calls := 0
		scripted.mergeHandler = func(context.Context, string, any) error {
			calls++
			return &atclient.APIError{StatusCode: http.StatusInternalServerError, Name: "InternalServerError"}
		}

		_, err := service.MergePull(context.Background(), MergePullInput{Target: migrationTarget(), Rkey: "3m2zq4c6pmk2a"})
		var maybe *MaybeWrittenError
		if !errors.As(err, &maybe) || calls != 1 {
			t.Fatalf("calls=%d err=%v, want 1 call and MaybeWrittenError", calls, err)
		}
	})
}

func TestRetryPendingAttestationsUsesConfiguredRetries(t *testing.T) {
	service, pds, _ := migrationService(t)
	service.writeSleep = func(context.Context, time.Duration) error { return nil }
	if err := service.SetWritePolicy(WritePolicy{
		Attempts:        3,
		Backoff:         BackoffNone,
		RetryDelay:      0,
		OnAttestFailure: OnAttestFailureDefer,
	}); err != nil {
		t.Fatal(err)
	}

	dir, err := service.attestationDir(testAttestationActor)
	if err != nil {
		t.Fatal(err)
	}
	rkey := string(syntax.NewTID(1_800_000_000_000_010, 0))
	writeQueueFile(t, dir, rkey+".json", validQueueEntry(t, rkey))

	calls := 0
	wrappedPDS := &scriptedPDS{
		testPDS: pds,
		putHandler: func(_ context.Context, input atproto.PutRecordInput) (string, string, error) {
			calls++
			pds.puts = append(pds.puts, input)
			if calls < 3 {
				return "", "", &atclient.APIError{StatusCode: http.StatusServiceUnavailable, Name: "Unavailable"}
			}
			return "at://" + input.Repo + "/" + input.Collection + "/" + input.Rkey, testCID, nil
		},
	}
	service.sessions = testSessions{pds: wrappedPDS}

	result, err := service.RetryPendingAttestations(context.Background())
	if err != nil || result.Retried != 1 || result.Pending != 0 || calls != 3 {
		t.Fatalf("calls=%d result=%+v err=%v", calls, result, err)
	}
	if _, err := os.Stat(dir + "/" + rkey + ".json"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("pending file still exists after retry: %v", err)
	}
}

func TestCreateIssueCancellationAfterDispatchReturnsMaybeWritten(t *testing.T) {
	service, _, origin := migrationService(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	service.knot = &testKnotFactory{client: &scriptedKnot{
		testKnot: origin,
		handler: func(context.Context, string, any, any) error {
			cancel()
			return context.Canceled
		},
	}}

	_, err := service.CreateIssue(ctx, migrationTarget(), "Canceled After Dispatch", "")
	if _, ok := errors.AsType[*MaybeWrittenError](err); !ok || !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want MaybeWrittenError wrapping context.Canceled", err)
	}
}

func TestEditIssueCASRecoveryRequiresPriorDispatchedAttemptAndMatchingEditor(t *testing.T) {
	t.Run("does not claim landed write after service-auth failure", func(t *testing.T) {
		service, pds, origin := migrationService(t)
		service.writeSleep = func(context.Context, time.Duration) error { return nil }
		if err := service.SetWritePolicy(WritePolicy{
			Attempts:        3,
			Backoff:         BackoffNone,
			RetryDelay:      0,
			OnAttestFailure: OnAttestFailureDefer,
		}); err != nil {
			t.Fatal(err)
		}

		origin.records = map[string]*atproto.GetRecordOutput{
			tangled.IssueCollection + "/ticket": {
				URI: "at://did:plc:repo/" + tangled.IssueCollection + "/ticket",
				CID: cidPointer(),
				Value: map[string]any{
					"$type":     tangled.IssueCollection,
					"title":     map[string]any{"$type": "org.tangled.markup.markdown#inline", "text": "Original"},
					"state":     "open",
					"createdAt": "2026-10-01T00:00:00Z",
				},
			},
		}

		authCalls := 0
		wrappedPDS := &scriptedPDS{
			testPDS: pds,
			authHandler: func(ctx context.Context, audience, method string) (string, error) {
				authCalls++
				if authCalls == 1 {
					return "", &atclient.APIError{StatusCode: http.StatusServiceUnavailable, Name: "Overloaded"}
				}
				return pds.GetServiceAuth(ctx, audience, method)
			},
		}
		service.sessions = testSessions{pds: wrappedPDS}

		service.knot = &testKnotFactory{client: &scriptedKnot{
			testKnot: origin,
			handler: func(_ context.Context, _ string, input, _ any) error {
				// Another actor already wrote the identical title before our RPC ever ran.
				in := input.(map[string]any)
				encoded, marshalErr := json.Marshal(in["record"])
				if marshalErr != nil {
					t.Errorf("marshal concurrent record: %v", marshalErr)
				}
				var concurrent map[string]any
				_ = json.Unmarshal(encoded, &concurrent)
				concurrent["x-tngl-editor"] = "did:plc:owner"
				origin.records[tangled.IssueCollection+"/ticket"] = &atproto.GetRecordOutput{
					URI:   "at://did:plc:repo/" + tangled.IssueCollection + "/ticket",
					CID:   secondCIDPointer(),
					Value: concurrent,
				}
				return &atclient.APIError{StatusCode: http.StatusConflict, Name: "InvalidSwap"}
			},
		}}

		title := "Updated"
		_, err := service.EditIssue(context.Background(), EditTicketInput{Target: migrationTarget(), Rkey: "ticket", Title: &title})
		apiErr, ok := errors.AsType[*atclient.APIError](err)
		if !ok || apiErr.Name != "InvalidSwap" {
			t.Fatalf("err = %v, want InvalidSwap when no prior putRecord was sent", err)
		}
	})

	t.Run("rejects landed write whose x-tngl-editor is another account", func(t *testing.T) {
		service, _, origin := migrationService(t)
		service.writeSleep = func(context.Context, time.Duration) error { return nil }
		if err := service.SetWritePolicy(WritePolicy{
			Attempts:        3,
			Backoff:         BackoffNone,
			RetryDelay:      0,
			OnAttestFailure: OnAttestFailureDefer,
		}); err != nil {
			t.Fatal(err)
		}

		origin.records = map[string]*atproto.GetRecordOutput{
			tangled.IssueCollection + "/ticket": {
				URI: "at://did:plc:repo/" + tangled.IssueCollection + "/ticket",
				CID: cidPointer(),
				Value: map[string]any{
					"$type":     tangled.IssueCollection,
					"title":     map[string]any{"$type": "org.tangled.markup.markdown#inline", "text": "Original"},
					"state":     "open",
					"createdAt": "2026-10-01T00:00:00Z",
				},
			},
		}

		calls := 0
		service.knot = &testKnotFactory{client: &scriptedKnot{
			testKnot: origin,
			handler: func(_ context.Context, _ string, input, _ any) error {
				calls++
				if calls == 1 {
					in := input.(map[string]any)
					encoded, marshalErr := json.Marshal(in["record"])
					if marshalErr != nil {
						t.Errorf("marshal concurrent record: %v", marshalErr)
					}
					var concurrent map[string]any
					_ = json.Unmarshal(encoded, &concurrent)
					concurrent["x-tngl-editor"] = "did:plc:other-editor"
					origin.records[tangled.IssueCollection+"/ticket"] = &atproto.GetRecordOutput{
						URI:   "at://did:plc:repo/" + tangled.IssueCollection + "/ticket",
						CID:   secondCIDPointer(),
						Value: concurrent,
					}
					return &atclient.APIError{StatusCode: http.StatusInternalServerError, Name: "InternalServerError"}
				}
				return &atclient.APIError{StatusCode: http.StatusConflict, Name: "InvalidSwap"}
			},
		}}

		title := "Updated"
		_, err := service.EditIssue(context.Background(), EditTicketInput{Target: migrationTarget(), Rkey: "ticket", Title: &title})
		apiErr, ok := errors.AsType[*atclient.APIError](err)
		if !ok || apiErr.Name != "InvalidSwap" {
			t.Fatalf("err = %v, want InvalidSwap when another editor wrote the matching content", err)
		}
	})
}

func TestManifestUnsafeEditsSkipRollbackAndPublicationFinishesDeclaration(t *testing.T) {
	t.Run("contributionPolicy edit does not attempt unsafe manifest rollback", func(t *testing.T) {
		service, pds, origin := migrationService(t)
		pds.putErr = &atclient.APIError{StatusCode: http.StatusServiceUnavailable, Name: "Overloaded"}
		if err := service.SetWritePolicy(WritePolicy{
			Attempts:        1,
			Backoff:         BackoffNone,
			RetryDelay:      0,
			OnAttestFailure: OnAttestFailureRollback,
		}); err != nil {
			t.Fatal(err)
		}

		origin.records = map[string]*atproto.GetRecordOutput{
			tangled.RepoCollection + "/self": {
				URI:   "at://did:plc:repo/" + tangled.RepoCollection + "/self",
				CID:   cidPointer(),
				Value: manifestValue(),
			},
		}

		policy := "members"
		_, err := service.EditRepo(context.Background(), migrationTarget(), EditRepoInput{ContributionPolicy: &policy})
		if _, ok := errors.AsType[*AttestationRollbackFailedError](err); !ok {
			t.Fatalf("err = %v, want AttestationRollbackFailedError", err)
		}
		if countMethod(origin.procedureMethods, "com.atproto.repo.putRecord") != 1 {
			t.Fatalf("unsafe manifest rollback should not run: methods=%v", origin.procedureMethods)
		}
		pending, listErr := service.ListPendingAttestations(context.Background())
		if listErr != nil || len(pending.Items) != 1 {
			t.Fatalf("pending = %+v err=%v, want 1 queued attestation for recovery", pending, listErr)
		}
	})

	t.Run("publishing private repo finishes declaration even when attestation fails in rollback mode", func(t *testing.T) {
		service, pds, origin := migrationService(t)
		if err := service.SetWritePolicy(WritePolicy{
			Attempts:        1,
			Backoff:         BackoffNone,
			RetryDelay:      0,
			OnAttestFailure: OnAttestFailureRollback,
		}); err != nil {
			t.Fatal(err)
		}

		baseView := service.appview.(testAppview)
		baseView.repo = privateTestRepo()
		pocket := map[string]json.RawMessage{
			tangled.DeclarationCollection + "/secret": json.RawMessage(`{"$type":"org.tangled.repo.declaration","repo":"did:plc:repo","createdAt":"2026-12-03T00:00:00Z"}`),
		}
		baseView.pocket = pocket
		service.appview = &scriptedAppview{
			testAppview: baseView,
			putPocket: func(context.Context, string, string, string, any) error {
				return &atclient.APIError{StatusCode: http.StatusServiceUnavailable, Name: "Overloaded"}
			},
		}
		pds.getErr = &atclient.APIError{StatusCode: http.StatusBadRequest, Name: "RecordNotFound"}
		manifest := manifestValue()
		manifest["visibility"] = "private"
		origin.records = map[string]*atproto.GetRecordOutput{
			tangled.RepoCollection + "/self": {
				URI:   "at://did:plc:repo/" + tangled.RepoCollection + "/self",
				CID:   cidPointer(),
				Value: manifest,
			},
		}

		vis := "public"
		_, err := service.EditRepo(context.Background(), Target{Handle: "owner.test", Repo: "secret"}, EditRepoInput{Visibility: &vis})
		if _, ok := errors.AsType[*AttestationRollbackFailedError](err); !ok {
			t.Fatalf("err = %v, want AttestationRollbackFailedError", err)
		}
		if countMethod(origin.procedureMethods, "com.atproto.repo.putRecord") != 1 {
			t.Fatalf("publication must not roll back manifest: methods=%v", origin.procedureMethods)
		}
		// Public declaration must have been created on the PDS and Pocket declaration removed.
		declared := false
		for _, put := range pds.puts {
			if put.Collection == tangled.DeclarationCollection && put.Rkey == "secret" {
				declared = true
			}
		}
		if !declared {
			t.Fatalf("public declaration was not created during publication: puts=%+v", pds.puts)
		}
		if _, stillInPocket := pocket[tangled.DeclarationCollection+"/secret"]; stillInPocket {
			t.Fatal("old Pocket declaration was not removed during publication")
		}
	})
}

func TestAmbiguousAttestationTimeoutReadsBackBeforeRollback(t *testing.T) {
	t.Run("skips rollback and succeeds when PDS read-back confirms attestation landed", func(t *testing.T) {
		service, pds, origin := migrationService(t)
		if err := service.SetWritePolicy(WritePolicy{
			Attempts:        1,
			Backoff:         BackoffNone,
			RetryDelay:      0,
			OnAttestFailure: OnAttestFailureRollback,
		}); err != nil {
			t.Fatal(err)
		}

		var savedRecord any
		var savedRkey string
		wrappedPDS := &scriptedPDS{
			testPDS: pds,
			putHandler: func(_ context.Context, input atproto.PutRecordInput) (string, string, error) {
				savedRkey = input.Rkey
				savedRecord = input.Record
				pds.puts = append(pds.puts, input)
				// Ambiguous 504 after PDS already saved the attestation.
				return "", "", &atclient.APIError{StatusCode: http.StatusGatewayTimeout, Name: "GatewayTimeout"}
			},
		}
		pds.getRecordHook = func(collection, rkey string) (*atproto.GetRecordOutput, error) {
			if collection == tangled.AttestationCollection && rkey == savedRkey {
				return &atproto.GetRecordOutput{
					URI:   "at://did:plc:owner/" + collection + "/" + rkey,
					CID:   cidPointer(),
					Value: savedRecord,
				}, nil
			}
			return &atproto.GetRecordOutput{
				URI:   "at://did:plc:owner/" + tangled.DeclarationCollection + "/repo",
				CID:   cidPointer(),
				Value: map[string]any{"repo": "did:plc:repo"},
			}, nil
		}
		service.sessions = testSessions{pds: wrappedPDS}

		result, err := service.CreateIssue(context.Background(), migrationTarget(), "Attested Despite Timeout", "")
		if err != nil {
			t.Fatalf("CreateIssue() error = %v, want nil when read-back confirms attestation", err)
		}
		if result.URI == "" || countMethod(origin.procedureMethods, "com.atproto.repo.deleteRecord") != 0 {
			t.Fatalf("result=%+v methods=%v, must not roll back attested write", result, origin.procedureMethods)
		}
	})

	t.Run("skips rollback and queues recovery entry when read-back is also unavailable", func(t *testing.T) {
		service, pds, origin := migrationService(t)
		if err := service.SetWritePolicy(WritePolicy{
			Attempts:        1,
			Backoff:         BackoffNone,
			RetryDelay:      0,
			OnAttestFailure: OnAttestFailureRollback,
		}); err != nil {
			t.Fatal(err)
		}

		pds.putErr = &atclient.APIError{StatusCode: http.StatusGatewayTimeout, Name: "GatewayTimeout"}
		pds.getRecordHook = func(collection, _ string) (*atproto.GetRecordOutput, error) {
			if collection == tangled.AttestationCollection {
				return nil, &atclient.APIError{StatusCode: http.StatusServiceUnavailable, Name: "Overloaded"}
			}
			return &atproto.GetRecordOutput{
				URI:   "at://did:plc:owner/" + tangled.DeclarationCollection + "/repo",
				CID:   cidPointer(),
				Value: map[string]any{"repo": "did:plc:repo"},
			}, nil
		}

		_, err := service.CreateIssue(context.Background(), migrationTarget(), "Uncertain Attestation", "")
		if _, ok := errors.AsType[*AttestationRollbackFailedError](err); !ok {
			t.Fatalf("err = %v, want AttestationRollbackFailedError", err)
		}
		if countMethod(origin.procedureMethods, "com.atproto.repo.deleteRecord") != 0 {
			t.Fatalf("must not roll back when attestation outcome is uncertain: %v", origin.procedureMethods)
		}
		pending, listErr := service.ListPendingAttestations(context.Background())
		if listErr != nil || len(pending.Items) != 1 {
			t.Fatalf("pending = %+v err=%v, want 1 recoverable pending attestation", pending, listErr)
		}
	})

	t.Run("reads back when first attempt was ambiguous 504 and retry returned definite 403", func(t *testing.T) {
		service, pds, origin := migrationService(t)
		service.writeSleep = func(context.Context, time.Duration) error { return nil }
		if err := service.SetWritePolicy(WritePolicy{
			Attempts:        2,
			Backoff:         BackoffNone,
			RetryDelay:      0,
			OnAttestFailure: OnAttestFailureRollback,
		}); err != nil {
			t.Fatal(err)
		}

		var savedRecord any
		var savedRkey string
		wrappedPDS := &scriptedPDS{
			testPDS: pds,
			putHandler: func(_ context.Context, input atproto.PutRecordInput) (string, string, error) {
				pds.puts = append(pds.puts, input)
				if savedRkey != "" {
					// Second attempt receives a definite 403 after attempt 1 already persisted.
					return "", "", &atclient.APIError{StatusCode: http.StatusForbidden, Name: "Forbidden"}
				}
				savedRkey = input.Rkey
				savedRecord = input.Record
				return "", "", &atclient.APIError{StatusCode: http.StatusGatewayTimeout, Name: "GatewayTimeout"}
			},
		}
		pds.getRecordHook = func(collection, rkey string) (*atproto.GetRecordOutput, error) {
			if collection == tangled.AttestationCollection && rkey == savedRkey {
				return &atproto.GetRecordOutput{
					URI:   "at://did:plc:owner/" + collection + "/" + rkey,
					CID:   cidPointer(),
					Value: savedRecord,
				}, nil
			}
			return &atproto.GetRecordOutput{
				URI:   "at://did:plc:owner/" + tangled.DeclarationCollection + "/repo",
				CID:   cidPointer(),
				Value: map[string]any{"repo": "did:plc:repo"},
			}, nil
		}
		service.sessions = testSessions{pds: wrappedPDS}

		result, err := service.CreateIssue(context.Background(), migrationTarget(), "Ambiguous Then 403", "")
		if err != nil {
			t.Fatalf("CreateIssue() error = %v, want nil when read-back confirms attestation", err)
		}
		if result.URI == "" || countMethod(origin.procedureMethods, "com.atproto.repo.deleteRecord") != 0 {
			t.Fatalf("result=%+v methods=%v, must not delete attested ticket", result, origin.procedureMethods)
		}
	})

	t.Run("reports queue persistence failure instead of claiming queued recovery", func(t *testing.T) {
		service, pds, origin := migrationService(t)
		// Point attestationDirectory at a regular file so MkdirAll fails deterministically.
		blockerFile := t.TempDir() + "/not-a-dir"
		if err := os.WriteFile(blockerFile, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		service.attestationDirectory = blockerFile
		if err := service.SetWritePolicy(WritePolicy{
			Attempts:        1,
			Backoff:         BackoffNone,
			RetryDelay:      0,
			OnAttestFailure: OnAttestFailureRollback,
		}); err != nil {
			t.Fatal(err)
		}

		pds.putErr = &atclient.APIError{StatusCode: http.StatusGatewayTimeout, Name: "GatewayTimeout"}
		pds.getRecordHook = func(collection, _ string) (*atproto.GetRecordOutput, error) {
			if collection == tangled.AttestationCollection {
				return nil, &atclient.APIError{StatusCode: http.StatusServiceUnavailable, Name: "Overloaded"}
			}
			return &atproto.GetRecordOutput{
				URI:   "at://did:plc:owner/" + tangled.DeclarationCollection + "/repo",
				CID:   cidPointer(),
				Value: map[string]any{"repo": "did:plc:repo"},
			}, nil
		}

		_, err := service.CreateIssue(context.Background(), migrationTarget(), "Queue Disk Failure", "")
		failed, ok := errors.AsType[*AttestationRollbackFailedError](err)
		if !ok {
			t.Fatalf("err = %v, want AttestationRollbackFailedError", err)
		}
		if strings.Contains(failed.Error(), "and queued pending attestation") || !strings.Contains(failed.Error(), "queuing pending attestation failed") {
			t.Fatalf("error message falsely claimed recovery was queued: %v", failed)
		}
		if countMethod(origin.procedureMethods, "com.atproto.repo.deleteRecord") != 0 {
			t.Fatalf("must not roll back when attestation outcome is uncertain: %v", origin.procedureMethods)
		}
	})
}

func TestDeferredWritePersistsPendingEntryBeforeChangeLookup(t *testing.T) {
	service, pds, origin := migrationService(t)
	pds.putErr = &atclient.APIError{StatusCode: http.StatusServiceUnavailable, Name: "Overloaded"}
	origin.receipt = knot.Receipt{
		URI: "at://did:plc:repo/" + tangled.IssueCollection + "/3m2zq4c6pmk2a",
		CID: testCID,
	}

	seenOnDiskDuringLookup := false
	service.knot = &testKnotFactory{client: &versionCallbackKnot{
		testKnot: origin,
		onList: func() {
			pending, err := service.ListPendingAttestations(context.Background())
			if err == nil && len(pending.Items) == 1 {
				seenOnDiskDuringLookup = true
			}
		},
	}}

	result, err := service.CreateIssue(context.Background(), migrationTarget(), "Persist First", "")
	if err != nil || len(result.Warnings) != 1 {
		t.Fatalf("result=%+v err=%v", result, err)
	}
	if !seenOnDiskDuringLookup {
		t.Fatal("pending attestation was not persisted before ListRecordVersions history lookup")
	}
}

type versionCallbackKnot struct {
	*testKnot

	onList func()
}

func (k *versionCallbackKnot) ListRecordVersions(_ context.Context, uri, _ string) (*knot.RecordVersions, error) {
	if k.onList != nil {
		k.onList()
	}
	return &knot.RecordVersions{URI: uri}, nil
}

func TestDeleteRetryDoesNotFalselyConfirmWithoutPriorDispatchOrAbsenceCheck(t *testing.T) {
	t.Run("does not confirm rollback when first delete attempt failed in service auth", func(t *testing.T) {
		service, pds, origin := migrationService(t)
		service.writeSleep = func(context.Context, time.Duration) error { return nil }
		pds.putErr = &atclient.APIError{StatusCode: http.StatusServiceUnavailable, Name: "Overloaded"}
		if err := service.SetWritePolicy(WritePolicy{
			Attempts:        1,
			Backoff:         BackoffNone,
			RetryDelay:      0,
			OnAttestFailure: OnAttestFailureRollback,
		}); err != nil {
			t.Fatal(err)
		}

		deleteAuthCalls := 0
		wrappedPDS := &scriptedPDS{
			testPDS: pds,
			authHandler: func(ctx context.Context, audience, method string) (string, error) {
				if method == "com.atproto.repo.deleteRecord" {
					deleteAuthCalls++
					if deleteAuthCalls == 1 {
						return "", &atclient.APIError{StatusCode: http.StatusServiceUnavailable, Name: "Overloaded"}
					}
				}
				return pds.GetServiceAuth(ctx, audience, method)
			},
		}
		service.sessions = testSessions{pds: wrappedPDS}

		service.knot = &testKnotFactory{client: &scriptedKnot{
			testKnot: origin,
			handler: func(ctx context.Context, method string, input, out any) error {
				if method == "com.atproto.repo.deleteRecord" {
					return &atclient.APIError{StatusCode: http.StatusNotFound, Name: "RecordNotFound"}
				}
				return origin.Procedure(ctx, method, input, out)
			},
		}}

		_, err := service.CreateIssue(context.Background(), migrationTarget(), "No False Delete Confirm", "")
		if _, ok := errors.AsType[*AttestationRollbackFailedError](err); !ok {
			t.Fatalf("err = %v, want AttestationRollbackFailedError", err)
		}
	})

	t.Run("does not confirm rollback when GetRecord shows record still exists", func(t *testing.T) {
		service, pds, origin := migrationService(t)
		service.writeSleep = func(context.Context, time.Duration) error { return nil }
		pds.putErr = &atclient.APIError{StatusCode: http.StatusServiceUnavailable, Name: "Overloaded"}
		if err := service.SetWritePolicy(WritePolicy{
			Attempts:        1,
			Backoff:         BackoffNone,
			RetryDelay:      0,
			OnAttestFailure: OnAttestFailureRollback,
		}); err != nil {
			t.Fatal(err)
		}

		deleteCalls := 0
		origin.records = map[string]*atproto.GetRecordOutput{
			tangled.IssueCollection + "/3m2zq4c6pmk2a": {
				URI:   "at://did:plc:repo/" + tangled.IssueCollection + "/3m2zq4c6pmk2a",
				CID:   cidPointer(),
				Value: ticketRecord("Still There", "", ""),
			},
		}
		service.knot = &testKnotFactory{client: &scriptedKnot{
			testKnot: origin,
			handler: func(ctx context.Context, method string, input, out any) error {
				if method == "com.atproto.repo.deleteRecord" {
					deleteCalls++
					if deleteCalls == 1 {
						return &atclient.APIError{StatusCode: http.StatusInternalServerError, Name: "InternalServerError"}
					}
					return &atclient.APIError{StatusCode: http.StatusNotFound, Name: "RecordNotFound"}
				}
				return origin.Procedure(ctx, method, input, out)
			},
		}}

		_, err := service.CreateIssue(context.Background(), migrationTarget(), "Still There", "")
		if _, ok := errors.AsType[*AttestationRollbackFailedError](err); !ok {
			t.Fatalf("err = %v, want AttestationRollbackFailedError when record still exists", err)
		}
	})
}
