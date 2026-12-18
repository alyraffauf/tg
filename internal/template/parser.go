package template

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

type tokenKind int

const (
	tokEOF tokenKind = iota
	tokIdent
	tokString
	tokInt
	tokPattern
	tokLParen
	tokRParen
	tokComma
	tokDot
	tokPipe
	tokPlusPlus
	tokOrOr
	tokAndAnd
	tokEqEq
	tokNotEq
	tokLt
	tokLtEq
	tokGt
	tokGtEq
	tokPlus
	tokMinus
	tokStar
	tokSlash
	tokPercent
	tokBang
)

type token struct {
	kind   tokenKind
	text   string
	prefix string // for tokPattern: glob, regex, exact
	pos    int
}

// ParseError reports a syntax, alias, or type error with source origin and optional hint.
type ParseError struct {
	Origin  string
	Message string
	Pos     int
	Hint    string
}

func (e *ParseError) Error() string {
	var b strings.Builder
	if e.Origin != "" {
		fmt.Fprintf(&b, "invalid template in %s: ", e.Origin)
	}
	b.WriteString(e.Message)
	if e.Hint != "" {
		b.WriteString("\nhint: ")
		b.WriteString(e.Hint)
	}
	return b.String()
}

type exprKind int

const (
	exprEmpty exprKind = iota
	exprString
	exprInt
	exprBool
	exprPattern
	exprIdent
	exprUnary
	exprBinary
	exprCall
	exprMethod
	exprLambda
)

type expr struct {
	kind      exprKind
	pos       int
	strVal    string
	intVal    int64
	boolVal   bool
	patPrefix string
	op        tokenKind
	name      string
	left      *expr
	right     *expr
	args      []*expr
	params    []string
	body      *expr
	hasParens bool
}

type lexer struct {
	src string
	pos int
}

func tokenize(src string) ([]token, error) {
	l := &lexer{src: src}
	var tokens []token
	for {
		tok, err := l.next()
		if err != nil {
			return nil, err
		}
		tokens = append(tokens, tok)
		if tok.kind == tokEOF {
			return tokens, nil
		}
	}
}

func (l *lexer) skipWhitespace() {
	for l.pos < len(l.src) {
		r, size := utf8.DecodeRuneInString(l.src[l.pos:])
		if !unicode.IsSpace(r) {
			return
		}
		l.pos += size
	}
}

func (l *lexer) next() (token, error) {
	l.skipWhitespace()
	if l.pos >= len(l.src) {
		return token{kind: tokEOF, pos: l.pos}, nil
	}
	start := l.pos
	ch := l.src[l.pos]

	if ch == '"' {
		val, err := l.scanDoubleString()
		if err != nil {
			return token{}, err
		}
		return token{kind: tokString, text: val, pos: start}, nil
	}
	if ch == '\'' {
		val, err := l.scanRawString()
		if err != nil {
			return token{}, err
		}
		return token{kind: tokString, text: val, pos: start}, nil
	}
	if ch >= '0' && ch <= '9' {
		return l.scanInt(start), nil
	}
	if isIdentStart(ch) {
		return l.scanIdentOrPattern(start)
	}
	return l.scanOperator(start)
}

func (l *lexer) scanOperator(start int) (token, error) {
	if l.pos+1 < len(l.src) {
		two := l.src[l.pos : l.pos+2]
		if kind, ok := twoCharToken(two); ok {
			l.pos += 2
			return token{kind: kind, text: two, pos: start}, nil
		}
	}
	ch := l.src[l.pos]
	if kind, ok := oneCharToken(ch); ok {
		l.pos++
		return token{kind: kind, text: string(ch), pos: start}, nil
	}
	return token{}, &ParseError{
		Message: fmt.Sprintf("unexpected character %q at byte %d", ch, start),
		Pos:     start,
	}
}

func twoCharToken(s string) (tokenKind, bool) {
	switch s {
	case "++":
		return tokPlusPlus, true
	case "||":
		return tokOrOr, true
	case "&&":
		return tokAndAnd, true
	case "==":
		return tokEqEq, true
	case "!=":
		return tokNotEq, true
	case "<=":
		return tokLtEq, true
	case ">=":
		return tokGtEq, true
	default:
		return tokEOF, false
	}
}

