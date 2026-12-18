package template

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

var builtinFuncNames = []string{
	"if",
	"concat",
	"separate",
	"join",
	"surround",
	"coalesce",
	"label",
	"color",
	"background",
	"hyperlink",
	"row",
	"pad_start",
	"pad_end",
	"pad_centered",
	"truncate_start",
	"truncate_end",
	"indent",
	"markdown",
	"markdown_inline",
	"stringify",
	"json",
}

func (c *compileCtx) compileCall(node *expr) (compiled, error) {
	if comp, handled, err := c.compileControlOrJoinCall(node); handled {
		return comp, err
	}
	if comp, handled, err := c.compileStyleOrLayoutCall(node); handled {
		return comp, err
	}
	all := append(slices.Clone(builtinFuncNames), c.engine.aliases.FuncNames()...)
	suggestions := suggestNames(node.name, all)
	hint := ""
	if len(suggestions) > 0 {
		hint = "did you mean " + formatBacktickList(suggestions) + "?"
	}
	return compiled{}, c.errWithHint(node.pos, fmt.Sprintf("unknown function %q", node.name), hint)
}

func (c *compileCtx) compileControlOrJoinCall(node *expr) (compiled, bool, error) {
	switch node.name {
	case "if":
		comp, err := c.fnIf(node)
		return comp, true, err
	case "concat":
		comp, err := c.fnConcat(node)
		return comp, true, err
	case "separate", "join":
		comp, err := c.fnJoinOrSeparate(node, node.name == "separate")
		return comp, true, err
	case "surround":
		comp, err := c.fnSurround(node)
		return comp, true, err
	case "coalesce":
		comp, err := c.fnCoalesce(node)
		return comp, true, err
	case "stringify":
		comp, err := c.fnStringify(node)
		return comp, true, err
	case "json":
		comp, err := c.fnJSON(node)
		return comp, true, err
	default:
		return compiled{}, false, nil
	}
}

func (c *compileCtx) compileStyleOrLayoutCall(node *expr) (compiled, bool, error) {
	switch node.name {
	case "label":
		comp, err := c.fnLabel(node)
		return comp, true, err
	case "color", "background":
		comp, err := c.fnColor(node, node.name == "background")
		return comp, true, err
	case "hyperlink":
		comp, err := c.fnHyperlink(node)
		return comp, true, err
	case "row":
		comp, err := c.fnRow(node)
		return comp, true, err
	case "pad_start", "pad_end", "pad_centered":
		comp, err := c.fnPad(node)
		return comp, true, err
	case "truncate_start", "truncate_end":
		comp, err := c.fnTruncate(node, node.name == "truncate_start")
		return comp, true, err
	case "indent":
		comp, err := c.fnIndent(node)
		return comp, true, err
	case "markdown", "markdown_inline":
		comp, err := c.fnMarkdown(node, node.name == "markdown_inline")
		return comp, true, err
	default:
		return compiled{}, false, nil
	}
}

func (c *compileCtx) requireArgs(node *expr, minArgs, maxArgs int) error {
	n := len(node.args)
	if n < minArgs || (maxArgs >= 0 && n > maxArgs) {
		if minArgs == maxArgs {
			return c.errf(node.pos, "%s() expects %d argument(s), got %d", node.name, minArgs, n)
		}
		if maxArgs < 0 {
			return c.errf(node.pos, "%s() expects at least %d argument(s), got %d", node.name, minArgs, n)
		}
		return c.errf(node.pos, "%s() expects %d to %d arguments, got %d", node.name, minArgs, maxArgs, n)
	}
	return nil
}

func (c *compileCtx) fnIf(node *expr) (compiled, error) {
	if err := c.requireArgs(node, 2, 3); err != nil {
		return compiled{}, err
	}
	cond, err := c.compileExpr(node.args[0])
	if err != nil {
		return compiled{}, err
	}
	thenLive, elseLive := c.branchLiveness(cond)
	thenComp, err := c.compileBranch(node.args[1], thenLive)
	if err != nil {
		return compiled{}, err
	}
	var elseComp compiled
	hasElse := len(node.args) == 3
	if hasElse {
		elseComp, err = c.compileBranch(node.args[2], elseLive)
		if err != nil {
			return compiled{}, err
		}
	}
	return c.assembleIf(c.toBool(cond), thenComp, elseComp, hasElse, thenLive, elseLive)
}

func (c *compileCtx) branchLiveness(cond compiled) (thenLive, elseLive bool) {
	thenLive, elseLive = c.live, c.live
	if !cond.hasConst {
		return thenLive, elseLive
	}
	if cond.constVal.AsBool() {
		return thenLive, false
	}
	return false, elseLive
}

func (c *compileCtx) assembleIf(condFn boolFn, thenComp, elseComp compiled, hasElse, thenLive, elseLive bool) (compiled, error) {
	if hasElse && thenComp.ty.Equal(elseComp.ty) && thenComp.ty.Kind != TypeTemplate {
		return newCompiled(thenComp.ty, func(env *evalEnv) Value {
			if condFn(env) {
				return thenComp.eval(env)
			}
			return elseComp.eval(env)
		}), nil
	}
	thenStyled, err := c.toStyledWithLive(thenComp, thenLive)
	if err != nil {
		return compiled{}, err
	}
	var elseStyled styledFn
	if hasElse {
		elseStyled, err = c.toStyledWithLive(elseComp, elseLive)
		if err != nil {
			return compiled{}, err
		}
	}
	return newCompiled(TemplateType(), func(env *evalEnv) Value {
		if condFn(env) {
			return StyledValue(thenStyled(env))
		}
		if elseStyled != nil {
			return StyledValue(elseStyled(env))
		}
		return StyledValue(Styled{})
	}), nil
}

