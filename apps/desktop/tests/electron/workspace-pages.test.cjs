const assert = require("node:assert/strict");
const test = require("node:test");
const fs = require("node:fs");
const os = require("node:os");
const path = require("node:path");
const { spawn } = require("node:child_process");
const seedState = require("./seed-state.cjs");
const { app, BrowserWindow } = require("electron");

const temp = fs.mkdtempSync(path.join(os.tmpdir(), "yobo-pages-"));
app.on("window-all-closed", () => {});

test("built workspace pages through a migrated database and locates a quoted message outside the page", async () => {
  const repo = path.resolve(__dirname, "../../../..");
  let win, backend, exitCode = 0;
  try {
    await app.whenReady();
    win = new BrowserWindow({ width: 1180, height: 850, show: false, webPreferences: { backgroundThrottling: false } });
    const { serverName } = require("../../main/service.cjs");
    const executable = path.join(repo, "dist", serverName);
    const staticDir = path.join(repo, "apps", "dist");
    const dataDir = path.join(temp, "data");
    fs.mkdirSync(dataDir);
    const absent = path.join(temp, "absent");
    const created = new Date().toISOString();
    const initial = {
      bots: [{ id: "first", name: "First", engine: "codex" }, { id: "second", name: "Second", engine: "codex" }],
      conversations: ["first", "second"].map(id => ({ id, botId: id, workdir: temp, created })),
      messages: Array.from({ length: 551 }, (_, i) => ({ id: "m" + i, conversationId: "first", role: i === 0 ? "user" : "assistant", created,
        text: "entry " + i, unread: i === 1, quote: i === 550 ? { messageId: "m0", text: "entry 0" } : undefined })),
      settings: { workdir: temp, language: "en", theme: "light", codexPath: absent, deepseekPath: absent, qoderPath: absent },
    };
    seedState(dataDir, initial);
    const launch = () => new Promise((resolve, reject) => {
      backend = spawn(executable, ["--data-dir", dataDir, "--static", staticDir], { stdio: ["ignore", "pipe", "pipe"] });
      let buffer = "", errors = "";
      backend.stderr.on("data", (data) => { errors += data; });
      backend.stdout.on("data", (data) => { buffer += data; try { const value = JSON.parse(buffer.split("\n")[0]); if (value.url) resolve(value); } catch {} });
      backend.once("error", reject);
      backend.once("exit", (code, signal) => reject(Error(errors || `Service exited: ${code ?? signal}`)));
    });
    const connection = await launch();
    const state = async () => {
      const response = await fetch(connection.url + "/v1/state", { headers: { Authorization: "Bearer " + connection.token } });
      assert.equal(response.status, 200);
      return (await response.json()).state;
    };
    const failures = [];
    win.webContents.on("console-message", (event) => { if (event.level === "error") failures.push(event.message); });
    const run = (code) => win.webContents.executeJavaScript(code).catch((error) => { throw Error("Renderer script failed: " + code, { cause: error }); });
    const waitFor = (predicate) => run(`new Promise((resolve,reject)=>{const start=Date.now();const poll=()=>{if(${predicate})resolve();else if(Date.now()-start>6000)reject(Error('Timed out: '+${JSON.stringify(predicate)}));else setTimeout(poll,25)};poll()})`);

    await win.loadURL(connection.url + "#token=" + connection.token);
    const count = "document.querySelectorAll('.transcript [data-read-message]').length";
    await waitFor(count + " === 100");
    assert.equal(await run("!!document.getElementById('chat-message-m451')"), true);
    assert.equal(await run("!!document.getElementById('chat-message-m0')"), false);
    await run("document.querySelector('.transcript button.secondary').click()");
    await waitFor(count + " === 200");
    assert.equal(await run("!!document.getElementById('chat-message-m351')"), true);
    assert.equal(await run("document.querySelector('#chat-message-m550 .quote-preview strong')?.textContent"), "Me");
    await run("document.querySelector('#chat-message-m550 button.quote-preview').click()");
    await waitFor(count + " === 300 && document.activeElement.id === 'chat-message-m0'");
    const click = label => run(`Array.from(document.querySelectorAll('.transcript button')).find(b => b.textContent === ${JSON.stringify(label)}).click()`);
    await run(`(async () => {
      await document.fonts.ready;
      document.getElementById('chat-message-m299').scrollIntoView({ block: 'end', behavior: 'instant' });
      await new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)));
    })()`);
    const anchorTop = "document.getElementById('chat-message-m299').getBoundingClientRect().top";
    const top = await run(anchorTop);
    await click("Load newer messages");
    await waitFor(count + " === 300 && !!document.getElementById('chat-message-m399')");
    assert.equal(await run("!!document.getElementById('chat-message-m0')"), false);
    await waitFor(`Math.abs(${anchorTop} - ${top}) < 2`);
    await run("document.querySelector('.transcript').scrollTop = 0");
    await click("Load older messages");
    await waitFor("!!document.getElementById('chat-message-m0')");
    await click("Back to latest messages");
    await waitFor(count + " === 100 && !!document.getElementById('chat-message-m550')");
    await waitFor("document.querySelector('.transcript').scrollHeight - document.querySelector('.transcript').clientHeight - document.querySelector('.transcript').scrollTop < 2");
    await run("document.querySelector('.bot-row[aria-label=Second]').click()");
    await waitFor("document.querySelector('.main:not([hidden]) .empty-chat')");
    await run("document.querySelector('.housekeeper').click()");
    await waitFor(count + " === 100");
    assert.equal(await run("document.querySelector('#chat-message-m549 .message-content').textContent"), "entry 549",
      "returning to a Bot shows the reply before its sidebar preview in full");
    const all = await state();
    assert.equal(all.messages.length, 551);
    assert.equal(all.messages[1].unread, true, "a hidden window must not acknowledge a prefetched page");
    assert.deepEqual(failures, []);
  } catch (error) {
    console.error(error);
    exitCode = 1;
    process.exitCode = 1;
    throw error;
  } finally {
    win?.destroy();
    if (backend?.pid && backend.exitCode === null && backend.signalCode === null) {
      await new Promise(resolve => { backend.once("exit", resolve); backend.kill("SIGTERM"); });
    }
    fs.rmSync(temp, { recursive: true, force: true });
    setImmediate(() => app.exit(exitCode));
  }
});