var oneCharTokens = map[byte]tokenKind{
	'(': tokLParen,
	')': tokRParen,
	',': tokComma,
	'.': tokDot,
	'|': tokPipe,
	'<': tokLt,
	'>': tokGt,
	'+': tokPlus,
	'-': tokMinus,
	'*': tokStar,
	'/': tokSlash,
	'%': tokPercent,
	'!': tokBang,
}

func oneCharToken(ch byte) (tokenKind, bool) {
	kind, ok := oneCharTokens[ch]
	return kind, ok
}

func isIdentStart(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || b == '_'
}

func isIdentPart(b byte) bool {
	return isIdentStart(b) || (b >= '0' && b <= '9')
}

func (l *lexer) scanInt(start int) token {
	for l.pos < len(l.src) && l.src[l.pos] >= '0' && l.src[l.pos] <= '9' {
		l.pos++
	}
	return token{kind: tokInt, text: l.src[start:l.pos], pos: start}
}

func (l *lexer) scanIdentOrPattern(start int) (token, error) {
	for l.pos < len(l.src) && isIdentPart(l.src[l.pos]) {
		l.pos++
	}
	ident := l.src[start:l.pos]
	if l.pos < len(l.src) && l.src[l.pos] == ':' {
		return l.scanPatternToken(ident, start)
	}
	return token{kind: tokIdent, text: ident, pos: start}, nil
}

func (l *lexer) scanPatternToken(ident string, start int) (token, error) {
	if ident != "glob" && ident != "regex" && ident != "exact" {
		return token{}, &ParseError{
			Message: fmt.Sprintf("unknown pattern prefix %q (expected glob, regex, or exact)", ident),
			Pos:     start,
		}
	}
	l.pos++ // skip ':'
	if l.pos >= len(l.src) || (l.src[l.pos] != '"' && l.src[l.pos] != '\'') {
		return token{}, &ParseError{
			Message: fmt.Sprintf("expected quoted string after %s:", ident),
			Pos:     l.pos,
		}
	}
	var val string
	var err error
	if l.src[l.pos] == '"' {
		val, err = l.scanDoubleString()
	} else {
		val, err = l.scanRawString()
	}
	if err != nil {
		return token{}, err
	}
	return token{kind: tokPattern, prefix: ident, text: val, pos: start}, nil
}

func (l *lexer) scanRawString() (string, error) {
	start := l.pos
	l.pos++ // opening '
	begin := l.pos
	for l.pos < len(l.src) && l.src[l.pos] != '\'' {
		l.pos++
	}
	if l.pos >= len(l.src) {
		return "", &ParseError{Message: "unterminated single-quoted string", Pos: start}
	}
	val := l.src[begin:l.pos]
	l.pos++ // closing '
	return val, nil
}

func (l *lexer) scanDoubleString() (string, error) {
	start := l.pos
	l.pos++ // opening "
	var b strings.Builder
	for l.pos < len(l.src) {
		ch := l.src[l.pos]
		if ch == '"' {
			l.pos++
			return b.String(), nil
		}
		if ch != '\\' {
			b.WriteByte(ch)
			l.pos++
			continue
		}
		l.pos++
		if err := l.scanEscape(&b, start); err != nil {
			return "", err
		}
	}
	return "", &ParseError{Message: "unterminated double-quoted string", Pos: start}
}

func (l *lexer) scanEscape(b *strings.Builder, start int) error {
	if l.pos >= len(l.src) {
		return &ParseError{Message: "unterminated escape sequence", Pos: start}
	}
	esc := l.src[l.pos]
	l.pos++
	switch esc {
	case 'n':
		b.WriteByte('\n')
	case 'r':
		b.WriteByte('\r')
	case 't':
		b.WriteByte('\t')
	case '\\':
		b.WriteByte('\\')
	case '"':
		b.WriteByte('"')
	case '0':
		b.WriteByte(0)
	case 'e':
		b.WriteByte(0x1b)
	case 'x':
		return l.scanHexByte(b)
	case 'u':
		return l.scanUnicodeEscape(b)
	default:
		return &ParseError{Message: fmt.Sprintf("unknown escape sequence \\%c", esc), Pos: l.pos - 2}
	}
	return nil
}

