"""Exercise the current tg README renderer, then show its output in Ghostty."""

import json
import os
import subprocess as sp
import time
from pathlib import Path

from desktop import desktop, wait_for
from PIL import Image, ImageChops
from render import contact_sheet


def verify(output, samples):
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
            'set -e; cd "$XDG_RUNTIME_DIR"; touch loaded; while [ ! -e ready ]; do sleep .05; done; cat playback; exec sleep infinity',
        ):
            screen = term.home / "screen.png"
            # Ignore the outer cursor and window decorations.
            region = (250, 310, 1020, 840)
            term.shot(screen)
            blank = Image.open(screen).crop(region)

            def first_paint():
                timestamp = time.monotonic()
                term.shot(screen)
                if ImageChops.difference(blank, Image.open(screen).crop(region)).getbbox():
                    return timestamp

            (term.home / "ready").touch()
            start = wait_for(first_paint, "Kitty playback")
            shots = []
            for delay in samples:
                time.sleep(max(0, start + delay - time.monotonic()))
                term.shot(screen)
                shots.append(Image.open(screen).convert("RGB"))
            contact_sheet(shots, output / "playback.png")
            center = [shot.crop(region) for shot in shots]
            if not any(ImageChops.difference(center[0], shot).getbbox() for shot in center[1:-1]):
                raise RuntimeError("No motion detected. Check playback.png and desktop.log")
            if ImageChops.difference(center[0], center[-1]).getbbox():
                raise RuntimeError("Opening frame did not repeat. Check playback.png")
