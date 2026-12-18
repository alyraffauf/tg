package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

const (
	maxPrettyJSONDepth       = 64
	maxPrettyJSONOutputBytes = 4 << 20
)

func newAPICommand(service *app.Service) *cobra.Command {
	var fields []string
	var method string

	command := &cobra.Command{
		Use:     "api <nsid>",
		Aliases: []string{"xrpc"},
		Short:   "Call an XRPC method on the appview",
		Long: "Call an XRPC GET or unauthenticated POST method on the configured Tangled appview (default: https://api.tangled.org).\n\n" +
			"For GET requests, repeatable -f/--field KEY=VALUE flags are sent as query parameters (repeating a key sends multiple query parameters). " +
			"For POST requests, -f/--field KEY=VALUE flags build a top-level JSON object where valid JSON values (numbers, booleans, null, arrays, objects, quoted strings) are encoded as JSON and other values are encoded as strings (repeating a key overrides the previous value).\n\n" +
			"By default, JSON responses are pretty-printed directly to stdout (falling back to compact JSON for deeply nested or very large payloads); non-JSON responses are escaped on interactive terminals and written verbatim when redirected. Pass --json for a structured envelope including status and content type, or --markdown for Markdown output.\n\n" +
			"GET requests follow --read-auth / --anonymous. POST requests are sent without viewer or service auth; procedures requiring authentication (such as private enrichment or Pocket writes) need a dedicated command or authenticated client.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if strings.EqualFold(strings.TrimSpace(method), "post") {
				if err := preflightDynamicTemplate(cmd, &app.APIResult{}); err != nil {
					return err
				}
			}
			result, err := service.CallAPI(cmd.Context(), app.APIOptions{
				NSID:   args[0],
				Method: method,
				Fields: fields,
			})
			if err != nil {
				return err
			}
			mode, err := resolveOutputMode(cmd)
			if err != nil {
				return err
			}
			if mode.kind == outputHuman {
				return renderAPIResult(cmd.OutOrStdout(), result)
			}
			if mode.kind == outputJSON && len(result.Data) > 0 && !canPrettyIndentJSON(result.Data, maxPrettyJSONDepth, maxPrettyJSONOutputBytes) {
				return renderCompactAPIEnvelope(cmd.OutOrStdout(), result)
			}
			return output(cmd, result, func(res *app.APIResult) {
				_ = renderAPIResult(cmd.OutOrStdout(), res)
			})
		},
	}

	command.Flags().StringArrayVarP(&fields, "field", "f", nil, "Query parameter for GET, or JSON field for POST as KEY=VALUE (repeatable)")
	command.Flags().StringVarP(&method, "method", "X", "get", "HTTP method: get or post")
	_ = command.RegisterFlagCompletionFunc("method", func(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective) {
		return []string{"get", "post"}, cobra.ShellCompDirectiveNoFileComp
	})
	return command
}

func renderAPIResult(writer io.Writer, result *app.APIResult) error {
	return renderAPIResultWithCaps(writer, detectTerminalCaps(writer), detectJSONTerminalCaps(writer), result)
}

func renderAPIResultWithCaps(writer io.Writer, termCaps, jsonCaps terminalCaps, result *app.APIResult) error {
	if len(result.Data) > 0 {
		return renderRawJSONWithCaps(writer, termCaps, jsonCaps, result.Data)
	}
	if len(result.Raw) > 0 {
		if termCaps.interactive {
			if _, err := io.WriteString(writer, escapeTerminalControls(result.Raw)); err != nil {
				return fmt.Errorf("write XRPC response: %w", err)
			}
			return nil
		}
		if _, err := writer.Write(result.Raw); err != nil {
			return fmt.Errorf("write XRPC response: %w", err)
		}
	}
	return nil
}