func (l *lexer) scanHexByte(b *strings.Builder) error {
	if l.pos+2 > len(l.src) {
		return &ParseError{Message: "incomplete \\x hex escape", Pos: l.pos}
	}
	v, err := strconv.ParseUint(l.src[l.pos:l.pos+2], 16, 8)
	if err != nil {
		return &ParseError{Message: fmt.Sprintf("invalid \\x escape %q", l.src[l.pos:l.pos+2]), Pos: l.pos}
	}
	l.pos += 2
	b.WriteByte(byte(v))
	return nil
}

func (l *lexer) scanUnicodeEscape(b *strings.Builder) error {
	if l.pos >= len(l.src) || l.src[l.pos] != '{' {
		return &ParseError{Message: "expected '{' after \\u", Pos: l.pos}
	}
	l.pos++
	start := l.pos
	for l.pos < len(l.src) && l.src[l.pos] != '}' {
		l.pos++
	}
	if l.pos >= len(l.src) {
		return &ParseError{Message: "unterminated \\u{...} escape", Pos: start}
	}
	hexStr := l.src[start:l.pos]
	l.pos++
	v, err := strconv.ParseUint(hexStr, 16, 32)
	if err != nil || v > uint64(utf8.MaxRune) || !utf8.ValidRune(rune(v)) {
		return &ParseError{Message: fmt.Sprintf("invalid unicode escape \\u{%s}", hexStr), Pos: start}
	}
	b.WriteRune(rune(v))
	return nil
}

type parser struct {
	tokens []token
	pos    int
}

func parseExpression(src string) (*expr, error) {
	tokens, err := tokenize(src)
	if err != nil {
		return nil, err
	}
	p := &parser{tokens: tokens}
	if p.peek().kind == tokEOF {
		return &expr{kind: exprEmpty}, nil
	}
	node, err := p.parseConcat()
	if err != nil {
		return nil, err
	}
	if p.peek().kind != tokEOF {
		tok := p.peek()
		return nil, &ParseError{
			Message: fmt.Sprintf("unexpected token %q at byte %d", tok.text, tok.pos),
			Pos:     tok.pos,
		}
	}
	return node, nil
}

func (p *parser) peek() token {
	if p.pos >= len(p.tokens) {
		return token{kind: tokEOF}
	}
	return p.tokens[p.pos]
}

func (p *parser) advance() token {
	tok := p.peek()
	if p.pos < len(p.tokens) {
		p.pos++
	}
	return tok
}

func (p *parser) expect(kind tokenKind, what string) (token, error) {
	tok := p.peek()
	if tok.kind != kind {
		return token{}, &ParseError{
			Message: fmt.Sprintf("expected %s, got %q", what, tok.text),
			Pos:     tok.pos,
		}
	}
	return p.advance(), nil
}

func (p *parser) parseConcat() (*expr, error) {
	left, err := p.parseOr()
	if err != nil {
		return nil, err
	}
	for p.peek().kind == tokPlusPlus {
		op := p.advance()
		right, err := p.parseOr()
		if err != nil {
			return nil, err
		}
		left = &expr{kind: exprBinary, op: op.kind, pos: op.pos, left: left, right: right}
	}
	return left, nil
}

func (p *parser) parseOr() (*expr, error) {
	left, err := p.parseAnd()
	if err != nil {
		return nil, err
	}
	for p.peek().kind == tokOrOr {
		op := p.advance()
		right, err := p.parseAnd()
		if err != nil {
			return nil, err
		}
		left = &expr{kind: exprBinary, op: op.kind, pos: op.pos, left: left, right: right}
	}
	return left, nil
}

func (p *parser) parseAnd() (*expr, error) {
	left, err := p.parseComparison()
	if err != nil {
		return nil, err
	}
	for p.peek().kind == tokAndAnd {
		op := p.advance()
		right, err := p.parseComparison()
		if err != nil {
			return nil, err
		}
		left = &expr{kind: exprBinary, op: op.kind, pos: op.pos, left: left, right: right}
	}
	return left, nil
}

