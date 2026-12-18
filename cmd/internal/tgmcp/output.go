// Package tgmcp exposes tg's application services over MCP.
package tgmcp

import (
	"bytes"
	"encoding/json"
	"errors"
	"reflect"
	"strconv"
	"strings"

	"github.com/google/jsonschema-go/jsonschema"

	"github.com/alyraffauf/tg/cmd/internal/backend"
)

type schema = jsonschema.Schema

// The two CLI commands returning top-level arrays use FastMCP's result envelope.
type (
	accountList  []backend.AuthAccountResult
	pipelineList []backend.Pipeline
)

type logBatch struct {
	Events     []backend.PipelineLogEvent `json:"events"`
	StopReason string                     `json:"stopReason"`
	Error      *string                    `json:"error"`
}

func resultSchema(t reflect.Type) *schema {
	s := typeSchema(t)
	if t.Kind() != reflect.Slice {
		return s
	}
	result := nullable(s)
	result.Description = descriptions[t.Name()]
	return &schema{Type: "object", Properties: map[string]*schema{"result": result}, Required: []string{"result"}, PropertyOrder: []string{"result"}, Extra: map[string]any{"x-fastmcp-wrap-result": true}}
}

// Derive the wire shape and field order from tg's JSON types. MCP expands
// omitted fields and distinguishes nullable lists from lists defaulting to [].
func typeSchema(t reflect.Type) *schema {
	switch {
	case t == reflect.TypeFor[json.RawMessage]():
		return &schema{}
	case t.Kind() == reflect.Pointer:
		return nullable(typeSchema(t.Elem()))
	case t.Kind() == reflect.Struct:
		s := &schema{Type: "object", Description: descriptions[t.Name()], Properties: map[string]*schema{}}
		for field := range t.Fields() {
			name, options, _ := strings.Cut(field.Tag.Get("json"), ",")
			if name == "" || name == "-" {
				continue
			}
			key := t.Name() + "." + name
			prop, required := resultField(key, field.Type, options)
			s.Properties[name] = prop
			s.PropertyOrder = append(s.PropertyOrder, name)
			if required {
				s.Required = append(s.Required, name)
			}
		}
		return s
	case t.Kind() == reflect.Slice:
		return &schema{Type: "array", Items: typeSchema(t.Elem())}
	case t.Kind() == reflect.Map:
		return &schema{Type: "object", AdditionalProperties: typeSchema(t.Elem())}
	case t.Kind() == reflect.Interface:
		return &schema{Description: "Spindle JSON value"}
	case t.Kind() == reflect.String:
		return &schema{Type: "string"}
	case t.Kind() == reflect.Bool:
		return &schema{Type: "boolean"}
	case t.Kind() >= reflect.Int && t.Kind() <= reflect.Int64:
		return &schema{Type: "integer"}
	default:
		panic("unsupported tg result type: " + t.String())
	}
}

func nullable(s *schema) *schema { return &schema{AnyOf: []*schema{s, {Type: "null"}}} }

func resultField(key string, t reflect.Type, options string) (*schema, bool) {
	s := typeSchema(t)
	required := options == "" && t.Kind() != reflect.Slice && t.Kind() != reflect.Pointer
	switch key {
	case "ItemListResult.items", "RepoListResult.items", "StringListResult.items", "SSHKeyListResult.items", "Pipeline.trigger", "Pipeline.workflows":
		s = nullable(s)
		required = true
	case "PullWatchEvent.data", "PullWatchResult.events", "PullWatchResult.errors", "AttestationListResult.items":
		required = true
	case "ViewResult.comments", "ViewResult.pipelines", "RepoDefaultRemoteResult.candidates", "AuthAccountResult.warnings":
		s = nullable(s)
	case "PRCreateResult.patchStatus":
		required = false
		s.Default = json.RawMessage(`"submitted"`)
	case "PipelineStatusesResult.hasFailures", "SpindleInfoResult.healthy",
		"ActorProfileResult.hasProfile", "ActorActivityResult.truncated",
		"KnotInfoResult.healthy", "RecordResult.value", "RecordHistoryEntry.attested",
		"RepoCreateResult.repoDid", "RepoCreateResult.declared", "RepoForkResult.repoDid",
		"RepoForkResult.declared", "RepoDefaultRemoteCandidate.preferred":
		required = false
	}
	if !required && s.Default == nil && key != "AuthAccountResult.warnings" {
		s.Default = zeroDefault(s.Type)
	}
	if desc := descriptions[key]; desc != "" {
		s.Description = desc
	}
	s.Enum = outputEnums[key]
	return s, required
}

