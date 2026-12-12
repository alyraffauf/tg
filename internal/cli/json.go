package cli

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"
)

// renderJSON writes indented JSON to writer. Interactive color terminals
// receive syntax-highlighted output with identical text content; piped,
// redirected, and NO_COLOR streams receive plain JSON unchanged for consumers.
//
//nolint:forbidigo // JSON serialization boundary accepts any domain result
func renderJSON(writer io.Writer, data any) error {
	caps := detectJSONTerminalCaps(writer)
	if !caps.colorEnabled {
		enc := json.NewEncoder(writer)
		enc.SetIndent("", "  ")
		return enc.Encode(data)
	}

	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetIndent("", "  ")
	if err := enc.Encode(data); err != nil {
		return err
	}
	return writeStyledWithCaps(writer, caps, highlightJSON(buf.String(), newTheme(caps)))
}

// highlightJSON colors JSON tokens without changing any non-ANSI character, so
// stripping ANSI escapes reproduces raw verbatim.
func highlightJSON(raw string, theme uiTheme) string {
	if !theme.caps.colorEnabled {
		return raw
	}

	var out strings.Builder
	out.Grow(len(raw) * 2)

	for i := 0; i < len(raw); {
		rendered, next := highlightJSONToken(raw, i, theme)
		out.WriteString(rendered)
		i = next
	}

	return out.String()
}

func highlightJSONToken(raw string, i int, theme uiTheme) (string, int) {
	ch := raw[i]
	switch {
	case isJSONSpace(ch):
		end := scanJSONSpace(raw, i)
		return raw[i:end], end
	case isJSONPunct(ch):
		return theme.jsonPunct.Render(raw[i : i+1]), i + 1
	case ch == '"':
		end := scanJSONString(raw, i)
		token := raw[i:end]
		if isObjectKey(raw, end) {
			return theme.jsonKey.Render(token), end
		}
		return theme.jsonString.Render(token), end
	case isJSONNumberStart(ch):
		end := scanJSONNumber(raw, i)
		return theme.jsonNumber.Render(raw[i:end]), end
	case strings.HasPrefix(raw[i:], "true"):
		return theme.jsonBool.Render("true"), i + 4
	case strings.HasPrefix(raw[i:], "false"):
		return theme.jsonBool.Render("false"), i + 5
	case strings.HasPrefix(raw[i:], "null"):
		return theme.jsonNull.Render("null"), i + 4
	default:
		return raw[i : i+1], i + 1
	}
}

func isJSONPunct(ch byte) bool {
	switch ch {
	case '{', '}', '[', ']', ':', ',':
		return true
	default:
		return false
	}
}

func isJSONNumberStart(ch byte) bool {
	return ch == '-' || (ch >= '0' && ch <= '9')
}

func scanJSONSpace(raw string, start int) int {
	i := start
	for i < len(raw) && isJSONSpace(raw[i]) {
		i++
	}
	return i
}

func isJSONSpace(ch byte) bool {
	return ch == ' ' || ch == '\t' || ch == '\n' || ch == '\r'
}

func scanJSONString(raw string, start int) int {
	i := start + 1
	for i < len(raw) {
		switch raw[i] {
		case '\\':
			i += 2
		case '"':
			return i + 1
		default:
			i++
		}
	}
	return len(raw)
}

func isObjectKey(raw string, afterString int) bool {
	i := afterString
	for i < len(raw) && isJSONSpace(raw[i]) {
		i++
	}
	return i < len(raw) && raw[i] == ':'
}

func scanJSONNumber(raw string, start int) int {
	i := start
	for i < len(raw) {
		ch := raw[i]
		if (ch >= '0' && ch <= '9') || ch == '-' || ch == '+' || ch == '.' || ch == 'e' || ch == 'E' {
			i++
			continue
		}
		break
	}
	return i
}
