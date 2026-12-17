package tangled

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/bluesky-social/indigo/atproto/atclient"
	"github.com/bluesky-social/indigo/atproto/syntax"
)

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
