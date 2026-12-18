package backend

import (
	"strings"
	"testing"
)

func TestParseTarget(t *testing.T) {
	tests := []struct {
		name       string
		arg        string
		wantHandle string
		wantRepo   string
		wantErr    bool
	}{
		{name: "handle and repo", arg: "aly.codes/tg", wantHandle: "aly.codes", wantRepo: "tg"},
		{name: "did handle", arg: "did:plc:abc123/tg", wantHandle: "did:plc:abc123", wantRepo: "tg"},
		// Repo names become atproto record keys, which cannot contain "/".
		{name: "repo containing slash", arg: "aly.codes/a/b", wantErr: true},
		{name: "no slash", arg: "tg", wantErr: true},
		{name: "empty handle", arg: "/tg", wantErr: true},
		{name: "empty repo", arg: "aly.codes/", wantErr: true},
		{name: "empty", arg: "", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			target, err := ParseTarget(tt.arg)
			if (err != nil) != tt.wantErr {
				t.Fatalf("error = %v, wantErr %v", err, tt.wantErr)
			}
			if target.Handle != tt.wantHandle || target.Repo != tt.wantRepo {
				t.Fatalf("got (%q, %q), want (%q, %q)", target.Handle, target.Repo, tt.wantHandle, tt.wantRepo)
			}
		})
	}
}

func TestParseKnotServiceEndpoint(t *testing.T) {
	tests := []struct {
		raw           string
		wantAuthority string
		wantHostname  string
	}{
		{raw: "https://KNOT.EXAMPLE", wantAuthority: "knot.example", wantHostname: "knot.example"},
		{raw: "https://KNOT.EXAMPLE/", wantAuthority: "knot.example", wantHostname: "knot.example"},
		{raw: "https://KNOT.EXAMPLE:443/", wantAuthority: "knot.example", wantHostname: "knot.example"},
		{raw: "https://KNOT.EXAMPLE:00443/", wantAuthority: "knot.example", wantHostname: "knot.example"},
		{raw: "https://knot.example:8443/", wantAuthority: "knot.example:8443", wantHostname: "knot.example"},
		{raw: "https://knot.example/xrpc"},
		{raw: "http://knot.example"},
		{raw: "https://user@knot.example"},
		{raw: "https://knot.example?query=yes"},
		{raw: "https://knot.example/#fragment"},
		{raw: "https://knot.example:0/"},
		{raw: "https://knot.example:65536/"},
		{raw: "https://knot.example:not-a-port/"},
	}
	for _, tt := range tests {
		t.Run(tt.raw, func(t *testing.T) {
			got, err := ParseKnotServiceEndpoint(tt.raw)
			if tt.wantAuthority == "" {
				if err == nil {
					t.Fatalf("parseKnotServiceEndpoint() = %+v, want error", got)
				}
				return
			}
			want := knotServiceEndpoint{Authority: tt.wantAuthority, Hostname: tt.wantHostname}
			if err != nil || got != want {
				t.Fatalf("parseKnotServiceEndpoint() = %+v, %v, want %+v", got, err, want)
			}
		})
	}
}

func TestParseTangledKnotServiceEndpoint(t *testing.T) {
	tests := []struct {
		raw           string
		wantAuthority string
		wantHostname  string
	}{
		{raw: "https://KNOT1.TANGLED.SH/repo/u654vmjp6vyhxcyy2jkiszs2qi", wantAuthority: "knot1.tangled.sh", wantHostname: "knot1.tangled.sh"},
		{raw: "https://knot.example:8443/repo/abc", wantAuthority: "knot.example:8443", wantHostname: "knot.example"},
		{raw: "https://knot.example", wantAuthority: "knot.example", wantHostname: "knot.example"},
		{raw: "http://knot.example/repo/abc"},
		{raw: "https://user@knot.example/repo/abc"},
		{raw: "https://knot.example/repo/abc?query=yes"},
		{raw: "https://knot.example/repo/abc#fragment"},
	}
	for _, tt := range tests {
		t.Run(tt.raw, func(t *testing.T) {
			got, err := ParseTangledKnotServiceEndpoint(tt.raw)
			if tt.wantAuthority == "" {
				if err == nil {
					t.Fatalf("ParseTangledKnotServiceEndpoint() = %+v, want error", got)
				}
				return
			}
			want := knotServiceEndpoint{Authority: tt.wantAuthority, Hostname: tt.wantHostname}
			if err != nil || got != want {
				t.Fatalf("ParseTangledKnotServiceEndpoint() = %+v, %v, want %+v", got, err, want)
			}
		})
	}
}

