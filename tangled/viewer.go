package tangled

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/bluesky-social/indigo/atproto/syntax"

	"github.com/alyraffauf/tg/atproto"
)

// NewViewerHTTPClient clones base with a redirect policy that blocks
// cross-origin redirects and HTTPS downgrades on authenticated requests.
func NewViewerHTTPClient(base *http.Client) *http.Client {
	client := &http.Client{}
	if base != nil {
		*client = *base
	}
	prev := client.CheckRedirect
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) > 0 {
			origin := via[0]
			hasAuth := origin.Header.Get("X-Tangled-Viewer") != "" ||
				origin.Header.Get("Authorization") != "" ||
				origin.Header.Get("Atproto-Proxy") != ""
			if hasAuth {
				if !strings.EqualFold(origin.URL.Scheme, req.URL.Scheme) || !strings.EqualFold(origin.URL.Host, req.URL.Host) {
					return fmt.Errorf("refusing cross-origin redirect with authentication from %s://%s to %s://%s", origin.URL.Scheme, origin.URL.Host, req.URL.Scheme, req.URL.Host)
				}
			}
		}
		if prev != nil {
			return prev(req, via)
		}
		if len(via) >= 10 {
			return errors.New("stopped after 10 redirects")
		}
		return nil
	}
	return client
}

// ViewerToken is a short-lived Bobbin viewer token sent via x-tangled-viewer.
type ViewerToken struct {
	Token     string `json:"token"`
	IssuedAt  string `json:"issuedAt,omitempty"`
	ExpiresAt string `json:"expiresAt"`
}

// CreateViewerToken exchanges a Bobbin-addressed service-auth JWT for a viewer
// token accepted on optional-auth read requests.
func (t *Tangled) CreateViewerToken(ctx context.Context, serviceToken string) (*ViewerToken, error) {
	client := *t.Client
	client.Auth = serviceBearer(serviceToken)
	var out ViewerToken
	if err := client.Post(ctx, syntax.NSID("org.tangled.temp.viewer.createToken"), nil, &out); err != nil {
		return nil, err
	}
	if out.Token == "" {
		return nil, errors.New("bobbin returned an empty viewer token")
	}
	return &out, nil
}

// ReadAuthMode controls how Bobbin GET reads authenticate when signed in.
type ReadAuthMode string

const (
	ReadAuthViewer  ReadAuthMode = "viewer"
	ReadAuthProxied ReadAuthMode = "proxied"
	ReadAuthSigned  ReadAuthMode = "signed"
	ReadAuthNone    ReadAuthMode = "none"
)

const (
	miniDocNSID = "blue.microcosm.identity.resolveMiniDoc"
	archiveNSID = "org.tangled.temp.git.getArchive"
)

// ParseReadAuthMode validates a Bobbin read authentication mode string.
func ParseReadAuthMode(raw string) (ReadAuthMode, error) {
	switch ReadAuthMode(strings.ToLower(strings.TrimSpace(raw))) {
	case "", ReadAuthViewer:
		return ReadAuthViewer, nil
	case ReadAuthProxied:
		return ReadAuthProxied, nil
	case ReadAuthSigned:
		return ReadAuthSigned, nil
	case ReadAuthNone:
		return ReadAuthNone, nil
	default:
		return "", fmt.Errorf("invalid read-auth mode %q: expected viewer, proxied, signed, or none", raw)
	}
}

// ViewerAuth authenticates optional-auth Bobbin GET requests according to Mode.
type ViewerAuth struct {
	Mode         func() ReadAuthMode
	Token        func(context.Context) (string, error)
	Proxy        func(*http.Request, syntax.NSID) (*http.Response, bool, error)
	ServiceToken func(context.Context, syntax.NSID) (string, error)
}

func (a ViewerAuth) activeMode() ReadAuthMode {
	if a.Mode == nil {
		return ReadAuthViewer
	}
	mode := a.Mode()
	if mode == "" {
		return ReadAuthViewer
	}
	return mode
}

func (a ViewerAuth) DoWithAuth(c *http.Client, req *http.Request, endpoint syntax.NSID) (*http.Response, error) {
	if req.Method != http.MethodGet || req.Header.Get("Authorization") != "" {
		return c.Do(req) //nolint:gosec // appview host URL is configured by the caller
	}
	mode := a.activeMode()
	switch mode {
	case ReadAuthNone:
		return c.Do(req) //nolint:gosec // appview host URL is configured by the caller
	case ReadAuthProxied:
		return a.doProxied(c, req, endpoint)
	case ReadAuthSigned:
		return a.doSigned(c, req, endpoint)
	case ReadAuthViewer:
		return a.doViewer(c, req)
	default:
		return a.doViewer(c, req)
	}
}

func isProxyableAppviewNSID(endpoint syntax.NSID) bool {
	nsid := string(endpoint)
	return strings.HasPrefix(nsid, "org.tangled.") || strings.HasPrefix(nsid, "sh.tangled.")
}

func (a ViewerAuth) doProxied(c *http.Client, req *http.Request, endpoint syntax.NSID) (*http.Response, error) {
	if string(endpoint) == miniDocNSID || !isProxyableAppviewNSID(endpoint) {
		return c.Do(req) //nolint:gosec // appview host URL is configured by the caller
	}
	if string(endpoint) == archiveNSID || a.Proxy == nil {
		// Archive redirects cannot pass through a PDS proxy; fall through to direct service auth.
		return a.doSigned(c, req, endpoint)
	}
	resp, proxied, err := a.Proxy(req, endpoint)
	if err != nil {
		return nil, err
	}
	if proxied {
		return resp, nil
	}
	return c.Do(req) //nolint:gosec // appview host URL is configured by the caller
}

func (a ViewerAuth) doSigned(c *http.Client, req *http.Request, endpoint syntax.NSID) (*http.Response, error) {
	if string(endpoint) != miniDocNSID && a.ServiceToken != nil {
		token, err := a.ServiceToken(req.Context(), endpoint)
		if err != nil {
			return nil, err
		}
		if token != "" {
			req = atproto.WithoutHTTPRetry(req)
			req.Header.Del("Atproto-Proxy")
			req.Header.Set("Authorization", "Bearer "+token)
		}
	}
	return c.Do(req) //nolint:gosec // appview host URL is configured by the caller
}

func (a ViewerAuth) doViewer(c *http.Client, req *http.Request) (*http.Response, error) {
	if a.Token != nil {
		if token, err := a.Token(req.Context()); err == nil && token != "" {
			req.Header.Set("X-Tangled-Viewer", token)
		}
	}
	return c.Do(req) //nolint:gosec // appview host URL is configured by the caller
}
