package tgmcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/jsonschema-go/jsonschema"

	"github.com/alyraffauf/tg/cmd/internal/app"
	"github.com/alyraffauf/tg/cmd/internal/backend"
	"github.com/alyraffauf/tg/cmd/internal/termui"
)

// Each invocation owns its service and config, including the local checkout.
type call struct {
	name    string
	values  map[string]any
	timeout time.Duration
	repo    backend.Target
	source  *backend.Target
	service *app.Service
	config  termui.ResolvedConfig
}

// Keep invisible characters visible in invalid refs and paths, with the
// same quoting as the Python server's diagnostics.
func quoteValue(value string) string {
	quote := '\''
	if strings.ContainsRune(value, quote) && !strings.ContainsRune(value, '"') {
		quote = '"'
	}
	var b strings.Builder
	b.WriteRune(quote)
	for _, r := range value {
		switch {
		case r == quote || r == '\\':
			b.WriteByte('\\')
			b.WriteRune(r)
		case strconv.IsPrint(r):
			b.WriteRune(r)
		case r <= 0xff && r != '\n' && r != '\r' && r != '\t':
			fmt.Fprintf(&b, "\\x%02x", r)
		default:
			escaped := strconv.QuoteRune(r)
			b.WriteString(escaped[1 : len(escaped)-1])
		}
	}
	b.WriteRune(quote)
	return b.String()
}

func (t tool) arguments(raw json.RawMessage, timeout time.Duration) (*call, error) {
	if len(raw) == 0 {
		raw = json.RawMessage("{}")
	}
	values, err := inputValues(raw, t.input)
	if err != nil {
		return nil, err
	}
	c := &call{name: t.spec.Name, values: values, timeout: timeout}
	if t.check != nil {
		if err = t.check(c); err != nil {
			return nil, err
		}
	}
	for name, value := range values {
		// String contents and merge messages have always accepted stdin rather
		// than a command argument. Merge messages have their own validation.
		if name != "contents" && name != "message" && containsNUL(value) {
			return nil, toolErrorf("Error calling tool '%s': embedded null byte", t.spec.Name)
		}
	}
	if err = c.parseTargets(); err != nil {
		return nil, err
	}
	return c, nil
}

func (c *call) parseTargets() error {
	if c.has("repo") {
		target, err := backend.ParseTarget(c.str("repo"))
		if err != nil {
			return err
		}
		c.repo = target
	}
	if c.has("source_repo") {
		source, err := backend.ParseTarget(c.str("source_repo"))
		if err != nil {
			return err
		}
		c.source = &source
	}
	return nil
}

func containsNUL(v any) bool {
	switch val := v.(type) {
	case string:
		return strings.ContainsRune(val, 0)
	case []any:
		return slices.ContainsFunc(val, containsNUL)
	case map[string]any:
		for _, item := range val {
			if containsNUL(item) {
				return true
			}
		}
	}
	return false
}

func inputValues(raw json.RawMessage, validator *jsonschema.Resolved) (map[string]any, error) {
	obj, err := decodeJSON(raw)
	if err != nil {
		return nil, err
	}
	values, ok := obj.(map[string]any)
	if !ok {
		return nil, errors.New("expected an object of tool arguments")
	}
	for name, s := range validator.Schema().Properties {
		value, exists := values[name]
		if !exists && s.Default != nil {
			value, err = decodeJSON(s.Default)
			if err != nil {
				return nil, err
			}
		} else if !exists {
			continue
		}
		if value == nil {
			continue
		}
		if len(s.AnyOf) > 0 {
			s = s.AnyOf[0]
		}
		values[name], err = convertArgument(name, s.Type, value)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
	}
	if err := validator.Validate(values); err != nil {
		return nil, err
	}
	return values, nil
}

// Preserve FastMCP's scalar conversions except for the strict patch index.
// Parse integers before schema validation so 64-bit limits are exact.
func convertArgument(name, kind string, value any) (any, error) {
	number, numeric := value.(json.Number)
	if name == "after" {
		if !numeric {
			return nil, errors.New("expected an integer")
		}
		return number.Int64()
	}
	switch kind {
	case "boolean":
		switch strings.ToLower(fmt.Sprint(value)) {
		case "true", "1", "yes", "on", "t", "y":
			return true, nil
		case "false", "0", "no", "off", "f", "n":
			return false, nil
		}
	case "integer", "number":
		return numericArgument(kind, value)
	case "array":
		if err := validateItems(value); err != nil {
			return nil, err
		}
	}
	if numeric {
		return nil, errors.New("unexpected numeric argument")
	}
	return value, nil
}

// The only compound inputs are lists of strings and workflow key/value
// pairs. json.Number has string kind and must not pass as a string.
func validateItems(value any) error {
	items, _ := value.([]any)
	for _, item := range items {
		if _, ok := item.(json.Number); ok {
			return errors.New("unexpected numeric item")
		}
		fields, _ := item.(map[string]any)
		for _, v := range fields {
			if _, ok := v.(json.Number); ok {
				return errors.New("unexpected numeric field")
			}
		}
	}
	return nil
}

// FastMCP accepts digit separators and a zero fractional part in integer
// strings. Parse these directly so float64 rounding cannot change the value.
var integerString = regexp.MustCompile(`^[+-]?[0-9](?:_?[0-9])*(?:\.0+)?$`)

func numericArgument(kind string, value any) (any, error) {
	raw := strings.TrimSpace(fmt.Sprint(value))
	if b, ok := value.(bool); ok {
		raw = "0"
		if b {
			raw = "1"
		}
	}
	if kind == "integer" {
		if _, quoted := value.(string); quoted {
			if !integerString.MatchString(raw) {
				return nil, errors.New("expected a 64-bit integer")
			}
			whole, _, _ := strings.Cut(raw, ".")
			return strconv.ParseInt(strings.ReplaceAll(whole, "_", ""), 10, 64)
		}
		if i, err := strconv.ParseInt(raw, 10, 64); err == nil {
			return i, nil
		}
	}
	f, err := strconv.ParseFloat(raw, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return nil, errors.New("expected a finite number")
	}
	if kind == "number" {
		return f, nil
	}
	if math.Trunc(f) != f || f >= math.MaxInt64 || f < math.MinInt64 {
		return nil, errors.New("expected a 64-bit integer")
	}
	return int64(f), nil
}

func (c *call) has(key string) bool { return c.values[key] != nil }

func (c *call) str(key string) string {
	v, _ := c.values[key].(string)
	return v
}

func (c *call) enabled(key string) bool {
	v, _ := c.values[key].(bool)
	return v
}

func (c *call) list(key string) []string {
	items, _ := c.values[key].([]any)
	result := make([]string, 0, len(items))
	for _, v := range items {
		result = append(result, fmt.Sprint(v))
	}
	return result
}

func (c *call) seconds() float64 {
	value, _ := c.values["timeout_seconds"].(float64)
	return value
}

func (c *call) optional(key string) *string {
	if !c.has(key) {
		return nil
	}
	return new(c.str(key))
}

func (c *call) integer(key string) int64 {
	n, _ := c.values[key].(int64)
	return n
}

func (c *call) number(key string) int { return int(c.integer(key)) }

func (c *call) ticket(ctx context.Context, kind backend.TicketKind) (backend.Target, string, error) {
	return c.service.ResolveTicketRef(ctx, c.str("repo"), c.str("rkey"), kind)
}
