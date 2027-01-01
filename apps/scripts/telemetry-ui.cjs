const assert = require("node:assert/strict");
const path = require("node:path");
const fs = require("node:fs");
const { setTimeout: delay } = require("node:timers/promises");
const { app, BrowserWindow, ipcMain } = require("electron");
const { install, readChoice } = require("../desktop/main/telemetry.cjs");
const simplified = require("../shared/locales/zh-CN.json");
const traditional = require("../shared/locales/zh-TW.json");
const labels = key => [key, simplified[key], traditional[key]];

app.disableHardwareAcceleration();
let stage = 0;
async function run() {
  const local = JSON.parse(fs.readFileSync(0, "utf8"));
  assert.match(local.url, /^http:\/\/127\.0\.0\.1:\d+$/);
  assert.ok(local.statistics.dir.startsWith(process.env.HOME + path.sep));
  app.setPath("home", process.env.HOME);
  await app.whenReady();
  const main = new BrowserWindow({
    width: 1160, height: 780,
    webPreferences: { contextIsolation: true, sandbox: true, preload: path.resolve(__dirname, "../desktop/preload.cjs") },
  });
  main.webContents.session.webRequest.onBeforeRequest((details, done) => {
    done({ cancel: !details.url.startsWith(local.url + "/") && !details.url.startsWith("data:") });
  });
  ipcMain.handle("yobo-menu-locale", () => undefined);
  ipcMain.handle("yobo-background-status", () => ({ supported: false, enabled: false }));
  ipcMain.handle("take-assistant-notification-click", () => undefined);
  ipcMain.handle("take-device-notification-click", () => undefined);
  const bridge = install({
    app: { isPackaged: true, getVersion: () => local.statistics.version },
    ipcMain, stable: true, session: () => local, host: () => "child", locale: () => "en",
    validate(event) { assert.equal(event.sender, main.webContents); assert.equal(new URL(event.senderFrame.url).origin, local.url); },
  });
  const read = code => main.webContents.executeJavaScript(code);
  async function until(code) {
    for (let index = 0; index < 120; index++) {
      if (await read(code)) return;
      await delay(50);
    }
    throw Error("UI timeout");
  }
  const notice = `document.querySelector(".statistics-notice")`;
  const privacy = `document.querySelector(".settings-content .statistics")`;
  const toggle = `document.querySelector('.settings-content .statistics [role="switch"]')`;
  const database = path.join(local.statistics.dir, "telemetry.sqlite");
  async function openPrivacy() {
    await until(`!!document.querySelector('.profile-button')`);
    await read(`document.querySelector('.profile-button').click()`);
    const settings = `Array.from(document.querySelectorAll('#profile-menu button')).find(button => ${JSON.stringify(labels("Settings"))}.includes(button.textContent.trim()))`;
    await until(`!!${settings}`);
    await read(`${settings}.click()`);
    await until(`!!${toggle} && !${toggle}.disabled`);
    const currentPage = await read(`document.querySelector('.settings-layout nav [aria-current="page"]').textContent.trim()`);
    assert.ok(labels("General").includes(currentPage));
    assert.ok(await read(`${privacy}.closest("section").matches(":last-of-type")`), "Privacy should be the last section in General");
  }
  const load = () => main.loadURL(local.url + "/#token=" + local.token);
  stage = 1;
  await load();
  stage = 2;
  await until(`!!document.querySelector(".app") && window.desktop.statistics("status").then(status => status.enabled)`);
  assert.ok(await read(`!${notice}`));
  assert.equal(readChoice(local.statistics.dir), "on");
  stage = 3;
  await openPrivacy();
  assert.equal(await read(`${toggle}.checked`), true);
  await read(`${privacy}.querySelector('button[aria-expanded]').click()`);
  await until(`${privacy}?.querySelector("pre")?.textContent.includes("distinct_id")`);
  const preview = await read(`${privacy}.querySelector("pre").textContent`);
  assert.ok(!preview.includes(local.statistics.secret) && !preview.includes(local.token));
  stage = 4;
  await read(`${toggle}.click()`);
  await until(`!${toggle}.disabled && !${toggle}.checked`);
  assert.equal(readChoice(local.statistics.dir), "off");
  assert.ok(!fs.existsSync(database));
  stage = 5;
  await load();
  await until(`!!document.querySelector(".app")`);
  assert.equal(await read(`window.desktop.statistics("ready").then(status => status.enabled)`), false);
  assert.ok(await read(`!${notice}`));
  stage = 6;
  await openPrivacy();
  assert.equal(await read(`${toggle}.checked`), false);
  await read(`${toggle}.click()`);
  await until(`${toggle}?.checked && !${toggle}.disabled`);
  assert.equal(readChoice(local.statistics.dir), "on");
  stage = 7;
  await read(`document.querySelector('.settings-content .statistics button[aria-expanded]').click()`);
  await until(`!!document.querySelector('.settings-content .statistics pre')`);
  const next = await read(`document.querySelector('.settings-content .statistics pre').textContent`);
  assert.notEqual(JSON.parse(next).distinct_id, JSON.parse(preview).distinct_id);
  stage = 8;
  await read(`${toggle}.click()`);
  await until(`!${toggle}.disabled && !${toggle}.checked`);
  assert.equal(readChoice(local.statistics.dir), "off");
  assert.ok(!fs.existsSync(database));
  assert.ok(await read(`!document.querySelector('.statistics pre, .statistics-notice')`));
  stage = 9;
  await load();
  await openPrivacy();
  assert.equal(await read(`${toggle}.checked`), false);
  assert.ok(!fs.existsSync(database));
  await bridge.pause();
}
run().then(() => app.exit(0), () => {
  console.error(`Statistics UI failed at stage ${stage}`);
  app.exit(1);
});