func renderRawJSONWithCaps(writer io.Writer, termCaps, jsonCaps terminalCaps, raw json.RawMessage) error {
	formatted := formatBoundedJSON(raw)
	if termCaps.interactive {
		text := escapeJSONTerminalControls(formatted) + "\n"
		if !jsonCaps.colorEnabled || len(text) > maxPrettyJSONOutputBytes {
			_, err := io.WriteString(writer, text)
			return err
		}
		return writeStyledWithCaps(writer, jsonCaps, highlightJSON(text, newTheme(jsonCaps)))
	}
	if _, err := writer.Write(formatted); err != nil {
		return err
	}
	_, err := writer.Write([]byte{'\n'})
	return err
}

func renderCompactAPIEnvelope(writer io.Writer, result *app.APIResult) error {
	copyResult := *result
	copyResult.Data = compactJSONBytes(result.Data)
	var buf bytes.Buffer
	if err := json.NewEncoder(&buf).Encode(&copyResult); err != nil {
		return err
	}
	if detectTerminalCaps(writer).interactive {
		_, err := io.WriteString(writer, escapeJSONTerminalControls(buf.Bytes()))
		return err
	}
	_, err := writer.Write(buf.Bytes())
	return err
}

func formatBoundedJSON(raw json.RawMessage) []byte {
	if canPrettyIndentJSON(raw, maxPrettyJSONDepth, maxPrettyJSONOutputBytes) {
		var pretty bytes.Buffer
		if json.Indent(&pretty, raw, "", "  ") == nil {
			return pretty.Bytes()
		}
	}
	return compactJSONBytes(raw)
}

func compactJSONBytes(raw []byte) []byte {
	var compact bytes.Buffer
	if json.Compact(&compact, raw) == nil {
		return compact.Bytes()
	}
	return raw
}

// canPrettyIndentJSON performs a linear, zero-allocation scan to ensure
// json.Indent will neither exceed maxDepth nor expand output past maxOut bytes.
func canPrettyIndentJSON(raw []byte, maxDepth, maxOut int) bool {
	if len(raw) > maxOut {
		return false
	}
	depth := 0
	estimated := len(raw)

	for i := 0; i < len(raw); i++ {
		switch raw[i] {
		case '"':
			i = scanJSONStringEnd(raw, i)
		case '{', '[':
			depth++
			estimated += 1 + 2*depth
		case '}', ']':
			depth = max(0, depth-1)
			estimated += 1 + 2*depth
		case ',':
			estimated += 1 + 2*depth
		case ':':
			estimated++
		}
		if depth > maxDepth || estimated > maxOut {
			return false
		}
	}
	return true
}

func scanJSONStringEnd(raw []byte, start int) int {
	for i := start + 1; i < len(raw); i++ {
		if raw[i] == '\\' {
			i++
			continue
		}
		if raw[i] == '"' {
			return i
		}
	}
	return len(raw) - 1
}

// escapeTerminalControls neutralizes ASCII and C1 control runes (except \n and \t)
// and invalid UTF-8 bytes so untrusted remote responses cannot inject terminal escapes.
func escapeTerminalControls(raw []byte) string {
	var out strings.Builder
	out.Grow(len(raw))
	for i := 0; i < len(raw); {
		r, size := utf8.DecodeRune(raw[i:])
		if r == utf8.RuneError && size == 1 {
			fmt.Fprintf(&out, "\\x%02x", raw[i])
			i++
			continue
		}
		i += size
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			if r <= 0xff {
				fmt.Fprintf(&out, "\\x%02x", r)
			} else {
				fmt.Fprintf(&out, "\\u%04x", r)
			}
			continue
		}
		out.WriteRune(r)
	}
	return out.String()
}

// escapeJSONTerminalControls neutralizes ASCII/C1 control runes in JSON text
// using valid JSON \uXXXX escapes so interactive output remains valid JSON.
func escapeJSONTerminalControls(raw []byte) string {
	var out strings.Builder
	out.Grow(len(raw))
	for i := 0; i < len(raw); {
		r, size := utf8.DecodeRune(raw[i:])
		if r == utf8.RuneError && size == 1 {
			fmt.Fprintf(&out, "\\u%04x", raw[i])
			i++
			continue
		}
		i += size
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			fmt.Fprintf(&out, "\\u%04x", r)
			continue
		}
		out.WriteRune(r)
	}
	return out.String()
}
