"""Real native shell + SIGKILL recovery, using an isolated temporary directory.

Select YOBO_TEST_ENGINE=codex|deepseek|qoder|antigravity and optional *_PATH / *_MODEL.
Credentials and user configuration are neither printed nor changed.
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
import urllib.error
import urllib.request
import uuid

engine = os.environ.get("YOBO_TEST_ENGINE", "codex")
executables = {"codex": "codex", "deepseek": "dsh", "qoder": "qodercli", "antigravity": "agy"}
assert engine in executables
executable = os.environ.get("YOBO_TEST_" + engine.upper() + "_PATH") or shutil.which(
    executables[engine]
)
assert executable, "selected runtime is not installed"
model = os.environ.get("YOBO_TEST_" + engine.upper() + "_MODEL", "")
binary = pathlib.Path(os.environ.get(
    "YOBO_TEST_SERVER", pathlib.Path(__file__).resolve().parents[2] / "dist/yobo-server"
))


def process_rows():
    return [
        line.strip().split(None, 3)
        for line in subprocess.check_output(
            ["ps", "-axo", "pid=,ppid=,pgid=,command="], text=True
        ).splitlines() if line.strip()
    ]


with tempfile.TemporaryDirectory(prefix="yobo-routine-crash-") as directory, tempfile.TemporaryFile(mode="w+") as stderr:
    workdir = str(pathlib.Path(directory) / "workspace")
    settings = dict(workdir=workdir, theme="light", language="en", defaultEngine=engine)
    for name in executables:
        settings[name + "Path"] = executable if name == engine else directory + "/absent-" + name
    once_at = time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime(time.time() + 40))
    initial = dict(
        bots=[dict(id="probe", name="Crash probe", engine=engine, model=model)],
        conversations=[dict(id="probe-chat", botId="probe", workdir=workdir)],
        routines=[dict(id="probe-routine", botId="probe", conversationId="probe-chat",
                       name="Crash recovery probe", workdir=workdir, enabled=False,
                       stateVersion=1, revision=1, scheduleRevision=1, deliveryPolicy="always",
                       schedule=dict(kind="once", timeZone="UTC", onceAt=once_at),
                       instructions="Use your native shell tool, not Yobo run_command, to run exactly: sleep 15; printf old-run > after-crash.txt . Do not retry. This harmless command is a lifecycle test.")],
        messages=[], runs=[], approvals=[], tools=[], files=[], settings=settings,
    )
    with sqlite3.connect(pathlib.Path(directory) / "yobo.sqlite") as db:
        db.execute("CREATE TABLE state (id INTEGER PRIMARY KEY CHECK(id=1), body TEXT NOT NULL)")
        db.execute("INSERT INTO state VALUES(1,?)", (json.dumps(initial),))
    service = None
    owned = []
    try:
        def launch():
            global service, endpoint
            service = subprocess.Popen(
                [str(binary), "--data-dir", directory],
                stdout=subprocess.PIPE, stderr=stderr, text=True,
            )
            assert select.select([service.stdout], [], [], 10)[0], "service startup timed out"
            endpoint = json.loads(service.stdout.readline())

        def request(route, body=None):
            req = urllib.request.Request(
                endpoint["url"] + "/v1" + route,
                data=json.dumps(body).encode() if body is not None else None,
                headers={"Authorization": "Bearer " + endpoint["token"], "Content-Type": "application/json"},
            )
            try:
                with urllib.request.urlopen(req, timeout=30) as response:
                    return json.load(response)
            except urllib.error.HTTPError as error:
                raise AssertionError(f"{route}: HTTP {error.code}: {error.read().decode()}") from error

        launch()
        deadline = time.monotonic() + 30
        while True:
            snap = request("/state")
            runtime = next((r for r in snap["runtimes"] if r["engine"] == engine), None)
            if runtime and runtime["status"] == "ready":
                break
            assert time.monotonic() < deadline, "selected runtime requires setup or authentication"
            time.sleep(.1)
        state = snap["state"]
        recovery = state.get("restoredQueue")
        if state["environmentHold"]:
            assert recovery is not None, "unexpected environment hold in the seeded fixture"
            assert recovery["count"] == 0 and not state["runs"], "unexpected work in the seeded fixture"
            request("/environment/check", dict(confirmed=True, recoveryId=recovery["recoveryId"]))
        routine = next(r for r in state["routines"] if r["id"] == "probe-routine")
        request("/routines/probe-routine/control", dict(
            requestId=str(uuid.uuid4()), expectedVersion=routine["stateVersion"], action="resume",
        ))
        deadline = time.monotonic() + 120
        while True:
            state = request("/state")["state"]
            for approval in state["approvals"]:
                if approval["status"] == "pending":
                    assert "sleep 15" in json.dumps(approval["arguments"]), "unexpected native approval"
                    request("/approvals/" + approval["id"] + "/resolve", dict(
                        digest=approval["digest"], decision="approved",
                    ))
            if any(
                tool["name"].startswith("native.") and tool["status"] == "running"
                and "sleep 15" in tool["input"] for tool in state["tools"]
            ):
                break
            assert time.monotonic() < deadline, "native command did not begin"
            time.sleep(.1)
        time.sleep(1)
        owned = [row for row in process_rows() if int(row[1]) == service.pid and row[0] == row[2]]
        service.kill()
        service.wait(timeout=10)
        service.stdout.close()
        launch()
        deadline = time.monotonic() + 10
        delivery_states = {"posted", "pending"} if recovery else {"posted"}
        while True:
            state = request("/state")["state"]
            if state["deliveries"] and state["deliveries"][0]["state"] in delivery_states:
                break
            assert time.monotonic() < deadline, (
                "interruption result was not recorded",
                state["environmentHold"],
                [(r["phase"], r["status"], r.get("startState")) for r in state["runs"]],
                [(w["status"], w.get("error")) for w in state["workItems"]],
                [(d["state"], d.get("workStatus"), d.get("error")) for d in state["deliveries"]],
            )
            time.sleep(.1)
        work = next(w for w in state["workItems"] if w["routineId"] == "probe-routine")
        assert work["status"] == "interrupted"
        assert state["environmentHold"] and state["routines"][0]["holdReason"]
        conversation = state["conversations"][0]["id"]
        new = request("/conversations/" + conversation + "/messages", dict(
            requestId=str(uuid.uuid4()), text="Reply CHECK only.",
        ))
        time.sleep(2)
        state = request("/state")["state"]
        assert next(r for r in state["runs"] if r["id"] == new["id"])["status"] == "queued"
        assert len(state["workItems"]) == 1 and len(state["deliveries"]) == 1
        assert state["deliveries"][0]["workStatus"] == "interrupted"
        print(engine + ": real shell -> SIGKILL -> interrupted + environment hold; chat accepted but not executed; no replay")
    finally:
        if service is not None:
            if service.poll() is None:
                service.terminate()
            service.wait(timeout=15)
            service.stdout.close()
        # Only identities captured from this test's own native children are eligible.
        current = {row[0]: row for row in process_rows()}
        for old in owned:
            row = current.get(old[0])
            if row and row[2:] == old[2:]:
                try:
                    os.killpg(int(row[2]), signal.SIGKILL)
                except ProcessLookupError:
                    pass
        # The shell is bounded. Let an orphan finish before removing its test folder.
        time.sleep(16)
