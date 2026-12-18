package backend

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/bluesky-social/indigo/atproto/atclient"
	"github.com/bluesky-social/indigo/atproto/syntax"

	"github.com/alyraffauf/tg/atproto"
	"github.com/alyraffauf/tg/internal/fsutil"
	"github.com/alyraffauf/tg/knot"
	"github.com/alyraffauf/tg/tangled"
)

func NowString() string { return time.Now().UTC().Format(time.RFC3339) }

type AttestationEntry struct {
	Rkey    string `json:"rkey"`
	Subject struct {
		URI string `json:"uri"`
		CID string `json:"cid"`
	} `json:"subject"`
	Change    string `json:"change,omitempty"`
	Private   bool   `json:"private,omitempty"`
	CreatedAt string `json:"createdAt"`
}

type AttestationListResult struct {
	Items    []AttestationEntry `json:"items"`
	Warnings []string           `json:"warnings,omitempty"`
}

type AttestationRetryResult struct {
	Retried  int      `json:"retried"`
	Pending  int      `json:"pending"`
	Warnings []string `json:"warnings,omitempty"`
}

func (s *Client) AttestationDir(actor string) (string, error) {
	root := s.AttestationDirectory
	if root == "" {
		root = os.Getenv("XDG_STATE_HOME")
		if root == "" {
			home, err := os.UserHomeDir()
			if err != nil {
				return "", err
			}
			root = filepath.Join(home, ".local", "state")
		}
		root = filepath.Join(root, "tg", "attestations")
	}
	digest := sha256.Sum256([]byte(actor))
	return filepath.Join(root, hex.EncodeToString(digest[:])), nil
}

func NewAttestationEntry(receipt knot.Receipt, private bool) (AttestationEntry, error) {
	var clock [2]byte
	if _, err := rand.Read(clock[:]); err != nil {
		return AttestationEntry{}, err
	}
	entry := AttestationEntry{
		Rkey:      string(syntax.NewTIDNow(uint(clock[0])<<2 | uint(clock[1]&3))),
		Change:    receipt.Change,
		Private:   private,
		CreatedAt: NowString(),
	}
	entry.Subject.URI = receipt.URI
	entry.Subject.CID = receipt.CID
	return entry, nil
}

func (s *Client) WritePendingAttestation(actor string, entry AttestationEntry) (string, error) {
	return s.persistPendingAttestation(actor, entry, false)
}

func (s *Client) ReplacePendingAttestation(actor string, entry AttestationEntry) (string, error) {
	return s.persistPendingAttestation(actor, entry, true)
}

func (s *Client) persistPendingAttestation(actor string, entry AttestationEntry, overwrite bool) (string, error) {
	dir, err := s.AttestationDir(actor)
	if err != nil {
		return "", err
	}
	if err = os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	data, err := json.Marshal(entry)
	if err != nil {
		return "", err
	}
	file, err := os.CreateTemp(dir, ".pending-")
	if err != nil {
		return "", err
	}
	temporary := file.Name()
	defer func() { _ = os.Remove(temporary) }()
	if err = file.Chmod(0o600); err != nil {
		_ = file.Close()
		return "", err
	}
	if _, err = file.Write(data); err != nil {
		_ = file.Close()
		return "", err
	}
	if err = file.Sync(); err != nil {
		_ = file.Close()
		return "", err
	}
	if err = file.Close(); err != nil {
		return "", err
	}
	path := filepath.Join(dir, entry.Rkey+".json")
	if overwrite {
		if err = os.Rename(temporary, path); err != nil {
			return "", err
		}
	} else {
		if err = os.Link(temporary, path); err != nil {
			return "", err
		}
	}
	if err = fsutil.SyncDir(dir); err != nil {
		return "", err
	}
	return path, nil
}

