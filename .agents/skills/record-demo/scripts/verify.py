"""Exercise the current tg README renderer, then show its output in Ghostty."""

import json
import os
import subprocess as sp
import time
from pathlib import Path

from desktop import desktop, wait_for
from PIL import Image, ImageChops
from render import contact_sheet


def verify(output, seconds):
    with desktop(output) as term:
        package = Path("cmd/internal/termui/readme").resolve()
        test = Path(__file__).with_name("preview_test.go")
        overlay = term.home / "overlay.json"
        overlay.write_text(json.dumps({"Replace": {str(package / test.name): str(test)}}))
        playback = term.home / "playback"
        sp.run(
            [
                "go",
                "test",
                "-count=1",
                f"-overlay={overlay}",
                "-run",
                "^TestRecordedDemo$",
                "./cmd/internal/termui/readme",
            ],
            check=True,
            env=dict(
                os.environ,
                CGO_ENABLED="0",
                DEMO_GIF=str(output / "inline.gif"),
                DEMO_PLAYBACK=str(playback),
            ),
        )
        # The new window must have its final dimensions when Kitty receives the grid.
        with term.window(
            "sh",
            "-c",
            'set -e; cd "$XDG_RUNTIME_DIR"; touch loaded; while [ ! -e ready ]; do sleep .05; done; cat playback && touch started && sleep 120',
        ):
            (term.home / "ready").touch()
            wait_for((term.home / "started").exists, "Kitty playback")
            start = time.monotonic()
            shots = []
            for delay in [
                0.7,
                seconds * 0.25,
                seconds * 0.5,
                seconds * 0.75,
                seconds - 0.7,
                seconds + 0.7,
            ]:
                time.sleep(max(0, start + delay - time.monotonic()))
                screen = term.home / "screen.png"
                term.shot(screen)
                shots.append(Image.open(screen).convert("RGB"))
            contact_sheet(shots, output / "playback.png")
            # Ignore the outer cursor and window decorations.
            center = [shot.crop((250, 310, 1020, 840)) for shot in shots]
            if not ImageChops.difference(center[0], center[2]).getbbox():
                raise RuntimeError("No motion detected. Check playback.png and desktop.log")
            if ImageChops.difference(center[0], center[-1]).getbbox():
                raise RuntimeError("Opening frame did not repeat. Check playback.png")
