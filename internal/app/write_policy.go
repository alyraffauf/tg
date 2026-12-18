package app

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"syscall"
	"time"

	"github.com/bluesky-social/indigo/atproto/atclient"

	"github.com/alyraffauf/tg/atproto"
)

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

func (s *Service) writePolicy() WritePolicy {
	if s == nil {
		return DefaultWritePolicy()
	}
	if !s.writePolicySet {
		return DefaultWritePolicy()
	}
	return s.writePolicyCfg.normalized()
}

func (s *Service) writeClockNow() time.Time {
	if s != nil && s.writeNow != nil {
		return s.writeNow()
	}
	return time.Now()
}

func (s *Service) sleepWrite(ctx context.Context, d time.Duration) error {
	if s != nil && s.writeSleep != nil {
		return s.writeSleep(ctx, d)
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

func (s *Service) writeJitterFraction() float64 {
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

func (s *Service) writeRetryDelay(policy WritePolicy, retryIndex int, retryAfterHeader string) (time.Duration, bool) {
	if parsed, ok := atproto.ParseRetryAfter(retryAfterHeader, s.writeClockNow()); ok {
		if parsed > policy.MaxWait {
			return 0, false
		}
		return parsed, true
	}
	return s.computedBackoff(policy, retryIndex), true
}

func (s *Service) computedBackoff(policy WritePolicy, retryIndex int) time.Duration {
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

func (s *Service) retryWrite(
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

func errorNeverReachedServer(err error, meta *atproto.WriteAttemptMeta) bool {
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

func isAmbiguousWriteError(ctx context.Context, err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	return isTransientWriteError(ctx, err)
}

func isSwapConflict(err error) bool {
	apiErr, ok := errors.AsType[*atclient.APIError](err)
	if !ok {
		return false
	}
	return apiErr.StatusCode == http.StatusConflict ||
		apiErr.Name == "InvalidSwap" ||
		apiErr.Name == "Conflict"
}
