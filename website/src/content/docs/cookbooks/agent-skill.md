---
title: Agent skill
description: Print or materialize the version-matched tg agent skill for coding agents.
---

`tg` bundles its agent skill (`SKILL.md`) inside the binary so coding agents always
get instructions matching the installed version of `tg`.

## Print the skill

Print the raw `SKILL.md` document to stdout:

```bash
tg skill show
```

Pass `--json` for structured output containing `name`, `version`, and `content`:

```bash
tg skill show --json
```

## Materialize the skill on disk

Write the current version's `SKILL.md` to `$XDG_DATA_HOME/tg/skills/tg/SKILL.md`
(default `~/.local/share/tg/skills/tg/SKILL.md`) and print its path:

```bash
tg skill path
```

Each invocation refreshes the file on disk (replacing it atomically on Unix)
with the skill bundled in the running `tg` binary. Point your agent harness at
the printed path, or symlink either the file or its `tg` parent directory into
your agent's skills directory:

```bash
# Link the tg skill directory into an agent skills folder
skill_path="$(tg skill path)" &&
  mkdir -p ~/.claude/skills &&
  ln -sfn "$(dirname "$skill_path")" ~/.claude/skills/tg
```

Re-run `tg skill path` after upgrading `tg` so linked harnesses pick up the new
skill automatically. Pass `--json` to read `name`, `version`, and `path` as JSON.
