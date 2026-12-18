package template

import (
	"strings"
	"testing"
	"time"
)

func testSchema() *Schema {
	return NewSchema().
		With(NewObjectType("Ticket", "a ticket").
			Field("id", ObjectTypeRef("Id"), "record key").
			Field("title", StringType(), "title").
			Field("state", ObjectTypeRef("State"), "state").
			Field("author", ObjectTypeRef("Account"), "author").
			Field("labels", ListType(ObjectTypeRef("Label")), "labels").
			Field("comments", ListType(StringType()), "comments").
			Field("count", IntegerType(), "count").
			Field("created", TimestampType(), "created").
			Field("commit", CommitIDType(), "commit")).
		With(NewObjectType("Id", "id").WithDisplay("id")).
		With(NewObjectType("State", "state").WithDisplay("state").WithLabelWithText()).
		With(NewObjectType("Account", "account").WithDisplay("account").Field("did", StringType(), "did")).
		With(NewObjectType("Label", "label").WithDisplay("label").
			Field("name", StringType(), "name").
			Field("color", StringType(), "color"))
}

func testEngine(t *testing.T) *Engine {
	t.Helper()
	e := NewEngine(testSchema())
	e.SetNow(func() time.Time { return time.Date(2026, 11, 4, 10, 0, 0, 0, time.UTC) })
	for _, a := range DefaultAliases() {
		if err := e.AddAlias(a.Declaration, a.Definition); err != nil {
			t.Fatalf("AddAlias(%q): %v", a.Declaration, err)
		}
	}
	e.SetDisplay("id", Source{Text: `label("punct", "#") ++ self`, Origin: "id"})
	e.SetDisplay("account", Source{Text: `"@" ++ self`, Origin: "account"})
	e.SetDisplay("label", Source{Text: `label("punct", "(") ++ self.name() ++ label("punct", ")")`, Origin: "label"})
	return e
}

func makeLabel(name, color string) Value {
	return ObjectValue(NewObject("Label", name).With("name", StringValue(name)).With("color", StringValue(color)))
}

func makeTicket(id, title, author string, labels []Value) Value {
	return ObjectValue(NewObject("Ticket", title).
		With("id", ObjectValue(NewObject("Id", id))).
		With("title", StringValue(title)).
		With("state", ObjectValue(NewObject("State", "open"))).
		With("author", ObjectValue(NewObject("Account", author).With("did", StringValue("did:plc:x")))).
		With("labels", ListValue(labels)).
		With("comments", ListValue([]Value{StringValue("first"), StringValue("second")})).
		With("count", IntValue(3)).
		With("created", TimeValue(time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC))).
		With("commit", CommitValue(NewCommitID("ae47abd582bb137cfbd234ab33332e4064efc98d", 3))))
}

func sampleTicket() Value {
	return makeTicket("42", "crash on push", "alice.test", []Value{makeLabel("bug", "#ff0000")})
}

func renderPlain(t *testing.T, e *Engine, text string, v Value) string {
	t.Helper()
	tpl, err := e.Compile(Source{Text: text, Origin: "test"}, "Ticket")
	if err != nil {
		t.Fatalf("Compile(%q) error = %v", text, err)
	}
	return Render(tpl.Render(v), NewPalette(), RenderOptions{})
}

func mustFailCompile(t *testing.T, e *Engine, text string) string {
	t.Helper()
	_, err := e.Compile(Source{Text: text, Origin: "test"}, "Ticket")
	if err == nil {
		t.Fatalf("Compile(%q) succeeded, expected error", text)
	}
	return err.Error()
}

func TestLiteralsOperatorsAndFields(t *testing.T) {
	t.Parallel()
	e := testEngine(t)
	v := sampleTicket()

	cases := []struct {
		expr string
		want string
	}{
		{`"a" ++ 'b' ++ 1 ++ true`, "ab1true"},
		{`1 + 2 * 3`, "7"},
		{`(1 + 2) * 3`, "9"},
		{`10 - 3 - 2`, "5"},
		{`10 / 3`, "3"},
		{`10 % 3`, "1"},
		{`-5 + 8`, "3"},
		{`""`, ""},
		{``, ""},
		{`"a\nb\t\\\""`, "a\nb\t\\\""},
		{`'a\nb'`, `a\nb`},
		{`"\u{2713}"`, "✓"},
		{`title`, "crash on push"},
		{`self.title().upper()`, "CRASH ON PUSH"},
		{`author.did()`, "did:plc:x"},
		{`author.did`, "did:plc:x"},
		{`id ++ " " ++ author ++ " " ++ labels`, "#42 @alice.test (bug)"},
		{`state`, "open"},
		{`if(state == "open", "yes", "no")`, "yes"},
		{`if(!false && true, "ok", "bad")`, "ok"},
		{`if(count > 2, "many", "few")`, "many"},
	}
	for _, tc := range cases {
		if got := renderPlain(t, e, tc.expr, v); got != tc.want {
			t.Errorf("eval(%q) = %q, want %q", tc.expr, got, tc.want)
		}
	}
}