var outputEnums = map[string][]any{
	"PRCreateResult.patchStatus":      {"submitted", "rejected", "unknown"},
	"RepoDefaultRemoteResult.action":  {"inspect", "set", "unset"},
	"CollaboratorChangeResult.action": {"added", "removed"},
	"logBatch.stopReason":             {"complete", "timeout", "event_limit", "byte_limit", "error"},
}

var descriptions = map[string]string{
	"Item":                           "Issue or pull request listing entry.",
	"Label":                          "A label definition, or a label applied to an issue or pull request.",
	"LabelDefinition":                "A repository label definition with its key, display name, and optional hex color.",
	"Artifact":                       "A release artifact attached to a repository commit/tag.",
	"Pipeline.trigger":               "Trigger metadata supplied by the spindle",
	"CreatedRecordResult.rkey":       "Record key for view or edit calls",
	"CreatedRecordResult.uri":        "ATProto record URI. The final component is the rkey.",
	"UpdatedRecordResult.rkey":       "Updated record key. Use a view tool to read the result.",
	"MergePullResult":                "Merge result, including whether tg recorded the ATProto status.",
	"MergePullResult.merged":         "True when the code landed on the target branch",
	"MergePullResult.statusRecorded": "Whether tg recorded the PR status. Check merged to see whether the code landed.",
	"MergePullResult.warnings":       "Status recording errors after the code landed",
	"PRCreateResult.patchStatus":     "Whether the ticket's patch was saved. Anything other than submitted is only reported in a failed call's partial output.",
	"PRCreateResult.uri":             "Created PR record URI. The final component is the rkey.",
	"PRUpdateResult.rkey":            "Updated pull request record key. Use view_pull_request to read the result.",
	"PullWatchEvent.data":            "PR activity payload selected by event type",
	"ReactionCreateResult.rkey":      "Reaction record key",
	"ReactionCreateResult.uri":       "ATProto reaction record URI",
	"ReactionCreateResult.subject":   "AT-URI of the reacted ticket or comment",
	"ReactionCreateResult.reaction":  "Canonical emoji reaction",
	"ReactionDeleteResult.rkey":      "Deleted reaction record key",
	"ReactionDeleteResult.uri":       "Deleted reaction record URI",
	"RecordResult.value":             "JSON value of the ATProto record",
	"RecordHistoryEntry.value":       "Optional JSON value of this revision",
	"RepoCreateResult.cloned":        "Whether the requested local clone succeeded",
	"RepoCreateResult.pushed":        "Whether the requested push succeeded",
	"RepoCreateResult.warnings":      "Registration or setup warnings. Check the repository before retrying.",
	"RepoForkResult.declared":        "Whether the owner declaration for the fork was written",
	"AttestationEntry.private":       "True when the attestation belongs to a private repository. Retries write it to Pocket.",
	"APIResult.data":                 "Parsed JSON response payload, when applicable",
	"accountList":                    "Top-level array returned by tg auth list.",
	"pipelineList":                   "Top-level array returned by tg pipeline list.",
	"PipelineLogEvent":               "One JSON line emitted by tg pipeline logs --json.",
	"logBatch":                       "Collected log events and why collection stopped.",
	"logBatch.stopReason":            "Why collection stopped. complete means the stream ended successfully.",
	"logBatch.error":                 "Stream error. Collected events remain available.",
}

