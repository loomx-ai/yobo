const assert = require("node:assert/strict");
const fs = require("node:fs");
const os = require("node:os");
const path = require("node:path");
const test = require("node:test");
const { imageCaption } = require("../fixtures/dingtalk.json");

test("DingTalk settings verify identity, save rules and replies, and verify notification destinations", async () => {
  const { app, BrowserWindow } = require("electron");
  const { buildRenderer } = require("./renderer-build.cjs");
  const out = fs.mkdtempSync(path.join(os.tmpdir(), "yobo-dingtalk-ui-"));
  let win;
  try {
    await buildRenderer({
      stdin: {
        resolveDir: path.resolve(__dirname, "../../src"),
        loader: "tsx",
        contents: `
          import { createRoot } from "react-dom/client";
          import { App } from "./app/App";
          import { SettingsModal } from "./features/settings/settings-modal";
          import { LocaleContext } from "./i18n";
          import "./style.css";
          const noop = () => {};
          const data = window.fixtureSnapshot;
          const root = createRoot(document.getElementById("root"));
          window.showApp = () => root.render(<App />);
          root.render(
            <LocaleContext value="en"><SettingsModal settings={data.state.settings} runtimes={data.runtimes} snapshot={data}
              accountBusy={false} onSignOut={noop} onClose={noop} onSave={async () => {}} onRefresh={noop}
              onPrepare={noop} onError={noop} onKey={async () => {}}
              onOpenChannelConversation={(bot, conversation) => { window.openedChannel = [bot, conversation]; }} /></LocaleContext>
          );
        `,
      },
      bundle: true,
      outfile: path.join(out, "app.js"),
      jsx: "automatic",
      define: { "process.env.NODE_ENV": '"production"' },
      banner: { js: `
        const now = new Date().toISOString();
        const account = {id:'robot',name:'fixture',clientId:'fixture',owner:'',org:'org',disabled:false,lastDecision:'sender_not_allowed',
          access:'owner',members:[],defaultBot:'bot',rules:[],groups:[{id:'release-group',name:'Release group',enabled:true,access:'owner',shared:false,ordinary:false,wake:'mention'}],workspace:'',
          reply:{mode:'auto',template:'',noStream:false,noReaction:false,progress:'off',interim:false,reasoning:false}};
        const snapshot = window.fixtureSnapshot = {sequence:1,streams:{},runtimes:[],state:{
          settings:{workdir:'/tmp',theme:'light',language:'en',defaultEngine:'codex'},
          bots:[{id:'bot',name:'Release Bot',role:'Helper',instructions:'',engine:'codex',model:'',color:'blue'}],
          conversations:[{id:'chat',botId:'bot',workdir:'/tmp',created:now}],routines:[],workItems:[],deliveries:[],
          messages:[],runs:[],files:[],tools:[],approvals:[],connections:[],appInstalls:[],connectionGrants:[],connectorIntents:[]}};
        window.channelWrites = [];
        window.channelDeletes = [];
        window.channelConversations = [];
        window.channelReads = 0;
        let deleted = false;
        const targets = [{id:'private-receipt',kind:'direct',chat:'dm-owner',verified:false}];
        const deliveries = window.channelDeliveries = [];
        window.EventSource = class {close(){}};
        window.fetch = async (url, options={}) => {
          if (String(url).split("?")[0] === '/v1/state') return Response.json(snapshot);
          if (url === '/v1/account') return Response.json({email:''});
          if (url === '/v1/device-sync/group') return Response.json({enabled:true,environmentId:'local',name:'This device',
            members:[{id:'target',name:'Target device',route:'',profile:'fixture',online:true,migration:true}]});
          if (url.startsWith('/v1/device-sync/client/')) return new Response(null, {status:404});
          if (url === '/v1/files/wide' || url === '/v1/files/tall') {
            const wide = url.endsWith('/wide');
            const [width, height] = wide ? [1200, 360] : [360, 1200];
            if (!wide) await new Promise(resolve => setTimeout(resolve, 100));
            const svg = '<svg xmlns="http://www.w3.org/2000/svg" width="' + width + '" height="' + height + '">'
              + '<rect width="100%" height="100%" fill="#faf5e5"/><rect x="5%" y="12%" width="90%" height="76%" fill="none" stroke="#143440" stroke-width="10"/>'
              + '<text x="50%" y="50%" dy=".35em" text-anchor="middle" font-family="sans-serif" font-weight="bold" font-size="' + (wide ? 180 : 65) + '" fill="#143440">268507</text></svg>';
            return new Response(svg, {headers:{'Content-Type':'image/svg+xml'}});
          }
          if (url === '/v1/channels/dingtalk' && options.method === 'GET') {
            window.channelReads++;
            const response = Response.json(deleted ? [] : [{account,status:window.channelStatus || 'online',warnings:[],conversations:window.channelConversations,deliveries,targets,
              bindingCandidates:account.owner ? [] : [{id:'received-dm',name:'Test user',identity:'staff-owner'}]}]);
            if (window.holdChannelRead) {
              window.holdChannelRead = false;
              await new Promise(resolve => { window.releaseChannelRead = resolve; });
            }
            return response;
          }
          if (options.body) window.channelWrites.push({url,body:JSON.parse(options.body)});
          if (url === '/v1/conversations/ding-chat/read') {
            const {messageIds} = JSON.parse(options.body);
            for (const m of snapshot.state.messages) if (messageIds.includes(m.id)) m.unread = false;
            snapshot.sequence++;
          }
          if (url.endsWith('/retry')) {
            const delivery = deliveries.find(d => d.id === decodeURIComponent(url.split('/').at(-2)));
            delivery.state = 'sent';
          }
          if (url === '/v1/runs/current-run/cancel') {
            snapshot.state.runs[0].status = 'cancelled';
            delete snapshot.state.migrationBots.bot.blocker;
            snapshot.sequence++;
          }
          if (url.endsWith('/bind-owner')) account.owner = 'owner';
          if (url.endsWith('/disconnect')) account.disabled = true;
          if (url === '/v1/channels/dingtalk/robot' && options.method === 'DELETE') {
            window.channelDeletes.push(url);
            deleted = true;
          }
          if (url.endsWith('/match')) return Response.json(account.rules.length ? {reason:'rule',rule:1,bot:'bot'} : {reason:'default',rule:0,bot:'bot'});
          if (url === '/v1/channels/dingtalk/robot' && options.method === 'PUT') {
            const { groups, ...settings } = JSON.parse(options.body);
            Object.assign(account, settings);
            account.groups = account.groups.map(group => groups.find(change => change.id === group.id) || group);
          }
          if (url.endsWith('/notifications') && JSON.parse(options.body).test) {
            const id = 'private-receipt:notification_test';
            const prior = deliveries.find(d => d.id === id);
            if (prior) {
              targets[0].verified = true;
              Object.assign(prior, {state:'sent',failureReason:undefined});
            } else {
              deliveries.push({id,notificationTarget:'private-receipt',state:'failed',failureReason:'direct_send_blocked'});
            }
          }
          return Response.json({});
        };
      ` },
    });
    fs.writeFileSync(path.join(out, "index.html"), '<!doctype html><meta charset="utf-8"><link rel="stylesheet" href="app.css"><div id="root"></div><script src="app.js"></script>');
    await app.whenReady();
    win = new BrowserWindow({ width: 1024, height: 760, show: false, webPreferences: { backgroundThrottling: false } });
    win.webContents.on("console-message", (details) => {
      if (details.level === "error") console.error(details.message);
    });
    await win.loadFile(path.join(out, "index.html"));
    const run = (code) => win.webContents.executeJavaScript(code).catch((cause) => { throw new Error(code, { cause }); });
    const waitFor = (condition) => run(`new Promise((resolve,reject)=>{
      const start=Date.now();
      const check=()=>{if(${condition})resolve(true);else if(Date.now()-start>3000)reject(Error('Timed out: '+${JSON.stringify(condition)}));else setTimeout(check,25);};check();
    })`);
    const click = async (label) => {
      const expression = `[...document.querySelectorAll('button')].find(b=>b.getClientRects().length && (b.textContent.trim()===${JSON.stringify(label)} || b.querySelector(':scope > .dingtalk-row-copy > span')?.textContent.trim()===${JSON.stringify(label)}))`;
      await waitFor(expression);
      await run(expression + ".click()");
    };
    const back = () => run("document.querySelector('.dingtalk-settings button[aria-label=Back]').click()");
    const holdRead = async () => {
      await run("window.holdChannelRead = true");
      await waitFor("window.releaseChannelRead");
      return run("window.channelReads");
    };
    const releaseRead = () => run("window.releaseChannelRead(); window.releaseChannelRead = undefined");
    const choose = async (label, option) => {
      await run(`[...document.querySelectorAll('.select-trigger')].find(b=>b.getAttribute('aria-label')===${JSON.stringify(label)}).click()`);
      const item = `[...document.querySelectorAll('[role=option]')].find(b=>b.getClientRects().length && b.textContent.trim()===${JSON.stringify(option)})`;
      await waitFor(item);
      await run(item + ".click()");
    };
    await waitFor("document.querySelector('.settings-layout nav button:nth-child(3)')");
    await run("document.querySelector('.settings-layout nav button:nth-child(3)').click()");
    await waitFor("document.querySelector('.dingtalk-row')");
    await run("document.querySelector('.dingtalk-row').click()");
    await waitFor("document.querySelector('.dingtalk-settings h3')?.textContent === 'Release Bot'");
    assert.ok(await run("getComputedStyle(document.querySelector('.dingtalk-panel .dingtalk-row:nth-child(2)')).borderTopWidth === '0px'"));
    assert.ok(await run("!document.querySelector('.dingtalk-settings').textContent.includes('Delete DingTalk channel')"));
    await click("Confirm identity");
    await waitFor("document.querySelector('.dingtalk-settings h3')?.textContent === 'Private chat'");
    await click("This is me");
    await waitFor("!document.querySelector('.dingtalk-settings button[disabled]') && window.channelWrites.length === 1");
    assert.deepEqual(await run("window.channelWrites.shift()"), { url: "/v1/channels/dingtalk/robot/bind-owner", body: { candidate: "received-dm" } });
    await back();
    await click("Message routing");
    await click("Add rule");
    await choose("Receiving Bot", "Release Bot");
    await click("Save rule");
    await waitFor("document.querySelector('.dingtalk-settings h3')?.textContent === 'Message routing'");
    assert.deepEqual(await run("window.channelWrites.shift().body.rules"), [{ kind:"", conversation:"", sender:"", bot:"bot", disabled:false }]);
    await click("Test routing");
    await click("Check match");
    await waitFor("document.querySelector('.dingtalk-settings [role=status]')?.textContent.includes('Release Bot')");
    assert.deepEqual(await run("window.channelWrites.map(x=>x.url)"), ["/v1/channels/dingtalk/robot/match"]);
    for (const width of [1024, 420]) {
      win.setContentSize(width, 700);
      await new Promise((resolve) => setTimeout(resolve, 100));
      assert.ok(await run("(() => { const s=document.querySelector('.settings-content');return s.scrollWidth <= s.clientWidth + 1; })()"), "DingTalk settings fit the dialog width");
      if (process.env.YOBO_DINGTALK_SCREENSHOTS) {
        fs.writeFileSync(path.join(process.env.YOBO_DINGTALK_SCREENSHOTS, `dingtalk-${width}.png`), (await win.webContents.capturePage()).toPNG());
      }
    }
    await back();
    await back();
    await click("Robot settings");
    assert.ok(await run("[...document.querySelectorAll('.dingtalk-setting-group h4')].some(h=>h.textContent==='AI card settings')"));
    await choose("Reply style", "Markdown");
    assert.ok(await run("![...document.querySelectorAll('.dingtalk-setting-group h4')].some(h=>h.textContent==='AI card settings')"));
    assert.ok(await run("[...document.querySelectorAll('.dingtalk-setting-group h4')].some(h=>h.textContent==='Task progress display')"));
    await click("Save robot settings");
    await waitFor("document.querySelector('.dingtalk-saved')");
    assert.equal(await run("window.channelWrites.at(-1).body.reply.mode"), "markdown");
    await choose("Reply style", "AI card");
    await waitFor("document.querySelector('.dingtalk-input-row input')");
    for (const width of [1024, 420]) {
      win.setContentSize(width, 760);
      await waitFor("window.innerWidth === " + width);
      assert.ok(await run("document.querySelector('.settings-content').scrollWidth <= document.querySelector('.settings-content').clientWidth + 1"));
      if (process.env.YOBO_DINGTALK_SCREENSHOTS) {
        fs.writeFileSync(path.join(process.env.YOBO_DINGTALK_SCREENSHOTS, `dingtalk-reply-${width}.png`), (await win.webContents.capturePage()).toPNG());
      }
    }
    await back();
    await click("Routine notifications");
    await choose("Notification destination", "My DingTalk private chat");
    assert.ok(await run("[...document.querySelectorAll('button')].find(b=>b.textContent==='Save notification settings').disabled"));
    await run("void (window.confirm = () => true)");
    await click("Send test notification");
    await waitFor("document.querySelector('.dingtalk-form [role=status]')?.textContent.includes('DingTalk blocked proactive private messages')");
    assert.ok(await run("[...document.querySelectorAll('button')].find(b=>b.textContent==='Save notification settings').disabled"));
    await click("Send test notification");
    await waitFor("[...document.querySelectorAll('button')].some(b=>b.textContent==='Save notification settings' && !b.disabled)");
    await click("Save notification settings");
    await waitFor("document.querySelector('.dingtalk-saved')");
    assert.deepEqual(await run("window.channelWrites.slice(-3).map(w=>w.body)"), [
      {target:"private-receipt",test:true},{target:"private-receipt",test:true},{target:"private-receipt",routines:[]},
    ]);
    await back();
    await click("Group chats");
    await click("Release group");
    assert.equal(await run("document.querySelector('.dingtalk-form textarea')"), null);
    await choose("Who can send instructions in this group", "Selected organization members");
    await waitFor("document.querySelector('.dingtalk-form textarea')");
    await run(`(() => {
      const input = document.querySelector('.dingtalk-form textarea');
      Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value').set.call(input, 'staff-member');
      input.dispatchEvent(new Event('input', { bubbles: true }));
    })()`);
    await click("Save group settings");
    await waitFor("document.querySelector('.dingtalk-saved')");
    assert.deepEqual(await run("window.channelWrites.at(-1).body.groups.map(g=>[g.access,g.members])"), [["members", ["staff-member"]]]);
    for (const width of [1024, 420]) {
      win.setContentSize(width, 760);
      await waitFor("window.innerWidth === " + width);
      assert.ok(await run("document.querySelector('.settings-content').scrollWidth <= document.querySelector('.settings-content').clientWidth + 1"));
    }
    await run("document.querySelector('.dingtalk-switch').click()");
    await click("Save group settings");
    await waitFor("document.querySelector('.dingtalk-saved')");
    assert.equal(await run("window.channelWrites.at(-1).body.groups[0].enabled"), false);
    await back();
    await back();
    const readsBeforeDisconnect = await holdRead();
    await click("Disconnect DingTalk");
    await waitFor("window.channelWrites.at(-1)?.url.endsWith('/disconnect')");
    assert.equal(await run("window.channelReads"), readsBeforeDisconnect, "wait for the obsolete read before refreshing settings");
    await releaseRead();
    await waitFor("[...document.querySelectorAll('button')].some(b=>b.textContent==='Reconnect DingTalk')");
    await run(`{
      window.channelConversations.push({id:'history',bot:'bot',kind:'group',chat:'release-group'});
      window.channelStatus = 'migrated';
    }`);
    await waitFor("document.querySelector('.dingtalk-status')?.textContent === 'Moved to another device'");
    assert.deepEqual(await run("[...document.querySelectorAll('.dingtalk-panel button')].map(b=>b.textContent.trim())"), ["DingTalk conversations"]);
    assert.equal(await run("document.querySelector('.dingtalk-actions')"), null);
    await click("DingTalk conversations");
    await click("Release group");
    assert.deepEqual(await run("window.openedChannel"), ["bot", "history"]);
    await back();
    await run("window.channelStatus = 'migration_recovery'");
    await waitFor("document.querySelector('.dingtalk-status')?.textContent === 'Ownership needs verification'");
    assert.equal(await run("document.querySelector('.dingtalk-actions')"), null);
    await run("window.channelStatus = 'offline'; window.channelConversations.length = 0");
    await click("Reconnect DingTalk");
    await waitFor("document.querySelector('.dingtalk-settings h3')?.textContent === 'Use an existing DingTalk robot'");
    assert.deepEqual(await run("[...document.querySelectorAll('.dingtalk-credentials input')].map(n=>n.value)"), ["fixture", ""]);
    await back();
    await run("void (window.confirm = () => false)");
    await click("Delete DingTalk channel");
    assert.deepEqual(await run("window.channelDeletes"), []);
    await run("void (window.confirm = () => true)");
    await click("Delete DingTalk channel");
    await waitFor("document.querySelector('.dingtalk-settings').textContent.includes('No DingTalk robots connected.')");
    assert.deepEqual(await run("window.channelDeletes"), ["/v1/channels/dingtalk/robot"]);
    await click("Connect DingTalk");
    await waitFor("document.querySelector('.dingtalk-settings h3')?.textContent === 'Use an existing DingTalk robot'");
    assert.deepEqual(await run("[...document.querySelectorAll('.dingtalk-credentials input')].map(n=>n.type)"), ["text", "password"]);
    await back();
    win.setContentSize(1024, 760);
    win.showInactive();
    win.webContents.debugger.attach();
    await win.webContents.debugger.sendCommand("Emulation.setFocusEmulationEnabled", { enabled: true });
    await run(`(() => {
      const state = window.fixtureSnapshot.state;
      const now = new Date().toISOString();
      state.conversations.push({id:'ding-chat',botId:'bot',source:'dingtalk:fixture',workdir:'/tmp',created:now});
      state.files.push({id:'wide',name:'wide.svg'}, {id:'tall',name:'tall.svg'});
      state.messages.push(
        {id:'desktop',conversationId:'chat',text:'Desktop hello',role:'assistant',created:now},
        {id:'quoted-dm',conversationId:'ding-chat',text:'What did I quote?',quote:{messageId:'',text:'Original excerpt'},role:'user',senderName:'Lin',created:now},
        {id:'second-dm',conversationId:'ding-chat',text:'[Image]',source:'dingtalk',files:['tall'],role:'user',senderName:'Chen',created:now},
        {id:'ding-reply',conversationId:'ding-chat',text:'A DingTalk reply',role:'assistant',unread:true,created:now},
        {id:'expired-question',conversationId:'ding-chat',runId:'old-question-run',text:'',role:'assistant',created:now,question:{text:'Which group?',options:[],answer:'[failed]',resolution:'expired'}},
        {id:'handled-question',conversationId:'ding-chat',text:'',role:'assistant',created:now,question:{text:'Which link?',options:[],answer:'[completed]',resolution:'handled'}},
        {id:'latest-dm',conversationId:'ding-chat',text:${JSON.stringify("[Image]\n" + imageCaption)},files:['wide'],role:'user',senderName:'Chen',created:now},
      );
      state.runs.push({id:'current-run',conversationId:'ding-chat',botId:'bot',status:'running',phase:'router',created:now});
      state.migrationBots = {bot:{blocker:'migration_busy',routines:0,
        owner:{identity:'local/chat',version:0,phase:'active',address:{environmentId:'local',conversationId:'chat',botId:'bot'}}}};
      state.runs.push({id:'old-question-run',conversationId:'ding-chat',botId:'bot',status:'completed',phase:'done',created:now,
        report:{outcome:'needs_input',summary:'Recipient found before the question.'}});
      window.channelDeliveries.push(
        {id:'old-receipt:old-run:end',conversation:'ding-chat',messageId:'ding-reply',state:'failed',canRetry:true},
        {id:'old-receipt:unconfirmed',conversation:'ding-chat',messageId:'ding-reply',state:'unknown'},
        {id:'current-receipt:progress',conversation:'ding-chat',state:'failed',canRetry:true},
        {id:'expired-receipt:expired-question:question',conversation:'ding-chat',messageId:'expired-question',state:'failed',canRetry:true},
      );
      deleted = false;
      window.channelConversations.push({id:'ding-chat',bot:'bot',kind:'direct',sender:'owner',chat:'dm-owner'});
      window.desktop = {platform:'darwin'};
      window.showApp();
    })()`);
    await waitFor("document.querySelector('.bot-row small')?.textContent === 'Started'");
    await waitFor("document.querySelector('.transcript')?.textContent.includes('Desktop hello')");
    assert.ok(await run("!document.querySelector('.transcript').textContent.includes('A DingTalk reply')"));
    assert.ok(await run("document.querySelector('.bot-row .avatar').dataset.activity === 'thinking' && !document.querySelector('.transcript .reply-feedback')"));
    await click("DingTalk conversations");
    await waitFor("document.querySelector('.channel-transcript')?.textContent.includes('What did I quote?')");
    await waitFor(`(() => {
      const image = document.querySelector('#chat-message-second-dm .message-files img');
      const transcript = document.querySelector('.channel-transcript');
      return image?.naturalHeight === 1200 && transcript.scrollHeight - transcript.clientHeight - transcript.scrollTop < 2;
    })()`);
    assert.ok(await run("!document.querySelector('dialog[open]') && !document.querySelector('.main:not([hidden]) .composer')"));
    assert.ok(await run("document.querySelector('.channel-transcript .message-quote')?.textContent.includes('Original excerpt')"));
    assert.ok(await run("document.querySelector('.channel-transcript .message.assistant')?.textContent.includes('A DingTalk reply') && !document.querySelector('.channel-transcript').textContent.includes('Desktop hello')"));
    assert.deepEqual(await run("[...document.querySelectorAll('.channel-transcript .exchange-author-name')].map(n=>n.textContent)"), ["Lin", "Chen", "Release Bot", "Release Bot", "Release Bot", "Chen"]);
    assert.ok(await run(`(() => {
      const question = document.querySelector('#chat-message-expired-question');
      const details = question.querySelector('details');
      return details?.querySelector('summary').textContent === 'Question expired' && !details.open &&
        !question.querySelector('.channel-delivery') &&
        document.querySelector('#chat-message-handled-question .channel-question-status')?.textContent === 'Already handled';
    })()`));
    await run("document.querySelector('#chat-message-expired-question summary').click()");
    assert.ok(await run("document.querySelector('#chat-message-expired-question details[open] p')?.textContent === 'Recipient found before the question.'"));
    await run("document.querySelector('#chat-message-ding-reply').scrollIntoView({block:'center'})");
    await waitFor("window.channelWrites.some(w => w.url === '/v1/conversations/ding-chat/read' && w.body.messageIds.includes('ding-reply'))");
    await run("document.querySelector('.channel-chat-pill > button[aria-label=\"Open chat with Release Bot\"]').click()");
    await waitFor("document.querySelector('.main:not([hidden]) .transcript')?.textContent.includes('Desktop hello')");
    await run("document.querySelector('.bot-row').click()");
    assert.ok(await run("!document.querySelector('.channel-transcript') && document.querySelector('.main:not([hidden]) .composer')"));
    await click("DingTalk conversations");
    await waitFor("document.querySelector('.channel-transcript')?.textContent.includes('A DingTalk reply')");
    await waitFor("document.querySelector('#chat-message-ding-reply .channel-delivery[data-state=failed] button')");
    assert.ok(await run(`document.querySelector('.channel-task [role=status]').textContent === 'Started'
      && document.querySelector('.channel-task .avatar').getBoundingClientRect().width === 26
      && !document.querySelector('#chat-message-ding-reply .channel-delivery[data-state=unknown] button')
      && !document.querySelector('.channel-other-deliveries').open`));
    const openBotMenu = () => run("document.querySelector('.bot-row').dispatchEvent(new MouseEvent('contextmenu', {bubbles:true,clientX:210,clientY:170}))");
    const moveDevice = "[...document.querySelectorAll('.sidebar-menu > button')].find(b => b.textContent.includes('Move conversation to device'))";
    const menuKey = (key) => run(`document.activeElement.dispatchEvent(new KeyboardEvent('keydown', {key:${JSON.stringify(key)},bubbles:true}))`);
    await openBotMenu();
    await waitFor(`${moveDevice}?.getAttribute('aria-disabled') === 'true' && document.activeElement?.closest('.sidebar-menu')`);
    await run(`new Promise(resolve => {
      const transcript = document.querySelector('.channel-transcript');
      transcript.addEventListener('scroll', () => resolve(), { once: true });
      transcript.scrollTop += transcript.scrollTop > 0 ? -1 : 1;
    })`);
    assert.ok(await run("document.querySelector('.sidebar-menu:popover-open')"), "scrolling the transcript keeps the sidebar menu open");
    const busyItem = await run(`(() => {
      const item = ${moveDevice};
      const reason = document.getElementById(item.getAttribute('aria-describedby'));
      const visibleReason = reason?.getClientRects().length ? reason.textContent : null;
      for (const key of ['ArrowDown', 'ArrowDown', 'ArrowRight']) {
        document.activeElement.dispatchEvent(new KeyboardEvent('keydown', {key,bubbles:true}));
      }
      item.click();
      return { reason: visibleReason, focused: document.activeElement.getAttribute('aria-label') };
    })()`);
    assert.deepEqual(busyItem, { reason: "The Bot is working. Try again after it finishes.", focused: "Move conversation to device" });
    assert.equal(await run("document.querySelector('.sidebar-submenu, .migration-dialog')"), null);
    await menuKey("Escape");
    await waitFor("!document.querySelector('.sidebar-menu')");
    for (const width of [1280, 420]) {
      win.setContentSize(width, 760);
      await waitFor("window.innerWidth === " + width);
      await waitFor("[...document.querySelectorAll('.channel-transcript .message-files img')].filter(img => img.complete && img.naturalWidth).length === 2");
      const previews = await run(`['latest-dm', 'second-dm'].map(id => {
        const bubble = document.querySelector('#chat-message-' + id + ' .message-body');
        const img = bubble.querySelector('img');
        const caption = bubble.querySelector('.message-content');
        const rect = img.getBoundingClientRect();
        const frame = bubble.getBoundingClientRect();
        return { caption:caption.textContent, imageFirst:rect.bottom <= caption.getBoundingClientRect().top,
          fits:rect.left >= frame.left && rect.right <= frame.right, width:rect.width, height:rect.height,
          bubbleWidth:frame.width, naturalRatio:img.naturalWidth / img.naturalHeight };
      })`);
      assert.deepEqual(previews.map(p => p.caption), [imageCaption, "[Image]"]);
      assert.ok(previews[0].width > 160);
      for (const p of previews) {
        assert.ok(p.imageFirst && p.fits && p.height <= 320 && p.bubbleWidth - p.width <= 38, JSON.stringify({ viewport: width, ...p }));
        assert.ok(Math.abs(p.width - p.height * p.naturalRatio) < 1, "the preview preserves the original proportions");
      }
      assert.ok(await run("(() => { const t = document.querySelector('.channel-transcript'); return t.scrollWidth <= t.clientWidth + 1; })()"));
      if (process.env.YOBO_DINGTALK_SCREENSHOTS) {
        await run(`new Promise(resolve => requestAnimationFrame(() => {
          document.documentElement.dataset.theme = ${JSON.stringify(width === 420 ? 'dark' : 'light')};
          const t = document.querySelector('.channel-transcript');
          t.scrollTop = t.scrollHeight;
          requestAnimationFrame(() => requestAnimationFrame(resolve));
        }))`);
        fs.writeFileSync(path.join(process.env.YOBO_DINGTALK_SCREENSHOTS, `dingtalk-chat-${width}.png`), (await win.webContents.capturePage()).toPNG());
      }
    }
    await run("document.querySelector('#chat-message-latest-dm .image-attachment-preview').click()");
    await waitFor("document.querySelector('dialog[open] .image-attachment-viewer img')?.naturalWidth === 1200");
    await run("document.querySelector('dialog[open] .image-gallery-close').click()");
    await waitFor("!document.querySelector('dialog[open]')");
    const readsBeforeRetry = await holdRead();
    await run("document.querySelector('#chat-message-ding-reply .channel-delivery[data-state=failed] button').click()");
    await waitFor("window.channelWrites.at(-1)?.url.endsWith('/retry')");
    assert.equal(await run("window.channelReads"), readsBeforeRetry, "wait for the obsolete read before refreshing deliveries");
    assert.ok(await run("Boolean(document.querySelector('#chat-message-ding-reply .channel-delivery[data-state=sending]'))"));
    await releaseRead();
    await waitFor("!document.getElementById('dingtalk-delivery-old-receipt:old-run:end')");
    assert.equal(await run("decodeURIComponent(window.channelWrites.at(-1).url)"), "/v1/channels/dingtalk/deliveries/old-receipt:old-run:end/retry");
    win.setContentSize(1024, 760);
    await waitFor("window.innerWidth === 1024");
    await run("document.querySelector('.channel-task button').click()");
    await waitFor("!document.querySelector('.channel-task')");
    assert.equal(await run("window.channelWrites.at(-1).url"), "/v1/runs/current-run/cancel");
    await waitFor("document.querySelector('.bot-row .avatar')?.dataset.activity === 'idle'");
    assert.equal(await run("document.querySelector('.bot-row .avatar').getAnimations({subtree:true}).length"), 0);
    await run("new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)))");
    await openBotMenu();
    await waitFor(`${moveDevice}?.getAttribute('aria-disabled') === 'false'`);
    await run(`${moveDevice}.click()`);
    await waitFor("document.querySelector('.sidebar-submenu button')?.textContent === 'Target device'");
    await menuKey("Escape");
    await menuKey("Escape");
    await waitFor("!document.querySelector('.sidebar-menu')");
    await run("document.querySelector('.bot-row').click()");
    await waitFor("!document.querySelector('.channel-transcript') && document.querySelector('.main:not([hidden]) .transcript')?.textContent.includes('Desktop hello')");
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
