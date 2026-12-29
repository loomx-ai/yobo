const assert = require("node:assert/strict");
const { spawn } = require("node:child_process");
const seedState = require("./seed-state.cjs");
const { once } = require("node:events");
const fs = require("node:fs");
const os = require("node:os");
const path = require("node:path");
const { setTimeout: delay } = require("node:timers/promises");
const { app, BrowserWindow } = require("electron");

const root = path.resolve(__dirname, "../../../..");
const tmp = fs.mkdtempSync(path.join(os.tmpdir(), "yobo-avatar-ui-"));
const real = (process.env.YOBO_TEST_AVATAR_AGENTS || "").split(",").filter(Boolean);
const engines = { codex: "Codex", antigravity: "Antigravity", qoder: "Qoder", deepseek: "DeepSeek Harness" };
const output = process.env.YOBO_AVATAR_OUTPUT;
let backend;
app.on("window-all-closed", () => {});

async function wait(read, label, timeout = 12000) {
  const end = Date.now() + timeout;
  do {
    const value = await read();
    if (value) return value;
    await delay(60);
  } while (Date.now() < end);
  throw Error("Timed out waiting for " + label);
}

async function start() {
  const settings = { language: "en", theme: "light", workdir: tmp, opencodePath: path.join(tmp, "no-opencode") };
  for (const name of Object.keys(engines)) {
    settings[name + "Path"] = real.includes(name) ? process.env["YOBO_TEST_" + name.toUpperCase() + "_PATH"] : path.join(tmp, "absent");
  }
  const bots = (real.length ? real : ["qoder"]).map((engine) => ({
    id: "bot-" + engine, engine, name: "Kitten " + engine, color: "teal", role: "Illustrator", instructions: "Private instructions",
  }));
  bots.unshift({ id: "yobo", name: "Yobo", engine: "codex" });
  seedState(tmp, { settings, bots });
  const { serverName } = require("../../main/service.cjs");
  backend = spawn(path.join(root, "dist", serverName), ["--data-dir", tmp, "--static", path.join(root, "apps/dist")]);
  backend.stderr.resume();
  let buffer = "";
  backend.stdout.on("data", (data) => { buffer += data; });
  await wait(() => buffer.includes("\n"), "service startup");
  return JSON.parse(buffer.split("\n")[0]);
}

