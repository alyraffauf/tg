---
title: Output Templates & Aliases
description: Custom output expressions, named templates, aliases, colors, and template discovery.
---

`tg` supports custom output formatting with `-T` / `--template` (or `ui.template` in `config.toml`), alongside `--json` and `--markdown`.

Use `tg config templates` at any time to inspect available template slots, built-in and configured named templates, `[template-aliases]`, object types and fields, functions, methods, and operators:

```bash
tg config templates
tg config templates --markdown
tg config templates --json
```

## Choosing a format

Pass `-T` / `--template` to data and mutation commands (utility commands such as `browse`, `completion`, and `man` do not produce templated records):

- `-T default` — default terminal output (or your `[templates.default]` overrides)
- `-T json` — canonical JSON output (same as `--json`)
- `-T markdown` — raw Markdown output (same as `--markdown`, or your `[templates.markdown]` overrides)
- `-T <name>` — a named template defined under `[templates.<name>]` in `config.toml`
- `-T '<expression>'` — an inline template expression evaluated for each item (or the single returned object)

`--json` and `--markdown` remain available on every command and always take precedence over `ui.template` in `config.toml`, so scripts and MCP callers continue receiving canonical JSON or Markdown even when you configure a default human template. Passing `--template` explicitly alongside `--json` or `--markdown` is an error.

## Inline expressions

Fields of `self` are available directly as keywords, so `title` is shorthand for `self.title()`.

```bash
# Tab-separated issue list
tg issue list -T 'id ++ "\t" ++ state ++ "\t" ++ title ++ "\t" ++ author'

# Aligned columns with truncation and relative timestamps
tg pr list -T 'row(id, state, truncate_end(40, title, "…"), source_branch, created.ago())'

# Inspect CI pipelines with shortest unique commit prefixes
tg pipeline list -T 'row(id, commit.shortest(8), status, passed ++ "/" ++ total, created.date())'

# Filter and format labels with lambdas and pattern matching
tg issue list -T 'id ++ " " ++ labels.filter(|l| l.name().contains(glob:"area:*")).map(|l| l.name()).join(", ")'

# Inline expressions also work on other commands via JSON field reflection
tg actor profile aly.codes -T 'handle ++ " (" ++ did ++ ")"'
```

When a custom expression in `tg issue view`, `tg pr view`, or `tg repo view` references `comments`, `pipelines`, or `readme`, `tg` automatically fetches that data even if `-c` / `--checks` was not passed.

## Named templates

Define reusable named templates under `[templates.<name>]` in `$XDG_CONFIG_HOME/tg/config.toml` (or `~/.config/tg/config.toml`). Named templates inherit any slots or display templates they do not override from `default`.

```toml
[ui]
template = "compact"

[templates.compact]
color = true
id = '"#" ++ self'
timestamp = 'self.date()'
ticket_list_header = '"Showing " ++ count ++ " " ++ kind ++ "\n"'
ticket_list = 'row(id, state, title, truncate_end(14, author, "…"), created)'
```

Then run:

```bash
tg issue list -T compact
tg pr list -T compact
```

Set `color = false` inside `[templates.<name>]` to disable ANSI color escapes and terminal hyperlinks for that format. Redefining `[templates.json]` is disallowed so JSON output stays canonical.

## Template aliases

Define zero-argument symbol aliases or parameterized function aliases under `[template-aliases]`:

```toml
[template-aliases]
short_id = 'id.key().substr(0, 7)'
'badge(s)' = '"[" ++ s ++ "]"'
'ticket_row(t)' = 'row(t.id(), badge(t.state()), t.title())'
```

Built-in aliases are always available (and can be overridden):

- `dim(content)` — `label("punct", content)`
- `heading(content)` — `label("heading", content)`
- `field(name, value)` — `row(dim(name), value)`
- `link(url)` — `hyperlink(url, url)`
- `chip(text)` — `label("chip", " " ++ text ++ " ")`

## Color labels

Attach semantic labels with `label("name", content)` and style them under `[colors]` (colors and OSC-8 hyperlinks are automatically suppressed when stdout is piped or `NO_COLOR` is set). When a Base16 theme is active (`ui.theme`, `--theme`, or `[base16]`), the default template palette derives from that scheme and `[colors]` entries may also reference `base00`–`base0F` tokens:

```toml
[colors]
id = "cyan"
"state open" = { fg = "green", bold = true }
"state closed" = "red"
heading = { fg = "#a855f7", bold = true }
```