func (c *compileCtx) compileBranch(node *expr, live bool) (compiled, error) {
	prev := c.live
	c.live = live
	defer func() { c.live = prev }()
	return c.compileExpr(node)
}

func (c *compileCtx) toStyledWithLive(comp compiled, live bool) (styledFn, error) {
	prev := c.live
	c.live = live
	defer func() { c.live = prev }()
	return c.toStyled(comp)
}

func (c *compileCtx) compileManyStyled(nodes []*expr) ([]styledFn, error) {
	fns := make([]styledFn, len(nodes))
	for i, arg := range nodes {
		comp, err := c.compileExpr(arg)
		if err != nil {
			return nil, err
		}
		fn, err := c.toStyled(comp)
		if err != nil {
			return nil, err
		}
		fns[i] = fn
	}
	return fns, nil
}

func (c *compileCtx) fnConcat(node *expr) (compiled, error) {
	fns, err := c.compileManyStyled(node.args)
	if err != nil {
		return compiled{}, err
	}
	return newCompiled(TemplateType(), func(env *evalEnv) Value {
		var out Styled
		for _, fn := range fns {
			out = out.Append(fn(env))
		}
		return StyledValue(out)
	}), nil
}

func (c *compileCtx) fnJoinOrSeparate(node *expr, skipEmpty bool) (compiled, error) {
	if err := c.requireArgs(node, 1, -1); err != nil {
		return compiled{}, err
	}
	fns, err := c.compileManyStyled(node.args)
	if err != nil {
		return compiled{}, err
	}
	sepFn := fns[0]
	itemFns := fns[1:]
	return newCompiled(TemplateType(), func(env *evalEnv) Value {
		sep := sepFn(env)
		var out Styled
		wrote := false
		for _, fn := range itemFns {
			item := fn(env)
			if skipEmpty && item.IsEmpty() {
				continue
			}
			if wrote {
				out = out.Append(sep)
			}
			out = out.Append(item)
			wrote = true
		}
		return StyledValue(out)
	}), nil
}

func (c *compileCtx) fnSurround(node *expr) (compiled, error) {
	if err := c.requireArgs(node, 3, 3); err != nil {
		return compiled{}, err
	}
	fns, err := c.compileManyStyled(node.args)
	if err != nil {
		return compiled{}, err
	}
	return newCompiled(TemplateType(), func(env *evalEnv) Value {
		content := fns[2](env)
		if content.IsEmpty() {
			return StyledValue(Styled{})
		}
		var out Styled
		out = out.Append(fns[0](env))
		out = out.Append(content)
		out = out.Append(fns[1](env))
		return StyledValue(out)
	}), nil
}

func (c *compileCtx) fnCoalesce(node *expr) (compiled, error) {
	fns, err := c.compileManyStyled(node.args)
	if err != nil {
		return compiled{}, err
	}
	return newCompiled(TemplateType(), func(env *evalEnv) Value {
		for _, fn := range fns {
			if s := fn(env); !s.IsEmpty() {
				return StyledValue(s)
			}
		}
		return StyledValue(Styled{})
	}), nil
}

func (c *compileCtx) fnLabel(node *expr) (compiled, error) {
	if err := c.requireArgs(node, 2, 2); err != nil {
		return compiled{}, err
	}
	labelsFn, err := c.toText(node.args[0])
	if err != nil {
		return compiled{}, err
	}
	contentComp, err := c.compileExpr(node.args[1])
	if err != nil {
		return compiled{}, err
	}
	contentFn, err := c.toStyled(contentComp)
	if err != nil {
		return compiled{}, err
	}
	return newCompiled(TemplateType(), func(env *evalEnv) Value {
		labels := strings.Fields(labelsFn(env))
		return StyledValue(contentFn(env).Labelled(labels))
	}), nil
}

func (c *compileCtx) fnColor(node *expr, isBG bool) (compiled, error) {
	if err := c.requireArgs(node, 2, 2); err != nil {
		return compiled{}, err
	}
	colorFn, err := c.toText(node.args[0])
	if err != nil {
		return compiled{}, err
	}
	contentComp, err := c.compileExpr(node.args[1])
	if err != nil {
		return compiled{}, err
	}
	contentFn, err := c.toStyled(contentComp)
	if err != nil {
		return compiled{}, err
	}
	return newCompiled(TemplateType(), func(env *evalEnv) Value {
		s := contentFn(env)
		rgb, ok := ParseHexColor(colorFn(env))
		if !ok {
			return StyledValue(s)
		}
		if isBG {
			return StyledValue(s.WithBG(rgb))
		}
		return StyledValue(s.WithFG(rgb))
	}), nil
}

