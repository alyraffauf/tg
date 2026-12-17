package app

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/bluesky-social/indigo/atproto/syntax"

	"github.com/alyraffauf/tg/tangled"
)

// APIOptions configures a generic XRPC call to the Tangled appview.
type APIOptions struct {
	NSID   string
	Method string
	Fields []string
}

// CallAPI invokes a generic GET or POST XRPC method on the configured appview.
func (s *Service) CallAPI(ctx context.Context, opts APIOptions) (*APIResult, error) {
	if s == nil || s.appview == nil {
		return nil, errors.New("appview client is not configured")
	}
	nsid, err := syntax.ParseNSID(strings.TrimSpace(opts.NSID))
	if err != nil {
		return nil, fmt.Errorf("invalid XRPC NSID %q: %w", opts.NSID, err)
	}
	method, err := normalizeXRPCMethod(opts.Method)
	if err != nil {
		return nil, err
	}
	fields, err := parseXRPCFields(opts.Fields)
	if err != nil {
		return nil, err
	}

	req := tangled.XRPCRequest{
		NSID:   nsid,
		Method: method,
	}
	switch method {
	case http.MethodGet:
		req.Query = fields
	case http.MethodPost:
		body, bodyErr := encodeXRPCPOSTBody(fields)
		if bodyErr != nil {
			return nil, bodyErr
		}
		req.Body = body
	}

	resp, err := s.appview.DoXRPC(ctx, req)
	if err != nil {
		return nil, err
	}

	return buildAPIResult(nsid.String(), method, resp), nil
}

func buildAPIResult(nsid, method string, resp *tangled.XRPCResponse) *APIResult {
	result := &APIResult{
		NSID:        nsid,
		Method:      method,
		Status:      resp.Status,
		ContentType: resp.ContentType,
		Raw:         resp.Body,
	}
	trimmed := bytes.TrimSpace(resp.Body)
	if len(trimmed) > 0 && isJSONContentType(resp.ContentType) && utf8.Valid(trimmed) && json.Valid(trimmed) {
		result.Data = json.RawMessage(trimmed)
		return result
	}
	if len(resp.Body) > 0 {
		if utf8.Valid(resp.Body) && bytes.IndexByte(resp.Body, 0) < 0 {
			result.Encoding = "utf-8"
			result.Body = string(resp.Body)
		} else {
			result.Encoding = "base64"
			result.Body = base64.StdEncoding.EncodeToString(resp.Body)
		}
	}
	return result
}

func normalizeXRPCMethod(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "get":
		return http.MethodGet, nil
	case "post":
		return http.MethodPost, nil
	default:
		return "", fmt.Errorf("invalid HTTP method %q: expected get or post", raw)
	}
}

func parseXRPCFields(raw []string) ([]tangled.XRPCField, error) {
	fields := make([]tangled.XRPCField, 0, len(raw))
	for _, entry := range raw {
		key, value, ok := strings.Cut(entry, "=")
		if !ok || key == "" {
			return nil, fmt.Errorf("invalid field %q: expected KEY=VALUE", entry)
		}
		fields = append(fields, tangled.XRPCField{Key: key, Value: value})
	}
	return fields, nil
}

func encodeXRPCPOSTBody(fields []tangled.XRPCField) ([]byte, error) {
	body := make(map[string]json.RawMessage, len(fields))
	for _, field := range fields {
		value, err := parseXRPCJSONFieldValue(field.Value)
		if err != nil {
			return nil, fmt.Errorf("encode field %q: %w", field.Key, err)
		}
		body[field.Key] = value
	}
	data, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("marshal XRPC request body: %w", err)
	}
	return data, nil
}

func parseXRPCJSONFieldValue(raw string) (json.RawMessage, error) {
	trimmed := bytes.TrimSpace([]byte(raw))
	if len(trimmed) > 0 && utf8.Valid(trimmed) && json.Valid(trimmed) {
		return json.RawMessage(trimmed), nil
	}
	encoded, err := json.Marshal(raw)
	if err != nil {
		return nil, err
	}
	return json.RawMessage(encoded), nil
}

func isJSONContentType(contentType string) bool {
	if strings.TrimSpace(contentType) == "" {
		return true
	}
	mediaType, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		return false
	}
	mediaType = strings.ToLower(mediaType)
	return mediaType == "application/json" || strings.HasSuffix(mediaType, "+json")
}
