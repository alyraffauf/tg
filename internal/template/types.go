// Package template implements a typed expression language for formatting tg output.
package template

import (
	"slices"
	"strings"
)

// TypeKind identifies the static category of a template expression value.
type TypeKind int

const (
	TypeString TypeKind = iota
	TypeInteger
	TypeBoolean
	TypeTimestamp
	TypeCommitID
	TypeShortestIDPrefix
	TypeTemplate
	TypeList
	TypeObject
)

// Type describes the static type of a template expression.
type Type struct {
	Kind       TypeKind
	Elem       *Type
	ObjectName string
}

// StringType is the String scalar type.
func StringType() Type { return Type{Kind: TypeString} }

// IntegerType is the Integer scalar type.
func IntegerType() Type { return Type{Kind: TypeInteger} }

// BooleanType is the Boolean scalar type.
func BooleanType() Type { return Type{Kind: TypeBoolean} }

// TimestampType is the Timestamp scalar type.
func TimestampType() Type { return Type{Kind: TypeTimestamp} }

// CommitIDType is the CommitId scalar type.
func CommitIDType() Type { return Type{Kind: TypeCommitID} }

// ShortestIDPrefixType is the ShortestIdPrefix scalar type.
func ShortestIDPrefixType() Type { return Type{Kind: TypeShortestIDPrefix} }

// TemplateType is the styled Template output type.
func TemplateType() Type { return Type{Kind: TypeTemplate} }

// ListType constructs a List<elem> type.
func ListType(elem Type) Type {
	e := elem
	return Type{Kind: TypeList, Elem: &e}
}

// ObjectTypeRef constructs a named Object type reference.
func ObjectTypeRef(name string) Type {
	return Type{Kind: TypeObject, ObjectName: name}
}

// String returns the human-readable type name used in docs and diagnostics.
func (t Type) String() string {
	switch t.Kind {
	case TypeString:
		return "String"
	case TypeInteger:
		return "Integer"
	case TypeBoolean:
		return "Boolean"
	case TypeTimestamp:
		return "Timestamp"
	case TypeCommitID:
		return "CommitId"
	case TypeShortestIDPrefix:
		return "ShortestIdPrefix"
	case TypeTemplate:
		return "Template"
	case TypeList:
		if t.Elem == nil {
			return "List<String>"
		}
		return "List<" + t.Elem.String() + ">"
	case TypeObject:
		return t.ObjectName
	}
	return "Unknown"
}

// Equal reports whether two types are identical.
func (t Type) Equal(other Type) bool {
	if t.Kind != other.Kind || t.ObjectName != other.ObjectName {
		return false
	}
	if t.Kind == TypeList {
		if t.Elem == nil || other.Elem == nil {
			return t.Elem == other.Elem
		}
		return t.Elem.Equal(*other.Elem)
	}
	return true
}

// Field describes one accessible field on an ObjectType.
type Field struct {
	Name string
	Type Type
	Doc  string
}

// ObjectType describes a structured domain object available to templates.
type ObjectType struct {
	Name          string
	Doc           string
	Display       string
	LabelWithText bool
	Fields        []Field
	fieldIndex    map[string]int
}

// NewObjectType creates an ObjectType with the given name and documentation.
func NewObjectType(name, doc string) *ObjectType {
	return &ObjectType{
		Name:       name,
		Doc:        doc,
		fieldIndex: make(map[string]int),
	}
}

// NewDisplayType creates an object rendered by the named display template.
func NewDisplayType(name, doc, key string) *ObjectType {
	o := NewObjectType(name, doc)
	o.Display = key
	return o
}

// WithLabelWithText attaches the rendered text of the object as a second color label.
func (o *ObjectType) WithLabelWithText() *ObjectType {
	o.LabelWithText = true
	return o
}

// Field adds or replaces a documented field on the object type.
func (o *ObjectType) Field(name string, ty Type, doc string) *ObjectType {
	if idx, ok := o.fieldIndex[name]; ok {
		o.Fields[idx] = Field{Name: name, Type: ty, Doc: doc}
		return o
	}
	o.fieldIndex[name] = len(o.Fields)
	o.Fields = append(o.Fields, Field{Name: name, Type: ty, Doc: doc})
	return o
}

// LookupField finds a field by name.
func (o *ObjectType) LookupField(name string) (Field, bool) {
	if o == nil {
		return Field{}, false
	}
	idx, ok := o.fieldIndex[name]
	if !ok {
		return Field{}, false
	}
	return o.Fields[idx], true
}

// FieldNames returns the sorted names of all fields on the object type.
func (o *ObjectType) FieldNames() []string {
	if o == nil {
		return nil
	}
	names := make([]string, len(o.Fields))
	for i, f := range o.Fields {
		names[i] = f.Name
	}
	slices.Sort(names)
	return names
}

// Schema holds the registry of ObjectTypes available to a template engine.
type Schema struct {
	order []string
	types map[string]*ObjectType
}

// NewSchema creates an empty Schema.
func NewSchema() *Schema {
	return &Schema{types: make(map[string]*ObjectType)}
}

// With registers an ObjectType in the schema.
func (s *Schema) With(obj *ObjectType) *Schema {
	if _, exists := s.types[obj.Name]; !exists {
		s.order = append(s.order, obj.Name)
	}
	s.types[obj.Name] = obj
	return s
}

// Clone returns a shallow copy of the schema whose type map can be extended independently.
func (s *Schema) Clone() *Schema {
	cp := NewSchema()
	for _, name := range s.order {
		cp.With(s.types[name])
	}
	return cp
}

// Get returns the ObjectType with the given name, if present.
func (s *Schema) Get(name string) (*ObjectType, bool) {
	if s == nil {
		return nil, false
	}
	obj, ok := s.types[name]
	return obj, ok
}

// Types returns all registered object types in registration order.
func (s *Schema) Types() []*ObjectType {
	if s == nil {
		return nil
	}
	out := make([]*ObjectType, 0, len(s.order))
	for _, name := range s.order {
		out = append(out, s.types[name])
	}
	return out
}

// DisplayKey returns the display template key for a type, if any.
func (s *Schema) DisplayKey(ty Type) string {
	switch ty.Kind {
	case TypeTimestamp:
		return "timestamp"
	case TypeObject:
		if obj, ok := s.Get(ty.ObjectName); ok {
			return obj.Display
		}
	case TypeString, TypeInteger, TypeBoolean, TypeCommitID, TypeShortestIDPrefix, TypeTemplate, TypeList:
		return ""
	}
	return ""
}

// TypeLabel returns the automatic color label applied to rendered values of this type.
func (s *Schema) TypeLabel(ty Type) string {
	switch ty.Kind {
	case TypeTimestamp:
		return "timestamp"
	case TypeObject:
		if obj, ok := s.Get(ty.ObjectName); ok {
			if obj.Display != "" {
				return obj.Display
			}
			return snakeCase(obj.Name)
		}
	case TypeString, TypeInteger, TypeBoolean, TypeCommitID, TypeShortestIDPrefix, TypeTemplate, TypeList:
		return ""
	}
	return ""
}

func snakeCase(name string) string {
	var b strings.Builder
	for i, r := range name {
		if r >= 'A' && r <= 'Z' {
			if i > 0 {
				b.WriteByte('_')
			}
			b.WriteRune(r + ('a' - 'A'))
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}
