package template

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"
)

var primaryListFieldNames = []string{"items", "entries", "commits", "branches", "actors", "versions"}

// DynamicFromJSON turns any JSON-serializable Go value into a Schema + Value(s)
// so inline template expressions work on every command in tg, even those without
// a dedicated named slot.
//
// When data is a Go struct or slice of structs, the Schema is derived from its
// static Go type (including omitempty fields and empty slices) so expressions
// validate consistently regardless of whether optional fields or list elements
// happen to be populated in a given response.
func DynamicFromJSON(base *Schema, typeName string, data any) (schema *Schema, rootType string, values []Value, isList bool, err error) {
	raw, err := json.Marshal(data)
	if err != nil {
		return nil, "", nil, false, err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var parsed any
	if decErr := dec.Decode(&parsed); decErr != nil {
		return nil, "", nil, false, decErr
	}
	schema = base.Clone()
	if rt, isSlice, ok := registerStaticSchema(schema, typeName, reflect.TypeOf(data)); ok {
		return schema, rt, extractValuesForParsed(rt, isSlice, parsed), isSlice, nil
	}
	return dynamicFromRuntimeJSON(schema, typeName, parsed)
}

func extractValuesForParsed(rootType string, isList bool, parsed any) []Value {
	if isList {
		if arr, ok := parsed.([]any); ok {
			return toDynamicListValues(rootType, arr)
		}
		if objMap, ok := parsed.(map[string]any); ok {
			if items, ok := primaryListSlice(objMap); ok {
				return toDynamicListValues(rootType, items)
			}
		}
		return nil
	}
	if objMap, ok := parsed.(map[string]any); ok {
		return []Value{buildDynamicValue(rootType, objMap)}
	}
	return []Value{ObjectValue(NewObject(rootType, fmt.Sprint(parsed)).With("value", buildDynamicValue(rootType, parsed)))}
}

func registerStaticSchema(schema *Schema, fallbackName string, rt reflect.Type) (rootType string, isList, ok bool) {
	rt = derefType(rt)
	if rt == nil {
		return "", false, false
	}
	if rt.Kind() == reflect.Slice || rt.Kind() == reflect.Array {
		elem := derefType(rt.Elem())
		if elem != nil && elem.Kind() == reflect.Struct {
			name := typeNameOr(elem, fallbackName)
			buildStructSchema(schema, name, elem, make(map[reflect.Type]string))
			return name, true, true
		}
		return "", false, false
	}
	if rt.Kind() != reflect.Struct {
		return "", false, false
	}
	if elemType, found := primaryListStructElem(rt); found {
		name := typeNameOr(elemType, fallbackName+"Item")
		buildStructSchema(schema, name, elemType, make(map[reflect.Type]string))
		return name, true, true
	}
	name := typeNameOr(rt, fallbackName)
	buildStructSchema(schema, name, rt, make(map[reflect.Type]string))
	return name, false, true
}

func derefType(t reflect.Type) reflect.Type {
	for t != nil && t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	return t
}

func typeNameOr(t reflect.Type, fallback string) string {
	if t != nil && t.Name() != "" {
		return t.Name()
	}
	return fallback
}

func primaryListStructElem(structType reflect.Type) (reflect.Type, bool) {
	for _, want := range primaryListFieldNames {
		for field := range structType.Fields() {
			name, skip := jsonFieldName(field)
			if skip || name != want {
				continue
			}
			ft := derefType(field.Type)
			if ft != nil && (ft.Kind() == reflect.Slice || ft.Kind() == reflect.Array) {
				elem := derefType(ft.Elem())
				if elem != nil && elem.Kind() == reflect.Struct {
					return elem, true
				}
			}
		}
	}
	return nil, false
}

func jsonFieldName(field reflect.StructField) (string, bool) {
	if !field.IsExported() {
		return "", true
	}
	tag := field.Tag.Get("json")
	if tag == "-" {
		return "", true
	}
	name, _, _ := strings.Cut(tag, ",")
	if name == "" {
		name = field.Name
	}
	return name, false
}

var jsonRawMessageType = reflect.TypeFor[json.RawMessage]()

func buildStructSchema(schema *Schema, name string, st reflect.Type, visiting map[reflect.Type]string) {
	if _, seen := visiting[st]; seen {
		return
	}
	visiting[st] = name
	obj := NewObjectType(name, "command output")
	schema.With(obj)

	for field := range st.Fields() {
		if field.Anonymous {
			embedded := derefType(field.Type)
			if embedded != nil && embedded.Kind() == reflect.Struct {
				addStructFields(schema, obj, embedded, visiting)
				continue
			}
		}
		addSingleStructField(schema, obj, field, visiting)
	}
}

func addStructFields(schema *Schema, obj *ObjectType, st reflect.Type, visiting map[reflect.Type]string) {
	for field := range st.Fields() {
		addSingleStructField(schema, obj, field, visiting)
	}
}

func addSingleStructField(schema *Schema, obj *ObjectType, field reflect.StructField, visiting map[reflect.Type]string) {
	key, skip := jsonFieldName(field)
	if skip {
		return
	}
	ft := reflectToTemplateType(schema, obj.Name+"_"+key, field.Type, visiting)
	obj.Field(key, ft, "")
	if snake := camelToSnake(key); snake != key {
		if _, exists := obj.LookupField(snake); !exists {
			obj.Field(snake, ft, "")
		}
	}
}

func reflectToTemplateType(schema *Schema, hint string, rt reflect.Type, visiting map[reflect.Type]string) Type {
	if rt == jsonRawMessageType {
		return StringType()
	}
	rt = derefType(rt)
	if rt == nil {
		return StringType()
	}
	if rt == reflect.TypeFor[time.Time]() {
		return StringType()
	}
	//nolint:exhaustive // remaining reflect kinds serialize to strings or JSON fallback
	switch rt.Kind() {
	case reflect.String:
		return StringType()
	case reflect.Bool:
		return BooleanType()
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return IntegerType()
	case reflect.Slice, reflect.Array:
		if rt.Elem().Kind() == reflect.Uint8 {
			return StringType()
		}
		return ListType(reflectToTemplateType(schema, hint+"Item", rt.Elem(), visiting))
	case reflect.Struct:
		if existing, ok := visiting[rt]; ok {
			return ObjectTypeRef(existing)
		}
		subName := typeNameOr(rt, hint)
		buildStructSchema(schema, subName, rt, visiting)
		return ObjectTypeRef(subName)
	default:
		return StringType()
	}
}

func dynamicFromRuntimeJSON(schema *Schema, typeName string, parsed any) (*Schema, string, []Value, bool, error) {
	if arr, ok := parsed.([]any); ok {
		return buildDynamicList(schema, typeName, arr), typeName, toDynamicListValues(typeName, arr), true, nil
	}
	if objMap, ok := parsed.(map[string]any); ok {
		if items, ok := primaryListSlice(objMap); ok {
			elemName := typeName + "Item"
			return buildDynamicList(schema, elemName, items), elemName, toDynamicListValues(elemName, items), true, nil
		}
		objType := buildDynamicObjectType(schema, typeName, objMap)
		schema.With(objType)
		val := buildDynamicValue(typeName, objMap)
		return schema, typeName, []Value{val}, false, nil
	}
	valObj := NewObjectType(typeName, "command output").Field("value", inferDynamicType(schema, typeName, parsed), "rendered value")
	schema.With(valObj)
	val := ObjectValue(NewObject(typeName, fmt.Sprint(parsed)).With("value", buildDynamicValue(typeName, parsed)))
	return schema, typeName, []Value{val}, false, nil
}

func primaryListSlice(m map[string]any) ([]any, bool) {
	for _, key := range primaryListFieldNames {
		if raw, ok := m[key]; ok {
			if arr, ok := raw.([]any); ok {
				return arr, true
			}
		}
	}
	return nil, false
}

func buildDynamicList(schema *Schema, typeName string, arr []any) *Schema {
	merged := make(map[string]any)
	for _, elem := range arr {
		if m, ok := elem.(map[string]any); ok {
			for k, v := range m {
				if _, exists := merged[k]; !exists || merged[k] == nil {
					merged[k] = v
				}
			}
		}
	}
	if len(merged) > 0 {
		schema.With(buildDynamicObjectType(schema, typeName, merged))
		return schema
	}
	schema.With(NewObjectType(typeName, "list item").Field("value", StringType(), "item value"))
	return schema
}

func toDynamicListValues(typeName string, arr []any) []Value {
	values := make([]Value, len(arr))
	for i, elem := range arr {
		if m, ok := elem.(map[string]any); ok {
			values[i] = buildDynamicValue(typeName, m)
			continue
		}
		v := buildDynamicValue(typeName, elem)
		values[i] = ObjectValue(NewObject(typeName, v.Plain()).With("value", v))
	}
	return values
}

func buildDynamicObjectType(schema *Schema, name string, m map[string]any) *ObjectType {
	obj := NewObjectType(name, "command output")
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		fieldType := inferDynamicType(schema, name+"_"+k, m[k])
		obj.Field(k, fieldType, "")
		if snake := camelToSnake(k); snake != k {
			if _, exists := m[snake]; !exists {
				obj.Field(snake, fieldType, "")
			}
		}
	}
	return obj
}

