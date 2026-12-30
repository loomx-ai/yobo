const assert = require("node:assert/strict");
const { once } = require("node:events");
const test = require("node:test");
const fs = require("node:fs");
const os = require("node:os");
const path = require("node:path");
const { app, BrowserWindow } = require("electron");

if (process.platform === "linux") app.disableHardwareAcceleration();

test("a proactive reminder supports chat actions and a single on/off switch", async () => {
  const { buildRenderer } = require("./renderer-build.cjs");
  const out = fs.mkdtempSync(path.join(os.tmpdir(), "yobo-assistant-"));
  let win;
  try {
    await buildRenderer({
      entryPoints: [path.resolve(__dirname, "../../src/main.tsx")],
      bundle: true, outfile: path.join(out, "app.js"), jsx: "automatic",
      define: { "process.env.NODE_ENV": '"production"' },
      banner: { js: `
        const now = new Date().toISOString();
        const expiresAt = new Date(Date.now() + 20 * 60_000).toISOString();
        const bot = {id:'assistant',name:'Renamed assistant',engine:'codex',model:'',role:'Helper',instructions:'',color:'blue'};
        const state = {settings:{theme:'light',language:'en',workdir:'/tmp'},bots:[bot,{...bot,id:'other',name:'Yobo'}],
          assistant:{botId:'assistant',enabled:true,introduced:false,systemNotifications:true,timeZone:'UTC',quietStart:'22:00',quietEnd:'08:00',syncEnabled:true},
          conversations:[{id:'assistant',botId:'assistant',workdir:'/tmp'},{id:'other',botId:'other',workdir:'/tmp'}],
          messages:[{id:'source',conversationId:'assistant',role:'user',text:'Please check the result before 5.',created:now}],
          runs:[],routines:[],workItems:[],deliveries:[],approvals:[],tools:[],files:[],
          appInstalls:[],connections:[],connectionGrants:[],connectionRequests:[],connectorIntents:[],connectorReceipts:[]};
        let sequence = 1;
        const commands = [];
        const submissions = [];
        let assistantViewReads = 0;
        const reminder = {id:'notice',itemId:'item',version:1,status:'notified',evidenceMessageId:'source',expiresAt};
        localStorage.setItem('yobo-bot','other');
        window.desktop = {
          onAssistantNotification(callback) { window.openNotification = callback; return () => {}; },
        };
        window.addEventListener('error', event => console.error(event.error?.stack));
        window.EventSource = class {constructor(){window.events=this;}close(){}};
        const changed = () => { sequence++; window.events.onmessage(); };
        window.requireWorkReview = () => { reminder.workNeedsReview = true; changed(); };
        window.deliver = () => {
          state.messages.push({id:'notice-message',conversationId:'assistant',role:'assistant',text:'Please confirm the result before 5.',created:now,unread:true,reminder});
          changed();
        };
        window.fetch = async (url, options) => {
          if (String(url).split("?")[0] === '/v1/state') return Response.json({sequence,state,streams:{},runtimes:[]});
          if (url === '/v1/account') return Response.json({userId:'owner',email:'owner@example.invalid',signingIn:false});
          if (url.startsWith('/v1/assistant')) {
            if (!options.body) {
              assistantViewReads++;
              return Response.json({settings:state.assistant});
            }
            const command = JSON.parse(options.body);
            commands.push(command);
            if (command.action === 'introduce') {
              if (!document.querySelector('.assistant-intro')?.checkVisibility()) throw Error('Introduction committed before display');
              state.assistant.introduced = true;
            }
            if (command.action === 'settings') state.assistant.enabled = command.enabled;
            if (command.action === 'snooze') {
              reminder.status = 'snoozed';
              reminder.checkAt = command.checkAt;
            }
            if (command.action === 'done') reminder.status = 'done';
            changed();
            return Response.json({});
          }
          if (url === '/v1/conversations/assistant/messages') {
            submissions.push(JSON.parse(options.body));
            return Response.json({error:'This reminder changed. Review its latest status before continuing.'}, {status:409});
          }
          if (url.startsWith('/v1/conversations/') && url.endsWith('/read')) {
            if (JSON.parse(options.body).messageIds.includes('notice-message')) state.messages.at(-1).unread = false;
            changed();
          }
          return Response.json(url.endsWith('/models') ? [] : {});
        };
        window.clickText = (selector,text) => Array.from(document.querySelectorAll(selector)).find(el=>el.textContent.trim()===text)?.click();
      ` },
    });
    fs.writeFileSync(path.join(out, "index.html"), '<!doctype html><meta charset="utf-8"><link rel="stylesheet" href="app.css"><div id="root"></div><script src="app.js"></script>');
    await app.whenReady();
    win = new BrowserWindow({ show: false, width: 1100, height: 800, webPreferences: { partition: "assistant-test", backgroundThrottling: false } });
    win.webContents.on("console-message", (event) => {
      if (event.level === "error") console.error(event.message);
    });
    const painted = once(win, "ready-to-show", { signal: AbortSignal.timeout(10000) });
    await Promise.all([painted, win.loadFile(path.join(out, "index.html"))]);
    win.webContents.debugger.attach("1.3");
    await win.webContents.debugger.sendCommand("Emulation.setFocusEmulationEnabled", { enabled: true });
    const run = (script) => win.webContents.executeJavaScript(script);
    const waitFor = async (label, script) => {
      const deadline = Date.now() + 5000;
      while (Date.now() < deadline) {
        if (await run(script)) return;
        await new Promise((resolve) => setTimeout(resolve, 25));
      }
      const focus = await run(`({
        visible: !document.hidden, focused: document.hasFocus(),
        active: document.activeElement?.id || document.activeElement?.tagName,
        target: document.getElementById("chat-message-notice-message")?.checkVisibility(),
        introduced: state.assistant.introduced, unread: state.messages.at(-1).unread,
      })`);
      assert.fail(`Timed out: ${label} ${JSON.stringify({ windowVisible: win.isVisible(), ...focus })}`);
    };
    app.focus({ steal: true });
    win.show();
    win.focus();
    await waitFor("workspace ready", "!document.hidden && document.hasFocus() && !!window.events && !!window.openNotification && !!document.querySelector('.bot-row.active')");
    assert.equal(await run("document.querySelector('.bot-row.active').getAttribute('aria-label')"), "Yobo");
    await run("document.querySelector('.chat-pill').click()");
    await waitFor("details panel open", `(() => {
      const panel = document.querySelector('#bot-details[aria-hidden=false]');
      return panel?.checkVisibility({ visibilityProperty: true }) && !panel.getAnimations().length;
    })()`);
    assert.equal(await run("!!document.querySelector('.assistant-details')"), false);
    assert.deepEqual(await run("commands"), []);

    await run("deliver()");
    await waitFor("unread dot on assistant", "!!document.querySelector('.housekeeper .unread-dot')");
    assert.equal(await run("document.querySelector('.bot-row.active').getAttribute('aria-label')"), "Yobo");
    await run("window.openNotification({botId:'assistant',messageId:'notice-message'})");
    await waitFor("notification click focuses original", "document.activeElement?.id === 'chat-message-notice-message'");
    await waitFor("first explanation recorded after display", "state.assistant.introduced && !!document.querySelector('.assistant-intro')");
    await waitFor("opened reminder marked as read", "state.messages.at(-1).unread === false");
    await run("clickText('button','View original message')");
    assert.equal(await run("document.activeElement?.id"), "chat-message-source");
    assert.match(await run("document.activeElement.textContent"), /Please check the result before 5/);

    await run("clickText('button','Continue from reminder')");
    await waitFor("continue starts a draft", "document.querySelector('.composer [contenteditable=true]')?.textContent.includes('Continue working on this reminder.')");
    assert.deepEqual(await run("submissions"), []);
    await run("document.querySelector('button[aria-label=\"Send message\"]').click()");
    await waitFor("stale reminder leaves the draft", "document.querySelector('.error-toast')?.textContent.includes('This reminder changed')");
    assert.equal(await run("submissions[0].reminderId"), "notice");
    assert.match(await run("document.querySelector('.composer [contenteditable=true]').textContent"), /Continue working on this reminder/);
    await run("window.requireWorkReview()");
    await waitFor("restored reminder offers review and can still be handled", `(() => {
      const actions = document.querySelector('.assistant-reminder-actions');
      const labels = [...actions.querySelectorAll('button')].map(button => button.textContent);
      return actions.textContent.includes('Result needs review') && !labels.includes('Continue from reminder') && labels.includes('Mark handled');
    })()`);
    assert.equal(await run("document.querySelector('.assistant-reminder-actions').textContent.includes('Fewer reminders like this')"), false);
    await run("clickText('button','Remind me later')");
    await waitFor("snooze dialog", "!!document.querySelector('dialog[open] button[aria-label=\"Check again at\"]')");
    await run("document.querySelector('dialog[open] button[aria-label=\"Check again at\"]').click()");
    await waitFor("shared time picker opens in dialog", "!!document.querySelector('dialog[open] [role=listbox]:popover-open')");
    await run("document.querySelector('dialog [role=option]:nth-child(2)').click()");
    await run("clickText('dialog button','Save')");
    await waitFor("snooze saved", "reminder.status === 'snoozed' && !document.querySelector('dialog[open]')");
    const snooze = await run("commands.find(command => command.action === 'snooze')");
    assert.equal(snooze.reminderId, "notice");
    assert.ok(Date.parse(snooze.checkAt) < Date.parse(await run("expiresAt")));
    assert.match(await run("document.querySelector('.assistant-reminder-actions small').textContent"), /^Scheduled for later · /);
    await run("clickText('button','Mark handled')");
    await waitFor("only completed status remains", "reminder.status === 'done' && !document.querySelector('.assistant-reminder-actions button:nth-of-type(2)')");

    await run("clickText('button','Manage reminders')");
    await waitFor("reminder switch visible and on", "document.querySelector('.assistant-details[role=switch][aria-checked=true]')?.checkVisibility()");
    assert.equal(await run("document.querySelector('.assistant-details').textContent"), "Proactive reminders");
    await run("bot.engine = 'antigravity'; changed()");
    await waitFor("unsupported observation disclosed", "document.querySelector('.assistant-status')?.textContent.includes('Antigravity')");
    await run("bot.engine = 'codex'; changed()");
    await waitFor("supported observation restored", "!document.querySelector('.assistant-status')");
    assert.equal(await run("!!document.querySelector('#bot-details :is(.assistant-details[aria-expanded], .assistant-settings, .assistant-history)')"), false);
    if (process.env.YOBO_TEST_SCREENSHOT) fs.writeFileSync(process.env.YOBO_TEST_SCREENSHOT, (await win.webContents.capturePage()).toPNG());
    await run("clickText('.assistant-details','Proactive reminders')");
    await waitFor("switch saved off", "state.assistant.enabled === false && !!document.querySelector('.assistant-details[aria-checked=false]:enabled')");
    assert.equal(await run("document.querySelector('#chat-message-notice-message').textContent.includes('Please confirm the result before 5.')"), true);
    await run("document.querySelector('#bot-details button[aria-label=\"Close details\"]').click()");
    await waitFor("details closed", "!document.querySelector('.assistant-details')");
    await run("document.querySelector('.chat-pill').click()");
    await waitFor("off state persists when reopened", "document.querySelector('.assistant-details[aria-checked=false]')?.checkVisibility()");
    await run("document.querySelector('.assistant-details').focus()");
    win.webContents.sendInputEvent({ type: "keyDown", keyCode: "Space" });
    win.webContents.sendInputEvent({ type: "keyUp", keyCode: "Space" });
    await waitFor("switch saved on", "state.assistant.enabled === true && !!document.querySelector('.assistant-details[aria-checked=true]:enabled')");
    assert.deepEqual(await run("commands.filter(command => command.action === 'settings')"), [
      { action: "settings", enabled: false },
      { action: "settings", enabled: true },
    ]);
    assert.equal(await run("assistantViewReads"), 0);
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
