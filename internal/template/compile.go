package template

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// Source holds template expression text and its human-readable provenance.
type Source struct {
	Text   string
	Origin string
}

// Usage tracks which (TypeName, FieldName) pairs a compiled template accesses.
type Usage map[string]map[string]bool

func (u Usage) mark(typeName, fieldName string) {
	if typeName == "" || fieldName == "" {
		return
	}
	if u[typeName] == nil {
		u[typeName] = make(map[string]bool)
	}
	u[typeName][fieldName] = true
}

func (u Usage) merge(other Usage) {
	for ty, fields := range other {
		for f := range fields {
			u.mark(ty, f)
		}
	}
}

// Has reports whether (typeName, fieldName) is referenced by the template.
func (u Usage) Has(typeName, fieldName string) bool {
	return u[typeName][fieldName]
}

type evalEnv struct {
	this   Value
	locals []Value
	now    func() time.Time
}

type (
	evalFn     func(*evalEnv) Value
	styledFn   func(*evalEnv) Styled
	boolFn     func(*evalEnv) bool
	textFn     func(*evalEnv) string
	styleValFn func(Value) Styled
)

type compiled struct {
	ty         Type
	eval       evalFn
	hasConst   bool
	constVal   Value
	fieldLabel string
	isPattern  bool
	patPrefix  string
	patText    string
}

func newCompiled(ty Type, fn evalFn) compiled {
	return compiled{ty: ty, eval: fn}
}

func constCompiled(val Value) compiled {
	return compiled{
		ty:       TypeOf(val),
		eval:     func(*evalEnv) Value { return val },
		hasConst: true,
		constVal: val,
	}
}

type compiledDisplay struct {
	eval styledFn
	used Usage
}

// Engine compiles template expressions against a Schema, aliases, display templates, and constants.
type Engine struct {
	schema    *Schema
	aliases   *AliasMap
	displays  map[string]Source
	constants map[string]Value
	now       func() time.Time
	cache     map[string]*compiledDisplay
	building  map[string]bool
}

// NewEngine creates an Engine with the given Schema and built-in default aliases.
func NewEngine(schema *Schema) *Engine {
	e := &Engine{
		schema:    schema,
		aliases:   NewAliasMap(),
		displays:  make(map[string]Source),
		constants: make(map[string]Value),
		now:       time.Now,
		cache:     make(map[string]*compiledDisplay),
		building:  make(map[string]bool),
	}
	return e
}

// SetNow overrides the clock used by Timestamp.ago() (primarily for tests).
func (e *Engine) SetNow(fn func() time.Time) {
	if fn != nil {
		e.now = fn
	}
}

// AddAlias registers a symbol or function alias.
func (e *Engine) AddAlias(declaration, definition string) error {
	e.cache = make(map[string]*compiledDisplay)
	return e.aliases.Insert(declaration, definition)
}

// SetDisplay registers a display template (such as "id", "state", "timestamp").
func (e *Engine) SetDisplay(key string, src Source) {
	e.displays[key] = src
	e.cache = make(map[string]*compiledDisplay)
}

// SetConstant binds a compile-time keyword constant (such as "show_comments").
func (e *Engine) SetConstant(name string, val Value) {
	e.constants[name] = val
	e.cache = make(map[string]*compiledDisplay)
}

// Template is a compiled, reusable template expression.
type Template struct {
	eval styledFn
	used Usage
	now  func() time.Time
}

// Render evaluates the compiled template against this and returns a Styled document.
func (t *Template) Render(this Value) Styled {
	env := &evalEnv{this: this, now: t.now}
	return t.eval(env)
}

// Uses reports whether the compiled template references field on typeName.
func (t *Template) Uses(typeName, field string) bool {
	return t.used.Has(typeName, field)
}

// ValidateSyntax parses and alias-expands source without type-checking against a specific object.
func (e *Engine) ValidateSyntax(src Source) error {
	node, err := parseExpression(src.Text)
	if err != nil {
		return wrapOrigin(err, src.Origin)
	}
	if _, err := expandAliases(node, e.aliases); err != nil {
		return wrapOrigin(err, src.Origin)
	}
	return nil
}

// Compile parses, expands aliases, type-checks, and compiles source for the given `self` object type.
func (e *Engine) Compile(src Source, thisType string) (*Template, error) {
	var ty *Type
	if thisType != "" {
		ref := ObjectTypeRef(thisType)
		ty = &ref
	}
	return e.compileTyped(src, ty)
}

