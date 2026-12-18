package template

import (
	"fmt"
	"maps"
	"slices"
)

// Alias represents a parsed [template-aliases] declaration and expression body.
type Alias struct {
	Declaration string
	Name        string
	Params      []string
	IsFunc      bool
	Definition  string
	body        *expr
}

// AliasMap stores symbol and function template aliases.
type AliasMap struct {
	symbols map[string]Alias
	funcs   map[string]Alias
}

// NewAliasMap creates an empty AliasMap.
func NewAliasMap() *AliasMap {
	return &AliasMap{
		symbols: make(map[string]Alias),
		funcs:   make(map[string]Alias),
	}
}

// Insert parses and registers an alias declaration and its definition expression.
func (m *AliasMap) Insert(declaration, definition string) error {
	name, params, isFunc, err := ParseAliasDeclaration(declaration)
	if err != nil {
		return &ParseError{
			Origin:  fmt.Sprintf("template-aliases.%q", declaration),
			Message: err.Error(),
		}
	}
	body, err := parseExpression(definition)
	if err != nil {
		return &ParseError{
			Origin:  fmt.Sprintf("template-aliases.%q", declaration),
			Message: err.Error(),
		}
	}
	alias := Alias{
		Declaration: declaration,
		Name:        name,
		Params:      params,
		IsFunc:      isFunc,
		Definition:  definition,
		body:        body,
	}
	if isFunc {
		m.funcs[name] = alias
		return nil
	}
	m.symbols[name] = alias
	return nil
}

// SymbolNames returns sorted names of zero-argument symbol aliases.
func (m *AliasMap) SymbolNames() []string {
	if m == nil {
		return nil
	}
	names := make([]string, 0, len(m.symbols))
	for k := range m.symbols {
		names = append(names, k)
	}
	slices.Sort(names)
	return names
}

// FuncNames returns sorted names of parameterized function aliases.
func (m *AliasMap) FuncNames() []string {
	if m == nil {
		return nil
	}
	names := make([]string, 0, len(m.funcs))
	for k := range m.funcs {
		names = append(names, k)
	}
	slices.Sort(names)
	return names
}

type aliasExpander struct {
	aliases *AliasMap
	stack   []string
	locals  map[string]*expr
	shadow  map[string]bool
	nextID  *int
}

func expandAliases(node *expr, aliases *AliasMap) (*expr, error) {
	if aliases == nil || (len(aliases.symbols) == 0 && len(aliases.funcs) == 0) {
		return node, nil
	}
	counter := 0
	exp := &aliasExpander{
		aliases: aliases,
		locals:  make(map[string]*expr),
		shadow:  make(map[string]bool),
		nextID:  &counter,
	}
	return exp.expand(node)
}

func (e *aliasExpander) expand(node *expr) (*expr, error) {
	if node == nil {
		return &expr{kind: exprEmpty}, nil
	}
	switch node.kind {
	case exprEmpty, exprString, exprInt, exprBool, exprPattern:
		return node, nil
	case exprIdent:
		return e.expandIdent(node)
	case exprUnary:
		left, err := e.expand(node.left)
		if err != nil {
			return nil, err
		}
		cp := *node
		cp.left = left
		return &cp, nil
	case exprBinary:
		left, err := e.expand(node.left)
		if err != nil {
			return nil, err
		}
		right, err := e.expand(node.right)
		if err != nil {
			return nil, err
		}
		cp := *node
		cp.left = left
		cp.right = right
		return &cp, nil
	case exprCall:
		return e.expandCall(node)
	case exprMethod:
		return e.expandMethod(node)
	case exprLambda:
		return e.expandLambda(node)
	}
	return node, nil
}

func (e *aliasExpander) expandIdent(node *expr) (*expr, error) {
	if bound, ok := e.locals[node.name]; ok {
		return bound, nil
	}
	if e.shadow[node.name] {
		return node, nil
	}
	alias, ok := e.aliases.symbols[node.name]
	if !ok {
		return node, nil
	}
	key := "symbol:" + alias.Name
	if slices.Contains(e.stack, key) {
		return nil, &ParseError{
			Message: fmt.Sprintf("recursive alias expansion for %q", alias.Declaration),
			Pos:     node.pos,
		}
	}
	child := &aliasExpander{
		aliases: e.aliases,
		stack:   append(slices.Clone(e.stack), key),
		locals:  make(map[string]*expr),
		shadow:  make(map[string]bool),
		nextID:  e.nextID,
	}
	return child.expand(alias.body)
}

