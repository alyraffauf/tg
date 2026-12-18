package logutil

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

// Redacted is the replacement marker substituted for sensitive values.
const Redacted = "[REDACTED]"

var (
	authSchemeRe          = regexp.MustCompile(`(?i)\b(Bearer|DPoP|Basic)\s+[A-Za-z0-9._~+/=-]{4,}`)
	jwtRe                 = regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{8,}\.eyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\b`)
	pemBlockRe            = regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----.*?-----END [A-Z0-9 ]*PRIVATE KEY-----`)
	pemUnclosedRe         = regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----.*$`)
	headerLineRe          = regexp.MustCompile(`(?im)\b(Authorization|Proxy-Authorization|DPoP|X-Tangled-Viewer|Cookie|Set-Cookie|X-Api-Key|Api-Key|X-Auth-Token|X-Access-Token|Private-Token)\s*:\s*[^\r\n,;\]]+`)
	urlUserinfoRe         = regexp.MustCompile(`([a-zA-Z][a-zA-Z0-9+.-]*://)([^/\s@]+)@`)
	queryKVRe             = regexp.MustCompile(`(?i)([?&;,\s]|^)(access_token|refresh_token|id_token|token|code|code_verifier|client_secret|client_assertion|password|passwd|app_password|auth_factor_token|authfactortoken|secret|api_key|apikey|private_key|dpop|jwt|sig|signature|x-amz-signature|x-amz-security-token|x-amz-credential|request_uri|session)=([^&\s;"',}\]]+)`)
	jsonSecretFieldRe     = regexp.MustCompile(`(?i)"([a-z0-9_-]*(?:password|passwd|secret|token|jwt|jwk|cookie|credential|private_?key|api_?key|authorization|dpop|code_?verifier|client_?assertion|request_?uri)[a-z0-9_-]*)"\s*:\s*"(?:\\.|[^"\\])*"`)
	jsonSecretFieldOpenRe = regexp.MustCompile(`(?i)"([a-z0-9_-]*(?:password|passwd|secret|token|jwt|jwk|cookie|credential|private_?key|api_?key|authorization|dpop|code_?verifier|client_?assertion|request_?uri)[a-z0-9_-]*)"\s*:\s*"[^"]*$`)
)

// sensitiveKeyExact matches attribute, query, form, and JSON keys whose values
// must always be redacted.
var sensitiveKeyExact = map[string]bool{
	"authorization":       true,
	"proxy-authorization": true,
	"proxy_authorization": true,
	"dpop":                true,
	"x-tangled-viewer":    true,
	"x_tangled_viewer":    true,
	"cookie":              true,
	"set-cookie":          true,
	"set_cookie":          true,
	"password":            true,
	"passwd":              true,
	"pass":                true,
	"secret":              true,
	"token":               true,
	"jwt":                 true,
	"credential":          true,
	"credentials":         true,
	"auth_code":           true,
	"authorization_code":  true,
	"code_verifier":       true,
	"codeverifier":        true,
	"client_secret":       true,
	"clientsecret":        true,
	"client_assertion":    true,
	"clientassertion":     true,
	"request_uri":         true,
	"requesturi":          true,
	"signature":           true,
	"sig":                 true,
	"jwk":                 true,
	"dpop_jwk":            true,
	"dpopjwk":             true,
	"private_key":         true,
	"privatekey":          true,
	"api_key":             true,
	"apikey":              true,
	"api-key":             true,
	"access_token":        true,
	"accesstoken":         true,
	"refresh_token":       true,
	"refreshtoken":        true,
	"id_token":            true,
	"idtoken":             true,
	"access_jwt":          true,
	"accessjwt":           true,
	"refresh_jwt":         true,
	"refreshjwt":          true,
	"auth_factor_token":   true,
	"authfactortoken":     true,
	"viewer_token":        true,
	"viewertoken":         true,
	"service_token":       true,
	"servicetoken":        true,
	"app_password":        true,
	"apppassword":         true,
}

var sensitiveKeySubstrings = []string{
	"password",
	"passwd",
	"secret",
	"token",
	"cookie",
	"credential",
	"private_key",
	"private-key",
	"privatekey",
	"api_key",
	"api-key",
	"apikey",
	"jwt",
	"jwk",
	"assertion",
}

var nonSensitiveHeaders = map[string]bool{
	"dpop-nonce":       true,
	"www-authenticate": true,
}

var jwkPrivateFields = map[string]bool{
	"d":  true,
	"p":  true,
	"q":  true,
	"dp": true,
	"dq": true,
	"qi": true,
	"k":  true,
}

