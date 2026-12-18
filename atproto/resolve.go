package atproto

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"time"

	"github.com/bluesky-social/indigo/atproto/identity"
	"github.com/bluesky-social/indigo/atproto/syntax"
	"github.com/bluesky-social/indigo/util/ssrf"

	"github.com/alyraffauf/tg/internal/logutil"
)

// DefaultResolveTimeout is the default timeout for identity resolution and
// directory lookups when no explicit timeout is configured.
const DefaultResolveTimeout = 30 * time.Second

// NewHTTPClient returns an HTTP client whose request, dial, and TLS handshake
// timeouts are bounded by timeout. A non-positive timeout uses
// DefaultResolveTimeout.
func NewHTTPClient(timeout time.Duration) *http.Client {
	return NewHTTPClientWithLogger(timeout, nil)
}

// NewHTTPClientWithLogger returns an HTTP client like NewHTTPClient with
// optional graduated HTTP request/retry diagnostics written to httpLogger.
func NewHTTPClientWithLogger(timeout time.Duration, httpLogger *slog.Logger) *http.Client {
	if timeout <= 0 {
		timeout = DefaultResolveTimeout
	}
	var transport *http.Transport
	if base, ok := http.DefaultTransport.(*http.Transport); ok {
		transport = base.Clone()
	} else {
		transport = &http.Transport{
			Proxy:                 http.ProxyFromEnvironment,
			ForceAttemptHTTP2:     true,
			MaxIdleConns:          100,
			IdleConnTimeout:       90 * time.Second,
			ExpectContinueTimeout: 1 * time.Second,
		}
	}
	dialer := &net.Dialer{
		Timeout:   timeout,
		KeepAlive: 30 * time.Second,
	}
	transport.DialContext = dialer.DialContext
	transport.TLSHandshakeTimeout = timeout
	var rt http.RoundTripper = transport
	if httpLogger != nil {
		rt = &logutil.LoggingTransport{Base: rt, Logger: httpLogger}
	}
	return &http.Client{
		Timeout:   timeout,
		Transport: &RetryTransport{Base: rt, Logger: httpLogger},
	}
}

// NewPublicHTTPClient returns an HTTP client whose dialer rejects loopback,
// link-local, private, and unspecified addresses, ignores environment proxies,
// and refuses redirects.
func NewPublicHTTPClient(timeout time.Duration) *http.Client {
	return NewRestrictedHTTPClientWithLogger(timeout, false, nil)
}

// NewPublicHTTPClientWithLogger returns a public-only HTTP client with optional
// graduated HTTP diagnostics.
func NewPublicHTTPClientWithLogger(timeout time.Duration, httpLogger *slog.Logger) *http.Client {
	return NewRestrictedHTTPClientWithLogger(timeout, false, httpLogger)
}

// NewRestrictedHTTPClient returns an HTTP client that always ignores
// environment proxies and refuses redirects. When allowPrivate is false, it
// also restricts dialing to public IP addresses via ssrf.PublicOnlyDialer.
func NewRestrictedHTTPClient(timeout time.Duration, allowPrivate bool) *http.Client {
	return NewRestrictedHTTPClientWithLogger(timeout, allowPrivate, nil)
}

// NewRestrictedHTTPClientWithLogger returns a restricted HTTP client with
// optional graduated HTTP diagnostics.
func NewRestrictedHTTPClientWithLogger(timeout time.Duration, allowPrivate bool, httpLogger *slog.Logger) *http.Client {
	client := NewHTTPClientWithLogger(timeout, httpLogger)
	if transport := unwrapHTTPTransport(client.Transport); transport != nil {
		transport.Proxy = nil
		if !allowPrivate {
			ssrfDialer := ssrf.PublicOnlyDialer()
			ssrfDialer.Timeout = client.Timeout
			transport.DialContext = ssrfDialer.DialContext
		}
	}
	client.CheckRedirect = func(*http.Request, []*http.Request) error {
		return errors.New("redirects are not allowed for restricted requests")
	}
	return client
}

// NewPublicDirectory returns an identity.Directory whose HTTP and PLC lookups
// both enforce public-only dialing, disabled proxies, and no redirects.
func NewPublicDirectory(timeout time.Duration) identity.Directory {
	return NewPublicDirectoryWithLogger(timeout, nil)
}

// NewPublicDirectoryWithLogger returns a public-only identity.Directory with
// optional graduated HTTP diagnostics.
func NewPublicDirectoryWithLogger(timeout time.Duration, httpLogger *slog.Logger) identity.Directory {
	if timeout <= 0 {
		timeout = DefaultResolveTimeout
	}
	dir := NewDirectoryWithLogger(timeout, httpLogger)
	cdir, ok := dir.(*identity.CacheDirectory)
	if !ok {
		return dir
	}
	bdir, ok := cdir.Inner.(*identity.BaseDirectory)
	if !ok {
		return dir
	}
	publicClient := NewPublicHTTPClientWithLogger(timeout, httpLogger)
	bdir.HTTPClient = *publicClient
	bdir.PLCClient = publicClient
	return dir
}