func TestTargetString(t *testing.T) {
	target := Target{Handle: "aly.codes", Repo: "tg"}
	if got := target.String(); got != "aly.codes/tg" {
		t.Fatalf("String() = %q, want %q", got, "aly.codes/tg")
	}
}

func TestParseTicketRef(t *testing.T) {
	tests := []struct {
		name       string
		raw        string
		kind       TicketKind
		wantTarget *Target
		wantRkey   string
		wantErr    string
	}{
		{
			name:     "plain issue rkey",
			raw:      "42",
			kind:     TicketKindIssue,
			wantRkey: "42",
		},
		{
			name:     "plain issue rkey with leading hash",
			raw:      "#42",
			kind:     TicketKindIssue,
			wantRkey: "42",
		},
		{
			name:     "plain TID pull rkey with whitespace",
			raw:      "  #3mzakfuhe2222 \n",
			kind:     TicketKindPull,
			wantRkey: "3mzakfuhe2222",
		},
		{
			name:     "plain rkey with allowed punctuation",
			raw:      "a-b_c.d:e~f",
			kind:     TicketKindPull,
			wantRkey: "a-b_c.d:e~f",
		},
		{
			name:       "tangled issue web URL",
			raw:        "https://tangled.org/aly.gg/tg/issues/122",
			kind:       TicketKindIssue,
			wantTarget: &Target{Handle: "aly.gg", Repo: "tg"},
			wantRkey:   "122",
		},
		{
			name:       "tangled issue web URL with trailing slash query and fragment",
			raw:        "https://tangled.org/aly.gg/tg/issues/122/?tab=comments#comment-3mzak",
			kind:       TicketKindIssue,
			wantTarget: &Target{Handle: "aly.gg", Repo: "tg"},
			wantRkey:   "122",
		},
		{
			name:       "tangled web URL with leading at handle",
			raw:        "https://tangled.org/@aly.gg/tg/issues/122",
			kind:       TicketKindIssue,
			wantTarget: &Target{Handle: "aly.gg", Repo: "tg"},
			wantRkey:   "122",
		},
		{
			name:       "tangled.sh legacy domain URL",
			raw:        "https://tangled.sh/aly.gg/tg/issues/122",
			kind:       TicketKindIssue,
			wantTarget: &Target{Handle: "aly.gg", Repo: "tg"},
			wantRkey:   "122",
		},
		{
			name:       "custom self-hosted web URL with port",
			raw:        "http://localhost:3000/alice.test/demo/pulls/7/latest",
			kind:       TicketKindPull,
			wantTarget: &Target{Handle: "alice.test", Repo: "demo"},
			wantRkey:   "7",
		},
		{
			name:       "tangled PR web URL with latest suffix",
			raw:        "https://tangled.org/aly.gg/tg/pulls/123/latest",
			kind:       TicketKindPull,
			wantTarget: &Target{Handle: "aly.gg", Repo: "tg"},
			wantRkey:   "123",
		},
		{
			name:       "tangled PR web URL with round sub-path",
			raw:        "https://tangled.org/aly.gg/tg/pulls/123/round/0",
			kind:       TicketKindPull,
			wantTarget: &Target{Handle: "aly.gg", Repo: "tg"},
			wantRkey:   "123",
		},
		{
			name:       "tangled web URL with percent-encoded rkey",
			raw:        "https://tangled.org/tangled.org/core/pulls/a-b_c.d%3Ae~f",
			kind:       TicketKindPull,
			wantTarget: &Target{Handle: "tangled.org", Repo: "core"},
			wantRkey:   "a-b_c.d:e~f",
		},
		{
			name:       "tangled web URL with owner DID",
			raw:        "https://tangled.org/did:plc:zntngpowgd6rorjt3haywj36/tg/issues/122",
			kind:       TicketKindIssue,
			wantTarget: &Target{Handle: "did:plc:zntngpowgd6rorjt3haywj36", Repo: "tg"},
			wantRkey:   "122",
		},
		{
			name:       "tangled web URL with repo DID permalink for issue",
			raw:        "https://tangled.org/did:plc:g5uweck3xar3m745g43giuhr/issues/122",
			kind:       TicketKindIssue,
			wantTarget: &Target{RepoDID: "did:plc:g5uweck3xar3m745g43giuhr"},
			wantRkey:   "122",
		},
		{
			name:       "tangled web URL with repo DID permalink and latest suffix for pull",
			raw:        "https://tangled.org/did:plc:g5uweck3xar3m745g43giuhr/pulls/123/latest",
			kind:       TicketKindPull,
			wantTarget: &Target{RepoDID: "did:plc:g5uweck3xar3m745g43giuhr"},
			wantRkey:   "123",
		},
		{
			name:    "ambiguous DID URL with issues/issues rejected",
			raw:     "https://tangled.org/did:plc:zntngpowgd6rorjt3haywj36/issues/issues/122",
			kind:    TicketKindIssue,
			wantErr: "ambiguous DID URL",
		},
		{
			name:    "ambiguous DID URL with issues/pulls rejected for issue",
			raw:     "https://tangled.org/did:plc:g5uweck3xar3m745g43giuhr/issues/pulls/latest",
			kind:    TicketKindIssue,
			wantErr: "ambiguous DID URL",
		},
		{
			name:    "ambiguous DID URL with issues/pulls rejected for pull",
			raw:     "https://tangled.org/did:plc:g5uweck3xar3m745g43giuhr/issues/pulls/latest",
			kind:    TicketKindPull,
			wantErr: "ambiguous DID URL",
		},
		{
			name:       "AT URI for issue",
			raw:        "at://did:plc:g5uweck3xar3m745g43giuhr/org.tangled.track.ticket/122",
			kind:       TicketKindIssue,
			wantTarget: &Target{RepoDID: "did:plc:g5uweck3xar3m745g43giuhr"},
			wantRkey:   "122",
		},
		{
			name:       "AT URI for pull request",
			raw:        "at://did:plc:g5uweck3xar3m745g43giuhr/org.tangled.track.ticket/123",
			kind:       TicketKindPull,
			wantTarget: &Target{RepoDID: "did:plc:g5uweck3xar3m745g43giuhr"},
			wantRkey:   "123",
		},
		{
			name:    "empty argument",
			raw:     "   ",
			kind:    TicketKindIssue,
			wantErr: "expected issue record key",
		},
		{
			name:    "bare hash",
			raw:     "#",
			kind:    TicketKindIssue,
			wantErr: "invalid issue reference",
		},
		{
			name:    "double hash",
			raw:     "##42",
			kind:    TicketKindIssue,
			wantErr: "invalid issue reference",
		},
		{
			name:    "slash in plain rkey",
			raw:     "a/b",
			kind:    TicketKindIssue,
			wantErr: "invalid issue reference",
		},
		{
			name:    "dotdot rkey",
			raw:     "..",
			kind:    TicketKindPull,
			wantErr: "invalid pull request reference",
		},
		{
			name:    "pull URL passed to issue command",
			raw:     "https://tangled.org/aly.gg/tg/pulls/123",
			kind:    TicketKindIssue,
			wantErr: "points to a pull request, not an issue",
		},
		{
			name:    "issue URL passed to pull command",
			raw:     "https://tangled.org/aly.gg/tg/issues/122",
			kind:    TicketKindPull,
			wantErr: "points to an issue, not a pull request",
		},
		{
			name:    "repo DID pull URL passed to issue command",
			raw:     "https://tangled.org/did:plc:g5uweck3xar3m745g43giuhr/pulls/123",
			kind:    TicketKindIssue,
			wantErr: "points to a pull request, not an issue",
		},
		{
			name:    "repo DID issue URL passed to pull command",
			raw:     "https://tangled.org/did:plc:g5uweck3xar3m745g43giuhr/issues/122",
			kind:    TicketKindPull,
			wantErr: "points to an issue, not a pull request",
		},
		{
			name:    "percent-encoded slash in URL rkey rejected",
			raw:     "https://tangled.org/aly.gg/tg/issues/a%2Fb",
			kind:    TicketKindIssue,
			wantErr: "invalid issue record key",
		},
		{
			name:    "repo URL without ticket path",
			raw:     "https://tangled.org/aly.gg/tg",
			kind:    TicketKindIssue,
			wantErr: "does not point to a Tangled issue",
		},
		{
			name:    "issues list URL without rkey",
			raw:     "https://tangled.org/aly.gg/tg/issues",
			kind:    TicketKindIssue,
			wantErr: "does not point to a Tangled issue",
		},
		{
			name:    "empty inner segment in URL",
			raw:     "https://tangled.org/aly.gg//issues/122",
			kind:    TicketKindIssue,
			wantErr: "does not point to a Tangled issue",
		},
		{
			name:    "github non-handle owner rejected",
			raw:     "https://github.com/octocat/repo/issues/1",
			kind:    TicketKindIssue,
			wantErr: "invalid repository owner",
		},
		{
			name:    "github singular pull path rejected",
			raw:     "https://github.com/aly.gg/tg/pull/123",
			kind:    TicketKindPull,
			wantErr: "does not point to a Tangled pull request",
		},
		{
			name:    "double at handle rejected",
			raw:     "https://tangled.org/@@aly.gg/tg/issues/122",
			kind:    TicketKindIssue,
			wantErr: "invalid repository owner",
		},
		{
			name:    "at-prefixed DID rejected",
			raw:     "https://tangled.org/@did:plc:zntngpowgd6rorjt3haywj36/tg/issues/122",
			kind:    TicketKindIssue,
			wantErr: "invalid repository owner",
		},
		{
			name:    "unsupported URL scheme",
			raw:     "ftp://tangled.org/aly.gg/tg/issues/122",
			kind:    TicketKindIssue,
			wantErr: "unsupported URL scheme",
		},
		{
			name:    "URL with userinfo rejected",
			raw:     "https://user@tangled.org/aly.gg/tg/issues/122",
			kind:    TicketKindIssue,
			wantErr: "userinfo is not allowed",
		},
		{
			name:    "URL with missing host rejected",
			raw:     "https:///aly.gg/tg/issues/122",
			kind:    TicketKindIssue,
			wantErr: "missing host",
		},
		{
			name:    "AT URI with handle authority rejected",
			raw:     "at://aly.gg/org.tangled.track.ticket/122",
			kind:    TicketKindIssue,
			wantErr: "must use a repository DID",
		},
		{
			name:    "AT URI with wrong collection rejected",
			raw:     "at://did:plc:g5uweck3xar3m745g43giuhr/org.tangled.feed.comment/122",
			kind:    TicketKindIssue,
			wantErr: `has collection "org.tangled.feed.comment"`,
		},
		{
			name:    "AT URI missing collection rejected",
			raw:     "at://did:plc:g5uweck3xar3m745g43giuhr",
			kind:    TicketKindIssue,
			wantErr: "missing the org.tangled.track.ticket collection",
		},
		{
			name:    "AT URI missing rkey rejected",
			raw:     "at://did:plc:g5uweck3xar3m745g43giuhr/org.tangled.track.ticket",
			kind:    TicketKindIssue,
			wantErr: "missing a record key",
		},
		{
			name:    "uppercase AT URI scheme rejected",
			raw:     "AT://did:plc:g5uweck3xar3m745g43giuhr/org.tangled.track.ticket/122",
			kind:    TicketKindIssue,
			wantErr: "invalid issue AT URI",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ref, err := ParseTicketRef(tt.raw, tt.kind)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("ParseTicketRef(%q) error = %v, want containing %q", tt.raw, err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseTicketRef(%q) unexpected error = %v", tt.raw, err)
			}
			if ref.Rkey != tt.wantRkey {
				t.Fatalf("Rkey = %q, want %q", ref.Rkey, tt.wantRkey)
			}
			if (ref.Target == nil) != (tt.wantTarget == nil) {
				t.Fatalf("Target = %+v, want %+v", ref.Target, tt.wantTarget)
			}
			if ref.Target != nil && *ref.Target != *tt.wantTarget {
				t.Fatalf("Target = %+v, want %+v", *ref.Target, *tt.wantTarget)
			}
		})
	}
}