func (e *Engine) compileTyped(src Source, thisType *Type) (*Template, error) {
	node, err := parseExpression(src.Text)
	if err != nil {
		return nil, wrapOrigin(err, src.Origin)
	}
	expanded, err := expandAliases(node, e.aliases)
	if err != nil {
		return nil, wrapOrigin(err, src.Origin)
	}
	ctx := &compileCtx{
		engine:   e,
		origin:   src.Origin,
		thisType: thisType,
		live:     true,
		used:     make(Usage),
	}
	comp, err := ctx.compileExpr(expanded)
	if err != nil {
		return nil, wrapOrigin(err, src.Origin)
	}
	fn, err := ctx.toStyled(comp)
	if err != nil {
		return nil, wrapOrigin(err, src.Origin)
	}
	return &Template{eval: fn, used: ctx.used, now: e.now}, nil
}

func (e *Engine) displayFor(key string, ty Type) (*compiledDisplay, error) {
	if key == "" || e.building[key] {
		return nil, nil //nolint:nilnil // nil signals no active display template
	}
	cacheKey := key + ":" + ty.String()
	if cached, ok := e.cache[cacheKey]; ok {
		return cached, nil
	}
	src, ok := e.displays[key]
	if !ok {
		return nil, nil //nolint:nilnil // display template not registered
	}
	e.building[key] = true
	defer delete(e.building, key)
	t := ty
	tpl, err := e.compileTyped(src, &t)
	if err != nil {
		return nil, err
	}
	disp := &compiledDisplay{eval: tpl.eval, used: tpl.used}
	e.cache[cacheKey] = disp
	return disp, nil
}

func wrapOrigin(err error, origin string) error {
	if err == nil {
		return nil
	}
	if pe, ok := errors.AsType[*ParseError](err); ok {
		if pe.Origin == "" {
			cp := *pe
			cp.Origin = origin
			return &cp
		}
		return pe
	}
	return &ParseError{Origin: origin, Message: err.Error()}
}

type localBinding struct {
	name string
	ty   Type
}

type compileCtx struct {
	engine   *Engine
	origin   string
	thisType *Type
	locals   []localBinding
	live     bool
	used     Usage
}

func (c *compileCtx) errf(pos int, format string, args ...any) error {
	return &ParseError{
		Origin:  c.origin,
		Pos:     pos,
		Message: fmt.Sprintf(format, args...),
	}
}

func (c *compileCtx) errWithHint(pos int, msg, hint string) error {
	return &ParseError{
		Origin:  c.origin,
		Pos:     pos,
		Message: msg,
		Hint:    hint,
	}
}

func (c *compileCtx) expectType(pos int, want string, actual Type) error {
	return c.errf(pos, "expected %s, got %s", want, actual.String())
}

func (c *compileCtx) compileExpr(node *expr) (compiled, error) {
	switch node.kind {
	case exprEmpty:
		return constCompiled(StyledValue(Styled{})), nil
	case exprString:
		return constCompiled(StringValue(node.strVal)), nil
	case exprInt:
		return constCompiled(IntValue(node.intVal)), nil
	case exprBool:
		return constCompiled(BoolValue(node.boolVal)), nil
	case exprPattern:
		return compiled{
			ty:        StringType(),
			eval:      func(*evalEnv) Value { return StringValue(node.strVal) },
			hasConst:  true,
			constVal:  StringValue(node.strVal),
			isPattern: true,
			patPrefix: node.patPrefix,
			patText:   node.strVal,
		}, nil
	case exprIdent:
		return c.compileIdent(node)
	case exprUnary:
		return c.compileUnary(node)
	case exprBinary:
		return c.compileBinary(node)
	case exprCall:
		return c.compileCall(node)
	case exprMethod:
		return c.compileMethod(node)
	case exprLambda:
		return compiled{}, c.errf(node.pos, "lambda expressions can only be passed to list methods")
	}
	return compiled{}, c.errf(node.pos, "unsupported expression")
}

func (c *compileCtx) compileIdent(node *expr) (compiled, error) {
	for i, loc := range slices.Backward(c.locals) {
		if loc.name == node.name {
			idx := i
			return newCompiled(loc.ty, func(env *evalEnv) Value {
				return env.locals[idx]
			}), nil
		}
	}
	if node.name == "self" {
		if c.thisType == nil {
			return compiled{}, c.errf(node.pos, "`self` is not available in this template")
		}
		return newCompiled(*c.thisType, func(env *evalEnv) Value {
			return env.this
		}), nil
	}
	if val, ok := c.engine.constants[node.name]; ok {
		return constCompiled(val), nil
	}
	if c.thisType != nil && c.thisType.Kind == TypeObject {
		if obj, ok := c.engine.schema.Get(c.thisType.ObjectName); ok {
			if field, ok := obj.LookupField(node.name); ok {
				return c.compileFieldAccess(
					newCompiled(*c.thisType, func(env *evalEnv) Value { return env.this }),
					obj.Name,
					field,
				), nil
			}
		}
	}
	candidates := c.keywordNames()
	hint := ""
	if len(candidates) > 0 {
		hint = "valid keywords are: " + formatBacktickList(candidates)
	}
	return compiled{}, c.errWithHint(node.pos, fmt.Sprintf("unknown keyword %q", node.name), hint)
}

