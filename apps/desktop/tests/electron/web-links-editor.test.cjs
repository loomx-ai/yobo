const chinese = require("../../../shared/test-data/chinese.json");
// Run with: npm run test:desktop
const assert = require("node:assert/strict");
const test = require("node:test");
const fs = require("node:fs");
const os = require("node:os");
const path = require("node:path");

test("URL highlighting preserves editing, mentions, IME, undo and sending", async () => {
  const { app, BrowserWindow } = require("electron");
  const { buildRenderer } = require("./renderer-build.cjs");
  const out = fs.mkdtempSync(path.join(os.tmpdir(), "yobo-web-links-"));
  try {
    await buildRenderer({
      stdin: { contents: `
        import React, {useRef, useState} from 'react';
        import {createRoot} from 'react-dom/client';
        import {MentionInput} from './desktop/src/features/chat/composer/mention-input';
        import {ChatMessage} from './desktop/src/features/chat/transcript/messages';
        import {WebMarkdown} from './desktop/src/features/chat/markup/web-links-view';
        import './desktop/src/style.css';
        window.previewRequests = [];
        window.fetch = async (path, options) => {
          if (path !== '/v1/link-preview') throw new Error('Unexpected request: '+path);
          const {url} = JSON.parse(options.body);
          window.previewRequests.push(url);
          if (url === 'https://preview.example.org/') {
            await new Promise(resolve => { window.finishPlacementPreview = resolve; });
          } else {
            await new Promise(r=>setTimeout(r,50));
          }
          const host = new URL(url).hostname;
          const iconUrl = host === 'aliyun.com' ? 'https://icons.example.test/aliyun.ico' : host === 'baidu.com' ? 'https://icons.example.test/missing.ico' : undefined;
          return Response.json(host === 'example.com' ? {url} : {url, iconUrl, title:host === 'openai.com' ? 'OpenAI' : host+' ${chinese["Website"]}', description:'${chinese["Website provided description"]}，${chinese["Shows services and content"]}。<script>window.previewInjected=true</script>'});
        };
        const bot = {id:'helper', name:'${chinese["Sisi"]}', engine:'codex'};
        function Fixture() {
          const [draft,setDraft] = useState({text:'',mentions:[]});
          const [sent,setSent] = useState({text:'',mentions:[]});
          const [renderMentions,setRenderMentions] = useState(false);
          const [reply,setReply] = useState('| ${chinese["Site"]} |\\n| --- |\\n| https://openai.com |\\n\\n${chinese["Or view"]} [${chinese["Baidu"]}](https://baidu.com)。');
          const ref = useRef(null);
          return <main style={{padding:'360px 20px 20px'}}>
            <ChatMessage message={{id:'sent',role:'user',text:sent.text,mentions:renderMentions ? sent.mentions : [],created:''}} displayText={sent.text} bots={[bot]} files={[]} onCopyError={()=>{}} />
            <div className="composer"><MentionInput inputRef={ref} draft={draft} onChange={setDraft} onSend={()=>{setSent(draft);setDraft({text:'',mentions:[]});}} bots={[bot]} self="self" label="${chinese["Message"]}" placeholder="${chinese["Type a message"]}" avatar={()=> <span>●</span>} color={()=>'#24a56b'}/></div>
            <button id="mention" onMouseDown={e=>e.preventDefault()} onClick={()=>ref.current.insertBot(bot)}>Bot</button>
            <output id="draft" hidden>{JSON.stringify(draft)}</output>
            <article id="reply" className="message assistant"><div className="message-body"><div className="message-content"><WebMarkdown>{reply}</WebMarkdown></div></div></article>
            <div id="placement" hidden style={{position:'fixed',top:'60vh',left:25}}><WebMarkdown>{'https://preview.example.org/'}</WebMarkdown></div>
            <button id="stream" onClick={()=>setReply(reply+' ${chinese["More content"]}。')}>Stream</button>
            <button id="render-mentions" onClick={()=>setRenderMentions(true)}>Render mentions</button>
          </main>;
        }
        createRoot(document.getElementById('root')).render(<Fixture/>);
      `, resolveDir: path.resolve(__dirname, "../../.."), loader: "tsx" },
      bundle: true, outfile: path.join(out, "app.js"),
      define: { "process.env.NODE_ENV": '"production"' }, jsx: "automatic",
    });
    fs.writeFileSync(path.join(out, "index.html"), '<!doctype html><meta charset="utf-8"><link rel="stylesheet" href="app.css"><div id="root"></div><script src="app.js"></script>');
    await app.whenReady();
    const win = new BrowserWindow({ width: 900, height: 900, show: false, webPreferences: { backgroundThrottling: false } });
    if (process.platform === "linux" || process.platform === "win32") win.showInactive();
    // Exercise success, transparent-but-successful decode, and request failure offline.
    win.webContents.session.protocol.handle("https", (request) => {
      const host = new URL(request.url).hostname;
      if (host === "example.com" || new URL(request.url).pathname === "/missing.ico") return new Response("Not found", { status: 404 });
      const shape = host === "baidu.com" ? '<rect width="16" height="16" fill="#3345ff"/>' : host === "icons.example.test" ? '<rect width="16" height="16" fill="#ff6a00"/>' : "";
      return new Response(`<svg xmlns="http://www.w3.org/2000/svg" width="16" height="16">${shape}</svg>`, { headers: { "Content-Type": "image/svg+xml" } });
    });
    await win.loadFile(path.join(out, "index.html"));
    const { debugger: cdp } = win.webContents;
    cdp.attach("1.3");
    const run = async (script) => {
      const result = await win.webContents.executeJavaScript(script);
      await win.webContents.executeJavaScript("new Promise(r=>requestAnimationFrame(()=>requestAnimationFrame(r)))");
      return result;
    };
    const insert = (text) => run(`document.querySelector('[contenteditable]').focus();document.execCommand('insertText',false,${JSON.stringify(text)})`);
    const state = () => run(`({draft:JSON.parse(document.querySelector('#draft').textContent),links:[...(CSS.highlights.get('draft-web-links')||[])].map(r=>r.toString())})`);
    const enter = (shift = false) => run(`document.querySelector('[contenteditable]').dispatchEvent(new KeyboardEvent('keydown',{key:'Enter',shiftKey:${shift},bubbles:true}))`);
    const tab = async (modifiers = 0) => {
      for (const type of ["rawKeyDown", "keyUp"]) {
        await cdp.sendCommand("Input.dispatchKeyEvent", { type, key: "Tab", windowsVirtualKeyCode: 9, modifiers });
      }
      await run("true");
    };
    const iconHasInk = async (index) => {
      const rect = typeof index === "number" ? await run(`document.querySelectorAll('.website-icon')[${index}].getBoundingClientRect().toJSON()`) : index;
      const image = await win.webContents.capturePage({ x: Math.floor(rect.x), y: Math.floor(rect.y), width: Math.ceil(rect.width), height: Math.ceil(rect.height) });
      return image.toBitmap().some((value, i) => i % 4 !== 3 && value < 200);
    };
    const moveTo = async (selector) => {
      const rect = await run(`document.querySelector(${JSON.stringify(selector)}).getBoundingClientRect().toJSON()`);
      win.webContents.sendInputEvent({ type: "mouseMove", x: Math.round(rect.x + 8), y: Math.round(rect.y + 8) });
      await run("true");
    };
    const settle = () => run("new Promise(r=>setTimeout(r,180))");
    const previewHrefs = () => run("[...document.querySelectorAll('.web-link-preview a')].map(a=>a.href)");
    const waitForIcon = () => run(`(() => {
      const img = document.querySelector('.website-icon img');
      if (!img || img.complete) return;
      return new Promise((resolve, reject) => {
        const timeout = setTimeout(() => reject(new Error('favicon did not finish loading')), 2000);
        const done = () => { clearTimeout(timeout); resolve(); };
        img.addEventListener('load', done, {once:true});
        img.addEventListener('error', done, {once:true});
      });
    })()`);
    const screenshot = async (name) => {
      if (!process.env.YOBO_LINK_SCREENSHOTS) return;
      fs.mkdirSync(process.env.YOBO_LINK_SCREENSHOTS, { recursive: true });
      fs.writeFileSync(path.join(process.env.YOBO_LINK_SCREENSHOTS, `${name}.png`), (await win.webContents.capturePage()).toPNG());
    };
    const placeholderContent = () => run("getComputedStyle(document.querySelector('[contenteditable]'),'::before').content");
    const editorHeight = () => run("document.querySelector('[contenteditable]').getBoundingClientRect().height");
    const assertEmptyCaret = async () => {
      const caret = await run(`(() => {
        const el = document.querySelector('[contenteditable]');
        const selection = getSelection();
        const range = selection.getRangeAt(0);
        const rect = range.getBoundingClientRect();
        const line = rect.height ? rect : el.querySelector('br')?.getBoundingClientRect();
        if (!line) return {
          collapsed:selection.isCollapsed, x:null, empty:!el.textContent && !el.children.length,
          inside:el.contains(range.startContainer),
          placeholderPosition:getComputedStyle(el,'::before').position,
        };
        const box = el.getBoundingClientRect();
        const style = getComputedStyle(el);
        const top = box.top + parseFloat(style.paddingTop) + (parseFloat(style.lineHeight) - line.height) / 2;
        return {collapsed:selection.isCollapsed, x:line.left-box.left, y:line.top-top};
      })()`);
      assert.equal(caret.collapsed, true);
      // An editor without even a filler BR exposes no caret rectangle in Chromium.
      if (caret.x === null) {
        assert.equal(caret.empty, true);
        assert.equal(caret.inside, true);
        assert.equal(caret.placeholderPosition, "absolute");
        return;
      }
      assert.ok(Math.abs(caret.x) <= 1, `empty caret must stay at the text start: ${JSON.stringify(caret)}`);
      assert.ok(Math.abs(caret.y) <= 1, `empty caret must stay on the first line: ${JSON.stringify(caret)}`);
    };
    const emptyHeight = await editorHeight();
    assert.equal(await placeholderContent(), `\"${chinese["Type a message"]}\"`);
    await run("document.querySelector('[contenteditable]').focus()");
    await assertEmptyCaret();
    await tab();
    assert.equal((await state()).draft.text, "\t", "Tab inserts indentation");
    assert.equal(await run("document.activeElement.matches('.mention-editor')"), true, "Tab keeps focus in the editor");
    await run("document.execCommand('undo')");
    assert.equal((await state()).draft.text, "", "indentation is undoable");
    await run("document.execCommand('redo')");
    assert.equal((await state()).draft.text, "\t");
    await insert("first");
    await enter(true);
    await tab();
    await insert("second");
    assert.equal((await state()).draft.text, "\tfirst\n\tsecond", "Tab indents the new line at the caret");
    await tab(8);
    assert.equal(await run("document.activeElement.matches('.mention-editor')"), false, "Shift+Tab leaves the editor");
    await run("document.querySelector('[contenteditable]').focus();document.execCommand('selectAll');document.execCommand('delete')");
    const botMention = `@${chinese["Sisi"]}`;
    await insert(botMention);
    await tab();
    assert.deepEqual((await state()).draft, { text: `${botMention} `, mentions: [{ botId: "helper", start: 0, end: botMention.length }] }, "Tab selects a matching Bot");
    await run("document.execCommand('selectAll');document.execCommand('delete')");
    await run("document.querySelector('[contenteditable]').focus();document.querySelector('[contenteditable]').dispatchEvent(new CompositionEvent('compositionstart',{bubbles:true}));document.execCommand('insertText',false,'s')");
    assert.equal((await state()).draft.text, "", "preedit must not update the committed draft");
    assert.equal(await placeholderContent(), "none", "first IME preedit must hide the placeholder");
    await screenshot("first-ime-preedit");
    await enter();
    assert.equal(await run("document.querySelector('[contenteditable]').textContent"), "s", "IME confirmation must not send the message");
    await run(`document.execCommand('selectAll');document.execCommand('insertText',false,'${chinese["Yes"]}');document.querySelector('[contenteditable]').dispatchEvent(new CompositionEvent('compositionend',{bubbles:true}))`);
    assert.equal((await state()).draft.text, chinese["Yes"]);
    assert.equal(await placeholderContent(), "none");
    await run("document.execCommand('delete')");
    assert.equal((await state()).draft.text, "", "deleting the final Chinese character must not create a newline: " + await run("document.querySelector('[contenteditable]').innerHTML"));
    assert.equal(await placeholderContent(), `\"${chinese["Type a message"]}\"`);
    assert.equal(await editorHeight(), emptyHeight, "deleting to empty must restore single-line height");
    await assertEmptyCaret();
    await screenshot("chinese-deleted-empty");
    await run("document.execCommand('undo')");
    assert.equal((await state()).draft.text, chinese["Yes"], "deleting to empty preserves native undo");
    await run("document.execCommand('redo')");
    assert.equal((await state()).draft.text, "");
    assert.equal(await editorHeight(), emptyHeight);
    await assertEmptyCaret();
    await insert(chinese["Yes"]);
    await enter();
    assert.equal(await placeholderContent(), `\"${chinese["Type a message"]}\"`, "sending restores the empty placeholder");
    await assertEmptyCaret();
    await run("document.querySelector('[contenteditable]').dispatchEvent(new CompositionEvent('compositionstart',{bubbles:true}));document.execCommand('insertText',false,'s')");
    assert.equal(await placeholderContent(), "none");
    await run("document.execCommand('selectAll');document.execCommand('delete');document.querySelector('[contenteditable]').dispatchEvent(new CompositionEvent('compositionend',{bubbles:true}))");
    assert.equal((await state()).draft.text, "", "cancelling preedit must clear the draft");
    assert.equal(await placeholderContent(), `\"${chinese["Type a message"]}\"`, "cancelling IME restores the empty placeholder");
    assert.equal(await editorHeight(), emptyHeight);
    await assertEmptyCaret();
    await enter(true);
    assert.equal((await state()).draft.text, "\n", "an intentional empty line must remain a newline");
    assert.ok(await editorHeight() > emptyHeight);
    await run("document.execCommand('delete')");
    assert.equal((await state()).draft.text, "");
    assert.equal(await editorHeight(), emptyHeight);
    await assertEmptyCaret();
    await insert(chinese["Chinese"]);
    await run("document.execCommand('delete')");
    assert.equal((await state()).draft.text, chinese["Chinese prefix"]);
    await run("document.execCommand('delete')");
    assert.equal((await state()).draft.text, "");
    assert.equal(await editorHeight(), emptyHeight);
    await assertEmptyCaret();
    await insert(chinese["Chinese"]);
    await enter(true);
    assert.equal((await state()).draft.text, `${chinese["Chinese"]}\n`, "intentional newlines must remain in the draft");
    assert.ok(await editorHeight() > emptyHeight);
    await insert(chinese["Second line"]);
    await run("document.execCommand('selectAll');document.execCommand('delete')");
    assert.equal((await state()).draft.text, "", "deleting all lines must clear the draft");
    assert.equal(await editorHeight(), emptyHeight);
    await assertEmptyCaret();
    win.setSize(320, 900);
    await run(`document.querySelector('[contenteditable]').dataset.placeholder='${chinese["Send a message"]}，${chinese["Type"]} @ ${chinese["Choose"]} Bot…'.repeat(10)`);
    await assertEmptyCaret();
    assert.equal(await editorHeight(), emptyHeight, "long placeholders must not add empty lines");
    assert.equal(await run("(()=>{const el=document.querySelector('[contenteditable]');return el.scrollWidth>el.clientWidth||el.scrollHeight>el.clientHeight})()"), false, "long placeholders must not add scrollbars");
    await run(`document.querySelector('[contenteditable]').dataset.placeholder='${chinese["Type a message"]}'`);
    win.setSize(900, 900);
    const filenameQuestion = `github-trending-daily-2026-11-10.md ${chinese["What is this path"]}？`;
    await insert(filenameQuestion);
    assert.deepEqual((await state()).links, [], "a delivery filename must not be highlighted as a URL");
    await enter();
    assert.equal(await run("document.querySelector('.message.user .message-body').textContent"), filenameQuestion);
    assert.equal(await run("document.querySelector('.message.user a')"), null);
    await moveTo(".message.user .message-body p");
    await settle();
    assert.equal(await run("document.querySelector('.web-link-preview')"), null);
    assert.equal(await run("window.previewRequests.length"), 0, "a filename must not fetch metadata");
    await insert(`${chinese["Visit"]} `);
    for (const c of "aliyun.com") await insert(c);
    assert.deepEqual((await state()).links, ["aliyun.com"]);
    await insert(`，${chinese["Tell me"]}`);
    assert.equal((await state()).draft.text, `${chinese["Visit"]} aliyun.com，${chinese["Tell me"]}`);
    await run("document.querySelector('#mention').click()");
    await insert(` ${chinese["Take a look"]} baidu.com`);
    const withMention = await state();
    assert.equal(withMention.draft.mentions.length, 1);
    const mention = withMention.draft.mentions[0];
    assert.equal(withMention.draft.text.slice(mention.start, mention.end), `@${chinese["Sisi"]}`);
    assert.deepEqual(withMention.links, ["aliyun.com", "baidu.com"]);
    await enter(true);
    await insert(`${chinese["Next line"]} https://example.com/a?q=1`);
    assert.match((await state()).draft.text, new RegExp(String.raw`\n${chinese["Next line"]} https:\/\/example.com\/a\?q=1$`));
    await run(`document.querySelector('[contenteditable]').dispatchEvent(new CompositionEvent('compositionstart',{bubbles:true}));document.execCommand('insertText',false,'${chinese["Chinese"]}')`);
    assert.ok(!(await state()).draft.text.endsWith(chinese["Chinese"]));
    await run("document.querySelector('[contenteditable]').dispatchEvent(new CompositionEvent('compositionend',{bubbles:true}))");
    assert.ok((await state()).draft.text.endsWith(chinese["Chinese"]));
    await enter();
    assert.equal((await state()).draft.text, "");
    assert.equal(await run("document.querySelectorAll('.message-link-card').length"), 0);
    assert.equal(await run("window.previewRequests.length"), 0, "metadata is only fetched on hover");
    const bubble = await run("document.querySelector('.message-body').getBoundingClientRect().toJSON()");
    win.webContents.sendInputEvent({ type: "mouseMove", x: Math.round(bubble.x + 10), y: Math.round(bubble.y + 10) });
    await run("true");
    await settle();
    assert.equal(await run("document.querySelector('.web-link-preview')"), null, "bubble padding must not open a preview");
    await moveTo(".message.user .message-body p");
    await settle();
    assert.equal(await run("document.querySelector('.web-link-preview')"), null, "ordinary message text must not open a preview");
    assert.equal(await run("window.previewRequests.length"), 0, "ordinary text must not fetch metadata");
    await moveTo('.message.user a[href="https://aliyun.com/"]');
    await settle();
    assert.deepEqual(await previewHrefs(), ["https://aliyun.com/"], "hovering a link in a user message previews only that URL");
    assert.deepEqual(await run("window.previewRequests"), ["https://aliyun.com/"], "only the hovered URL should fetch metadata");
    assert.equal(await run("document.querySelector('.message-link-card').target"), "_blank");
    assert.equal(await run("getComputedStyle(document.querySelector('.web-link-preview')).visibility"), "visible");
    assert.match(await run("document.querySelector('.message-link-title').textContent"), /^aliyun\.com /);
    assert.ok(await run("document.querySelector('.message-link-description').textContent"));
    assert.equal(await run("Boolean(window.previewInjected)"), false, "metadata must remain plain text");
    assert.deepEqual(await run("document.querySelector('.message-body').getBoundingClientRect().toJSON()"), bubble);
    const card = await run("document.querySelector('.message-link-card').getBoundingClientRect().toJSON()");
    win.webContents.sendInputEvent({ type: "mouseMove", x: Math.round(card.x + 10), y: Math.round(card.y + 10) });
    await run("true");
    assert.equal(await run("getComputedStyle(document.querySelector('.web-link-preview')).visibility"), "visible");
    await waitForIcon();
    assert.equal(await run("document.querySelector('.website-icon img').src"), "https://icons.example.test/aliyun.ico", "prefer the page's declared CDN icon");
    assert.equal(await run("getComputedStyle(document.querySelector('.website-icon > svg')).opacity"), "0", "a loaded site logo replaces the globe, including its transparent areas");
    await screenshot("hover-before-pixel-check");
    assert.ok(await iconHasInk(0), "the favicon must be painted");
    const iconRect = await run("document.querySelector('.website-icon').getBoundingClientRect().toJSON()");
    await screenshot("hover-light");
    await moveTo(".message.user .message-body p");
    await settle();
    assert.deepEqual(await previewHrefs(), [], "moving from the card to ordinary text must close the preview");
    assert.equal(await iconHasInk(iconRect), false, "hidden favicon must not leave painted pixels");
    await screenshot("hidden-light");
    // The hidden test window needs focus emulation to dispatch real focus events.
    await cdp.sendCommand("Emulation.setFocusEmulationEnabled", { enabled: true });
    await run("document.querySelector('.message.user a[href=\"https://baidu.com/\"]').focus({preventScroll:true})");
    await settle();
    assert.deepEqual(await previewHrefs(), ["https://baidu.com/"], "keyboard focus previews only the focused link");
    await waitForIcon();
    assert.equal(await run("document.querySelector('.website-icon img').src"), "https://baidu.com/favicon.ico", "failed declared icon falls back to the root favicon");
    assert.ok(await iconHasInk(0), "the root favicon must be painted");
    await run("document.querySelector('.message.user a[href^=\"https://example.com/\"]').focus({preventScroll:true})");
    await settle();
    assert.deepEqual(await previewHrefs(), [await run("document.activeElement.href")], "focusing a different link replaces the preview");
    assert.equal(await run("getComputedStyle(document.querySelector('.website-icon > svg')).opacity"), "1", "failed images retain the globe fallback");
    assert.ok(await iconHasInk(0), "the globe fallback must be painted");
    await run("document.activeElement.blur();document.querySelector('#render-mentions').click()");
    await settle();
    assert.deepEqual(await previewHrefs(), []);
    await moveTo('.mentioned-message-text a[href="https://baidu.com/"]');
    await settle();
    assert.deepEqual(await previewHrefs(), ["https://baidu.com/"], "messages with Bot mentions also preview one link at a time");
    await insert(`${chinese["Visit"]} aliyun.com`);
    await run("document.execCommand('undo')");
    assert.equal((await state()).draft.text, "");
    await run("document.execCommand('redo')");
    assert.equal((await state()).draft.text, `${chinese["Visit"]} aliyun.com`);
    assert.deepEqual((await state()).links, ["aliyun.com"]);

    await moveTo('#reply td a[href="https://openai.com/"]');
    await settle();
    assert.equal(await run("document.querySelector('.web-link-preview .message-link-title').textContent"), "OpenAI");
    assert.equal(await run("document.querySelector('.web-link-preview a').href"), "https://openai.com/");
    await run("window.previousPreview=document.querySelector('.web-link-preview');document.querySelector('#stream').click()");
    assert.equal(await run("window.previousPreview===document.querySelector('.web-link-preview')"), true, "stream updates must not remount the active preview");
    await moveTo(".web-link-preview .message-link-card");
    await settle();
    assert.ok(await run("!!document.querySelector('.web-link-preview')"), "preview stays open while moving onto the card");
    await screenshot("reply-hover-light");
    await moveTo('#reply a[href="https://baidu.com/"]');
    await settle();
    assert.equal(await run("document.querySelectorAll('.web-link-preview').length"), 1);
    assert.equal(await run("document.querySelector('.web-link-preview a').href"), "https://baidu.com/");
    assert.equal(await run("window.previewRequests.filter(url=>url==='https://baidu.com/').length"), 1, "user and Bot cards share cached metadata");
    await run("document.querySelector('#reply a').focus()");
    await settle();
    await run("document.querySelector('#reply a').dispatchEvent(new KeyboardEvent('keydown',{key:'Escape',bubbles:true}))");
    assert.equal(await run("document.querySelector('.web-link-preview')"), null);
    win.setSize(420, 600);
    await run("document.documentElement.dataset.theme='dark';document.querySelector('#reply').style.cssText='position:fixed;right:0;top:0;width:185px;z-index:100';document.activeElement.blur()");
    await moveTo('#reply a[href="https://openai.com/"]');
    await settle();
    const edge = await run("document.querySelector('.web-link-preview').getBoundingClientRect().toJSON()");
    assert.ok(edge.left >= 12 && edge.top >= 12 && edge.right <= 408 && edge.bottom <= 588, "preview stays inside a narrow viewport near the top/right edge");
    await screenshot("reply-narrow-dark");
    assert.equal(await run("document.documentElement.scrollWidth > innerWidth"), false);

    await run("document.querySelector('#placement').hidden=false");
    await moveTo("#placement a");
    const pending = await run("document.querySelector('.web-link-preview')?.getBoundingClientRect().toJSON()");
    assert.ok(pending, "a slow request must still show a clickable domain card");
    assert.deepEqual(await previewHrefs(), ["https://preview.example.org/"]);
    const headerTop = () => run("document.querySelector('.web-link-preview .message-link-card-header').getBoundingClientRect().top");
    const pendingHeader = await headerTop();
    const anchorTop = await run("document.querySelector('#placement a').getBoundingClientRect().top");
    assert.equal(pending.bottom, anchorTop, "the domain card opens directly above the link");
    await run("window.finishPlacementPreview()");
    await settle();
    const placed = await run("document.querySelector('.web-link-preview').getBoundingClientRect().toJSON()");
    assert.ok(await run("document.querySelector('.web-link-preview .message-link-title').textContent"));
    assert.equal(placed.bottom, anchorTop, "the full preview opens directly above the link");
    assert.equal(await headerTop(), pendingHeader, "the visible domain row stays in place when the preview expands");
    win.destroy();
  } catch (error) {
    console.error(error);
    process.exitCode = 1;
    throw error;
  } finally {
    fs.rmSync(out, { recursive: true, force: true });
    setImmediate(() => app.exit(process.exitCode || 0));
  }
});
