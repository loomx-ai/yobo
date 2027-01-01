const assert = require("node:assert/strict");
const { spawn } = require("node:child_process");
const { once } = require("node:events");
const fs = require("node:fs");
const path = require("node:path");
const { setTimeout: delay } = require("node:timers/promises");
const { app, BrowserWindow, ipcMain } = require("electron");
const { serverName } = require("../../main/service.cjs");
const seedState = require("./seed-state.cjs");

async function exercise() {
  await app.whenReady();
  const root = path.resolve(__dirname, "../../../..");
  const directory = fs.mkdtempSync(path.join(app.getPath("userData"), "update-"));
  seedState(directory, {
    bots: [{ id: "yobo", name: "Yobo", engine: "codex" }, { id: "notes", name: "Notes", engine: "codex" }],
    conversations: ["yobo", "notes"].map(id => ({ id, botId: id, workdir: directory, created: new Date().toISOString() })),
    settings: { language: "en", theme: "light", workdir: directory, codexPath: path.join(directory, "missing") },
  });
  const child = spawn(path.join(root, "dist", serverName), ["--data-dir", directory, "--static", path.join(root, "apps/dist")]);
  child.stderr.resume();
  const window = new BrowserWindow({
    width: 1050, height: 720, show: false,
    webPreferences: {
      preload: path.resolve(__dirname, "../../preload.cjs"), backgroundThrottling: false,
      additionalArguments: ["--yobo-updates"],
    },
  });
  const contents = window.webContents;
  const run = script => contents.executeJavaScript(script, true);
  async function waitFor(predicate) {
    for (let count = 0; count < 160; count++) {
      if (await run(predicate)) return;
      await delay(50);
    }
    throw Error(`Timed out waiting for ${predicate}`);
  }
  const capture = async name => {
    if (!process.env.YOBO_UPDATE_OUTPUT) return;
    contents.invalidate();
    await delay(500);
    const image = await contents.capturePage();
    fs.writeFileSync(path.join(process.env.YOBO_UPDATE_OUTPUT, `${name}.png`), image.resize({ width: 1050 }).toPNG());
  };
  const downloads = [], restarts = [];
  const release = { current: "0.9.9", version: "0.10.0", size: 86000000 };
  let current, restored;
  const publish = (phase, received) => {
    current = { ...release, phase, received };
    contents.send("yobo-update-changed", current);
  };
  ipcMain.handle("yobo-update-status", () => current);
  ipcMain.handle("yobo-update-resume", () => restored);
  ipcMain.handle("yobo-update-download", (_event, version) => {
    downloads.push(version);
    publish("downloading", 0);
  });
  ipcMain.handle("yobo-update-finish", (_event, version, context) => {
    restarts.push({ version, ...context });
    publish("restarting");
  });
  for (const channel of ["yobo-menu-locale", "statistics", "take-device-notification-click", "take-assistant-notification-click"])
    ipcMain.handle(channel, () => undefined);
  try {
    const [line] = await once(child.stdout, "data");
    const session = JSON.parse(line.toString().split("\n")[0]);
    const url = session.url + "/#token=" + session.token;
    await window.loadURL(url);
    await waitFor("document.querySelector('.sidebar-bottom') !== null");
    const trigger = "document.querySelector('.update-button')";
    const modal = "document.querySelector('.update-modal[open]')";
    assert.equal(await run(trigger), null);
    publish("available");
    if (process.platform !== "darwin") {
      assert.equal(await run("window.desktop.updates"), undefined);
      return;
    }
    await waitFor(`${trigger} !== null`);
    assert.ok(await run(`${trigger}.nextElementSibling.getAttribute('aria-label') === 'Apps'`));
    await capture("available");
    await run(`${trigger}.focus(); ${trigger}.click()`);
    await waitFor(`${modal} !== null`);
    assert.match(await run(`${modal}.textContent`), /0\.9\.9.*0\.10\.0.*86 MB/);
    assert.ok(await run(`(() => {
      const rect = ${modal}.getBoundingClientRect();
      return Math.abs(rect.left + rect.width / 2 - innerWidth / 2) < 1 && Math.abs(rect.top + rect.height / 2 - innerHeight / 2) < 1;
    })()`));
    await capture("confirm");
    await run(`${modal}.querySelector('.secondary').click()`);
    await waitFor(`!${modal} && document.activeElement === ${trigger}`);
    assert.deepEqual(downloads, []);
    await run(`${trigger}.click()`);
    await waitFor(`${modal} !== null`);
    await run(`${modal}.querySelector('.primary').click()`);
    await waitFor(`!${modal} && ${trigger}.dataset.phase === 'downloading'`);
    publish("downloading", 43000000);
    await waitFor("document.querySelector('[role=progressbar]')?.getAttribute('aria-valuenow') === '50'");
    await run(`${trigger}.click()`);
    assert.deepEqual(downloads, [release.version]);
    assert.match(await run(`${trigger}.getAttribute('aria-label')`), /50%.*43 \/ 86 MB/);
    await capture("progress");
    await run("localStorage.setItem('yobo-sidebar-width','88'); localStorage.setItem('yobo-bot','notes')");
    await window.loadURL("about:blank");
    await window.loadURL(url);
    await waitFor("document.querySelector('.sidebar-collapsed .update-ring')?.textContent === '50%'");
    await run("document.documentElement.dataset.theme = 'dark'");
    await capture("collapsed");
    publish("failed");
    await waitFor(`${trigger}.dataset.phase === 'failed'`);
    await run(`${trigger}.click()`);
    await waitFor(`${trigger}.dataset.phase === 'downloading'`);
    assert.deepEqual(downloads, [release.version, release.version]);
    publish("waiting");
    await waitFor(`${trigger}.dataset.phase === 'waiting'`);
    assert.deepEqual(restarts, []);
    const composer = "document.querySelector('.composer [contenteditable=true]')";
    await waitFor(`${composer} !== null`);
    await run(`${composer}.focus(); document.execCommand('insertText', false, 'Draft before restart')`);
    await waitFor(`${composer}.textContent === 'Draft before restart'`);
    publish("ready");
    await waitFor(`${trigger}.dataset.phase === 'restarting'`);
    assert.equal(restarts.length, 1);
    assert.equal(restarts[0].version, release.version);
    assert.equal(restarts[0].botId, "notes");
    assert.equal(restarts[0].draft, "Draft before restart");
    restored = restarts[0];
    current = undefined;
    await run("localStorage.removeItem('yobo-bot')");
    await window.loadURL("about:blank");
    await window.loadURL(url);
    await waitFor("document.querySelector('.update-success')?.textContent.includes('0.10.0')");
    await waitFor("localStorage.getItem('yobo-bot') === 'notes'");
    await waitFor(`${composer}?.textContent === 'Draft before restart'`);
    assert.equal(await run(trigger), null);
  } finally {
    window.destroy();
    if (child.exitCode === null && child.signalCode === null) {
      const exited = once(child, "exit");
      child.kill();
      await exited;
    }
  }
}

app.on("window-all-closed", () => {});
exercise().then(() => {
  console.log("Desktop update regression passed");
  app.exit(0);
}, error => {
  console.error(error);
  app.exit(1);
});
