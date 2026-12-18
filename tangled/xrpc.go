// Package tangled provides a client for the Bobbin appview XRPC API.
package tangled

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/bluesky-social/indigo/atproto/atclient"
	"github.com/bluesky-social/indigo/atproto/syntax"

	"github.com/alyraffauf/tg/atproto"
)

// Tangled is a client for the read-only bobbin XRPC API at api.tangled.org.
type Tangled struct {
	Client *atclient.APIClient
	Logger *slog.Logger

	// Optional overrides for AwaitRecord retry behavior (defaults apply when zero/nil).
	AwaitBudget       time.Duration
	AwaitInitialDelay time.Duration
	AwaitMaxDelay     time.Duration
	AwaitNow          func() time.Time
	AwaitSleep        func(context.Context, time.Duration) error
}

const (
	maxXRPCResponseSize  = 16 << 20
	maxXRPCErrorBodySize = 64 << 10
	maxXRPCErrorTextLen  = 512
)

// XRPCField is a single key=value parameter sent to an XRPC method.
type XRPCField struct {
	Key   string
	Value string
}

// XRPCRequest describes a generic GET or POST XRPC call to the appview.
type XRPCRequest struct {
	NSID   syntax.NSID
	Method string
	Query  []XRPCField
	Body   []byte
}

// XRPCResponse contains the raw HTTP response returned by the appview.
type XRPCResponse struct {
	Status      int
	ContentType string
	Body        []byte
}

// DoXRPC executes a generic GET or POST XRPC request against the configured appview.
func (t *Tangled) DoXRPC(ctx context.Context, req XRPCRequest) (*XRPCResponse, error) {
	if t == nil || t.Client == nil {
		return nil, errors.New("appview client is not configured")
	}
	nsid, err := syntax.ParseNSID(string(req.NSID))
	if err != nil {
		return nil, fmt.Errorf("invalid XRPC NSID %q: %w", req.NSID, err)
	}

	clientCopy := *t.Client
	var apiReq *atclient.APIRequest
	switch req.Method {
	case http.MethodGet:
		apiReq = atclient.NewAPIRequest(http.MethodGet, nsid, nil)
		for _, field := range req.Query {
			apiReq.QueryParams.Add(field.Key, field.Value)
		}
		if string(nsid) == archiveNSID {
			clientCopy.Client = newArchiveHTTPClient(t.Client.Client)
		}
	case http.MethodPost:
		apiReq = atclient.NewAPIRequest(http.MethodPost, nsid, bytes.NewReader(req.Body))
		apiReq.Headers.Set("Content-Type", "application/json")
		clientCopy.Client = newSameOriginRedirectClient(t.Client.Client)
	default:
		return nil, fmt.Errorf("unsupported XRPC HTTP method %q (expected GET or POST)", req.Method)
	}
	apiReq.Headers.Set("Accept", "application/json")

	resp, err := clientCopy.Do(ctx, apiReq)
	if err != nil {
		return nil, fmt.Errorf("xrpc %s: %w", nsid, err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return nil, decodeXRPCError(nsid, resp.StatusCode, resp.Body)
	}

	data, err := io.ReadAll(io.LimitReader(resp.Body, maxXRPCResponseSize+1))
	if err != nil {
		return nil, fmt.Errorf("read xrpc %s response: %w", nsid, err)
	}
	if int64(len(data)) > maxXRPCResponseSize {
		return nil, fmt.Errorf("xrpc %s response exceeds %d bytes", nsid, maxXRPCResponseSize)
	}

	return &XRPCResponse{
		Status:      resp.StatusCode,
		ContentType: resp.Header.Get("Content-Type"),
		Body:        data,
	}, nil
}

func newSameOriginRedirectClient(base *http.Client) *http.Client {
	client := &http.Client{}
	if base != nil {
		*client = *base
	}
	prev := client.CheckRedirect
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) > 0 {
			origin := via[0]
			if !strings.EqualFold(origin.URL.Scheme, req.URL.Scheme) || !strings.EqualFold(origin.URL.Host, req.URL.Host) {
				return fmt.Errorf("refusing cross-origin redirect from %s://%s to %s://%s", origin.URL.Scheme, origin.URL.Host, req.URL.Scheme, req.URL.Host)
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

func decodeXRPCError(nsid syntax.NSID, statusCode int, body io.Reader) error {
	raw, err := io.ReadAll(io.LimitReader(body, maxXRPCErrorBodySize))
	if err != nil {
		return fmt.Errorf("xrpc %s: %w", nsid, &atclient.APIError{StatusCode: statusCode})
	}
	var errBody atclient.ErrorBody
	if json.Unmarshal(raw, &errBody) == nil {
		errBody.Name = sanitizeXRPCErrorText(errBody.Name)
		errBody.Message = sanitizeXRPCErrorText(errBody.Message)
		if errBody.Name != "" {
			return fmt.Errorf("xrpc %s: %w", nsid, errBody.APIError(statusCode))
		}
		if errBody.Message != "" {
			return fmt.Errorf("xrpc %s: %w: %s", nsid, errBody.APIError(statusCode), errBody.Message)
		}
	}
	if snippet := sanitizeXRPCErrorText(string(raw)); snippet != "" {
		return fmt.Errorf("xrpc %s: %w: %s", nsid, &atclient.APIError{
			StatusCode: statusCode,
			Message:    snippet,
		}, snippet)
	}
	return fmt.Errorf("xrpc %s: %w", nsid, &atclient.APIError{StatusCode: statusCode})
}

func sanitizeXRPCErrorText(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	var out strings.Builder
	out.Grow(min(len(trimmed), maxXRPCErrorTextLen))
	for i := 0; i < len(trimmed); {
		if out.Len() >= maxXRPCErrorTextLen {
			out.WriteString("...")
			break
		}
		r, size := utf8.DecodeRuneInString(trimmed[i:])
		if r == utf8.RuneError && size == 1 {
			fmt.Fprintf(&out, "\\x%02x", trimmed[i])
			i++
			continue
		}
		i += size
		switch {
		case r == '\r' || r == '\n' || r == '\t':
			out.WriteByte(' ')
		case unicode.IsControl(r):
			if r <= 0xff {
				fmt.Fprintf(&out, "\\x%02x", r)
			} else {
				fmt.Fprintf(&out, "\\u%04x", r)
			}
		default:
			out.WriteRune(r)
		}
	}
	return strings.TrimSpace(out.String())
}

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