func (p *parser) parseComparison() (*expr, error) {
	left, err := p.parseAdd()
	if err != nil {
		return nil, err
	}
	for isComparisonOp(p.peek().kind) {
		op := p.advance()
		right, err := p.parseAdd()
		if err != nil {
			return nil, err
		}
		left = &expr{kind: exprBinary, op: op.kind, pos: op.pos, left: left, right: right}
	}
	return left, nil
}

func isComparisonOp(k tokenKind) bool {
	return k == tokEqEq || k == tokNotEq || k == tokLt || k == tokLtEq || k == tokGt || k == tokGtEq
}

func (p *parser) parseAdd() (*expr, error) {
	left, err := p.parseMul()
	if err != nil {
		return nil, err
	}
	for p.peek().kind == tokPlus || p.peek().kind == tokMinus {
		op := p.advance()
		right, err := p.parseMul()
		if err != nil {
			return nil, err
		}
		left = &expr{kind: exprBinary, op: op.kind, pos: op.pos, left: left, right: right}
	}
	return left, nil
}

func (p *parser) parseMul() (*expr, error) {
	left, err := p.parseUnary()
	if err != nil {
		return nil, err
	}
	for p.peek().kind == tokStar || p.peek().kind == tokSlash || p.peek().kind == tokPercent {
		op := p.advance()
		right, err := p.parseUnary()
		if err != nil {
			return nil, err
		}
		left = &expr{kind: exprBinary, op: op.kind, pos: op.pos, left: left, right: right}
	}
	return left, nil
}

func (p *parser) parseUnary() (*expr, error) {
	if p.peek().kind == tokBang || p.peek().kind == tokMinus {
		op := p.advance()
		operand, err := p.parseUnary()
		if err != nil {
			return nil, err
		}
		return &expr{kind: exprUnary, op: op.kind, pos: op.pos, left: operand}, nil
	}
	return p.parsePostfix()
}

func (p *parser) parsePostfix() (*expr, error) {
	node, err := p.parsePrimary()
	if err != nil {
		return nil, err
	}
	for p.peek().kind == tokDot {
		dot := p.advance()
		nameTok, err := p.expect(tokIdent, "method or field name after '.'")
		if err != nil {
			return nil, err
		}
		var args []*expr
		hasParens := false
		if p.peek().kind == tokLParen {
			hasParens = true
			args, err = p.parseArgList()
			if err != nil {
				return nil, err
			}
		}
		node = &expr{
			kind:      exprMethod,
			pos:       dot.pos,
			left:      node,
			name:      nameTok.text,
			args:      args,
			hasParens: hasParens,
		}
	}
	return node, nil
}

func (p *parser) parsePrimary() (*expr, error) {
	tok := p.peek()
	switch tok.kind {
	case tokString:
		p.advance()
		return &expr{kind: exprString, strVal: tok.text, pos: tok.pos}, nil
	case tokInt:
		p.advance()
		val, err := strconv.ParseInt(tok.text, 10, 64)
		if err != nil {
			return nil, &ParseError{Message: fmt.Sprintf("invalid integer literal %q", tok.text), Pos: tok.pos}
		}
		return &expr{kind: exprInt, intVal: val, pos: tok.pos}, nil
	case tokPattern:
		p.advance()
		return &expr{kind: exprPattern, patPrefix: tok.prefix, strVal: tok.text, pos: tok.pos}, nil
	case tokIdent:
		return p.parseIdentOrCall()
	case tokLParen:
		return p.parseGrouped()
	case tokPipe:
		return p.parseLambda()
	case tokEOF, tokRParen, tokComma, tokDot, tokPlusPlus, tokOrOr, tokAndAnd,
		tokEqEq, tokNotEq, tokLt, tokLtEq, tokGt, tokGtEq,
		tokPlus, tokMinus, tokStar, tokSlash, tokPercent, tokBang:
		return nil, &ParseError{
			Message: fmt.Sprintf("unexpected token %q at byte %d", tok.text, tok.pos),
			Pos:     tok.pos,
		}
	}
	return nil, &ParseError{Message: fmt.Sprintf("unexpected token at byte %d", tok.pos), Pos: tok.pos}
}

