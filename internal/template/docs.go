package template

// DocEntry documents one function, method, or slot.
type DocEntry struct {
	Signature string
	Doc       string
}

// MethodGroup documents all methods on a single template type.
type MethodGroup struct {
	TypeName string
	Methods  []DocEntry
}

// FunctionDocs returns the reference list of built-in template functions.
func FunctionDocs() []DocEntry {
	return []DocEntry{
		{"if(condition, then, [else])", "`then` when the condition is true, otherwise `else`"},
		{"concat(content...)", "the same as `a ++ b ++ ...`"},
		{"separate(separator, content...)", "joins the non-empty contents with the separator"},
		{"join(separator, content...)", "joins all contents with the separator"},
		{"surround(prefix, suffix, content)", "wraps non-empty content in a prefix and a suffix"},
		{"coalesce(content...)", "the first non-empty content"},
		{"label(labels, content)", "adds color labels, separated by spaces, to the content"},
		{"color(color, content)", "colors the content with a hex color such as `#a855f7`"},
		{"background(color, content)", "sets a hex background color; the text turns black or white to stay readable"},
		{"hyperlink(url, content)", "makes the content a terminal hyperlink when interactive"},
		{"row(cell...)", "one table row; consecutive rows are aligned into columns, and the first column is never cut"},
		{"pad_start(width, content, [fill])", "pads on the left up to the width"},
		{"pad_end(width, content, [fill])", "pads on the right up to the width"},
		{"pad_centered(width, content, [fill])", "pads on both sides up to the width"},
		{"truncate_start(width, content, [ellipsis])", "cuts the start to fit the width"},
		{"truncate_end(width, content, [ellipsis])", "cuts the end to fit the width"},
		{"indent(prefix, content)", "puts the prefix before every non-empty line"},
		{"markdown(content)", "renders Markdown text with `md` color labels such as `md heading`, `md code` and `md link`"},
		{"markdown_inline(content)", "renders code, bold, italic and strikethrough in one line of Markdown"},
		{"stringify(content)", "the plain text of the content, without colors"},
		{"json(value)", "the value as JSON"},
	}
}

// MethodDocs returns the reference list of built-in methods grouped by type.
func MethodDocs() []MethodGroup {
	return []MethodGroup{
		{
			TypeName: "String",
			Methods: []DocEntry{
				{"len()", "number of characters"},
				{"contains(needle)", `substring test; also takes glob:"..", regex:"..", exact:".."`},
				{"starts_with(prefix)", "prefix test"},
				{"ends_with(suffix)", "suffix test"},
				{"first_line()", "the text up to the first newline"},
				{"lines()", "a List<String> of lines"},
				{"upper()", "upper case"},
				{"lower()", "lower case"},
				{"capitalize()", "the first letter in upper case"},
				{"trim()", "without leading and trailing whitespace"},
				{"substr(start, [end])", "characters from start to end; negative counts from the end"},
				{"replace(from, to)", "replaces every occurrence of `from`"},
			},
		},
		{
			TypeName: "Timestamp",
			Methods: []DocEntry{
				{"ago()", "relative time, such as `3 days ago`"},
				{"date()", "local date as YYYY-MM-DD"},
				{"format(format)", `local time in strftime format, such as "%Y-%m-%d %H:%M"`},
				{"unix()", "seconds since 1970"},
			},
		},
		{
			TypeName: "CommitId",
			Methods: []DocEntry{
				{"normal_hex()", "the full hash, in hex; a CommitId shows this by default"},
				{"short([len])", "the first len characters, 12 by default"},
				{"shortest([min_len])", "the shortest prefix that is unique among the ids shown, padded to min_len"},
			},
		},
		{
			TypeName: "ShortestIdPrefix",
			Methods: []DocEntry{
				{"prefix()", "the unique part; prints with the label `prefix`"},
				{"rest()", "the characters after the prefix; prints with the label `rest`"},
				{"upper()", "the same prefix in upper case"},
				{"lower()", "the same prefix in lower case"},
			},
		},
		{
			TypeName: "List",
			Methods: []DocEntry{
				{"len()", "number of items"},
				{"first()", "the first item"},
				{"take(n)", "the first n items"},
				{"skip(n)", "all items after the first n"},
				{"join(separator)", "renders the items with a separator"},
				{"map(|item| ...)", "a list of the lambda's results"},
				{"filter(|item| ...)", "the items for which the lambda is true"},
				{"any(|item| ...)", "true if the lambda is true for some item"},
				{"all(|item| ...)", "true if the lambda is true for every item"},
			},
		},
	}
}
