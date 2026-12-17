// Package tangledlex provides generated types and schema validation for Tangled lexicons.
package tangledlex

import (
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/bluesky-social/indigo/atproto/syntax"
	"github.com/rivo/uniseg"
)

//go:embed schemas/org
var schemaFiles embed.FS

// ValidateRecord checks outbound records against the pinned upstream lexicons.
func ValidateRecord(collection string, record any) error {
	data, err := json.Marshal(record)
	if err != nil {
		return err
	}
	var value any
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	object, ok := value.(map[string]any)
	if !ok || object["$type"] != collection {
		return fmt.Errorf("$type must be %q", collection)
	}
	return validateRef(collection, "", value, 0)
}

func loadDefinition(nsid, definition string) (map[string]any, error) {
	data, err := schemaFiles.ReadFile("schemas/" + strings.ReplaceAll(nsid, ".", "/") + ".json")
	if err != nil {
		return nil, fmt.Errorf("no pinned schema for %s: %w", nsid, err)
	}
	var schema struct {
		Defs map[string]map[string]any `json:"defs"`
	}
	if err := json.Unmarshal(data, &schema); err != nil {
		return nil, err
	}
	if definition == "" {
		definition = "main"
	}
	found := schema.Defs[definition]
	if found == nil {
		return nil, fmt.Errorf("missing definition %s#%s", nsid, definition)
	}
	return found, nil
}

func validateRef(reference, base string, value any, depth int) error {
	nsid, definition, _ := strings.Cut(reference, "#")
	if nsid == "" {
		nsid = base
	}
	if nsid == "com.atproto.repo.strongRef" {
		object, ok := value.(map[string]any)
		if !ok {
			return errors.New("strong reference must be an object")
		}
		uri, _ := object["uri"].(string)
		cid, _ := object["cid"].(string)
		if _, err := syntax.ParseAnyATURI(uri); err != nil {
			return err
		}
		_, err := syntax.ParseCID(cid)
		return err
	}
	if nsid == "com.atproto.label.defs" {
		return nil
	}
	schema, err := loadDefinition(nsid, definition)
	if err != nil {
		return err
	}
	return validateValue(schema, nsid, value, depth+1)
}

func validateValue(schema map[string]any, nsid string, value any, depth int) error {
	if depth > 64 {
		return errors.New("record nesting exceeds 64 levels")
	}
	kind, _ := schema["type"].(string)
	switch kind {
	case "record":
		recordSchema, ok := schema["record"].(map[string]any)
		if !ok {
			return errors.New("invalid record schema")
		}
		return validateValue(recordSchema, nsid, value, depth+1)
	case "object":
		return validateObject(schema, nsid, value, depth)
	case "ref":
		ref, ok := schema["ref"].(string)
		if !ok {
			return errors.New("invalid ref schema")
		}
		return validateRef(ref, nsid, value, depth+1)
	case "union":
		return validateUnion(schema, nsid, value, depth)
	case "string":
		return validateString(schema, value)
	case "array":
		return validateArray(schema, nsid, value, depth)
	case "blob":
		return validateBlob(schema, value)
	}
	return nil
}

func validateObject(schema map[string]any, nsid string, value any, depth int) error {
	object, ok := value.(map[string]any)
	if !ok {
		return errors.New("expected object")
	}
	required, _ := schema["required"].([]any)
	for _, field := range required {
		name, ok := field.(string)
		if !ok {
			return errors.New("invalid required field schema")
		}
		if object[name] == nil {
			return fmt.Errorf("%s is required", name)
		}
	}
	properties, _ := schema["properties"].(map[string]any)
	for key, child := range properties {
		member, exists := object[key]
		if !exists || member == nil {
			continue
		}
		childSchema, ok := child.(map[string]any)
		if !ok {
			return fmt.Errorf("%s: invalid property schema", key)
		}
		if err := validateValue(childSchema, nsid, member, depth+1); err != nil {
			return fmt.Errorf("%s: %w", key, err)
		}
	}
	return nil
}

