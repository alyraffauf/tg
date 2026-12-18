"""Subprocess fixture. Never connects to Tangled."""

import json
import os
import socket
import subprocess
import sys
import threading
from pathlib import Path

scenario_path = Path(os.environ["TGMCP_TEST_SCENARIO"])
scenario = json.loads(scenario_path.read_text())
child = None
if scenario["spawn_child"]:
    child = subprocess.Popen(
        [sys.executable, "-c", "import threading; threading.Event().wait()"]
    )
request = {
    "arguments": sys.argv[1:],
    "cwd": os.getcwd(),
    "stdin": sys.stdin.read(),
    "pid": os.getpid(),
    "child_pid": child.pid if child else None,
    "env": {
        key: os.environ.get(key)
        for key in (
            "TG_COLOR",
            "TG_UI_COLOR",
            "TG_HYPERLINKS",
            "TG_UI_HYPERLINKS",
            "TG_GRAPHICS",
            "TG_UI_GRAPHICS",
            "TG_INTERACTIVE",
            "TG_PAGER",
            "TG_DIFF_PAGER",
        )
    },
}
with scenario_path.with_suffix(".requests").open("a") as output:
    output.write(json.dumps(request) + "\n")
if scenario["stall"]:
    with socket.create_connection(("127.0.0.1", int(os.environ["TGMCP_TEST_READY"]))):
        pass
sys.stdout.write(scenario["stdout"])
sys.stdout.flush()
sys.stderr.write(scenario["stderr"])
sys.stderr.flush()
if scenario["stall"]:
    threading.Event().wait()
sys.exit(scenario["exit_code"])