async function exercise(service, engine) {
  const win = new BrowserWindow({ width: 1280, height: 860, show: false,
    webPreferences: { backgroundThrottling: false, partition: "avatar-" + engine } });
  const run = (code) => win.webContents.executeJavaScript(code, true).catch((error) => {
    throw Error("Renderer failed: " + code.slice(0, 130), { cause: error });
  });
  const find = (selector) => "document.querySelector(" + JSON.stringify(selector) + ")";
  const shown = (selector) => wait(() => run("!!" + find(selector)), selector);
  const click = async (selector) => { await shown(selector); await run(find(selector) + ".click()"); };
  const row = '.bot-row[aria-label="Kitten ' + engine + '"]';
  const panel = ".avatar-color-picker:popover-open";
  const edit = async () => { await click(".details-panel .avatar-edit"); await shown(panel + " .avatar-actions"); };
  const state = async () => (await (await fetch(service.url + "/v1/state", {
    headers: { Authorization: "Bearer " + service.token },
  })).json()).state;
  const bot = async () => (await state()).bots.find((b) => b.id === "bot-" + engine);
  const load = async () => {
    await win.loadURL("about:blank");
    await win.loadURL(service.url + "#token=" + service.token);
    await click(row);
    await shown(".chat-pill");
    await wait(() => run(find(".chat-pill") + ".textContent.includes(" + JSON.stringify("Kitten " + engine) + ")"), "selected Bot");
    if (!await run("!!document.querySelector('.app.with-details')")) await click(".chat-pill");
    await shown(".details-panel .avatar-edit:enabled");
  };
  try {
    await load();
    await edit();
    if (real.length) {
      await click(panel + " .avatar-actions button:nth-child(2):enabled");
      await shown(".avatar-generator textarea");
      assert.equal(await run(find(".avatar-generator textarea") + ".value"), "Kitten " + engine + " · Illustrator");
      if (real.length > 1) {
        const picker = ".avatar-generator .select-trigger";
        await shown(picker);
        const initial = engine === "antigravity" ? engine : real.includes("codex") ? "codex" : real.includes("antigravity") ? "antigravity" : engine;
        assert.ok((await run(find(picker) + ".textContent")).startsWith(engines[initial]));
        await click(picker);
        await shown(".avatar-generator .select-menu:popover-open");
        await run(`[...document.querySelectorAll('.avatar-generator [role=option]')].find(el=>el.textContent.startsWith(${JSON.stringify(engines[engine])})).click()`);
        await wait(() => run(find(picker) + "?.textContent.startsWith(" + JSON.stringify(engines[engine]) + ")"), "selected avatar Agent");
      } else {
        assert.ok((await run(find(".avatar-agent") + ".textContent")).startsWith(engines[engine]));
      }
      await run(`(()=>{const field=document.querySelector('.avatar-generator textarea');
        Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype,'value').set.call(field,
          'An adorable little black cat with bright amber eyes and a curled tail against a warm peach background. Friendly flat illustration.');
        field.dispatchEvent(new Event('input',{bubbles:true}))})()`);
      console.log(engine, "generating");
      const start = Date.now();
      await click(".avatar-generator .primary:enabled");
      await wait(() => run("!!document.querySelector('.avatar-preview img, .avatar-generator [role=alert]')"), engine + " preview", 255000);
      assert.ok(await run("!!document.querySelector('.avatar-preview img')"), engine + " generation failed");
      console.log(engine, "preview", Math.round((Date.now() - start) / 1000), "seconds");
      if (output) {
        await delay(200);
        const bounds = await run(`(()=>{const {x,y,width,height}=document.querySelector('.avatar-color-picker:popover-open').getBoundingClientRect();
          return {x:Math.floor(x)-10,y:Math.floor(y)-10,width:Math.ceil(width)+20,height:Math.ceil(height)+20}})()`);
        fs.writeFileSync(path.join(output, engine + "-editor.png"), (await win.webContents.capturePage(bounds)).toPNG());
      }
    } else {
      assert.ok(await run(find(panel + " .avatar-actions button:nth-child(2)") + ".disabled"));
      await run(`(async()=>{ const c=document.createElement('canvas');c.width=800;c.height=500;
        const ctx=c.getContext('2d');ctx.fillStyle='orange';ctx.fillRect(0,0,800,500);ctx.fillStyle='navy';ctx.fillRect(400,0,400,500);
        const file = new File([await new Promise(resolve=>c.toBlob(resolve))], 'photo.png', {type:'image/png'});
        const dt=new DataTransfer();dt.items.add(file);const field=document.querySelector('.avatar-color-picker input[type=file]');
        field.files=dt.files;field.dispatchEvent(new Event('change',{bubbles:true})); })()`);
      await shown(".avatar-crop");
      const pixels = () => run("document.querySelector('.avatar-crop').toDataURL()");
      const before = await pixels();
      await run("document.querySelector('.avatar-crop').dispatchEvent(new KeyboardEvent('keydown',{key:'ArrowLeft',bubbles:true}))");
      await wait(async () => (await pixels()) !== before, "crop panning");
      await run(`(()=>{ const range=document.querySelector('.avatar-zoom input');
        Object.getOwnPropertyDescriptor(HTMLInputElement.prototype,'value').set.call(range,'2');
        range.dispatchEvent(new Event('input',{bubbles:true}))})()`);
      await wait(() => run("document.querySelector('.avatar-zoom input').value === '2'"), "zoom");
    }
    assert.ok(!(await bot()).avatar);
    await click(panel + " .primary:enabled");
    const saved = await wait(async () => (await bot()).avatar, "saved WebP");
    assert.match(saved, /^data:image\/webp;base64,/);
    assert.equal((await bot()).engine, engine);
    assert.equal((await bot()).color, "teal");
    if (real.length && output) fs.writeFileSync(path.join(output, engine + ".webp"), Buffer.from(saved.split(",")[1], "base64"));
    await load();
    for (const selector of [row, ".chat-pill", ".details-panel .avatar-edit"]) {
      await wait(() => run(find(selector + " img.bot-avatar") + "?.naturalWidth===512"), selector + " reloaded avatar");
    }
    await edit();
    await click(panel + " .avatar-link");
    await wait(async () => !(await bot()).avatar, "reset");
    await shown(row + ' svg[data-color=teal]');
    assert.ok(!(await state()).runs?.length, "avatar actions must not start a conversation run");
    if (!real.length) {
      const bad = await fetch(service.url + "/v1/bots/bot-qoder/identity", {
        method: "PATCH", headers: { Authorization: "Bearer " + service.token, "Content-Type": "application/json" },
        body: JSON.stringify({ avatar: "data:image/svg+xml;base64,PHN2Zy8+" }),
      });
      assert.equal(bad.status, 400);
      await click(".sidebar-add-trigger");
      await click(".sidebar-add-menu [aria-label='Create Bot']");
      await click(".bot-form .avatar-edit");
      await shown(".bot-form " + panel + " .avatar-actions");
      await run(`(()=>{const field=document.querySelector('.bot-form input[type=file]');
        const bytes=Uint8Array.from(atob(${JSON.stringify(saved.split(",")[1])}),c=>c.charCodeAt(0));
        const dt=new DataTransfer();dt.items.add(new File([bytes],'test.webp',{type:'image/webp'}));
        field.files=dt.files;field.dispatchEvent(new Event('change',{bubbles:true}));})()`);
      await shown(".bot-form .avatar-crop");
      await click(".bot-form " + panel + " .primary:enabled");
      await shown(".bot-form .avatar-edit img");
      assert.equal((await state()).bots.length, 2);
      await run(`(()=>{const name=document.querySelector('.bot-form .bot-name');
        Object.getOwnPropertyDescriptor(HTMLInputElement.prototype,'value').set.call(name,'New kitten');
        name.dispatchEvent(new Event('input',{bubbles:true}));})()`);
      await click(".bot-form .form-footer .primary:enabled");
      await shown(".bot-row[aria-label='New kitten'] img.bot-avatar");
      assert.ok((await state()).bots.find((b) => b.name === "New kitten").avatar.startsWith("data:image/webp;base64,"));
    }
    console.log(engine, "saved, reloaded, reset", saved.length, "characters");
  } catch (error) {
    console.error(engine, await run("document.body.innerText.slice(0,350)"));
    throw error;
  } finally { win.destroy(); }
}

(async () => {
  await app.whenReady();
  const service = await start();
  if (real.length) {
    const status = async () => (await (await fetch(service.url + "/v1/state", {
      headers: { Authorization: "Bearer " + service.token },
    })).json()).runtimes;
    await wait(async () => {
      const entries = await status();
      return real.every((engine) => entries.some((r) => r.engine === engine && r.authenticated && r.status === "ready"));
    }, "authenticated Agents", 45000);
  }
  const results = await Promise.allSettled((real.length ? real : ["qoder"]).map((engine) => exercise(service, engine)));
  for (const result of results) if (result.status === "rejected") console.error(result.reason);
  assert.ok(results.every((r) => r.status === "fulfilled"));
})().catch((e) => { console.error(e); process.exitCode = 1; }).finally(async () => {
  if (backend && backend.exitCode === null && backend.signalCode === null) {
    const done = once(backend, "exit");
    backend.kill("SIGTERM");
    await done;
  }
  fs.rmSync(tmp, { recursive: true, force: true });
  app.exit(process.exitCode || 0);
});