// IsSensitiveKey reports whether a log attribute, JSON field, query parameter,
// or form field key holds credentials or secret material.
func IsSensitiveKey(key string) bool {
	lower := strings.ToLower(strings.TrimSpace(key))
	if lower == "" {
		return false
	}
	if nonSensitiveHeaders[lower] {
		return false
	}
	if sensitiveKeyExact[lower] {
		return true
	}
	for _, sub := range sensitiveKeySubstrings {
		if strings.Contains(lower, sub) {
			return true
		}
	}
	return false
}

func isSensitiveQueryKey(key string) bool {
	lower := strings.ToLower(strings.TrimSpace(key))
	if lower == "code" || lower == "session" {
		return true
	}
	return IsSensitiveKey(lower)
}

// IsSensitiveHeader reports whether an HTTP header name may carry secrets.
func IsSensitiveHeader(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	if lower == "" || nonSensitiveHeaders[lower] {
		return false
	}
	if IsSensitiveKey(lower) {
		return true
	}
	return strings.Contains(lower, "auth") || strings.Contains(lower, "signature")
}

// RedactString scrubs bearer/DPoP/basic auth tokens, JWTs, PEM private keys,
// URL userinfo, sensitive query parameters, and sensitive header values from s.
func RedactString(s string) string {
	if s == "" {
		return ""
	}
	s = pemBlockRe.ReplaceAllString(s, Redacted)
	s = pemUnclosedRe.ReplaceAllString(s, Redacted)
	s = jsonSecretFieldRe.ReplaceAllString(s, `"$1":"`+Redacted+`"`)
	s = jsonSecretFieldOpenRe.ReplaceAllString(s, `"$1":"`+Redacted+`"`)
	s = headerLineRe.ReplaceAllStringFunc(s, func(match string) string {
		name, _, ok := strings.Cut(match, ":")
		if !ok {
			return Redacted
		}
		return name + ": " + Redacted
	})
	s = authSchemeRe.ReplaceAllString(s, "$1 "+Redacted)
	s = jwtRe.ReplaceAllString(s, Redacted)
	s = urlUserinfoRe.ReplaceAllString(s, "${1}"+Redacted+"@")
	s = queryKVRe.ReplaceAllString(s, "${1}${2}="+Redacted)
	return s
}

// RedactURL parses raw as a URL when possible and redacts all embedded
// userinfo and sensitive query parameters, omitting malformed queries so
// encoded credentials cannot bypass redaction.
func RedactURL(raw string) string {
	if raw == "" {
		return ""
	}
	parsed, err := url.Parse(raw)
	if err != nil || (parsed.Scheme == "" && parsed.Host == "" && !strings.Contains(raw, "?")) {
		return RedactString(raw)
	}
	redactURLUser(parsed)
	redactURLQuery(parsed)
	return RedactString(parsed.String())
}

func redactURLUser(parsed *url.URL) {
	if parsed.User == nil {
		return
	}
	parsed.User = url.User(Redacted)
}

func redactURLQuery(parsed *url.URL) {
	if parsed.RawQuery == "" {
		return
	}
	values, err := url.ParseQuery(parsed.RawQuery)
	if err != nil {
		parsed.RawQuery = Redacted
		return
	}
	if redactQueryValues(values) {
		parsed.RawQuery = encodeQueryStable(values)
	}
}

func redactQueryValues(values url.Values) bool {
	redacted := false
	for key, vals := range values {
		if isSensitiveQueryKey(key) {
			values[key] = []string{Redacted}
			redacted = true
			continue
		}
		for i, v := range vals {
			if cleaned := RedactString(v); cleaned != v {
				vals[i] = cleaned
				redacted = true
			}
		}
	}
	return redacted
}