func (c *compileCtx) fnHyperlink(node *expr) (compiled, error) {
	if err := c.requireArgs(node, 2, 2); err != nil {
		return compiled{}, err
	}
	urlFn, err := c.toText(node.args[0])
	if err != nil {
		return compiled{}, err
	}
	contentComp, err := c.compileExpr(node.args[1])
	if err != nil {
		return compiled{}, err
	}
	contentFn, err := c.toStyled(contentComp)
	if err != nil {
		return compiled{}, err
	}
	return newCompiled(TemplateType(), func(env *evalEnv) Value {
		return StyledValue(contentFn(env).WithLink(urlFn(env)))
	}), nil
}

func (c *compileCtx) fnRow(node *expr) (compiled, error) {
	fns, err := c.compileManyStyled(node.args)
	if err != nil {
		return compiled{}, err
	}
	return newCompiled(TemplateType(), func(env *evalEnv) Value {
		cells := make([]Styled, len(fns))
		for i, fn := range fns {
			cells[i] = fn(env)
		}
		return StyledValue(RowStyled(cells))
	}), nil
}

func (c *compileCtx) fnPad(node *expr) (compiled, error) {
	if err := c.requireArgs(node, 2, 3); err != nil {
		return compiled{}, err
	}
	widthComp, err := c.compileExpr(node.args[0])
	if err != nil {
		return compiled{}, err
	}
	if widthComp.ty.Kind != TypeInteger {
		return compiled{}, c.expectType(node.args[0].pos, "Integer", widthComp.ty)
	}
	contentComp, err := c.compileExpr(node.args[1])
	if err != nil {
		return compiled{}, err
	}
	contentFn, err := c.toStyled(contentComp)
	if err != nil {
		return compiled{}, err
	}
	fillFn := func(*evalEnv) Styled { return TextStyled(" ") }
	if len(node.args) == 3 {
		fillComp, err := c.compileExpr(node.args[2])
		if err != nil {
			return compiled{}, err
		}
		fillFn, err = c.toStyled(fillComp)
		if err != nil {
			return compiled{}, err
		}
	}
	mode := node.name
	return newCompiled(TemplateType(), func(env *evalEnv) Value {
		target := max(int(widthComp.eval(env).Int), 0)
		content := contentFn(env)
		padNeeded := target - content.Width()
		if padNeeded <= 0 {
			return StyledValue(content)
		}
		fill := fillFn(env)
		var out Styled
		switch mode {
		case "pad_start":
			out = out.Append(RepeatStyledToWidth(fill, padNeeded)).Append(content)
		case "pad_end":
			out = out.Append(content).Append(RepeatStyledToWidth(fill, padNeeded))
		case "pad_centered":
			left := padNeeded / 2
			right := padNeeded - left
			out = out.Append(RepeatStyledToWidth(fill, left)).Append(content).Append(RepeatStyledToWidth(fill, right))
		}
		return StyledValue(out)
	}), nil
}

func (c *compileCtx) fnTruncate(node *expr, fromStart bool) (compiled, error) {
	if err := c.requireArgs(node, 2, 3); err != nil {
		return compiled{}, err
	}
	widthComp, err := c.compileExpr(node.args[0])
	if err != nil {
		return compiled{}, err
	}
	if widthComp.ty.Kind != TypeInteger {
		return compiled{}, c.expectType(node.args[0].pos, "Integer", widthComp.ty)
	}
	contentComp, err := c.compileExpr(node.args[1])
	if err != nil {
		return compiled{}, err
	}
	contentFn, err := c.toStyled(contentComp)
	if err != nil {
		return compiled{}, err
	}
	ellFn := func(*evalEnv) Styled { return Styled{} }
	if len(node.args) == 3 {
		ellComp, err := c.compileExpr(node.args[2])
		if err != nil {
			return compiled{}, err
		}
		ellFn, err = c.toStyled(ellComp)
		if err != nil {
			return compiled{}, err
		}
	}
	return newCompiled(TemplateType(), func(env *evalEnv) Value {
		width := max(int(widthComp.eval(env).Int), 0)
		content := contentFn(env)
		ell := ellFn(env)
		if fromStart {
			return StyledValue(content.TruncateStart(width, ell))
		}
		return StyledValue(content.TruncateEnd(width, ell))
	}), nil
}

func (c *compileCtx) fnIndent(node *expr) (compiled, error) {
	if err := c.requireArgs(node, 2, 2); err != nil {
		return compiled{}, err
	}
	fns, err := c.compileManyStyled(node.args)
	if err != nil {
		return compiled{}, err
	}
	return newCompiled(TemplateType(), func(env *evalEnv) Value {
		return StyledValue(Indent(fns[0](env), fns[1](env)))
	}), nil
}

func (c *compileCtx) fnMarkdown(node *expr, inline bool) (compiled, error) {
	if err := c.requireArgs(node, 1, 1); err != nil {
		return compiled{}, err
	}
	comp, err := c.compileExpr(node.args[0])
	if err != nil {
		return compiled{}, err
	}
	return newCompiled(TemplateType(), func(env *evalEnv) Value {
		raw := comp.eval(env).Plain()
		if inline {
			return StyledValue(RenderMarkdownInline(raw))
		}
		return StyledValue(RenderMarkdown(raw))
	}), nil
}

func (c *compileCtx) fnStringify(node *expr) (compiled, error) {
	if err := c.requireArgs(node, 1, 1); err != nil {
		return compiled{}, err
	}
	comp, err := c.compileExpr(node.args[0])
	if err != nil {
		return compiled{}, err
	}
	sFn, err := c.toStyled(comp)
	if err != nil {
		return compiled{}, err
	}
	return newCompiled(StringType(), func(env *evalEnv) Value {
		return StringValue(sFn(env).Plain())
	}), nil
}

