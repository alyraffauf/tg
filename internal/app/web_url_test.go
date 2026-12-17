package app

import "testing"

func TestValidateWebURL(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		raw     string
		want    string
		wantErr bool
	}{
		{name: "default https", raw: "https://tangled.org", want: "https://tangled.org"},
		{name: "strips single trailing slash", raw: "https://tangled.org/", want: "https://tangled.org"},
		{name: "strips multiple trailing slashes", raw: "https://tangled.org///", want: "https://tangled.org"},
		{name: "trims surrounding whitespace", raw: "  https://staging.tangled.org/  ", want: "https://staging.tangled.org"},
		{name: "normalizes scheme and host case", raw: "HTTPS://Staging.Tangled.Org/", want: "https://staging.tangled.org"},
		{name: "allows http localhost with port", raw: "http://localhost:3000/", want: "http://localhost:3000"},
		{name: "allows ipv6 host with port", raw: "http://[2001:DB8::1]:3000/", want: "http://[2001:db8::1]:3000"},
		{name: "allows subpath and preserves path case", raw: "https://Example.COM/MyForge/", want: "https://example.com/MyForge"},
		{name: "allows custom https port", raw: "https://forge.example:8443/tangled", want: "https://forge.example:8443/tangled"},
		{name: "rejects empty", raw: "", wantErr: true},
		{name: "rejects whitespace only", raw: "   ", wantErr: true},
		{name: "rejects internal whitespace", raw: "https://tangled.org/my forge", wantErr: true},
		{name: "rejects missing scheme", raw: "tangled.org", wantErr: true},
		{name: "rejects ftp scheme", raw: "ftp://tangled.org", wantErr: true},
		{name: "rejects javascript scheme", raw: "javascript:alert(1)", wantErr: true},
		{name: "rejects file scheme", raw: "file:///etc/passwd", wantErr: true},
		{name: "rejects missing host", raw: "https://", wantErr: true},
		{name: "rejects path without host", raw: "https:///path", wantErr: true},
		{name: "rejects port without host", raw: "https://:8080", wantErr: true},
		{name: "rejects empty port", raw: "https://tangled.org:", wantErr: true},
		{name: "rejects ipv6 empty port", raw: "https://[::1]:", wantErr: true},
		{name: "rejects bracketed non-ip host", raw: "https://[example.com]", wantErr: true},
		{name: "rejects bracketed ipv4 host", raw: "https://[127.0.0.1]", wantErr: true},
		{name: "rejects unbracketed ipv6 host", raw: "http://2001:db8::1", wantErr: true},
		{name: "rejects unbracketed ipv6 with port", raw: "http://2001:db8::1:8080", wantErr: true},
		{name: "rejects stray bracket in host", raw: "https://example.com]", wantErr: true},
		{name: "rejects port zero", raw: "https://tangled.org:0", wantErr: true},
		{name: "rejects port above 65535", raw: "https://tangled.org:65536", wantErr: true},
		{name: "rejects non-numeric port", raw: "https://tangled.org:abc", wantErr: true},
		{name: "rejects userinfo", raw: "https://user@tangled.org", wantErr: true},
		{name: "rejects credentials", raw: "https://" + "user:secret" + "@tangled.org", wantErr: true},
		{name: "rejects query string", raw: "https://tangled.org?foo=bar", wantErr: true},
		{name: "rejects empty query", raw: "https://tangled.org?", wantErr: true},
		{name: "rejects fragment", raw: "https://tangled.org#section", wantErr: true},
		{name: "rejects trailing hash", raw: "https://tangled.org#", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := ValidateWebURL(tt.raw)
			if (err != nil) != tt.wantErr {
				t.Fatalf("ValidateWebURL(%q) error = %v, wantErr %v", tt.raw, err, tt.wantErr)
			}
			if got != tt.want {
				t.Fatalf("ValidateWebURL(%q) = %q, want %q", tt.raw, got, tt.want)
			}
		})
	}
}

func TestServiceWebURLBuilders(t *testing.T) {
	t.Parallel()

	var nilService *Service
	if got := nilService.WebURL(); got != DefaultWebURL {
		t.Fatalf("nil.WebURL() = %q, want %q", got, DefaultWebURL)
	}

	service := &Service{}
	if got := service.WebURL(); got != DefaultWebURL {
		t.Fatalf("default WebURL() = %q, want %q", got, DefaultWebURL)
	}
	if got := service.RepoWebURL("alice.test", "my repo"); got != "https://tangled.org/alice.test/my%20repo" {
		t.Fatalf("default RepoWebURL() = %q", got)
	}
	if got := service.BlobWebURL("did:plc:repo123", "bafkreiabc"); got != "https://tangled.org/blob/did:plc:repo123/bafkreiabc" {
		t.Fatalf("default BlobWebURL() = %q", got)
	}

	if err := service.SetWebURL("https://Staging.Example.com/forge///"); err != nil {
		t.Fatalf("SetWebURL() error = %v", err)
	}
	if got := service.WebURL(); got != "https://staging.example.com/forge" {
		t.Fatalf("custom WebURL() = %q", got)
	}
	if got := service.RepoWebURL("alice.test", "demo"); got != "https://staging.example.com/forge/alice.test/demo" {
		t.Fatalf("custom RepoWebURL() = %q", got)
	}
	if got := service.BlobWebURL("did:plc:repo123", "bafkreiabc"); got != "https://staging.example.com/forge/blob/did:plc:repo123/bafkreiabc" {
		t.Fatalf("custom BlobWebURL() = %q", got)
	}

	if err := service.SetWebURL("ftp://invalid.example"); err == nil {
		t.Fatal("SetWebURL() accepted non-http URL")
	}
	if got := service.WebURL(); got != "https://staging.example.com/forge" {
		t.Fatalf("failed SetWebURL() mutated webURL to %q", got)
	}
}