func inferDynamicType(schema *Schema, hint string, v any) Type {
	switch x := v.(type) {
	case string:
		return StringType()
	case bool:
		return BooleanType()
	case json.Number:
		if _, err := x.Int64(); err == nil {
			return IntegerType()
		}
		return StringType()
	case []any:
		if len(x) == 0 {
			return ListType(StringType())
		}
		return ListType(inferDynamicType(schema, hint+"Item", x[0]))
	case map[string]any:
		sub := buildDynamicObjectType(schema, hint, x)
		schema.With(sub)
		return ObjectTypeRef(hint)
	default:
		return StringType()
	}
}

func buildDynamicValue(typeName string, v any) Value {
	switch x := v.(type) {
	case string:
		return StringValue(x)
	case bool:
		return BoolValue(x)
	case json.Number:
		if n, err := x.Int64(); err == nil {
			return IntValue(n)
		}
		return StringValue(x.String())
	case []any:
		items := make([]Value, len(x))
		for i, elem := range x {
			items[i] = buildDynamicValue(typeName+"Item", elem)
		}
		return ListValue(items)
	case map[string]any:
		text := dynamicObjectText(x)
		obj := NewObject(typeName, text)
		for k, fv := range x {
			val := buildDynamicValue(typeName+"_"+k, fv)
			obj.With(k, val)
			if snake := camelToSnake(k); snake != k {
				if _, exists := x[snake]; !exists {
					obj.With(snake, val)
				}
			}
		}
		return ObjectValue(obj)
	case nil:
		return StringValue("")
	default:
		return StringValue(fmt.Sprint(x))
	}
}

func dynamicObjectText(m map[string]any) string {
	for _, k := range []string{"name", "handle", "title", "id", "rkey", "uri", "did", "host", "path"} {
		if s, ok := m[k].(string); ok && s != "" {
			return s
		}
	}
	return ""
}

func camelToSnake(s string) string {
	var b strings.Builder
	for i, r := range s {
		if r >= 'A' && r <= 'Z' {
			if i > 0 && s[i-1] >= 'a' && s[i-1] <= 'z' {
				b.WriteByte('_')
			}
			b.WriteRune(r + ('a' - 'A'))
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// ParseTimestamp parses an RFC 3339 (or RFC 3339 Nano) timestamp string into time.Time.
func ParseTimestamp(raw string) time.Time {
	s := strings.TrimSpace(raw)
	if s == "" {
		return time.Time{}
	}
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t
	}
	if secs, err := strconv.ParseInt(s, 10, 64); err == nil {
		return time.Unix(secs, 0).UTC()
	}
	return time.Time{}
}
