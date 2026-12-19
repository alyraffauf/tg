---
name: record-demo
description: Record the real tg CLI in Ghostty with live public Tangled data. Use to refresh the README demo, make a high-resolution GIF or MP4 of tg, or compare built-in tg themes.
---

# Record a tg demo

Run from the tg checkout root on Linux with Nix flakes and network access. Check that the checkout resolves to the public `aly.gg/tg` repository. The tour uses real issue, PR and pipeline identifiers from that repo. Inspect [the shot list](scripts/record.py) before shooting. If an example has gone stale, find another public one with `tg issue list`, `tg pr list` or `tg pr checks` and update the linked shots together. Keep commands read-only and safe to share.

## Capture

Choose a fresh destination outside the checkout. Run one of these commands.

```bash
take=$(mktemp -d)/take
nix run .#record-demo -- "$take"
```

For a comparison of six built-in themes, use this last line instead.

```bash
nix run .#record-demo -- "$take" --themes
```

The runner builds tg from the checkout using the repo's locked Nix inputs. Include any new source files in Git's view of the flake before recording. It runs anonymous tg in private fish and Ghostty sessions on a disposable headless Sway desktop. It captures real keystrokes and results with Grim, cutting network waits. Leave the user's desktop and config alone.

Keep the 1800×1408 desktop at 2×, the centered 830×636 window, client decorations, JetBrains Mono Medium, padding and wallpaper in [assets](assets/). Ghostty keeps its default colors. The tour uses tg's Catppuccin Mocha. For theme comparisons change tg's `--theme` on the same rows, with the command visible. Keep avatars on. Only the repo view disables graphics to avoid replaying the old embedded demo inside the recording.

## Inspect and deliver

- Open `demo.png` and `inline.png` in the take directory. These sheets come from the encoded GIFs. Check full-size frames under `frames/` for clipping, wrong data, missing portraits, duplicate prompts, and private information. Compare the opening frame with [the current demo](../../../assets/demo.gif). The original has a rounded native title bar. A square blue bar means the compositor took over decorations.
- Check that the README pages start at useful headings and show links and code. If the live README changed, adjust `scroll` in the shot list and retake. Positive lines count from the top of a fresh window, negative from the bottom. A failed command leaves `frames/error.png`. Inspect `desktop.log` for startup issues.
- Inspect `playback.png`. The runner checks the static and animated paths with the repo's Go renderer through a temporary test overlay, then plays the actual Kitty output in Ghostty. The middle should move and the last sample should match the first.
- For pacing edits, change `hold` in `timeline.json` (hundredths of a second). Keep the opening result the longest hold so it becomes the static poster. If inline playback exceeds the renderer budget, set `inline` to `false` on a redundant full-screen shot. Shorter holds do not reduce decoded pixel cost. Re-export this take with `nix run .#record-demo -- "$take" --render-only`. This replaces the exports in that directory without repeating live requests.
- Deliver the full `demo.gif`, smooth `demo.mp4`, or verified `inline.gif` as requested. Copy selected files to a lasting location. Only for a requested README update, use `inline.gif` as `assets/demo.gif`, check the alt text, and follow the repository verification steps. Keep raw takes and logs out of Git.