func (s *Client) putAttestationOnce(ctx context.Context, pds PDSClient, actor string, entry AttestationEntry) (string, bool, error) {
	record := map[string]any{"$type": tangled.AttestationCollection, "subject": entry.Subject, "createdAt": entry.CreatedAt}
	if entry.Change != "" {
		record["change"] = entry.Change
	}
	attemptCtx, cancel := context.WithTimeout(ctx, s.RequestTimeout())
	defer cancel()
	if entry.Private {
		// Private repository attestations must stay in Pocket and never touch the public PDS.
		tokenCtx, tokenMeta := atproto.WithWriteAttemptMeta(attemptCtx)
		token, err := pds.GetServiceAuth(tokenCtx, tangled.DefaultPocketAudience, "com.bad-example.pocket.putRecord")
		if err != nil {
			return tokenMeta.RetryAfter(), true, WrapPrivateAuthError("could not authorize writing to Pocket", err)
		}
		rpcCtx, meta := atproto.WithWriteAttemptMeta(attemptCtx)
		if err = s.Appview.PutPocketRecord(rpcCtx, token, tangled.AttestationCollection, entry.Rkey, record); err != nil {
			return meta.RetryAfter(), ErrorNeverReachedServer(err, meta), err
		}
		return "", false, nil
	}
	rpcCtx, meta := atproto.WithWriteAttemptMeta(attemptCtx)
	if _, _, err := pds.PutRecord(rpcCtx, atproto.PutRecordInput{Repo: actor, Collection: tangled.AttestationCollection, Rkey: entry.Rkey, Record: record}); err != nil {
		return meta.RetryAfter(), ErrorNeverReachedServer(err, meta), err
	}
	return "", false, nil
}

func (s *Client) PutAttestationWithOutcome(ctx context.Context, pds PDSClient, actor string, entry AttestationEntry, policy WritePolicy) (bool, error) {
	anyAmbiguous := false
	err := s.RetryWrite(
		ctx,
		policy.Attempts,
		policy,
		func(error, bool) bool { return true },
		func(int) (string, bool, error) {
			retryAfter, neverReached, putErr := s.putAttestationOnce(ctx, pds, actor, entry)
			if putErr != nil && !neverReached && !IsDefiniteRejection(putErr) {
				anyAmbiguous = true
			}
			return retryAfter, neverReached, putErr
		},
	)
	return !anyAmbiguous, err
}

func (s *Client) VerifyAttestationLanded(ctx context.Context, pds PDSClient, actor string, entry AttestationEntry) (landed, absent bool) {
	readCtx, cancel := context.WithTimeout(ctx, s.RequestTimeout())
	defer cancel()
	var raw []byte
	if entry.Private {
		found, err := s.getPocketRecord(readCtx, pds, tangled.AttestationCollection, entry.Rkey)
		if err != nil {
			return false, IsRecordNotFound(err)
		}
		if found == nil {
			return false, false
		}
		raw = found.Value
	} else {
		found, err := pds.GetRecord(readCtx, actor, tangled.AttestationCollection, entry.Rkey)
		if err != nil {
			return false, IsRecordNotFound(err)
		}
		if found == nil {
			return false, false
		}
		var marshalErr error
		raw, marshalErr = json.Marshal(found.Value)
		if marshalErr != nil {
			return false, false
		}
	}
	var decoded struct {
		Subject struct {
			URI string `json:"uri"`
			CID string `json:"cid"`
		} `json:"subject"`
	}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return false, false
	}
	if decoded.Subject.URI == entry.Subject.URI && decoded.Subject.CID == entry.Subject.CID {
		return true, false
	}
	return false, false
}

func (s *Client) attestEntry(ctx context.Context, pds PDSClient, actor string, entry AttestationEntry, path string) error {
	if _, err := s.PutAttestationWithOutcome(ctx, pds, actor, entry, s.WritePolicy()); err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// PendingAttestations reads the actor's queue. An entry that cannot be read
// or validated is left on disk and reported as a warning so it neither blocks
// the valid entries nor disappears from view.
func (s *Client) PendingAttestations(actor string) (items []AttestationEntry, dir string, warnings []string, err error) {
	dir, err = s.AttestationDir(actor)
	if err != nil {
		return nil, "", nil, err
	}
	files, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return []AttestationEntry{}, dir, nil, nil
	}
	if err != nil {
		return nil, "", nil, err
	}
	items = make([]AttestationEntry, 0, len(files))
	for _, file := range files {
		if file.IsDir() || !strings.HasSuffix(file.Name(), ".json") {
			continue
		}
		path := filepath.Join(dir, file.Name())
		entry, err := readPendingAttestation(path)
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("skipped unreadable pending attestation %s (left in place): %v", path, err))
			continue
		}
		items = append(items, entry)
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Rkey < items[j].Rkey })
	return items, dir, warnings, nil
}