func TestListsStringsTimestampsAndCommits(t *testing.T) {
	t.Parallel()
	e := testEngine(t)
	v := makeTicket("1", "crash on push", "a", []Value{
		makeLabel("bug", ""),
		makeLabel("docs", ""),
		makeLabel("bugfix", ""),
	})

	cases := []struct {
		expr string
		want string
	}{
		{`labels.map(|l| l.name()).join(",")`, "bug,docs,bugfix"},
		{`labels.filter(|l| l.name().contains(glob:"bug*")).len()`, "2"},
		{`labels.filter(|l| l.name().contains(regex:"^doc")).len()`, "1"},
		{`labels.filter(|l| l.name().contains(exact:"bug")).len()`, "1"},
		{`labels.any(|l| l.name() == "docs")`, "true"},
		{`labels.all(|l| l.name().len() >= 3)`, "true"},
		{`labels.take(1) ++ "|" ++ labels.skip(2)`, "(bug)|(bugfix)"},
		{`labels.first().name()`, "bug"},
		{`title.substr(0, 5) ++ "|" ++ title.substr(-4)`, "crash|push"},
		{`title.replace(" ", "_")`, "crash_on_push"},
		{`title.starts_with("crash") ++ ":" ++ title.ends_with("push")`, "true:true"},
		{`"  hi  ".trim().capitalize()`, "Hi"},
		{`"line1\nline2".first_line() ++ ":" ++ "line1\nline2".lines().len()`, "line1:2"},
		{`created.format("%Y")`, "2026"},
		{`created.ago()`, "3 days ago"},
		{`commit`, "ae47abd582bb137cfbd234ab33332e4064efc98d"},
		{`commit.normal_hex()`, "ae47abd582bb137cfbd234ab33332e4064efc98d"},
		{`commit.short()`, "ae47abd582bb"},
		{`commit.short(4)`, "ae47"},
		{`commit.shortest()`, "ae4"},
		{`commit.shortest(8)`, "ae47abd5"},
		{`commit.shortest(8).prefix()`, "ae4"},
		{`commit.shortest(8).rest()`, "7abd5"},
		{`commit.shortest(6).upper()`, "AE47AB"},
		{`commit.shortest(6).upper().lower()`, "ae47ab"},
		{`if(commit == "ae47abd582bb137cfbd234ab33332e4064efc98d", "same")`, "same"},
	}
	for _, tc := range cases {
		if got := renderPlain(t, e, tc.expr, v); got != tc.want {
			t.Errorf("eval(%q) = %q, want %q", tc.expr, got, tc.want)
		}
	}

	if msg := mustFailCompile(t, e, `created.format("%")`); !strings.Contains(msg, "invalid time format") {
		t.Errorf("bad strftime error = %q", msg)
	}
	if msg := mustFailCompile(t, e, `commit.longest()`); !strings.Contains(msg, "CommitId") {
		t.Errorf("bad commit method error = %q", msg)
	}
}