func (c *compileCtx) fnJSON(node *expr) (compiled, error) {
	if err := c.requireArgs(node, 1, 1); err != nil {
		return compiled{}, err
	}
	comp, err := c.compileExpr(node.args[0])
	if err != nil {
		return compiled{}, err
	}
	return newCompiled(StringType(), func(env *evalEnv) Value {
		raw, err := json.Marshal(comp.eval(env).ToJSON())
		if err != nil {
			return StringValue("null")
		}
		return StringValue(string(raw))
	}), nil
}

// --- Method dispatch ---

func (c *compileCtx) compileMethod(node *expr) (compiled, error) {
	recv, err := c.compileExpr(node.left)
	if err != nil {
		return compiled{}, err
	}
	switch recv.ty.Kind {
	case TypeString:
		return c.compileStringMethod(recv, node)
	case TypeTimestamp:
		return c.compileTimestampMethod(recv, node)
	case TypeCommitID:
		return c.compileCommitMethod(recv, node)
	case TypeShortestIDPrefix:
		return c.compileShortestMethod(recv, node)
	case TypeList:
		return c.compileListMethod(recv, node)
	case TypeObject:
		return c.compileObjectMethod(recv, node)
	case TypeInteger, TypeBoolean, TypeTemplate:
		return compiled{}, c.errf(node.pos, "type %s has no method %q", recv.ty.String(), node.name)
	}
	return compiled{}, c.errf(node.pos, "type %s has no method %q", recv.ty.String(), node.name)
}

func (c *compileCtx) noSuchMethod(ty Type, node *expr, names []string) error {
	hint := ""
	if suggestions := suggestNames(node.name, names); len(suggestions) > 0 {
		hint = "did you mean " + formatBacktickList(suggestions) + "?"
	}
	return c.errWithHint(node.pos, fmt.Sprintf("type %s has no method %q", ty.String(), node.name), hint)
}

func (c *compileCtx) compileObjectMethod(recv compiled, node *expr) (compiled, error) {
	obj, ok := c.engine.schema.Get(recv.ty.ObjectName)
	if !ok {
		return compiled{}, c.errf(node.pos, "unknown object type %q", recv.ty.ObjectName)
	}
	if field, ok := obj.LookupField(node.name); ok {
		if len(node.args) != 0 {
			return compiled{}, c.errf(node.pos, "%s.%s() expects 0 arguments, got %d", obj.Name, node.name, len(node.args))
		}
		return c.compileFieldAccess(recv, obj.Name, field), nil
	}
	// Objects with simple string content (like InlineMarkdown/Markdown) also support string methods.
	if obj.Display == "markdown" || obj.Display == "markdown_inline" {
		if slices.Contains(stringMethodNames, node.name) {
			strRecv := newCompiled(StringType(), func(env *evalEnv) Value {
				return StringValue(recv.eval(env).AsString())
			})
			return c.compileStringMethod(strRecv, node)
		}
	}
	return compiled{}, c.noSuchMethod(recv.ty, node, obj.FieldNames())
}

var stringMethodNames = []string{
	"len", "contains", "starts_with", "ends_with",
	"first_line", "lines", "upper", "lower",
	"capitalize", "trim", "substr", "replace",
}

func (c *compileCtx) compileStringMethod(recv compiled, node *expr) (compiled, error) {
	switch node.name {
	case "len", "first_line", "lines", "upper", "lower", "capitalize", "trim":
		return c.compileStringUnaryMethod(recv, node)
	case "contains":
		return c.compileStringContains(recv, node)
	case "starts_with", "ends_with":
		return c.compileStringPrefixSuffix(recv, node)
	case "substr":
		return c.compileStringSubstr(recv, node)
	case "replace":
		return c.compileStringReplace(recv, node)
	default:
		return compiled{}, c.noSuchMethod(recv.ty, node, stringMethodNames)
	}
}

func (c *compileCtx) compileStringUnaryMethod(recv compiled, node *expr) (compiled, error) {
	if err := c.requireArgs(node, 0, 0); err != nil {
		return compiled{}, err
	}
	switch node.name {
	case "len":
		return newCompiled(IntegerType(), func(env *evalEnv) Value {
			return IntValue(int64(utf8.RuneCountInString(recv.eval(env).Str)))
		}), nil
	case "first_line":
		return newCompiled(StringType(), func(env *evalEnv) Value {
			s := recv.eval(env).Str
			if before, _, ok := strings.Cut(s, "\n"); ok {
				return StringValue(strings.TrimSuffix(before, "\r"))
			}
			return StringValue(s)
		}), nil
	case "lines":
		return newCompiled(ListType(StringType()), func(env *evalEnv) Value {
			s := recv.eval(env).Str
			if s == "" {
				return ListValue(nil)
			}
			raw := strings.Split(strings.TrimSuffix(s, "\n"), "\n")
			items := make([]Value, len(raw))
			for i, line := range raw {
				items[i] = StringValue(strings.TrimSuffix(line, "\r"))
			}
			return ListValue(items)
		}), nil
	case "upper":
		return newCompiled(StringType(), func(env *evalEnv) Value {
			return StringValue(strings.ToUpper(recv.eval(env).Str))
		}), nil
	case "lower":
		return newCompiled(StringType(), func(env *evalEnv) Value {
			return StringValue(strings.ToLower(recv.eval(env).Str))
		}), nil
	case "capitalize":
		return newCompiled(StringType(), func(env *evalEnv) Value {
			return StringValue(capitalizeString(recv.eval(env).Str))
		}), nil
	case "trim":
		return newCompiled(StringType(), func(env *evalEnv) Value {
			return StringValue(strings.TrimSpace(recv.eval(env).Str))
		}), nil
	default:
		return compiled{}, c.noSuchMethod(recv.ty, node, stringMethodNames)
	}
}

