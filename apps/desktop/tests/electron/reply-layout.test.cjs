const chinese = require("../../../shared/test-data/chinese.json");
// Run with: npm run test:desktop
const assert = require("node:assert/strict");
const test = require("node:test");
const fs = require("node:fs");
const os = require("node:os");
const path = require("node:path");

test("streaming replies keep their position through follow-ups and persistence", async () => {
  const { app, BrowserWindow } = require("electron");
  const { buildRenderer } = require("./renderer-build.cjs");
  const out = fs.mkdtempSync(path.join(os.tmpdir(), "yobo-reply-layout-"));
  let win;
  try {
    await buildRenderer({
      entryPoints: [path.resolve(__dirname, "../../src/main.tsx")],
      bundle: true, outfile: path.join(out, "app.js"), jsx: "automatic",
      define: { "process.env.NODE_ENV": '"production"' },
      banner: { js: `
        const now = new Date(new Date().setUTCSeconds(7, 0)).toISOString();
        const run = {id:'run',conversationId:'chat',botId:'bot',requestId:'request',status:'waiting_dependency',phase:'router',goal:'${chinese["Visit a website"]}',input:'',result:'',files:[],nativeIds:[],created:now,updated:now};
        const message = (id,role,text,runId='run') => ({id,role,text,runId,conversationId:'chat',created:now});
        window.snapshot = {sequence:1,runtimes:[],streams:{},state:{routines:[],workItems:[],deliveries:[],environmentHold:"",
          settings:{workdir:'/tmp',theme:'light',language:'zh-CN'},
          bots:[{id:'bot',name:'Test',role:'Helper',instructions:'',engine:'codex',model:'',color:'blue'}],
          conversations:[{id:'chat',botId:'bot',workdir:'/tmp',created:now}],
          messages:[message('question','user','${chinese["Visit a website"]}'),message('ack','assistant','${chinese["Handed off to"]} Worker ${chinese["Test"]}')],
          runs:[run,{...run,id:'child',parentId:'run',status:'running',phase:'worker'}],
          files:[],tools:[],approvals:[]
        }};
        window.EventSource = class {constructor(){window.events=this;}close(){}};
        window.fetch = async url => {
          if (String(url).split("?")[0] === '/v1/state') return Response.json(window.snapshot);
          if (url === '/v1/account') return Response.json({userId:'',email:'',signingIn:false});
          return Response.json(url.endsWith('/models') ? [] : {});
        };
      ` },
    });
    fs.writeFileSync(path.join(out, "index.html"), '<!doctype html><meta charset="utf-8"><link rel="stylesheet" href="app.css"><div id="root"></div><script src="app.js"></script>');
    await app.whenReady();
    win = new BrowserWindow({ width: 1100, height: 800, show: false, webPreferences: { backgroundThrottling: false } });
    await win.loadFile(path.join(out, "index.html"));
    await win.webContents.debugger.attach("1.3");
    await win.webContents.debugger.sendCommand("Emulation.setEmulatedMedia", { features: [{ name: "prefers-reduced-motion", value: "reduce" }] });
    const run = script => win.webContents.executeJavaScript(script).catch(error => {
      throw new Error("Renderer script failed: " + script, { cause: error });
    });
    const waitFor = predicate => run(`new Promise((resolve,reject)=>{
      const start=Date.now();
      const check=()=>{if(${predicate})resolve();else if(Date.now()-start>3000)reject(Error('Timed out: '+${JSON.stringify(predicate)}));else setTimeout(check,20);};check();
    })`);
    const update = async script => {
      await run(`${script};window.snapshot.sequence++;window.events.onmessage()`);
    };
    const messages = () => run("[...document.querySelectorAll('.chat-column .message-content')].map(el=>el.textContent)");
    const replyBounds = () => run(`new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(() => {
      const reply = [...document.querySelectorAll('.chat-column .message.assistant')].at(-1);
      const { top, height } = reply.getBoundingClientRect();
      resolve({ top, height });
    })))`);
    await waitFor("document.querySelector('.reply-feedback') && window.events");
    assert.equal(await run(`document.querySelector('.reply-feedback').textContent.includes('${chinese["Processing work"]}')`), true);
    await update(`window.snapshot.state.runs[0].status='running';window.snapshot.runProgress={run:[
      {id:'note',kind:'note',target:'Checking the source document.',status:'reported'},
      {id:'file',kind:'read',target:'brief.md',status:'running'}],
      child:[{id:'worker-note',kind:'note',target:'Worker progress.',status:'reported'}]}`);
    await waitFor("document.querySelector('.reply-feedback .avatar')?.dataset.activity === 'reading'");
    assert.doesNotMatch(await run("document.querySelector('.reply-feedback').textContent"), /brief\.md|Checking the source/);
    await update("window.snapshot.runProgress.run[1].status='completed'");
    await waitFor("document.querySelector('.reply-step-text')?.textContent === 'Checking the source document.'");
    await update(`window.snapshot.runProgress = { run: [
      { id:'first', kind:'command', target:'cd', status:'completed' },
      { id:'second', kind:'command', target:'git status', status:'running' }
    ] }`);
    await waitFor("document.querySelector('.reply-step-text')?.textContent === '" + chinese["Processing work"] + "'");
    assert.equal(await run("document.querySelector('.execution details, .execution summary')"), null);
    assert.doesNotMatch(await run("document.querySelector('.bot-row.active').textContent"), /git status|\bcd\b/);
    await update(`window.snapshot.runProgress = {};
      window.snapshot.state.runs[0].status='completed';
      window.snapshot.state.runs[0].phase='dispatched';
      window.snapshot.viewingImageRunIds=['child']`);
    await waitFor("document.querySelector('.reply-feedback .avatar')?.dataset.activity === 'working'");
    assert.equal(await run("document.querySelectorAll('.reply-feedback').length"), 1);
    const setMotion = (value) => win.webContents.debugger.sendCommand("Emulation.setEmulatedMedia", {
      features: [{ name: "prefers-reduced-motion", value }],
    });
    await setMotion("no-preference");
    await waitFor("document.querySelector('.bot-row.active .avatar-gaze').getAnimations().length");
    const textMotion = "getComputedStyle(document.querySelector('.reply-step-text')).animationName";
    await waitFor(textMotion + " === 'reply-text-sweep'");
    const feedbackPosition = () => run(`(() => {
      const feedback = document.querySelector('.reply-feedback').getBoundingClientRect();
      const composer = document.querySelector('.composer').getBoundingClientRect();
      const latest = [...document.querySelectorAll('.transcript .message.user')].at(-1).getBoundingClientRect();
      return { gap: Math.round(composer.top - feedback.bottom), afterLatest: feedback.top >= latest.bottom };
    })()`);
    const followUps = ["More detail", "Another follow-up"];
    for (const [index, text] of followUps.entries()) {
      await update(`window.snapshot.state.messages.push(message('follow-up-${index}', 'user', ${JSON.stringify(text)}, ${index ? "'child'" : "'another-run'"}))`);
      await waitFor(`document.querySelector('#chat-message-follow-up-${index}')`);
      const { gap, afterLatest } = await feedbackPosition();
      assert.ok(afterLatest && gap >= 0 && gap <= 24, `running progress stays above the composer after ${text}. Gap ${gap}, below latest message ${afterLatest}`);
    }
    await update(`for (let index = 0; index < 30; index++) window.snapshot.state.messages.push(message('extra-'+index, 'user', 'Older scroll test content '+index, 'another-run'))`);
    await waitFor("document.querySelector('#chat-message-extra-29')");
    const { gap: bottomGap } = await feedbackPosition();
    assert.ok(await run("document.querySelector('.transcript').scrollTop") > 0);
    await run("document.querySelector('.transcript').scrollTop = 0");
    assert.equal(await run("document.querySelector('.transcript').scrollTop"), 0);
    assert.equal((await feedbackPosition()).gap, bottomGap, "scrolling through history keeps running progress above the composer");
    const [sidebar, header, feedback] = await run(`['.bot-row.active', '.chat-pill', '.reply-feedback'].map(selector => {
      const avatar = document.querySelector(selector + ' .avatar');
      return ['.avatar-figure', '.avatar-gaze', '.avatar-eyes'].map(part => {
        const node = avatar.querySelector(part);
        return [getComputedStyle(node).transform, ...node.getAnimations().map(animation => {
          // Chromium can report the same start with different floating-point rounding.
          const start = animation.startTime;
          return [start === null ? null : Math.round(start * 1000) / 1000,
            animation.effect.getTiming().duration, animation.effect.getKeyframes()];
        })];
      });
    })`);
    assert.deepEqual(header, sidebar);
    assert.deepEqual(feedback, sidebar, "chat progress and the sidebar share the same animation");
    await setMotion("reduce");
    await waitFor("!document.querySelector('.reply-feedback .avatar').getAnimations({subtree:true}).length");
    assert.equal(await run(textMotion), "none");
    const progressRows = "[...document.querySelectorAll('.chat-progress-dock .reply-step-text')].map(row => row.textContent)";
    await update(`window.snapshot.state.runs.push({...run,id:'next',status:'running',phase:'router'});
      window.snapshot.state.messages.push(message('next-request','user','Check the deployment as well.','next'));
      window.snapshot.state.messages.push(message('work-answer','user','The source is ready.','child'));
      window.snapshot.viewingImageRunIds=[];
      window.snapshot.runProgress={
        child:[{id:'old-note',kind:'note',target:'Checking the first request.',status:'reported'}],
        next:[{id:'new-note',kind:'note',target:'Checking the deployment.',status:'reported'}]
      }`);
    await waitFor(`${progressRows}.includes('Checking the deployment.')`);
    assert.deepEqual(await run(progressRows), ["Checking the deployment."]);
    await update(`window.snapshot.state.approvals.push({id:'older-approval',runId:'child',status:'pending',tool:'run_command',arguments:{command:'pwd'}})`);
    await waitFor("document.querySelectorAll('.approval-card').length === 1");
    assert.deepEqual(await run(progressRows), ["Checking the deployment."]);
    await update(`window.snapshot.state.runs.at(-1).status='completed';window.snapshot.state.approvals=[]`);
    await waitFor(`${progressRows}.length === 1`);
    assert.match((await run(progressRows))[0], new RegExp(chinese["Processing work"]));
    await update("window.snapshot.state.runs.pop();window.snapshot.runProgress={};window.snapshot.state.messages.splice(2)");
    await update(`window.snapshot.state.approvals.push({id:'child-approval',runId:'child',status:'pending',tool:'run_command',arguments:{command:'pwd'}});
      window.snapshot.viewingImageRunIds=[]`);
    await waitFor("document.querySelector('.reply-feedback .avatar')?.dataset.activity === 'waiting'");
    await setMotion("no-preference");
    assert.equal(await run(textMotion), "none");
    await setMotion("reduce");
    assert.equal(await run("document.querySelectorAll('.approval-card').length"), 1);
    await update(`window.snapshot.state.approvals=[];
      window.snapshot.state.runs[0].status='waiting_dependency';
      window.snapshot.state.runs[0].phase='router'`);

    assert.equal(await run(`document.querySelector('[contenteditable=true]').dataset.placeholder.includes('${chinese["After current work completes"]}')`), false, "Codex sends directly without a queue hint");
    // Adjacent replies share a separator, but each bubble reveals its own time.
    assert.equal(await run("document.querySelectorAll('.chat-column .conversation-date').length"), 1);
    assert.match(await run("document.querySelector('.chat-column .conversation-date').textContent"), / \d{1,2}:\d{2}$/);
    for (const role of ['user', 'assistant']) {
      const row = `document.querySelector('.chat-column .message.${role}')`;
      const actions = `${row}.querySelector('.message-actions')`;
      assert.equal(await run(`getComputedStyle(${actions}).opacity`), '0');
      const point = await run(`(() => {
        const bubble = ${row}.querySelector('.message-body').getBoundingClientRect();
        return { x: bubble.x + bubble.width / 2, y: bubble.y + bubble.height / 2 };
      })()`);
      await win.webContents.debugger.sendCommand('Input.dispatchMouseEvent', { type: 'mouseMoved', ...point });
      await waitFor(`getComputedStyle(${actions}).opacity === '1'`);
      assert.equal(await run(`${actions}.querySelector('time').dateTime`), await run('now'));
      assert.match(await run(`${actions}.querySelector('time').textContent`), /^\d{1,2}:\d{2}:07$/);
      const layout = await run(`(() => {
        const bubble = ${row}.querySelector('.message-body').getBoundingClientRect();
        const actions = ${actions}.getBoundingClientRect();
        return { gap: actions.top - bubble.bottom,
          edge: ${JSON.stringify(role)} === 'user'
            ? actions.left - Math.min(bubble.left, bubble.right - actions.width)
            : actions.right - Math.max(bubble.right, bubble.left + actions.width) };
      })()`);
      assert.ok(Math.abs(layout.gap) < 1, `${role} actions stay below the bubble`);
      assert.ok(Math.abs(layout.edge) < 1, `${role} actions align with the inward bubble edge`);
      assert.equal(await run(`(() => {
        const actions = ${actions};
        const time = actions.querySelector('time').getBoundingClientRect();
        const button = actions.querySelector('button').getBoundingClientRect();
        return ${JSON.stringify(role)} === 'user' ? time.left >= button.right : time.right <= button.left;
      })()`), true, `${role} icons sit closest to the inward bubble edge`);
    }

    await update(`window.snapshot.state.runs[0].status='running';window.snapshot.state.runs[0].phase='summarizing';window.snapshot.streams.run='${chinese["Final reply prefix"]}';window.snapshot.streamPositions={run:{id:'final',created:now}}`);
    await waitFor(`document.querySelector('.message[aria-busy=true]')?.textContent==='${chinese["Final reply prefix"]}'`);
    const streamingAvatar = await run("document.querySelector('.message[aria-busy=true] > .bot-avatar')?.getAttribute('fill')");
    assert.equal(streamingAvatar, await run("document.querySelector('.chat-pill .bot-avatar').getAttribute('fill')"));
    assert.deepEqual(await messages(), [chinese["Visit a website"], `${chinese["Handed off to"]} Worker ${chinese["Test"]}`, chinese["Final reply prefix"]]);
    assert.equal(await run("document.querySelector('.execution .message')"), null);
    await update(`window.snapshot.streams.run='${chinese["Final reply"]}：${chinese["Finished the website test"]}。'`);
    await waitFor(`document.querySelector('.message[aria-busy=true]')?.textContent==='${chinese["Final reply"]}：${chinese["Finished the website test"]}。'`);

    await update(`window.snapshot.state.messages.push(message('final','assistant',window.snapshot.streams.run),message('follow-up','user','${chinese["Test another website"]}'));
      delete window.snapshot.streams.run;delete window.snapshot.streamPositions.run`);
    await waitFor("document.querySelector('#chat-message-follow-up') && !document.querySelector('.message[aria-busy=true]')");
    const beforeContinuation = [chinese["Visit a website"], `${chinese["Handed off to"]} Worker ${chinese["Test"]}`, `${chinese["Final reply"]}：${chinese["Finished the website test"]}。`, chinese["Test another website"]];
    assert.deepEqual(await messages(), beforeContinuation, "a follow-up appears below the already visible reply");
    assert.equal(await run("document.querySelector('#chat-message-final > .bot-avatar')?.getAttribute('fill')"), streamingAvatar);
    await win.webContents.debugger.sendCommand("Emulation.setDeviceMetricsOverride", {
      width: 1100, height: 620, deviceScaleFactor: 1, mobile: false,
    });
    const continuation = "Testing the second site.";
    await update(`window.snapshot.streams.run=${JSON.stringify(continuation)};window.snapshot.streamPositions.run={id:'continuation',created:now}`);
    await waitFor(`document.querySelector('.message[aria-busy=true]')?.textContent === ${JSON.stringify(continuation)}`);
    const expected = [...beforeContinuation, continuation];
    assert.deepEqual(await messages(), expected, "the same run streams in a new bubble after the follow-up");
    const streamingBounds = await replyBounds();

    await update("window.snapshot.state.messages.push(message('continuation','assistant',window.snapshot.streams.run))");
    await waitFor("!document.querySelector('.message[aria-busy=true]')");
    assert.equal(await run("document.querySelector('#chat-message-continuation > .bot-avatar')?.getAttribute('fill')"), streamingAvatar);
    assert.equal(await run("!!document.querySelector('.chat-column .message.user > .bot-avatar')"), false);
    assert.deepEqual(await messages(), expected, "persistence cannot duplicate or reorder the reply");
    assert.deepEqual(await replyBounds(), streamingBounds, "saving the reply must preserve its vertical position and height");
    await update("window.snapshot.state.runs.forEach(run => run.status='completed');delete window.snapshot.streams.run;delete window.snapshot.streamPositions.run");
    await waitFor("document.querySelectorAll('.chat-column .message').length===5 && !document.querySelector('.reply-feedback')");
    assert.deepEqual(await messages(), expected);
    assert.deepEqual(await replyBounds(), streamingBounds);
    await win.webContents.debugger.sendCommand("Emulation.clearDeviceMetricsOverride");

    // Selecting the current Bot is an explicit navigation action too: it clears
    // the composer and exits a peer conversation without remounting reply typing.
    await run(`
      const originalFetch = window.fetch;
      window.fetch = async (url, options) => url === '/v1/conversations/chat/files'
        ? Response.json({id:'attachment',name:'note.txt',size:4,created:now,conversationId:'chat',kind:'attachment'})
        : originalFetch(url, options);
      const transfer = new DataTransfer();
      transfer.items.add(new File(['note'], 'note.txt', {type:'text/plain'}));
      const upload = document.querySelector('input[type=file]');
      upload.files = transfer.files;
      upload.dispatchEvent(new Event('change', {bubbles:true}));
    `);
    await waitFor("document.querySelector('.attachments')?.textContent.includes('note.txt')");
    await run(`
      const editor = document.querySelector('.mention-editor');
      editor.textContent = '${chinese["Unsent draft"]}';
      editor.dispatchEvent(new InputEvent('input', {bubbles:true, inputType:'insertText', data:'${chinese["Unsent draft"]}'}));
    `);
    await waitFor(`!document.querySelector('[aria-label=${chinese["Send message"]}]').disabled`);
    await run("document.querySelector('.bot-row.active').click()");
    await waitFor("!document.querySelector('.attachments') && document.querySelector('.mention-editor').textContent === ''");
    assert.deepEqual(await messages(), expected, "navigation leaves reply history intact");
    await update(`window.snapshot.state.bots.push({...window.snapshot.state.bots[0],id:'peer',name:'Peer'});window.snapshot.state.messages.push({...message('exchange','bot','${chinese["Hello"]}',''),exchangeKind:'request',fromBotId:'bot',toBotId:'peer'},{...message('answer','bot','Hi！👋',''),exchangeKind:'reply',fromBotId:'peer',toBotId:'bot'})`);
    await waitFor("document.querySelector('.exchange-peer')");
    assert.equal((await messages()).filter(text => text === "Hi！👋").length, 1);
    assert.equal(await run("document.querySelector('.exchange-author-name')?.textContent"), "Peer");
    await run("document.querySelector('.exchange-peer').click()");
    await waitFor("document.querySelector('.exchange-transcript')");
    assert.deepEqual(await messages(), [chinese["Hello"], "Hi！👋"]);
    await run("document.querySelector('.bot-row.active').click()");
    await waitFor("!document.querySelector('.exchange-transcript') && document.querySelector('.composer')");

    const enterDraft = text => run(`{
      const editor = document.querySelector('.mention-editor');
      editor.textContent = ${JSON.stringify(text)};
      editor.dispatchEvent(new InputEvent('input', {bubbles:true, inputType:'insertText', data:${JSON.stringify(text)}}));
    }`);
    const selectBot = async name => {
      await run(`document.querySelector('.bot-row[aria-label="${name}"]').click()`);
      await waitFor(`document.querySelector('.chat-pill-name')?.textContent === ${JSON.stringify(name)} && document.querySelector('.mention-editor')?.textContent === ''`);
    };
    const attachFiles = names => run(`{
      const transfer = new DataTransfer();
      for (const name of ${JSON.stringify(names)}) transfer.items.add(new File(['note'], name, {type:'text/plain'}));
      const upload = document.querySelector('input[type=file]');
      upload.files = transfer.files;
      upload.dispatchEvent(new Event('change', {bubbles:true}));
    }`);
    const settleRender = () => run("new Promise(resolve => setTimeout(resolve, 50))");
    await update("window.snapshot.state.conversations.push({id:'peer-chat',botId:'peer',workdir:'/tmp',created:now});window.snapshot.state.runs.forEach(run=>run.status='completed')");
    await run(`
      window.pendingRequests = {};
      window.delayRequests = new Set();
      window.requestKeys = [];
      const previousFetch = window.fetch;
      window.fetch = async (url, options = {}) => {
        let key;
        let result = {};
        if (url.startsWith("/v1/conversations/") && url.endsWith("/files")) {
          const conversation = url.split('/')[3];
          const file = options.body.get('file');
          key = 'upload:' + conversation + ':' + file.name;
          result = {id: key, name: file.name, size: file.size, conversationId: conversation, kind:'attachment', created:now};
        } else if (url.startsWith("/v1/conversations/") && url.endsWith("/messages")) {
          key = 'send:' + url.split('/')[3];
          window.lastSentMessage = JSON.parse(options.body);
        } else if (url.startsWith("/v1/bots/") && url.endsWith("/introduction")) {
          key = 'intro:' + url.split('/')[3];
        } else return previousFetch(url, options);
        window.requestKeys.push(key);
        if (!window.delayRequests.has(key)) return Response.json(result);
        return new Promise((resolve, reject) => {
          window.pendingRequests[key] = {
            finish: () => { delete window.pendingRequests[key]; resolve(Response.json(result)); },
            fail: () => { delete window.pendingRequests[key]; reject(Error('obsolete request failed')); },
          };
        });
      };
      void 0;
    `);

    // The same conversation remains editable during a pending send. Its next
    // draft survives the old response, while the submitted attachments retire.
    await enterDraft('Submitted first draft');
    await attachFiles(['submitted.txt']);
    await waitFor("document.querySelector('.attachments')?.textContent.includes('submitted.txt') && !document.querySelector('.composer-add').disabled");
    await run(`window.delayRequests.add('send:chat');document.querySelector('[aria-label=${chinese["Send message"]}]').click()`);
    await waitFor("window.pendingRequests['send:chat']");
    await enterDraft('New unsent draft');
    await run("window.pendingRequests['send:chat'].finish()");
    await waitFor("!document.querySelector('.composer-add').disabled");
    assert.equal(await run("document.querySelector('.mention-editor').textContent"), 'New unsent draft');
    assert.equal(await run("document.querySelector('.attachments')"), null);
    assert.equal(await run("window.lastSentMessage.text"), 'Submitted first draft');

    // A quick answer is a separate submission even if its text happens to equal
    // the existing draft. It must not claim or erase that unsubmitted draft.
    await update("window.snapshot.state.messages.push({...message('question-choice','assistant','',''),question:{presentedAt:now,text:'Choose an option',options:['Answer A','Answer B'],multiSelect:false}})");
    await waitFor("document.querySelector('.question-card button')");
    await enterDraft('Answer A');
    await attachFiles(['direct-draft.txt']);
    await waitFor("document.querySelector('.attachments')?.textContent.includes('direct-draft.txt') && !document.querySelector('.composer-add').disabled");
    await run("document.querySelector('.question-card button').click()");
    await waitFor("window.pendingRequests['send:chat']");
    assert.deepEqual(await run("window.lastSentMessage.files"), [], "quick answer must not send the draft attachment");
    await run("window.pendingRequests['send:chat'].finish()");
    await waitFor("!document.querySelector('.composer-add').disabled");
    assert.equal(await run("document.querySelector('.mention-editor').textContent"), 'Answer A');
    assert.equal(await run("document.querySelector('.attachments')?.textContent"), 'direct-draft.txt');
    assert.equal(await run("window.lastSentMessage.questionId"), 'question-choice');
    await update("window.snapshot.state.messages = window.snapshot.state.messages.filter(message => message.id !== 'question-choice')");

    // A background question carries its exact work identity; unrelated typing
    // remains a new chat until the user selects an answer context.
    await update("window.snapshot.state.messages.push({...message('work-question','assistant','',''),question:{workItemId:'work-one',presentedAt:now,text:'Choose a branch',options:['main','dev'],multiSelect:false}})");
    await run(`const beforeWorkFetch=window.fetch;window.fetch=async(url,options)=>{if(url==='/v1/work-items/work-one/inputs'){window.workAnswer=JSON.parse(options.body);return Response.json({})}return beforeWorkFetch(url,options)};void 0;`);
    await waitFor("document.querySelector('.question-card button')?.textContent.includes('main')");
    await run(`document.querySelector('[aria-label=${chinese["Send message"]}]').click()`);
    await waitFor("window.pendingRequests['send:chat']");
    assert.equal(await run("window.lastSentMessage.questionId"), '', 'free chat never answers background work');
    assert.deepEqual(await run("window.lastSentMessage.files"), ['upload:chat:direct-draft.txt']);
    // The owner's commit can outlive a lost response. A quick answer is a
    // separate submission and must not retire the ordinary draft's request ID.
    const unconfirmed = await run("window.lastSentMessage");
    await run("window.pendingRequests['send:chat'].fail()");
    await waitFor("document.querySelector('.error-toast button') && !document.querySelector('.composer-add').disabled");
    await run("document.querySelector('.error-toast button').click(); document.querySelector('.question-card button').click()");
    await waitFor("window.workAnswer && !document.querySelector('.composer-add').disabled");
    assert.notEqual(await run("window.workAnswer.requestId"), unconfirmed.requestId);
    await run("window.workAnswer = undefined; document.querySelector('.send-button').click()");
    await waitFor("window.pendingRequests['send:chat']");
    assert.deepEqual(await run("window.lastSentMessage"), unconfirmed);
    await run("window.pendingRequests['send:chat'].finish()");
    await waitFor("!document.querySelector('.composer-add').disabled");
    assert.equal(await run("document.querySelector('.attachments')"), null, "normal send clears the submitted attachment");
    await enterDraft(unconfirmed.text);
    await attachFiles(['direct-draft.txt']);
    await waitFor("document.querySelector('.attachments') && !document.querySelector('.composer-add').disabled");
    await run("document.querySelector('.send-button').click()");
    await waitFor("window.pendingRequests['send:chat']");
    const repeated = await run("window.lastSentMessage");
    assert.notEqual(repeated.requestId, unconfirmed.requestId, "a new send after confirmation gets a fresh ID");
    assert.deepEqual({ ...repeated, requestId: unconfirmed.requestId }, unconfirmed);
    await run("window.pendingRequests['send:chat'].finish()");
    await waitFor("!document.querySelector('.composer-add').disabled");
    await enterDraft('Unrelated draft for the Bot');
    await attachFiles(['work-draft.txt']);
    await waitFor("document.querySelector('.attachments')?.textContent.includes('work-draft.txt') && !document.querySelector('.composer-add').disabled");
    await run("document.querySelector('.question-card button').click()");
    await waitFor("window.workAnswer");
    assert.equal(await run("window.workAnswer.questionId"), 'work-question');
    assert.equal(await run("window.workAnswer.text"), 'main');
    assert.equal(await run("window.workAnswer.files"), undefined, "work answer has no files field");
    await waitFor("!document.querySelector('.composer-add').disabled");
    assert.equal(await run("document.querySelector('.mention-editor').textContent"), 'Unrelated draft for the Bot');
    assert.equal(await run("document.querySelector('.attachments')?.textContent"), 'work-draft.txt');

    await run("document.querySelector('#chat-message-ack .reply-buttons button').click()");
    await waitFor("document.querySelector('.composer .message-quote')");
    await run("document.querySelector('.question-card button.text-button').click()");
    await waitFor("document.querySelector('.answer-target')");
    assert.equal(await run("document.querySelector('.composer-add, .attachments')"), null, "work reply does not show the ordinary draft attachments");
    await enterDraft('');
    assert.equal(await run(`document.querySelector('[aria-label=${chinese["Send message"]}]').disabled`), true, "attachments alone cannot answer work");
    assert.equal(await run("document.querySelector('.composer .message-quote')"), null, "an unrelated quote stays with the chat draft");
    await enterDraft('Try another branch');
    // Simulate a moving workspace window while the reply is being composed.
    await update(`window.snapshot.state.messages=window.snapshot.state.messages.filter(m=>m.id!=='work-question');
      window.snapshot.state.messages.push({...message('cross-page-quote','assistant','Quoted'),quote:{messageId:'older',text:'Earlier text'},quoteSourceRole:'user'})`);
    await waitFor("document.querySelector('#chat-message-cross-page-quote .message-quote strong') && !document.querySelector('#chat-message-work-question')");
    assert.equal(await run("document.querySelector('#chat-message-cross-page-quote .message-quote strong').textContent"), require("../../../shared/locales/zh-CN.json").Me);
    assert.ok(await run("document.querySelector('.answer-target')?.textContent.includes('Choose a branch')"));
    await run(`document.querySelector('[aria-label=${chinese["Send message"]}]').click()`);
    await waitFor("window.workAnswer.text === 'Try another branch' && !document.querySelector('.answer-target') && !document.querySelector('.composer-add').disabled");
    assert.equal(await run("window.workAnswer.quote"), undefined);
    assert.equal(await run("window.workAnswer.files"), undefined);
    assert.equal(await run("document.querySelector('.attachments')?.textContent"), 'work-draft.txt');
    assert.ok(await run("document.querySelector('.composer .message-quote')?.textContent.includes('Worker')"), "ordinary draft quote is restored");
    await update(`window.snapshot.state.messages.push({...message('race-question','assistant','',''),question:{workItemId:'work-one',presentedAt:now,text:'Respond here',options:[],multiSelect:false}})`);
    await waitFor("document.querySelector('#chat-message-race-question button.text-button')");
    await run("document.querySelector('#chat-message-race-question button.text-button').click()");
    await waitFor("document.querySelector('.answer-target')");
    await enterDraft('Keep this answer');
    await update("window.snapshot.state.messages.at(-1).question.answer='Answered elsewhere'");
    await waitFor("document.querySelector('#chat-message-race-question')?.textContent.includes('Answered elsewhere')");
    await run(`document.querySelector('[aria-label=${chinese["Send message"]}]').click()`);
    await waitFor("document.querySelector('.answer-target') && document.querySelector('.error-toast button')");
    await run("document.querySelector('.error-toast button').click()");
    assert.equal(await run("window.workAnswer.text"), 'Try another branch');
    assert.equal(await run("!!window.pendingRequests['send:chat']"), false);
    assert.equal(await run("document.querySelector('.mention-editor').textContent"), 'Keep this answer');
    await run("document.querySelector('.answer-target button').click()");
    await waitFor("!document.querySelector('.answer-target')");
    await update("window.snapshot.state.messages=window.snapshot.state.messages.filter(m=>!['race-question','cross-page-quote'].includes(m.id))");
    await enterDraft('Another ordinary draft');

    // A successful ordinary send still clears a draft that was not edited.
    await run(`document.querySelector('[aria-label=${chinese["Send message"]}]').click()`);
    await waitFor("window.pendingRequests['send:chat']");
    assert.deepEqual(await run("window.lastSentMessage.files"), ['upload:chat:work-draft.txt']);
    assert.equal(await run("window.lastSentMessage.quote.messageId"), 'ack');
    await run("window.pendingRequests['send:chat'].finish()");
    await waitFor("document.querySelector('.mention-editor').textContent === '' && !document.querySelector('.composer-add').disabled");

    // An ordinary question still carries its ID after eviction. Navigating
    // away and back must not rebind a late receipt to the new composer.
    await update(`window.snapshot.state.messages.push({...message('standalone','assistant','',''),question:{presentedAt:now,text:'Choose',options:[],multiSelect:false}})`);
    await waitFor("document.querySelector('#chat-message-standalone button.text-button')");
    await run("document.querySelector('#chat-message-standalone button.text-button').click()");
    await waitFor("document.querySelector('.answer-target')");
    await enterDraft('A written answer');
    await update("window.snapshot.state.messages.pop()");
    await waitFor("!document.querySelector('#chat-message-standalone')");
    await run(`document.querySelector('[aria-label=${chinese["Send message"]}]').click()`);
    await waitFor("window.pendingRequests['send:chat']");
    assert.equal(await run("window.lastSentMessage.questionId"), "standalone");
    await selectBot('Peer');
    assert.equal(await run("!!document.querySelector('.answer-target')"), false);
    await selectBot('Test');
    await run("window.pendingRequests['send:chat'].finish()");
    await settleRender();
    assert.equal(await run("!!document.querySelector('.answer-target')"), false);

    // A partially completed multi-file selection belongs only to its original
    // conversation; leaving it also stops sending the remaining files.
    await run("window.delayRequests.add('upload:chat:second.txt')");
    await attachFiles(['first.txt', 'second.txt', 'third.txt']);
    await waitFor("window.pendingRequests['upload:chat:second.txt']");
    await selectBot('Peer');
    await enterDraft('Peer upload draft');
    await attachFiles(['own.txt']);
    await waitFor("document.querySelector('.attachments')?.textContent.includes('own.txt') && !document.querySelector('.composer-add').disabled");
    await run("window.pendingRequests['upload:chat:second.txt'].finish()");
    await settleRender();
    assert.equal(await run("document.querySelector('.mention-editor').textContent"), 'Peer upload draft');
    assert.equal(await run("document.querySelector('.attachments').textContent"), 'own.txt');
    assert.equal(await run("window.requestKeys.includes('upload:chat:third.txt')"), false);

    // An older send cannot erase the new conversation's draft/files, release its
    // own pending upload, or steal focus after its awaited refresh completes.
    await selectBot('Test');
    await enterDraft('A send is pending');
    await run(`window.delayRequests.add('send:chat');document.querySelector('[aria-label=${chinese["Send message"]}]').click()`);
    await waitFor("window.pendingRequests['send:chat']");
    await selectBot('Peer');
    await enterDraft('Peer remains');
    await attachFiles(['kept.txt']);
    await waitFor("document.querySelector('.attachments')?.textContent.includes('kept.txt') && !document.querySelector('.composer-add').disabled");
    await run("window.delayRequests.add('upload:peer-chat:busy.txt')");
    await attachFiles(['busy.txt']);
    await waitFor("window.pendingRequests['upload:peer-chat:busy.txt']");
    await run("document.querySelector('.profile-button').focus();window.pendingRequests['send:chat'].finish()");
    await settleRender();
    assert.equal(await run("document.querySelector('.mention-editor').textContent"), 'Peer remains');
    assert.equal(await run("document.querySelector('.attachments').textContent"), 'kept.txt');
    assert.equal(await run("document.querySelector('.composer-add').disabled"), true);
    assert.equal(await run("document.activeElement === document.querySelector('.profile-button')"), true);
    await run("window.pendingRequests['upload:peer-chat:busy.txt'].finish()");
    await waitFor("document.querySelector('.attachments')?.textContent.includes('busy.txt') && !document.querySelector('.composer-add').disabled");

    // The same Bot can be selected again while a send is pending. That explicit
    // navigation creates a fresh composer without remounting the chat module.
    await enterDraft('Old same-Bot draft');
    await run(`window.delayRequests.add('send:peer-chat');document.querySelector('[aria-label=${chinese["Send message"]}]').click()`);
    await waitFor("window.pendingRequests['send:peer-chat']");
    await selectBot('Peer');
    await enterDraft('New same-Bot draft');
    await run("window.pendingRequests['send:peer-chat'].finish()");
    await settleRender();
    assert.equal(await run("document.querySelector('.mention-editor').textContent"), 'New same-Bot draft');
    assert.equal(await run("document.querySelector('.composer-add').disabled"), false);

    // Introduction errors from an abandoned conversation are equally stale.
    await run("window.delayRequests.add('intro:peer');document.querySelector('.intro-state .secondary').click()");
    await waitFor("window.pendingRequests['intro:peer']");
    await selectBot('Test');
    await enterDraft('Test unaffected');
    await run("window.pendingRequests['intro:peer'].fail()");
    await settleRender();
    assert.equal(await run("document.querySelector('.mention-editor').textContent"), 'Test unaffected');
    assert.equal(await run("document.querySelector('.error-toast')"), null);
    assert.equal(await run("document.querySelector('.composer-add').disabled"), false);
    // A scheduled run has no user message. Its approval must still be actionable
    // after removing the routine manager, without disturbing the chat draft.
    await update(`window.snapshot.state.runs.push({...window.snapshot.state.runs[0],id:'scheduled',source:'routine',workItemId:'scheduled-work',status:'waiting_approval',phase:'worker'});
      window.snapshot.state.approvals.push({id:'allow',runId:'scheduled',status:'pending',tool:'run_command',arguments:{command:'ls'},digest:'command-digest'});
      const approvalFetch=window.fetch;
      window.fetch=async(url,options)=>{
        if(url==='/v1/approvals/allow/resolve'){
          window.resolution=JSON.parse(options.body);
          window.snapshot.state.approvals.at(-1).status=window.resolution.decision;
          window.snapshot.sequence++;
          return Response.json({});
        }
        return approvalFetch(url,options);
      }`);
    await waitFor("document.querySelector('.approval-card code')?.textContent==='ls'");
    await run("document.querySelector('.approval-card .primary').click()");
    await waitFor("!document.querySelector('.approval-card')");
    assert.deepEqual(await run("window.resolution"), {digest:'command-digest', decision:'approved'});
    assert.equal(await run("document.querySelector('.mention-editor').textContent"), 'Test unaffected');

    // Qoder may request permission for ask_user before its first greeting.
    // There is no user message to host the approval, even after a reply arrives.
    await update(`window.snapshot.state.runs.forEach(r=>r.status='completed');
      window.snapshot.state.messages=[];
      window.snapshot.state.runs.push({...window.snapshot.state.runs[0],id:'intro',requestId:'introduction:bot',source:'introduction',status:'waiting_approval',phase:'router'});
      window.snapshot.state.approvals.push({id:'allow',runId:'intro',status:'pending',tool:'session/request_permission',arguments:{toolCall:{title:'ask_user (yobo)'}},digest:'intro-digest'});`);
    await waitFor("document.querySelector('.approval-card')");
    assert.equal(await run("document.querySelectorAll('.reply-feedback').length"), 1);
    assert.equal(await run(`document.querySelector('.reply-feedback').textContent.includes('${chinese["Waiting for your confirmation"]}')`), true);
    await update(`window.snapshot.state.messages.push(message('greeting','assistant','${chinese["Hello"]}','intro'));window.snapshot.state.approvals.at(-1).status='deferred'`);
    await waitFor("document.querySelector('.approval-card .text-button')?.disabled");
    assert.equal(await run("document.querySelectorAll('.approval-card').length"), 1);
    await run("document.querySelector('.approval-card .primary').click()");
    await waitFor("!document.querySelector('.approval-card')");
    assert.deepEqual(await run("window.resolution"), {digest:'intro-digest', decision:'approved'});

    // Clipboard images use the ordinary authenticated upload/download flow.
    await update("window.snapshot.state.runs.forEach(r=>r.status='completed')");
    await enterDraft('');
    await run(`
      window.imageUploads = [];
      window.imageSends = [];
      window.imageDownloads = [];
      const imageCanvas = document.createElement('canvas');
      imageCanvas.width = 320;
      imageCanvas.height = 200;
      const imageContext = imageCanvas.getContext('2d');
      imageContext.fillStyle = '#f2f5f9';
      imageContext.fillRect(0, 0, 320, 200);
      imageContext.fillStyle = '#23344b';
      imageContext.fillRect(0, 0, 320, 36);
      imageContext.fillStyle = '#fff';
      imageContext.font = '16px sans-serif';
      imageContext.fillText('Screenshot', 14, 24);
      imageContext.fillStyle = '#c9dfef';
      imageContext.fillRect(14, 54, 210, 48);
      imageContext.fillStyle = '#acd9cc';
      imageContext.fillRect(80, 124, 220, 48);
      window.pngData = Uint8Array.from(atob(imageCanvas.toDataURL('image/png').split(',')[1]), c=>c.charCodeAt(0));
      sessionStorage.setItem('yobo-token', 'image-test-token');
      const beforeImageFetch = window.fetch;
      window.fetch = async (url, options = {}) => {
        if (url === '/v1/conversations/chat/files') {
          const file = options.body.get('file');
          window.imageUploads.push({name:file.name, type:file.type, size:file.size});
          if (file.name === 'failed.png') throw Error('upload failed');
          if (file.name === 'held.png') await new Promise(resolve=>{window.finishImageUpload=resolve});
          return Response.json({id:'image-'+window.imageUploads.length, name:file.name, size:file.size, kind:'attachment', conversationId:'chat', created:now});
        }
        if (url.startsWith('/v1/files/image-')) {
          window.imageDownloads.push(options.headers.Authorization);
          const dimensions = {'/v1/files/image-2':[2000,200], '/v1/files/image-3':[200,1600]}[url];
          if (dimensions) {
            const previewCanvas = document.createElement('canvas');
            [previewCanvas.width, previewCanvas.height] = dimensions;
            previewCanvas.getContext('2d').drawImage(imageCanvas, 0, 0, ...dimensions);
            return new Response(Uint8Array.from(atob(previewCanvas.toDataURL('image/png').split(',')[1]), c=>c.charCodeAt(0)), {headers:{'Content-Type':'application/octet-stream'}});
          }
          return new Response(window.pngData, {headers:{'Content-Type':'application/octet-stream'}});
        }
        if (url === '/v1/conversations/chat/messages') {
          window.imageSends.push(JSON.parse(options.body));
          return Response.json({});
        }
        return beforeImageFetch(url, options);
      };
      window.pasteImages = (names, text = '') => {
        const transfer = new DataTransfer();
        for (const name of names) transfer.items.add(new File([window.pngData], name, {type:'image/png'}));
        if (text) transfer.setData('text/plain', text);
        transfer.setData('text/html', '<img src="https://example.invalid/tracker.png">');
        const editor = document.querySelector('.mention-editor');
        editor.focus();
        const selection = window.getSelection();
        selection.selectAllChildren(editor);
        selection.collapseToEnd();
        editor.dispatchEvent(new ClipboardEvent('paste', {bubbles:true, cancelable:true, clipboardData:transfer}));
      };
      window.pasteImages(['clipboard.png']);
    `);
    await waitFor("document.querySelector('.attachments img')?.naturalWidth > 0 && !document.querySelector('.composer-add').disabled");
    assert.equal(await run("document.querySelector('.composer > .composer-context > .attachments') !== null"), true);
    assert.equal(await run("document.querySelector('.mention-editor').textContent"), '');
    assert.equal(await run("document.querySelector('.mention-editor img')"), null, 'HTML clipboard content is never inserted');
    assert.equal(await run(`document.querySelector('[aria-label=${chinese["Send message"]}]').disabled`), false, 'an image can be sent without text');
    assert.deepEqual(await run("window.imageDownloads"), ['Bearer image-test-token']);
    assert.equal(await run("getComputedStyle(document.querySelector('.image-attachment-remove')).opacity"), '0');
    const imagePoint = await run(`(() => { const r = document.querySelector('.image-attachment').getBoundingClientRect(); return {x:r.x+r.width/2,y:r.y+r.height/2}; })()`);
    await win.webContents.debugger.sendCommand('Input.dispatchMouseEvent', {type:'mouseMoved', ...imagePoint});
    await waitFor("getComputedStyle(document.querySelector('.image-attachment-remove')).opacity === '1'");
    if (process.env.YOBO_UI_SCREENSHOTS) {
      fs.mkdirSync(process.env.YOBO_UI_SCREENSHOTS, {recursive:true});
      await run("new Promise(resolve=>requestAnimationFrame(()=>requestAnimationFrame(resolve)))");
      fs.writeFileSync(path.join(process.env.YOBO_UI_SCREENSHOTS, 'image-composer-hover.png'), (await win.webContents.capturePage()).toPNG());
    }
    await run("document.querySelector('.image-attachment-preview').click()");
    await waitFor("document.querySelector('dialog[open] .image-attachment-viewer img')?.naturalWidth > 0");
    assert.deepEqual(await run(`(() => {
      const dialog = document.querySelector('dialog[open]');
      const style = getComputedStyle(dialog);
      return {background:style.backgroundColor, border:style.borderWidth, shadow:style.boxShadow, header:!!dialog.querySelector('header')};
    })()`), {background:'rgba(0, 0, 0, 0)', border:'0px', shadow:'none', header:false}, 'image previews have no outer panel or title bar');
    assert.equal(await run("document.querySelector('.image-gallery-nav')"), null, 'single images do not show navigation');
    if (process.env.YOBO_UI_SCREENSHOTS) {
      await run("new Promise(resolve=>requestAnimationFrame(()=>requestAnimationFrame(resolve)))");
      fs.writeFileSync(path.join(process.env.YOBO_UI_SCREENSHOTS, 'image-preview.png'), (await win.webContents.capturePage()).toPNG());
    }
    win.webContents.sendInputEvent({type:'keyDown', keyCode:'Escape'});
    win.webContents.sendInputEvent({type:'keyUp', keyCode:'Escape'});
    await waitFor("!document.querySelector('dialog[open]')");
    await run("document.querySelector('.image-attachment-preview').click()");
    await waitFor("document.querySelector('dialog[open] .image-attachment-viewer img')?.naturalWidth > 0");
    await run("document.querySelector('.image-attachment-viewer').click()");
    await waitFor("!document.querySelector('dialog[open]')");
    await run("document.querySelector('.image-attachment-remove').focus()");
    assert.equal(await run("getComputedStyle(document.querySelector('.image-attachment-remove')).opacity"), '1', 'keyboard focus also exposes removal');
    await run("document.querySelector('.image-attachment-remove').click()");
    await waitFor("!document.querySelector('.attachments')");
    assert.equal(await run(`document.querySelector('[aria-label=${chinese["Send message"]}]').disabled`), true);

    await run(`window.pasteImages(['one.png', 'two.png'], '${chinese["See the images"]}')`);
    await waitFor("document.querySelectorAll('.attachments img').length === 2 && !document.querySelector('.composer-add').disabled");
    assert.equal(await run("document.querySelector('.mention-editor').textContent"), chinese["See the images"]);
    await run("document.querySelectorAll('.attachments .image-attachment-preview')[1].click()");
    await waitFor("document.querySelector('dialog[open] .image-attachment-viewer img')?.alt === 'two.png' && document.querySelector('dialog[open] .image-attachment-viewer img')?.naturalWidth > 0");
    assert.equal(await run("document.querySelector('.image-gallery-count').textContent"), '2 / 2');
    assert.equal(await run(`document.querySelector('[aria-label=${chinese["Next image"]}]')`), null, 'the last image has no next button');
    const galleryButtonsBesideImage = () => run(`(() => {
      const image = document.querySelector('.image-attachment-viewer img').getBoundingClientRect();
      return [...document.querySelectorAll('.image-gallery-nav')].every(button => {
        const rect = button.getBoundingClientRect();
        const gap = button.classList.contains('image-gallery-previous') ? image.left - rect.right : rect.left - image.right;
        return Math.abs(gap - 8) < 1 && Math.abs(rect.top + rect.height / 2 - image.top - image.height / 2) < 1;
      });
    })()`);
    assert.equal(await galleryButtonsBesideImage(), true, 'navigation sits beside the image rather than at the dialog edges');
    await run(`document.querySelector('[aria-label=${chinese["Previous image"]}]').click()`);
    await waitFor("document.querySelector('.image-attachment-viewer img')?.alt === 'one.png' && document.querySelector('.image-attachment-viewer img')?.naturalWidth > 0");
    assert.equal(await run(`document.querySelector('[aria-label=${chinese["Previous image"]}]')`), null, 'the first image has no previous button');
    assert.equal(await galleryButtonsBesideImage(), true);
    win.webContents.sendInputEvent({type:'keyDown', keyCode:'Right'});
    win.webContents.sendInputEvent({type:'keyUp', keyCode:'Right'});
    await waitFor("document.querySelector('.image-attachment-viewer img')?.alt === 'two.png' && document.querySelector('.image-attachment-viewer img')?.naturalWidth > 0");
    if (process.env.YOBO_UI_SCREENSHOTS) {
      await run("new Promise(resolve=>requestAnimationFrame(()=>requestAnimationFrame(resolve)))");
      fs.writeFileSync(path.join(process.env.YOBO_UI_SCREENSHOTS, 'image-gallery.png'), (await win.webContents.capturePage()).toPNG());
    }
    win.webContents.sendInputEvent({type:'keyDown', keyCode:'Left'});
    win.webContents.sendInputEvent({type:'keyUp', keyCode:'Left'});
    await waitFor("document.querySelector('.image-attachment-viewer img')?.alt === 'one.png'");
    await run("document.querySelector('dialog[open] .image-gallery-close').click()");
    await run(`document.querySelector('[aria-label=${chinese["Send message"]}]').click()`);
    await waitFor("!document.querySelector('.attachments') && document.querySelector('.mention-editor').textContent === ''");
    assert.deepEqual(await run("window.imageSends[0].files"), ['image-2', 'image-3']);
    assert.equal(await run("window.imageSends[0].text"), chinese["See the images"]);

    await run("window.pasteImages(['only.png'])");
    await waitFor("document.querySelector('.attachments img')?.naturalWidth > 0 && !document.querySelector('.composer-add').disabled");
    await run(`document.querySelector('[aria-label=${chinese["Send message"]}]').click()`);
    await waitFor("window.imageSends.length === 2 && !document.querySelector('.attachments')");
    assert.equal(await run("window.imageSends[1].text"), '');
    assert.deepEqual(await run("window.imageSends[1].files"), ['image-4']);

    // Sent images remain clickable, and failed uploads preserve the text draft.
    await update(`window.snapshot.state.files.push(
        {id:'image-4',name:'only.png',conversationId:'chat',kind:'attachment',size:68,created:now},
        {id:'image-3',name:'two.png',conversationId:'chat',kind:'attachment',size:68,created:now},
        {id:'gallery-note',name:'readme.txt',conversationId:'chat',kind:'attachment',size:4,created:now});
      window.snapshot.state.messages.push({...message('image-message','user',''),files:['image-4','gallery-note','image-3']});`);
    await waitFor("document.querySelector('.message-files img')?.naturalWidth > 0");
    await run("document.querySelector('.message-files .image-attachment-preview').click()");
    await waitFor("document.querySelector('dialog[open] .image-attachment-viewer img')");
    assert.equal(await run("document.querySelector('.image-gallery-count').textContent"), '1 / 2', 'message galleries skip ordinary file attachments');
    await run(`document.querySelector('[aria-label=${chinese["Next image"]}]').click()`);
    await waitFor("document.querySelector('.image-attachment-viewer img')?.alt === 'two.png'");
    await run(`document.querySelector('dialog[open] .image-gallery-close').click();window.pasteImages(['failed.png'], '${chinese["Keep this draft"]}')`);
    await waitFor("document.querySelector('.error-toast') && !document.querySelector('.composer-add').disabled");
    assert.equal(await run("document.querySelector('.mention-editor').textContent"), chinese["Keep this draft"]);
    assert.equal(await run("document.querySelector('.attachments')"), null);

    await run("window.pasteImages(['held.png']);window.pasteImages(['queued.png'])");
    await waitFor("window.finishImageUpload");
    assert.equal(await run("window.imageUploads.some(f=>f.name==='queued.png')"), false);
    await run("window.finishImageUpload()");
    await waitFor("document.querySelectorAll('.attachments img').length === 2 && !document.querySelector('.composer-add').disabled");
    assert.deepEqual(await run("window.imageUploads.slice(-2).map(f=>f.name)"), ['held.png', 'queued.png'], 'consecutive image pastes are serialized');
    await run("document.querySelectorAll('.attachments .image-attachment-remove').forEach(b=>b.click())");
    await waitFor("!document.querySelector('.attachments')");
    await run("window.pasteImages(['kept.png', 'failed.png'])");
    await waitFor("document.querySelector('.attachments img')?.naturalWidth > 0 && !document.querySelector('.composer-add').disabled");
    assert.equal(await run("document.querySelector('.attachments img').alt"), 'kept.png', 'a later failed upload cannot discard an earlier successful one');
    await run("document.querySelector('.image-attachment-remove').click()");
    await waitFor("!document.querySelector('.attachments')");

    await update(`window.snapshot.state.runs.forEach(r=>r.status='completed');
      window.snapshot.state.bots[0].engine='qoder';
      window.snapshot.runtimes=[{engine:'qoder',status:'ready',supportsApprovalModes:true},{engine:'deepseek',status:'ready'}];
      const modeFetch=window.fetch;
      window.fetch=async(url,options)=>{
        if(url==='/v1/bots/bot/approval-mode'){
          window.savedMode=JSON.parse(options.body).approvalMode;
          window.snapshot.state.bots[0].approvalMode=window.savedMode;
          window.snapshot.sequence++;
          return Response.json(window.snapshot.state.bots[0]);
        }
        return modeFetch(url,options);
      };`);
    await enterDraft('');
    await waitFor("document.querySelector('.approval-pill') && document.querySelector('.composer').dataset.expanded==='false'");
    assert.equal(await run("document.querySelector('.approval-pill').textContent"), '', 'empty composer uses a compact permission icon');
    assert.equal(await run("document.querySelector('.composer').getBoundingClientRect().height < 60"), true, 'default composer stays one row');
    await run("window.pasteImages(['compact.png'])");
    await waitFor("document.querySelector('.attachments img')?.naturalWidth > 0 && !document.querySelector('.composer-add').disabled");
    assert.equal(await run("document.querySelector('.composer').dataset.expanded"), 'true', 'images keep their own composer row');
    assert.equal(await run("document.querySelector('.approval-pill').dataset.compact"), 'true', 'images alone do not expand the permission button');
    assert.equal(await run("document.querySelector('.approval-pill').textContent"), '');
    assert.equal(await run("document.querySelector('.approval-pill').getBoundingClientRect().width"), 28);
    const permissionPoint = await run("(() => {const r=document.querySelector('.approval-pill').getBoundingClientRect();return {x:r.x+r.width/2,y:r.y+r.height/2};})()");
    await win.webContents.debugger.sendCommand('Input.dispatchMouseEvent', {type:'mouseMoved', ...permissionPoint});
    assert.notEqual(await run("getComputedStyle(document.querySelector('.approval-pill')).backgroundColor"), 'rgba(0, 0, 0, 0)');
    await win.webContents.debugger.sendCommand('Input.dispatchMouseEvent', {type:'mouseMoved', x:500, y:30});
    await run("document.querySelector('.approval-pill').focus();document.querySelector('.profile-button').focus()");
    assert.equal(await run("getComputedStyle(document.querySelector('.approval-pill')).backgroundColor"), 'rgba(0, 0, 0, 0)', 'blurred permission buttons have no selected background');
    if (process.env.YOBO_UI_SCREENSHOTS) {
      await run("new Promise(resolve=>requestAnimationFrame(()=>requestAnimationFrame(resolve)))");
      fs.writeFileSync(path.join(process.env.YOBO_UI_SCREENSHOTS, 'image-compact-permission.png'), (await win.webContents.capturePage()).toPNG());
    }
    await run("document.querySelector('.attachments .image-attachment-remove').click()");
    await waitFor("!document.querySelector('.attachments')");
    await run("document.querySelector('.approval-pill').click()");
    await waitFor("document.querySelector('.approval-menu:popover-open')");
    assert.equal(await run("document.querySelectorAll('.approval-menu [role=menuitemradio]').length"), 3);
    assert.equal(await run("document.activeElement.dataset.mode"), 'ask');
    if (process.env.YOBO_UI_SCREENSHOTS) {
      fs.mkdirSync(process.env.YOBO_UI_SCREENSHOTS, {recursive:true});
      await settleRender();
      const crop = await run("(() => { const r=document.querySelector('.approval-menu').getBoundingClientRect();return {x:Math.floor(r.left-10),y:Math.floor(r.top-10),width:Math.ceil(r.width+20),height:Math.ceil(innerHeight-r.top+10)};})()");
      fs.writeFileSync(path.join(process.env.YOBO_UI_SCREENSHOTS, 'approval-menu.png'), (await win.webContents.capturePage(crop)).toPNG());
    }
    await run("document.querySelector('.approval-option[data-mode=full]').click()");
    await waitFor("document.querySelector('dialog[open] footer .secondary')");
    await run("document.querySelector('dialog[open] footer .secondary').click()");
    await waitFor("!document.querySelector('dialog[open]')");
    assert.equal(await run("window.savedMode"), undefined);
    await run("document.querySelector('.approval-pill').click()");
    await waitFor("document.activeElement.dataset.mode==='ask'");
    await run("document.querySelector('.approval-option[data-mode=full]').click()");
    await waitFor("document.querySelector('dialog[open] footer .primary')");
    await run("document.querySelector('dialog[open] footer .primary').click()");
    await waitFor("window.savedMode==='full' && !document.querySelector('dialog[open]')");
    await run("document.querySelector('.approval-pill').click()");
    await waitFor("document.activeElement.dataset.mode==='full'");
    await run("document.querySelector('.approval-option[data-mode=ask]').click()");
    await waitFor("window.savedMode==='ask' && !document.querySelector('.approval-menu:popover-open')");
    await run("document.querySelector('.approval-pill').click()");
    await waitFor("document.activeElement.dataset.mode==='ask'");
    await run("document.activeElement.dispatchEvent(new KeyboardEvent('keydown',{key:'ArrowDown',bubbles:true}))");
    assert.equal(await run("document.activeElement.dataset.mode"), 'auto');
    await run("document.activeElement.click()");
    await waitFor("window.savedMode==='auto'");
    await enterDraft(chinese["Stephen input"]);
    await waitFor("document.querySelector('.composer').dataset.expanded==='false'");
    assert.equal(await run("document.querySelector('.composer').getBoundingClientRect().height < 60"), true, 'short text stays in a single row');
    assert.equal(await run("document.querySelector('.approval-pill').textContent"), '', 'typing on one line must not expand the permission icon');
    await enterDraft(`${chinese["Stephen input"]}\n${chinese["Second line"]}`);
    await waitFor("document.querySelector('.composer').dataset.expanded==='true'");
    const expandedHeight = await run("document.querySelector('.composer').getBoundingClientRect().height");
    assert.equal(expandedHeight > 65, true, 'a newline opens the text area above the toolbar');
    assert.equal(await run("document.querySelector('.approval-pill').textContent"), chinese["Please approve"]);
    await run("document.querySelector('.profile-button').focus()");
    assert.equal(await run("getComputedStyle(document.querySelector('.approval-pill')).backgroundColor"), 'rgba(0, 0, 0, 0)', 'expanded permission buttons also clear their background after blur');
    if (process.env.YOBO_UI_SCREENSHOTS) {
      await settleRender();
      const crop = await run("(() => { const r=document.querySelector('.composer').getBoundingClientRect();return {x:Math.floor(r.left-10),y:Math.floor(r.top-10),width:Math.ceil(r.width+20),height:Math.ceil(r.height+20)};})()");
      fs.writeFileSync(path.join(process.env.YOBO_UI_SCREENSHOTS, 'composer-expanded.png'), (await win.webContents.capturePage(crop)).toPNG());
    }
    await enterDraft(chinese["Stephen input"]);
    await waitFor("document.querySelector('.composer').dataset.expanded==='false'");
    assert.equal(await run("document.querySelector('.approval-pill').textContent"), '', 'returning to one line collapses the permission label');
    const compactSize = win.getContentSize();
    await enterDraft(chinese["Sample ideograph"].repeat(10));
    const characterCount = await run(`(() => {
      const editor = document.querySelector('.mention-editor');
      const range = document.createRange();
      range.selectNodeContents(editor);
      const advance = range.getBoundingClientRect().width / editor.textContent.length;
      return Math.ceil(editor.clientWidth / advance) + 1;
    })()`);
    await enterDraft(chinese["Sample ideograph"].repeat(characterCount));
    await settleRender();
    await waitFor("document.querySelector('.composer').dataset.expanded==='true'");
    await settleRender();
    assert.equal(await run("document.querySelector('.composer').dataset.expanded"), 'true', 'automatic wrapping does not oscillate between layouts');
    win.setContentSize(1500, 800);
    await waitFor("document.querySelector('.composer').dataset.expanded==='false'");
    win.setContentSize(...compactSize);
    await waitFor("document.querySelector('.composer').dataset.expanded==='true'");
    await enterDraft('');
    await waitFor("document.querySelector('.composer').dataset.expanded==='false'");
    if (process.env.YOBO_UI_SCREENSHOTS) {
      await settleRender();
      const crop = await run("(() => { const r=document.querySelector('.composer').getBoundingClientRect();return {x:Math.floor(r.left-10),y:Math.floor(r.top-10),width:Math.ceil(r.width+20),height:Math.ceil(r.height+20)};})()");
      fs.writeFileSync(path.join(process.env.YOBO_UI_SCREENSHOTS, 'composer-single.png'), (await win.webContents.capturePage(crop)).toPNG());
    }
    await update("window.snapshot.state.bots[0].engine='deepseek'");
    await waitFor("!document.querySelector('.approval-picker')");
    await update("window.snapshot.state.bots[0].engine='qoder'");
    await waitFor("document.querySelector('.approval-pill')?.dataset.mode==='auto'");
    await update("window.snapshot.state.settings.theme='dark'");
    await waitFor("document.documentElement.dataset.theme==='dark'");
    win.setSize(850, 650);
    await run("document.querySelector('.approval-pill').click()");
    await waitFor("document.querySelector('.approval-menu:popover-open')");
    assert.equal(await run("(() => {const r=document.querySelector('.approval-menu').getBoundingClientRect();return r.left>=0 && r.right<=innerWidth && r.top>=0;})()"), true);
    if (process.env.YOBO_UI_SCREENSHOTS) {
      await settleRender();
      const crop = await run("(() => { const r=document.querySelector('.approval-menu').getBoundingClientRect();return {x:Math.floor(r.left-10),y:Math.floor(r.top-10),width:Math.ceil(r.width+20),height:Math.ceil(innerHeight-r.top+10)};})()");
      fs.writeFileSync(path.join(process.env.YOBO_UI_SCREENSHOTS, 'approval-menu-dark.png'), (await win.webContents.capturePage(crop)).toPNG());
    }
    await run("document.querySelector('.approval-menu').hidePopover()");
    await update("window.snapshot.state.runs.at(-1).status='running'");
    await waitFor("document.querySelector('.approval-pill').disabled");

    const table = [
      '| Project description '.repeat(8) + '|',
      '| --- '.repeat(8) + '|',
      '| Active '.repeat(8) + '|',
    ].join('\n');
    const tableReplies = [table + '\n\n' + 'The table lists the active projects. '.repeat(16), table + '\n\nOK.', table];
    await update(`window.snapshot.state.messages.push(...${JSON.stringify(tableReplies)}.map((text, i) => message('table-' + i, 'assistant', text, '')))`);
    await waitFor("document.querySelector('#chat-message-table-2 .chat-table-card')");
    for (const width of [1500, 850]) {
      win.setContentSize(width, 800);
      await waitFor(`innerWidth === ${width}`);
      await settleRender();
      const layouts = await run(`Array.from({length: 3}, (_, i) => {
        const message = document.querySelector('#chat-message-table-' + i);
        const last = message.querySelector('.chat-markdown').lastElementChild.getBoundingClientRect();
        const table = message.querySelector('.chat-table-card').getBoundingClientRect();
        const actions = message.querySelector('.message-actions').getBoundingClientRect();
        return { tableWidth: table.width, gap: actions.top - last.bottom,
          edge: actions.right - Math.max(last.right, last.left + actions.width) };
      })`);
      if (width === 1500) assert.ok(layouts[0].tableWidth > 736, "the table can be wider than a text bubble");
      for (const { gap, edge } of layouts) {
        assert.ok(Math.abs(gap) < 1, `actions stay below the last block, gap: ${gap}px`);
        assert.ok(Math.abs(edge) < 1, `actions align to the last block, offset: ${edge}px`);
      }
    }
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
