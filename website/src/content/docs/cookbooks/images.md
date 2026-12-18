---
title: Images in issues and pull requests
description: Upload local images from Markdown body files or editor drafts.
---

Write images directly in your Markdown body:

```markdown
The layout breaks after signing in.

![Broken mobile layout](./screenshots/mobile.png)

The desktop layout still works.
```

Pass that file to either creation command:

```bash
tg issue create "Mobile layout breaks" --body-file report.md
tg pr create --title "Fix mobile layout" --body-file report.md
```

Relative image paths resolve from the Markdown file's directory. When using
`--body` or writing in `$EDITOR`, they resolve from the directory where you
invoked `tg`. Absolute paths also work. For paths containing spaces, use angle
brackets, such as `![Layout](<screenshots/mobile layout.png>)`. Pull request
bodies populated from a commit message with `--fill` are not scanned for local
images; pass `--body` or `--body-file` to upload local images alongside `--fill`.

`tg` validates every local image before uploading. Each image must be at most
1,000,000 bytes. Images upload to the target repository's knot, and `tg` replaces
the local references with hosted URLs built from `--web-url` (defaulting to
`https://tangled.org`) while preserving their placement, alt text, and titles.
Repeated references to the same file upload once.

Reference-style Markdown images also work. Remote URLs, code examples, and HTML
`<img>` tags are left unchanged. The source Markdown file is never rewritten.
If creation fails in the editor workflow, `tg` retains the original draft and
prints its location.