func (p *parser) parseIdentOrCall() (*expr, error) {
	tok := p.advance()
	if p.peek().kind == tokLParen {
		args, err := p.parseArgList()
		if err != nil {
			return nil, err
		}
		return &expr{kind: exprCall, name: tok.text, args: args, pos: tok.pos, hasParens: true}, nil
	}
	if tok.text == "true" {
		return &expr{kind: exprBool, boolVal: true, pos: tok.pos}, nil
	}
	if tok.text == "false" {
		return &expr{kind: exprBool, boolVal: false, pos: tok.pos}, nil
	}
	return &expr{kind: exprIdent, name: tok.text, pos: tok.pos}, nil
}

func (p *parser) parseGrouped() (*expr, error) {
	p.advance() // '('
	if p.peek().kind == tokRParen {
		p.advance()
		return &expr{kind: exprEmpty}, nil
	}
	inner, err := p.parseConcat()
	if err != nil {
		return nil, err
	}
	if _, err := p.expect(tokRParen, "')'"); err != nil {
		return nil, err
	}
	return inner, nil
}

func (p *parser) parseLambda() (*expr, error) {
	open := p.advance() // '|'
	var params []string
	if p.peek().kind != tokPipe {
		for {
			param, err := p.expect(tokIdent, "lambda parameter name")
			if err != nil {
				return nil, err
			}
			params = append(params, param.text)
			if p.peek().kind != tokComma {
				break
			}
			p.advance()
		}
	}
	if _, err := p.expect(tokPipe, "'|'"); err != nil {
		return nil, err
	}
	body, err := p.parseConcat()
	if err != nil {
		return nil, err
	}
	return &expr{kind: exprLambda, pos: open.pos, params: params, body: body}, nil
}

func (p *parser) parseArgList() ([]*expr, error) {
	if _, err := p.expect(tokLParen, "'('"); err != nil {
		return nil, err
	}
	var args []*expr
	for p.peek().kind != tokRParen {
		arg, err := p.parseConcat()
		if err != nil {
			return nil, err
		}
		args = append(args, arg)
		if p.peek().kind == tokComma {
			p.advance()
			if p.peek().kind == tokRParen {
				break // trailing comma allowed
			}
			continue
		}
		break
	}
	if _, err := p.expect(tokRParen, "')'"); err != nil {
		return nil, err
	}
	return args, nil
}

// ParseAliasDeclaration parses a [template-aliases] key such as "short_id" or "field(name, value)".
func ParseAliasDeclaration(decl string) (name string, params []string, isFunc bool, err error) {
	tokens, err := tokenize(decl)
	if err != nil {
		return "", nil, false, err
	}
	p := &parser{tokens: tokens}
	id, err := p.expect(tokIdent, "alias name")
	if err != nil {
		return "", nil, false, err
	}
	if p.peek().kind == tokEOF {
		return id.text, nil, false, nil
	}
	if _, err := p.expect(tokLParen, "'('"); err != nil {
		return "", nil, false, err
	}
	seen := make(map[string]bool)
	for p.peek().kind != tokRParen {
		param, err := p.expect(tokIdent, "parameter name")
		if err != nil {
			return "", nil, false, err
		}
		if seen[param.text] {
			return "", nil, false, &ParseError{
				Message: fmt.Sprintf("duplicate parameter %q in alias %q", param.text, decl),
				Pos:     param.pos,
			}
		}
		seen[param.text] = true
		params = append(params, param.text)
		if p.peek().kind == tokComma {
			p.advance()
			if p.peek().kind == tokRParen {
				break
			}
			continue
		}
		break
	}
	if _, err := p.expect(tokRParen, "')'"); err != nil {
		return "", nil, false, err
	}
	if p.peek().kind != tokEOF {
		return "", nil, false, &ParseError{
			Message: fmt.Sprintf("unexpected token %q in alias declaration %q", p.peek().text, decl),
			Pos:     p.peek().pos,
		}
	}
	return id.text, params, true, nil
}
