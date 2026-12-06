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
		ch := raw[i]
		switch {
		case isJSONSpace(ch):
			start := i
			for i < len(raw) && isJSONSpace(raw[i]) {
				i++
			}
			out.WriteString(raw[start:i])

		case ch == '{' || ch == '}' || ch == '[' || ch == ']' || ch == ':' || ch == ',':
			out.WriteString(theme.jsonPunct.Render(raw[i : i+1]))
			i++

		case ch == '"':
			end := scanJSONString(raw, i)
			token := raw[i:end]
			if isObjectKey(raw, end) {
				out.WriteString(theme.jsonKey.Render(token))
			} else {
				out.WriteString(theme.jsonString.Render(token))
			}
			i = end

		case ch == '-' || (ch >= '0' && ch <= '9'):
			end := scanJSONNumber(raw, i)
			out.WriteString(theme.jsonNumber.Render(raw[i:end]))
			i = end

		case strings.HasPrefix(raw[i:], "true"):
			out.WriteString(theme.jsonBool.Render("true"))
			i += 4

		case strings.HasPrefix(raw[i:], "false"):
			out.WriteString(theme.jsonBool.Render("false"))
			i += 5

		case strings.HasPrefix(raw[i:], "null"):
			out.WriteString(theme.jsonNull.Render("null"))
			i += 4

		default:
			out.WriteByte(ch)
			i++
		}
	}

	return out.String()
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
