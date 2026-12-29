"""Check direct Codex startup and shutdown using the built Yobo service.

Requires an installed, authenticated Codex CLI. Only calls model/list; no inference.
This checks idle Codex's stdio disconnect handling, not arbitrary shell descendants.
"""
import json
import os
import pathlib
import select
import shutil
import signal
import sqlite3
import subprocess
import tempfile
import time
import urllib.request


binary = pathlib.Path(os.environ.get("YOBO_TEST_SERVER", pathlib.Path(__file__).resolve().parents[2] / "dist/yobo-server"))
codex = os.environ.get("YOBO_TEST_CODEX_PATH") or shutil.which("codex")
assert codex and os.access(codex, os.X_OK), "an installed Codex executable is required"


def seed_runtime_paths(directory):
    # New starts discovery immediately. Explicit absent paths keep this catalog
    # check from automatically downloading unrelated runtimes.
    state = {
        "bots": [{"id": "probe", "name": "Probe", "engine": "codex"}],
        "conversations": [], "messages": [], "runs": [], "approvals": [],
        "tools": [], "files": [],
        "settings": {
            "workdir": str(pathlib.Path(directory) / "workspace"),
            "theme": "system", "language": "en", "defaultEngine": "codex",
            "codexPath": str(pathlib.Path(codex).resolve()),
            "deepseekPath": str(pathlib.Path(directory) / "unselected-deepseek"),
            "qoderPath": str(pathlib.Path(directory) / "unselected-qoder"),
            "antigravityPath": str(pathlib.Path(directory) / "unselected-antigravity"),
        },
    }
    with sqlite3.connect(pathlib.Path(directory) / "yobo.sqlite") as database:
        database.execute("CREATE TABLE state (id INTEGER PRIMARY KEY CHECK(id=1), body TEXT NOT NULL)")
        database.execute("INSERT INTO state(id,body) VALUES(1,?)", (json.dumps(state),))


def processes():
    rows = subprocess.check_output(
        ["ps", "-axo", "pid=,ppid=,pgid=,stat=,command="], text=True
    ).splitlines()
    return [row.strip().split(None, 4) for row in rows if row.strip()]


def group_alive(pgid):
    return any(int(row[2]) == pgid and not row[3].startswith("Z") for row in processes())


def check(exit_signal):
    with tempfile.TemporaryDirectory(prefix="yobo-direct-process-") as directory:
        seed_runtime_paths(directory)
        with tempfile.TemporaryFile(mode="w+") as stderr:
            service = subprocess.Popen(
                [str(binary), "--data-dir", directory],
                stdout=subprocess.PIPE,
                stderr=stderr,
                text=True,
            )
            pgid = None
            try:
                assert select.select([service.stdout], [], [], 10)[0], "service startup timed out"
                endpoint = json.loads(service.stdout.readline())

                def get(path):
                    request = urllib.request.Request(
                        endpoint["url"] + path,
                        headers={"Authorization": "Bearer " + endpoint["token"]},
                    )
                    with urllib.request.urlopen(request, timeout=35) as response:
                        return json.load(response)

                deadline = time.monotonic() + 30
                while True:
                    runtime = next(
                        (r for r in get("/v1/state")["runtimes"] if r["engine"] == "codex"),
                        None,
                    )
                    if runtime and runtime["status"] == "ready":
                        break
                    assert time.monotonic() < deadline, "authenticated Codex is required"
                    time.sleep(0.1)

                get("/v1/runtimes/codex/models")
                children = [row for row in processes() if int(row[1]) == service.pid]
                engines = [row for row in children if "app-server" in row[4]]
                assert len(engines) == 1, "expected one direct app-server child"
                engine = engines[0]
                pgid = int(engine[2])
                assert pgid == int(engine[0]), "engine must own its process group"
                assert not any("--supervise" in row[4] for row in children), "unexpected wrapper"

                # Catalog reads must also reuse the same direct child.
                get("/v1/runtimes/codex/models")
                current = [row[0] for row in processes() if int(row[1]) == service.pid and "app-server" in row[4]]
                assert current == [engine[0]], "catalog query replaced or duplicated app-server"

                service.send_signal(exit_signal)
                service.wait(timeout=10)
                deadline = time.monotonic() + 10
                while group_alive(pgid) and time.monotonic() < deadline:
                    time.sleep(0.1)
                assert not group_alive(pgid), "Codex remained alive after service exit"
                print(f"Direct Codex child, shared connection, {exit_signal.name} cleanup: passed")
            finally:
                if service.poll() is None:
                    service.kill()
                service.wait(timeout=10)
                service.stdout.close()
                if pgid is not None and group_alive(pgid):
                    try:
                        os.killpg(pgid, signal.SIGKILL)
                    except ProcessLookupError:
                        pass


for exit_signal in (signal.SIGTERM, signal.SIGKILL):
    check(exit_signal)