func (c *compileCtx) keywordNames() []string {
	seen := make(map[string]bool)
	var names []string
	add := func(name string) {
		if !seen[name] {
			seen[name] = true
			names = append(names, name)
		}
	}
	if c.thisType != nil {
		add("self")
		if c.thisType.Kind == TypeObject {
			if obj, ok := c.engine.schema.Get(c.thisType.ObjectName); ok {
				for _, f := range obj.Fields {
					add(f.Name)
				}
			}
		}
	}
	for k := range c.engine.constants {
		add(k)
	}
	for _, k := range c.engine.aliases.SymbolNames() {
		add(k)
	}
	for _, loc := range c.locals {
		add(loc.name)
	}
	slices.Sort(names)
	return names
}

func (c *compileCtx) compileFieldAccess(receiver compiled, typeName string, field Field) compiled {
	if c.live {
		c.used.mark(typeName, field.Name)
	}
	fallback := defaultValue(field.Type)
	comp := newCompiled(field.Type, func(env *evalEnv) Value {
		objVal := receiver.eval(env)
		if objVal.Kind == TypeObject && objVal.Obj != nil {
			if v, ok := objVal.Obj.Get(field.Name); ok {
				return v
			}
		}
		return fallback
	})
	comp.fieldLabel = field.Name
	return comp
}

func (c *compileCtx) compileUnary(node *expr) (compiled, error) {
	inner, err := c.compileExpr(node.left)
	if err != nil {
		return compiled{}, err
	}
	if node.op == tokBang {
		bFn := c.toBool(inner)
		if inner.hasConst {
			return constCompiled(BoolValue(!inner.constVal.AsBool())), nil
		}
		return newCompiled(BooleanType(), func(env *evalEnv) Value {
			return BoolValue(!bFn(env))
		}), nil
	}
	if node.op == tokMinus {
		if inner.ty.Kind != TypeInteger {
			return compiled{}, c.expectType(node.left.pos, "Integer", inner.ty)
		}
		if inner.hasConst {
			return constCompiled(IntValue(-inner.constVal.Int)), nil
		}
		return newCompiled(IntegerType(), func(env *evalEnv) Value {
			return IntValue(-inner.eval(env).Int)
		}), nil
	}
	return compiled{}, c.errf(node.pos, "unsupported unary operator")
}

func (c *compileCtx) compileBinary(node *expr) (compiled, error) {
	if node.op == tokPlusPlus {
		return c.compileConcatOp(node)
	}
	if node.op == tokOrOr || node.op == tokAndAnd {
		return c.compileLogicOp(node)
	}
	if isComparisonOp(node.op) {
		return c.compileCompareOp(node)
	}
	if isArithOp(node.op) {
		return c.compileArithOp(node)
	}
	return compiled{}, c.errf(node.pos, "unsupported binary operator")
}

func isArithOp(op tokenKind) bool {
	return op == tokPlus || op == tokMinus || op == tokStar || op == tokSlash || op == tokPercent
}

func (c *compileCtx) compileConcatOp(node *expr) (compiled, error) {
	left, err := c.compileExpr(node.left)
	if err != nil {
		return compiled{}, err
	}
	right, err := c.compileExpr(node.right)
	if err != nil {
		return compiled{}, err
	}
	lFn, err := c.toStyled(left)
	if err != nil {
		return compiled{}, err
	}
	rFn, err := c.toStyled(right)
	if err != nil {
		return compiled{}, err
	}
	return newCompiled(TemplateType(), func(env *evalEnv) Value {
		return StyledValue(lFn(env).Append(rFn(env)))
	}), nil
}