func readPendingAttestation(path string) (AttestationEntry, error) {
	var entry AttestationEntry
	//nolint:gosec // path is an attestation file within the actor's attestation directory.
	data, err := os.ReadFile(path)
	if err != nil {
		return entry, err
	}
	if err := json.Unmarshal(data, &entry); err != nil {
		return entry, err
	}
	if entry.Rkey+".json" != filepath.Base(path) {
		return entry, fmt.Errorf("record key %q does not match file name", entry.Rkey)
	}
	if _, err := syntax.ParseTID(entry.Rkey); err != nil {
		return entry, err
	}
	if _, err := syntax.ParseATURI(entry.Subject.URI); err != nil {
		return entry, err
	}
	if _, err := syntax.ParseCID(entry.Subject.CID); err != nil {
		return entry, err
	}
	return entry, nil
}

func (s *Client) ListPendingAttestations(ctx context.Context) (*AttestationListResult, error) {
	actor, err := s.Sessions.CurrentDID(ctx)
	if err != nil {
		return nil, err
	}
	items, _, warnings, err := s.PendingAttestations(actor)
	if err != nil {
		return nil, err
	}
	return &AttestationListResult{Items: items, Warnings: warnings}, nil
}

// RetryPendingAttestations re-puts every valid queued attestation. Pending
// counts everything still queued afterwards, including entries that could not
// be read.
func (s *Client) RetryPendingAttestations(ctx context.Context) (*AttestationRetryResult, error) {
	pds, actor, err := s.AuthenticatedPDS(ctx)
	if err != nil {
		return nil, err
	}
	items, dir, warnings, err := s.PendingAttestations(actor)
	if err != nil {
		return nil, err
	}
	result := &AttestationRetryResult{Pending: len(warnings) + len(items), Warnings: warnings}
	for _, entry := range items {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		if err := s.attestEntry(ctx, pds, actor, entry, filepath.Join(dir, entry.Rkey+".json")); err != nil {
			result.Warnings = append(result.Warnings, fmt.Sprintf("%s: %v", entry.Subject.URI, err))
		} else {
			result.Pending--
			result.Retried++
		}
	}
	return result, nil
}

func (r *AttestationListResult) MutationWarnings() []string { return r.Warnings }

func (r *AttestationRetryResult) MutationWarnings() []string { return r.Warnings }

// BackoffStrategy controls how the delay between write retries grows.
type BackoffStrategy string

const (
	// BackoffNone retries immediately without waiting (unless Retry-After is set).
	BackoffNone BackoffStrategy = "none"
	// BackoffConstant waits RetryDelay between retries.
	BackoffConstant BackoffStrategy = "constant"
	// BackoffExponential doubles the delay on each retry with jitter up to MaxBackoff.
	BackoffExponential BackoffStrategy = "exponential"
)

// OnAttestFailure controls what happens when a knot write succeeds but its
// PDS/Pocket attestation fails after exhausting retries.
type OnAttestFailure string

const (
	// OnAttestFailureDefer keeps the knot write and queues the attestation for
	// `tg auth attestations retry`.
	OnAttestFailureDefer OnAttestFailure = "defer"
	// OnAttestFailureRollback undoes the knot write when safe (deletes created
	// records or restores the previous record snapshot).
	OnAttestFailureRollback OnAttestFailure = "rollback"
	// OnAttestFailureKeep keeps the knot write without queuing the attestation.
	OnAttestFailureKeep OnAttestFailure = "keep"
)