func capitalizeString(s string) string {
	if s == "" {
		return ""
	}
	r, size := utf8.DecodeRuneInString(s)
	return string(unicode.ToUpper(r)) + s[size:]
}

func (c *compileCtx) compileStringContains(recv compiled, node *expr) (compiled, error) {
	if err := c.requireArgs(node, 1, 1); err != nil {
		return compiled{}, err
	}
	arg, err := c.compileExpr(node.args[0])
	if err != nil {
		return compiled{}, err
	}
	if arg.isPattern {
		return c.compilePatternContains(recv, arg, node.args[0].pos)
	}
	if arg.ty.Kind != TypeString {
		return compiled{}, c.expectType(node.args[0].pos, "String", arg.ty)
	}
	return newCompiled(BooleanType(), func(env *evalEnv) Value {
		return BoolValue(strings.Contains(recv.eval(env).Str, arg.eval(env).Str))
	}), nil
}

func (c *compileCtx) compilePatternContains(recv, arg compiled, pos int) (compiled, error) {
	switch arg.patPrefix {
	case "exact":
		want := arg.patText
		return newCompiled(BooleanType(), func(env *evalEnv) Value {
			return BoolValue(recv.eval(env).Str == want)
		}), nil
	case "regex":
		re, err := regexp.Compile(arg.patText)
		if err != nil {
			return compiled{}, c.errf(pos, "invalid regex %q: %v", arg.patText, err)
		}
		return newCompiled(BooleanType(), func(env *evalEnv) Value {
			return BoolValue(re.MatchString(recv.eval(env).Str))
		}), nil
	case "glob":
		re, err := globToRegexp(arg.patText)
		if err != nil {
			return compiled{}, c.errf(pos, "invalid glob %q: %v", arg.patText, err)
		}
		return newCompiled(BooleanType(), func(env *evalEnv) Value {
			return BoolValue(re.MatchString(recv.eval(env).Str))
		}), nil
	default:
		return compiled{}, c.errf(pos, "unknown pattern prefix %q", arg.patPrefix)
	}
}

func globToRegexp(pattern string) (*regexp.Regexp, error) {
	var b strings.Builder
	b.WriteString("^(?s:")
	for i := 0; i < len(pattern); i++ {
		switch pattern[i] {
		case '*':
			b.WriteString(".*")
		case '?':
			b.WriteByte('.')
		case '[':
			end := strings.IndexByte(pattern[i+1:], ']')
			if end < 0 {
				return nil, errors.New("unclosed '[' in glob")
			}
			cls := pattern[i+1 : i+1+end]
			if strings.HasPrefix(cls, "!") {
				cls = "^" + cls[1:]
			}
			b.WriteByte('[')
			b.WriteString(cls)
			b.WriteByte(']')
			i += end + 1
		default:
			b.WriteString(regexp.QuoteMeta(pattern[i : i+1]))
		}
	}
	b.WriteString(")$")
	return regexp.Compile(b.String())
}

func (c *compileCtx) compileStringPrefixSuffix(recv compiled, node *expr) (compiled, error) {
	if err := c.requireArgs(node, 1, 1); err != nil {
		return compiled{}, err
	}
	arg, err := c.compileExpr(node.args[0])
	if err != nil {
		return compiled{}, err
	}
	if arg.ty.Kind != TypeString {
		return compiled{}, c.expectType(node.args[0].pos, "String", arg.ty)
	}
	isStart := node.name == "starts_with"
	return newCompiled(BooleanType(), func(env *evalEnv) Value {
		s := recv.eval(env).Str
		needle := arg.eval(env).Str
		if isStart {
			return BoolValue(strings.HasPrefix(s, needle))
		}
		return BoolValue(strings.HasSuffix(s, needle))
	}), nil
}

func (c *compileCtx) compileStringSubstr(recv compiled, node *expr) (compiled, error) {
	if err := c.requireArgs(node, 1, 2); err != nil {
		return compiled{}, err
	}
	startComp, err := c.compileExpr(node.args[0])
	if err != nil {
		return compiled{}, err
	}
	if startComp.ty.Kind != TypeInteger {
		return compiled{}, c.expectType(node.args[0].pos, "Integer", startComp.ty)
	}
	var endComp *compiled
	if len(node.args) == 2 {
		ec, err := c.compileExpr(node.args[1])
		if err != nil {
			return compiled{}, err
		}
		if ec.ty.Kind != TypeInteger {
			return compiled{}, c.expectType(node.args[1].pos, "Integer", ec.ty)
		}
		endComp = &ec
	}
	return newCompiled(StringType(), func(env *evalEnv) Value {
		runes := []rune(recv.eval(env).Str)
		n := len(runes)
		start := normalizeIndex(int(startComp.eval(env).Int), n)
		end := n
		if endComp != nil {
			end = normalizeIndex(int(endComp.eval(env).Int), n)
		}
		if start >= end {
			return StringValue("")
		}
		return StringValue(string(runes[start:end]))
	}), nil
}