func TestParseTicketRefDoesNotEchoURLCredentials(t *testing.T) {
	secret := "super-secret-value"
	for _, raw := range []string{
		"https://alice:" + secret + "@tangled.org/aly.gg/tg/issues/122",
		"https://alice:" + secret + "@tangled.org:notaport/aly.gg/tg/issues/122",
		"ftp://alice:" + secret + "@tangled.org/aly.gg/tg/issues/122",
	} {
		_, err := ParseTicketRef(raw, TicketKindIssue)
		if err == nil {
			t.Fatalf("ParseTicketRef(%q) succeeded, want error", raw)
		}
		if strings.Contains(err.Error(), secret) || strings.Contains(err.Error(), "alice") {
			t.Fatalf("ParseTicketRef() leaked credentials in error: %v", err)
		}
	}
}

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

	var nilService *Client
	if got := nilService.WebURL(); got != DefaultWebURL {
		t.Fatalf("nil.WebURL() = %q, want %q", got, DefaultWebURL)
	}

	service := &Client{}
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

func TestParseTargetAcceptsBareRepositoryDID(t *testing.T) {
	target, err := ParseTarget("did:plc:repo123")
	if err != nil {
		t.Fatalf("ParseTarget() error = %v", err)
	}
	if target.RepoDID != "did:plc:repo123" || target.Handle != "" || target.Repo != "" {
		t.Fatalf("target = %+v", target)
	}
	if target.String() != "did:plc:repo123" {
		t.Fatalf("String() = %q", target.String())
	}
}
