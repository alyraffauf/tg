package atproto

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"time"

	"github.com/bluesky-social/indigo/atproto/identity"
	"github.com/bluesky-social/indigo/atproto/syntax"
	"github.com/bluesky-social/indigo/util/ssrf"
)

// DefaultResolveTimeout is the default timeout for identity resolution and
// directory lookups when no explicit timeout is configured.
const DefaultResolveTimeout = 30 * time.Second

// NewHTTPClient returns an HTTP client whose request, dial, and TLS handshake
// timeouts are bounded by timeout. A non-positive timeout uses
// DefaultResolveTimeout.
func NewHTTPClient(timeout time.Duration) *http.Client {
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
	return &http.Client{
		Timeout:   timeout,
		Transport: &RetryTransport{Base: transport},
	}
}

// NewPublicHTTPClient returns an HTTP client whose dialer rejects loopback,
// link-local, private, and unspecified addresses, ignores environment proxies,
// and refuses redirects.
func NewPublicHTTPClient(timeout time.Duration) *http.Client {
	return NewRestrictedHTTPClient(timeout, false)
}

// NewRestrictedHTTPClient returns an HTTP client that always ignores
// environment proxies and refuses redirects. When allowPrivate is false, it
// also restricts dialing to public IP addresses via ssrf.PublicOnlyDialer.
func NewRestrictedHTTPClient(timeout time.Duration, allowPrivate bool) *http.Client {
	client := NewHTTPClient(timeout)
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
	if timeout <= 0 {
		timeout = DefaultResolveTimeout
	}
	dir := NewDirectory(timeout)
	cdir, ok := dir.(*identity.CacheDirectory)
	if !ok {
		return dir
	}
	bdir, ok := cdir.Inner.(*identity.BaseDirectory)
	if !ok {
		return dir
	}
	publicClient := NewPublicHTTPClient(timeout)
	bdir.HTTPClient = *publicClient
	bdir.PLCClient = publicClient
	return dir
}

// NewDirectory returns an identity.Directory whose HTTP, PLC, TLS handshake,
// and DNS dial timeouts are configured to timeout. A non-positive timeout uses
// DefaultResolveTimeout.
func NewDirectory(timeout time.Duration) identity.Directory {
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
	}
	bdir.PLCClient = NewHTTPClient(timeout)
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
		return nil, fmt.Errorf("lookup handle %q: %w", rawHandle, err)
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
		return nil, fmt.Errorf("lookup DID %q: %w", didStr, err)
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
