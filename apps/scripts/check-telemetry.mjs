import assert from "node:assert/strict";
import { execFileSync, spawn } from "node:child_process";
import { once } from "node:events";
import { existsSync, mkdtempSync, rmSync, statSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { createInterface } from "node:readline";
import { createRequire } from "node:module";
import { install } from "../desktop/main/telemetry.cjs";

const root = resolve(import.meta.dirname, "../..");
const scratch = mkdtempSync(join(tmpdir(), "yobo-statistics-"));
const binary = join(scratch, process.platform === "win32" ? "service.exe" : "service");
const pkg = "yobo/server/internal/telemetry";
const version = "0.1.0";
const dummy = ["phc", "x".repeat(24)].join("_");
const flags = `-X ${pkg}.channel=stable -X ${pkg}.officialVersion=${version} -X ${pkg}.projectToken=${dummy}`;
const proxy = "http://127.0.0.1:1";
for (const key of ["CI", "DO_NOT_TRACK", "YOBO_TELEMETRY_DISABLED"]) delete process.env[key];

async function check(stable, dnt = false) {
  const profile = join(scratch, stable ? "stable" : "source");
  const child = spawn(binary, ["--desktop-stdin", "--data-dir", profile, "--static", join(root, "apps/dist")], {
    env: {
      HOME: scratch, USERPROFILE: scratch, PATH: scratch, TMPDIR: scratch, TEMP: scratch,
      SystemRoot: process.env.SystemRoot, HTTPS_PROXY: proxy, HTTP_PROXY: proxy,
      DO_NOT_TRACK: dnt ? "1" : "0", YOBO_POSTHOG_PROJECT_TOKEN: dummy,
    },
  });
  const finished = once(child, "exit");
  const lines = createInterface({ input: child.stdout });
  child.stdin.write('""\n');
  try {
    const [line] = await Promise.race([once(lines, "line"), finished.then(() => { throw Error("Service failed to start."); })]);
    const local = JSON.parse(line);
    assert.equal(!!local.statistics, stable);
    if (!stable) return;
    const response = await fetch(local.url + "/local/statistics", {
      method: "POST", headers: { Authorization: "Bearer " + local.token },
    });
    assert.equal(response.status, 403);
    let invoke;
    const event = { sender: { mainFrame: {} } };
    event.senderFrame = event.sender.mainFrame;
    const bridge = install({
      app: { isPackaged: true, getVersion: () => version }, stable,
      host: () => "child", session: () => local, validate() {}, locale: () => "en",
      ipcMain: { handle: (_, handler) => { invoke = op => handler(event, op); } },
    });
    const database = join(local.statistics.dir, "telemetry.sqlite");
    if (!dnt && process.argv.includes("--ui")) {
      const electron = createRequire(import.meta.url)("electron");
      const ui = spawn(electron, [`--user-data-dir=${join(scratch, "ui")}`, join(root, "apps/scripts/telemetry-ui.cjs")], {
        env: {
          HOME: scratch, USERPROFILE: scratch, SystemRoot: process.env.SystemRoot,
          DISPLAY: process.env.DISPLAY, XAUTHORITY: process.env.XAUTHORITY,
          HTTPS_PROXY: proxy, HTTP_PROXY: proxy,
        },
        timeout: 30000, stdio: ["pipe", "ignore", "pipe"],
      });
      const exit = once(ui, "exit");
      ui.stderr.on("data", chunk => {
        const stage = String(chunk).match(/Statistics UI failed at stage (\d+)/);
        if (stage) console.error(stage[0]);
      });
      ui.stdin.end(JSON.stringify(local));
      assert.equal((await exit)[0], 0);
      assert.ok(!existsSync(database));
      console.log("Statistics Electron startup, preview and opt-out checks passed.");
      return;
    }
    assert.equal((await invoke("status")).enabled, false);
    assert.ok(!existsSync(database));
    const initial = await invoke("ready");
    if (dnt) {
      assert.equal(initial.enabled, false);
      await assert.rejects(invoke("on"));
      assert.ok(!existsSync(database));
      return;
    }
    assert.ok(!initial.blocked);
    assert.equal(initial.enabled, true);
    if (process.platform !== "win32") assert.equal(statSync(database).mode & 0o777, 0o600);
    const first = await invoke("preview");
    assert.ok(first.pending.some(item => item.event === "yobo_activation" && item.properties.cohort === "fresh"));
    assert.ok(!JSON.stringify(first).includes(local.statistics.secret));
    assert.ok(!JSON.stringify(first).includes(dummy));
    const business = (path, method = "GET", body) => fetch(local.url + "/v1/" + path, {
      method, headers: { Authorization: "Bearer " + local.token, "Content-Type": "application/json" },
      body: JSON.stringify(body),
    });
    const snapshot = await (await business("state")).json();
    assert.ok(!JSON.stringify(snapshot).includes(local.statistics.secret));
    const { settings, bots } = snapshot.state;
    const sentinel = "PrivateSyntheticBot";
    assert.ok(!(await business("settings", "PUT", { ...settings, theme: sentinel })).ok);
    assert.ok((await business("settings", "PUT", { ...settings, theme: "dark" })).ok);
    assert.ok((await business(`bots/${bots[0].id}/identity`, "PATCH", { name: sentinel })).ok);
    const conversation = snapshot.state.conversations.find(item => item.botId === bots[0].id);
    const route = `conversations/${conversation.id}/messages`;
    const message = { requestId: "synthetic-request", text: "SyntheticPrivateInput", workdir: scratch };
    assert.ok(Object.values(snapshot.runtimes).every(info => info.status !== "ready"));
    for (let index = 0; index < 2; index++) assert.ok((await business(route, "POST", message)).ok);
    const observed = await invoke("preview");
    assert.ok(observed.pending.some(item => item.event === "yobo_settings_day" && item.properties.appearance_changed === 1));
    assert.ok(observed.pending.some(item => item.event === "yobo_bot_day" && item.properties.identity_changed === 1));
    assert.ok(observed.pending.some(item => item.event === "yobo_message_day" && item.properties.accepted === 1));
    assert.ok(observed.pending.some(item => item.event === "yobo_activity_day" && item.properties.requests === 1));
    for (const value of [sentinel, bots[0].id, conversation.id, message.text, message.requestId, scratch, local.token, local.statistics.secret]) {
      assert.ok(!JSON.stringify(observed).includes(value));
    }
    await bridge.pause();
    await invoke("ready");
    assert.equal((await invoke("preview")).distinct_id, first.distinct_id);
    await invoke("off");
    assert.ok(!existsSync(database));
    assert.equal((await invoke("ready")).enabled, false);
    await invoke("on");
    const next = await invoke("preview");
    assert.notEqual(next.distinct_id, first.distinct_id);
    assert.ok(next.pending.some(item => item.event === "yobo_activation" && item.properties.cohort === "existing"));
    await invoke("off");
  } finally {
    child.stdin.end();
    await finished;
    lines.close();
  }
}

try {
  for (const stable of [false, true]) {
    execFileSync("go", ["build", "-trimpath", "-buildvcs=false", ...(stable ? ["-ldflags", flags] : []), "-o", binary, "./cmd/yobo"], { cwd: join(root, "server") });
    await check(stable);
    if (stable) await check(true, true);
  }
  console.log("Statistics build and desktop handshake checks passed.");
} finally {
  rmSync(scratch, { recursive: true, force: true });
}
