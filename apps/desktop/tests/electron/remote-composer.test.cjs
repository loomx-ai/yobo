const assert = require("node:assert/strict");
const test = require("node:test");
const fs = require("node:fs");
const os = require("node:os");
const path = require("node:path");
const { app, BrowserWindow } = require("electron");
const { buildRenderer } = require("./renderer-build.cjs");

test("a trusted remote composer preserves off-page answers and edits across navigation", async () => {
  const out = fs.mkdtempSync(path.join(os.tmpdir(), "yobo-remote-composer-"));
  let win;
  try {
    await buildRenderer({
      bundle: true, outfile: path.join(out, "app.js"), jsx: "automatic",
      define: { "process.env.NODE_ENV": '"production"' },
      stdin: { resolveDir: path.resolve(__dirname, "../../src"), loader: "tsx", contents: `
        import { createRoot } from "react-dom/client";
        import { LocaleContext } from "./i18n";
        import { Conversation } from "./features/chat/remote/remote-conversation";
        import { createDraftAttachments } from "./platform/devices/draft-attachments";
        import { stageMigrationDraft } from "./features/devices/migration";
        import { cache } from "../../shared/device-sync";
        const root = createRoot(document.querySelector("#root"));
        const environment = { id: "test", profile: "temporary", trusted: true, name: "Host" };
        const cursor = { environmentId: "test", dataEpoch: "epoch", authorizationVersion: 1, scope: "chat", sequence: 8 };
        const message = (id, role, text, extra = {}) => ({
          id, kind: "message", conversationId: "chat", botId: "b", revision: 5,
          value: { role, text, created: "2026-06-01T00:00:00Z", ...extra },
        });
        const old = [
          message("question", "assistant", "", { question: { text: "Choose a branch", workItemId: "work", presentedAt: "now", options: [] } }),
          message("user", "user", "Original", { files: ["old-file"], quote: { messageId: "source", text: "Original quote" }, quoteSourceRole: "assistant" }),
          message("quote", "assistant", "My reply", { quote: { messageId: "earlier", text: "Old quote" }, quoteSourceRole: "user" }),
        ];
        window.host = { cursor, channel: false, permissions: ["view", "send", "files"], workspaceRef: "dir", executionRevision: 12,
          view: { editMessageId: "user" }, editBase: { messageId: "user", messageVersion: "body", tailVersion: "tail" },
          messages: [message("new", "assistant", "Latest")] };
        window.posts = [];
        window.reads = [];
        window.uploads = [];
        const connection = { upload: async (file) => { uploads.push(file.name); return { fileId: "uploaded-" + file.name }; },
          json: async (path, command, signal) => {
          signal.throwIfAborted();
          if (path === "/commands") {
            posts.push(command);
            if (command.type === "work.answer") throw new TypeError("lost receipt");
            return { commandId: command.commandId };
          }
          reads.push(path);
          if (path.startsWith("/commands/")) return { commandId: posts.at(-1).commandId };
          if (path === "/conversations/chat") return host;
          if (path.startsWith("/conversations/chat/history?at=")) return { cursor: host.cursor, messages: old,
            files: [{ id: "old-file", kind: "file", revision: 2, value: { name: "original.txt" } }] };
          throw Error("unexpected request " + path);
        } };
        const files = createDraftAttachments();
        window.attach = name => files.write("chat", [new File(["data"], name)]);
        files.write("chat", [new File(["data"], "unsent.txt")]);
        const onError = text => { window.failure = text; };
        window.cacheEntry = name => cache(environment, name + "/chat");
        window.stageDraft = text => stageMigrationDraft("test/chat", text);
        window.show = (key, focus, online = true) => root.render(<LocaleContext.Provider value="en">
          <Conversation key={key} environment={environment} focusMessage={focus} draftAttachments={files}
            current={{ connection: online ? connection : undefined, live: [], status: online ? "Online" : "Offline" }}
            detail={host} details={{ open: false }} onError={onError} />
        </LocaleContext.Provider>);
        window.typeDraft = text => {
          const field = document.querySelector("#sync-draft");
          field.textContent = text;
          field.dispatchEvent(new Event("input", { bubbles: true }));
        };
        window.submit = () => document.querySelector("form").requestSubmit();
        show("initial", "question");
      ` },
    });
    fs.writeFileSync(path.join(out, "index.html"), '<!doctype html><div id="root"></div><script src="app.js"></script>');
    await app.whenReady();
    win = new BrowserWindow({ show: false, webPreferences: { partition: "temporary-composer", backgroundThrottling: false } });
    await win.loadFile(path.join(out, "index.html"));
    const run = script => win.webContents.executeJavaScript(script);
    const wait = (predicate) => run(`(async () => {
      for (let i = 0; i < 150; i++) {
        if (${predicate}) return;
        await new Promise(resolve => setTimeout(resolve, 20));
      }
      throw Error(${JSON.stringify(predicate)} + " | " + window.failure + " | " + document.body.textContent.slice(0, 400));
    })()`);
    const start = async () => {
      await wait("document.querySelector('.question-card .text-button:not(:disabled)')");
      await run("document.querySelector('.question-card .text-button').click()");
      await wait("document.querySelector('.answer-target') && document.querySelector('#sync-draft').isContentEditable");
    };
    await start();
    assert.equal(await run("document.querySelector('#chat-message-quote .message-quote strong').textContent"), "Me");
    assert.equal(await run("!!document.querySelector('.attachments')"), false);
    await run("typeDraft('Use main')");
    await wait("(await cacheEntry('draft'))?.text === 'Use main'");
    await run("show('reopen', undefined, false)");
    await wait("!document.querySelector('.question-card') && document.querySelector('#sync-draft')?.textContent === 'Use main' && document.querySelector('.answer-target')");
    await run("submit()");
    assert.deepEqual(await run("posts"), []);
    assert.equal(await run("cacheEntry('outbox')"), undefined);
    await run("show('reopen')");
    await wait("document.querySelector('.send-button:not(:disabled)')");
    await run("submit(); submit()");
    await wait("window.failure === 'lost receipt' && document.querySelector('.composer .secondary:not(:disabled)')");
    await run("submit()");
    await wait("!document.querySelector('.answer-target') && document.querySelector('.attachments')?.textContent.includes('unsent.txt')");
    assert.deepEqual(await run("posts.map(({type,target,payload}) => ({type,target,payload}))"), [
      { type: "work.answer", target: "work", payload: { questionId: "question", text: "Use main" } },
    ]);
    assert.equal(await run("reads.filter(path => path.startsWith('/commands/')).length"), 1);
    assert.equal(await run("cacheEntry('outbox')"), undefined);
    await run("show('second','question')");
    await start();
    await run("typeDraft('Keep me')");
    await wait("(await cacheEntry('draft'))?.text === 'Keep me'");
    await run("host = {...host, cursor: {...host.cursor, authorizationVersion: 2}}; show('reauthorized')");
    await wait("!document.querySelector('.question-card') && document.querySelector('#sync-draft')?.textContent === 'Keep me' && document.querySelector('.answer-target')");
    await run("submit()");
    await wait("window.failure?.includes('already been answered')");
    assert.equal(await run("posts.length"), 1);
    assert.equal(await run("cacheEntry('outbox')"), undefined);
    await run("document.querySelector('.answer-target button').click()");
    await wait("(await cacheEntry('draft')) === 'Keep me'");
    await run("document.querySelector('.attachments button').click()");
    await wait("!document.querySelector('.attachments')");
    await run("submit()");
    await wait("(await cacheEntry('outbox'))?.[0]?.command.payload.text === 'Keep me'");
    assert.equal(await run("cacheEntry('draft')"), undefined);

    await run("show('edit','user')");
    await wait("document.querySelector('[aria-label=\"Edit message\"]:not(:disabled)')");
    await run("typeDraft('Unsent chat'); attach('unsent-chat.txt'); document.querySelector('#chat-message-quote .reply-buttons button').click()");
    await wait("(await cacheEntry('draft')) === 'Unsent chat' && document.querySelector('.composer .message-quote')?.textContent.includes('My reply')");
    await run("document.querySelector('[aria-label=\"Edit message\"]').click()");
    await wait("document.querySelector('#sync-draft')?.textContent === 'Original' && document.querySelector('.answer-target')");
    assert.deepEqual(await run("reads.slice(-2)"), ["/conversations/chat", "/conversations/chat/history?at=user"]);
    assert.equal(await run("document.querySelector('.composer .attachments')?.textContent"), "original.txt");
    assert.ok(await run("document.querySelector('.composer .message-quote')?.textContent.includes('Original quote')"));
    await run("document.querySelector('.answer-target button').click()");
    await wait("(await cacheEntry('draft')) === 'Unsent chat' && document.querySelector('#sync-draft')?.textContent === 'Unsent chat'");
    assert.equal(await run("document.querySelector('.composer .attachments')?.textContent"), "unsent-chat.txt");
    assert.ok(await run("document.querySelector('.composer .message-quote')?.textContent.includes('My reply')"));
    await run("document.querySelector('[aria-label=\"Edit message\"]').click()");
    await wait("document.querySelector('#sync-draft')?.textContent === 'Original' && document.querySelector('.answer-target')");
    await run("typeDraft('Edited')");
    await wait("(await cacheEntry('draft'))?.text === 'Edited'");
    await run("document.querySelector('[aria-label=\"Edit message\"]').click()");
    assert.equal(await run("document.querySelector('#sync-draft').textContent"), "Edited");
    await run(`{
      const input = document.querySelector('.composer input[type=file]');
      const transfer = new DataTransfer();
      transfer.items.add(new File(['extra'], 'extra.txt'));
      input.files = transfer.files;
      input.dispatchEvent(new Event('change', { bubbles: true }));
    }`);
    await wait("document.querySelector('.composer .attachments')?.textContent.includes('extra.txt')");
    await run("stageDraft('Carried ordinary draft'); show('reopened-edit')");
    await wait("document.querySelector('#sync-draft')?.textContent === 'Edited' && document.querySelector('.answer-target')");
    await run("submit()");
    await wait("posts.length === 2 && !document.querySelector('.answer-target') && document.querySelector('#sync-draft')?.textContent.includes('Carried ordinary draft')");
    assert.equal(await run("document.querySelector('#sync-draft').textContent"), "Unsent chat\n\nCarried ordinary draft");
    assert.equal(await run("document.querySelector('.composer .attachments')?.textContent"), "unsent-chat.txt");
    assert.ok(await run("document.querySelector('.composer .message-quote')?.textContent.includes('My reply')"));
    assert.deepEqual(await run("uploads"), ["extra.txt"]);
    assert.deepEqual(await run("posts[1].payload"), { text: "Edited", workspaceRef: "dir", executionRevision: 12,
      editMessageId: "user", messageVersion: "body", tailVersion: "tail", files: ["old-file", "uploaded-extra.txt"],
      quote: { messageId: "source", text: "Original quote" } });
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