func encodeQueryStable(values url.Values) string {
	keys := make([]string, 0, len(values))
	for k := range values {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	var buf strings.Builder
	for _, k := range keys {
		ek := url.QueryEscape(k)
		for _, v := range values[k] {
			if buf.Len() > 0 {
				buf.WriteByte('&')
			}
			buf.WriteString(ek)
			buf.WriteByte('=')
			if v == Redacted {
				buf.WriteString(Redacted)
			} else {
				buf.WriteString(url.QueryEscape(v))
			}
		}
	}
	return buf.String()
}

// RedactHeaders returns a header map with sensitive header values replaced by
// Redacted and remaining header values scrubbed for embedded tokens.
func RedactHeaders(headers http.Header) map[string]string {
	if len(headers) == 0 {
		return nil
	}
	result := make(map[string]string, len(headers))
	for name, vals := range headers {
		if IsSensitiveHeader(name) {
			result[name] = Redacted
			continue
		}
		cleaned := make([]string, len(vals))
		for i, v := range vals {
			cleaned[i] = RedactString(v)
		}
		result[name] = strings.Join(cleaned, ", ")
	}
	return result
}

// RedactArgs scrubs URLs, credentials, and key=value secrets from subprocess arguments.
func RedactArgs(args []string) []string {
	if len(args) == 0 {
		return nil
	}
	redacted := make([]string, len(args))
	redactNext := false
	for i, arg := range args {
		if redactNext {
			redacted[i] = Redacted
			redactNext = false
			continue
		}
		lower := strings.ToLower(arg)
		if lower == "--password" || lower == "--token" || lower == "--auth-factor-token" {
			redacted[i] = arg
			redactNext = true
			continue
		}
		if key, _, hasEq := strings.Cut(arg, "="); hasEq {
			keyLower := strings.ToLower(strings.TrimLeft(key, "-"))
			if IsSensitiveKey(keyLower) || strings.Contains(keyLower, "extraheader") {
				redacted[i] = key + "=" + Redacted
				continue
			}
		}
		if strings.Contains(arg, "://") {
			redacted[i] = RedactURL(arg)
			continue
		}
		redacted[i] = RedactString(arg)
	}
	return redacted
}

// RedactBody formats a complete textual or structured HTTP body preview with
// secret redaction applied before truncating the rendered preview to limit.
// Unparseable structured JSON/form bodies are omitted rather than partially
// logged. Returns (preview, truncated).
func RedactBody(contentType string, body []byte, limit int) (string, bool) {
	return redactBody(contentType, body, limit, false)
}

func redactBody(contentType string, body []byte, limit int, incomplete bool) (string, bool) {
	if len(body) == 0 {
		return "", false
	}
	if limit <= 0 {
		limit = 4096
	}
	mediaType := strings.ToLower(strings.TrimSpace(strings.Split(contentType, ";")[0]))
	isJSON := mediaType == "application/json" || strings.HasSuffix(mediaType, "+json")
	isForm := mediaType == "application/x-www-form-urlencoded"

	if incomplete && (isJSON || isForm) {
		return "[omitted: incomplete structured body]", true
	}

	var rendered string
	switch {
	case isJSON:
		out, ok := redactJSONBytes(body)
		if !ok {
			return "[omitted: unparseable JSON body]", incomplete
		}
		rendered = out
	case isForm:
		out, ok := redactFormBytes(body)
		if !ok {
			return "[omitted: unparseable form body]", incomplete
		}
		rendered = out
	default:
		if !utf8.Valid(body) {
			return "[binary omitted]", incomplete
		}
		rendered = RedactString(string(body))
	}

	truncated := incomplete
	if len(rendered) > limit {
		rendered = truncateUTF8(rendered, limit)
		truncated = true
	}
	return rendered, truncated
}

func redactJSONBytes(raw []byte) (string, bool) {
	var parsed any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(&parsed); err != nil {
		return "", false
	}
	// Reject trailing garbage after the first JSON value.
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		return "", false
	}
	cleaned := redactStructuredValue(parsed)
	encoded, err := json.Marshal(cleaned)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

func redactStructuredValue(v any) any {
	switch typed := v.(type) {
	case map[string]any:
		return redactAnyMap(typed)
	case map[string]string:
		out := make(map[string]string, len(typed))
		for k, val := range typed {
			if IsSensitiveKey(k) || IsSensitiveHeader(k) {
				out[k] = Redacted
			} else {
				out[k] = RedactString(val)
			}
		}
		return out
	case []any:
		out := make([]any, len(typed))
		for i, item := range typed {
			out[i] = redactStructuredValue(item)
		}
		return out
	case []string:
		out := make([]string, len(typed))
		for i, item := range typed {
			out[i] = RedactString(item)
		}
		return out
	case string:
		return RedactString(typed)
	default:
		return v
	}
}

func redactAnyMap(m map[string]any) map[string]any {
	_, isJWK := m["kty"]
	_, hasOAuthContext := m["code_verifier"]
	if !hasOAuthContext {
		_, hasOAuthContext = m["redirect_uri"]
	}
	out := make(map[string]any, len(m))
	for k, val := range m {
		lower := strings.ToLower(k)
		if IsSensitiveKey(k) || IsSensitiveHeader(k) || (isJWK && jwkPrivateFields[lower]) || (hasOAuthContext && lower == "code") {
			out[k] = Redacted
			continue
		}
		out[k] = redactStructuredValue(val)
	}
	return out
}

func redactFormBytes(raw []byte) (string, bool) {
	values, err := url.ParseQuery(string(raw))
	if err != nil {
		return "", false
	}
	for k, vals := range values {
		if isSensitiveQueryKey(k) {
			values[k] = []string{Redacted}
			continue
		}
		for i, v := range vals {
			values[k][i] = RedactString(v)
		}
	}
	return encodeQueryStable(values), true
}

func truncateUTF8(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	for maxBytes > 0 && !utf8.RuneStart(s[maxBytes]) {
		maxBytes--
	}
	return s[:maxBytes]
}

// RedactingHandler wraps an slog.Handler and redacts secret keys, sensitive
// groups, nested maps, and credential patterns before writing.
type RedactingHandler struct {
	inner          slog.Handler
	level          slog.Level
	sensitiveGroup bool
}

// NewRedactingHandler constructs a text slog.Handler writing to out at level
// with automatic secret redaction and TRACE level formatting.
func NewRedactingHandler(out io.Writer, level slog.Level) *RedactingHandler {
	if out == nil {
		out = io.Discard
	}
	text := slog.NewTextHandler(out, &slog.HandlerOptions{
		Level: level,
		ReplaceAttr: func(groups []string, a slog.Attr) slog.Attr {
			if len(groups) == 0 && a.Key == slog.LevelKey {
				if lvl, ok := a.Value.Any().(slog.Level); ok && lvl <= LevelTrace {
					return slog.String(slog.LevelKey, "TRACE")
				}
			}
			return redactAttr(a, hasSensitiveGroup(groups))
		},
	})
	return &RedactingHandler{inner: text, level: level}
}

func hasSensitiveGroup(groups []string) bool {
	return slices.ContainsFunc(groups, IsSensitiveKey)
}

func (h *RedactingHandler) Enabled(ctx context.Context, level slog.Level) bool {
	if level < h.level || h.level >= LevelOff {
		return false
	}
	return h.inner.Enabled(ctx, level)
}

func (h *RedactingHandler) Handle(ctx context.Context, record slog.Record) error {
	if !h.Enabled(ctx, record.Level) {
		return nil
	}
	cloned := slog.NewRecord(record.Time, record.Level, RedactString(record.Message), record.PC)
	record.Attrs(func(a slog.Attr) bool {
		cloned.AddAttrs(redactAttr(a, h.sensitiveGroup))
		return true
	})
	return h.inner.Handle(ctx, cloned)
}

func (h *RedactingHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	cleaned := make([]slog.Attr, len(attrs))
	for i, a := range attrs {
		cleaned[i] = redactAttr(a, h.sensitiveGroup)
	}
	return &RedactingHandler{
		inner:          h.inner.WithAttrs(cleaned),
		level:          h.level,
		sensitiveGroup: h.sensitiveGroup,
	}
}

func (h *RedactingHandler) WithGroup(name string) slog.Handler {
	return &RedactingHandler{
		inner:          h.inner.WithGroup(name),
		level:          h.level,
		sensitiveGroup: h.sensitiveGroup || IsSensitiveKey(name),
	}
}

func redactAttr(a slog.Attr, insideSensitiveGroup bool) slog.Attr {
	if a.Equal(slog.Attr{}) {
		return a
	}
	if insideSensitiveGroup || IsSensitiveKey(a.Key) {
		val := a.Value.Resolve()
		if val.Kind() == slog.KindGroup {
			return redactGroupAttr(a.Key, val.Group(), true)
		}
		return slog.String(a.Key, Redacted)
	}
	val := a.Value.Resolve()
	switch val.Kind() {
	case slog.KindString:
		return slog.String(a.Key, RedactString(val.String()))
	case slog.KindGroup:
		return redactGroupAttr(a.Key, val.Group(), IsSensitiveKey(a.Key))
	case slog.KindAny:
		return slog.Attr{Key: a.Key, Value: redactAnyValue(val.Any())}
	case slog.KindBool, slog.KindDuration, slog.KindFloat64, slog.KindInt64, slog.KindTime, slog.KindUint64, slog.KindLogValuer:
		return a
	default:
		return a
	}
}

func redactGroupAttr(key string, group []slog.Attr, sensitive bool) slog.Attr {
	cleaned := make([]slog.Attr, len(group))
	for i, sub := range group {
		cleaned[i] = redactAttr(sub, sensitive)
	}
	return slog.Attr{Key: key, Value: slog.GroupValue(cleaned...)}
}

func redactAnyValue(raw any) slog.Value {
	switch typed := raw.(type) {
	case nil:
		return slog.AnyValue(nil)
	case string:
		return slog.StringValue(RedactString(typed))
	case error:
		return slog.StringValue(RedactString(typed.Error()))
	case http.Header:
		return slog.AnyValue(RedactHeaders(typed))
	case map[string]string, map[string]any, []any, []string:
		return slog.AnyValue(redactStructuredValue(typed))
	case fmt.Stringer:
		return slog.StringValue(RedactString(typed.String()))
	default:
		return slog.StringValue(RedactString(fmt.Sprint(typed)))
	}
}
