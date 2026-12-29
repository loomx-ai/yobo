const chinese = require("../../../shared/test-data/chinese.json");
const assert = require("node:assert/strict");
const test = require("node:test");
const fs = require("node:fs");
const os = require("node:os");
const path = require("node:path");
const { spawn } = require("node:child_process");
const seedState = require("./seed-state.cjs");

test("sidebar context menus persist Bot organization and confirm group deletion", async () => {
  const { app, BrowserWindow } = require("electron");
  app.on("window-all-closed", () => {});
  const temp = fs.mkdtempSync(path.join(os.tmpdir(), "yobo-sidebar-ui-"));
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
    const initial = {
      bots: [{ id: "yobo", name: "Yobo", engine: "codex" }, { id: "coding", name: "Coding", engine: "codex" }, { id: "news", name: "News", engine: "codex" }],
      settings: { workdir: temp, language: "zh-CN", theme: "light", codexPath: path.join(temp, "absent"), deepseekPath: path.join(temp, "absent"), qoderPath: path.join(temp, "absent") },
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
    let connection = await launch();
    const state = async () => {
      const response = await fetch(connection.url + "/v1/state", { headers: { Authorization: "Bearer " + connection.token } });
      assert.equal(response.status, 200);
      return (await response.json()).state;
    };
    const failures = [];
    win.webContents.on("console-message", (event) => { if (event.level === "error") failures.push(event.message); });
    const run = (code) => win.webContents.executeJavaScript(code).catch((error) => { throw Error("Renderer script failed: " + code, { cause: error }); });
    const waitFor = (predicate) => run(`new Promise((resolve,reject)=>{const start=Date.now();const poll=()=>{if(${predicate})resolve();else if(Date.now()-start>6000)reject(Error('Timed out: '+${JSON.stringify(predicate)}));else setTimeout(poll,25)};poll()})`);
    const bot = (name) => `document.querySelector('.bot-row[aria-label="${name}"]')`;
    const group = (name) => `document.querySelector('.group-label[aria-label="${name}"]')`;
    const click = async (selector, button = "left") => {
      const point = await run(`(()=>{const el=${selector},r=el.getBoundingClientRect(),y=Math.round(r.top+r.height/2);const x=[r.left+r.width/2,r.left+8,r.right-8].map(Math.round).find(x=>el.contains(document.elementFromPoint(x,y)));if(x===undefined)throw Error('Input target is obscured');return {x,y}})()`);
      win.webContents.sendInputEvent({ type: "mouseMove", ...point });
      win.webContents.sendInputEvent({ type: "mouseDown", button, clickCount: 1, ...point });
      win.webContents.sendInputEvent({ type: "mouseUp", button, clickCount: 1, ...point });
    };
    const open = async (selector, x, y) => {
      if (x !== undefined) {
        await run(`${selector}.dispatchEvent(new MouseEvent('contextmenu',{bubbles:true,cancelable:true,clientX:${x},clientY:${y}}))`);
      } else {
        await click(selector, "right");
      }
      await waitFor("document.querySelector('.sidebar-menu:popover-open')");
      await run("new Promise(resolve=>setTimeout(resolve,80))");
      assert.equal(await run("!!document.querySelector('.sidebar-menu:popover-open')"), true, "native secondary click must keep the context menu open after release");
    };
    const clickMenu = async (text) => {
      await click(`[...document.querySelectorAll('.sidebar-menu > button')].find(b=>(b.getAttribute('aria-label') || b.textContent)==='${text}')`);
    };
    const dragBot = async (name, destination) => {
      const debuggerClient = win.webContents.debugger;
      debuggerClient.attach("1.3");
      let timer, listener;
      try {
        await debuggerClient.sendCommand("Input.setInterceptDrags", { enabled: true });
        const intercepted = new Promise((resolve, reject) => {
          timer = setTimeout(() => reject(Error("Native Bot drag did not start")), 3000);
          listener = (_event, method, params) => { if (method === "Input.dragIntercepted") { clearTimeout(timer); resolve(params.data); } };
          debuggerClient.on("message", listener);
        });
        const points = await run(`(()=>{const center=el=>{const r=el.getBoundingClientRect();return {x:Math.round(r.left+r.width/2),y:Math.round(r.top+r.height/2)}};return {from:center(${bot(name)}),to:center(${group(destination)})}})()`);
        await debuggerClient.sendCommand("Input.dispatchMouseEvent", { type: "mouseMoved", ...points.from });
        await debuggerClient.sendCommand("Input.dispatchMouseEvent", { type: "mousePressed", button: "left", buttons: 1, clickCount: 1, ...points.from });
        await debuggerClient.sendCommand("Input.dispatchMouseEvent", { type: "mouseMoved", button: "left", buttons: 1, x: points.from.x + 20, y: points.from.y + 10 });
        const data = await intercepted;
        assert.ok(data.items.some(item => item.mimeType === "application/x-yobo-bot"));
        const preview = await run("window.dragPreviewCalls.at(-1)");
        assert.deepEqual({ name: preview.name, width: preview.width, height: preview.height, avatarWidth: preview.avatarWidth, avatarHeight: preview.avatarHeight, x: preview.x, y: preview.y },
          { name, width: 84, height: 94, avatarWidth: 64, avatarHeight: 64, x: 42, y: 47 });
        await waitFor(`${bot(name)}.classList.contains('dragging')`);
        assert.equal(await run(`getComputedStyle(${bot(name)}).opacity`), "0.4");
        await debuggerClient.sendCommand("Input.dispatchDragEvent", { type: "dragEnter", ...points.to, data });
        await debuggerClient.sendCommand("Input.dispatchDragEvent", { type: "dragOver", ...points.to, data });
        await waitFor(`${group(destination)}.closest('section').classList.contains('drop-target')`);
        assert.equal(await run(`getComputedStyle(${group(destination)}.closest('section')).outlineStyle`), "none");
        await debuggerClient.sendCommand("Input.dispatchDragEvent", { type: "drop", ...points.to, data });
        await debuggerClient.sendCommand("Input.dispatchMouseEvent", { type: "mouseReleased", button: "left", buttons: 0, clickCount: 1, ...points.to });
        await waitFor(`${bot(name)}.closest('section').getAttribute('aria-label')==='${destination}'`);
        await waitFor(`${group(destination)}.getAttribute('aria-expanded')==='true'`);
        await waitFor(`${group(destination)}.closest('section').querySelector('.group-content').getBoundingClientRect().height>=${group(destination)}.closest('section').querySelector('.group-items').scrollHeight`);
        await waitFor("!document.querySelector('.bot-row.dragging, .bot-drag-preview')");
      } finally {
        clearTimeout(timer);
        if (listener) debuggerClient.removeListener("message", listener);
        await debuggerClient.sendCommand("Input.setInterceptDrags", { enabled: false });
        debuggerClient.detach();
      }
    };
    const input = async (value, selector = ".sidebar-dialog input") => {
      await waitFor(`document.querySelector('${selector}')`);
      await run(`{const input=document.querySelector('${selector}');Object.getOwnPropertyDescriptor(HTMLInputElement.prototype,'value').set.call(input,${JSON.stringify(value)});input.dispatchEvent(new Event('input',{bubbles:true}));}`);
    };
    const submit = async () => {
      await run("document.querySelector('.sidebar-dialog').requestSubmit()");
      await waitFor("!document.querySelector('.sidebar-dialog')");
    };
    const createGroup = async (botName, name) => {
      await open(bot(botName));
      await clickMenu(chinese["Move to"]);
      await waitFor("document.querySelector('.sidebar-submenu')");
      await run(`[...document.querySelectorAll('.sidebar-submenu button')].find(b=>b.textContent==='${chinese["Create group"]}').click()`);
      await waitFor("document.querySelector('.group-name-input')");
      assert.deepEqual(await run("(()=>{const input=document.querySelector('.group-name-input');return {value:input.value,start:input.selectionStart,end:input.selectionEnd,focused:document.activeElement===input,first:document.querySelector('.bot-group').contains(input)}})()"), { value: chinese["New group"], start: 0, end: 4, focused: true, first: true });
      assert.equal(await run(`document.querySelector('.group-name-input').closest('.bot-group').contains(${bot(botName)})`), true);
      assert.equal(await run("!!document.querySelector('dialog[open]')"), false);
      fs.writeFileSync(path.join(os.tmpdir(), "yobo-sidebar-group-create.png"), (await win.webContents.capturePage()).toPNG());
      await input(name, ".group-name-input");
      win.webContents.sendInputEvent({ type: "keyDown", keyCode: "Enter" });
      win.webContents.sendInputEvent({ type: "keyUp", keyCode: "Enter" });
      await waitFor("!document.querySelector('.group-name-input')");
      await waitFor(`!!(${group(name)})`);
    };
    await win.loadURL(connection.url + "#token=" + connection.token);
    await waitFor(bot("Coding"));
    await run(`window.dragPreviewCalls=[];const setDragImage=DataTransfer.prototype.setDragImage;DataTransfer.prototype.setDragImage=function(element,x,y){const r=element.getBoundingClientRect(),a=element.querySelector('.avatar').getBoundingClientRect();window.dragPreviewCalls.push({html:element.outerHTML,name:element.textContent,width:r.width,height:r.height,avatarWidth:a.width,avatarHeight:a.height,x,y});return setDragImage.call(this,element,x,y)};void 0`);
    await run(`${bot("Coding")}.click()`);
    await open(bot("Coding"));
    assert.deepEqual(await run("[...document.querySelectorAll('.sidebar-menu > button')].map(b=>b.textContent)"), [chinese["Pin"], chinese["Move to"], `${chinese["Rename"]} Bot`, chinese["Delete"]]);
    const menuGeometry = () => run("[document.querySelector('.sidebar-menu'), ...document.querySelectorAll('.sidebar-menu > button')].map(el=>{const r=el.getBoundingClientRect();return {top:r.top,height:r.height}})");
    const beforeHover = await menuGeometry();
    for (let i = 0; i < 3; i++) {
      const hover = async (text) => {
        const point = await run(`(()=>{const r=[...document.querySelectorAll('.sidebar-menu > button')].find(b=>b.textContent==='${text}').getBoundingClientRect();return {x:Math.round(r.left+r.width/2),y:Math.round(r.top+r.height/2)}})()`);
        win.webContents.sendInputEvent({ type: "mouseMove", ...point });
      };
      await hover(chinese["Move to"]);
      await waitFor("document.querySelector('.sidebar-submenu')");
      const submenuOffset = await run(`document.querySelector('.sidebar-submenu button').getBoundingClientRect().top -
        [...document.querySelectorAll('.sidebar-menu > button')].find(b=>b.textContent===${JSON.stringify(chinese["Move to"])}).getBoundingClientRect().top`);
      assert.ok(Math.abs(submenuOffset) < 1, `submenu first item should align with its trigger, got ${submenuOffset}px`);
      assert.deepEqual(await menuGeometry(), beforeHover, "hovering Move to must not shift the parent menu or its items");
      await hover(chinese["Pin"]);
      await waitFor("!document.querySelector('.sidebar-submenu')");
      assert.deepEqual(await menuGeometry(), beforeHover, "closing the submenu must keep menu items in place");
    }
    await open(bot("News"));
    assert.equal(await run("document.querySelector('.sidebar-menu').getAttribute('aria-label')"), "News");
    win.webContents.sendInputEvent({ type: "keyDown", keyCode: "Escape" });
    win.webContents.sendInputEvent({ type: "keyUp", keyCode: "Escape" });
    await waitFor("!document.querySelector('.sidebar-menu')");
    await open(bot("Coding"));
    await click(bot("News"));
    await waitFor("!document.querySelector('.sidebar-menu')");
    assert.equal(await run(`${bot("News")}.getAttribute('aria-current')`), "page");
    await run(`${bot("Coding")}.click()`);
    await open(bot("Coding"));
    await clickMenu(chinese["Pin"]);
    await waitFor(`document.querySelector('.bot-list > .section-label')?.textContent==='${chinese["Pin"]}'`);
    assert.equal((await state()).bots.find(b => b.id === "coding").pinned, true);
    await createGroup("Coding", chinese["Code"]);
    assert.equal((await state()).bots.find(b => b.id === "coding").pinned, undefined);
    await open(bot("Coding"));
    await clickMenu(chinese["Pin"]);
    await waitFor(`document.querySelector('.bot-list > .section-label')?.textContent==='${chinese["Pin"]}'`);
    await open(bot("Coding"));
    await clickMenu(chinese["Unpin"]);
    await waitFor(`${bot("Coding")}?.closest('section')?.getAttribute('aria-label')==='${chinese["Code"]}'`);
    await createGroup("News", chinese["News"]);
    // Keyboard entry and submenu navigation work without a pointer.
    await run(`${bot("Coding")}.focus();${bot("Coding")}.dispatchEvent(new KeyboardEvent('keydown',{key:'F10',shiftKey:true,bubbles:true,cancelable:true}))`);
    await waitFor("document.querySelector('.sidebar-menu:popover-open')");
    await run("document.activeElement.dispatchEvent(new KeyboardEvent('keydown',{key:'ArrowDown',bubbles:true,cancelable:true}));document.activeElement.dispatchEvent(new KeyboardEvent('keydown',{key:'ArrowRight',bubbles:true,cancelable:true}))");
    await waitFor("document.activeElement.closest('.sidebar-submenu')");
    assert.equal(await run("document.querySelector('.sidebar-submenu [aria-checked=true]').textContent"), chinese["Code"]);
    await run(`[...document.querySelectorAll('.sidebar-submenu button')].find(b=>b.textContent==='${chinese["News"]}').click()`);
    await waitFor(`${bot("Coding")}?.closest('section')?.getAttribute('aria-label')==='${chinese["News"]}'`);
    assert.equal(await run(`${group(chinese["Code"])}.closest('section').querySelector('.group-empty').textContent`), `${chinese["Move instruction prefix"]} Bot ${chinese["Drag here"]}`);
    await open(`${group(chinese["Code"])}.closest('section').querySelector('.group-empty')`);
    assert.deepEqual(await run("[...document.querySelectorAll('.sidebar-menu > button')].map(b=>b.getAttribute('aria-label') || b.textContent)"), [chinese["Rename"], chinese["Move up"], chinese["Move down"], chinese["Delete"]]);
    win.webContents.sendInputEvent({ type: "keyDown", keyCode: "Escape" });
    win.webContents.sendInputEvent({ type: "keyUp", keyCode: "Escape" });
    await waitFor("!document.querySelector('.sidebar-menu')");
    await click(group(chinese["Code"]));
    await waitFor(`${group(chinese["Code"])}.getAttribute('aria-expanded')==='false'`);
    await waitFor(`${group(chinese["Code"])}.closest('section').querySelector('.group-content').getBoundingClientRect().height===0`);
    await dragBot("Coding", chinese["Code"]);
    await dragBot("Coding", chinese["News"]);
    fs.writeFileSync(path.join(os.tmpdir(), "yobo-sidebar-group-drag.png"), (await win.webContents.capturePage()).toPNG());
    await open(bot("Coding"));
    await clickMenu(`${chinese["Rename"]} Bot`);
    await input(`${chinese["Cloud"]} Coding`);
    await submit();
    await waitFor(bot(`${chinese["Cloud"]} Coding`));
    assert.equal(await run(`document.querySelector('.chat-pill').textContent.includes('${chinese["Cloud"]} Coding')`), true);
    await open(group(chinese["News"]));
    await clickMenu(chinese["Move down"]);
    await waitFor(`document.querySelector('.group-label')?.textContent==='${chinese["Code"]}'`);
    await open(group(chinese["Code"]));
    assert.equal(await run(`[...document.querySelectorAll('.sidebar-menu > button')].find(b=>b.textContent==='${chinese["Move up"]}').disabled`), true);
    await clickMenu(chinese["Move down"]);
    await waitFor(`document.querySelector('.group-label')?.textContent==='${chinese["News"]}'`);
    await open(group(chinese["Code"]));
    assert.equal(await run(`[...document.querySelectorAll('.sidebar-menu > button')].find(b=>b.textContent==='${chinese["Move down"]}').disabled`), false);
    await clickMenu(chinese["Move down"]);
    await waitFor(`[...document.querySelectorAll('.group-label')].at(-1)?.textContent==='${chinese["Code"]}'`);
    await open(group(chinese["Code"]));
    assert.equal(await run(`[...document.querySelectorAll('.sidebar-menu > button')].find(b=>b.textContent==='${chinese["Move down"]}').disabled`), true);
    await clickMenu(chinese["Move up"]);
    await waitFor(`[...document.querySelectorAll('.group-label')][1]?.textContent==='${chinese["Code"]}'`);
    await open(group(chinese["Code"]));
    await clickMenu(chinese["Move up"]);
    await waitFor(`document.querySelector('.group-label')?.textContent==='${chinese["Code"]}'`);
    await open(group(chinese["Ungrouped"]));
    assert.deepEqual(await run("[...document.querySelectorAll('.sidebar-menu > button')].map(b=>b.textContent)"), [chinese["Move up"], chinese["Move down"]]);
    assert.equal(await run(`[...document.querySelectorAll('.sidebar-menu > button')].find(b=>b.textContent==='${chinese["Move down"]}').disabled`), true);
    await clickMenu(chinese["Move up"]);
    await waitFor(`[...document.querySelectorAll('.group-label')][1]?.textContent==='${chinese["Ungrouped"]}'`);
    await open(group(chinese["Ungrouped"]));
    await clickMenu(chinese["Move up"]);
    await waitFor(`document.querySelector('.group-label')?.textContent==='${chinese["Ungrouped"]}'`);
    await open(group(chinese["Ungrouped"]));
    assert.equal(await run(`[...document.querySelectorAll('.sidebar-menu > button')].find(b=>b.textContent==='${chinese["Move up"]}').disabled`), true);
    await clickMenu(chinese["Move down"]);
    await waitFor(`[...document.querySelectorAll('.group-label')][1]?.textContent==='${chinese["Ungrouped"]}'`);
    await open(group(chinese["News"]));
    await clickMenu(chinese["Rename"]);
    await input("Discarded", ".group-name-input");
    await click("document.querySelector('.group-name-editor button:last-of-type')");
    await waitFor(`document.activeElement === ${group(chinese["News"])}`);
    assert.equal((await state()).botGroups.some(g => g.name === "Discarded"), false);
    const press = (keyCode) => {
      win.webContents.sendInputEvent({ type: "keyDown", keyCode });
      win.webContents.sendInputEvent({ type: "keyUp", keyCode });
    };
    press("F2");
    await input("In progress", ".group-name-input");
    await run("document.activeElement.dispatchEvent(new KeyboardEvent('keydown',{key:'Enter',isComposing:true,bubbles:true}))");
    assert.equal(await run("document.activeElement.matches('.group-name-input')"), true);
    press("Escape");
    await waitFor(`document.activeElement === ${group(chinese["News"])}`);
    press("F2");
    await input("   ", ".group-name-input");
    press("Enter");
    await waitFor(`document.activeElement === ${group(chinese["News"])}`);
    press("F2");
    await input(chinese["My news"], ".group-name-input");
    win.webContents.sendInputEvent({ type: "keyDown", keyCode: "Enter" });
    win.webContents.sendInputEvent({ type: "keyUp", keyCode: "Enter" });
    await waitFor(`!!(${group(chinese["My news"])})`);
    const motion = win.webContents.debugger;
    motion.attach("1.3");
    await motion.sendCommand("Emulation.setEmulatedMedia", {
      features: [{ name: "prefers-reduced-motion", value: "no-preference" }],
    });
    await waitFor("matchMedia('(prefers-reduced-motion: no-preference)').matches");
    const content = `${group(chinese["My news"])}.closest('section').querySelector('.group-content')`;
    const expandedHeight = await run(`${content}.getBoundingClientRect().height`);
    const collapseHeight = run(`new Promise(resolve => {
      const content = ${content};
      const observer = new MutationObserver(() => {
        observer.disconnect();
        const transition = content.getAnimations().find(animation => animation.transitionProperty === 'grid-template-rows');
        if (!transition) return resolve(null);
        transition.currentTime = transition.effect.getTiming().duration / 2;
        resolve(content.getBoundingClientRect().height);
      });
      observer.observe(content, { attributeFilter: ['aria-hidden'] });
    })`);
    await click(group(chinese["My news"]));
    await waitFor(`${group(chinese["My news"])}.getAttribute('aria-expanded')==='false'`);
    assert.equal(await run(`${group(chinese["My news"])}.querySelector('.group-count').textContent`), "2");
    const intermediateHeight = await collapseHeight;
    assert.ok(intermediateHeight > 0 && intermediateHeight < expandedHeight, "collapse must animate through an intermediate height");
    await waitFor(`${bot(`${chinese["Cloud"]} Coding`)}.closest('.group-content').getBoundingClientRect().height===0`);
    motion.detach();
    assert.equal(await run(`${bot("News")}.closest('.group-content').inert`), true);
    const indicatorState = (hovered) => `(() => {
      const label = ${group(chinese["My news"])};
      return label.matches(':hover') === ${hovered} &&
        getComputedStyle(label.querySelector('.group-count')).opacity === '${hovered ? "0" : "1"}' &&
        getComputedStyle(label.querySelector('.group-indicator svg')).opacity === '${hovered ? "1" : "0"}';
    })()`;
    win.webContents.sendInputEvent({ type: "mouseMove", x: 650, y: 200 });
    await waitFor(indicatorState(false));
    const countPoint = await run(`(()=>{const r=${group(chinese["My news"])}.getBoundingClientRect();return {x:Math.round(r.left+r.width/2),y:Math.round(r.top+r.height/2)}})()`);
    win.webContents.sendInputEvent({ type: "mouseMove", ...countPoint });
    await waitFor(indicatorState(true));
    assert.equal(await run(`${group(chinese["My news"])}.closest('.bot-group').querySelectorAll('.lucide-pencil').length`), 0);
    await win.loadURL(connection.url + "#token=" + connection.token);
    await waitFor(`!!(${group(chinese["My news"])})`);
    assert.equal(await run(`${group(chinese["My news"])}.getAttribute('aria-expanded')`), "false");
    await click(group(chinese["My news"]));
    await waitFor(`${bot(`${chinese["Cloud"]} Coding`)}.closest('.group-content').getBoundingClientRect().height>=108`);
    // Menus and submenus stay inside the viewport near the bottom/right edge.
    await open(bot(`${chinese["Cloud"]} Coding`), 1175, 840);
    await run(`[...document.querySelectorAll('.sidebar-menu > button')].find(b=>b.textContent==='${chinese["Move to"]}').dispatchEvent(new PointerEvent('pointerover',{bubbles:true}))`);
    await clickMenu(chinese["Move to"]);
    await waitFor("document.querySelector('.sidebar-submenu')");
    assert.ok(await run("document.querySelector('.sidebar-submenu').getBoundingClientRect().right <= document.querySelector('.sidebar-menu').getBoundingClientRect().left + 1"),
      "the submenu opens to the left when there is no room to the right");
    assert.equal(await run("[...document.querySelectorAll('.sidebar-menu,.sidebar-submenu')].every(el=>{const r=el.getBoundingClientRect();return r.left>=0&&r.top>=0&&r.right<=innerWidth&&r.bottom<=innerHeight})"), true);
    await run("document.querySelector('.sidebar-submenu').dispatchEvent(new Event('scroll'))");
    assert.equal(await run("document.querySelector('.sidebar-menu').matches(':popover-open')"), true);
    fs.writeFileSync(path.join(os.tmpdir(), "yobo-sidebar-menu.png"), (await win.webContents.capturePage()).toPNG());
    await run("document.querySelector('.sidebar-menu').hidePopover()");
    await waitFor("!document.querySelector('.sidebar-menu')");
    await new Promise(resolve => { backend.once("exit", resolve); backend.kill("SIGTERM"); });
    connection = await launch();
    await win.loadURL(connection.url + "#token=" + connection.token);
    await waitFor(bot(`${chinese["Cloud"]} Coding`));
    assert.equal(await run(`${bot(`${chinese["Cloud"]} Coding`)}.closest('section').getAttribute('aria-label')`), chinese["My news"]);
    assert.deepEqual((await state()).botGroups.map(g => g.name), [chinese["Code"], chinese["My news"]]);
    assert.deepEqual(await run("[...document.querySelectorAll('.group-label')].map(b=>b.textContent)"), [chinese["Code"], chinese["Ungrouped"], chinese["My news"]]);
    await open(group(chinese["My news"]));
    await clickMenu(chinese["Delete"]);
    await waitFor("document.querySelector('.sidebar-dialog')");
    assert.equal(await run("document.querySelector('.sidebar-dialog h2').textContent"), `${chinese["Delete"]}“${chinese["My news"]}”`);
    assert.equal(await run("document.querySelector('.sidebar-dialog p').textContent"), `${chinese["Contained"]} Bot ${chinese["Will move to"]} ${chinese["Ungrouped"]}，${chinese["Will not delete any"]} Bot。`);
    assert.equal(await run("document.querySelector('.sidebar-dialog').closest('dialog').getBoundingClientRect().width"), 400);
    assert.equal(await run("getComputedStyle(document.querySelector('.sidebar-dialog .danger-button')).backgroundColor"), "rgb(231, 47, 61)");
    fs.writeFileSync(path.join(os.tmpdir(), "yobo-sidebar-delete-group.png"), (await win.webContents.capturePage()).toPNG());
    await run("document.querySelector('.sidebar-dialog .secondary').click()");
    await waitFor("!document.querySelector('.sidebar-dialog')");
    assert.equal((await state()).botGroups.length, 2);
    await open(group(chinese["My news"]));
    await clickMenu(chinese["Delete"]);
    await waitFor("document.querySelector('.sidebar-dialog')");
    await submit();
    await waitFor(`!(${group(chinese["My news"])})`);
    const ungrouped = await state();
    assert.equal(ungrouped.bots.length, 3);
    assert.equal(ungrouped.bots.find(b => b.id === "coding").groupId, undefined);
    assert.equal(ungrouped.bots.find(b => b.id === "news").groupId, undefined);
    await click(group(chinese["Ungrouped"]));
    await waitFor(`${group(chinese["Ungrouped"])}.getAttribute('aria-expanded')==='false'`);
    await waitFor(`${bot(`${chinese["Cloud"]} Coding`)}.closest('.group-content').getBoundingClientRect().height===0`);
    await click(group(chinese["Ungrouped"]));
    await waitFor(`${bot(`${chinese["Cloud"]} Coding`)}.closest('.group-content').getBoundingClientRect().height>=108`);
    await open(bot(`${chinese["Cloud"]} Coding`));
    await clickMenu(chinese["Delete"]);
    await waitFor("document.querySelector('.sidebar-dialog')");
    await submit();
    await waitFor(`!${bot(`${chinese["Cloud"]} Coding`)}`);
    assert.equal((await state()).bots.length, 2);
    await waitFor("document.querySelector('.chat-pill').textContent.includes('Yobo')");
    await open(bot("News"));
    await clickMenu(chinese["Delete"]);
    await waitFor("document.querySelector('.sidebar-dialog')");
    await submit();
    await waitFor(`!${bot("News")}`);
    assert.equal((await state()).bots.length, 1);
    assert.equal(await run(`!!(${group(chinese["Ungrouped"])})`), false);
    assert.equal(await run("!!document.querySelector('.group-empty')"), true, "custom empty groups remain visible");
    assert.equal(await run("!!document.querySelector('.sidebar-machine')"), false);
    await click("document.querySelector('.sidebar-add-trigger')");
    const createGroupButton = `[...document.querySelectorAll('.sidebar-add-menu:popover-open button')].find(b=>b.textContent===${JSON.stringify(chinese["Create group"])})`;
    await waitFor(`(() => {
      const button = ${createGroupButton};
      if (!button) return false;
      const rect = button.getBoundingClientRect();
      return button.contains(document.elementFromPoint(rect.left + rect.width / 2, rect.top + rect.height / 2));
    })()`);
    await click(createGroupButton);
    await waitFor("document.querySelector('.create-group-modal')");
    assert.equal(await run("!!document.querySelector('.create-group-modal .select-trigger')"), false);
    await input("Standalone");
    await submit();
    await waitFor(group("Standalone"));
    assert.deepEqual(failures, []);
    console.error("Sidebar regression: all assertions passed");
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
