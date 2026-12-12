package app

import (
	"io"
	"testing"
	"time"

	"github.com/bluesky-social/indigo/atproto/identity"

	"github.com/alyraffauf/tg/atproto"
	"github.com/alyraffauf/tg/tangled"
)

func TestNewWithOptionsConfiguresRequestTimeout(t *testing.T) {
	tests := []struct {
		name string
		in   time.Duration
		want time.Duration
	}{
		{name: "default when unset", in: 0, want: DefaultRequestTimeout},
		{name: "custom timeout", in: 2 * time.Minute, want: 2 * time.Minute},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			service := NewWithOptions("https://api.example", Options{
				Stdout:         io.Discard,
				Stderr:         io.Discard,
				RequestTimeout: tt.in,
			})
			if service.httpClient.Timeout != tt.want {
				t.Errorf("httpClient.Timeout = %v, want %v", service.httpClient.Timeout, tt.want)
			}
			if service.requestTimeout() != tt.want {
				t.Errorf("requestTimeout() = %v, want %v", service.requestTimeout(), tt.want)
			}
			appview, ok := service.appview.(*tangled.Tangled)
			if !ok {
				t.Fatalf("appview = %T, want *tangled.Tangled", service.appview)
			}
			if appview.Client.Client.Timeout != tt.want {
				t.Errorf("appview HTTP timeout = %v, want %v", appview.Client.Client.Timeout, tt.want)
			}
			resolver, ok := service.resolver.(*atproto.Resolver)
			if !ok {
				t.Fatalf("resolver = %T, want *atproto.Resolver", service.resolver)
			}
			if resolver.Timeout != tt.want {
				t.Errorf("resolver.Timeout = %v, want %v", resolver.Timeout, tt.want)
			}
			cdir, ok := resolver.Directory.(*identity.CacheDirectory)
			if !ok {
				t.Fatalf("resolver.Directory = %T, want *identity.CacheDirectory", resolver.Directory)
			}
			bdir, ok := cdir.Inner.(*identity.BaseDirectory)
			if !ok {
				t.Fatalf("CacheDirectory.Inner = %T, want *identity.BaseDirectory", cdir.Inner)
			}
			if bdir.HTTPClient.Timeout != tt.want {
				t.Errorf("resolver directory HTTPClient.Timeout = %v, want %v", bdir.HTTPClient.Timeout, tt.want)
			}
		})
	}
}
