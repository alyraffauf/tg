package termui

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/alyraffauf/tg/cmd/internal/backend"
)

const (
	MaxPrettyJSONDepth       = 64
	MaxPrettyJSONOutputBytes = 4 << 20
)

func FormatBoundedJSON(raw json.RawMessage) []byte {
	if CanPrettyIndentJSON(raw, MaxPrettyJSONDepth, MaxPrettyJSONOutputBytes) {
		var pretty bytes.Buffer
		if json.Indent(&pretty, raw, "", "  ") == nil {
			return pretty.Bytes()
		}
	}
	return CompactJSONBytes(raw)
}

func CompactJSONBytes(raw []byte) []byte {
	var compact bytes.Buffer
	if json.Compact(&compact, raw) == nil {
		return compact.Bytes()
	}
	return raw
}

// CanPrettyIndentJSON performs a linear, zero-allocation scan to ensure
// json.Indent will neither exceed maxDepth nor expand output past maxOut bytes.
func CanPrettyIndentJSON(raw []byte, maxDepth, maxOut int) bool {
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

// EscapeTerminalControls neutralizes ASCII and C1 control runes (except \n and \t)
// and invalid UTF-8 bytes so untrusted remote responses cannot inject terminal escapes.
func EscapeTerminalControls(raw []byte) string {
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

// EscapeJSONTerminalControls neutralizes ASCII/C1 control runes in JSON text
// using valid JSON \uXXXX escapes so interactive output remains valid JSON.
func EscapeJSONTerminalControls(raw []byte) string {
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

func TerminalCommentText(text string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return -1
		}
		return r
	}, text)
}

func ShortRecordKey(uri string) string {
	if _, after, ok := strings.CutLast(uri, "/"); ok {
		return after
	}
	return uri
}

func AuthorDisplay(author backend.Author) string {
	if author.Handle != "" {
		return author.Handle
	}
	if author.DID != "" {
		return author.DID
	}
	return "—"
}

func ArtifactTagDisplay(tags []string) string {
	if len(tags) == 0 {
		return "—"
	}
	return strings.Join(tags, ", ")
}

func SecretCreator(author backend.Author) string {
	if author.Handle != "" {
		return author.Handle
	}
	return author.DID
}

func FormatAuthAccountActive(item backend.AuthAccountResult) string {
	switch {
	case item.Active && item.Pinned:
		return "✓ (pinned)"
	case item.Active:
		return "✓"
	case item.Pinned:
		return "pinned"
	default:
		return ""
	}
}

func ShortCommit(commit string) string {
	if len(commit) <= 7 {
		return commit
	}
	return commit[:7]
}

//nolint:forbidigo // backend.Pipeline.Trigger is an untyped JSON trigger payload
func PipelineTrigger(trigger map[string]any) string {
	triggerType, _ := trigger["$type"].(string)
	ref, _ := trigger["ref"].(string)
	switch triggerType {
	case "org.tangled.event.push":
		if ref == "" {
			return "push"
		}
		return "push " + ref
	case "org.tangled.event.pullRequest":
		sourceBranch, _ := trigger["sourceBranch"].(string)
		targetBranch, _ := trigger["targetBranch"].(string)
		if sourceBranch != "" && targetBranch != "" {
			return "pull request " + sourceBranch + " → " + targetBranch
		}
		return "pull request"
	case "org.tangled.ci.trigger.manual":
		if ref == "" {
			return "manual"
		}
		return "manual " + ref
	case "org.tangled.ci.trigger.schedule":
		if ref == "" {
			return "schedule"
		}
		return "schedule " + ref
	default:
		return "unknown"
	}
}

func PipelineStatusSummaryWithTheme(theme UITheme, workflows []backend.PipelineWorkflow) string {
	counts := make(map[string]int)
	for _, workflow := range workflows {
		counts[workflow.Status]++
	}
	statuses := []struct {
		name   string
		symbol string
		label  string
	}{
		{"failed", "✗", "failed"},
		{"timeout", "✗", "timed out"},
		{"running", "●", "running"},
		{"pending", "○", "pending"},
		{"blocked", "○", "awaiting approval"},
		{"cancelled", "⊘", "cancelled"},
		{"success", "✓", "passed"},
	}

	parts := make([]string, 0, len(statuses))
	for _, status := range statuses {
		if count := counts[status.name]; count > 0 {
			part := status.symbol + " " + strconv.Itoa(count) + " " + status.label
			if style, ok := theme.workflowStatusStyle(status.name); ok {
				part = style.Render(part)
			}
			parts = append(parts, part)
		}
	}
	if len(parts) == 0 {
		return "unknown"
	}
	sep := " · "
	if theme.Caps.ColorEnabled {
		sep = theme.Subtle.Render(sep)
	}
	return strings.Join(parts, sep)
}

func (theme UITheme) WorkflowStatus(status string) string {
	status = SanitizeTerminalText(status)
	label := WorkflowStatusLabel(status)
	if style, ok := theme.workflowStatusStyle(status); ok {
		return style.Render(label)
	}
	return label
}

func WorkflowStatusLabel(status string) string {
	switch status {
	case "success":
		return "✓ success"
	case "failed", "timeout":
		return "✗ " + status
	case "running":
		return "● running"
	case "pending":
		return "○ pending"
	case "blocked":
		return "○ awaiting approval"
	case "cancelled":
		return "⊘ cancelled"
	default:
		return status
	}
}

func FormatOptionalBool(value *bool) string {
	if value == nil {
		return "unknown"
	}
	return strconv.FormatBool(*value)
}

func FormatRepoSource(source *backend.RepoSource) string {
	if source == nil {
		return ""
	}
	if source.Kind == "tangled" {
		return source.Repo
	}
	return source.URL
}
