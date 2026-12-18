package tgmcp

import (
	"encoding/json"
	"maps"
	"math"
	"strings"

	"github.com/google/jsonschema-go/jsonschema"
)

var (
	repoTarget         = property{"type": "string", "description": "Tangled repository as handle/repo (such as aly.codes/tg) or bare repository DID (did:plc:...)", "pattern": `^(?:[^\s/]+/[^\s/]+|did:[a-z]+:[^\s/]+)$`}
	ticketRef          = property{"type": "string", "description": "Issue or pull request reference: record key (with optional leading '#'), Tangled web URL, or org.tangled.track.ticket at:// URI", "pattern": `^\s*\S+\s*$`}
	recordKey          = property{"type": "string", "description": "Record key, the final component of the record's at:// URI", "pattern": `^[^\s/]+$`}
	recordTitle        = property{"type": "string", "description": "Issue or pull request title", "pattern": `\S`}
	resultLimit        = property{"type": "integer", "exclusiveMinimum": 0, "maximum": int64(math.MaxInt64)}
	account            = property{"type": "string", "description": "Account handle or DID", "minLength": 1}
	labelRef           = property{"type": "string", "description": "Exact label name, definition key, or definition AT-URI on the repository", "minLength": 1}
	assignee           = property{"type": "string", "description": "Account handle, DID, or \"me\" for the active account", "minLength": 1}
	absolutePath       = property{"type": "string", "description": "Absolute path on the server's filesystem", "pattern": `^/`}
	commitSHA          = property{"type": "string", "description": "Full 40- or 64-character hex commit SHA", "pattern": `^[0-9a-fA-F]{40}(?:[0-9a-fA-F]{24})?$`}
	sortOrder          = choice("asc", "desc")
	contributionPolicy = choice("anyone", "members", "collaborators")
	topicName          = property{"type": "string", "description": "Repository topic name (1-50 UTF-8 bytes)", "pattern": `^[^\x00]*\S[^\x00]*$`}
	triggerKind        = choice("push", "pr", "pull", "pull-request", "manual", "schedule", "org.tangled.event.push", "org.tangled.event.pullRequest", "org.tangled.ci.trigger.manual", "org.tangled.ci.trigger.schedule")
)

// Keep exact int64 bounds on the wire. jsonschema.Schema stores its numeric
// bounds as floats, so use the resolved copy only for validation.
type (
	property map[string]any
	param    struct {
		name   string
		schema property
	}
)

var (
	nonempty      = property{"type": "string", "minLength": 1}
	textValue     = property{"type": "string"}
	boolean       = property{"type": "boolean", "default": false}
	workflowInput = property{
		"type": "object", "description": "One repeatable key/value workflow input for trigger_pipeline.",
		"additionalProperties": false, "required": []string{"key", "value"},
		"properties": map[string]property{
			"key":   {"type": "string", "description": "Input name exposed to workflows as TANGLED_INPUT_<KEY>", "minLength": 1, "pattern": `^[^\s=\x00]+$`},
			"value": {"type": "string", "description": "Input value"},
		},
	}
)

func inputSchema(params []param) (property, *jsonschema.Resolved) {
	properties := map[string]property{
		"as_account": optional(property{
			"type":        "string",
			"description": "Use this saved tg handle or DID for this call only. Overrides the server and checkout defaults. See list_accounts.",
			"pattern":     `^\s*@?[^\s@]+\s*$`,
		}),
	}
	var required []string
	for _, p := range params {
		properties[p.name] = p.schema
		if _, ok := p.schema["default"]; !ok {
			required = append(required, p.name)
		}
	}
	spec := property{"type": "object", "additionalProperties": false, "properties": properties}
	if len(required) > 0 {
		spec["required"] = required
	}
	data, err := json.Marshal(spec)
	if err != nil {
		panic(err)
	}
	var s schema
	if err := json.Unmarshal(data, &s); err != nil {
		panic(err)
	}
	unicodePatterns(&s)
	return spec, resolve(&s)
}

func choice(values ...string) property { return property{"type": "string", "enum": values} }

func positiveInt(maximum int) property {
	return property{"type": "integer", "minimum": 1, "maximum": maximum}
}

func arrayOf(item property) property { return property{"type": "array", "items": item} }

func oneOrMore(item property) property {
	return property{"type": "array", "items": item, "minItems": 1}
}

func optional(s property) property {
	return property{"anyOf": []property{s, {"type": "null"}}, "default": nil}
}

func withDefault(s property, value any) property {
	out := maps.Clone(s)
	out["default"] = value
	return out
}

// Pydantic's whitespace class includes Unicode separators. RE2's shorthand
// is ASCII-only. Keep the advertised patterns unchanged for MCP clients.
func unicodePatterns(s *schema) {
	if s == nil {
		return
	}
	const space = `\s\v\x{85}\p{Z}`
	if s.Pattern != `^[^=]+=[\s\S]*$` {
		s.Pattern = strings.ReplaceAll(s.Pattern, `[^\s`, "[^"+space)
		s.Pattern = strings.ReplaceAll(s.Pattern, `\s*`, "["+space+"]*")
		s.Pattern = strings.ReplaceAll(s.Pattern, `\S`, "[^"+space+"]")
	}
	for _, v := range s.Properties {
		unicodePatterns(v)
	}
	for _, v := range s.AnyOf {
		unicodePatterns(v)
	}
	unicodePatterns(s.Items)
}
