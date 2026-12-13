package atproto

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/bluesky-social/indigo/atproto/identity"
	"github.com/bluesky-social/indigo/atproto/syntax"
)

type deadlineRecordingDirectory struct {
	deadline    time.Time
	hasDeadline bool
}

func (d *deadlineRecordingDirectory) record(ctx context.Context) {
	d.deadline, d.hasDeadline = ctx.Deadline()
}

func (d *deadlineRecordingDirectory) LookupHandle(ctx context.Context, handle syntax.Handle) (*identity.Identity, error) {
	d.record(ctx)
	return &identity.Identity{DID: "did:plc:example", Handle: handle}, nil
}

func (d *deadlineRecordingDirectory) LookupDID(ctx context.Context, did syntax.DID) (*identity.Identity, error) {
	d.record(ctx)
	return &identity.Identity{DID: did, Handle: "example.test"}, nil
}

func (d *deadlineRecordingDirectory) Lookup(ctx context.Context, _ syntax.AtIdentifier) (*identity.Identity, error) {
	d.record(ctx)
	return &identity.Identity{DID: "did:plc:example", Handle: "example.test"}, nil
}

func (d *deadlineRecordingDirectory) Purge(context.Context, syntax.AtIdentifier) error { return nil }

func TestResolverUsesDefaultAndCustomTimeouts(t *testing.T) {
	tests := []struct {
		name    string
		timeout time.Duration
		wantMin time.Duration
		wantMax time.Duration
	}{
		{
			name:    "default timeout",
			timeout: 0,
			wantMin: DefaultResolveTimeout - 2*time.Second,
			wantMax: DefaultResolveTimeout + time.Second,
		},
		{
			name:    "custom timeout",
			timeout: 90 * time.Second,
			wantMin: 88 * time.Second,
			wantMax: 91 * time.Second,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name+"/handle", func(t *testing.T) {
			dir := &deadlineRecordingDirectory{}
			resolver := &Resolver{Directory: dir, Timeout: tt.timeout}
			if _, err := resolver.ResolveHandle(context.Background(), "alice.test"); err != nil {
				t.Fatalf("ResolveHandle() error = %v", err)
			}
			if !dir.hasDeadline {
				t.Fatal("LookupHandle received context without deadline")
			}
			remaining := time.Until(dir.deadline)
			if remaining < tt.wantMin || remaining > tt.wantMax {
				t.Fatalf("deadline remaining = %v, want between %v and %v", remaining, tt.wantMin, tt.wantMax)
			}
		})

		t.Run(tt.name+"/did", func(t *testing.T) {
			dir := &deadlineRecordingDirectory{}
			resolver := &Resolver{Directory: dir, Timeout: tt.timeout}
			if _, err := resolver.ResolveDID(context.Background(), "did:plc:ewvi7nxzyoun6zhxrhs64oiz"); err != nil {
				t.Fatalf("ResolveDID() error = %v", err)
			}
			if !dir.hasDeadline {
				t.Fatal("LookupDID received context without deadline")
			}
			remaining := time.Until(dir.deadline)
			if remaining < tt.wantMin || remaining > tt.wantMax {
				t.Fatalf("deadline remaining = %v, want between %v and %v", remaining, tt.wantMin, tt.wantMax)
			}
		})
	}
}