func normalizeIndex(idx, length int) int {
	if idx < 0 {
		idx += length
	}
	return min(max(idx, 0), length)
}

func (c *compileCtx) compileStringReplace(recv compiled, node *expr) (compiled, error) {
	if err := c.requireArgs(node, 2, 2); err != nil {
		return compiled{}, err
	}
	fromComp, err := c.compileExpr(node.args[0])
	if err != nil {
		return compiled{}, err
	}
	if fromComp.ty.Kind != TypeString {
		return compiled{}, c.expectType(node.args[0].pos, "String", fromComp.ty)
	}
	toComp, err := c.compileExpr(node.args[1])
	if err != nil {
		return compiled{}, err
	}
	if toComp.ty.Kind != TypeString {
		return compiled{}, c.expectType(node.args[1].pos, "String", toComp.ty)
	}
	return newCompiled(StringType(), func(env *evalEnv) Value {
		return StringValue(strings.ReplaceAll(recv.eval(env).Str, fromComp.eval(env).Str, toComp.eval(env).Str))
	}), nil
}

// --- Timestamp methods ---

var timestampMethodNames = []string{"ago", "date", "format", "unix"}

func (c *compileCtx) compileTimestampMethod(recv compiled, node *expr) (compiled, error) {
	switch node.name {
	case "ago":
		if err := c.requireArgs(node, 0, 0); err != nil {
			return compiled{}, err
		}
		return newCompiled(StringType(), func(env *evalEnv) Value {
			at := recv.eval(env).Time
			if at.IsZero() {
				return StringValue("")
			}
			now := time.Now()
			if env.now != nil {
				now = env.now()
			}
			return StringValue(FormatRelativeTime(at, now))
		}), nil
	case "date":
		if err := c.requireArgs(node, 0, 0); err != nil {
			return compiled{}, err
		}
		return newCompiled(StringType(), func(env *evalEnv) Value {
			at := recv.eval(env).Time
			if at.IsZero() {
				return StringValue("")
			}
			return StringValue(at.Local().Format("2006-01-02"))
		}), nil
	case "unix":
		if err := c.requireArgs(node, 0, 0); err != nil {
			return compiled{}, err
		}
		return newCompiled(IntegerType(), func(env *evalEnv) Value {
			at := recv.eval(env).Time
			if at.IsZero() {
				return IntValue(0)
			}
			return IntValue(at.Unix())
		}), nil
	case "format":
		return c.compileTimestampFormat(recv, node)
	default:
		return compiled{}, c.noSuchMethod(recv.ty, node, timestampMethodNames)
	}
}

func (c *compileCtx) compileTimestampFormat(recv compiled, node *expr) (compiled, error) {
	if err := c.requireArgs(node, 1, 1); err != nil {
		return compiled{}, err
	}
	fmtComp, err := c.compileExpr(node.args[0])
	if err != nil {
		return compiled{}, err
	}
	if fmtComp.ty.Kind != TypeString {
		return compiled{}, c.expectType(node.args[0].pos, "String", fmtComp.ty)
	}
	if fmtComp.hasConst {
		if _, err := formatStrftime(time.Unix(0, 0).UTC(), fmtComp.constVal.Str); err != nil {
			return compiled{}, c.errf(node.args[0].pos, "invalid time format %q: %v", fmtComp.constVal.Str, err)
		}
	}
	return newCompiled(StringType(), func(env *evalEnv) Value {
		at := recv.eval(env).Time
		if at.IsZero() {
			return StringValue("")
		}
		out, err := formatStrftime(at.Local(), fmtComp.eval(env).Str)
		if err != nil {
			return StringValue("")
		}
		return StringValue(out)
	}), nil
}

func formatStrftime(at time.Time, spec string) (string, error) {
	var b strings.Builder
	for i := 0; i < len(spec); i++ {
		if spec[i] != '%' {
			b.WriteByte(spec[i])
			continue
		}
		i++
		if i >= len(spec) {
			return "", errors.New("trailing '%'")
		}
		part, ok := evalStrftimeDirective(at, spec[i])
		if !ok {
			return "", fmt.Errorf("unsupported directive %%%c", spec[i])
		}
		b.WriteString(part)
	}
	return b.String(), nil
}

var strftimeLayouts = map[byte]string{
	'Y': "2006",
	'y': "06",
	'm': "01",
	'b': "Jan",
	'h': "Jan",
	'B': "January",
	'd': "02",
	'e': "_2",
	'H': "15",
	'I': "03",
	'M': "04",
	'S': "05",
	'p': "PM",
	'a': "Mon",
	'A': "Monday",
	'z': "-0700",
	'Z': "MST",
	'F': "2006-01-02",
	'T': "15:04:05",
	'R': "15:04",
}

func evalStrftimeDirective(at time.Time, code byte) (string, bool) {
	if layout, ok := strftimeLayouts[code]; ok {
		return at.Format(layout), true
	}
	switch code {
	case '%':
		return "%", true
	case 'P':
		return strings.ToLower(at.Format("PM")), true
	case 's':
		return strconv.FormatInt(at.Unix(), 10), true
	case 'n':
		return "\n", true
	case 't':
		return "\t", true
	default:
		return "", false
	}
}