func (e *aliasExpander) expandCall(node *expr) (*expr, error) {
	args := make([]*expr, len(node.args))
	for i, arg := range node.args {
		expanded, err := e.expand(arg)
		if err != nil {
			return nil, err
		}
		args[i] = expanded
	}
	alias, ok := e.aliases.funcs[node.name]
	if !ok {
		cp := *node
		cp.args = args
		return &cp, nil
	}
	if len(args) != len(alias.Params) {
		return nil, &ParseError{
			Message: fmt.Sprintf("alias %q expects %d argument(s), got %d", alias.Declaration, len(alias.Params), len(args)),
			Pos:     node.pos,
		}
	}
	key := "func:" + alias.Name
	if slices.Contains(e.stack, key) {
		return nil, &ParseError{
			Message: fmt.Sprintf("recursive alias expansion for %q", alias.Declaration),
			Pos:     node.pos,
		}
	}
	nextLocals := make(map[string]*expr, len(alias.Params))
	for i, param := range alias.Params {
		nextLocals[param] = args[i]
	}
	child := &aliasExpander{
		aliases: e.aliases,
		stack:   append(slices.Clone(e.stack), key),
		locals:  nextLocals,
		shadow:  make(map[string]bool),
		nextID:  e.nextID,
	}
	return child.expand(alias.body)
}

func (e *aliasExpander) expandMethod(node *expr) (*expr, error) {
	left, err := e.expand(node.left)
	if err != nil {
		return nil, err
	}
	args := make([]*expr, len(node.args))
	for i, arg := range node.args {
		expanded, err := e.expand(arg)
		if err != nil {
			return nil, err
		}
		args[i] = expanded
	}
	cp := *node
	cp.left = left
	cp.args = args
	return &cp, nil
}

func (e *aliasExpander) expandLambda(node *expr) (*expr, error) {
	nextLocals := make(map[string]*expr, len(e.locals)+len(node.params))
	maps.Copy(nextLocals, e.locals)
	nextShadow := make(map[string]bool, len(e.shadow)+len(node.params))
	maps.Copy(nextShadow, e.shadow)

	params := slices.Clone(node.params)
	if len(e.stack) > 0 {
		// Hygienically alpha-rename lambda parameters introduced by an alias body
		// so substituted caller expressions cannot be captured by them.
		for i, param := range params {
			*e.nextID++
			fresh := fmt.Sprintf("__alias_%d_%s", *e.nextID, param)
			params[i] = fresh
			nextLocals[param] = &expr{kind: exprIdent, name: fresh, pos: node.pos}
			nextShadow[fresh] = true
		}
	} else {
		for _, param := range params {
			delete(nextLocals, param)
			nextShadow[param] = true
		}
	}

	child := &aliasExpander{
		aliases: e.aliases,
		stack:   e.stack,
		locals:  nextLocals,
		shadow:  nextShadow,
		nextID:  e.nextID,
	}
	body, err := child.expand(node.body)
	if err != nil {
		return nil, err
	}
	cp := *node
	cp.params = params
	cp.body = body
	return &cp, nil
}

// DefaultAliases returns the built-in template aliases matching tangled CLI 0.1.0.
func DefaultAliases() []struct {
	Declaration string
	Definition  string
	Doc         string
} {
	return []struct {
		Declaration string
		Definition  string
		Doc         string
	}{
		{
			Declaration: "dim(content)",
			Definition:  `label("punct", content)`,
			Doc:         "dims content using the `punct` color label",
		},
		{
			Declaration: "heading(content)",
			Definition:  `label("heading", content)`,
			Doc:         "renders content with the `heading` color label",
		},
		{
			Declaration: "field(name, value)",
			Definition:  `row(dim(name), value)`,
			Doc:         "formats a two-column label/value row",
		},
		{
			Declaration: "link(url)",
			Definition:  `hyperlink(url, url)`,
			Doc:         "turns a URL into a clickable terminal hyperlink",
		},
		{
			Declaration: "chip(text)",
			Definition:  `label("chip", " " ++ text ++ " ")`,
			Doc:         "wraps text in a padded badge using the `chip` color label",
		},
	}
}