// NewDirectory returns an identity.Directory whose HTTP, PLC, TLS handshake,
// and DNS dial timeouts are configured to timeout. A non-positive timeout uses
// DefaultResolveTimeout.
func NewDirectory(timeout time.Duration) identity.Directory {
	return NewDirectoryWithLogger(timeout, nil)
}

// NewDirectoryWithLogger returns an identity.Directory with optional graduated
// HTTP diagnostics for PLC and well-known lookups.
func NewDirectoryWithLogger(timeout time.Duration, httpLogger *slog.Logger) identity.Directory {
	if timeout <= 0 {
		timeout = DefaultResolveTimeout
	}
	dir := identity.DefaultDirectory()
	cdir, ok := dir.(*identity.CacheDirectory)
	if !ok {
		return dir
	}
	bdir, ok := cdir.Inner.(*identity.BaseDirectory)
	if !ok {
		return dir
	}
	ssrfDialer := ssrf.PublicOnlyDialer()
	ssrfDialer.Timeout = timeout
	bdir.HTTPClient.Timeout = timeout
	if transport, ok := bdir.HTTPClient.Transport.(*http.Transport); ok {
		transport.DialContext = ssrfDialer.DialContext
		transport.TLSHandshakeTimeout = timeout
		if httpLogger != nil {
			bdir.HTTPClient.Transport = &logutil.LoggingTransport{Base: transport, Logger: httpLogger}
		}
	}
	bdir.PLCClient = NewHTTPClientWithLogger(timeout, httpLogger)
	bdir.Resolver = net.Resolver{
		Dial: func(ctx context.Context, network, address string) (net.Conn, error) {
			d := net.Dialer{Timeout: timeout}
			return d.DialContext(ctx, network, address)
		},
	}
	return dir
}

// Resolver wraps an identity.Directory to provide typed handle and DID
// resolution with a configurable timeout.
type Resolver struct {
	Directory identity.Directory
	Timeout   time.Duration
	Logger    *slog.Logger
}

func (r *Resolver) timeout() time.Duration {
	if r.Timeout > 0 {
		return r.Timeout
	}
	return DefaultResolveTimeout
}

func (r *Resolver) ResolveHandle(ctx context.Context, rawHandle string) (*identity.Identity, error) {
	handle, err := syntax.ParseHandle(rawHandle)
	if err != nil {
		return nil, fmt.Errorf("parse handle %q: %w", rawHandle, err)
	}

	resolveCtx, cancel := context.WithTimeout(ctx, r.timeout())
	defer cancel()

	ident, err := r.Directory.LookupHandle(resolveCtx, handle)
	if err != nil {
		if r.Logger != nil {
			r.Logger.DebugContext(ctx, "handle lookup failed", "handle", rawHandle, "err", err)
		}
		return nil, fmt.Errorf("lookup handle %q: %w", rawHandle, err)
	}
	if r.Logger != nil {
		r.Logger.Log(ctx, logutil.LevelTrace, "resolved handle", "handle", rawHandle, "did", ident.DID.String())
	}

	return ident, nil
}

func (r *Resolver) ResolveDID(ctx context.Context, didStr string) (*identity.Identity, error) {
	did, err := syntax.ParseDID(didStr)
	if err != nil {
		return nil, fmt.Errorf("parse DID %q: %w", didStr, err)
	}

	resolveCtx, cancel := context.WithTimeout(ctx, r.timeout())
	defer cancel()

	ident, err := r.Directory.LookupDID(resolveCtx, did)
	if err != nil {
		if r.Logger != nil {
			r.Logger.DebugContext(ctx, "DID lookup failed", "did", didStr, "err", err)
		}
		return nil, fmt.Errorf("lookup DID %q: %w", didStr, err)
	}
	if r.Logger != nil {
		r.Logger.Log(ctx, logutil.LevelTrace, "resolved DID", "did", didStr, "handle", ident.Handle.String())
	}

	return ident, nil
}

func (r *Resolver) ResolvePDS(ctx context.Context, didStr string) (string, error) {
	ident, err := r.ResolveDID(ctx, didStr)
	if err != nil {
		return "", err
	}

	for _, svc := range ident.Services {
		if svc.Type == "AtprotoPersonalDataServer" {
			return svc.URL, nil
		}
	}

	return "", fmt.Errorf("no AtprotoPersonalDataServer service found for %q", didStr)
}