func TestLayoutFunctionsAndRows(t *testing.T) {
	t.Parallel()
	e := testEngine(t)
	v := sampleTicket()

	cases := []struct {
		expr string
		want string
	}{
		{`pad_start(6, "ab") ++ "|"`, "    ab|"},
		{`pad_end(4, "ab", "-") ++ "|"`, "ab--|"},
		{`pad_centered(6, "ab", ".")`, "..ab.."},
		{`truncate_end(6, title, "…")`, "crash…"},
		{`truncate_start(5, title, "…")`, "…push"},
		{`indent("> ", "a\n\nb")`, "> a\n\n> b"},
		{`separate(" · ", "a", "", "b")`, "a · b"},
		{`join(",", "a", "", "b")`, "a,,b"},
		{`surround("(", ")", "")`, ""},
		{`surround("(", ")", "x")`, "(x)"},
		{`coalesce("", "x", "y")`, "x"},
		{`stringify(id).len()`, "3"},
		{`json(labels.map(|l| l.name()))`, `["bug"]`},
	}
	for _, tc := range cases {
		if got := renderPlain(t, e, tc.expr, v); got != tc.want {
			t.Errorf("eval(%q) = %q, want %q", tc.expr, got, tc.want)
		}
	}

	// Row alignment and terminal width shrinking (first column preserved).
	tpl, err := e.Compile(Source{Text: `row(id, title, author)`, Origin: "test"}, "Ticket")
	if err != nil {
		t.Fatal(err)
	}
	var doc Styled
	doc = doc.Append(tpl.Render(sampleTicket()))
	doc = doc.Append(tpl.Render(makeTicket("7", "short", "bob.test", nil)))
	got := Render(doc, NewPalette(), RenderOptions{Gap: 2})
	want := "#42  crash on push  @alice.test\n#7   short          @bob.test\n"
	if got != want {
		t.Fatalf("row output =\n%q\nwant:\n%q", got, want)
	}

	narrow := Render(doc, NewPalette(), RenderOptions{Width: 25, Gap: 2})
	if !strings.HasPrefix(narrow, "#42  ") {
		t.Fatalf("first column was truncated: %q", narrow)
	}
	if !strings.Contains(narrow, "…") {
		t.Fatalf("expected narrow table truncation: %q", narrow)
	}
}

func TestAliasesAndCycleDetection(t *testing.T) {
	t.Parallel()
	e := testEngine(t)
	if err := e.AddAlias("short_title", `title.substr(0, 5)`); err != nil {
		t.Fatal(err)
	}
	if err := e.AddAlias("wrap(X)", `"[" ++ X ++ "]"`); err != nil {
		t.Fatal(err)
	}
	if err := e.AddAlias("nested(x)", `wrap(x) ++ "!"`); err != nil {
		t.Fatal(err)
	}
	if got := renderPlain(t, e, `nested(short_title)`, sampleTicket()); got != "[crash]!" {
		t.Fatalf("alias eval = %q, want [crash]!", got)
	}

	// Recursive alias must error cleanly.
	if err := e.AddAlias("loop_a", "loop_b"); err != nil {
		t.Fatal(err)
	}
	if err := e.AddAlias("loop_b", "loop_a"); err != nil {
		t.Fatal(err)
	}
	if msg := mustFailCompile(t, e, "loop_a"); !strings.Contains(msg, "recursive alias") {
		t.Fatalf("recursive alias error = %q", msg)
	}
}

func TestFieldUsageTracking(t *testing.T) {
	t.Parallel()
	e := testEngine(t)
	e.SetConstant("show_comments", BoolValue(false))

	tpl, err := e.Compile(Source{Text: `if(show_comments, comments.join(", "), title)`, Origin: "test"}, "Ticket")
	if err != nil {
		t.Fatal(err)
	}
	if !tpl.Uses("Ticket", "title") {
		t.Fatal("expected title to be marked used")
	}
	if tpl.Uses("Ticket", "comments") {
		t.Fatal("dead branch comments should not be marked used")
	}

	e.SetConstant("show_comments", BoolValue(true))
	tpl2, err := e.Compile(Source{Text: `if(show_comments, comments.join(", "), title)`, Origin: "test"}, "Ticket")
	if err != nil {
		t.Fatal(err)
	}
	if !tpl2.Uses("Ticket", "comments") {
		t.Fatal("live branch comments should be marked used")
	}
}

