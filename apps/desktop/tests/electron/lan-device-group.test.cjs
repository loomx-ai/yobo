const assert = require("node:assert/strict");
const test = require("node:test");
const fs = require("node:fs/promises");
const os = require("node:os");
const path = require("node:path");
const { spawn } = require("node:child_process");
const { randomUUID } = require("node:crypto");
const { createServer } = require("node:net");
const { once } = require("node:events");
const { setTimeout: delay } = require("node:timers/promises");

const repo = path.resolve(__dirname, "../../../..");
const { serverName } = require("../../main/service.cjs");
const hostProgram = path.join(repo, "dist", serverName);
const staticDir = path.join(repo, "apps/dist");
const preload = path.join(repo, "apps/desktop/preload.cjs");
const pairedNote = "Found the record. Checking its details.";

const mockCodex = `import json, sys, time
def send(data):
    print(json.dumps(data), flush=True)
count = 0
waiting = switched = None
for line in sys.stdin:
    req = json.loads(line)
    method, params = req.get("method", ""), req.get("params", {})
    if "id" not in req:
        continue
    result = {}
    if method == "model/list":
        result = {"data": [{"id": "MODEL_PREFIX-default", "displayName": "MODEL_PREFIX Default", "isDefault": True,
                            "supportedReasoningEfforts": [{"reasoningEffort": "low", "description": "Quick"},
                                                          {"reasoningEffort": "high", "description": "Thorough"},
                                                          {"reasoningEffort": "persistent", "description": "Keep working"}]},
                           {"id": "MODEL_PREFIX-other", "displayName": "MODEL_PREFIX Other",
                            "serviceTiers": [{"id": "priority", "name": "Fast", "description": "Faster responses"}]}]}
    if method == "thread/start":
        count += 1
        result = {"thread": {"id": "thread-" + str(count), "ephemeral": params.get("ephemeral", False)}}
    if method == "turn/start":
        result = {"turn": {"id": "turn-1"}}
    if method == "turn/settings/update":
        assert params["threadId"] == waiting and params["turnId"] == "turn-1"
        assert params["model"] == "MODEL_PREFIX-default"
        switched = waiting
        result = {"status": "applied"}
    if method == "turn/steer":
        assert params["threadId"] == switched and params["expectedTurnId"] == "turn-1"
        assert "Use the new model" in json.dumps(params["input"])
        result = {"turnId": "turn-1"}
    send({"id": req["id"], "result": result})
    if method == "turn/start":
        thread = params["threadId"]
        send({"method": "turn/started", "params": {"threadId": thread, "turn": {"id": "turn-1"}}})
        if not waiting and "Continue without A" in json.dumps(params.get("input", [])):
            send({"method": "item/completed", "params": {"threadId": thread, "item": {"type": "agentMessage", "phase": "commentary", "text": ${JSON.stringify(pairedNote)}}}})
            waiting = thread
            continue
    if method in ("turn/start", "turn/steer"):
        thread = params["threadId"]
        text = "Executed on DEVICE"
        if "avatar-fixture" in json.dumps(params.get("input", [])) and "MODEL_PREFIX" == "B":
            text = '<svg viewBox="0 0 512 512"><circle cx="256" cy="256" r="200" fill="orange"/></svg>'
        send({"method": "item/agentMessage/delta", "params": {"threadId": thread, "delta": text}})
        time.sleep(0.25)
        send({"method": "item/completed", "params": {"threadId": thread, "item": {"type": "agentMessage", "phase": "final_answer", "text": text}}})
        send({"method": "turn/completed", "params": {"threadId": thread, "turn": {"id": "turn-1", "status": "completed"}}})
`;

async function waitFor(read, name, timeout = 18000) {
  const deadline = Date.now() + timeout;
  while (Date.now() < deadline) {
    const value = await read();
    if (value) return value;
    await delay(75);
  }
  assert.fail("Timed out waiting for " + name);
}

async function availablePort() {
  const server = createServer();
  server.listen(0, "127.0.0.1");
  await once(server, "listening");
  const port = server.address().port;
  await new Promise((resolve) => server.close(resolve));
  return port;
}

function launch(dir) {
  return new Promise((resolve, reject) => {
    const child = spawn(hostProgram, ["--data-dir", dir, "--static", staticDir], {
      stdio: ["ignore", "pipe", "pipe"],
      env: { ...process.env, HTTP_PROXY: "http://127.0.0.1:1", HTTPS_PROXY: "http://127.0.0.1:1", NO_PROXY: "127.0.0.1" },
    });
    let output = "", errors = "";
    child.stderr.on("data", (data) => { errors += data; });
    child.stdout.on("data", (data) => {
      output += data;
      try {
        const value = JSON.parse(output.split("\n")[0]);
        if (value.url) resolve({ ...value, child });
      } catch {}
    });
    child.once("error", reject);
    child.once("exit", (code, signal) => reject(Error(errors || `Yobo exited with ${signal ?? code}`)));
  });
}

async function stop(service) {
  if (service.child.exitCode !== null || service.child.signalCode !== null) return;
  const stopped = once(service.child, "exit");
  service.child.kill("SIGTERM");
  await stopped;
}