const (
	// DefaultWriteAttempts is the default total attempts per write step (1 disables retries).
	DefaultWriteAttempts = 1
	// MaxWriteAttempts bounds configured write attempts to prevent unbounded retry loops.
	MaxWriteAttempts = 10
	// DefaultWriteBackoff is the default retry backoff strategy.
	DefaultWriteBackoff = BackoffExponential
	// DefaultWriteRetryDelay is the default initial delay before the first retry.
	DefaultWriteRetryDelay = 250 * time.Millisecond
	// MaxWriteRetryDelay caps the configured initial retry delay.
	MaxWriteRetryDelay = 30 * time.Second
	// DefaultWriteMaxBackoff caps computed exponential backoff delays.
	DefaultWriteMaxBackoff = 8 * time.Second
	// DefaultWriteMaxWait caps the longest server Retry-After delay honored before giving up.
	DefaultWriteMaxWait = 30 * time.Second
	// DefaultOnAttestFailure preserves tg's existing deferred-queue behavior by default.
	DefaultOnAttestFailure = OnAttestFailureDefer
)

// WritePolicy configures bounded retries, backoff, and attestation failure
// handling for knot writes, merges, and attestations.
type WritePolicy struct {
	Attempts        int
	Backoff         BackoffStrategy
	RetryDelay      time.Duration
	MaxBackoff      time.Duration
	MaxWait         time.Duration
	OnAttestFailure OnAttestFailure
}

// DefaultWritePolicy returns the default write policy.
func DefaultWritePolicy() WritePolicy {
	return WritePolicy{
		Attempts:        DefaultWriteAttempts,
		Backoff:         DefaultWriteBackoff,
		RetryDelay:      DefaultWriteRetryDelay,
		MaxBackoff:      DefaultWriteMaxBackoff,
		MaxWait:         DefaultWriteMaxWait,
		OnAttestFailure: DefaultOnAttestFailure,
	}
}

// ParseBackoffStrategy parses a write backoff strategy name.
func ParseBackoffStrategy(raw string) (BackoffStrategy, error) {
	switch BackoffStrategy(strings.ToLower(strings.TrimSpace(raw))) {
	case BackoffExponential:
		return BackoffExponential, nil
	case BackoffNone:
		return BackoffNone, nil
	case BackoffConstant:
		return BackoffConstant, nil
	default:
		return "", fmt.Errorf("invalid write backoff %q (expected \"none\", \"constant\", or \"exponential\")", raw)
	}
}

// ParseOnAttestFailure parses an attestation failure handling mode.
func ParseOnAttestFailure(raw string) (OnAttestFailure, error) {
	switch OnAttestFailure(strings.ToLower(strings.TrimSpace(raw))) {
	case OnAttestFailureDefer:
		return OnAttestFailureDefer, nil
	case OnAttestFailureRollback:
		return OnAttestFailureRollback, nil
	case OnAttestFailureKeep:
		return OnAttestFailureKeep, nil
	default:
		return "", fmt.Errorf("invalid on-attest-failure mode %q (expected \"defer\", \"rollback\", or \"keep\")", raw)
	}
}

// ValidateWritePolicy verifies that a WritePolicy is bounded and well-formed.
func ValidateWritePolicy(policy WritePolicy) error {
	if policy.Attempts < 1 || policy.Attempts > MaxWriteAttempts {
		return fmt.Errorf("invalid write retries %d: must be between 1 and %d", policy.Attempts, MaxWriteAttempts)
	}
	switch policy.Backoff {
	case BackoffNone, BackoffConstant, BackoffExponential:
	default:
		return fmt.Errorf("invalid write backoff %q (expected \"none\", \"constant\", or \"exponential\")", policy.Backoff)
	}
	if policy.RetryDelay < 0 || policy.RetryDelay > MaxWriteRetryDelay {
		return fmt.Errorf("invalid write retry-delay %s: must be between 0s and %s", policy.RetryDelay, MaxWriteRetryDelay)
	}
	if policy.MaxBackoff < 0 {
		return fmt.Errorf("invalid write max-backoff %s: must not be negative", policy.MaxBackoff)
	}
	if policy.MaxWait < 0 {
		return fmt.Errorf("invalid write max-wait %s: must not be negative", policy.MaxWait)
	}
	switch policy.OnAttestFailure {
	case OnAttestFailureDefer, OnAttestFailureRollback, OnAttestFailureKeep:
	default:
		return fmt.Errorf("invalid on-attest-failure mode %q (expected \"defer\", \"rollback\", or \"keep\")", policy.OnAttestFailure)
	}
	return nil
}

