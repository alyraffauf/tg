---
title: Images and videos in issues, PRs, and comments
description: Attach images and MP4 videos or upload local Markdown images automatically.
---

`tg` supports media in issue and pull request bodies, edits, comments, and
replies in two ways: explicit `--attach` (`-a`) flags for images and MP4 videos,
and automatic upload of local Markdown images.

## Explicit attachments (`--attach` / `-a`)

Repeat `-a` / `--attach` on `issue create`, `issue edit`, `issue comment`,
`pr create`, `pr edit`, `pr comment` (including threaded replies with
`--reply-to`), or `comment edit` to attach local images or MP4 videos:

```bash
tg issue create "Mobile layout breaks" -b "Repro recording below:" -a screenshots/mobile.png -a repro.mp4
tg issue edit 3m2zq4c6pmk2a -a after-fix.png
tg pr create --title "Fix mobile layout" -a before.png -a after.png
tg pr edit 3m2zq4c6pmk2a -a demo.mp4
tg issue comment 3m2zq4c6pmk2a --reply-to 3m2zq4c6pmk2b -a verified.mp4
tg comment edit 3m2zq4c6pmk2c -a demo.mp4
```

You can place attached files at an exact position in your Markdown body with
`![alt](file)`:

```bash
tg issue comment 3m2zq4c6pmk2a \
  -b "Before: ![Broken menu](before.png) Demo: ![Walkthrough](demo.mp4)" \
  -a before.png -a demo.mp4
```

- Referenced images keep their placement, alt text, and optional title with the
  hosted blob URL built from `--web-url` (defaulting to `https://tangled.org`).
- Referenced MP4 videos are replaced with an inline `<video src="..." controls></video>` player.
- Attachments not referenced in the body are appended at the end, separated by
  blank lines (using the filename as alt text for images and `<video ... controls></video>`
  for MP4 videos).
- When editing with `-a` and without `--body`, `tg` keeps the existing body and
  any existing blobs still referenced in it, appending the new attachments.

## Automatic Markdown images

Local images written directly in a Markdown body upload automatically without
passing `--attach`:

```markdown
The layout breaks after signing in.

![Broken mobile layout](./screenshots/mobile.png)

The desktop layout still works.
```

```bash
tg issue create "Mobile layout breaks" --body-file report.md
tg pr create --title "Fix mobile layout" --body-file report.md
tg issue comment 3m2zq4c6pmk2a --body-file comment.md
tg comment edit 3m2zq4c6pmk2c --body-file comment.md
```

Relative image paths resolve from the Markdown file's directory when using
`--body-file`, or from the current directory when using `--body` or `$EDITOR`.
Absolute paths also work. For paths containing spaces, use angle brackets such
as `![Layout](<screenshots/mobile layout.png>)`. Pull request bodies populated
from a commit message with `--fill` are not scanned for local images; pass
`--attach` to append explicit attachments, or pass `--body` / `--body-file` to
upload local Markdown images alongside `--fill`.

Reference-style Markdown images also work. Remote URLs, code spans, fenced code
blocks, and HTML `<img>` tags are left unchanged. MP4 videos require `--attach`.

## Validation and limits

`tg` validates every local media file before uploading any blobs or writing any
records:

- Images (`image/*`): at most 1,000,000 bytes each.
- MP4 videos (`video/mp4`): at most 5,000,000 bytes each.

Repeated references or duplicate attachments pointing to the same file upload
once. Source files are never modified, and if creation, editing, or commenting
fails in the `$EDITOR` workflow, `tg` retains the draft and prints its path.
