package template

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/rivo/uniseg"
)

// RGB represents a 24-bit color value.
type RGB struct {
	R uint8
	G uint8
	B uint8
}

// CommitID represents a commit hash and its unique prefix length within a listing.
type CommitID struct {
	hex    string
	unique int
}

// NewCommitID constructs a CommitID with normalized lowercase hex and clamped unique prefix length.
func NewCommitID(hex string, unique int) CommitID {
	clean := strings.ToLower(strings.TrimSpace(hex))
	minLen := 0
	if clean != "" {
		minLen = 1
	}
	if unique < minLen {
		unique = minLen
	}
	if unique > len(clean) {
		unique = len(clean)
	}
	return CommitID{hex: clean, unique: unique}
}

// UniqueCommitIDs computes the shortest unique prefix for each commit hash in hexes.
func UniqueCommitIDs(hexes []string) []CommitID {
	norm := make([]string, len(hexes))
	for i, h := range hexes {
		norm[i] = strings.ToLower(strings.TrimSpace(h))
	}
	sorted := slices.Clone(norm)
	slices.Sort(sorted)
	sorted = slices.Compact(sorted)

	out := make([]CommitID, len(norm))
	for i, h := range norm {
		if h == "" {
			out[i] = CommitID{}
			continue
		}
		idx, _ := slices.BinarySearch(sorted, h)
		best := 0
		if idx > 0 {
			best = max(best, commonPrefixLen(sorted[idx-1], h))
		}
		if idx+1 < len(sorted) {
			best = max(best, commonPrefixLen(sorted[idx+1], h))
		}
		out[i] = NewCommitID(h, best+1)
	}
	return out
}

func commonPrefixLen(a, b string) int {
	limit := min(len(a), len(b))
	i := 0
	for i < limit && a[i] == b[i] {
		i++
	}
	return i
}

// Hex returns the full normalized hex hash.
func (c CommitID) Hex() string { return c.hex }

// Short returns up to length characters of the hex hash.
func (c CommitID) Short(length int) string {
	if length <= 0 || c.hex == "" {
		return ""
	}
	if length >= len(c.hex) {
		return c.hex
	}
	return c.hex[:length]
}

// Shortest returns the unique prefix and remaining characters up to minLen.
func (c CommitID) Shortest(minLen int) ShortestIDPrefix {
	if c.hex == "" {
		return ShortestIDPrefix{}
	}
	end := min(max(c.unique, minLen), len(c.hex))
	return ShortestIDPrefix{
		Prefix: c.hex[:c.unique],
		Rest:   c.hex[c.unique:end],
	}
}

// ShortestIDPrefix splits a commit hash into its unique prefix and trailing context.
type ShortestIDPrefix struct {
	Prefix string
	Rest   string
}

// Object is a runtime instance of a Schema ObjectType.
type Object struct {
	TypeName string
	Text     string
	Fields   map[string]Value
}

// NewObject creates a new runtime Object.
func NewObject(typeName, text string) *Object {
	return &Object{
		TypeName: typeName,
		Text:     text,
		Fields:   make(map[string]Value),
	}
}

// With sets a field and returns the receiver for chaining.
func (o *Object) With(name string, value Value) *Object {
	o.Fields[name] = value
	return o
}

// Get retrieves a field by name.
func (o *Object) Get(name string) (Value, bool) {
	if o == nil {
		return Value{}, false
	}
	v, ok := o.Fields[name]
	return v, ok
}

// Value is a tagged runtime value evaluated by a compiled template.
type Value struct {
	Kind      TypeKind
	Str       string
	Int       int64
	Bool      bool
	Time      time.Time
	Commit    CommitID
	Shortest  ShortestIDPrefix
	StyledVal Styled
	List      []Value
	Obj       *Object
}

// StringValue wraps a string.
func StringValue(s string) Value { return Value{Kind: TypeString, Str: s} }

// IntValue wraps an int64.
func IntValue(n int64) Value { return Value{Kind: TypeInteger, Int: n} }

// BoolValue wraps a bool.
func BoolValue(b bool) Value { return Value{Kind: TypeBoolean, Bool: b} }

// TimeValue wraps a time.Time.
func TimeValue(t time.Time) Value { return Value{Kind: TypeTimestamp, Time: t} }

// CommitValue wraps a CommitID.
func CommitValue(c CommitID) Value { return Value{Kind: TypeCommitID, Commit: c} }

// ShortestValue wraps a ShortestIDPrefix.
func ShortestValue(s ShortestIDPrefix) Value { return Value{Kind: TypeShortestIDPrefix, Shortest: s} }

// StyledValue wraps a Styled document.
func StyledValue(s Styled) Value { return Value{Kind: TypeTemplate, StyledVal: s} }

// ListValue wraps a slice of Values.
func ListValue(items []Value) Value { return Value{Kind: TypeList, List: items} }