func (p WritePolicy) normalized() WritePolicy {
	out := p
	if out.Attempts <= 0 {
		out.Attempts = DefaultWriteAttempts
	}
	if out.Attempts > MaxWriteAttempts {
		out.Attempts = MaxWriteAttempts
	}
	if out.Backoff == "" {
		out.Backoff = DefaultWriteBackoff
	}
	if out.RetryDelay < 0 {
		out.RetryDelay = DefaultWriteRetryDelay
	}
	if out.MaxBackoff <= 0 {
		out.MaxBackoff = max(DefaultWriteMaxBackoff, out.RetryDelay)
	}
	if out.MaxWait <= 0 {
		out.MaxWait = DefaultWriteMaxWait
	}
	if out.OnAttestFailure == "" {
		out.OnAttestFailure = DefaultOnAttestFailure
	}
	return out
}

// MaybeWrittenError indicates a non-idempotent write failed transiently after
// it may have reached the server, so tg refused to retry to prevent duplicates.
type MaybeWrittenError struct {
	Method string
	Err    error
}

func (e *MaybeWrittenError) Error() string {
	return fmt.Sprintf("%s may have written on the server before failing, so it was not retried; inspect the repository before retrying: %v", e.Method, e.Err)
}

func (e *MaybeWrittenError) Unwrap() error { return e.Err }

// AttestationRolledBackError indicates attestation failed after retries and
// the knot write was rolled back cleanly.
type AttestationRolledBackError struct {
	URI   string
	Cause error
}

func (e *AttestationRolledBackError) Error() string {
	return fmt.Sprintf("attestation failed for %s and the knot write was rolled back: %v", e.URI, e.Cause)
}

func (e *AttestationRolledBackError) Unwrap() error { return e.Cause }

// AttestationRollbackFailedError indicates attestation failed after retries
// and rolling back the knot write also failed (or was unsafe).
type AttestationRollbackFailedError struct {
	URI         string
	CID         string
	Cause       error
	RollbackErr error
}

func (e *AttestationRollbackFailedError) Error() string {
	return fmt.Sprintf("attestation failed for %s (%s): %v; rollback also failed: %v", e.URI, e.CID, e.Cause, e.RollbackErr)
}

func (e *AttestationRollbackFailedError) Unwrap() []error {
	return []error{e.Cause, e.RollbackErr}
}

func (s *Client) WritePolicy() WritePolicy {
	if s == nil {
		return DefaultWritePolicy()
	}
	if !s.writePolicySet {
		return DefaultWritePolicy()
	}
	return s.writePolicyCfg.normalized()
}

func (s *Client) writeClockNow() time.Time {
	if s != nil && s.writeNow != nil {
		return s.writeNow()
	}
	return time.Now()
}

func (s *Client) sleepWrite(ctx context.Context, d time.Duration) error {
	if s != nil && s.WriteSleep != nil {
		return s.WriteSleep(ctx, d)
	}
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

func (s *Client) writeJitterFraction() float64 {
	if s != nil && s.writeRandFloat != nil {
		f := s.writeRandFloat()
		if f < 0 {
			return 0
		}
		if f > 1 {
			return 1
		}
		return f
	}
	var raw [8]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return 0.5
	}
	// Uniform in [0, 1) using the top 53 bits.
	return float64(binary.BigEndian.Uint64(raw[:])>>11) / (1 << 53)
}

func (s *Client) writeRetryDelay(policy WritePolicy, retryIndex int, retryAfterHeader string) (time.Duration, bool) {
	if parsed, ok := atproto.ParseRetryAfter(retryAfterHeader, s.writeClockNow()); ok {
		if parsed > policy.MaxWait {
			return 0, false
		}
		return parsed, true
	}
	return s.computedBackoff(policy, retryIndex), true
}