func (c *compileCtx) compileLogicOp(node *expr) (compiled, error) {
	left, err := c.compileExpr(node.left)
	if err != nil {
		return compiled{}, err
	}
	lBool := c.toBool(left)
	if left.hasConst {
		lv := left.constVal.AsBool()
		if (node.op == tokAndAnd && !lv) || (node.op == tokOrOr && lv) {
			if _, deadErr := c.compileDead(node.right); deadErr != nil {
				return compiled{}, deadErr
			}
			return constCompiled(BoolValue(lv)), nil
		}
	}
	right, err := c.compileExpr(node.right)
	if err != nil {
		return compiled{}, err
	}
	rBool := c.toBool(right)
	if node.op == tokAndAnd {
		return newCompiled(BooleanType(), func(env *evalEnv) Value {
			return BoolValue(lBool(env) && rBool(env))
		}), nil
	}
	return newCompiled(BooleanType(), func(env *evalEnv) Value {
		return BoolValue(lBool(env) || rBool(env))
	}), nil
}

func (c *compileCtx) compileDead(node *expr) (compiled, error) {
	prev := c.live
	c.live = false
	defer func() { c.live = prev }()
	return c.compileExpr(node)
}

func (c *compileCtx) compileCompareOp(node *expr) (compiled, error) {
	left, err := c.compileExpr(node.left)
	if err != nil {
		return compiled{}, err
	}
	right, err := c.compileExpr(node.right)
	if err != nil {
		return compiled{}, err
	}
	if left.ty.Kind == TypeInteger && right.ty.Kind == TypeInteger {
		return newCompiled(BooleanType(), func(env *evalEnv) Value {
			return BoolValue(compareInt(node.op, left.eval(env).Int, right.eval(env).Int))
		}), nil
	}
	if left.ty.Kind == TypeBoolean && right.ty.Kind == TypeBoolean && (node.op == tokEqEq || node.op == tokNotEq) {
		return newCompiled(BooleanType(), func(env *evalEnv) Value {
			eq := left.eval(env).Bool == right.eval(env).Bool
			if node.op == tokNotEq {
				eq = !eq
			}
			return BoolValue(eq)
		}), nil
	}
	if isStringComparable(left.ty.Kind) && isStringComparable(right.ty.Kind) {
		return newCompiled(BooleanType(), func(env *evalEnv) Value {
			return BoolValue(compareString(node.op, left.eval(env).AsString(), right.eval(env).AsString()))
		}), nil
	}
	return compiled{}, c.errf(node.pos, "cannot compare %s and %s", left.ty.String(), right.ty.String())
}

func isStringComparable(k TypeKind) bool {
	return k == TypeString || k == TypeObject || k == TypeCommitID
}

func compareInt(op tokenKind, a, b int64) bool {
	if op == tokEqEq {
		return a == b
	}
	if op == tokNotEq {
		return a != b
	}
	if op == tokLt {
		return a < b
	}
	if op == tokLtEq {
		return a <= b
	}
	if op == tokGt {
		return a > b
	}
	return op == tokGtEq && a >= b
}

func compareString(op tokenKind, a, b string) bool {
	if op == tokEqEq {
		return a == b
	}
	if op == tokNotEq {
		return a != b
	}
	if op == tokLt {
		return a < b
	}
	if op == tokLtEq {
		return a <= b
	}
	if op == tokGt {
		return a > b
	}
	return op == tokGtEq && a >= b
}

func (c *compileCtx) compileArithOp(node *expr) (compiled, error) {
	left, err := c.compileExpr(node.left)
	if err != nil {
		return compiled{}, err
	}
	if left.ty.Kind != TypeInteger {
		return compiled{}, c.expectType(node.left.pos, "Integer", left.ty)
	}
	right, err := c.compileExpr(node.right)
	if err != nil {
		return compiled{}, err
	}
	if right.ty.Kind != TypeInteger {
		return compiled{}, c.expectType(node.right.pos, "Integer", right.ty)
	}
	return newCompiled(IntegerType(), func(env *evalEnv) Value {
		a := left.eval(env).Int
		b := right.eval(env).Int
		return IntValue(evalArith(node.op, a, b))
	}), nil
}

func evalArith(op tokenKind, a, b int64) int64 {
	if op == tokPlus {
		return a + b
	}
	if op == tokMinus {
		return a - b
	}
	if op == tokStar {
		return a * b
	}
	if b == 0 {
		return 0
	}
	if op == tokSlash {
		return a / b
	}
	if op == tokPercent {
		return a % b
	}
	return 0
}

func (c *compileCtx) toBool(comp compiled) boolFn {
	return func(env *evalEnv) bool {
		return comp.eval(env).AsBool()
	}
}

func (c *compileCtx) toText(node *expr) (textFn, error) {
	comp, err := c.compileExpr(node)
	if err != nil {
		return nil, err
	}
	if comp.ty.Kind == TypeString {
		return func(env *evalEnv) string { return comp.eval(env).Str }, nil
	}
	sFn, err := c.toStyled(comp)
	if err != nil {
		return nil, err
	}
	return func(env *evalEnv) string { return sFn(env).Plain() }, nil
}