// ObjectValue wraps an Object.
func ObjectValue(obj *Object) Value { return Value{Kind: TypeObject, Obj: obj} }

// AsString returns the string representation for string-like values.
func (v Value) AsString() string {
	switch v.Kind {
	case TypeString:
		return v.Str
	case TypeObject:
		if v.Obj != nil {
			return v.Obj.Text
		}
		return ""
	case TypeCommitID:
		return v.Commit.Hex()
	case TypeInteger, TypeBoolean, TypeTimestamp, TypeShortestIDPrefix, TypeTemplate, TypeList:
		return ""
	}
	return ""
}

// AsBool reports the truthiness of a Value.
func (v Value) AsBool() bool {
	switch v.Kind {
	case TypeBoolean:
		return v.Bool
	case TypeString:
		return v.Str != ""
	case TypeList:
		return len(v.List) > 0
	case TypeTemplate:
		return !v.StyledVal.IsEmpty()
	case TypeObject:
		return v.Obj != nil && v.Obj.Text != ""
	case TypeCommitID:
		return v.Commit.Hex() != ""
	case TypeShortestIDPrefix:
		return v.Shortest.Prefix != "" || v.Shortest.Rest != ""
	case TypeInteger:
		return true
	case TypeTimestamp:
		return !v.Time.IsZero()
	}
	return false
}

// Plain returns the unstyled text representation of v.
func (v Value) Plain() string {
	switch v.Kind {
	case TypeString:
		return v.Str
	case TypeInteger:
		return strconv.FormatInt(v.Int, 10)
	case TypeBoolean:
		return strconv.FormatBool(v.Bool)
	case TypeTimestamp:
		if v.Time.IsZero() {
			return ""
		}
		return v.Time.UTC().Format(time.RFC3339)
	case TypeCommitID:
		return v.Commit.Hex()
	case TypeShortestIDPrefix:
		return v.Shortest.Prefix + v.Shortest.Rest
	case TypeTemplate:
		return v.StyledVal.Plain()
	case TypeList:
		parts := make([]string, len(v.List))
		for i, item := range v.List {
			parts[i] = item.Plain()
		}
		return strings.Join(parts, " ")
	case TypeObject:
		if v.Obj == nil {
			return ""
		}
		return v.Obj.Text
	}
	return ""
}

// IntoStyled converts v into a Styled document.
func (v Value) IntoStyled() Styled {
	if v.Kind == TypeTemplate {
		return v.StyledVal
	}
	return TextStyled(v.Plain())
}

// ToJSON converts v into a JSON-encodable Go value.
func (v Value) ToJSON() any {
	switch v.Kind {
	case TypeString:
		return v.Str
	case TypeInteger:
		return v.Int
	case TypeBoolean:
		return v.Bool
	case TypeTimestamp:
		if v.Time.IsZero() {
			return ""
		}
		return v.Time.UTC().Format(time.RFC3339)
	case TypeCommitID:
		return v.Commit.Hex()
	case TypeShortestIDPrefix:
		return v.Shortest.Prefix + v.Shortest.Rest
	case TypeTemplate:
		return v.StyledVal.Plain()
	case TypeList:
		out := make([]any, len(v.List))
		for i, item := range v.List {
			out[i] = item.ToJSON()
		}
		return out
	case TypeObject:
		if v.Obj == nil {
			return ""
		}
		if len(v.Obj.Fields) == 0 {
			return v.Obj.Text
		}
		out := make(map[string]any, len(v.Obj.Fields))
		for key, fieldVal := range v.Obj.Fields {
			out[key] = fieldVal.ToJSON()
		}
		return out
	}
	return nil
}

// TypeOf returns the runtime Type of v.
func TypeOf(v Value) Type {
	switch v.Kind {
	case TypeString:
		return StringType()
	case TypeInteger:
		return IntegerType()
	case TypeBoolean:
		return BooleanType()
	case TypeTimestamp:
		return TimestampType()
	case TypeCommitID:
		return CommitIDType()
	case TypeShortestIDPrefix:
		return ShortestIDPrefixType()
	case TypeTemplate:
		return TemplateType()
	case TypeList:
		if len(v.List) > 0 {
			return ListType(TypeOf(v.List[0]))
		}
		return ListType(StringType())
	case TypeObject:
		if v.Obj != nil {
			return ObjectTypeRef(v.Obj.TypeName)
		}
		return ObjectTypeRef("")
	}
	return StringType()
}