func (s *Client) computedBackoff(policy WritePolicy, retryIndex int) time.Duration {
	switch policy.Backoff {
	case BackoffNone:
		return 0
	case BackoffConstant:
		return policy.RetryDelay
	case BackoffExponential:
		if policy.RetryDelay <= 0 {
			return 0
		}
		ceiling := max(policy.MaxBackoff, policy.RetryDelay)
		delay := policy.RetryDelay
		for range retryIndex {
			if delay >= ceiling/2 {
				delay = ceiling
				break
			}
			delay *= 2
		}
		// Equal jitter in [delay/2, delay] keeps retries spread out without exceeding ceiling.
		half := delay / 2
		jitter := time.Duration(float64(delay-half) * s.writeJitterFraction())
		return min(half+jitter, ceiling)
	default:
		return 0
	}
}

func (s *Client) RetryWrite(
	ctx context.Context,
	maxAttempts int,
	policy WritePolicy,
	canRetry func(err error, neverReached bool) bool,
	op func(attempt int) (retryAfter string, neverReached bool, err error),
) error {
	if maxAttempts < 1 {
		maxAttempts = 1
	}
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		retryAfter, neverReached, err := op(attempt)
		if err == nil {
			return nil
		}
		if attempt == maxAttempts || !isTransientWriteError(ctx, err) || !canRetry(err, neverReached) {
			return err
		}
		wait, ok := s.writeRetryDelay(policy, attempt-1, retryAfter)
		if !ok {
			return err
		}
		if sleepErr := s.sleepWrite(ctx, wait); sleepErr != nil {
			return sleepErr
		}
	}
	return nil
}

type transientError interface {
	error
	IsTransient() bool
}

type neverReachedError interface {
	error
	NeverReachedServer() bool
}

func isTransientWriteError(ctx context.Context, err error) bool {
	if err == nil || ctx.Err() != nil {
		return false
	}
	if apiErr, ok := errors.AsType[*atclient.APIError](err); ok {
		return apiErr.StatusCode == http.StatusRequestTimeout ||
			apiErr.StatusCode == http.StatusTooManyRequests ||
			(apiErr.StatusCode >= http.StatusInternalServerError && apiErr.StatusCode < 600)
	}
	if custom, ok := errors.AsType[transientError](err); ok {
		return custom.IsTransient()
	}
	if _, ok := errors.AsType[*url.Error](err); ok {
		return true
	}
	if _, ok := errors.AsType[net.Error](err); ok {
		return true
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}
	return isTransientSyscall(err)
}

func isTransientSyscall(err error) bool {
	return errors.Is(err, syscall.ECONNREFUSED) ||
		errors.Is(err, syscall.ECONNRESET) ||
		errors.Is(err, syscall.ECONNABORTED) ||
		errors.Is(err, syscall.EPIPE) ||
		errors.Is(err, syscall.ETIMEDOUT) ||
		errors.Is(err, syscall.EHOSTUNREACH) ||
		errors.Is(err, syscall.ENETUNREACH)
}

func ErrorNeverReachedServer(err error, meta *atproto.WriteAttemptMeta) bool {
	if apiErr, ok := errors.AsType[*atclient.APIError](err); ok {
		if apiErr.StatusCode == http.StatusTooManyRequests && apiErr.Name == "RateLimitExceeded" {
			return true
		}
		if apiErr.StatusCode == http.StatusServiceUnavailable && (apiErr.Name == "Overloaded" || apiErr.Name == "Warming") {
			return true
		}
		return false
	}
	if custom, ok := errors.AsType[neverReachedError](err); ok {
		return custom.NeverReachedServer()
	}
	if _, ok := errors.AsType[*net.DNSError](err); ok {
		return true
	}
	if errors.Is(err, syscall.ECONNREFUSED) ||
		errors.Is(err, syscall.EHOSTUNREACH) ||
		errors.Is(err, syscall.ENETUNREACH) {
		return true
	}
	if opErr, ok := errors.AsType[*net.OpError](err); ok && opErr.Op == "dial" {
		return true
	}
	return meta != nil && meta.FailedBeforeSend()
}

func IsAmbiguousWriteError(ctx context.Context, err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	return isTransientWriteError(ctx, err)
}

func IsSwapConflict(err error) bool {
	apiErr, ok := errors.AsType[*atclient.APIError](err)
	if !ok {
		return false
	}
	return apiErr.StatusCode == http.StatusConflict ||
		apiErr.Name == "InvalidSwap" ||
		apiErr.Name == "Conflict"
}