// FormatRelativeTime renders a human-friendly relative time such as "3 days ago".
func FormatRelativeTime(at, now time.Time) string {
	diff := now.Sub(at)
	future := diff < 0
	if future {
		diff = -diff
	}
	secs := int64(diff.Seconds())
	if secs < 10 {
		return "just now"
	}
	unit, count := relativeUnit(secs)
	if count != 1 {
		unit += "s"
	}
	if future {
		return fmt.Sprintf("in %d %s", count, unit)
	}
	return fmt.Sprintf("%d %s ago", count, unit)
}

func relativeUnit(secs int64) (string, int64) {
	switch {
	case secs < 60:
		return "second", secs
	case secs < 3600:
		return "minute", secs / 60
	case secs < 86400:
		return "hour", secs / 3600
	case secs < 86400*30:
		return "day", secs / 86400
	case secs < 86400*365:
		return "month", secs / (86400 * 30)
	default:
		return "year", secs / (86400 * 365)
	}
}

// --- CommitId and ShortestIdPrefix methods ---

var commitMethodNames = []string{"normal_hex", "short", "shortest"}

func (c *compileCtx) compileCommitMethod(recv compiled, node *expr) (compiled, error) {
	switch node.name {
	case "normal_hex":
		if err := c.requireArgs(node, 0, 0); err != nil {
			return compiled{}, err
		}
		return newCompiled(StringType(), func(env *evalEnv) Value {
			return StringValue(recv.eval(env).Commit.Hex())
		}), nil
	case "short":
		return c.compileCommitShort(recv, node)
	case "shortest":
		return c.compileCommitShortest(recv, node)
	default:
		return compiled{}, c.noSuchMethod(recv.ty, node, commitMethodNames)
	}
}

func (c *compileCtx) compileOptionalIntArg(node *expr, defaultVal int64) (func(*evalEnv) int64, error) {
	if err := c.requireArgs(node, 0, 1); err != nil {
		return nil, err
	}
	if len(node.args) == 0 {
		return func(*evalEnv) int64 { return defaultVal }, nil
	}
	arg, err := c.compileExpr(node.args[0])
	if err != nil {
		return nil, err
	}
	if arg.ty.Kind != TypeInteger {
		return nil, c.expectType(node.args[0].pos, "Integer", arg.ty)
	}
	return func(env *evalEnv) int64 { return arg.eval(env).Int }, nil
}

func (c *compileCtx) compileCommitShort(recv compiled, node *expr) (compiled, error) {
	lenFn, err := c.compileOptionalIntArg(node, 12)
	if err != nil {
		return compiled{}, err
	}
	return newCompiled(StringType(), func(env *evalEnv) Value {
		return StringValue(recv.eval(env).Commit.Short(int(lenFn(env))))
	}), nil
}

func (c *compileCtx) compileCommitShortest(recv compiled, node *expr) (compiled, error) {
	minFn, err := c.compileOptionalIntArg(node, 0)
	if err != nil {
		return compiled{}, err
	}
	return newCompiled(ShortestIDPrefixType(), func(env *evalEnv) Value {
		return ShortestValue(recv.eval(env).Commit.Shortest(int(minFn(env))))
	}), nil
}

var shortestMethodNames = []string{"prefix", "rest", "upper", "lower"}

func (c *compileCtx) compileShortestMethod(recv compiled, node *expr) (compiled, error) {
	if err := c.requireArgs(node, 0, 0); err != nil {
		return compiled{}, err
	}
	switch node.name {
	case "prefix":
		return newCompiled(TemplateType(), func(env *evalEnv) Value {
			return StyledValue(TextStyled(recv.eval(env).Shortest.Prefix).Labelled([]string{"prefix"}))
		}), nil
	case "rest":
		return newCompiled(TemplateType(), func(env *evalEnv) Value {
			return StyledValue(TextStyled(recv.eval(env).Shortest.Rest).Labelled([]string{"rest"}))
		}), nil
	case "upper":
		return newCompiled(ShortestIDPrefixType(), func(env *evalEnv) Value {
			s := recv.eval(env).Shortest
			return ShortestValue(ShortestIDPrefix{
				Prefix: strings.ToUpper(s.Prefix),
				Rest:   strings.ToUpper(s.Rest),
			})
		}), nil
	case "lower":
		return newCompiled(ShortestIDPrefixType(), func(env *evalEnv) Value {
			s := recv.eval(env).Shortest
			return ShortestValue(ShortestIDPrefix{
				Prefix: strings.ToLower(s.Prefix),
				Rest:   strings.ToLower(s.Rest),
			})
		}), nil
	default:
		return compiled{}, c.noSuchMethod(recv.ty, node, shortestMethodNames)
	}
}

// --- List methods ---

var listMethodNames = []string{"len", "first", "take", "skip", "join", "map", "filter", "any", "all"}