func defaultValue(ty Type) Value {
	switch ty.Kind {
	case TypeString:
		return StringValue("")
	case TypeInteger:
		return IntValue(0)
	case TypeBoolean:
		return BoolValue(false)
	case TypeTimestamp:
		return TimeValue(time.Time{})
	case TypeCommitID:
		return CommitValue(CommitID{})
	case TypeShortestIDPrefix:
		return ShortestValue(ShortestIDPrefix{})
	case TypeTemplate:
		return StyledValue(Styled{})
	case TypeList:
		return ListValue(nil)
	case TypeObject:
		return ObjectValue(NewObject(ty.ObjectName, ""))
	}
	return StringValue("")
}

// Span is a contiguous styled text run.
type Span struct {
	Text   string
	Labels []string
	FG     *RGB
	BG     *RGB
	Link   string
}

func (s Span) clone() Span {
	cp := Span{
		Text:   s.Text,
		Labels: slices.Clone(s.Labels),
		Link:   s.Link,
	}
	if s.FG != nil {
		fg := *s.FG
		cp.FG = &fg
	}
	if s.BG != nil {
		bg := *s.BG
		cp.BG = &bg
	}
	return cp
}

// Piece is either a styled text Span or a table Row of cells.
type Piece struct {
	IsRow bool
	Span  Span
	Cells []Styled
}

// Styled is an ordered sequence of text spans and table rows.
type Styled struct {
	Pieces []Piece
}

// TextStyled constructs a Styled value containing a single unlabelled span.
func TextStyled(text string) Styled {
	if text == "" {
		return Styled{}
	}
	return Styled{Pieces: []Piece{{Span: Span{Text: text}}}}
}

// RowStyled constructs a Styled value containing a single aligned table row.
func RowStyled(cells []Styled) Styled {
	return Styled{Pieces: []Piece{{IsRow: true, Cells: cells}}}
}

// Append returns a Styled value with other appended to s.
func (s Styled) Append(other Styled) Styled {
	if len(other.Pieces) == 0 {
		return s
	}
	s.Pieces = append(s.Pieces, other.Pieces...)
	return s
}

// AppendString returns a Styled value with plain text appended to s.
func (s Styled) AppendString(text string) Styled {
	if text == "" {
		return s
	}
	s.Pieces = append(s.Pieces, Piece{Span: Span{Text: text}})
	return s
}

// IsEmpty reports whether s contains no visible text.
func (s Styled) IsEmpty() bool {
	for _, p := range s.Pieces {
		if p.IsRow {
			for _, cell := range p.Cells {
				if !cell.IsEmpty() {
					return false
				}
			}
			continue
		}
		if p.Span.Text != "" {
			return false
		}
	}
	return true
}

// EndsWithNewline reports whether s is empty or ends with a newline or row.
func (s Styled) EndsWithNewline() bool {
	if len(s.Pieces) == 0 {
		return true
	}
	last := s.Pieces[len(s.Pieces)-1]
	if last.IsRow {
		return true
	}
	return strings.HasSuffix(last.Span.Text, "\n")
}

// Plain returns the unstyled plain text of s.
func (s Styled) Plain() string {
	var b strings.Builder
	for _, p := range s.Pieces {
		if p.IsRow {
			for i, cell := range p.Cells {
				if i > 0 {
					b.WriteString("  ")
				}
				b.WriteString(cell.Plain())
			}
			b.WriteByte('\n')
			continue
		}
		b.WriteString(p.Span.Text)
	}
	return b.String()
}

// Flattened expands rows into flat text spans.
func (s Styled) Flattened() []Span {
	var out []Span
	for _, p := range s.Pieces {
		if p.IsRow {
			for i, cell := range p.Cells {
				if i > 0 {
					out = append(out, Span{Text: "  "})
				}
				out = append(out, cell.Flattened()...)
			}
			continue
		}
		if p.Span.Text != "" {
			out = append(out, p.Span.clone())
		}
	}
	return out
}

// Width returns the terminal cell display width of s (single-line cell width).
func (s Styled) Width() int {
	width := 0
	for _, span := range s.Flattened() {
		width += ansi.StringWidth(span.Text)
	}
	return width
}

// Labelled adds labels to every span inside s.
func (s Styled) Labelled(labels []string) Styled {
	if len(labels) == 0 || len(s.Pieces) == 0 {
		return s
	}
	return s.mapSpans(func(span Span) Span {
		span.Labels = append(slices.Clone(labels), span.Labels...)
		return span
	})
}

// WithFG sets an explicit RGB foreground color on spans without one.
func (s Styled) WithFG(rgb RGB) Styled {
	return s.mapSpans(func(span Span) Span {
		if span.FG == nil {
			c := rgb
			span.FG = &c
		}
		return span
	})
}

// WithBG sets an explicit RGB background color on spans without one.
func (s Styled) WithBG(rgb RGB) Styled {
	return s.mapSpans(func(span Span) Span {
		if span.BG == nil {
			c := rgb
			span.BG = &c
		}
		return span
	})
}