func decodeJSON(data []byte) (any, error) {
	if !json.Valid(data) {
		return nil, errors.New("invalid JSON")
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	var v any
	if err := d.Decode(&v); err != nil {
		return nil, err
	}
	return v, nil
}

// Project typed results directly into the MCP shape. Supply zero values even
// for fields tg omits on the CLI, and preserve nullable lists and raw JSON.
func project(s *schema, v reflect.Value) any {
	if !v.IsValid() {
		return nil
	}
	if v.Kind() == reflect.Pointer {
		if v.IsNil() {
			return nil
		}
		v = v.Elem()
	}
	if v.Type() == reflect.TypeFor[json.RawMessage]() {
		return v.Interface()
	}
	if len(s.AnyOf) > 0 {
		if v.Kind() == reflect.Slice && v.IsNil() {
			return nil
		}
		s = s.AnyOf[0]
	}
	switch {
	case v.Kind() == reflect.Struct:
		return projectObject(s, v)
	case v.Kind() == reflect.Slice:
		items := make([]any, v.Len())
		for i := range items {
			items[i] = project(s.Items, v.Index(i))
		}
		return items
	default:
		return v.Interface()
	}
}

func projectObject(s *schema, v reflect.Value) map[string]any {
	obj := make(map[string]any, len(s.Properties))
	typ := v.Type()
	for i := range typ.NumField() {
		field := typ.Field(i)
		name, option, _ := strings.Cut(field.Tag.Get("json"), ",")
		prop := s.Properties[name]
		if prop == nil {
			continue
		}
		value := v.Field(i)
		switch {
		case name == "patchStatus" && value.IsZero():
			obj[name] = backend.PatchSubmitted
		case option == "omitempty" && value.Kind() == reflect.Slice && value.IsNil() && prop.Default == nil:
			obj[name] = []any{}
		default:
			obj[name] = project(prop, value)
		}
	}
	return obj
}

func zeroDefault(kind string) json.RawMessage {
	switch kind {
	case "string":
		return json.RawMessage(`""`)
	case "integer":
		return json.RawMessage("0")
	case "boolean":
		return json.RawMessage("false")
	case "array":
		return nil
	default:
		return json.RawMessage("null")
	}
}

// Text-only clients see the compact JSON in tg field order. Encoding a map
// directly would alphabetize the keys and escape HTML in Markdown bodies.
func textResult(s *schema, value any) (string, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := writeValue(&buf, enc, s, value); err != nil {
		return "", err
	}
	return buf.String(), nil
}

func writeValue(buf *bytes.Buffer, enc *json.Encoder, s *schema, value any) error {
	if len(s.AnyOf) > 0 {
		s = s.AnyOf[0]
	}
	if object, ok := value.(map[string]any); ok && len(s.PropertyOrder) > 0 {
		return writeObject(buf, enc, s, object)
	}
	if items, ok := value.([]any); ok && s.Items != nil {
		buf.WriteByte('[')
		for i, item := range items {
			if i > 0 {
				buf.WriteByte(',')
			}
			if err := writeValue(buf, enc, s.Items, item); err != nil {
				return err
			}
		}
		buf.WriteByte(']')
		return nil
	}
	if err := enc.Encode(value); err != nil {
		return err
	}
	buf.Truncate(buf.Len() - 1)
	return nil
}

func writeObject(buf *bytes.Buffer, enc *json.Encoder, s *schema, object map[string]any) error {
	buf.WriteByte('{')
	for i, key := range s.PropertyOrder {
		if i > 0 {
			buf.WriteByte(',')
		}
		// Field names come from tg JSON tags.
		buf.WriteString(strconv.Quote(key))
		buf.WriteByte(':')
		if err := writeValue(buf, enc, s.Properties[key], object[key]); err != nil {
			return err
		}
	}
	buf.WriteByte('}')
	return nil
}
