package app

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/bluesky-social/indigo/atproto/identity"
	"github.com/bluesky-social/indigo/atproto/syntax"

	"github.com/alyraffauf/tg/atproto"
	"github.com/alyraffauf/tg/tangled"
)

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

func TestServiceResolveTicketRefAndConflictChecks(t *testing.T) {
	service, _, _ := migrationService(t)
	ownerDID := "did:plc:owner"
	repoDID := "did:plc:repo"
	otherOwnerDID := "did:plc:otherowner"
	otherRepoDID := "did:plc:otherrepo"

	service.resolver = multiResolver{
		handles: map[string]*identity.Identity{
			"owner.test": {DID: syntax.DID(ownerDID)},
			"other.test": {DID: syntax.DID(otherOwnerDID)},
		},
		dids: map[string]*identity.Identity{
			repoDID:      repositoryIdentity(repoDID, "owner.test", "https://knot.example"),
			otherRepoDID: repositoryIdentity(otherRepoDID, "other.test", "https://knot.example"),
		},
	}
	service.appview = ticketRefTestAppview{
		testAppview: service.appview.(testAppview),
		repos: map[string]*tangled.Repo{
			"at://" + ownerDID + "/" + tangled.DeclarationCollection + "/demo":      testAppviewRepo(ownerDID, repoDID),
			"at://" + otherOwnerDID + "/" + tangled.DeclarationCollection + "/demo": testAppviewRepo(otherOwnerDID, otherRepoDID),
			repoDID:      testAppviewRepo(ownerDID, repoDID),
			otherRepoDID: testAppviewRepo(otherOwnerDID, otherRepoDID),
		},
	}
	service.git = &testGit{
		detectErr: errors.New("not in a git repository"),
	}

	t.Run("URL resolves repo without CWD", func(t *testing.T) {
		target, rkey, err := service.ResolveTicketRef(context.Background(), "", "https://tangled.org/owner.test/demo/issues/42", TicketKindIssue)
		if err != nil {
			t.Fatalf("ResolveTicketRef() error = %v", err)
		}
		if target != (Target{Handle: "owner.test", Repo: "demo"}) || rkey != "42" {
			t.Fatalf("got (%+v, %q)", target, rkey)
		}
	})

	t.Run("AT URI resolves repo DID without CWD", func(t *testing.T) {
		target, rkey, err := service.ResolveTicketRef(context.Background(), "", "at://"+repoDID+"/org.tangled.track.ticket/99", TicketKindPull)
		if err != nil {
			t.Fatalf("ResolveTicketRef() error = %v", err)
		}
		if target != (Target{RepoDID: repoDID}) || rkey != "99" {
			t.Fatalf("got (%+v, %q)", target, rkey)
		}
	})

	t.Run("matching --repo and URL case-insensitively", func(t *testing.T) {
		target, rkey, err := service.ResolveTicketRef(context.Background(), "OWNER.TEST/DEMO", "https://tangled.org/owner.test/demo/pulls/12/latest", TicketKindPull)
		if err != nil {
			t.Fatalf("ResolveTicketRef() error = %v", err)
		}
		if target != (Target{Handle: "OWNER.TEST", Repo: "DEMO"}) || rkey != "12" {
			t.Fatalf("got (%+v, %q)", target, rkey)
		}
	})

	t.Run("matching --repo handle/repo and AT URI repo DID pins verified RepoDID", func(t *testing.T) {
		target, rkey, err := service.ResolveTicketRef(context.Background(), "owner.test/demo", "at://"+repoDID+"/org.tangled.track.ticket/42", TicketKindIssue)
		if err != nil {
			t.Fatalf("ResolveTicketRef() error = %v", err)
		}
		if target != (Target{Handle: "owner.test", Repo: "demo", RepoDID: repoDID}) || rkey != "42" {
			t.Fatalf("got (%+v, %q)", target, rkey)
		}
	})

	t.Run("matching --repo DID and web URL", func(t *testing.T) {
		target, rkey, err := service.ResolveTicketRef(context.Background(), repoDID, "https://tangled.org/owner.test/demo/issues/42", TicketKindIssue)
		if err != nil {
			t.Fatalf("ResolveTicketRef() error = %v", err)
		}
		if target != (Target{RepoDID: repoDID}) || rkey != "42" {
			t.Fatalf("got (%+v, %q)", target, rkey)
		}
	})

	t.Run("matching --repo owner DID/repo and handle web URL", func(t *testing.T) {
		target, rkey, err := service.ResolveTicketRef(context.Background(), ownerDID+"/demo", "https://tangled.org/owner.test/demo/issues/42", TicketKindIssue)
		if err != nil {
			t.Fatalf("ResolveTicketRef() error = %v", err)
		}
		if target != (Target{Handle: ownerDID, Repo: "demo"}) || rkey != "42" {
			t.Fatalf("got (%+v, %q)", target, rkey)
		}
	})

	t.Run("conflicting --repo name and URL name", func(t *testing.T) {
		_, _, err := service.ResolveTicketRef(context.Background(), "owner.test/other", "https://tangled.org/owner.test/demo/issues/42", TicketKindIssue)
		if err == nil || !strings.Contains(err.Error(), "conflicts with issue repository") {
			t.Fatalf("error = %v, want conflict", err)
		}
	})

	t.Run("conflicting --repo owner and URL owner", func(t *testing.T) {
		_, _, err := service.ResolveTicketRef(context.Background(), "other.test/demo", "https://tangled.org/owner.test/demo/issues/42", TicketKindIssue)
		if err == nil || !strings.Contains(err.Error(), "conflicts with issue repository") {
			t.Fatalf("error = %v, want conflict", err)
		}
	})

	t.Run("conflicting --repo DID and AT URI repo DID", func(t *testing.T) {
		_, _, err := service.ResolveTicketRef(context.Background(), otherRepoDID, "at://"+repoDID+"/org.tangled.track.ticket/42", TicketKindPull)
		if err == nil || !strings.Contains(err.Error(), "conflicts with pull request repository") {
			t.Fatalf("error = %v, want conflict", err)
		}
	})

	t.Run("conflicting --repo handle/repo and AT URI repo DID", func(t *testing.T) {
		_, _, err := service.ResolveTicketRef(context.Background(), "other.test/demo", "at://"+repoDID+"/org.tangled.track.ticket/42", TicketKindPull)
		if err == nil || !strings.Contains(err.Error(), "conflicts with pull request repository") {
			t.Fatalf("error = %v, want conflict", err)
		}
	})

	t.Run("conflicting --repo DID and web URL", func(t *testing.T) {
		_, _, err := service.ResolveTicketRef(context.Background(), otherRepoDID, "https://tangled.org/owner.test/demo/pulls/12", TicketKindPull)
		if err == nil || !strings.Contains(err.Error(), "conflicts with pull request repository") {
			t.Fatalf("error = %v, want conflict", err)
		}
	})

	t.Run("plain rkey falls back to CWD error when not in git repo", func(t *testing.T) {
		_, _, err := service.ResolveTicketRef(context.Background(), "", "42", TicketKindIssue)
		if err == nil || !strings.Contains(err.Error(), "not in a git repository") {
			t.Fatalf("error = %v, want CWD detection error", err)
		}
	})

	t.Run("direct knot mode reconciles --repo DID with matching and conflicting named URLs", func(t *testing.T) {
		knotService, _, origin := migrationService(t)
		knotService.readVia = "knot"
		knotService.resolver = service.resolver
		origin.records = map[string]*atproto.GetRecordOutput{
			tangled.RepoCollection + "/self": {
				URI: "at://" + repoDID + "/" + tangled.RepoCollection + "/self",
				Value: map[string]any{
					"$type": tangled.RepoCollection,
					"declaration": map[string]any{
						"owner": ownerDID,
						"name":  "demo",
					},
					"createdAt": "2026-10-01T00:00:00Z",
				},
			},
		}

		target, rkey, err := knotService.ResolveTicketRef(context.Background(), repoDID, "https://tangled.org/owner.test/demo/issues/42", TicketKindIssue)
		if err != nil {
			t.Fatalf("ResolveTicketRef(--via knot matching) error = %v", err)
		}
		if target != (Target{RepoDID: repoDID}) || rkey != "42" {
			t.Fatalf("got (%+v, %q)", target, rkey)
		}

		if _, _, err = knotService.ResolveTicketRef(context.Background(), repoDID, "https://tangled.org/other.test/demo/issues/42", TicketKindIssue); err == nil || !strings.Contains(err.Error(), "conflicts with issue repository") {
			t.Fatalf("ResolveTicketRef(--via knot conflicting owner) error = %v, want conflict", err)
		}

		if _, _, err = knotService.ResolveTicketRef(context.Background(), repoDID, "https://tangled.org/owner.test/other/issues/42", TicketKindIssue); err == nil || !strings.Contains(err.Error(), "conflicts with issue repository") {
			t.Fatalf("ResolveTicketRef(--via knot conflicting name) error = %v, want conflict", err)
		}
	})

	t.Run("ResolveOptionalTicketRef returns nil target for plain rkey without --repo", func(t *testing.T) {
		target, rkey, err := service.ResolveOptionalTicketRef(context.Background(), "", "#12", TicketKindPull)
		if err != nil {
			t.Fatalf("ResolveOptionalTicketRef() error = %v", err)
		}
		if target != nil || rkey != "12" {
			t.Fatalf("got (%+v, %q), want (nil, %q)", target, rkey, "12")
		}
	})

	t.Run("ResolveTicketRefOffline rejects mismatched repos and uses detectCWD for plain rkey", func(t *testing.T) {
		cwd := Target{Handle: "owner.test", Repo: "demo"}
		target, rkey, err := ResolveTicketRefOffline(context.Background(), "", "#7", TicketKindIssue, func(context.Context) (Target, error) {
			return cwd, nil
		})
		if err != nil || target != cwd || rkey != "7" {
			t.Fatalf("got (%+v, %q, %v)", target, rkey, err)
		}
		if _, _, err = ResolveTicketRefOffline(context.Background(), "other.test/demo", "https://tangled.org/owner.test/demo/issues/7", TicketKindIssue, nil); err == nil || !strings.Contains(err.Error(), "conflicts") {
			t.Fatalf("error = %v, want conflict", err)
		}
	})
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

type multiResolver struct {
	handles map[string]*identity.Identity
	dids    map[string]*identity.Identity
}

func (r multiResolver) ResolveHandle(_ context.Context, handle string) (*identity.Identity, error) {
	if ident, ok := r.handles[handle]; ok {
		return ident, nil
	}
	return nil, errors.New("handle not found: " + handle)
}

func (r multiResolver) ResolveDID(_ context.Context, did string) (*identity.Identity, error) {
	if ident, ok := r.dids[did]; ok {
		return ident, nil
	}
	return nil, errors.New("did not found: " + did)
}

func (multiResolver) ResolvePDS(context.Context, string) (string, error) {
	return "https://pds.example", nil
}

type ticketRefTestAppview struct {
	testAppview

	repos map[string]*tangled.Repo
}

func (a ticketRefTestAppview) GetRepo(_ context.Context, uri string) (*tangled.Repo, error) {
	if repo, ok := a.repos[uri]; ok {
		copied := *repo
		return &copied, nil
	}
	return nil, errors.New("repo not found: " + uri)
}

func (a ticketRefTestAppview) GetRepoByDID(_ context.Context, did string) (*tangled.Repo, error) {
	if repo, ok := a.repos[did]; ok {
		copied := *repo
		return &copied, nil
	}
	return nil, errors.New("repo DID not found: " + did)
}

func testAppviewRepo(ownerDID, repoDID string) *tangled.Repo {
	name := "demo"
	r := &tangled.Repo{OwnerDID: ownerDID}
	r.Value.RepoDid = &repoDID
	r.Value.Name = &name
	r.Value.Knot = "knot.example"
	return r
}