// WithLink sets an OSC 8 hyperlink URL on spans without one.
func (s Styled) WithLink(url string) Styled {
	if url == "" {
		return s
	}
	return s.mapSpans(func(span Span) Span {
		if span.Link == "" {
			span.Link = url
		}
		return span
	})
}

func (s Styled) mapSpans(fn func(Span) Span) Styled {
	out := Styled{Pieces: make([]Piece, len(s.Pieces))}
	for i, p := range s.Pieces {
		if p.IsRow {
			cells := make([]Styled, len(p.Cells))
			for j, cell := range p.Cells {
				cells[j] = cell.mapSpans(fn)
			}
			out.Pieces[i] = Piece{IsRow: true, Cells: cells}
			continue
		}
		out.Pieces[i] = Piece{Span: fn(p.Span.clone())}
	}
	return out
}

// TruncateEnd truncates s to at most maxWidth cells, appending ellipsis if truncated.
func (s Styled) TruncateEnd(maxWidth int, ellipsis Styled) Styled {
	if maxWidth <= 0 {
		return Styled{}
	}
	if s.Width() <= maxWidth {
		return s
	}
	ellW := ellipsis.Width()
	if ellW >= maxWidth {
		return takeCellsStart(ellipsis, maxWidth)
	}
	out := takeCellsStart(s, maxWidth-ellW)
	return out.Append(ellipsis)
}

// TruncateStart truncates the beginning of s to fit maxWidth cells, prepending ellipsis if truncated.
func (s Styled) TruncateStart(maxWidth int, ellipsis Styled) Styled {
	if maxWidth <= 0 {
		return Styled{}
	}
	if s.Width() <= maxWidth {
		return s
	}
	ellW := ellipsis.Width()
	if ellW >= maxWidth {
		return takeCellsEnd(ellipsis, maxWidth)
	}
	var out Styled
	out = out.Append(ellipsis)
	return out.Append(takeCellsEnd(s, maxWidth-ellW))
}

func takeCellsStart(s Styled, limit int) Styled {
	if limit <= 0 {
		return Styled{}
	}
	var out Styled
	used := 0
	for _, span := range s.Flattened() {
		if used >= limit {
			break
		}
		var b strings.Builder
		gr := uniseg.NewGraphemes(span.Text)
		for gr.Next() {
			cluster := gr.Str()
			w := ansi.StringWidth(cluster)
			if used+w > limit {
				used = limit
				break
			}
			b.WriteString(cluster)
			used += w
		}
		if b.Len() > 0 {
			cp := span.clone()
			cp.Text = b.String()
			out.Pieces = append(out.Pieces, Piece{Span: cp})
		}
	}
	return out
}

func takeCellsEnd(s Styled, limit int) Styled {
	if limit <= 0 {
		return Styled{}
	}
	type graphemeSpan struct {
		text string
		span Span
		w    int
	}
	var items []graphemeSpan
	for _, span := range s.Flattened() {
		gr := uniseg.NewGraphemes(span.Text)
		for gr.Next() {
			cluster := gr.Str()
			items = append(items, graphemeSpan{
				text: cluster,
				span: span,
				w:    ansi.StringWidth(cluster),
			})
		}
	}
	used := 0
	start := len(items)
	for i, item := range slices.Backward(items) {
		if used+item.w > limit {
			break
		}
		used += item.w
		start = i
	}
	var out Styled
	for _, item := range items[start:] {
		cp := item.span.clone()
		cp.Text = item.text
		out.Pieces = append(out.Pieces, Piece{Span: cp})
	}
	return out
}

// RepeatStyledToWidth repeats fill to produce exactly targetWidth terminal cells.
func RepeatStyledToWidth(fill Styled, targetWidth int) Styled {
	if targetWidth <= 0 {
		return Styled{}
	}
	fillW := fill.Width()
	if fillW <= 0 {
		return TextStyled(strings.Repeat(" ", targetWidth))
	}
	var out Styled
	remaining := targetWidth
	for remaining >= fillW {
		out = out.Append(fill)
		remaining -= fillW
	}
	if remaining > 0 {
		out = out.Append(takeCellsStart(fill, remaining))
	}
	return out
}

// Indent prefixes every non-empty line in content with prefix.
func Indent(prefix, content Styled) Styled {
	if prefix.IsEmpty() || content.IsEmpty() {
		return content
	}
	var out Styled
	lineStart := true
	for _, span := range content.Flattened() {
		parts := strings.Split(span.Text, "\n")
		for i, part := range parts {
			if i > 0 {
				out = out.AppendString("\n")
				lineStart = true
			}
			if part == "" {
				continue
			}
			if lineStart {
				out = out.Append(prefix)
				lineStart = false
			}
			cp := span.clone()
			cp.Text = part
			out.Pieces = append(out.Pieces, Piece{Span: cp})
		}
	}
	return out
}