func TestNewDirectoryConfiguresTimeouts(t *testing.T) {
	want := 75 * time.Second
	dir := NewDirectory(want)
	cdir, ok := dir.(*identity.CacheDirectory)
	if !ok {
		t.Fatalf("NewDirectory() = %T, want *identity.CacheDirectory", dir)
	}
	bdir, ok := cdir.Inner.(*identity.BaseDirectory)
	if !ok {
		t.Fatalf("CacheDirectory.Inner = %T, want *identity.BaseDirectory", cdir.Inner)
	}
	if bdir.HTTPClient.Timeout != want {
		t.Errorf("HTTPClient.Timeout = %v, want %v", bdir.HTTPClient.Timeout, want)
	}
	transport, ok := bdir.HTTPClient.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("HTTPClient.Transport = %T, want *http.Transport", bdir.HTTPClient.Transport)
	}
	if transport.TLSHandshakeTimeout != want {
		t.Errorf("HTTPClient TLSHandshakeTimeout = %v, want %v", transport.TLSHandshakeTimeout, want)
	}
	if bdir.PLCClient == nil || bdir.PLCClient.Timeout != want {
		t.Fatalf("PLCClient = %+v, want timeout %v", bdir.PLCClient, want)
	}
	plcTransport := unwrapHTTPTransport(bdir.PLCClient.Transport)
	if plcTransport == nil {
		t.Fatalf("PLCClient.Transport = %T, want underlying *http.Transport", bdir.PLCClient.Transport)
	}
	if plcTransport.TLSHandshakeTimeout != want {
		t.Errorf("PLCClient TLSHandshakeTimeout = %v, want %v", plcTransport.TLSHandshakeTimeout, want)
	}
}

func TestNewHTTPClientConfiguresTimeouts(t *testing.T) {
	want := 45 * time.Second
	client := NewHTTPClient(want)
	if client.Timeout != want {
		t.Errorf("client.Timeout = %v, want %v", client.Timeout, want)
	}
	if _, ok := client.Transport.(*RetryTransport); !ok {
		t.Fatalf("client.Transport = %T, want *RetryTransport", client.Transport)
	}
	transport := unwrapHTTPTransport(client.Transport)
	if transport == nil {
		t.Fatalf("client.Transport = %T, want underlying *http.Transport", client.Transport)
	}
	if transport.TLSHandshakeTimeout != want {
		t.Errorf("TLSHandshakeTimeout = %v, want %v", transport.TLSHandshakeTimeout, want)
	}
}

func TestNewPublicHTTPClientDisablesProxy(t *testing.T) {
	client := NewPublicHTTPClient(5 * time.Second)
	transport := unwrapHTTPTransport(client.Transport)
	if transport == nil {
		t.Fatalf("Transport = %T, want underlying *http.Transport", client.Transport)
	}
	if transport.Proxy != nil {
		t.Fatal("NewPublicHTTPClient transport.Proxy != nil; environment proxy could bypass SSRF dialer")
	}
}

func TestNewRestrictedHTTPClientAndPublicDirectory(t *testing.T) {
	pub := NewRestrictedHTTPClient(5*time.Second, false)
	if transport := unwrapHTTPTransport(pub.Transport); transport == nil || transport.Proxy != nil {
		t.Fatalf("public client Transport = %T, want underlying *http.Transport with nil Proxy", pub.Transport)
	}
	priv := NewRestrictedHTTPClient(5*time.Second, true)
	if transport := unwrapHTTPTransport(priv.Transport); transport == nil || transport.Proxy != nil {
		t.Fatalf("approved-private client Transport = %T, want underlying *http.Transport with nil Proxy", priv.Transport)
	}
	if priv.CheckRedirect == nil {
		t.Fatal("approved-private client must still disable redirects")
	}

	dir := NewPublicDirectory(5 * time.Second)
	cdir, ok := dir.(*identity.CacheDirectory)
	if !ok {
		t.Fatalf("NewPublicDirectory() = %T, want *identity.CacheDirectory", dir)
	}
	bdir, ok := cdir.Inner.(*identity.BaseDirectory)
	if !ok {
		t.Fatalf("CacheDirectory.Inner = %T, want *identity.BaseDirectory", cdir.Inner)
	}
	if bdir.PLCClient == nil || bdir.PLCClient.CheckRedirect == nil {
		t.Fatal("NewPublicDirectory PLCClient missing restricted CheckRedirect")
	}
	if pt := unwrapHTTPTransport(bdir.PLCClient.Transport); pt == nil || pt.Proxy != nil {
		t.Fatalf("NewPublicDirectory PLCClient transport = %T, want underlying *http.Transport with nil Proxy", bdir.PLCClient.Transport)
	}
}