func (c *compileCtx) compileListMethod(recv compiled, node *expr) (compiled, error) {
	elemType := StringType()
	if recv.ty.Elem != nil {
		elemType = *recv.ty.Elem
	}
	switch node.name {
	case "len":
		if err := c.requireArgs(node, 0, 0); err != nil {
			return compiled{}, err
		}
		return newCompiled(IntegerType(), func(env *evalEnv) Value {
			return IntValue(int64(len(recv.eval(env).List)))
		}), nil
	case "first":
		if err := c.requireArgs(node, 0, 0); err != nil {
			return compiled{}, err
		}
		fallback := defaultValue(elemType)
		return newCompiled(elemType, func(env *evalEnv) Value {
			items := recv.eval(env).List
			if len(items) == 0 {
				return fallback
			}
			return items[0]
		}), nil
	case "take", "skip":
		return c.compileListSlice(recv, node)
	case "join":
		return c.compileListJoin(recv, elemType, node)
	case "map":
		return c.compileListMap(recv, elemType, node)
	case "filter":
		return c.compileListFilter(recv, elemType, node)
	case "any", "all":
		return c.compileListPredicate(recv, elemType, node, node.name == "all")
	default:
		return compiled{}, c.noSuchMethod(recv.ty, node, listMethodNames)
	}
}

func (c *compileCtx) compileListSlice(recv compiled, node *expr) (compiled, error) {
	if err := c.requireArgs(node, 1, 1); err != nil {
		return compiled{}, err
	}
	nComp, err := c.compileExpr(node.args[0])
	if err != nil {
		return compiled{}, err
	}
	if nComp.ty.Kind != TypeInteger {
		return compiled{}, c.expectType(node.args[0].pos, "Integer", nComp.ty)
	}
	isTake := node.name == "take"
	return newCompiled(recv.ty, func(env *evalEnv) Value {
		items := recv.eval(env).List
		n := max(int(nComp.eval(env).Int), 0)
		if isTake {
			if n >= len(items) {
				return ListValue(items)
			}
			return ListValue(items[:n])
		}
		if n >= len(items) {
			return ListValue(nil)
		}
		return ListValue(items[n:])
	}), nil
}

func (c *compileCtx) compileListJoin(recv compiled, elemType Type, node *expr) (compiled, error) {
	if err := c.requireArgs(node, 1, 1); err != nil {
		return compiled{}, err
	}
	sepComp, err := c.compileExpr(node.args[0])
	if err != nil {
		return compiled{}, err
	}
	sepFn, err := c.toStyled(sepComp)
	if err != nil {
		return compiled{}, err
	}
	elemFn, err := c.styleFnForType(elemType)
	if err != nil {
		return compiled{}, err
	}
	return newCompiled(TemplateType(), func(env *evalEnv) Value {
		items := recv.eval(env).List
		sep := sepFn(env)
		var out Styled
		for i, item := range items {
			if i > 0 {
				out = out.Append(sep)
			}
			out = out.Append(elemFn(item))
		}
		return StyledValue(out)
	}), nil
}

func (c *compileCtx) compileLambda(node *expr, elemType Type) (compiled, error) {
	if node.kind != exprLambda {
		return compiled{}, c.errf(node.pos, "expected a lambda such as |item| ...")
	}
	if len(node.params) != 1 {
		return compiled{}, c.errf(node.pos, "lambda expects 1 parameter, got %d", len(node.params))
	}
	c.locals = append(c.locals, localBinding{name: node.params[0], ty: elemType})
	defer func() { c.locals = c.locals[:len(c.locals)-1] }()
	return c.compileExpr(node.body)
}

func (c *compileCtx) compileListMap(recv compiled, elemType Type, node *expr) (compiled, error) {
	if err := c.requireArgs(node, 1, 1); err != nil {
		return compiled{}, err
	}
	body, err := c.compileLambda(node.args[0], elemType)
	if err != nil {
		return compiled{}, err
	}
	return newCompiled(ListType(body.ty), func(env *evalEnv) Value {
		items := recv.eval(env).List
		out := make([]Value, len(items))
		for i, item := range items {
			env.locals = append(env.locals, item)
			out[i] = body.eval(env)
			env.locals = env.locals[:len(env.locals)-1]
		}
		return ListValue(out)
	}), nil
}

func (c *compileCtx) compileListFilter(recv compiled, elemType Type, node *expr) (compiled, error) {
	if err := c.requireArgs(node, 1, 1); err != nil {
		return compiled{}, err
	}
	body, err := c.compileLambda(node.args[0], elemType)
	if err != nil {
		return compiled{}, err
	}
	pred := c.toBool(body)
	return newCompiled(recv.ty, func(env *evalEnv) Value {
		items := recv.eval(env).List
		var out []Value
		for _, item := range items {
			env.locals = append(env.locals, item)
			keep := pred(env)
			env.locals = env.locals[:len(env.locals)-1]
			if keep {
				out = append(out, item)
			}
		}
		return ListValue(out)
	}), nil
}

func (c *compileCtx) compileListPredicate(recv compiled, elemType Type, node *expr, isAll bool) (compiled, error) {
	if err := c.requireArgs(node, 1, 1); err != nil {
		return compiled{}, err
	}
	body, err := c.compileLambda(node.args[0], elemType)
	if err != nil {
		return compiled{}, err
	}
	pred := c.toBool(body)
	return newCompiled(BooleanType(), func(env *evalEnv) Value {
		items := recv.eval(env).List
		for _, item := range items {
			env.locals = append(env.locals, item)
			ok := pred(env)
			env.locals = env.locals[:len(env.locals)-1]
			if isAll && !ok {
				return BoolValue(false)
			}
			if !isAll && ok {
				return BoolValue(true)
			}
		}
		return BoolValue(isAll)
	}), nil
}
