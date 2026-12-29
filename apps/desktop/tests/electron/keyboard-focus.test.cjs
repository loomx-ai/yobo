const assert = require("node:assert/strict");
const test = require("node:test");
const fs = require("node:fs");
const os = require("node:os");
const path = require("node:path");

test("Shift alone preserves pointer and keyboard focus feedback", async () => {
  const { app, BrowserWindow } = require("electron");
  const { buildRenderer } = require("./renderer-build.cjs");
  const out = fs.mkdtempSync(path.join(os.tmpdir(), "yobo-keyboard-focus-"));
  let win;
  try {
    await buildRenderer({
      entryPoints: [path.resolve(__dirname, "../../src/main.tsx")],
      bundle: true, outfile: path.join(out, "app.js"), jsx: "automatic",
      define: { "process.env.NODE_ENV": '"production"' },
      banner: { js: `
        const created = new Date().toISOString();
        const messages = ['first', 'second'].map(id => ({id, role:'assistant', text:id, runId:'run', conversationId:'chat', created}));
        const run = {id:'run',conversationId:'chat',botId:'bot',requestId:'request',status:'completed',phase:'worker',goal:'Test',input:'',result:'',files:[],nativeIds:[],created,updated:created};
        window.EventSource = class {close(){}};
        window.fetch = async url => Response.json(String(url).split("?")[0] === '/v1/state' ? {sequence:1,runtimes:[],streams:{},state:{
          settings:{language:'en',theme:'light',workdir:'/tmp'},
          bots:[{id:'bot',name:'Test',role:'Helper',instructions:'',engine:'codex',model:'',color:'blue'}],
          conversations:[{id:'chat',botId:'bot',workdir:'/tmp',created}], messages,
          runs:[run],files:[],tools:[],approvals:[],routines:[],workItems:[],deliveries:[],environmentHold:''
        }} : url === '/v1/account' ? {userId:'',email:'',signingIn:false} : url.endsWith('/models') ? [] : {});
      ` },
    });
    fs.writeFileSync(path.join(out, "index.html"), '<!doctype html><meta charset="utf-8"><link rel="stylesheet" href="app.css"><div id="root"></div><script src="app.js"></script>');
    await app.whenReady();
    win = new BrowserWindow({ width: 1100, height: 800, show: false, webPreferences: { backgroundThrottling: false } });
    win.webContents.on("console-message", ({ level, message }) => { if (level === "error") console.error(message); });
    await win.loadFile(path.join(out, "index.html"));
    const { debugger: cdp } = win.webContents;
    cdp.attach("1.3");
    await cdp.sendCommand("Emulation.setEmulatedMedia", { features: [{ name: "prefers-reduced-motion", value: "reduce" }] });
    const run = script => win.webContents.executeJavaScript(script);
    const bubble = "document.querySelector('#chat-message-second .message-body')";
    const point = await run(`new Promise((resolve, reject) => {
      const start = performance.now();
      const check = () => {
        const rect = ${bubble}?.getBoundingClientRect();
        if (rect) resolve({ x: rect.x + rect.width / 2, y: rect.y + rect.height / 2 });
        else if (performance.now() - start > 3000) reject(Error('Message did not render'));
        else requestAnimationFrame(check);
      };
      check();
    })`);
    const clickBubble = async () => {
      for (const type of ["mousePressed", "mouseReleased"]) {
        await cdp.sendCommand("Input.dispatchMouseEvent", { type, ...point, button: "left", clickCount: 1 });
      }
    };
    const press = async (key, windowsVirtualKeyCode, modifiers = 0) => {
      for (const type of ["rawKeyDown", "keyUp"]) {
        await cdp.sendCommand("Input.dispatchKeyEvent", { type, key, windowsVirtualKeyCode, modifiers });
      }
    };
    const outline = () => run(`getComputedStyle(${bubble}).outlineStyle`);
    const focused = () => run("document.activeElement.closest('.message')?.id");
    const highlighted = () => run("getComputedStyle(document.activeElement).backgroundColor !== 'rgba(0, 0, 0, 0)'");
    await clickBubble();
    assert.equal(await focused(), "chat-message-second");
    assert.equal(await outline(), "none");
    await press("Shift", 16, 8);
    assert.equal(await outline(), "none", "Shift must not outline a mouse-focused bubble");
    assert.equal(await focused(), "chat-message-second");
    await press("Tab", 9);
    assert.equal(await run("document.activeElement.getAttribute('aria-label')"), "Quote reply");
    assert.equal(await highlighted(), true, "Tab shows keyboard focus");
    await press("Shift", 16, 8);
    assert.equal(await highlighted(), true, "Shift preserves existing keyboard focus feedback");
    await clickBubble();
    await press("Tab", 9, 8);
    assert.equal(await focused(), "chat-message-first", "Shift+Tab moves focus backwards");
    assert.equal(await highlighted(), true, "Shift+Tab shows keyboard focus");
  } catch (error) {
    console.error(error);
    process.exitCode = 1;
    throw error;
  } finally {
    win?.destroy();
    fs.rmSync(out, { recursive: true, force: true });
    setImmediate(() => app.exit(process.exitCode || 0));
  }
});