func (c *compileCtx) toStyled(comp compiled) (styledFn, error) {
	if comp.ty.Kind == TypeTemplate {
		return func(env *evalEnv) Styled {
			out := comp.eval(env).IntoStyled()
			if comp.fieldLabel != "" {
				return out.Labelled([]string{comp.fieldLabel})
			}
			return out
		}, nil
	}
	sfn, err := c.styleFnForType(comp.ty)
	if err != nil {
		return nil, err
	}
	fieldLabel := comp.fieldLabel
	return func(env *evalEnv) Styled {
		out := sfn(comp.eval(env))
		if fieldLabel != "" {
			return out.Labelled([]string{fieldLabel})
		}
		return out
	}, nil
}

func (c *compileCtx) styleFnForType(ty Type) (styleValFn, error) {
	if ty.Kind == TypeList {
		return c.styleListType(ty)
	}
	if ty.Kind == TypeShortestIDPrefix {
		return styleShortestType(), nil
	}
	return c.styleScalarOrObjectType(ty)
}

func (c *compileCtx) styleListType(ty Type) (styleValFn, error) {
	elemType := StringType()
	if ty.Elem != nil {
		elemType = *ty.Elem
	}
	elemFn, err := c.styleFnForType(elemType)
	if err != nil {
		return nil, err
	}
	return func(val Value) Styled {
		var out Styled
		for i, item := range val.List {
			if i > 0 {
				out = out.AppendString(" ")
			}
			out = out.Append(elemFn(item))
		}
		return out
	}, nil
}

func styleShortestType() styleValFn {
	return func(val Value) Styled {
		var out Styled
		if val.Shortest.Prefix != "" {
			out = out.Append(TextStyled(val.Shortest.Prefix).Labelled([]string{"prefix"}))
		}
		if val.Shortest.Rest != "" {
			out = out.Append(TextStyled(val.Shortest.Rest).Labelled([]string{"rest"}))
		}
		return out
	}
}

func (c *compileCtx) styleScalarOrObjectType(ty Type) (styleValFn, error) {
	dispKey := c.engine.schema.DisplayKey(ty)
	typeLabel := c.engine.schema.TypeLabel(ty)
	labelWithText := false
	if ty.Kind == TypeObject {
		if obj, ok := c.engine.schema.Get(ty.ObjectName); ok {
			labelWithText = obj.LabelWithText
		}
	}
	disp, err := c.engine.displayFor(dispKey, ty)
	if err != nil {
		return nil, err
	}
	if disp != nil && c.live {
		c.used.merge(disp.used)
	}
	return func(val Value) Styled {
		var out Styled
		if disp != nil {
			env := &evalEnv{this: val, now: c.engine.now}
			out = disp.eval(env)
		} else {
			out = val.IntoStyled()
		}
		var labels []string
		if typeLabel != "" {
			labels = append(labels, typeLabel)
		}
		if labelWithText {
			if txt := strings.TrimSpace(val.Plain()); txt != "" {
				labels = append(labels, txt)
			}
		}
		if len(labels) > 0 {
			return out.Labelled(labels)
		}
		return out
	}, nil
}

func formatBacktickList(items []string) string {
	quoted := make([]string, len(items))
	for i, item := range items {
		quoted[i] = "`" + item + "`"
	}
	return strings.Join(quoted, ", ")
}

func suggestNames(target string, candidates []string) []string {
	var best []string
	bestDist := 3
	lowerTarget := strings.ToLower(target)
	for _, cand := range candidates {
		d := levenshtein(lowerTarget, strings.ToLower(cand))
		if d < bestDist {
			bestDist = d
			best = []string{cand}
		} else if d == bestDist {
			best = append(best, cand)
		}
	}
	slices.Sort(best)
	return best
}

func levenshtein(a, b string) int {
	ra, rb := []rune(a), []rune(b)
	if len(ra) == 0 {
		return len(rb)
	}
	if len(rb) == 0 {
		return len(ra)
	}
	prev := make([]int, len(rb)+1)
	curr := make([]int, len(rb)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ra); i++ {
		curr[0] = i
		for j := 1; j <= len(rb); j++ {
			cost := 1
			if ra[i-1] == rb[j-1] {
				cost = 0
			}
			curr[j] = min(prev[j]+1, min(curr[j-1]+1, prev[j-1]+cost))
		}
		prev, curr = curr, prev
	}
	return prev[len(rb)]
}
