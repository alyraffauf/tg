package tangled

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/bluesky-social/indigo/atproto/syntax"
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
			hasAuth := origin.Header.Get("X-Tangled-Viewer") != "" || origin.Header.Get("Authorization") != ""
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

// ViewerAuth attaches a Bobbin x-tangled-viewer header on GET requests that do
// not carry an explicit Authorization header.
type ViewerAuth struct {
	Token func(context.Context) (string, error)
}

func (a ViewerAuth) DoWithAuth(c *http.Client, req *http.Request, _ syntax.NSID) (*http.Response, error) {
	if req.Method == http.MethodGet && req.Header.Get("Authorization") == "" && a.Token != nil {
		if token, err := a.Token(req.Context()); err == nil && token != "" {
			req.Header.Set("X-Tangled-Viewer", token)
		}
	}
	return c.Do(req) //nolint:gosec // appview host URL is configured by the caller
}
