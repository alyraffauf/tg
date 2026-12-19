"""Run Sway and Ghostty on a disposable Wayland display."""

import json
import os
import shutil
import signal
import subprocess as sp
import time
from contextlib import contextmanager
from pathlib import Path
from tempfile import TemporaryDirectory

ASSETS = Path(__file__).resolve().parents[1] / "assets"


def wait_for(probe, description, timeout=10):
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        if value := probe():
            return value
        time.sleep(0.05)
    raise TimeoutError(f"Waiting for {description}. See desktop.log")


@contextmanager
def session(command, env, log):
    with sp.Popen(
        ["dbus-run-session", "--", *command],
        env=env,
        stdout=log,
        stderr=sp.STDOUT,
        start_new_session=True,
    ) as process:
        try:
            yield
        finally:
            if process.poll() is None:
                os.killpg(process.pid, signal.SIGTERM)
                try:
                    process.wait(timeout=3)
                except sp.TimeoutExpired:
                    os.killpg(process.pid, signal.SIGKILL)


@contextmanager
def desktop(output):
    # Do not inherit a display, account, user config, or a running Ghostty instance.
    with TemporaryDirectory(prefix="tg-demo-") as tmp, (output / "desktop.log").open("a") as log:
        home = Path(tmp)
        env = {
            k: os.environ[k]
            for k in (
                "PATH",
                "XDG_DATA_DIRS",
                "LANG",
                "TZ",
                "SSL_CERT_FILE",
                "NIX_SSL_CERT_FILE",
                "LOCALE_ARCHIVE",
                "LIBGL_DRIVERS_PATH",
            )
            if k in os.environ
        }
        env.update(
            DEMO_PATH=env["PATH"],
            HOME=tmp,
            XDG_CONFIG_HOME=tmp,
            XDG_RUNTIME_DIR=tmp,
            WLR_BACKENDS="headless",
            WLR_RENDERER="pixman",
            WLR_LIBINPUT_NO_DEVICES="1",
            GDK_BACKEND="wayland",
            GSK_RENDERER="gl",
            GTK_A11Y="none",
            LIBGL_ALWAYS_SOFTWARE="1",
            TG_THEME="catppuccin-mocha",
            TG_ANONYMOUS="true",
            TG_PAGER="false",
            TG_GRAPHICS="auto",
        )
        (home / "fontconfig").mkdir()
        (home / "fontconfig/fonts.conf").write_text(
            f"<fontconfig><dir>{os.environ['DEMO_FONT']}</dir></fontconfig>"
        )
        (home / "fish").mkdir()
        shutil.copy(ASSETS / "config.fish", home / "fish")
        shutil.copy(ASSETS / "sway.conf", home)
        sp.run(["rsvg-convert", ASSETS / "wallpaper.svg", "-o", home / "wallpaper.png"], check=True)
        with session(["sway", "--unsupported-gpu", "-c", home / "sway.conf"], env, log):
            for key, pattern in (("SWAYSOCK", "sway-ipc*.sock"), ("WAYLAND_DISPLAY", "wayland-*")):
                socket = wait_for(
                    lambda pattern=pattern: next(
                        (p for p in home.glob(pattern) if p.is_socket()), None
                    ),
                    key,
                )
                env[key] = str(socket) if key == "SWAYSOCK" else socket.name
            yield Terminal(home, env, log)


class Terminal:
    def __init__(self, home, env, log):
        self.home, self.env, self.log = home, env, log
        self.results = home / "results"

    @contextmanager
    def window(self, *program):
        self.results.unlink(missing_ok=True)
        ghostty = [
            "ghostty",
            "--config-default-files=false",
            f"--config-file={ASSETS}/ghostty.conf",
            "-e",
        ]
        with session([*ghostty, *(program or ("fish", "--private"))], self.env, self.log):
            if program:
                wait_for((self.home / "loaded").exists, "playback window")
            else:
                wait_for(self.results.exists, "fish prompt")
                actual = (self.home / "executable").read_text().strip()
                if actual != shutil.which("tg"):
                    raise RuntimeError(f"Expected {shutil.which('tg')}, fish found {actual}")

            size = (888, 682) if program else (830, 636)

            def resize():
                width, height = size
                command = f'[app_id="com.mitchellh.ghostty"] resize set {width} {height}, move position center'
                sp.run(["swaymsg", command], check=False, stdout=sp.DEVNULL, env=self.env)
                # GTK can restore its initial size after Sway accepts the request.
                time.sleep(0.5)
                tree = sp.check_output(["swaymsg", "-rt", "get_tree"], env=self.env)
                rect = sp.check_output(
                    ["jq", "-c", '.. | objects | select(.app_id == "com.mitchellh.ghostty") | .rect'],
                    input=tree,
                    env=self.env,
                )
                if not rect:
                    return False
                bounds = json.loads(rect)
                return (bounds["width"], bounds["height"]) == size

            wait_for(resize, "Ghostty window")
            yield

    def keys(self, *args):
        sp.run(["wtype", "-s", "140", *args, "-s", "200"], env=self.env, check=True, timeout=10)

    def shot(self, path):
        sp.run(["grim", path], env=self.env, check=True, timeout=10)

    def execute(self, command, frames, *, clear=True, typing=True):
        print(command, flush=True)
        count = len(self.results.read_text().splitlines())
        # Record actual keystrokes. Keep the last complete command visible before Return.
        typed = []

        def capture_typing():
            path = frames / f"type-{count}-{len(typed)}.png"
            self.shot(path)
            typed.append(path)

        with sp.Popen(
            ["wtype", "-s", "180", "-d", "35" if typing else "2", command, "-s", "200"], env=self.env
        ) as process:
            if typing:
                time.sleep(0.32)
                while process.poll() is None:
                    capture_typing()
                    time.sleep(0.08)
            if process.wait(timeout=10):
                raise RuntimeError("wtype failed")
        if typing:
            capture_typing()
        if clear and count:
            self.keys("-M", "ctrl", "-k", "l", "-m", "ctrl")
        self.keys("-k", "Return")
        statuses = wait_for(lambda: self.results.read_text().splitlines()[count:], command, timeout=45)
        if statuses[0].split() != ["0"] * len(command.split("|")):
            self.shot(frames / "error.png")
            raise RuntimeError(f"Command failed. See {frames / 'error.png'}")
        time.sleep(0.45)
        return typed

    def scroll(self, lines):
        # Anchor README pages to the start or end of a fresh window's scrollback.
        anchor = "Home" if lines >= 0 else "End"
        args = f"-M shift -k {anchor} -m shift -s 150 -M ctrl -M alt".split()
        tens, ones = divmod(abs(lines), 10)
        for key in ("n" if lines >= 0 else "p") * tens + ("j" if lines >= 0 else "k") * ones:
            args.extend(["-k", key, "-s", "35"])
        self.keys(*args, "-m", "alt", "-m", "ctrl")
