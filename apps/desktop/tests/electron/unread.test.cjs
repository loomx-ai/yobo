const assert = require("node:assert/strict");
const test = require("node:test");
const fs = require("node:fs");
const os = require("node:os");
const path = require("node:path");

test("unread Bot replies show a blue dot until their conversation is viewed", async () => {
  const { app, BrowserWindow } = require("electron");
  const { buildRenderer } = require("./renderer-build.cjs");
  const out = fs.mkdtempSync(path.join(os.tmpdir(), "yobo-unread-"));
  let win;
  try {
    await buildRenderer({
      entryPoints: [path.resolve(__dirname, "../../src/main.tsx")],
      bundle: true, outfile: path.join(out, "app.js"), jsx: "automatic",
      define: { "process.env.NODE_ENV": '"production"' },
      banner: { js: `
        const now = new Date().toISOString();
        const bot = {id:'first',name:'First',engine:'codex',model:'',role:'Helper',instructions:'',color:'blue'};
        const state = {settings:{theme:'light',language:'en',workdir:'/tmp'},bots:[bot,{...bot,id:'second',name:'Second'}],
          conversations:[{id:'first',botId:'first',workdir:'/tmp'},{id:'second',botId:'second',workdir:'/tmp'}],messages:[],
          runs:[],routines:[],workItems:[],deliveries:[],approvals:[],tools:[],files:[],
          appInstalls:[],connections:[],connectionGrants:[],connectionRequests:[],connectorIntents:[],connectorReceipts:[]};
        let sequence = 1;
        window.addEventListener('error', event => console.error(event.error?.stack));
        window.EventSource = class {constructor(){window.events=this;}close(){}};
        window.deliver = (chat, id, fields) => {
          state.messages.push({id,conversationId:chat,role:'assistant',text:id,created:now,unread:true,...fields});
          sequence++;
          window.events.onmessage();
        };
        window.fetch = async (url, options) => {
          if (String(url).split("?")[0] === '/v1/state') return Response.json({sequence,state,streams:{},runtimes:[]});
          if (url === '/v1/account') return Response.json({userId:'',email:'',signingIn:false});
          if (url.startsWith('/v1/conversations/') && url.endsWith('/read')) {
            const chat = url.split('/')[3];
            const {messageIds} = JSON.parse(options.body);
            for (const message of state.messages) {
              if (message.conversationId === chat && messageIds.includes(message.id)) message.unread = false;
            }
            sequence++;
          }
          return Response.json(url.endsWith('/models') ? [] : {});
        };
      ` },
    });
    fs.writeFileSync(path.join(out, "index.html"), '<!doctype html><meta charset="utf-8"><link rel="stylesheet" href="app.css"><div id="root"></div><script src="app.js"></script>');
    await app.whenReady();
    win = new BrowserWindow({ width: 1100, height: 800, webPreferences: { partition: "unread-test" } });
    win.webContents.on("console-message", (event) => {
      if (event.level === "error") console.error(event.message);
    });
    await win.loadFile(path.join(out, "index.html"));
    const run = (script) => win.webContents.executeJavaScript(script);
    const waitFor = async (label, predicate) => {
      const deadline = Date.now() + 5000;
      while (Date.now() < deadline) {
        if (await predicate()) return;
        await new Promise((resolve) => setTimeout(resolve, 25));
      }
      assert.fail("Timed out: " + label);
    };
    const dot = (name) => run(`!!document.querySelector('.bot-row[aria-label="${name}"] .unread-dot')`);
    await waitFor("workspace loaded", () => run("!!window.events && !!document.querySelector('.bot-row')"));
    assert.equal(await dot("First"), false);
    win.hide();
    await waitFor("window is no longer focused", () => run("!document.hasFocus()"));
    await run("deliver('first','First background reply'); deliver('second','Hello from Second',{role:'bot',exchangeKind:'reply',fromBotId:'second',toBotId:'first'})");
    win.showInactive();
    await waitFor("both conversations show unread dots", async () => await dot("First") && await dot("Second"));
    assert.equal(await run("document.querySelector('.bot-row[aria-label=Second] small').textContent"), "Hello from Second");
    win.show();
    win.webContents.debugger.attach();
    await win.webContents.debugger.sendCommand("Emulation.setFocusEmulationEnabled", { enabled: true });
    await waitFor("the viewed conversation clears", async () => !await dot("First"));
    assert.equal(await dot("Second"), true);
    await run("document.querySelector('.bot-row[aria-label=Second]').click()");
    await waitFor("the collapsed exchange is visible", () => run("!!document.querySelector('.exchange-peer')"));
    assert.equal(await dot("Second"), true, "a collapsed exchange has not displayed its messages");
    await run("document.querySelector('.exchange-peer').click()");
    await waitFor("opening the exchange clears its dot", async () => !await dot("Second"));
    await run("document.querySelector('.exchange-footer button').click()");
    await waitFor("main transcript restored", () => run("!!document.querySelector('.composer')"));
    await run("deliver('second','Foreground reply')");
    await waitFor("foreground reply is marked read", () => run("state.messages.at(-1).unread === false"));
    await run(`{
      for (let i = 0; i < 45; i++) deliver("second", "row-" + i);
    }`);
    await waitFor("latest visible reply is read", () => run("!state.messages.at(-1).unread"));
    assert.equal(await run("state.messages.find(m => m.id === 'row-0').unread"), true, "offscreen messages stay unread");
    await run("document.getElementById('chat-message-row-0').scrollIntoView({block:'center'})");
    await waitFor("scrolling into view acknowledges the older message", () => run("!state.messages.find(m => m.id === 'row-0').unread"));
    await run(`{
      const dialog = document.body.appendChild(document.createElement('dialog'));
      dialog.showModal();
      deliver('second', 'behind-modal');
    }`);
    await waitFor("covered message rendered", () => run("!!document.getElementById('chat-message-behind-modal')"));
    await run("document.getElementById('chat-message-behind-modal').scrollIntoView(); new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)))");
    assert.equal(await run("state.messages.at(-1).unread"), true);
    await run("document.querySelector('dialog[open]').close()");
    await waitFor("closing the dialog rechecks visibility", () => run("!state.messages.at(-1).unread"));
  } catch (error) {
    process.exitCode = 1;
    console.error(error);
    throw error;
  } finally {
    win?.destroy();
    fs.rmSync(out, { recursive: true, force: true });
    setImmediate(() => app.exit(process.exitCode || 0));
  }
});