func TestColorsContrastHyperlinksAndMarkdown(t *testing.T) {
	t.Parallel()
	e := testEngine(t)
	pal := DefaultPalette()
	v := sampleTicket()

	tpl, err := e.Compile(Source{Text: `state ++ " " ++ background("#ffffff", "dark") ++ " " ++ hyperlink("https://tangled.org", "web")`, Origin: "test"}, "Ticket")
	if err != nil {
		t.Fatal(err)
	}
	styled := tpl.Render(v)

	plain := Render(styled, pal, RenderOptions{Color: false, Links: false})
	if plain != "open dark web" {
		t.Fatalf("plain = %q", plain)
	}

	colored := Render(styled, pal, RenderOptions{Color: true, Links: true})
	if !strings.Contains(colored, "\x1b[32mopen\x1b[0m") {
		t.Fatalf("expected green state open in %q", colored)
	}
	// White background gets black contrast foreground (0;0;0).
	if !strings.Contains(colored, "38;2;0;0;0;48;2;255;255;255m") {
		t.Fatalf("expected dark-on-white contrast in %q", colored)
	}
	if !strings.Contains(colored, "\x1b]8;;https://tangled.org\x1b\\web\x1b]8;;\x1b\\") {
		t.Fatalf("expected OSC 8 hyperlink in %q", colored)
	}

	// Non-http links must not emit OSC 8.
	badLink, err := e.Compile(Source{Text: `hyperlink("javascript:alert(1)", "x")`, Origin: "test"}, "Ticket")
	if err != nil {
		t.Fatal(err)
	}
	if got := Render(badLink.Render(v), pal, RenderOptions{Links: true}); strings.Contains(got, "\x1b]8") {
		t.Fatalf("non-http hyperlink emitted OSC 8: %q", got)
	}

	// Markdown inline & block rendering.
	mdTpl, err := e.Compile(Source{Text: `markdown_inline("fix ` + "`bug`" + ` **now**")`, Origin: "test"}, "Ticket")
	if err != nil {
		t.Fatal(err)
	}
	mdStyled := mdTpl.Render(v)
	if got := Render(mdStyled, pal, RenderOptions{}); got != "fix bug now" {
		t.Fatalf("markdown_inline plain = %q", got)
	}
	if got := Render(mdStyled, pal, RenderOptions{Color: true}); !strings.Contains(got, "\x1b[33mbug\x1b[0m") {
		t.Fatalf("markdown_inline color = %q", got)
	}
}

func TestUniqueCommitIDsAndDynamicFromJSON(t *testing.T) {
	t.Parallel()
	ids := UniqueCommitIDs([]string{
		"abcdef111111",
		"abc999222222",
		"1234567890ab",
	})
	if ids[0].Shortest(0).Prefix != "abcd" {
		t.Fatalf("prefix[0] = %q, want abcd", ids[0].Shortest(0).Prefix)
	}
	if ids[2].Shortest(0).Prefix != "1" {
		t.Fatalf("prefix[2] = %q, want 1", ids[2].Shortest(0).Prefix)
	}

	payload := struct {
		Items []struct {
			Name      string `json:"name"`
			CreatedAt string `json:"createdAt"`
		} `json:"items"`
	}{
		Items: []struct {
			Name      string `json:"name"`
			CreatedAt string `json:"createdAt"`
		}{
			{Name: "alpha", CreatedAt: "2026-01-01T00:00:00Z"},
		},
	}
	schema, rootType, vals, isList, err := DynamicFromJSON(NewSchema(), "Demo", payload)
	if err != nil || !isList || len(vals) != 1 {
		t.Fatalf("DynamicFromJSON() = (%v, %d, %v)", isList, len(vals), err)
	}
	eng := NewEngine(schema)
	tpl, err := eng.Compile(Source{Text: `name ++ ":" ++ created_at`, Origin: "test"}, rootType)
	if err != nil {
		t.Fatal(err)
	}
	if got := Render(tpl.Render(vals[0]), NewPalette(), RenderOptions{}); got != "alpha:2026-01-01T00:00:00Z" {
		t.Fatalf("dynamic output = %q", got)
	}
}

func TestSanitizesControlAndEscapeSequences(t *testing.T) {
	t.Parallel()
	e := testEngine(t)
	v := makeTicket("1", "hi \x1b[31mred\x1b[0m\x07\rworld\nnext\tok", "alice.test", nil)
	tpl, err := e.Compile(Source{Text: `title`, Origin: "test"}, "Ticket")
	if err != nil {
		t.Fatal(err)
	}
	styled := tpl.Render(v)
	plain := Render(styled, DefaultPalette(), RenderOptions{Color: false})
	if strings.ContainsAny(plain, "\x1b\x07\r") {
		t.Fatalf("plain output kept control chars: %q", plain)
	}
	if plain != "hi redworld\nnext\tok" {
		t.Fatalf("plain = %q", plain)
	}
	colored := Render(styled, DefaultPalette(), RenderOptions{Color: true})
	if strings.Contains(colored, "\x1b[31m") || strings.ContainsAny(colored, "\x07\r") {
		t.Fatalf("colored output kept untrusted escape/control chars: %q", colored)
	}
}