func validateUnion(schema map[string]any, nsid string, value any, depth int) error {
	object, ok := value.(map[string]any)
	if !ok {
		return errors.New("expected tagged object")
	}
	tag, _ := object["$type"].(string)
	refs, _ := schema["refs"].([]any)
	for _, reference := range refs {
		ref, ok := reference.(string)
		if !ok {
			return errors.New("invalid union ref schema")
		}
		if strings.HasPrefix(ref, "#") {
			ref = nsid + ref
		}
		if tag == ref || strings.TrimSuffix(tag, "#main") == ref {
			return validateRef(ref, nsid, value, depth+1)
		}
	}
	return fmt.Errorf("unexpected union type %q", tag)
}

func validateString(schema map[string]any, value any) error {
	text, ok := value.(string)
	if !ok {
		return errors.New("expected string")
	}
	if !utf8.ValidString(text) {
		return errors.New("invalid UTF-8")
	}
	length := float64(len(text))
	graphemes := float64(uniseg.GraphemeClusterCount(text))
	for key, actual := range map[string]float64{"minLength": length, "maxLength": length, "minGraphemes": graphemes, "maxGraphemes": graphemes} {
		if bound, ok := schema[key].(float64); ok && ((strings.HasPrefix(key, "min") && actual < bound) || (strings.HasPrefix(key, "max") && actual > bound)) {
			return fmt.Errorf("does not satisfy %s %g", key, bound)
		}
	}
	if enum, ok := schema["enum"].([]any); ok {
		if !slices.Contains(enum, any(text)) {
			return fmt.Errorf("value %q is not in allowed enum", text)
		}
	}
	format, _ := schema["format"].(string)
	return validateStringFormat(format, text)
}

func validateStringFormat(format, text string) error {
	switch format {
	case "did":
		_, err := syntax.ParseDID(text)
		return err
	case "at-uri":
		_, err := syntax.ParseAnyATURI(text)
		return err
	case "cid":
		_, err := syntax.ParseCID(text)
		return err
	case "record-key":
		_, err := syntax.ParseRecordKey(text)
		return err
	case "datetime":
		_, err := syntax.ParseDatetime(text)
		return err
	case "uri":
		u, err := url.Parse(text)
		if err != nil {
			return err
		}
		if u.Scheme == "" {
			return errors.New("expected absolute URI")
		}
	}
	return nil
}

func validateArray(schema map[string]any, nsid string, value any, depth int) error {
	values, ok := value.([]any)
	if !ok {
		return errors.New("expected array")
	}
	if maxLen, ok := schema["maxLength"].(float64); ok && float64(len(values)) > maxLen {
		return errors.New("too many items")
	}
	if minLen, ok := schema["minLength"].(float64); ok && float64(len(values)) < minLen {
		return errors.New("too few items")
	}
	item, _ := schema["items"].(map[string]any)
	for _, member := range values {
		if err := validateValue(item, nsid, member, depth+1); err != nil {
			return err
		}
	}
	return nil
}

func validateBlob(schema map[string]any, value any) error {
	object, ok := value.(map[string]any)
	if !ok {
		return errors.New("expected blob")
	}
	ref, _ := object["ref"].(map[string]any)
	cid, _ := ref["$link"].(string)
	if _, err := syntax.ParseCID(cid); err != nil {
		return err
	}
	size, ok := object["size"].(float64)
	if !ok || size < 0 {
		return errors.New("invalid blob size")
	}
	if maxSize, ok := schema["maxSize"].(float64); ok && size > maxSize {
		return fmt.Errorf("blob exceeds %g bytes", maxSize)
	}
	mime, _ := object["mimeType"].(string)
	if accepted, ok := schema["accept"].([]any); ok {
		if !blobMimeAllowed(accepted, mime) {
			return fmt.Errorf("unsupported blob media type %q", mime)
		}
	}
	return nil
}

func blobMimeAllowed(accepted []any, mime string) bool {
	for _, pattern := range accepted {
		candidate, ok := pattern.(string)
		if !ok {
			continue
		}
		if candidate == mime || candidate == "*/*" || (strings.HasSuffix(candidate, "/*") && strings.HasPrefix(mime, strings.TrimSuffix(candidate, "*"))) {
			return true
		}
	}
	return false
}
