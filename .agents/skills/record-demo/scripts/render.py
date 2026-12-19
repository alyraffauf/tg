"""Encode actual desktop frames at native resolution. Durations are centiseconds."""

import io
import json
import os
import subprocess as sp

from PIL import GifImagePlugin, Image, ImageChops


def sequence(scenes, mode):
    for scene in scenes:
        name = scene["name"]
        if mode == "inline" and not scene["inline"]:
            continue
        keys = scene["typing"]
        if mode == "inline" and name not in ("json", "checks", "pipeline"):
            keys = []
        # Thin the typing, keeping the exact command just before Return.
        if keys:
            count = min(len(keys), {"inline": 3, "demo": 5, "video": len(keys)}[mode])
            for pos in range(1, count + 1):
                delay = 17 if pos == count else {"inline": 9, "demo": 5, "video": 4}[mode]
                yield keys[len(keys) * pos // count - 1], delay
        yield name + ".png", scene["hold"]


def palette(patch):
    if patch.width * patch.height < 100_000:
        return patch.quantize(256)
    png = io.BytesIO()
    patch.save(png, format="PNG", compress_level=1)
    data = sp.check_output(
        ["pngquant", "--speed", "1", "--floyd=.83", "-"],
        input=png.getvalue(),
        env=dict(os.environ, RAYON_NUM_THREADS="4"),
    )
    return Image.open(io.BytesIO(data))


def gif(output, mode, scenes):
    # Compute deltas BEFORE quantization so palette drift never invalidates the wallpaper.
    frames = []
    stills = set()
    scene_files = {scene["name"] + ".png" for scene in scenes}
    previous = None
    pixels = 0
    header = []
    for name, hold in sequence(scenes, mode):
        image = Image.open(output / "frames" / name).convert("RGB")
        if image.size != (1800, 1408):
            raise ValueError(f"Unexpected desktop size {image.size} in {name}")
        box = ImageChops.difference(previous, image).getbbox() if previous else (0, 0, *image.size)
        if name in scene_files:
            # Identical consecutive images share a GIF frame.
            stills.add(len(frames) if box else len(frames) - 1)
        if not box and frames:
            frames[-1][2] += hold
            continue
        previous = image
        patch = palette(image.crop(box))
        patch.load()
        pixels += patch.width * patch.height
        if not frames:
            header, _ = GifImagePlugin.getheader(patch, info={"loop": 0, "optimize": False})
        frames.append([patch, box[:2], hold])
    path = output / f"{mode}.gif"
    with path.open("wb") as out:
        out.writelines(header)
        for i, (patch, offset, hold) in enumerate(frames):
            out.writelines(
                GifImagePlugin.getdata(
                    patch, offset=offset, duration=hold * 10, disposal=1, include_color_table=i > 0
                )
            )
        out.write(b";")
    seconds = sum(frame[2] for frame in frames) / 100
    print(
        f"{path}  {seconds:.2f}s  {len(frames)} frames  {pixels:,} pixels  {path.stat().st_size:,} bytes",
        flush=True,
    )
    # Sample each result halfway through its actual hold, regardless of typing speed.
    images = []
    samples = []
    elapsed = 0
    with Image.open(path) as result:
        for i in range(result.n_frames):
            result.seek(i)
            # Match frameDelay in cmd/internal/termui/readme/animation.go.
            milliseconds = result.info.get("duration", 0)
            duration = (100 if milliseconds < 20 else milliseconds) / 1000
            if i in stills:
                images.append(result.convert("RGB"))
                samples.append(elapsed + duration / 2)
            elapsed += duration
    contact_sheet(images, path.with_suffix(".png"))
    if len(samples) > 5:
        samples = [samples[round(i * (len(samples) - 1) / 4)] for i in range(5)]
    return [*samples, elapsed + samples[0]]


def contact_sheet(images, path):
    sheet = Image.new("RGB", (3 * 450, ((len(images) + 2) // 3) * 352))
    for i, image in enumerate(images):
        sheet.paste(image.resize((450, 352), Image.Resampling.LANCZOS), (450 * (i % 3), 352 * (i // 3)))
    sheet.save(path)


def render(output):
    scenes = json.loads((output / "timeline.json").read_text())
    gif(output, "demo", scenes)
    samples = gif(output, "inline", scenes)
    # Use relative paths and ffmpeg's safe concat mode.
    with (output / "video.ffconcat").open("w") as stream:
        for name, hold in sequence(scenes, "video"):
            stream.write(f"file frames/{name}\nduration {hold / 100:.2f}\n")
        stream.write(f"file frames/{name}\n")
    sp.run(
        [
            "ffmpeg",
            "-nostdin",
            "-v",
            "error",
            "-y",
            "-f",
            "concat",
            "-i",
            "video.ffconcat",
            "-vf",
            "fps=30",
            "-c:v",
            "libx264",
            "-threads",
            "4",
            "-preset",
            "fast",
            "-crf",
            "11",
            "-pix_fmt",
            "yuv420p",
            "-movflags",
            "+faststart",
            "demo.mp4",
        ],
        cwd=output,
        check=True,
    )
    return samples