func TestAliasHygienicLambdaCapture(t *testing.T) {
	t.Parallel()
	schema := NewSchema().
		With(NewObjectType("Ticket", "ticket").
			Field("labels", ListType(ObjectTypeRef("Label")), "labels").
			Field("comments", ListType(ObjectTypeRef("Comment")), "comments")).
		With(NewObjectType("Label", "label").
			Field("name", StringType(), "name")).
		With(NewObjectType("Comment", "comment").
			Field("author", StringType(), "author"))
	e := NewEngine(schema)
	if err := e.AddAlias("pick(x)", `labels.map(|l| l.name() ++ ":" ++ x).join(",")`); err != nil {
		t.Fatal(err)
	}
	v := ObjectValue(NewObject("Ticket", "t").
		With("labels", ListValue([]Value{
			ObjectValue(NewObject("Label", "bug").With("name", StringValue("bug"))),
		})).
		With("comments", ListValue([]Value{
			ObjectValue(NewObject("Comment", "c1").With("author", StringValue("alice"))),
			ObjectValue(NewObject("Comment", "c2").With("author", StringValue("bob"))),
		})))
	tpl, err := e.Compile(Source{Text: `comments.map(|l| pick(l.author())).join("|")`, Origin: "test"}, "Ticket")
	if err != nil {
		t.Fatalf("hygienic alias compile failed: %v", err)
	}
	if got := Render(tpl.Render(v), NewPalette(), RenderOptions{}); got != "bug:alice|bug:bob" {
		t.Fatalf("hygienic alias output = %q, want bug:alice|bug:bob", got)
	}
}

func TestDynamicFromJSONStaticStructEmptyListAndOmitEmpty(t *testing.T) {
	t.Parallel()
	type commitRow struct {
		OID      string `json:"oid"`
		ChangeID string `json:"changeId,omitempty"`
	}
	type listResult struct {
		Commits []commitRow `json:"commits"`
	}

	// Empty list still exposes struct fields from reflect.Type.
	schema, rootType, vals, isList, err := DynamicFromJSON(NewSchema(), "List", &listResult{})
	if err != nil || !isList || len(vals) != 0 {
		t.Fatalf("empty DynamicFromJSON = (%v, %d, %v)", isList, len(vals), err)
	}
	eng := NewEngine(schema)
	if _, compileErr := eng.Compile(Source{Text: `oid ++ " " ++ change_id`, Origin: "test"}, rootType); compileErr != nil {
		t.Fatalf("compile against empty typed list failed: %v", compileErr)
	}

	// Struct with omitted omitempty field still compiles and evaluates cleanly.
	singleSchema, singleRoot, singleVals, _, err := DynamicFromJSON(NewSchema(), "Commit", commitRow{OID: "abc123"})
	if err != nil {
		t.Fatal(err)
	}
	singleEng := NewEngine(singleSchema)
	tpl, err := singleEng.Compile(Source{Text: `oid ++ ":" ++ change_id`, Origin: "test"}, singleRoot)
	if err != nil {
		t.Fatalf("compile with omitted omitempty field failed: %v", err)
	}
	if got := Render(tpl.Render(singleVals[0]), NewPalette(), RenderOptions{}); got != "abc123:" {
		t.Fatalf("omitempty output = %q, want abc123:", got)
	}
}

func TestPaletteExtendedColorsAndAttributes(t *testing.T) {
	t.Parallel()
	tr := true
	pal := DefaultPalette()
	if err := pal.AddRule("ansi256", StyleSpec{FG: "ansi-color-42", BG: "ansi-color-201", Reverse: &tr, Strikethrough: &tr}); err != nil {
		t.Fatalf("AddRule ansi256 error = %v", err)
	}
	if err := pal.AddRule("state open", StyleSpec{FG: "default", Reverse: &tr}); err != nil {
		t.Fatalf("AddRule default override error = %v", err)
	}
	if err := pal.AddRule("bad", StyleSpec{FG: "ansi-color-256"}); err == nil {
		t.Fatal("expected error for ansi-color-256")
	}

	styled := Styled{Pieces: []Piece{{Span: Span{Text: "hi", Labels: []string{"ansi256"}}}}}
	got := Render(styled, pal, RenderOptions{Color: true})
	want := "\x1b[7;9;38;5;42;48;5;201mhi\x1b[0m"
	if got != want {
		t.Fatalf("ansi256 + reverse + strikethrough = %q, want %q", got, want)
	}

	// "default" clears the default green foreground on "state open" while keeping reverse.
	openStyled := Styled{Pieces: []Piece{{Span: Span{Text: "open", Labels: []string{"state", "open"}}}}}
	gotOpen := Render(openStyled, pal, RenderOptions{Color: true})
	wantOpen := "\x1b[7mopen\x1b[0m"
	if gotOpen != wantOpen {
		t.Fatalf("default fg override = %q, want %q", gotOpen, wantOpen)
	}
}