async function request(service, route, body, method = body === undefined ? "GET" : "POST") {
  const response = await fetch(service.url + "/v1" + route, {
    method, headers: { Authorization: "Bearer " + service.token, "Content-Type": "application/json" },
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  const text = await response.text();
  assert.ok(response.ok, `${route} → ${response.status} ${text}`);
  return JSON.parse(text);
}

const selector = (name) => `[...document.querySelectorAll('button')].find(el => el.textContent.trim() === ${JSON.stringify(name)} && el.getClientRects().length)`;
const row = (label) => `document.querySelector(${JSON.stringify(`.bot-row[aria-label="${label}"]`)})`;
const evaluate = (d, code) => d.win.webContents.executeJavaScript(code).catch((cause) => {
  throw Error(`Renderer script failed on ${d.name}: ${code}`, { cause });
});
const shown = (d, expression) => waitFor(() => evaluate(d, `!!(${expression})`), d.name + " " + expression);
const click = async (d, expression) => {
  await shown(d, expression);
  await evaluate(d, `(${expression}).click()`);
};
const button = (d, name) => click(d, selector(name));
const input = (d, expression, value) => evaluate(d, `{
  const el = ${expression};
  Object.getOwnPropertyDescriptor(Object.getPrototypeOf(el), "value").set.call(el, ${JSON.stringify(value)});
  el.dispatchEvent(new Event("input", { bubbles: true }));
}`);
const enterRemoteDraft = (d, value) => evaluate(d, `{
  const field = document.querySelector('#sync-draft');
  field.textContent = ${JSON.stringify(value)};
  field.dispatchEvent(new Event('input', { bubbles: true }));
}`);
const remoteSend = "document.querySelector('.desktop-sync .send-button:not(:disabled)')";

test("three real services pair from the desktop and share Bots directly after the first device stops", { timeout: 120000 }, async () => {
  const { app, BrowserWindow, clipboard, ipcMain } = require("electron");
  app.on("window-all-closed", () => {});
  await app.whenReady();
  const temp = await fs.mkdtemp(path.join(os.tmpdir(), "yobo-lan-group-"));
  const devices = [];
  const attemptedNetwork = [];
  const services = [];
  ipcMain.handle("yobo-menu-locale", () => undefined);
  ipcMain.handle("take-device-notification-click", () => null);
  ipcMain.handle("take-assistant-notification-click", () => null);
  ipcMain.handle("clear-device-notifications", () => {});
  ipcMain.handle("show-device-notification", () => true);
  ipcMain.handle("copy-text", (_event, text) => clipboard.writeText(text));
  ipcMain.handle("yobo-background-status", () => ({ supported: false, enabled: false }));
  try {
    for (const name of ["A", "B", "C"]) {
      const dir = path.join(temp, name);
      await fs.mkdir(dir);
      const codex = path.join(dir, "codex");
      await fs.writeFile(codex + ".py", mockCodex.replace("on DEVICE", "on " + name).replaceAll("MODEL_PREFIX", name));
      await fs.writeFile(codex, `#!/bin/sh
case "$1" in
  --version) printf 'codex 1.0\\n' ;;
  login) exit 0 ;;
  *) exec /usr/bin/python3 "$0.py" "$@" ;;
esac
`, { mode: 0o700 });
      const service = await launch(dir);
      services.push(service);
      const { state: initial, runtimes } = await request(service, "/state");
      await request(service, "/settings", { ...initial.settings, language: "en", theme: "light", codexPath: codex,
        acpPaths: Object.fromEntries(runtimes.map(({ engine }) => [engine, path.join(dir, "not-installed")])),
        antigravityPath: path.join(dir, "no-agy"), opencodePath: path.join(dir, "no-opencode"),
        qoderPath: path.join(dir, "no-qoder"), deepseekPath: path.join(dir, "no-deepseek") }, "PUT");
      if (name !== "C") {
        await request(service, "/runtimes/detect", {});
        await waitFor(async () => (await request(service, "/state")).runtimes.some((r) => r.engine === "codex" && r.authenticated), name + " Codex fixture", 12000)
          .catch(async (error) => { console.error((await request(service, "/state")).runtimes); throw error; });
      }
      const bot = await request(service, "/bots", {
        id: "same-bot-id", name: name.toLowerCase() + "1", engine: "codex", color: "teal", model: name === "B" ? "B-default" : "",
      });
      assert.equal(bot.id, "same-bot-id");
      await request(service, "/device-sync/group", { enabled: false, name });
      const lanPort = await availablePort();
      await request(service, "/device-sync/lan", { address: "127.0.0.1", name: "", port: lanPort });
      const win = new BrowserWindow({ width: 1100, height: 800, show: false,
        webPreferences: { preload, partition: `group-${name}-${randomUUID()}`, backgroundThrottling: false } });
      win.webContents.session.webRequest.onBeforeRequest({ urls: ["http://*/*", "https://*/*"] }, ({ url }, done) => {
        const outside = new URL(url).hostname !== "127.0.0.1";
        if (outside) attemptedNetwork.push(url);
        done({ cancel: outside });
      });
      const errors = [];
      const requests = [];
      win.webContents.session.webRequest.onCompleted({ urls: ["http://127.0.0.1/*"] }, ({ url, method, statusCode }) => {
        if (url.includes("/device-sync/") && !url.endsWith("/device-sync/group")) requests.push([method, new URL(url).pathname, statusCode]);
      });
      win.webContents.on("console-message", (event) => {
        if (event.level === "error") errors.push(event.message);
      });
      const device = { name, dir, service, win, errors, requests, lanPort };
      devices.push(device);
      await win.loadURL(service.url + "/#token=" + service.token);
      await shown(device, row(bot.name));
      await click(device, "document.querySelector('.profile-button')");
      await button(device, "Settings");
      await button(device, "Devices");
      await click(device, "document.querySelector('[role=switch]')");
      await shown(device, "document.querySelector('[role=switch]:checked')");
      assert.equal(await evaluate(device, "document.querySelector('.device-settings').textContent.includes('a1')"), false);
    }
    const [a, b, c] = devices;
    assert.ok(await evaluate(a, `(() => {
      const row = document.querySelector('.device-local-row');
      const identity = row.querySelector('.device-identity').getBoundingClientRect();
      const toggle = row.querySelector('[role=switch]').getBoundingClientRect();
      return toggle.left > identity.right && Math.abs(toggle.top + toggle.height / 2 - identity.top - identity.height / 2) < 2;
    })()`), "the local device and LAN switch share one row");
    const nameInput = "document.querySelector('.device-name-form input')";
    await shown(a, nameInput);
    assert.equal(await evaluate(a, "document.querySelector('#device-lan-heading').tagName"), "H4");
    assert.equal(await evaluate(a, "document.querySelector('.device-local-address code').textContent"), `127.0.0.1:${a.lanPort}`);
    const originalSize = a.win.getContentSize();
    a.win.setContentSize(490, 680);
    await shown(a, "innerWidth <= 490");
    assert.ok(await evaluate(a, `(() => {
      const settings = document.querySelector('.settings-content');
      const [label, value] = [...document.querySelector('.device-local-address').children].map(el => el.getBoundingClientRect());
      const name = document.querySelector('.device-name-form label').getBoundingClientRect();
      return Math.abs(label.top + label.height / 2 - value.top - value.height / 2) < 1 &&
        Math.abs(label.left - name.left) < 1 && settings.scrollWidth === settings.clientWidth;
    })()`), "the address and port stay on one line in a narrow settings window");
    a.win.setContentSize(...originalSize);
    await input(a, nameInput, "A renamed");
    await button(a, "Save changes");
    await shown(a, "document.querySelector('.device-local-row strong')?.textContent === 'A renamed'");
    const renamed = await request(a.service, "/device-sync/group");
    assert.equal(renamed.name, "A renamed");
    assert.equal(renamed.enabled, true);
    await input(a, nameInput, "A");
    await button(a, "Save changes");
    await shown(a, "document.querySelector('.device-local-row strong')?.textContent === 'A'");
    const pair = async (guest, fromOverview = false) => {
      await button(a, "Pair device");
      await shown(a, "document.activeElement === document.querySelector('.device-heading h3')");
      await button(a, "Generate pairing code");
      const code = await waitFor(() => evaluate(a, "document.querySelector('.device-pair-code code')?.textContent"), "pairing code");
      assert.match(code, /^\d{6}$/);
      await click(a, "document.querySelector('[aria-label=\"Copy pairing code\"]')");
      await shown(a, "document.querySelector('.device-pair [role=status]')?.textContent === 'Pairing code copied.'");
      assert.equal(clipboard.readText(), code);
      const address = await evaluate(a, "document.querySelector('.device-pair-code').closest('.setting-row').nextElementSibling.querySelector('code').textContent");
      assert.ok((await evaluate(a, "document.querySelector('.device-pair time').textContent")).match(/^[45]:\d\d$/));
      assert.equal(await evaluate(a, `Math.abs(document.querySelector('.device-heading button').getBoundingClientRect().top - document.querySelector('.device-heading h3').getBoundingClientRect().top) < 12`), true);
      await button(guest, "Pair device");
      await button(guest, "Enter pairing code");
      const label = (text) => `[...document.querySelectorAll('.device-pair label')].find(el => el.textContent.trim() === ${JSON.stringify(text)}).querySelector('input')`;
      await input(guest, label("Other device address"), address);
      await input(guest, label("Pairing code"), code);
      await button(guest, "Send pairing request");
      const pending = `[...document.querySelectorAll('.device-member-row')].find(el => el.getClientRects().length && el.textContent.includes('${guest.name}Waiting for confirmation'))`;
      await shown(a, `document.querySelector('.device-pair-code') && ${pending}`);
      if (fromOverview) await click(a, "document.querySelector('[aria-label=\"Back to devices\"]')");
      await click(a, pending);
      await button(a, "Confirm pairing");
      await shown(guest, "document.querySelector('.device-settings [role=status]')?.textContent.includes('Pairing complete.')");
      await click(guest, "document.querySelector('[aria-label=\"Back to devices\"]')");
    };
    const { environmentId: bEnvironment } = await request(b.service, "/device-sync/group");
    const bSync = `/v1/device-sync/client/environments/${bEnvironment}/sync/v1`;
    await evaluate(a, `{
      const original = window.fetch;
      window.bModelRequests = 0;
      const gate = new Promise(resolve => { window.resumeModelFetch = resolve; });
      window.fetch = async (url, init) => {
        const path = String(url).split("?")[0];
        if (init?.method === "DELETE" && path.startsWith("/v1/device-sync/client/cache/") && path.endsWith("/${bEnvironment}/")) {
          const response = await original(url, init);
          if (response.ok) window.bModelRequests = 0;
          return response;
        }
        if (path.startsWith("${bSync}/") && path.endsWith('/models/codex')) {
          // Preload may use a different authorized Bot on the same host.
          window.bModelRequests++;
          await gate;
        }
        return original(url, init);
      };
      void 0;
    }`);
    await pair(b);
    await shown(a, "window.bModelRequests === 1");
    await pair(c, true);
    for (const device of devices) {
      await shown(device, `document.querySelectorAll('[aria-labelledby="device-members-heading"] .device-member-row').length === 2`);
      await click(device, "document.querySelector('[aria-label=\"Close settings\"]')");
      for (const owner of devices) await shown(device, row(owner.name.toLowerCase() + "1" + (device === owner ? "" : " · " + owner.name)));
    }

    {
      const modelOption = (label) => `[...document.querySelectorAll('.model-menu:popover-open .model-options [role=option]:not(:disabled)')]
        .find(el => el.textContent.trim() === ${JSON.stringify(label)})`;
      const botState = async (device) => (await request(device.service, "/state")).state.bots.find((bot) => bot.id === "same-bot-id");
      await click(a, row("a1"));
      await shown(a, "document.querySelector('main:not([hidden]) .chat-pill-name')?.textContent === 'a1'");
      await click(a, "document.querySelector('main:not([hidden]) .model-pill:not(:disabled)')");
      await shown(a, modelOption("A Other"));
      await evaluate(a, "document.querySelector('.model-menu:popover-open').hidePopover()");
      const bQueries = "window.bModelRequests";
      const refreshModels = "document.querySelector('.desktop-sync .model-menu:popover-open .model-refresh:enabled')";
      await shown(a, `${bQueries} === 1`);
      await click(a, row("b1 · B"));
      const remoteModelPill = "document.querySelector('.desktop-sync .model-pill')";
      const enabledModelPill = "document.querySelector('.desktop-sync .model-pill:not(:disabled)')";
      await shown(a, "document.querySelector('.desktop-sync .chat-pill')?.textContent.includes('b1')");
      assert.equal(await evaluate(a, `!!${remoteModelPill}?.getClientRects().length`), false,
        "the capsule stays hidden until the first model name is known");
      await evaluate(a, "window.resumeModelFetch()");
      await shown(a, `${remoteModelPill}?.querySelector('span')?.textContent === 'B Default'`);
      await shown(a, `${remoteModelPill}?.querySelector('.model-pill-effort')?.textContent === '· Default'`);
      assert.equal(await evaluate(a, "!!document.querySelector('.desktop-sync .model-menu:popover-open')"), false);
      await click(a, enabledModelPill);
      assert.equal(await evaluate(a, "!!document.querySelector('.desktop-sync dialog[open]')"), false,
        "the remote model capsule must not open a modal");
      await shown(a, modelOption("B Other"));
      assert.equal(await evaluate(a, `!!(${modelOption("A Other")})`), false);
      assert.equal(await evaluate(a, bQueries), 1, "the picker shares the host startup query");
      await click(a, refreshModels);
      await shown(a, `${bQueries} === 2 && ${refreshModels}`);
      assert.equal((await botState(b)).model, "B-default", "refresh must not edit the Bot");
      // Let B acknowledge the write, but hold back the detail containing its new execution revision.
      await evaluate(a, `{
        const original = window.fetch;
        const gate = new Promise(resolve => {
          window.resumeDetail = () => { window.fetch = original; resolve(); };
        });
        window.fetch = async (url, init) => {
          const response = await original(url, init);
          const path = String(url).split("?")[0];
          const scope = path.split("/sync/v1/conversations/")[1];
          if (path.endsWith("/sync/v1/commands") && response.ok) window.modelAcknowledged = true;
          if (scope && !scope.includes("/")) {
            window.detailWaiting = true;
            await gate;
          }
          return response;
        };
        void 0;
      }`);
      const remoteRange = "document.querySelector('.desktop-sync .model-menu:popover-open .effort-range')";
      try {
        await evaluate(a, `${remoteRange}.focus()`);
        a.win.webContents.sendInputEvent({ type: "keyDown", keyCode: "End" });
        a.win.webContents.sendInputEvent({ type: "keyUp", keyCode: "End" });
        await shown(a, "window.modelAcknowledged && window.detailWaiting");
        assert.equal((await botState(b)).reasoningEffort, "high");
        await evaluate(a, "new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(() => resolve())))");
        assert.deepEqual(await evaluate(a, `[${remoteRange}.value,
          document.querySelector('.desktop-sync .effort-control-heading strong').dataset.effort,
          ${remoteModelPill}.querySelector('.model-pill-effort').textContent]`), ["1", "high", "· High"]);
      } finally {
        await evaluate(a, "window.resumeDetail()");
      }
      await shown(a, `!${remoteRange}.disabled && ${remoteRange}.value === '1'`);
      await click(a, "document.querySelector('.desktop-sync .model-menu:popover-open .effort-persistent:enabled')");
      await shown(a, `${enabledModelPill}?.querySelector('.model-pill-effort')?.textContent === '· Persistent'`);
      assert.equal((await botState(b)).reasoningEffort, "persistent");
      assert.ok(!(await botState(a)).reasoningEffort, "the local Bot must keep its own effort");
      await click(a, modelOption("B Other"));
      await shown(a, `${remoteModelPill}?.textContent.includes('B Other')`);
      assert.equal((await botState(b)).model, "B-other");
      assert.ok(!(await botState(b)).reasoningEffort, "changing to an unsupported model clears Persistent");
      assert.equal((await botState(a)).model, "");
      await click(a, "document.querySelector('.desktop-sync .model-speed .select-trigger:not(:disabled)')");
      await click(a, "document.querySelector('.desktop-sync .model-speed .select-menu:popover-open [role=option]:last-of-type')");
      await waitFor(async () => (await botState(b)).serviceTier === "priority", "B applies the selected response speed");
      await shown(a, "document.querySelector('.desktop-sync .model-pill [data-tier=priority]')");
      await evaluate(a, "document.querySelector('.desktop-sync .model-menu').hidePopover()");
      await request(b.service, "/bots/same-bot-id/instructions", { instructions: "Host bio for B" }, "PATCH");

      const initialSize = a.win.getContentSize();
      a.win.setContentSize(1280, initialSize[1]);
      await shown(a, "innerWidth === 1280");
      const options = "document.querySelector('.app.with-details > .details-panel[aria-hidden=false]')";
      await click(a, "document.querySelector('.desktop-sync .chat-pill')");
      assert.equal(await evaluate(a, `!!${options}`), true, "the Bot capsule opens the shared right-hand details panel");
      await shown(a, `Math.abs(${options}.getBoundingClientRect().right - innerWidth) < 1`);
      await shown(a, `document.querySelector('.desktop-sync').getBoundingClientRect().right <= ${options}.getBoundingClientRect().left + 1`);
      assert.equal(await evaluate(a, "!!document.querySelector('.desktop-sync dialog[open]')"), false);
      assert.doesNotMatch(await evaluate(a, `${options}.textContent`), /offline history|save history/i);
      await shown(a, "document.querySelector('.details-panel .bot-routines-empty')");
      const editName = "document.querySelector('.details-panel .bot-name-edit')";
      const nameInput = "document.querySelector('.details-panel .bot-name-input')";
      const rename = async (name) => {
        await click(a, editName);
        await input(a, nameInput, name);
        await evaluate(a, `${nameInput}.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true }))`);
        await shown(a, `${editName}?.textContent.trim() === ${JSON.stringify(name)}`);
      };
      await rename("B profile");
      assert.equal((await botState(b)).name, "B profile");
      assert.equal((await botState(a)).name, "a1");
      await rename("b1");
      await click(a, "document.querySelector('.details-panel .avatar-edit')");
      await click(a, "document.querySelector('.avatar-color-picker:popover-open [aria-label=Purple]')");
      await waitFor(async () => (await botState(b)).color === "purple", "B saves the new avatar color");
      assert.equal((await botState(a)).color, "teal");
      await button(a, "Generate with AI");
      await shown(a, "document.querySelector('.avatar-agent')?.textContent.includes('Codex')");
      await input(a, "document.querySelector('.avatar-generator textarea')", "avatar-fixture");
      await button(a, "Generate");
      await button(a, "Draw with SVG instead");
      await shown(a, "document.querySelector('.avatar-preview img')?.naturalWidth === 512");
      assert.ok(!(await botState(b)).avatar, "preview must not replace the saved avatar");
      await button(a, "Use avatar");
      await waitFor(async () => (await botState(b)).avatar?.startsWith("data:image/webp;base64,"), "B saves the SVG as WebP");
      await shown(a, "document.querySelector('.desktop-sync .chat-pill img.bot-avatar')?.naturalWidth === 512");
      assert.ok(!(await botState(a)).avatar, "a Bot on A with the same ID must remain unchanged");
      await click(a, "document.querySelector('.details-panel .avatar-edit')");
      await button(a, "Restore default avatar");
      await waitFor(async () => !(await botState(b)).avatar, "reset B's avatar");
      await shown(a, "document.querySelector('.desktop-sync .chat-pill svg[data-color=purple]')");
      await button(a, "Bio");
      const bioField = "document.querySelector('.bot-instructions-modal textarea')";
      await shown(a, `${bioField}?.value === 'Host bio for B'`);
      await input(a, bioField, "Updated bio for B");
      await button(a, "Save");
      await shown(a, "!document.querySelector('.bot-instructions-modal')");
      assert.equal((await botState(b)).instructions, "Updated bio for B");
      assert.notEqual((await botState(a)).instructions, "Updated bio for B");
      await click(a, "document.querySelector('.details-panel header button')");
      await shown(a, `!${options}`);
      assert.equal(await evaluate(a, "document.activeElement === document.querySelector('.desktop-sync .chat-pill')"), true);
      a.win.setContentSize(...initialSize);

      await evaluate(a, `{
        const original = window.fetch;
        window.restoreModelFetch = () => { window.fetch = original; };
        window.fetch = (url, init) => String(url).includes('/models/codex')
          ? Promise.resolve(new Response(null, { status: 404 })) : original(url, init);
        void 0;
      }`);
      try {
        await click(a, remoteModelPill);
        await shown(a, modelOption("B Other"));
        await click(a, refreshModels);
        await shown(a, "document.querySelector('.model-menu:popover-open [role=alert]')?.textContent === 'Update Yobo on the host to choose a model.'");
        assert.equal(await evaluate(a, "document.querySelectorAll('.model-menu:popover-open [role=option]').length"), 0);
        await evaluate(a, "document.querySelector('.desktop-sync .model-menu').hidePopover()");
      } finally {
        await evaluate(a, "window.restoreModelFetch()");
      }

      await evaluate(a, `{
        const original = window.fetch;
        window.restoreModelFetch = () => { window.fetch = original; };
        window.fetch = (url, init) => String(url).includes('/models/codex')
          ? Promise.resolve(Response.json({ error: 'model_catalog_unavailable',
            current: { runtimes: { codex: 'missing', deepseek: 'authentication_required', qoder: 'ready' } } }, { status: 503 }))
          : original(url, init);
        void 0;
      }`);
      try {
        await click(a, remoteModelPill);
        await click(a, refreshModels);
        await shown(a, "document.querySelector('.model-menu:popover-open [role=alert]')?.textContent.includes('Could not load models')");
        await shown(a, modelOption("B Other"));
        await click(a, "document.querySelector('.model-menu:popover-open .model-agent-trigger')");
        await shown(a, modelOption("Qoder"));
        assert.deepEqual(await evaluate(a, "[...document.querySelectorAll('.model-menu:popover-open .agent-option-label')].map(el => el.textContent)"), ["Qoder"]);
        await evaluate(a, "document.querySelector('.model-menu').hidePopover()");
      } finally {
        await evaluate(a, "window.restoreModelFetch()");
      }

      await click(a, remoteModelPill);
      await shown(a, modelOption("B Other"));
      await click(a, refreshModels);
      await shown(a, `${bQueries} === 3 && ${refreshModels} && !document.querySelector('.model-menu:popover-open [role=alert]')`);
      const blocked = await request(b.service, "/bots", { ...await botState(b), modelNeedsSelection: true });
      assert.equal(blocked.modelNeedsSelection, true);
      const recoveryDraft = "Send again with my existing host model";
      await shown(a, "document.querySelector('.desktop-sync').textContent.includes('Choose a model available on B.')");
      await enterRemoteDraft(a, recoveryDraft);
      assert.equal(await evaluate(a, "document.querySelector('.desktop-sync .send-button').disabled"), true);
      await stop(b.service);
      try {
        await shown(a, `${remoteModelPill}?.disabled && !document.querySelector('.desktop-sync .model-menu:popover-open')`);
        assert.equal(await evaluate(a, "!!document.querySelector('.desktop-sync dialog[open]')"), false);
      } finally {
        b.service = await launch(b.dir);
        services.push(b.service);
        await waitFor(async () => !(await botState(b)).modelNeedsSelection, "B rechecks the persisted model hold on startup");
        await b.win.loadURL(b.service.url + "/#token=" + b.service.token);
        await shown(a, row("b1 · B"));
      }
      await shown(a, "document.querySelector('.desktop-sync') && !document.querySelector('.desktop-sync').textContent.includes('Choose a model available')");
      await shown(a, `document.querySelector('#sync-draft')?.textContent === ${JSON.stringify(recoveryDraft)}`);
      await click(a, remoteSend);
      const run = await waitFor(async () => {
        const { state } = await request(b.service, "/state");
        const accepted = state.messages.find((message) => message.role === "user" && message.text === recoveryDraft);
        if (!accepted || !state.messages.some((message) => message.runId === accepted.runId && message.text === "Executed on B")) return;
        return state.runs.find((run) => run.id === accepted.runId);
      }, "B replies to the recovered draft");
      assert.equal(run.model, "B-other");
      await click(a, enabledModelPill);
      await shown(a, modelOption("B Other"));
      await evaluate(a, "document.querySelector('.desktop-sync .model-menu').hidePopover()");
      await click(a, "document.querySelector('.desktop-sync .chat-pill')");
      await shown(a, `${options}?.querySelector('.bot-profile h2')?.textContent === 'b1'`);
      await click(a, row("a1"));
      await shown(a, `${options}?.querySelector('.bot-profile h2')?.textContent === 'a1'`);
      await evaluate(a, `{
        const original = window.fetch;
        const gate = new Promise((resolve) => {
          window.resumePeerFetch = () => { window.fetch = original; resolve(); };
        });
        window.fetch = async (url, init) => {
          const target = String(url);
          if (target.includes('/sync/v1/') && (target.includes('/descriptor?') || target.endsWith('/models/codex'))) await gate;
          return original(url, init);
        };
        void 0;
      }`);
      try {
        await click(a, row("b1 · B"));
        await shown(a, `${options}?.querySelector('.bot-profile h2')?.textContent === 'b1'`);
        await shown(a, `${enabledModelPill}?.querySelector('span')?.textContent === 'B Other'`);
        await shown(a, `document.querySelector('.desktop-sync .model-pill [data-tier=priority]')`);
      } finally {
        await evaluate(a, "window.resumePeerFetch()");
      }
      await shown(a, enabledModelPill);
      await click(a, "document.querySelector('.details-panel header button')");
    }

    const migrationBot = "Round trip";
    const migrationGroup = "Migration group";
    const migratingBot = await request(a.service, "/bots", { name: migrationBot, engine: "codex", model: "A-default", color: "teal" });
    const sourceGroup = await request(a.service, "/bot-groups", { name: migrationGroup, botId: migratingBot.id });
    const targetGroup = await request(b.service, "/bot-groups", { name: migrationGroup, botId: "same-bot-id" });
    assert.notEqual(sourceGroup.id, targetGroup.id);
    const grouped = (name, groupName, device) => `(() => {
      const section = ${row(name)}?.closest('.bot-group');
      return section?.getAttribute('aria-label') === ${JSON.stringify(groupName)} &&
        section.closest('.sidebar-machine')?.getAttribute('aria-label') === ${JSON.stringify(device)};
    })()`;
    const botMenu = async (device, name) => {
      await shown(device, row(name));
      await evaluate(device, `(${row(name)}).dispatchEvent(new MouseEvent("contextmenu", { bubbles: true, clientX: 200, clientY: 150 }))`);
      await shown(device, "document.querySelector('.sidebar-menu:popover-open')");
    };
    await shown(a, grouped(migrationBot, migrationGroup, "This device"));
    await shown(b, grouped("b1", migrationGroup, "This device"));
    await shown(a, grouped("b1 · B", migrationGroup, "B"));
    {
      const header = `${row("b1 · B")}.closest('.bot-group').querySelector('.group-label')`;
      const editor = "document.querySelector('.sidebar-machine[aria-label=B] .group-name-input')";
      await click(a, header);
      await shown(a, `${header}.getAttribute('aria-expanded') === 'false'`);
      await evaluate(a, `${header}.dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, clientX: 130, clientY: 200 }))`);
      const rename = "document.querySelector('.sidebar-menu:popover-open [aria-keyshortcuts=F2][aria-disabled=false]')";
      await shown(a, rename);
      assert.equal(await evaluate(a, "document.querySelectorAll('.sidebar-menu > button').length"), 1, "no local move or delete commands for remote groups");
      assert.equal(await evaluate(a, `${rename}.getAttribute('aria-label')`), "Rename group");
      await click(a, rename);
      await shown(a, `${editor} && document.activeElement === ${editor} && ${editor}.selectionStart === 0 && ${editor}.selectionEnd === ${migrationGroup.length}`);
      assert.equal(await evaluate(a, "document.querySelectorAll('.group-name-input').length"), 1);
      await input(a, editor, "  Weekly reports  ");
      await click(a, "document.querySelector('.group-name-editor button[aria-label=Save]')");
      await shown(a, grouped("b1 · B", "Weekly reports", "B"));
      await shown(b, grouped("b1", "Weekly reports", "This device"));
      await shown(c, grouped("b1 · B", "Weekly reports", "B"));
      await shown(a, grouped(migrationBot, migrationGroup, "This device"));
      assert.equal(await evaluate(a, `${header}.getAttribute('aria-expanded')`), "false");
      const hostState = (await request(b.service, "/state")).state;
      assert.equal(hostState.botGroups.find(g => g.id === targetGroup.id).name, "Weekly reports");
      assert.equal(hostState.bots.find(bot => bot.id === "same-bot-id").groupId, targetGroup.id);
      // Hidden BrowserWindows do not dispatch focusout without focus emulation.
      const debuggerClient = a.win.webContents.debugger;
      debuggerClient.attach("1.3");
      try {
        await debuggerClient.sendCommand("Emulation.setFocusEmulationEnabled", { enabled: true });
        await evaluate(a, `${header}.dispatchEvent(new KeyboardEvent('keydown', { key: 'F2', bubbles: true }))`);
        await shown(a, `${editor} && document.activeElement === ${editor} && ${editor}.value === 'Weekly reports'`);
        await input(a, editor, migrationGroup);
        const machine = "document.querySelector('.sidebar-machine[aria-label=B] .machine-label')";
        await evaluate(a, `${machine}.focus()`);
        await shown(a, grouped("b1 · B", migrationGroup, "B"));
        await shown(b, grouped("b1", migrationGroup, "This device"));
        assert.equal(await evaluate(a, `document.activeElement === ${machine}`), true, "saving on blur preserves the new focus");
      } finally {
        debuggerClient.detach();
      }
      await click(a, header);
    }
    await botMenu(b, migrationBot + " · A");
    assert.equal(await evaluate(b, "document.querySelector('.sidebar-menu [aria-label=\"Move to\"]').getAttribute('aria-disabled')"),
      "false", "a Bot received through the stream can move before a shell refresh");
    await evaluate(b, "document.querySelector('.sidebar-menu').hidePopover()");
    const assertSidebarAlignment = async () => {
      const rows = await evaluate(a, `[...document.querySelectorAll('.sidebar-machine :is(.group-label, .bot-row)')].map(el => {
        const { left, right } = el.getBoundingClientRect();
        return { label: el.getAttribute('aria-label'), left, right };
      })`);
      const [first] = rows;
      assert.deepEqual(rows.filter(({ left, right }) => left !== first.left || right !== first.right), [],
        "machine headers, group headers and Bot rows share both edges");
    };
    await assertSidebarAlignment();
    const resizer = "document.querySelector('.sidebar-resizer')";
    await evaluate(a, `${resizer}.dispatchEvent(new KeyboardEvent('keydown', { key: 'Home', bubbles: true }))`);
    await shown(a, "document.querySelector('.sidebar-collapsed .sidebar')?.getBoundingClientRect().width === 88");
    await assertSidebarAlignment();
    await evaluate(a, `${resizer}.dispatchEvent(new MouseEvent('dblclick', { bubbles: true }))`);
    await shown(a, "!document.querySelector('.sidebar-collapsed') && document.querySelector('.sidebar')?.getBoundingClientRect().width === 280");
    const groupMenu = async (device, name) => {
      await botMenu(device, name);
      await button(device, "Move to");
      await shown(device, "document.querySelector('.sidebar-submenu')");
    };
    const pickGroup = (device, name) => click(device, `[...document.querySelectorAll('.sidebar-submenu button')].find(el => el.textContent.trim() === ${JSON.stringify(name)})`);
    await groupMenu(a, "b1 · B");
    assert.equal(await evaluate(a, "document.querySelector('.sidebar-submenu [aria-checked=true]').textContent"), migrationGroup);
    assert.ok(await evaluate(a, `Math.abs((${selector("Move to")}).getBoundingClientRect().top -
      document.querySelector('.sidebar-submenu button').getBoundingClientRect().top) < 1`));
    await pickGroup(a, "Ungrouped");
    await shown(a, grouped("b1 · B", "Ungrouped", "B"));
    await shown(b, grouped("b1", "Ungrouped", "This device"));
    assert.equal(await evaluate(a, `${row("b1 · B")}.closest('.bot-group').querySelector('.group-label').hasAttribute('aria-haspopup')`), false);
    assert.equal((await request(a.service, "/state")).state.bots.find((bot) => bot.id === "same-bot-id").groupId || "", "", "the same Bot ID on A stays untouched");

    await click(a, "document.querySelector('.sidebar [aria-label=Add]')");
    await click(a, "[...document.querySelectorAll('.sidebar-add-menu:popover-open button')].find(el => el.textContent === 'Create group')");
    const createGroup = "document.querySelector('dialog[aria-label=\"Create group\"]')";
    await shown(a, `${createGroup}?.querySelector('[aria-label="Owning device"]')?.textContent.trim() === 'This device'`);
    await click(a, `${createGroup}.querySelector('[aria-label="Owning device"]')`);
    await click(a, "[...document.querySelectorAll('[aria-label=\"Owning device\"]:popover-open [role=option]')].find(el => el.textContent.trim() === 'B')");
    await input(a, `${createGroup}.querySelector('input')`, "Remote empty group");
    await click(a, `${createGroup}.querySelector('.primary:not(:disabled)')`);
    await shown(c, "document.querySelector('.sidebar-machine[aria-label=B] .bot-group[aria-label=\"Remote empty group\"]')");
    const dragIntoGroup = (name, device, groupName) => evaluate(a, `(() => {
      const source = ${row(name)};
      if (!source.draggable) throw Error('The remote Bot cannot start a drag');
      const dataTransfer = new DataTransfer();
      const fire = (target, type) => !target.dispatchEvent(new DragEvent(type, { bubbles: true, cancelable: true, dataTransfer }));
      fire(source, 'dragstart');
      return new Promise(resolve => requestAnimationFrame(() => {
        const target = document.querySelector(${JSON.stringify(`.sidebar-machine[aria-label="${device}"] .bot-group[aria-label="${groupName}"]`)});
        const accepted = !!target && fire(target, 'dragover');
        if (target) fire(target, 'drop');
        fire(source, 'dragend');
        resolve(accepted);
      }));
    })()`);
    assert.equal(await dragIntoGroup("b1 · B", "This device", migrationGroup), false, "a group on another device rejects the drop");
    await request(b.service, "/bots/same-bot-id/sidebar", { pinned: true }, "PATCH");
    await shown(a, `${row("b1 · B")} && !${row("b1 · B")}.closest('.bot-group')`);
    assert.equal(await dragIntoGroup("b1 · B", "B", "Remote empty group"), true);
    await shown(a, grouped("b1 · B", "Remote empty group", "B"));
    await shown(b, grouped("b1", "Remote empty group", "This device"));
    await shown(c, grouped("b1 · B", "Remote empty group", "B"));
    assert.equal(await dragIntoGroup("b1 · B", "B", "Ungrouped"), true, "the empty Ungrouped section accepts a drop during a drag");
    await shown(a, grouped("b1 · B", "Ungrouped", "B"));
    await shown(b, grouped("b1", "Ungrouped", "This device"));
    await groupMenu(a, "b1 · B");
    await pickGroup(a, "Create group");
    await shown(a, `${createGroup}?.textContent.includes('B')`);
    assert.equal(await evaluate(a, `!!${createGroup}.querySelector('[aria-label="Owning device"]')`), false);
    await input(a, `${createGroup}.querySelector('input')`, "Created with Bot");
    await click(a, `${createGroup}.querySelector('.primary:not(:disabled)')`);
    await shown(b, grouped("b1", "Created with Bot", "This device"));
    await groupMenu(a, "b1 · B");
    await pickGroup(a, migrationGroup);
    await shown(a, grouped("b1 · B", migrationGroup, "B"));
    await waitFor(async () => (await request(a.service, "/device-sync/group")).members.every((m) => m.online && m.migration), "migration-capable peers");
    await waitFor(async () => {
      const info = (await request(a.service, "/state")).state.migrationBots?.[migratingBot.id];
      return info && !info.blocker;
    }, "the new Bot's introduction to settle");
    const openMigration = async (device, name, target) => {
      await botMenu(device, name);
      const menuItem = `(${selector("Move conversation to device")})?.getAttribute('aria-disabled') === 'false'`;
      await shown(device, menuItem);
      await button(device, "Move conversation to device");
      const choice = `[...document.querySelectorAll('.sidebar-submenu button:not(:disabled)')].find(el => el.querySelector('span')?.textContent === ${JSON.stringify(target)})`;
      assert.ok(await evaluate(device, `Math.abs((${selector("Move conversation to device")}).getBoundingClientRect().top -
        document.querySelector('.sidebar-submenu button').getBoundingClientRect().top) < 1`), "the first device option aligns with its trigger");
      try {
        await click(device, choice);
      } catch (error) {
        console.error("Migration menu", await evaluate(device, "document.querySelector('.sidebar-menu')?.innerText"), (await request(device.service, "/device-sync/group")).members.map(({ name, online, migration }) => ({ name, online, migration })));
        throw error;
      }
      await shown(device, "document.querySelector('.migration-dialog')?.textContent.includes('History and attachments')");
      await shown(device, "document.querySelector('.migration-dialog button.primary:not(:disabled)')");
    };
    await click(a, row(migrationBot));
    const movePicker = "document.querySelector('.migration-runtime .select-trigger')";
    const moveOption = (label) => `[...document.querySelectorAll('.migration-runtime .select-menu:popover-open [role=option]')].find(option => option.textContent.trim() === ${JSON.stringify(label)})`;
    await evaluate(a, `{
      const fetch = window.fetch;
      window.dingTalkMigration = { phase: "decided", confirmed: false };
      window.restoreMigrationFetch = () => { window.fetch = fetch; };
      window.fetch = (url, options) => {
        if (!String(url).startsWith("/v1/device-sync/migration-requests/")) return fetch(url, options);
        const body = options?.body && JSON.parse(options.body);
        if (body?.preflight && window.previewMissingAgent) return Promise.resolve(Response.json({
          routines: 0, runtime: { engine: 'codex', agents: ['deepseek', 'qoder'], default: 'deepseek' },
        }));
        if (body?.preflight) return Promise.resolve(Response.json({ routines: 0, dingTalk: true }));
        if (body) window.dingTalkMigration.confirmed = body.includeDingTalk === true;
        const { phase, error } = window.dingTalkMigration;
        return Promise.resolve(Response.json({ routines: 0, dingTalk: true, phase, error }));
      };
      void 0;
    }`);
    try {
      await evaluate(a, "window.previewMissingAgent = true");
      await openMigration(a, migrationBot, "B");
      await shown(a, `(${movePicker})?.textContent.trim() === 'DeepSeek' && (${movePicker})?.querySelector('.agent-icon')`);
      await click(a, movePicker);
      await shown(a, `(${moveOption("Qoder")})?.querySelector('.agent-icon')`);
      await click(a, moveOption("Qoder"));
      await shown(a, `(${movePicker})?.textContent.trim() === 'Qoder'`);
      assert.doesNotMatch(await evaluate(a, "document.querySelector('.migration-runtime').textContent"), /model/i);
      await button(a, "Cancel");
      await evaluate(a, "window.previewMissingAgent = false");
      await openMigration(a, migrationBot, "B");
      await shown(a, "document.querySelector('.migration-dialog')?.textContent.includes('DingTalk conversations will move too. The robot will reconnect automatically.')");
      await button(a, "Move conversation");
      await shown(a, "document.querySelector('.migration-dialog [role=status]')?.textContent === 'Waiting for DingTalk to reconnect…'");
      assert.equal(await evaluate(a, "window.dingTalkMigration.confirmed"), true);
      await evaluate(a, "window.dingTalkMigration.error = 'migration_dingtalk_target_credentials'");
      await shown(a, "document.querySelector('.migration-dialog [role=alert]')?.textContent.includes('update the DingTalk robot')");
      await evaluate(a, "window.dingTalkMigration.phase = 'published'");
      await shown(a, "!document.querySelector('.migration-dialog')");
    } finally {
      await evaluate(a, "window.restoreMigrationFetch()");
    }
    await openMigration(a, migrationBot, "B");
    await button(a, "Cancel");
    await shown(a, `${row(migrationBot)}?.getAttribute('aria-current') === 'page'`);
    await evaluate(a, `{
      const field = document.querySelector('.composer [contenteditable]');
      field.textContent = 'Draft travels with the selected conversation';
      field.dispatchEvent(new Event('input', { bubbles: true }));
    }`);
    await evaluate(a, `{
      const fetch = window.fetch;
      const bot = ${JSON.stringify(migratingBot.id)};
      const created = new Date().toISOString();
      Object.defineProperty(document, 'visibilityState', { value: 'visible', configurable: true });
      window.restoreChannelFetch = () => { window.fetch = fetch; delete document.visibilityState; };
      window.fetch = async (url, options) => {
        if (url === '/v1/channels/dingtalk') return Response.json([{
          account: { id: 'fixture-robot', name: 'Fixture robot', clientId: 'fixture-robot', defaultBot: bot },
          status: window.dingTalkArchived ? 'migrated' : 'online', deliveries: [], targets: [],
          conversations: [{ id: 'source-ding-chat', bot, kind: 'direct' }],
        }]);
        if (String(url).split("?")[0] !== '/v1/state') return fetch(url, options);
        const query = new URL(url, location.href);
        query.searchParams.delete("base");
        const response = await fetch(query.pathname + query.search, { ...options, headers: { Authorization: options.headers.Authorization } });
        if (!response.ok) return response;
        const snapshot = await response.json();
        snapshot.state.conversations.push({ id: 'source-ding-chat', botId: bot, source: 'dingtalk:fixture', workdir: '/tmp', created });
        snapshot.state.messages.push({ id: 'source-ding-message', conversationId: 'source-ding-chat', role: 'user', text: 'Earlier DingTalk chat', created });
        return Response.json(snapshot);
      };
      void 0;
    }`);
    const openDingTalkConversation = async (status) => {
      await click(a, "document.querySelector('.profile-button')");
      await button(a, "Settings");
      await click(a, "document.querySelector('.settings-layout > nav button:nth-child(3)')");
      try {
        await click(a, "document.querySelector('.dingtalk-row')");
      } catch (error) {
        console.error("DingTalk settings", await evaluate(a, "[document.visibilityState, document.querySelector('.settings-content')?.innerText, typeof window.restoreChannelFetch]"));
        throw error;
      }
      await shown(a, `document.querySelector('.dingtalk-status')?.textContent === ${JSON.stringify(status)}`);
      await button(a, "DingTalk conversations");
      await click(a, "document.querySelector('.dingtalk-row')");
      await shown(a, "document.querySelector('.channel-transcript')?.textContent.includes('Earlier DingTalk chat')");
    };
    await openDingTalkConversation("Connected");
    await openMigration(a, migrationBot, "B");
    await shown(a, `(${movePicker})?.textContent.trim() === 'B Default (default)'`);
    assert.doesNotMatch(await evaluate(a, "document.querySelector('.migration-runtime').textContent"), /will become the default/);
    await click(a, movePicker);
    await click(a, moveOption("B Other"));
    await shown(a, "document.querySelector('.migration-runtime')?.textContent.includes('The selected model will become the default for Codex.')");
    await button(a, "Move conversation");
    await shown(a, "!document.querySelector('.migration-dialog')");
    await shown(a, `${row(migrationBot + " · B")}?.getAttribute('aria-current') === 'page'`);
    await shown(a, `!${row(migrationBot)}`);
    await shown(a, "document.querySelector('#sync-draft')?.textContent === 'Draft travels with the selected conversation'");
    await shown(b, grouped(migrationBot, migrationGroup, "This device"));
    await shown(a, grouped(migrationBot + " · B", migrationGroup, "B"));
    await shown(c, grouped(migrationBot + " · B", migrationGroup, "B"));
    await shown(b, `!${row(migrationBot + " · A")}`);
    await evaluate(a, "window.dingTalkArchived = true");
    await openDingTalkConversation("Moved to another device");
    assert.equal(await evaluate(a, "!!document.querySelector('.desktop-sync')"), false, "opening archived DingTalk history stays on the source transcript");
    await evaluate(a, "window.restoreChannelFetch()");
    const destination = (await request(b.service, "/state")).state;
    const destinationBot = destination.bots.find((item) => item.name === migrationBot);
    assert.equal(destinationBot.model, "B-other");
    assert.equal((await request(b.service, "/runtimes/codex/models")).find(({ isDefault }) => isDefault)?.id, "B-other");
    const mainScope = destination.conversations.find((item) => item.botId === destinationBot.id && !item.source).id;
    const channelScope = destination.conversations.find((item) => item.botId === "same-bot-id" && !item.source).id;
    await evaluate(a, `{
      const fetch = window.fetch;
      const botId = ${JSON.stringify(destinationBot.id)};
      const mainScope = ${JSON.stringify(mainScope)};
      const channelScope = ${JSON.stringify(channelScope)};
      const created = new Date().toISOString();
      const dingTalkConversations = [{ id: channelScope, kind: 'direct', created }];
      const oldCreated = new Date(Date.now() - 86400000).toISOString();
      let historyCursor;
      window.restoreRemoteChannelFetch = () => { window.fetch = fetch; };
      window.fetch = async (url, options) => {
        if (String(url).includes('/conversations/' + mainScope + '/history?before=older-fixture') && historyCursor) {
          return Response.json({ cursor: historyCursor, before: '', messages: [{
            id: 'migrated-older-message', kind: 'message', botId, conversationId: mainScope, position: oldCreated, revision: 1,
            value: { role: 'assistant', text: 'Older migrated message', created: oldCreated, historical: true, files: ['migrated-older-file'] },
          }], files: [{
            id: 'migrated-older-file', kind: 'file', botId, conversationId: mainScope, position: oldCreated, revision: 1,
            value: { name: 'older-attachment.txt', checksum: 'fixture', size: 4 },
          }] });
        }
        const response = await fetch(url, options);
        if (response.ok && String(url).includes('/sync/v1/conversations/' + mainScope + '/monitored-messages?')) {
          const before = new URL(url, location.origin).searchParams.get('before');
          return Response.json(before ? { messages: [
            { id: 'old', routineId: 'monitor', kind: 'direct', receivedAt: oldCreated },
          ] } : { before: 'recent', messages: [
            { id: 'recent', routineId: 'monitor', kind: 'mention', receivedAt: created, message: { sender: 'Alex', text: 'Group update from B' } },
          ] });
        }
        const scope = String(url).match(/\\/sync\\/v1\\/conversations\\/([^/?]+)(?:\\?|$)/)?.[1];
        if (!response.ok || scope !== mainScope && scope !== channelScope) return response;
        const detail = await response.json();
        const channel = scope === channelScope;
        if (!channel) historyCursor = detail.cursor;
        return Response.json({ ...detail, botId, channel, dingTalkConversations, before: channel ? detail.before : 'older-fixture',
          routines: [{ id: 'monitor', kind: 'routine', botId, conversationId: mainScope, revision: 1,
            value: { name: 'Team events', eventTrigger: { kind: 'dingtalk_event' }, enabled: true, stateVersion: 1 } }],
          messages: channel ? [{ id: 'remote-ding-message', kind: 'message', botId, conversationId: scope, revision: 1,
            value: { role: 'user', text: 'Migrated DingTalk transcript', created, historical: true } }] : detail.messages,
        });
      };
      void 0;
    }`);
    await click(a, row(migrationBot + " · B"));
    try {
      await shown(a, "document.querySelector('.desktop-sync .transcript')");
      await evaluate(a, "document.querySelector('.desktop-sync .transcript').scrollTop = 0");
      await shown(a, "document.querySelector('[data-message-id=migrated-older-message] .message-files button')?.textContent === 'older-attachment.txt'");
      await shown(a, "document.querySelectorAll('.desktop-sync .channel-history-link').length === 2");
      await button(a, "Monitored messages");
      await shown(a, "document.querySelector('.desktop-sync .channel-transcript.monitored-list')?.innerText.includes('Group update from B')");
      assert.ok(await evaluate(a, `(() => {
        const row = document.querySelector('.desktop-sync .monitored-list .channel-author-group');
        const avatar = row.querySelector('.channel-author-avatar').getBoundingClientRect();
        const bubble = row.querySelector('.message-body').getBoundingClientRect();
        return avatar.left === row.getBoundingClientRect().left && avatar.right < bubble.left &&
          bubble.left === row.querySelector('.channel-author-messages').getBoundingClientRect().left;
      })()`), "A group mention received by the paired device belongs on the left");
      assert.equal(await evaluate(a, "!!document.querySelector('dialog[open], .desktop-sync .composer-dock')"), false);
      await click(a, "document.querySelector('.monitored-list .chat-column > .secondary')");
      await shown(a, "document.querySelector('.monitored-list')?.innerText.includes('Message content was not retained')");
      assert.equal(await evaluate(a, "document.querySelectorAll('.monitored-list article').length"), 2);
      assert.ok(await evaluate(a, "document.querySelector('.monitored-list article').innerText.includes('Message content was not retained')"));
      await click(a, "document.querySelector('.desktop-sync .monitored-messages .exchange-footer button')");
      await shown(a, "document.querySelector('.desktop-sync .channel-history-link')");
      await click(a, "document.querySelector('.desktop-sync .channel-history-link')");
      await shown(a, "document.querySelector('.desktop-sync .channel-transcript')?.textContent.includes('Migrated DingTalk transcript')");
      assert.equal(await evaluate(a, "!!document.querySelector('.desktop-sync .channel-history-link')"), false);
      await shown(a, `${row(migrationBot + " · B")}?.getAttribute('aria-current') === 'page'`);
      assert.equal(await evaluate(a, "!!document.querySelector('.desktop-sync .composer-dock')"), false);
      await click(a, `document.querySelector(${JSON.stringify(`.desktop-sync [aria-label="Open chat with ${migrationBot}"]`)})`);
      await shown(a, "document.querySelector('.desktop-sync .channel-history-link')");
      await click(a, "document.querySelector('.desktop-sync .channel-history-link')");
      await shown(a, "document.querySelector('.desktop-sync .channel-transcript')?.textContent.includes('Migrated DingTalk transcript')");
      await openMigration(a, migrationBot + " · B", "This device");
      await shown(a, `(${movePicker})?.textContent.trim() === 'A Default (default)'`);
      await button(a, "Move conversation");
      await shown(a, "!document.querySelector('.migration-dialog')");
      await shown(a, `${row(migrationBot)}?.getAttribute('aria-current') === 'page'`);
    } finally {
      await evaluate(a, "window.restoreRemoteChannelFetch()");
    }
    await shown(a, `!${row(migrationBot + " · B")}`);
    await shown(a, "document.querySelector('.composer [contenteditable]')?.textContent === 'Draft travels with the selected conversation'");
    await shown(a, grouped(migrationBot, migrationGroup, "This device"));
    await shown(b, grouped(migrationBot + " · A", migrationGroup, "A"));
    await shown(c, grouped(migrationBot + " · A", migrationGroup, "A"));

    const avatar = (label) => `(() => {
      const icon = ${row(label)}.querySelector('.bot-avatar');
      return [icon?.getAttribute('fill'), icon?.querySelector('path')?.getAttribute('d')];
    })()`;
    assert.deepEqual(await evaluate(a, avatar("b1 · B")), await evaluate(b, avatar("b1")));
    const chatLayout = `(() => {
      const chat = document.querySelector('main.main:not([hidden])');
      return ['.chat-header', '.chat-column', '.composer', '.send-button'].map((selector) => {
        const element = chat.querySelector(selector);
        return [Math.round(element.getBoundingClientRect().width), getComputedStyle(element).borderRadius];
      });
    })()`;
    await click(a, row("a1"));
    await shown(a, "document.querySelector('main:not([hidden]) .chat-pill-name')?.textContent === 'a1'");
    const localChatLayout = await evaluate(a, chatLayout);
    const bReads = (method, path) => a.requests.filter(([verb, target, status]) => verb === method && target === bSync + path && status === 200).length;
    const beforeSelection = bReads("POST", "/subscriptions");
    await click(a, row("b1 · B"));
    await shown(a, "document.querySelector('.desktop-sync .chat-pill-name')?.textContent === 'b1'");
    assert.deepEqual(await evaluate(a, chatLayout), localChatLayout);
    assert.ok(await evaluate(a, "!!document.querySelector('.desktop-sync .chat-pill .bot-avatar')"));
    assert.ok(await evaluate(a, "!!document.querySelector('.desktop-sync .model-pill svg')"));
    const remoteRow = ".bot-row[aria-label^='b1 · B']";
    await waitFor(() => bReads("POST", "/subscriptions") > beforeSelection, "B's selected conversation subscription");
    await shown(a, row("b1 · B"));
    await evaluate(a, `(() => {
      const label = () => document.querySelector(${JSON.stringify(remoteRow)})?.getAttribute('aria-label');
      const state = [label()];
      const observer = new MutationObserver(() => state.push(label()));
      observer.observe(document.querySelector('.sidebar'), { attributes: true, attributeFilter: ['aria-label'], childList: true, subtree: true });
      window.readRemoteRowStates = () => {
        observer.disconnect();
        return [...new Set(state)];
      };
    })()`);
    const before = bReads("POST", "/subscriptions");
    const shellReads = bReads("GET", "/shell");
    await click(a, row("a1"));
    await shown(a, "document.querySelector('main:not([hidden]) .chat-pill-name')?.textContent === 'a1'");
    await waitFor(() => bReads("POST", "/subscriptions") > before, "B's sidebar subscription after switching away");
    await shown(a, row("b1 · B"));
    await click(a, row("b1 · B"));
    await shown(a, "document.querySelector('.desktop-sync .chat-pill-name')?.textContent === 'b1'");
    await shown(a, row("b1 · B"));
    await waitFor(() => bReads("POST", "/subscriptions") > before + 1, "B's subscription after switching back");
    assert.equal(bReads("GET", "/shell"), shellReads, "switching preserves B's sidebar snapshot");
    assert.deepEqual(await evaluate(a, "window.readRemoteRowStates()"), ["b1 · B"],
      "switching conversations must keep the reachable device online in the sidebar");
    await click(a, "document.querySelector('.sidebar [aria-label=Add]')");
    await click(a, "document.querySelector('.sidebar-add-menu:popover-open [aria-label=\"Create Bot\"]')");
    await shown(a, "document.querySelector('[aria-label=\"Owning device\"]').textContent.trim() === 'This device'");
    await click(a, "document.querySelector('[aria-label=\"Owning device\"]')");
    await click(a, "[...document.querySelectorAll('[aria-label=\"Owning device\"]:popover-open [role=option]')].find(el => el.textContent.trim() === 'B')");
    await input(a, "document.querySelector('.bot-form input.bot-name')", "Owned by B");
    await click(a, "document.querySelector('.bot-form [aria-label=\"Teal\"]')");
    await shown(a, "document.querySelector('.bot-form [aria-label=\"Agent\"]').textContent.includes('Codex')");
    await click(a, "document.querySelector('.bot-form .primary:not(:disabled)')");
    await shown(a, row("Owned by B · B"));
    await shown(b, row("Owned by B"));
    await shown(c, row("Owned by B · B"));
    for (const device of devices) {
      const state = (await request(device.service, "/state")).state;
      const created = state.bots.filter((bot) => bot.name === "Owned by B");
      assert.equal(created.length, device === b ? 1 : 0);
      if (device === b) assert.equal(created[0].color, "teal");
    }

    await stop(a.service);
    await shown(c, row("a1 · A · Offline"));
    await click(b, row("b1"));
    await click(c, row("b1 · B"));
    await shown(c, "document.querySelector('#sync-draft')?.isContentEditable");
    await enterRemoteDraft(c, "Continue without A");
    await click(c, remoteSend);
    await shown(c, "[...document.querySelectorAll('.desktop-sync .message.user')].some(message => message.textContent.includes('Continue without A'))");
    await shown(b, `document.querySelector('main:not([hidden]) .reply-step-text')?.textContent === ${JSON.stringify(pairedNote)}`);
    await shown(c, `document.querySelector('.desktop-sync .reply-step-text[data-in-progress=true]')?.textContent === ${JSON.stringify(pairedNote)}`);
    await shown(b, "document.querySelector('main:not([hidden]) .composer .send-button .lucide-pause')");
    await shown(c, "document.querySelector('.desktop-sync .composer .send-button .lucide-pause')");
    await click(c, row("c1"));
    await shown(c, "document.querySelector('main:not([hidden]) .chat-pill-name')?.textContent === 'c1'");
    await click(c, row("b1 · B"));
    await shown(c, "document.querySelector('.desktop-sync .chat-pill-name')?.textContent === 'b1'");
    assert.equal(await evaluate(c, "document.querySelector('.desktop-sync .reply-step-text[data-in-progress=true]')?.textContent"), pairedNote,
      "the first view after switching back includes the background progress");
    assert.ok(await evaluate(c, `(() => {
      const feedback = document.querySelector('.desktop-sync .reply-feedback').getBoundingClientRect();
      const composer = document.querySelector('.desktop-sync .composer').getBoundingClientRect();
      return composer.top - feedback.bottom >= 0 && composer.top - feedback.bottom <= 24;
    })()`), "live progress on the paired device sits just above the composer");
    await click(c, "document.querySelector('.desktop-sync .model-pill:enabled')");
    await click(c, `[...document.querySelectorAll('.desktop-sync .model-menu:popover-open [role=option]:enabled')]
      .find(el => el.textContent.trim() === 'B Default')`);
    await shown(b, "document.querySelector('main:not([hidden]) .model-pill:enabled span')?.textContent === 'B Default'");
    await shown(c, "document.querySelector('.desktop-sync .model-pill:enabled span')?.textContent === 'B Default'");
    await evaluate(c, "document.querySelector('.desktop-sync .model-menu').hidePopover()");
    assert.equal((await request(b.service, "/state")).state.runs.find(run => run.goal === "Continue without A").model, "B-other");
    await enterRemoteDraft(c, "Use the new model");
    await click(c, "document.querySelector('.desktop-sync .send-button[aria-label=\"Send message\"]:enabled')");
    const bHistory = await waitFor(async () => {
      const history = (await request(b.service, "/state")).state.messages;
      const user = history.find((message) => message.text === "Continue without A");
      const followup = history.find((message) => message.text === "Use the new model");
      if (!followup) return;
      assert.equal(followup.runId, user.runId);
      return user && history.find((message) => message.runId === user.runId && message.text === "Executed on B");
    }, "B committed the user's message and reply");
    assert.equal(bHistory.role, "assistant");
    await shown(c, "document.querySelector('.desktop-sync')?.textContent.includes('Continue without A') && document.querySelector('.desktop-sync')?.textContent.includes('Executed on B')");
    await shown(c, "[...document.querySelectorAll('.desktop-sync .message.user .message-body')].some((message) => message.textContent.includes('Continue without A')) && document.querySelector('.desktop-sync .message.assistant .message-body')?.textContent.includes('Executed on B')");
    await shown(c, "!document.querySelector('.desktop-sync .reply-feedback')");
    assert.ok(!(await request(c.service, "/state")).state.messages.some((message) => message.text === "Continue without A"));
    const copyButton = 'main:not([hidden]) .chat-header [aria-label="Continue on another host"]';
    assert.equal(await evaluate(c, `!!document.querySelector(${JSON.stringify(copyButton)})`), false);
    await shown(b, "document.querySelector('main:not([hidden]) .transcript')?.textContent.includes('Continue without A')");
    assert.equal(await evaluate(b, `!!document.querySelector(${JSON.stringify(copyButton)})`), false);

    await stop(b.service);
    await shown(c, row("b1 · B · Offline"));
    await shown(c, "document.querySelector('.desktop-sync')?.textContent.includes('Continue without A')");
    await shown(c, "[...document.querySelectorAll('.desktop-sync .message.assistant')].some((message) => message.textContent.includes('Executed on B') && message.querySelector(':scope > .bot-avatar'))");
    const offlineText = "Draft while B is offline";
    await shown(c, "document.querySelector('.desktop-sync .connection-banner') && document.querySelector('#sync-draft')?.isContentEditable");
    await shown(c, "document.querySelector('.desktop-sync .model-pill:disabled') && !document.querySelector('.desktop-sync .model-menu:popover-open')");
    await enterRemoteDraft(c, offlineText);
    const draftRetained = `document.querySelector('#sync-draft')?.textContent === ${JSON.stringify(offlineText)}`;
    await shown(c, draftRetained);
    assert.equal(await evaluate(c, "document.querySelector('.desktop-sync .send-button')?.disabled"), true,
      "the send button must be disabled while B is offline");
    const sendTooltip = `(() => {
      const { x, y, width, height } = document.querySelector('.desktop-sync .send-button').getBoundingClientRect();
      return document.elementFromPoint(x + width / 2, y + height / 2)?.closest('[title]')?.title;
    })()`;
    assert.equal(await evaluate(c, sendTooltip), "Reconnect to the host to send messages.");
    await evaluate(c, `document.querySelector('#sync-draft').dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true }))`);
    assert.equal(await evaluate(c, draftRetained), true);
    assert.equal(await evaluate(c, `[...document.querySelectorAll('.desktop-sync .sync-queued-message, .desktop-sync .message.user')].some(el => el.textContent.includes(${JSON.stringify(offlineText)}))`), false);
    b.service = await launch(b.dir);
    services.push(b.service);
    await b.win.loadURL(b.service.url + "/#token=" + b.service.token);
    await shown(b, row("b1"));
    await shown(c, row("b1 · B"));
    await shown(c, `${draftRetained} && ${remoteSend}`);
    assert.equal(await evaluate(c, sendTooltip), "Send message");
    assert.ok(!(await request(b.service, "/state")).state.messages.some((message) => message.text === offlineText));
    await click(c, remoteSend);
    await waitFor(async () => {
      const history = (await request(b.service, "/state")).state.messages;
      const sent = history.filter((message) => message.text === offlineText);
      assert.ok(sent.length <= 1, "the draft must be delivered once after the user sends it");
      return sent.length === 1 && history.some((message) => message.runId === sent[0].runId && message.text === "Executed on B");
    }, "B received the draft sent after reconnecting");

    await click(b, "document.querySelector('.profile-button')");
    await button(b, "Settings");
    await button(b, "Devices");
    await click(b, "[...document.querySelectorAll('.device-member-row')].find(el => el.querySelector('strong')?.textContent === 'C')");
    await button(b, "Remove device");
    await shown(b, "document.querySelector('.device-confirmation:modal') && document.activeElement.textContent.trim() === 'Cancel'");
    await button(b, "Cancel");
    await shown(b, "document.querySelector('.device-heading h3')?.textContent === 'C'");
    await button(b, "Remove device");
    await button(b, "Confirm");
    await shown(c, "!document.querySelector('.sidebar-machine')");
    await shown(c, row("c1"));
    await click(b, "document.querySelector('[role=switch]:checked')");
    await button(b, "Cancel");
    await shown(b, "document.querySelector('[role=switch]:checked')");
    await click(b, "document.querySelector('[role=switch]:checked')");
    await button(b, "Confirm");
    await shown(b, "document.querySelector('[role=switch]:not(:checked)')");
    await shown(b, row("b1"));
    assert.deepEqual(attemptedNetwork, []);
  } catch (error) {
    console.error(error);
    for (const device of devices) {
      const { service, name, errors } = device;
      if (service.child.exitCode !== null || service.child.signalCode !== null) continue;
      const group = await request(service, "/device-sync/group").catch(() => null);
      console.error(name, "Bots", await evaluate(device, "[...document.querySelectorAll('.bot-row')].map(el => el.getAttribute('aria-label'))").catch(() => []),
        "members", group?.members.map(({ name, online }) => ({ name, online })), "renderer", errors.slice(-8),
        "requests", device.requests.slice(-16));
      for (const peer of group?.members ?? []) {
        const response = await fetch(service.url + "/v1/device-sync/client/environments/" + peer.id + "/sync/v1/shell", { headers: {
          Authorization: "Bearer " + service.token, "X-Yobo-Profile": peer.profile, "X-Yobo-Host-Key": peer.publicKey,
        } }).catch(() => null);
        console.error(name + " → " + peer.name, response?.status);
      }
    }
    process.exitCode = 1;
    throw error;
  } finally {
    for (const device of devices) device.win.destroy();
    await Promise.all(services.map(stop));
    await fs.rm(temp, { recursive: true, force: true });
    setImmediate(() => app.exit(process.exitCode || 0));
  }
});
