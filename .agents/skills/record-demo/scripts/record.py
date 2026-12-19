"""Shoot the README tour or a comparison of tg's built-in themes."""

import argparse
import json
from pathlib import Path

from desktop import desktop
from render import render
from verify import verify


def capture(output, themes):
    frames = output / "frames"
    frames.mkdir()
    timeline = []

    def scene(
        name,
        hold,
        command=None,
        *,
        theme=None,
        append=False,
        type_command=True,
        scroll=None,
        inline=True,
    ):
        typed = []
        if command:
            if themes and theme:
                command += f" --theme '{theme}'"
            typed = term.execute(command, frames, clear=not append, typing=type_command)
        if scroll is not None:
            term.scroll(scroll)
        term.shot(frames / f"{name}.png")
        timeline.append(
            {"name": name, "hold": hold, "typing": [p.name for p in typed], "inline": inline}
        )

    with desktop(output) as term:
        with term.window():
            issues = "tg issue list --limit 14"
            scene("issues", 185, issues, theme="catppuccin-mocha", type_command=False)
            if themes:
                scene("dracula", 103, issues, theme="dracula", type_command=False)
                scene("gruvbox", 115, issues, theme="gruvbox-dark-medium", type_command=False)
            scene("issue", 82, "tg issue view 122", theme="tokyo-night-dark")
            scene(
                "json",
                145,
                "tg issue view 122 --json | jq '{title, state, author, createdAt}'",
                append=True,
            )
            scene("pulls", 85, "tg pr list --limit 5 --columns rkey,state,title,updated", theme="nord")
            scene("checks", 124, "tg pr checks 163", theme="nord", append=True)
            scene("pipeline", 135, "tg pipeline view 3n4xuoaufcs22", theme="rose-pine", append=True)
            activity = "tg actor activity aly.gg --months 12"
            scene("activity", 130, activity, theme="dracula")
            if themes:
                scene(
                    "activity-green",
                    96,
                    activity,
                    theme="gruvbox-dark-medium",
                    type_command=False,
                    inline=False,
                )
                scene(
                    "activity-blue",
                    105,
                    activity,
                    theme="catppuccin-mocha",
                    type_command=False,
                    inline=False,
                )
        with term.window():
            scene(
                "repo",
                145,
                "tg repo view aly.gg/tg --graphics none",
                theme="catppuccin-mocha",
                type_command=False,
                scroll=0,
            )
            scene("install", 155, scroll=48, inline=not themes)
            scene("docs", 170, scroll=-4)
    (output / "timeline.json").write_text(json.dumps(timeline, indent=2))


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("output", type=Path)
    mode = parser.add_mutually_exclusive_group()
    mode.add_argument("--themes", action="store_true", help="compare built-in tg themes")
    mode.add_argument(
        "--render-only",
        action="store_true",
        help="re-export an existing take after editing timeline.json",
    )
    args = parser.parse_args()
    output = args.output.resolve()
    if not args.render_only:
        output.mkdir(parents=True, mode=0o700)
        capture(output, args.themes)
    samples = render(output)
    verify(output, samples)
    print(f"Review {output}/demo.png, inline.png and playback.png")


if __name__ == "__main__":
    main()
