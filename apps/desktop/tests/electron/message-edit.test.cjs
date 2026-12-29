const chinese = require("../../../shared/test-data/chinese.json");
const assert = require("node:assert/strict");
const test = require("node:test");
const fs = require("node:fs");
const os = require("node:os");
const path = require("node:path");

test("edits preserve drafts and attachments, and quotes stay separate from the message", async () => {
  const { app, BrowserWindow } = require("electron");
  const { buildRenderer } = require("./renderer-build.cjs");
  const out = fs.mkdtempSync(path.join(os.tmpdir(), "yobo-message-edit-"));
  let win;
  try {
    await buildRenderer({
      stdin: { resolveDir: process.cwd(), loader: "tsx", contents: `
        import React, {useState} from 'react';
        import {createRoot} from 'react-dom/client';
        import {ChatWorkspace} from './desktop/src/features/chat/local/chat-workspace';
        import {currentBotReplies} from './desktop/src/features/chat/transcript/reply-state';
        import './desktop/src/style.css';
        const now = new Date().toISOString();
        const bot = {id:'bot',name:'Yobo',engine:'codex',role:'Helper',color:'blue'};
        const run = {id:'run',botId:'bot',conversationId:'chat',status:'completed',files:[],nativeIds:[],created:now};
        window.snapshot = {runtimes:[],streams:{},conversationViews:{chat:{editMessageId:'last'}},state:{settings:{theme:'light'},bots:[bot,{...bot,id:'peer',name:'Helper'}],
          conversations:[{id:'chat',botId:'bot',workdir:'/tmp',created:now}],
          messages:[{id:'earlier',role:'user',text:'Previous question',conversationId:'chat',created:now},
            {id:'last',role:'user',text:'@Helper ${chinese["Original message"]}',conversationId:'chat',runId:'run',created:now,files:['file'],
              mentions:[{botId:'peer',start:0,end:7}],appRefs:[{appId:'gmail'}]},
            {id:'reply',role:'assistant',text:'${chinese["Old reply"]}',conversationId:'chat',runId:'run',created:now}],
          runs:[run],files:[{id:'file',name:'note.txt',conversationId:'chat'}],workItems:[],deliveries:[],approvals:[],tools:[],routines:[]}};
        window.requests = [];
        window.stops = [];
        window.fetch = async (url, options={}) => {
          if (url.endsWith('/stop') || url.endsWith('/cancel')) {
            window.stops.push([url, JSON.parse(options.body)]);
            return Response.json({ok:true});
          }
          if (!url.endsWith('/messages')) return Response.json([]);
          const payload = JSON.parse(options.body);
          window.requests.push(payload);
          if (window.failSend) return Response.json({error:'Temporary failure'}, {status:503});
          await new Promise(resolve => {window.finishSend=resolve;});
          const messages = window.snapshot.state.messages;
          window.snapshot = {...window.snapshot,conversationViews:{chat:{editMessageId:payload.editMessageId?'edited':'quoted'}},state:{...window.snapshot.state,messages:payload.editMessageId
            ? [messages[0],{...messages[1],id:'edited',text:payload.text,mentions:payload.mentions},
                {...messages[2],id:'new-reply',text:'${chinese["New reply"]}'}]
            : [...messages,{id:'quoted',role:'user',text:payload.text,quote:payload.quote,conversationId:'chat',created:now}]}};
          return Response.json({...run,id:'new-run'});
        };
        function Fixture() {
          const [data,setData] = useState(window.snapshot);
          const [error,setError] = useState('');
          const [navigation,setNavigation] = useState(0);
          window.update=()=>setData({...window.snapshot});
          window.navigate=()=>setNavigation(v=>v+1);
          return <div style={{height:'100vh',display:'flex'}}><ChatWorkspace navigationVersion={navigation} data={data} bot={bot} replies={currentBotReplies(data,'chat')}
            offline={false} locale="zh-CN" workdir="/tmp" chooseDir={()=>{}} showDetails={false} detailTrigger={null}
            refresh={async()=>window.update()} onChooseBot={()=>{}} onToggleDetails={()=>{}} onHideDetails={()=>{}}
            onToggleNav={()=>{}} onSettings={()=>{}} onError={setError} previewFile={()=>{}} onConnectors={()=>{}}/>
            <output id="error">{error}</output></div>;
        }
        createRoot(document.getElementById('root')).render(<Fixture/>);
      ` },
      bundle: true, outfile: path.join(out, "app.js"), jsx: "automatic",
      define: { "process.env.NODE_ENV": '"production"' },
    });
    fs.writeFileSync(path.join(out, "index.html"), '<!doctype html><meta charset="utf-8"><link rel="stylesheet" href="app.css"><style>.main{flex:1}</style><div id="root"></div><script src="app.js"></script>');
    await app.whenReady();
    win = new BrowserWindow({ width: 1100, height: 850, show: false, webPreferences: { backgroundThrottling: false } });
    await win.loadFile(path.join(out, "index.html"));
    await win.webContents.debugger.attach("1.3");
    await win.webContents.debugger.sendCommand("Emulation.setEmulatedMedia", { features: [{ name: "prefers-reduced-motion", value: "reduce" }] });
    const run = (code) => win.webContents.executeJavaScript(code);
    const waitFor = (predicate) => run(`new Promise((resolve,reject)=>{const start=Date.now();const check=()=>{if(${predicate})resolve();else if(Date.now()-start>4000)reject(Error('Timed out: '+${JSON.stringify(predicate)}));else setTimeout(check,20);};check();})`);
    const editButton = `document.querySelector('[aria-label=${chinese["Edit message"]}]')`;
    const editor = "document.querySelector('.message-editor .mention-editor')";
    const enter = (selector, text) => run(`{const el=${selector};el.textContent=${JSON.stringify(text)};el.dispatchEvent(new InputEvent('input',{bubbles:true,inputType:'insertText',data:${JSON.stringify(text)}}));}`);
    await waitFor(editButton);
    await run("window.snapshot.conversationViews.chat.stopVersion='attempts';window.update()");
    await waitFor("document.querySelector('.composer .send-button .lucide-pause')");
    await run("document.querySelector('.composer .send-button').click()");
    await waitFor("window.stops.length");
    assert.deepEqual(await run("window.stops"), [["/v1/conversations/chat/stop", {version:"attempts"}]]);
    await run("delete window.snapshot.conversationViews.chat.stopVersion;window.update()");
    assert.equal(await run(`document.querySelectorAll('[aria-label=${chinese["Edit message"]}]').length`), 1);
    await enter("document.querySelector('.composer .mention-editor')", 'Unsent composer draft https://example.com');
    await run(`${editButton}.click()`);
    await waitFor(editor);
    assert.equal(await run("document.querySelector('.message-edit-note')"), null);
    const shortEditorHeight = await run("document.querySelector('.message-editor').getBoundingClientRect().height");
    assert.ok(shortEditorHeight < 90, 'short edits use a compact editor');
    assert.equal(await run("document.querySelector('.message.editing .message-body').getBoundingClientRect().width <= 480"), true);
    assert.equal(await run("[...CSS.highlights.get('draft-web-links')].some(range=>range.startContainer.parentElement.closest('.composer'))"), true, "opening a second editor preserves composer link highlights");
    assert.equal(await run(`${editor}.textContent`), `Helper ${chinese["Original message"]}`);
    assert.equal(await run(`${editor}.querySelector('.inline-bot-mention').dataset.botId`), 'peer');
    await waitFor(`document.activeElement === ${editor}`);
    assert.equal(await run("document.querySelector('.message.editing').textContent.includes('note.txt')"), true);
    if (process.env.YOBO_TEST_SCREENSHOT) fs.writeFileSync(process.env.YOBO_TEST_SCREENSHOT, (await win.webContents.capturePage()).toPNG());

    await enter(editor, 'Line one\nLine two\nLine three');
    assert.equal(await run(`document.querySelector('.message-editor').getBoundingClientRect().height > ${shortEditorHeight}`), true, 'editing grows with multiline content');
    await enter(editor, 'Canceled edit');
    await run("document.querySelector('.message-edit-buttons .secondary').click()");
    await waitFor("!document.querySelector('.message-editor')");
    assert.equal(await run("[...CSS.highlights.get('draft-web-links')].some(range=>range.startContainer.parentElement.closest('.composer'))"), true, "closing the edit keeps the composer highlights");
    assert.equal(await run("window.requests.length"), 0);
    assert.equal(await run("document.querySelectorAll('.message.user .message-content')[1].textContent"), `Helper ${chinese["Original message"]}`);
    await run(`${editButton}.click()`);
    await waitFor(editor);
    await run(`${editor}.dispatchEvent(new KeyboardEvent('keydown',{key:'Escape',bubbles:true}))`);
    await waitFor("!document.querySelector('.message-editor')");

    // Reuse the mention chip while changing the surrounding text.
    await run(`${editButton}.click()`);
    await waitFor(editor);
    await run(`{const el=${editor};el.lastChild.textContent=' ${chinese["Edited message"]}';el.dispatchEvent(new InputEvent('input',{bubbles:true}));}`);
    await run(`window.failSend=true;${editor}.dispatchEvent(new KeyboardEvent('keydown',{key:'Enter',bubbles:true,isComposing:true}))`);
    assert.equal(await run("window.requests.length"), 0, "IME confirmation must not submit");
    await run("document.querySelector('.message-edit-buttons .primary').click()");
    await waitFor("document.querySelector('#error').textContent==='Temporary failure' && !document.querySelector('.message-edit-buttons .primary').disabled");
    assert.equal(await run(`${editor}.textContent`), `Helper ${chinese["Edited message"]}`, "failure preserves the edit");
    assert.equal(await run(`document.querySelector('.message.assistant').textContent.includes('${chinese["Old reply"]}')`), true);
    await run("window.failSend=false;document.querySelector('.message-edit-buttons .primary').click();document.querySelector('.message-edit-buttons .primary').click()");
    await waitFor("window.finishSend");
    assert.equal(await run("window.requests.length"), 2, "double click cannot submit twice");
    const requests = await run("window.requests");
    assert.equal(requests[0].requestId, requests[1].requestId, "retry reuses its idempotency key");
    assert.equal(requests[1].editMessageId, 'last');
    assert.deepEqual(requests[1].files, ['file']);
    assert.deepEqual(requests[1].mentions, [{ botId: 'peer', start: 0, end: 7 }]);
    assert.deepEqual(requests[1].appRefs, [{ appId: 'gmail' }]);
    await run("window.finishSend()");
    await waitFor(`!document.querySelector('.message-editor') && document.querySelector('.message.assistant').textContent.includes('${chinese["New reply"]}')`);
    assert.equal(await run("document.querySelector('.composer .mention-editor').textContent"), 'Unsent composer draft https://example.com');
    assert.equal(await run("document.querySelectorAll('.message.user').length"), 2);

    await run("window.snapshot.conversationViews.chat.editBlocked=true;window.update()");
    await waitFor(`${editButton}.disabled`);
    assert.equal(await run(`${editButton}.title`), `${chinese["Finish or stop the current work first"]}，${chinese["Before editing the last message"]}。`);
    await run("window.snapshot.conversationViews.chat.editBlocked=false;window.update()");
    await waitFor(`!${editButton}.disabled`);
    await run("window.snapshot.conversationViews.chat.editHarness='qoder';window.update()");
    await waitFor(`${editButton}.disabled`);
    await run("delete window.snapshot.conversationViews.chat.editHarness;window.update()");
    await waitFor(`!${editButton}.disabled`);
    await run(`${editButton}.click()`);
    await waitFor(editor);
    await run("window.navigate()");
    await waitFor("!document.querySelector('.message-editor')");

    // The inline editor remains usable on a narrow dark window.
    win.setSize(520, 720);
    await run("document.documentElement.dataset.theme='dark'");
    await run(`${editButton}.click()`);
    await waitFor(editor);
    assert.equal(await run("document.documentElement.scrollWidth <= innerWidth"), true);
    assert.equal(await run("(()=>{const r=document.querySelector('.message-edit-buttons').getBoundingClientRect();return r.left>=0 && r.right<=innerWidth})()"), true);

    await run("document.querySelector('.message-edit-buttons .secondary').click()");
    await run(`window.snapshot.state.messages.find(m=>m.id==='new-reply').text='**${chinese["New reply"]}**：'+'${chinese["Long original text"]}。'.repeat(30);window.update()`);
    await waitFor(`document.querySelector('#chat-message-new-reply .message-content strong')?.textContent==='${chinese["New reply"]}' && document.querySelector('#chat-message-new-reply').getAttribute('aria-busy')==='false'`);
    const composer = "document.querySelector('.composer')";
    const source = "document.querySelector('#chat-message-new-reply')";
    const preview = `${composer}.querySelector('.quote-preview > span')`;
    await enter(`${composer}.querySelector('.mention-editor')`, chinese["Please elaborate"]);
    await run(`${source}.querySelector('[aria-label=${chinese["Quote reply"]}]').click()`);
    await waitFor(preview);
    assert.ok((await run(`${preview}.textContent`)).startsWith(`${chinese["New reply"]}：`));
    assert.equal(await run(`getComputedStyle(${preview}).whiteSpace === 'nowrap' && ${preview}.scrollWidth > ${preview}.clientWidth`), true);
    await run(`${composer}.querySelector('[aria-label=${chinese["Remove quote"]}]').click()`);
    await waitFor(`!${preview}`);
    assert.equal(await run(`${composer}.querySelector('.mention-editor').textContent`), chinese["Please elaborate"]);
    await run(`{
      const selection = getSelection(), range = document.createRange();
      range.selectNodeContents(${source}.querySelector('.message-content strong'));
      selection.removeAllRanges();
      selection.addRange(range);
      ${source}.querySelector('[aria-label=${chinese["Quote reply"]}]').click();
    }`);
    await waitFor(`${preview}?.textContent==='${chinese["New reply"]}'`);
    await run(`window.finishSend=null;document.querySelector('[aria-label=${chinese["Send message"]}]').click()`);
    await waitFor("window.finishSend");
    const quotedRequest = await run("window.requests.at(-1)");
    assert.equal(quotedRequest.text, chinese["Please elaborate"]);
    assert.deepEqual(quotedRequest.quote, {messageId:'new-reply', text:chinese["New reply"]});
    await run("window.finishSend()");
    await waitFor("document.querySelector('#chat-message-quoted .quote-preview')");
    assert.equal(await run("document.querySelector('.composer .message-quote')"), null);
    assert.equal(await run("document.querySelector('#chat-message-quoted .message-content').textContent"), chinese["Please elaborate"]);
    await run("document.querySelector('#chat-message-quoted .quote-preview').click()");
    assert.equal(await run("document.activeElement.id"), 'chat-message-new-reply');
  } catch (error) {
    console.error(error);
    process.exitCode = 1;
    throw error;
  } finally {
    if (win && !win.isDestroyed()) win.destroy();
    fs.rmSync(out, { recursive: true, force: true });
    setImmediate(() => app.exit(process.exitCode || 0));
  }
});
