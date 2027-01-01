const agentCatalog = require("../../../shared/agent-catalog.json");
const chinese = require("../../../shared/test-data/chinese.json");
const simplified = require("../../../shared/locales/zh-CN.json");
const errors = require("../../../shared/error-messages.json");
const assert = require("node:assert/strict");
const test = require("node:test");
const fs = require("node:fs");
const os = require("node:os");
const path = require("node:path");
const http = require("node:http");
const { createHash, generateKeyPairSync, sign } = require("node:crypto");
const stopNotice = "A native execution did not confirm its stop. Check previous commands and files before resuming.";

test("production chunks load the workspace, native remote Bots, Markdown and settings", async () => {
  const { app, BrowserWindow, ipcMain } = require("electron");
  const { build } = await import("vite");
  const out = fs.mkdtempSync(path.join(os.tmpdir(), "yobo-production-bundle-"));
  let win, initialWindow, server;
  try {
    const result = await build({
      configFile: path.resolve(__dirname, "../../../vite.config.ts"),
      build: { outDir: out, emptyOutDir: true },
      logLevel: "warn",
    });
    const output = [result].flat().flatMap((build) => build.output);
    const artwork = new Set(output.filter(asset => asset.type === "asset" && /\.(png|svg)$/.test(asset.fileName))
      .map(asset => createHash("sha256").update(asset.source).digest("hex")));
    for (const { id, sha256 } of agentCatalog)
      assert.ok(artwork.has(sha256), id + " must ship its original mark as a separate offline asset");
    const chunks = output.filter((asset) => asset.type === "chunk");
    assert.ok(chunks.length > 1, "production JavaScript is split into independently cached chunks");
    for (const chunk of chunks)
      assert.ok(Buffer.byteLength(chunk.code) < 500_000, `${chunk.fileName} must stay below the default chunk warning threshold`);
    const fileSource = chunks.find((chunk) => chunk.facadeModuleId?.endsWith("/file-source.tsx"));
    assert.ok(fileSource?.isDynamicEntry, "the source viewer and its parser have their own asynchronous entry");
    assert.ok(chunks.every((chunk) => !chunk.imports.includes(fileSource.fileName)), "no entry statically imports the source viewer");

    const now = new Date().toISOString();
    const python = ['def preview():', '    """A comment across', '    two lines."""', '', '    return "<img src=x> ' + 'long '.repeat(24) + '"'].join("\r\n");
    const settingsPath = "config/" + "integrations/".repeat(10) + "settings.json";
    const localFiles = [
      { name: "preview.py", workspacePath: "tools/attachments/preview.py" },
      { name: "settings.json", workspacePath: settingsPath },
      { name: "notes.txt" },
      { name: "README.md" },
      { name: "sample.log" },
    ].map((file, index) => ({ ...file, id: "local-file-" + index, conversationId: "chat", kind: "artifact", created: now }));
    const wideColumns = ["Project", "Description", "Star", "Maintainer", "Language simplified", "License", "Created at", "Updated at", "Source", "Type", "Version", "Project docs"];
    const wideTable = "| " + wideColumns.map((name) => chinese[name] ?? name).join(" | ") + " |";
    const markdown = [
      "**Production ready**",
      "- Markdown works",
      `| ${chinese["Project name"]} | ${chinese["Description"]} |\n| --- | ---: |\n| [yobo](https://github.com/loomx-ai/yobo) | **Bot ${chinese["Workspace"]}** \`a\\|b\` |`,
      wideTable + "\n" + wideColumns.map(() => "---").join(" | "),
      `~~${chinese["Old description"]}~~\n\n- [x] ${chinese["Done"]}\n- [ ] ${chinese["Todo"]}`,
      `${chinese["Source"]}[^source]\n\n[^source]: ${chinese["Project docs"]}`,
    ].join("\n\n");
    const snapshot = {
      sequence: 1, streams: {},
      runtimes: [{ engine: "codex", path: "/codex", version: "1", status: "ready", authenticated: true, authMode: "account" }],
      state: {
        routines: [], workItems: [], deliveries: [],
        environmentHold: "The database was restored. Check previous executions before resuming.",
        restoredQueue: { recoveryId: "restore-fixture", count: 1 },
        settings: { workdir: "/tmp", theme: "light", language: "en", codexPath: "", deepseekPath: "", qoderPath: "", defaultEngine: "codex" },
        bots: [
          { id: "bot", name: "Production Bot", role: "Helper", instructions: "", engine: "codex", model: "test-model", color: "blue" },
          { id: "peer", name: "Peer", role: "Helper", instructions: "", engine: "codex", model: "test-model", color: "purple" },
        ],
        conversations: [{ id: "chat", botId: "bot", workdir: "/tmp", created: now }],
        messages: [{ id: "reply", conversationId: "chat", role: "assistant", text: markdown, created: now, files: localFiles.map(({ id }) => id) }],
        runs: [], files: localFiles, tools: [], approvals: [],
      },
    };
    const remote = remoteWorkspaceFixture();
    const notification = notificationWorkspaceFixture();
    const secondHost = notificationWorkspaceFixture("e", "Second host", "/second-host", "f");
    const environmentChecks = [];
    const failures = [];
    const localEventStreams = new Set();
    const lanURL = "https://lan.yobo.test:8443";
    let sharedSettings;
    let nativeMode = false;
    const mime = { ".html": "text/html", ".js": "text/javascript", ".css": "text/css", ".json": "application/json", ".png": "image/png", ".svg": "image/svg+xml", ".woff2": "font/woff2", ".webmanifest": "application/manifest+json" };
    server = http.createServer((request, response) => {
      const url = new URL(request.url, "http://localhost");
      const json = (value) => { response.setHeader("Content-Type", "application/json"); response.end(JSON.stringify(value)); };
      if (remote.handle(request, response, url, json) || notification.handle(request, response, url, json) ||
          secondHost.handle(request, response, url, json)) return;
      if (url.pathname === "/v1/device-sync/group" && request.method === "GET") {
        return json({ ...remote.groupStatus(nativeMode), route: lanURL, enabled: !!sharedSettings });
      }
      if (url.pathname === "/v1/device-sync/group" && request.method === "POST") {
        let body = "";
        request.setEncoding("utf8");
        request.on("data", (chunk) => { body += chunk; });
        request.on("end", () => { sharedSettings = JSON.parse(body); json({ ...remote.groupStatus(nativeMode), route: lanURL, enabled: sharedSettings.enabled }); });
        return;
      }
      if (url.pathname === "/v1/session") return json({});
      if (url.pathname === "/v1/state") return json(snapshot);
      if (url.pathname === "/v1/files/local-file-0/preview") return json({ text: python, before: "pass" });
      if (url.pathname === "/v1/files/local-file-3/preview") return json({ text: "# File heading\n\nExample", before: "" });
      if (url.pathname === "/v1/environment/check" && request.method === "POST") {
        let body = "";
        request.setEncoding("utf8");
        request.on("data", (chunk) => { body += chunk; });
        request.on("end", () => {
          environmentChecks.push(JSON.parse(body));
          if (snapshot.state.restoredQueue?.recoveryId === "locked-source") {
            response.statusCode = 409;
            return json({ error: "migration_read_only" });
          }
          snapshot.state.environmentHold = "";
          delete snapshot.state.restoredQueue;
          snapshot.sequence++;
          json({ ok: true });
        });
        return;
      }
      if (url.pathname === "/v1/account") return json({ userId: "", email: "", signingIn: false });
      if (url.pathname.endsWith("/models")) return json([{ id: "test-model", label: "Test model" }]);
      if (url.pathname === "/v1/events") {
        response.writeHead(200, { "Content-Type": "text/event-stream" });
        response.write(": connected\n\n");
        localEventStreams.add(response);
        response.on("close", () => localEventStreams.delete(response));
        return;
      }
      const file = path.resolve(out, "." + (url.pathname === "/" ? "/index.html" : url.pathname));
      if (!file.startsWith(out + path.sep) || !fs.existsSync(file) || !fs.statSync(file).isFile()) {
        failures.push(`Unexpected request: ${url.pathname}`);
        response.writeHead(404).end();
        return;
      }
      const extension = path.extname(file);
      response.setHeader("Content-Type", mime[extension] || "application/octet-stream");
      response.end(fs.readFileSync(file));
    });
    await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve));
    await app.whenReady();
    const partition = path.basename(out);
    win = new BrowserWindow({ width: 1100, height: 800, show: false,
      webPreferences: { partition: partition + "-web", backgroundThrottling: false } });
    win.webContents.on("console-message", (event) => {
      if (event.level === "error") failures.push(event.message);
    });
    win.webContents.on("render-process-gone", (_event, details) => failures.push(`Renderer stopped: ${details.reason}`));
    await win.loadURL(`http://127.0.0.1:${server.address().port}`);
    const run = (script) => win.webContents.executeJavaScript(script).catch((cause) => {
      throw Error("Renderer script failed: " + script + "\n" + failures.join("\n"), { cause });
    });
    const waitFor = (predicate) => run(`new Promise((resolve,reject)=>{
      const start=Date.now();
      const check=()=>{if(${predicate})resolve();else if(Date.now()-start>3000)reject(Error('Timed out: '+${JSON.stringify(predicate)}));else setTimeout(check,20);};check();
    })`);
    await waitFor("document.querySelector('.message-content strong')?.textContent === 'Production ready' && document.querySelector('.model-pill')?.textContent.includes('Test model')");
    await run("document.querySelector('.connection-banner button').click()");
    await waitFor("document.querySelector('dialog[open] form')?.textContent.includes('Verified unstarted tasks will resume after this check. (1)')");
    const restoreCheckbox = await run(`(() => {
      const label = document.querySelector('dialog[open] .sync-toggle');
      return [getComputedStyle(label).display, label.querySelector('input').getBoundingClientRect().width];
    })()`);
    assert.deepEqual(restoreCheckbox, ["flex", 14]);
    await run("document.querySelector('dialog[open] .primary').click()");
    assert.deepEqual(environmentChecks, [], "resuming requires the owner's explicit check");
    await run("document.querySelector('dialog[open] input[type=checkbox]').click(); document.querySelector('dialog[open] .primary').click()");
    await waitFor("!document.querySelector('dialog[open], .connection-banner')");
    assert.deepEqual(environmentChecks, [{ confirmed: true, recoveryId: "restore-fixture" }]);
    assert.equal(await run("document.querySelector('.message-content li').textContent"), "Markdown works");
    assert.deepEqual(await run("[...document.querySelector('.message-content thead').querySelectorAll('th')].map(cell => cell.textContent)"), [chinese["Project name"], chinese["Description"]]);
    assert.equal(await run("document.querySelector('.message-content tbody td a')?.href"), "https://github.com/loomx-ai/yobo");
    assert.equal(await run("document.querySelector('.message-content td code').textContent"), "a|b");
    assert.equal(await run("getComputedStyle(document.querySelector('.message-content td:last-child')).textAlign"), "right");
    assert.equal(await run("document.querySelector('.message-content del').textContent"), chinese["Old description"]);
    assert.deepEqual(await run("[...document.querySelectorAll('.message-content input[type=checkbox]')].map(input => [input.checked, input.disabled])"), [[true, true], [false, true]]);
    assert.equal(await run(`(() => {
      const ref = document.querySelector('[data-footnote-ref]');
      const note = document.getElementById(ref.getAttribute('href').slice(1));
      const back = note.querySelector('[data-footnote-backref]');
      return note.textContent.includes('${chinese["Project docs"]}') && back.getAttribute('href') === '#' + ref.id;
    })()`), true);
    win.setSize(420, 800);
    await waitFor("innerWidth <= 420");
    const widths = await run(`(() => {
      const scroller = document.querySelectorAll('.message-table-scroll')[1];
      const transcript = document.querySelector('.transcript');
      scroller.scrollLeft = 100;
      return { tableOffset: scroller.scrollLeft, tableWidth: scroller.scrollWidth,
        tableViewport: scroller.clientWidth, transcriptWidth: transcript.scrollWidth,
        transcriptViewport: transcript.clientWidth };
    })()`);
    assert.ok(widths.tableOffset > 0 && widths.transcriptWidth === widths.transcriptViewport,
      "wide tables scroll inside the message: " + JSON.stringify(widths));
    assert.equal(await run(`(() => {
      const row = document.querySelector('#chat-message-reply [title="${settingsPath}"]');
      const directory = row.querySelector('.message-file-directory');
      const filename = row.querySelector('.message-file-name');
      return directory.scrollWidth > directory.clientWidth && filename.scrollWidth === filename.clientWidth;
    })()`), true, "the filename remains readable when a long directory is truncated");
    win.setSize(1100, 800);
    await waitFor("innerWidth > 420");
    const localRows = "[...document.querySelectorAll('#chat-message-reply .message-file-row')].map(row => row.textContent)";
    const localToggle = "document.querySelector('#chat-message-reply .message-file-disclosure')";
    const loadedFileSource = `performance.getEntriesByType('resource').some(entry => entry.name.endsWith(${JSON.stringify(fileSource.fileName)}))`;
    assert.equal(await run(loadedFileSource), false);
    assert.deepEqual(await run(localRows), ["tools/attachments/preview.py", settingsPath, "notes.txt"]);
    assert.equal(await run(`${localToggle}.textContent`), "Show 2 more files");
    await run("document.querySelector('#chat-message-reply [title=\"tools/attachments/preview.py\"]').click()");
    await waitFor("document.querySelector('.file-text .hljs-keyword')?.textContent === 'def'");
    assert.equal(await run(loadedFileSource), true);
    assert.deepEqual(await run("[...document.querySelectorAll('.file-text .file-line-number')].map(line => line.dataset.line)"), ["1", "2", "3", "4", "5"]);
    assert.equal(await run("document.querySelector('.file-text').textContent"), python.replaceAll("\r\n", "\n"));
    assert.equal(await run(`(() => {
      const selection = getSelection();
      selection.selectAllChildren(document.querySelector('.file-text code'));
      const selected = selection.toString();
      selection.removeAllRanges();
      return selected;
    })()`), python.replaceAll("\r\n", "\n"), "source selection excludes line numbers and preserves line breaks");
    assert.equal(await run("document.querySelector('.file-text img')"), null);
    assert.deepEqual(await run("[...document.querySelectorAll('.file-line .hljs-string')].map(token => token.textContent.trim()).slice(0, 2)"),
      ['"""A comment across', 'two lines."""']);
    await run("document.querySelector('.file-before summary').click()");
    await waitFor("document.querySelector('.file-before .file-text')?.textContent === 'pass'");
    await run("document.querySelector('.file-before summary').click()");
    await waitFor("!document.querySelector('.file-before .file-text')");
    if (process.env.YOBO_UI_SCREENSHOTS) {
      fs.mkdirSync(process.env.YOBO_UI_SCREENSHOTS, { recursive: true });
      const afterPaint = "new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)))";
      win.setSize(1500, 800);
      await waitFor("innerWidth > 1100 && document.querySelector('.details-panel').getBoundingClientRect().right <= innerWidth + 1");
      await run("document.querySelector('#chat-message-reply .message-files').scrollIntoView({block:'end', behavior:'instant'})");
      await run(afterPaint);
      fs.writeFileSync(path.join(process.env.YOBO_UI_SCREENSHOTS, "file-preview.png"), (await win.webContents.capturePage()).toPNG());
      await run("document.documentElement.dataset.theme = 'dark'");
      await run(afterPaint);
      fs.writeFileSync(path.join(process.env.YOBO_UI_SCREENSHOTS, "file-preview-dark.png"), (await win.webContents.capturePage()).toPNG());
      await run("document.documentElement.dataset.theme = 'light'");
      win.setSize(1100, 800);
      await waitFor("innerWidth <= 1100");
    }
    await run("document.querySelector('.details-panel [aria-label=\"Close details\"]').click()");
    await run(`${localToggle}.click()`);
    assert.deepEqual(await run(localRows), localFiles.map((file) => file.workspacePath ?? file.name));
    assert.equal(await run(`${localToggle}.getAttribute('aria-expanded')`), "true");
    await run("document.querySelector('#chat-message-reply [title=\"README.md\"]').click()");
    await waitFor("document.querySelector('.file-text .hljs-section')?.textContent === '# File heading'");
    await run("document.querySelector('.file-markdown-toggle').click()");
    await waitFor("document.querySelector('.file-document h1')?.textContent === 'File heading'");
    await run("document.querySelector('.details-panel [aria-label=\"Close details\"]').click()");
    await run(`${localToggle}.click()`);
    assert.equal((await run(localRows)).length, 3);
    await run("document.querySelector('.model-pill').click()");
    await waitFor("document.querySelector('.model-menu:popover-open') && [...document.querySelectorAll('.model-options [role=option]')].some(option => option.textContent === 'Test model' && !option.disabled)");
    assert.equal(await run("[...document.querySelectorAll('.model-options [role=option]')].some(option => option.textContent === 'Test model' && !option.disabled)"), true);
    await run("document.querySelector('.model-menu').hidePopover();document.querySelector('.profile-button').click()");
    await waitFor("document.querySelector('.profile-menu:popover-open')");
    await run("[...document.querySelectorAll('.profile-menu button')].find(button => button.textContent.trim() === 'Settings').click()");
    await waitFor("document.querySelector('#default-workdir')");
    assert.equal(await run("document.querySelector('.select-trigger[aria-label=Theme]').textContent"), "Light");
    await run("[...document.querySelectorAll('nav[aria-label=\"Settings categories\"] button')].find(button => button.textContent.trim() === 'Devices').click()");
    await waitFor("document.querySelector('.device-settings [role=switch]')");
    win.setSize(420, 750);
    await waitFor("innerWidth <= 420");
    assert.equal(await run("document.documentElement.scrollWidth <= document.documentElement.clientWidth"), true);
    assert.equal(await run("document.querySelector('.device-settings').textContent.includes('Production Bot')"), false);
    await run("document.querySelector('.device-settings [role=switch]').click()");
    await waitFor("document.querySelector('.device-settings [role=switch]:checked')");
    assert.deepEqual(sharedSettings, { enabled: true });
    win.setSize(1100, 800);
    await run("document.querySelector('[aria-label=\"Close settings\"]').click()");
    await waitFor("!document.querySelector('dialog[open]')");
    // Mention avatars use React's static markup renderer inside the editor.
    // Exercise that entry point as well as the normal client renderer.
    await run(`{
      const editor = document.querySelector('.mention-editor');
      editor.focus(); editor.textContent = '@';
      const range = document.createRange(); range.selectNodeContents(editor); range.collapse(false);
      const selection = window.getSelection(); selection.removeAllRanges(); selection.addRange(range);
      editor.dispatchEvent(new InputEvent('input', {bubbles:true, inputType:'insertText', data:'@'}));
    }`);
    await waitFor("document.querySelector('.bot-mention-menu [role=option]')");
    await run("document.querySelector('.bot-mention-menu [role=option]').click()");
    await waitFor("document.querySelector('.mention-editor [data-bot-id=peer] svg')");
    const backspace = async () => {
      await win.webContents.debugger.sendCommand("Input.dispatchKeyEvent", { type: "rawKeyDown", key: "Backspace", code: "Backspace", windowsVirtualKeyCode: 8 });
      await win.webContents.debugger.sendCommand("Input.dispatchKeyEvent", { type: "keyUp", key: "Backspace", code: "Backspace", windowsVirtualKeyCode: 8 });
    };
    win.webContents.debugger.attach("1.3");
    await backspace();
    await waitFor("!document.querySelector('.mention-editor [data-bot-id]') && document.querySelector('.mention-editor').dataset.empty === 'true'");
    await run("document.execCommand('undo')");
    await waitFor("document.querySelector('.mention-editor [data-bot-id=peer]')");
    // Backspace directly beside a token in the middle must leave its neighbors intact.
    await run(`{
      const editor = document.querySelector('.mention-editor');
      const token = editor.querySelector('[data-bot-id=peer]');
      const selection = window.getSelection();
      selection.collapse(editor, 0);
      document.execCommand('insertText', false, '${chinese["Please"]}');
      selection.collapse(editor, editor.childNodes.length);
      document.execCommand('insertText', false, '${chinese["Reply"]}');
      const range = document.createRange(); range.setStartAfter(token); range.collapse(true);
      selection.removeAllRanges(); selection.addRange(range);
    }`);
    await backspace();
    await waitFor(`!document.querySelector('.mention-editor [data-bot-id]') && document.querySelector('.mention-editor').textContent.trim().replace(/\\s+/g,' ') === '${chinese["Please"]} ${chinese["Reply"]}'`);
    for (const file of ["devices.html", "device-sync-sw.js", "device-sync.webmanifest"])
      assert.equal(fs.existsSync(path.join(out, file)), false, file);
    initialWindow = win;
    nativeMode = true;
    snapshot.state.environmentHold = "The database was restored. Check previous executions before resuming.";
    snapshot.state.restoredQueue = { recoveryId: "locked-source", count: 0 };
    const preload = path.resolve(__dirname, "../../preload.cjs");
    const delivered = [];
    const cleared = [];
    let notificationTarget;
    ipcMain.handle("yobo-menu-locale", () => undefined);
    ipcMain.handle("take-assistant-notification-click", () => undefined);
    ipcMain.handle("yobo-background-status", () => undefined);
    ipcMain.handle("clear-device-notifications", (_event, environment) => { cleared.push(environment); });
    ipcMain.handle("show-device-notification", (_event, target) => { delivered.push(target); return true; });
    ipcMain.handle("take-device-notification-click", () => {
      const target = notificationTarget;
      notificationTarget = undefined;
      return target;
    });
    win = new BrowserWindow({ width: 1100, height: 800, show: false, webPreferences: { preload, partition: partition + "-native", backgroundThrottling: false } });
    win.webContents.on("console-message", (event) => {
      if (event.level === "error") failures.push(event.message);
    });
    await win.loadURL(`http://127.0.0.1:${server.address().port}`);
    const office = '[aria-label="Shared Bot · Office"]';
    const studio = '[aria-label="Shared Bot · Studio"]';
    await waitFor(`document.querySelector(${JSON.stringify(office)}) && document.querySelector(${JSON.stringify(studio)})`);
    const studioRows = '.sidebar-machine[aria-label="Studio"] .machine-groups';
    const studioAssistant = studioRows + ' > .bot-row:first-child';
    assert.equal(await run(`document.querySelector(${JSON.stringify(studioAssistant)})?.getAttribute('aria-label')`),
      "Yobo · Assistant · Studio", "the cached identity of the host assistant takes precedence over pinned Bots and groups");
    assert.equal(await run(`document.querySelector(${JSON.stringify(studioRows + ' section[aria-label="Ungrouped"] .bot-row[aria-label="Yobo · Studio"]')})?.textContent`),
      "YoboOrdinary Bot", "an ordinary Bot named Yobo stays in its group");
    const remoteAvatarCentered = await run(`(() => {
      const avatar = document.querySelector(${JSON.stringify(office + ' .avatar-wrap')});
      const frame = avatar.getBoundingClientRect();
      const icon = avatar.querySelector('svg.bot-avatar').getBoundingClientRect();
      return Math.abs(icon.left - frame.left - (frame.width - icon.width) / 2) < 1 &&
        Math.abs(icon.top - frame.top - (frame.height - icon.height) / 2) < 1;
    })()`);
    assert.equal(remoteAvatarCentered, true);
    await waitFor(`document.querySelector('[aria-label="Second Page Bot · Office"]')`);
    assert.equal(await run(`document.querySelector('.sidebar-machine[aria-label="Office"] .machine-groups > :first-child')?.getAttribute('aria-label')`),
      "Yobo · Assistant · Office", "the explicit identity works independently of the legacy position and migration data");
    const waitForOfficeStream = async (scopes, after = 0) => {
      for (let i = 0; i < 100; i++) {
        if (remote.officeStreamCount() > after && remote.officeSubscriptions.at(-1)?.join("/") === scopes.join("/")) return;
        await new Promise((resolve) => setTimeout(resolve, 25));
      }
      assert.fail(`Office did not subscribe to ${scopes.join("/")}`);
    };
    await waitForOfficeStream(["", "office-session"]);
    for (let i = 0; i < 100 && !remote.officeOutboxEmpty(); i++) await new Promise((resolve) => setTimeout(resolve, 25));
    assert.ok(remote.officeOutboxEmpty(), "Office drains its outbox before any remote conversation is selected");
    assert.deepEqual(remote.receiptLookups, ["d".repeat(32)]);
    assert.deepEqual(remote.messageCommands.filter(({ environmentId }) => environmentId === remote.office).map(({ commandId }) => commandId), ["e".repeat(32)]);
    assert.equal(remote.idleOutboxReads(), 0, "queue repair recovers the legacy command without rescanning repaired idle Bot queues");
    const idleReads = remote.readCounts();
    for (let i = 0; i < 100 && remote.readCounts().roster === idleReads.roster; i++)
      await new Promise((resolve) => setTimeout(resolve, 50));
    const activeReads = remote.readCounts();
    assert.ok(activeReads.roster > idleReads.roster, "the roster polling interval elapsed");
    assert.equal(activeReads.snapshots, idleReads.snapshots, "idle subscriptions do not refetch shell or conversation snapshots");
    const beforeReconnect = remote.readCounts();
    for (const abrupt of [false, true]) {
      const nextSequence = remote.disconnectOffice(abrupt);
      for (let i = 0; i < 160 && !remote.officeResumedAt(nextSequence); i++)
        await new Promise((resolve) => setTimeout(resolve, 25));
      assert.ok(remote.officeResumedAt(nextSequence), `Office resumed at ${nextSequence} after ${abrupt ? "a network error" : "end of stream"}`);
      assert.equal(remote.readCounts().snapshots, beforeReconnect.snapshots, "resuming the stream preserves all snapshots");
    }
    const healthyStreams = remote.officeStreamCount();
    const healthyRoster = remote.readCounts().roster;
    await run(`Object.defineProperty(document, 'hidden', { configurable: true, value: false });
      document.dispatchEvent(new Event('visibilitychange'));
      delete document.hidden;
      window.dispatchEvent(new Event('online'));`);
    win.webContents.send("system-resume");
    for (let i = 0; i < 100 && remote.readCounts().roster === healthyRoster; i++)
      await new Promise((resolve) => setTimeout(resolve, 25));
    assert.ok(remote.readCounts().roster > healthyRoster, "the roster continued polling");
    assert.equal(remote.officeStreamCount(), healthyStreams, "foreground, online and resume events preserve a healthy stream");
    assert.ok(remote.officeUsesCursors(25, 23));
    assert.equal(remote.readCounts().snapshots, beforeReconnect.snapshots);
    const heldProbe = remote.holdNextOfficeRead("/descriptor");
    const beforeHeldProbe = remote.officeStreamCount();
    try {
      remote.disconnectOffice(false, false);
      await heldProbe.started;
      win.webContents.send("system-resume");
      for (let i = 0; i < 120 && remote.officeStreamCount() === beforeHeldProbe; i++)
        await new Promise((resolve) => setTimeout(resolve, 25));
      assert.equal(remote.officeStreamCount(), beforeHeldProbe + 1, "resume replaces a stalled route probe before its timeout");
      assert.ok(remote.officeUsesCursors(25, 23));
      assert.equal(remote.readCounts().snapshots, beforeReconnect.snapshots);
    } finally {
      heldProbe.release();
    }
    const scope = `cache/peer-fixture/${remote.office}/`;
    await run(`new Promise((locked) => {
      window.originalResumeTimeout = window.setTimeout;
      window.setTimeout = (callback, delay, ...args) =>
        window.originalResumeTimeout(callback, delay >= 600 ? 15000 : delay, ...args);
      window.stopResumeTest = window.desktop.onSystemResume(() => {
        window.dispatchEvent(new Event('online'));
        window.resumeTestReceived = true;
      });
      void navigator.locks.request(${JSON.stringify(scope)}, () => new Promise((release) => {
        window.releaseOfficeCache = release;
        locked();
      }));
    })`);
    const beforeBlockedResume = remote.officeStreamCount();
    remote.disconnectOffice(false, false);
    const cacheCheckPending = `navigator.locks.query().then(({ pending }) => pending.some(({ name }) => name === ${JSON.stringify(scope)}))`;
    for (let i = 0; i < 100 && !(await run(cacheCheckPending)); i++)
      await new Promise((resolve) => setTimeout(resolve, 25));
    assert.ok(await run(cacheCheckPending), "the disconnected stream is waiting for the cache check");
    win.webContents.send("system-resume");
    await waitFor("window.resumeTestReceived === true");
    await run("window.releaseOfficeCache(); window.stopResumeTest(); void 0");
    for (let i = 0; i < 160 && remote.officeStreamCount() === beforeBlockedResume; i++)
      await new Promise((resolve) => setTimeout(resolve, 25));
    await run("window.setTimeout = window.originalResumeTimeout; void 0");
    assert.equal(remote.officeStreamCount(), beforeBlockedResume + 1, "resume before backoff survives the cache check and combines with the online event");
    assert.ok(remote.officeUsesCursors(25, 23));
    assert.equal(remote.readCounts().snapshots, beforeReconnect.snapshots);
    const heldPage = remote.holdNextOfficeRead("/shell?after=remote-bot");
    const beforeHeldPage = remote.officeStreamCount();
    const beforeShellReset = remote.readCounts().snapshots;
    try {
      remote.resetOfficeScope("");
      await heldPage.started;
      await run("window.dispatchEvent(new Event('online'))");
      for (let i = 0; i < 120 && remote.officeStreamCount() === beforeHeldPage; i++)
        await new Promise((resolve) => setTimeout(resolve, 25));
      assert.equal(remote.officeStreamCount(), beforeHeldPage + 1, "a network change replaces a stalled shell page request");
      assert.ok(heldPage.aborted(), "the renderer cancelled the stale shell page at the HTTP boundary");
      assert.ok(remote.officeUsesCursors(25, 23), "the shell reset preserves the background detail cursor");
      assert.equal(remote.readCounts().snapshots, beforeShellReset + 4, "only the two shell page sequences are read");
    } finally {
      heldPage.release();
    }
    const resetReads = remote.readCounts().snapshots;
    const beforeReset = remote.officeStreamCount();
    remote.resetOfficeScope("office-session");
    for (let attempt = 0; attempt < 160 && !remote.officeUsesCursors(25, 25); attempt++)
      await new Promise((resolve) => setTimeout(resolve, 25));
    assert.ok(remote.officeStreamCount() > beforeReset, "an expired detail reopens the shared stream");
    assert.equal(remote.readCounts().snapshots, resetReads + 1, "a replay reset reloads only the expired detail");
    assert.ok(remote.officeUsesCursors(25, 25), "the renewed detail resumes alongside the retained shell cursor");
    await remote.finishOffice();
    await waitForOfficeStream([""]);
    for (let i = 0; i < 100 && !remote.terminalDetailCached(); i++)
      await new Promise((resolve) => setTimeout(resolve, 25));
    assert.equal(remote.terminalDetailCached(), true, "the retired background scope caches its final reply");
    assert.equal(remote.readCounts().snapshots, resetReads + 2,
      "retiring a background scope fetches its final detail without reloading the shell or other scopes");
    const secondOffice = '[aria-label="Second Page Bot · Office"]';
    const selectOffice = (selector) => run(`document.querySelector(${JSON.stringify(selector)}).click()`);
    const officeText = (text) => `document.querySelector('.desktop-sync article')?.textContent.includes(${JSON.stringify(text)})`;
    const officeBanner = "document.querySelector('.desktop-sync .connection-banner')";
    await run("document.querySelector('.connection-banner button').click()");
    await waitFor("document.querySelector('dialog[open] .sync-recovery-form')");
    await run("document.querySelector('dialog[open] input[type=checkbox]').click(); document.querySelector('dialog[open] .primary').click()");
    await waitFor("document.querySelector('.error-toast')?.textContent.includes('ownership is being verified')");
    await run("document.querySelector('dialog[open] [aria-label=Close]').click()");
    await waitFor("!document.querySelector('dialog[open]')");
    await selectOffice(office);
    await waitFor(officeText("Final in Office"));
    assert.equal(await run("document.querySelector('.error-toast')?.textContent ?? ''"), "",
      "a local ownership error must not follow the user into a remote conversation");
    snapshot.state.environmentHold = "";
    delete snapshot.state.restoredQueue;
    snapshot.sequence++;
    for (const stream of localEventStreams) stream.write(`data: ${snapshot.sequence}\n\n`);
    await waitForOfficeStream(["", "office-session"]);
    const studioGroup = `document.querySelector(${JSON.stringify(studioRows + ' .group-label[aria-label="Weekly"]')})`;
    await waitFor(studioGroup);
    await run(`${studioGroup}.dispatchEvent(new MouseEvent('contextmenu', { bubbles: true }))`);
    const blockedRename = "document.querySelector('.sidebar-menu:popover-open [aria-keyshortcuts=F2][aria-disabled=true]')";
    await waitFor(`${blockedRename}?.textContent.includes('Update Yobo on Studio')`);
    await run(`${blockedRename}.click()`);
    assert.equal(await run("!!document.querySelector('.group-name-editor')"), false);
    await run("document.querySelector('.sidebar-menu').hidePopover()");
    await waitFor("!document.querySelector('.sidebar-menu')");
    await run(`document.querySelector(${JSON.stringify(office)}).dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, clientX: 200, clientY: 150 }))`);
    const moveOption = "document.querySelector('.sidebar-menu:popover-open [aria-label=\"Move to\"]')";
    await waitFor(moveOption);
    assert.deepEqual(await run(`(() => {
      const move = ${moveOption};
      return [move.getAttribute('aria-disabled'), document.getElementById(move.getAttribute('aria-describedby'))?.textContent];
    })()`), ["true", "Update Yobo on Office"], "an older peer's grouping hint names the device that needs updating");
    const officeDelete = "document.querySelector('.sidebar-menu:popover-open [aria-label=Delete]')";
    await waitFor(`(${officeDelete})?.textContent.includes('Update Yobo on Office')`);
    assert.equal(await run(`(${officeDelete}).getAttribute('aria-disabled')`), "true");
    await run("document.querySelector('.sidebar-menu').hidePopover()");
    await waitFor("!document.querySelector('.sidebar-menu')");
    remote.upgradeOfficeDeletion();
    await run(`document.querySelector(${JSON.stringify(office)}).dispatchEvent(new MouseEvent('contextmenu', { bubbles: true }))`);
    await waitFor(`(${officeDelete})?.getAttribute('aria-disabled') === 'false'`);
    await run(`(${officeDelete}).click()`);
    await waitFor("document.querySelector('dialog[open] .sidebar-dialog')?.textContent.includes('This Bot will be deleted from Office')");
    await run("document.querySelector('.sidebar-dialog button.secondary').click()");
    await waitFor("!document.querySelector('.sidebar-dialog')");
    await run(`{
      window.officeSwitchBanners = 0;
      window.observeOfficeBanners = new MutationObserver((records) => {
        for (const node of records.flatMap((record) => [...record.addedNodes])) {
          if (node.matches?.('.connection-banner') || node.querySelector?.('.connection-banner')) window.officeSwitchBanners++;
        }
      });
      window.observeOfficeBanners.observe(document.querySelector('.desktop-sync'), { childList: true, subtree: true });
    }`);
    const coldRead = remote.holdNextOfficeRead("/conversations/office-second-page", remote.secondOfficeDetail());
    const coldReads = remote.officeReads.length;
    try {
      await selectOffice(secondOffice);
      await coldRead.started;
      await waitFor("document.querySelector('.desktop-sync .sync-empty')?.textContent === 'Loading…'");
      assert.equal(await run(officeBanner), null);
      assert.deepEqual(remote.officeReads.slice(coldReads), ["/conversations/office-second-page"]);
    } finally {
      coldRead.release();
    }
    await waitFor(officeText("Second Office history"));
    await waitForOfficeStream(["", "office-second-page"]);
    const savedHistory = remote.holdOfficeSavedHistory();
    const warmRead = remote.holdNextOfficeRead("/conversations/office-session");
    const warmReads = remote.officeReads.length;
    try {
      await selectOffice(office);
      await warmRead.started;
      await waitFor(officeText("Final in Office"));
      await waitFor("document.querySelector('.desktop-sync .model-pill span')?.textContent === 'Office Test Model'");
      assert.equal(savedHistory.reads(), 0, "an online switch uses the recent cache without loading the saved transcript");
      assert.equal(await run(officeBanner), null);
      assert.deepEqual(remote.officeReads.slice(warmReads), ["/conversations/office-session"]);
      const beforeReturn = remote.officeStreamCount();
      await selectOffice(secondOffice);
      await waitFor(officeText("Second Office history"));
      await waitForOfficeStream(["", "office-second-page"], beforeReturn);
      assert.deepEqual(remote.officeSubscriptions.at(-1), ["", "office-second-page"]);
      assert.equal(warmRead.aborted(), true, "switching back cancels the superseded HTTPS detail request");
      assert.deepEqual(remote.officeReads.slice(warmReads), ["/conversations/office-session", "/conversations/office-second-page"]);
    } finally {
      savedHistory.release();
      warmRead.release();
    }
    const selectedResetReads = remote.officeReads.length;
    const beforeSelectedReset = remote.officeStreamCount();
    remote.resetOfficeScope("office-second-page");
    await waitForOfficeStream(["", "office-second-page"], beforeSelectedReset);
    assert.deepEqual(remote.officeReads.slice(selectedResetReads), ["/conversations/office-second-page"]);
    assert.equal(await run("window.observeOfficeBanners.disconnect(); window.officeSwitchBanners"), 0);
    const beforeOfficeOutage = remote.officeReads.length;
    const reconnectProbe = remote.holdNextOfficeRead("/descriptor");
    try {
      remote.disconnectOffice(true, false);
      await waitFor(officeBanner);
      await reconnectProbe.started;
      assert.ok(await run(officeText("Second Office history")), "real disconnection keeps existing history visible");
      assert.equal(await run(`!!${officeBanner}`), true);
      await run("window.dispatchEvent(new Event('online'))");
      await waitFor(`!${officeBanner}`);
      assert.deepEqual(remote.officeReads.slice(beforeOfficeOutage), ["/descriptor", "/descriptor"]);
      assert.deepEqual(remote.officeSubscriptions.at(-1), ["", "office-second-page"]);
    } finally {
      reconnectProbe.release();
    }
    await run(`document.querySelector(${JSON.stringify(studio)}).click()`);
    await waitFor("document.querySelector('.desktop-sync article')?.textContent.includes('Latest in Studio')");
    const automaticQuestionButtons = "#chat-message-automatic-question .question-card button";
    await waitFor(`document.querySelector('${automaticQuestionButtons}:not(:disabled)')`);
    assert.deepEqual(await run(`[...document.querySelectorAll('${automaticQuestionButtons}')].map(button => button.disabled)`), [false, false]);
    await run(`document.querySelector('${automaticQuestionButtons}').click()`);
    for (let i = 0; i < 80 && !remote.answerCommands.length; i++) await new Promise((resolve) => setTimeout(resolve, 25));
    assert.deepEqual(remote.answerCommands.map(({ target, payload }) => ({ target, ...payload })), [{
      target: "automatic-work", questionId: "automatic-question", text: "Approve once and reply",
    }]);
    await waitFor(`document.querySelector('${automaticQuestionButtons}:not(:disabled)')`);
    assert.equal(await run("!!document.querySelector('.desktop-sync .answer-target')"), false);
    await run(`document.querySelectorAll('${automaticQuestionButtons}')[1].click()`);
    await waitFor("document.querySelector('.desktop-sync .answer-target')");
    await run("document.querySelector('.desktop-sync .answer-target button').click()");
    await waitFor("!document.querySelector('.desktop-sync .answer-target')");
    const remoteToggle = "document.querySelector('[data-message-id=studio-gallery] .message-file-disclosure')";
    assert.equal(await run(`${remoteToggle}.textContent`), "Show 1 more file");
    assert.equal(await run("document.querySelector('[data-message-id=studio-gallery] [title=\"config/sample.yml\"]')"), null);
    await run(`${remoteToggle}.click()`);
    await run(`document.querySelector('[data-message-id=studio-gallery] [title="config/sample.yml"]').click()`);
    await waitFor("document.querySelector('.details-body .file-text .hljs-attr')?.textContent === 'ready:'");
    await run("document.querySelector('.details-body [aria-label=\"Bot details\"]').click()");
    await run(`${remoteToggle}.click(); document.querySelector('[data-message-id=studio-gallery] [title="notes.txt"]').click()`);
    await waitFor("document.querySelector('.details-body .file-text')?.textContent === 'notes'");
    assert.equal(await run("document.querySelector('.details-body .file-line-number')?.dataset.line"), "1");
    await run("document.querySelector('.details-body [aria-label=\"Bot details\"]').click()");
    remote.setStudioExecutionPaused(true);
    await waitFor("document.querySelector('.connection-banner')?.textContent.includes('Review the environment on Studio.')");
    assert.equal(await run(`document.querySelector('${automaticQuestionButtons}').disabled`), true);
    remote.setStudioExecutionPaused(false);
    await waitFor(`document.querySelector('${automaticQuestionButtons}:not(:disabled)')`);
    await run(`{
      const field = document.querySelector('#sync-draft');
      field.textContent = '';
      field.dispatchEvent(new Event('input', { bubbles: true }));
    }`);
    const remoteComposer = await run(`(() => {
      const composer = document.querySelector('.desktop-sync .composer');
      const attachment = composer.querySelector('.composer-add');
      return [getComputedStyle(composer).borderTopLeftRadius, getComputedStyle(composer.querySelector('[role=textbox]')).borderTopWidth,
        attachment.matches('button.icon-button') && composer.querySelector('input[type=file]').hidden];
    })()`);
    assert.deepEqual(remoteComposer, ["25px", "0px", true]);
    await waitFor("document.querySelector('#sync-draft')?.isContentEditable");
    const galleryImage = "dialog[open] .image-attachment-viewer img";
    const expectImage = (name) => waitFor(`document.querySelector('${galleryImage}')?.alt === '${name}' && document.querySelector('${galleryImage}').naturalWidth > 0`);
    const galleryKey = (keyCode) => {
      win.webContents.sendInputEvent({ type: "keyDown", keyCode });
      win.webContents.sendInputEvent({ type: "keyUp", keyCode });
    };
    await run(`(async () => {
      const input = document.querySelector('.desktop-sync .composer input[type=file]');
      const canvas = document.createElement('canvas');
      const image = await new Promise(resolve => canvas.toBlob(resolve));
      const picked = new DataTransfer();
      picked.items.add(new File([image], 'picked.png', { type: 'image/png' }));
      picked.items.add(new File(['notes'], 'notes.txt', { type: 'text/plain' }));
      input.files = picked.files;
      input.dispatchEvent(new Event('change', { bubbles: true }));
      const pasted = new DataTransfer();
      pasted.items.add(new File([image], 'pasted.png', { type: 'image/png' }));
      document.querySelector('#sync-draft').dispatchEvent(new ClipboardEvent('paste', { bubbles: true, cancelable: true, clipboardData: pasted }));
    })()`);
    await waitFor("[...document.querySelectorAll('.desktop-sync .attachments img')].map(img => img.alt).join(',') === 'picked.png,pasted.png'");
    await run("document.querySelector('.attachments [aria-label=\"Open pasted.png\"]').click()");
    await expectImage("pasted.png");
    assert.equal(await run("document.querySelector('.image-gallery-count').textContent"), "2 / 2");
    galleryKey("Left");
    await expectImage("picked.png");
    galleryKey("Escape");
    await waitFor("!document.querySelector('dialog[open]')");
    for (const name of ["picked.png", "notes.txt", "pasted.png"]) {
      const remove = `document.querySelector('.attachments [aria-label="Remove ${name}"]')`;
      await run(`${remove}.click()`);
      await waitFor(`!${remove}`);
    }
    await waitFor("!document.querySelector('.desktop-sync .attachments')");

    const studioFiles = "[data-message-id=studio-gallery] .message-files";
    const inlinePreview = (name) => `document.querySelector('${studioFiles} .image-attachment-preview[aria-label="Open ${name}"]')`;
    const revealInlineImage = (name) => waitFor(`(() => {
      const button = ${inlinePreview(name)};
      if (!button) return false;
      const rect = button.getBoundingClientRect();
      const viewport = button.closest(".transcript").getBoundingClientRect();
      if (rect.top < viewport.top || rect.bottom > viewport.bottom) {
        button.scrollIntoView({ block: "center", behavior: "instant" });
        return false;
      }
      return button.querySelector("img")?.naturalWidth === 320;
    })()`);
    for (const name of ["before.svg", "after.svg"]) await revealInlineImage(name);
    const thumbnail = `${inlinePreview("before.svg")}.querySelector("img")`;
    assert.deepEqual(await run(`(() => {
      const img = ${thumbnail};
      const { width, height } = img.getBoundingClientRect();
      return [width, height, getComputedStyle(img).objectFit, img.closest(".message-body") !== null];
    })()`), [320, 180, "contain", true], "the viewport displays the original aspect ratio inside the message bubble");
    if (process.env.YOBO_UI_SCREENSHOTS) {
      fs.mkdirSync(process.env.YOBO_UI_SCREENSHOTS, { recursive: true });
      fs.writeFileSync(path.join(process.env.YOBO_UI_SCREENSHOTS, "paired-message-images.png"), (await win.webContents.capturePage()).toPNG());
    }
    const thumbnailUrl = await run(`${thumbnail}.src`);
    assert.deepEqual(remote.studioImageReads, ["studio-before"]);
    await run(`${thumbnail}.closest('button').click()`);
    await expectImage("before.svg");
    assert.equal(await run(`document.querySelector('${galleryImage}').src`), thumbnailUrl, "opening an inline image reuses its loaded data");
    assert.equal(await run("document.querySelector('.image-gallery-count').textContent"), "1 / 2");
    await run("document.querySelector('dialog[open] [aria-label=\"Next image\"]').click()");
    await expectImage("after.svg");
    assert.deepEqual(remote.studioImageReads, ["studio-before"], "saved image bytes are reused");
    const downloadedImage = new Promise((resolve, reject) => {
      const timer = setTimeout(() => reject(Error("Image did not download")), 3000);
      win.webContents.session.once("will-download", (event, item) => {
        clearTimeout(timer);
        resolve(item.getFilename());
        event.preventDefault();
      });
    });
    await run("document.querySelector('dialog[open] [aria-label=\"Download attachment\"]').click()");
    assert.equal(await downloadedImage, "after.svg");
    galleryKey("Escape");
    await waitFor("!document.querySelector('dialog[open]')");

    await run(`new Promise((locked) => {
      void navigator.locks.request(${JSON.stringify(`cache/peer-fixture/${remote.studio}/`)}, () => new Promise((release) => {
        window.releaseDraftCache = release;
        locked();
      }));
    })`);
    const draftWritesBefore = remote.studioDraftWrites.length;
    try {
      assert.deepEqual(await run(`(async () => {
        const field = document.querySelector('#sync-draft');
        for (const text of ['a', 'ab', 'abc']) {
          field.textContent = text;
          field.dispatchEvent(new Event('input', { bubbles: true }));
          await new Promise(requestAnimationFrame);
        }
        return [field.textContent, field.dataset.empty];
      })()`), ["abc", "false"]);
      await run(`{
        const input = document.querySelector('.desktop-sync .composer input[type=file]');
        const transfer = new DataTransfer();
        transfer.items.add(new File(['draft attachment'], 'draft.txt', { type: 'text/plain' }));
        input.files = transfer.files;
        input.dispatchEvent(new Event('change', { bubbles: true }));
      }`);
      await waitFor("document.querySelector('.desktop-sync .attachments')?.textContent.includes('draft.txt')");
      await selectOffice(office);
      await waitFor(officeText("Final in Office"));
    } finally {
      await run("window.releaseDraftCache()");
    }
    for (let i = 0; i < 100 && remote.studioDraft() !== "abc"; i++) await new Promise((resolve) => setTimeout(resolve, 25));
    assert.equal(remote.studioDraft(), "abc");
    assert.deepEqual(remote.studioDraftWrites.slice(draftWritesBefore), ["abc"], "the remote draft only persists the latest queued input");
    await run(`document.querySelector(${JSON.stringify(studio)}).click()`);
    await waitFor("document.querySelector('#sync-draft')?.isContentEditable && document.querySelector('#sync-draft').textContent === 'abc'");
    assert.ok(await run("document.querySelector('.desktop-sync .attachments')?.textContent.includes('draft.txt')"));
    await run(`{
      document.querySelector('.desktop-sync .attachments button').click();
      const field = document.querySelector('#sync-draft');
      field.textContent = '';
      field.dispatchEvent(new Event('input', { bubbles: true }));
    }`);
    await revealInlineImage("before.svg");
    const activeThumbnailUrl = await run(`${thumbnail}.src`);
    const readsBeforeReply = remote.studioImageReads.length;
    await remote.publishStudioProgress();
    await waitFor("document.querySelector('.desktop-sync .reply-feedback')?.textContent === 'Started'");
    assert.ok(await run("document.querySelector('.desktop-sync .reply-feedback .bot-avatar[data-activity=thinking]')"));
    for (const [phase, label] of [["worker", "Processing work"], ["summarizing", "Summarizing results"]]) {
      remote.commitStudioRunPhase(phase);
      await waitFor(`document.querySelector('.desktop-sync .reply-feedback')?.textContent === '${label}'`);
      await run("new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)))");
      assert.equal(await run(`${thumbnail}?.src`), activeThumbnailUrl, "reply commits keep the displayed thumbnail");
    }
    assert.equal(remote.studioImageReads.length, readsBeforeReply, "reply commits do not reload unchanged attachments");
    await remote.publishStudioProgress([{ kind: "read", status: "running" }]);
    await waitFor("document.querySelector('.desktop-sync .reply-feedback')?.textContent === 'Reading files'");
    await remote.publishStudioNote();
    await waitFor("document.querySelector('.desktop-sync .chat-progress-dock .reply-feedback')?.textContent === 'Found the record. Checking its details.'");
    const progressRows = "[...document.querySelectorAll('.desktop-sync .reply-feedback')].map(row => row.textContent)";
    await remote.publishStudioParentAndWorker();
    await waitFor(`${progressRows}.includes('Checking the account before starting work.')`);
    assert.deepEqual(await run(progressRows), ["Checking the account before starting work."]);
    const stopVersion = "a".repeat(64);
    remote.setStudioExecutionPaused(false, {
      stopVersion, editMessageId: "studio-user", editBlocked: true, progressRunId: "studio-run",
      progress: { "studio-run": { status: "waiting_approval" }, "studio-worker": { status: "running", nested: true, worker: true } },
    });
    await waitFor(`${progressRows}.join() === 'Awaiting confirmation'`);
    assert.ok(await run("document.querySelector('[data-message-id=studio-user] [aria-label=\"Edit message\"]')?.disabled"));
    await run("document.querySelector('.desktop-sync .send-button .lucide-pause').closest('button').click()");
    for (let i = 0; i < 100 && !remote.stopCommands.length; i++) await new Promise((resolve) => setTimeout(resolve, 25));
    assert.deepEqual(remote.stopCommands.map(({ type, target, payload }) => ({ type, target, payload })),
      [{ type: "conversation.stop", target: "studio-session", payload: { version: stopVersion } }]);
    remote.setStudioExecutionPaused(false);
    remote.commitStudioRunPhase("router");
    await remote.publishStudioWorkerReading();
    await waitFor(`${progressRows}.join() === 'Processing work'`);
    await remote.publishStudioWorkerReading("running", [{ kind: "note", status: "reported", target: "Checking the deployment." }]);
    await waitFor(`${progressRows}.includes('Checking the deployment.')`);
    assert.deepEqual(await run(progressRows), ["Checking the deployment."]);
    await remote.publishStudioWorkerOnly();
    await waitFor(`${progressRows}.join() === 'Processing work'`);
    await remote.publishStudioLive();
    await waitFor("[...document.querySelectorAll('.desktop-sync article p')].some((row) => row.textContent === 'Live in Studio 🌙')");
    assert.equal(await run("!!document.querySelector('.desktop-sync .reply-feedback')"), false);
    assert.ok(await run("!!document.querySelector('.desktop-sync .message[aria-busy=true] > .bot-avatar')"));
    await waitFor("!document.querySelector('.desktop-sync .sync-queued-message button')");
    const studioTranscript = await run("[...document.querySelectorAll('.desktop-sync .transcript article p')].map((row) => row.textContent)");
    assert.ok(studioTranscript.includes("Live in Studio 🌙") &&
      studioTranscript.indexOf("Live in Studio 🌙") < studioTranscript.indexOf("Original Studio message"),
      "the live reply appears before the following message");
    const studioCommands = () => remote.messageCommands.filter(({ environmentId }) => environmentId === remote.studio);
    for (let i = 0; i < 100 && !remote.studioOutboxEmpty(); i++) await new Promise((resolve) => setTimeout(resolve, 25));
    assert.ok(remote.studioOutboxEmpty(), "all ordinary messages send automatically");
    remote.includeStudioRunInDetail();
    assert.deepEqual(studioCommands().map(({ commandId, payload }) => [commandId, payload.runId, payload.attemptEpoch]),
      ["f", "1", "2"].map((id) => [id.repeat(32), undefined, undefined]));
    assert.equal(remote.studioOldOutbox().blocked, "data_epoch_changed");
    assert.equal(remote.studioOldOutbox().command.payload.text, "Needs host reconciliation");
    await run("document.querySelector('[data-message-id=studio-user] button[aria-label=\"Edit message\"]').click()");
    await waitFor("document.querySelector('#sync-draft')?.textContent === 'Original Studio message'");
    await run(`{
      const field = document.querySelector('#sync-draft');
      field.textContent = 'My retained edit';
      field.dispatchEvent(new Event('input', { bubbles: true }));
    }`);
    await run("document.querySelector('#sync-draft').closest('form').requestSubmit()");
    await waitFor("document.querySelector('.error-toast')?.textContent.includes('Your edit is still in the draft')");
    assert.equal(await run("document.querySelector('#sync-draft').textContent"), "My retained edit");
    assert.deepEqual(remote.editCommands.map(({ payload }) => payload), [{ text: "My retained edit", workspaceRef: "office-workspace",
      executionRevision: 2, editMessageId: "studio-user", messageVersion: "a".repeat(64), tailVersion: "b".repeat(64) }]);
    remote.setStudioEdit(3, "harness");
    await run("document.querySelector('#sync-draft').closest('form').requestSubmit()");
    await waitFor("document.querySelector('.error-toast')?.textContent.includes('Switch back to Codex to edit this message.')");
    await run("document.querySelector('[data-message-id=studio-user] button[aria-label=\"Edit message\"]').click()");
    assert.equal(await run("document.querySelector('#sync-draft').textContent"), "My retained edit");
    remote.setStudioEdit(4, "accept", "c");
    await run("document.querySelector('#sync-draft').closest('form').requestSubmit()");
    await waitFor("document.querySelector('.error-toast')?.textContent.includes('Your edit is still in the draft')");
    assert.equal(remote.editCommands.length, 2, "a changed tail prevents submission of the retained edit");
    assert.equal(await run("document.querySelector('#sync-draft').textContent"), "My retained edit");
    // Return the fixture to the original conversation to verify the successful retry independently.
    remote.setStudioEdit(4, "accept");
    await run("document.querySelector('#sync-draft').closest('form').requestSubmit()");
    await waitFor("document.querySelector('#sync-draft')?.textContent === ''");
    assert.deepEqual(remote.editCommands.map(({ payload }) => payload.executionRevision), [2, 2, 4]);
    assert.equal(remote.editCommands[2].payload.text, "My retained edit");
    remote.setStudioEdit(2, "conflict");
    remote.seedLegacyPendingMessages();
    await run("window.dispatchEvent(new CustomEvent('yobo:device-outbox', { detail: { partition: 'peer-fixture/" + remote.studio + "' } }))");
    await waitFor("[...document.querySelectorAll('.desktop-sync article')].some((row) => row.textContent.includes('Withdraw failed message') && row.querySelector('button'))");
    const queuedButton = (text, label) => `[...[...document.querySelectorAll('.desktop-sync article')].find((row) => row.textContent.includes(${JSON.stringify(text)})).querySelectorAll('button')]` +
      `.find((button) => button.textContent === ${JSON.stringify(label)}).click()`;
    await waitFor("![...document.querySelectorAll('.desktop-sync .sync-queued-message')].some((row) => row.textContent.includes('Resume previous message'))");
    await run(queuedButton("Withdraw failed message", "Withdraw queued message"));
    await waitFor("![...document.querySelectorAll('.desktop-sync article')].some((row) => row.textContent.includes('Withdraw failed message'))");
    assert.deepEqual(remote.cancelledQueue, ["5".repeat(32)]);
    const recovered = studioCommands().slice(3);
    assert.equal(recovered.length, 1);
    assert.equal(recovered[0].commandId, "4".repeat(32));
    assert.deepEqual(recovered[0].payload, { text: "Resume previous message", workspaceRef: "office-workspace", executionRevision: 1,
      files: ["copied-file"] });
    assert.equal(remote.uploadedAttachment()?.toString(), "attachment bytes");
    const input = (selector, text) => `{
      const field = document.querySelector(${JSON.stringify(selector)});
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value').set.call(field, ${JSON.stringify(text)});
      field.dispatchEvent(new Event('input', { bubbles: true }));
    }`;
    const studioSearch = remote.holdStudioSearch();
    await run(`document.querySelector('button[aria-label="Search Bots"]').click()`);
    try {
      await run(input('input[aria-label="Search Bots"]', 'frozen report'));
      await studioSearch.started;
      await waitFor("document.querySelector('.remote-history-results button')?.textContent.includes('Frozen report')");
    } finally {
      studioSearch.release();
    }
    await run("document.querySelector('.remote-history-results button').click()");
    await waitFor("document.querySelector('.desktop-sync .sync-focused article')?.textContent.includes('Frozen report')");
    const startCreateBot = `document.querySelector('.sidebar [aria-label="Add"]').click(); document.querySelector('.sidebar-add-menu:popover-open [aria-label="Create Bot"]').click()`;
    await run(`document.querySelector('button[aria-label="Close search"]').click(); ${startCreateBot}`);
    const chooseOffice = async () => {
      const owner = "dialog[open] button[aria-label='Owning device']";
      await waitFor(`document.querySelector(${JSON.stringify(owner)})?.textContent.trim() === 'This device'`);
      await run(`document.querySelector(${JSON.stringify(owner)}).click()`);
      assert.equal(await run("document.querySelector('.select-menu:popover-open [aria-selected=true]')?.textContent.trim()"), "This device");
      const option = "[...document.querySelectorAll('.select-menu:popover-open [role=option]')].find((button) => button.textContent === 'Office')";
      await waitFor(option);
      await run(option + ".click()");
      await waitFor(`document.querySelector(${JSON.stringify(owner)})?.textContent.trim() === 'Office'`);
      await run("document.querySelector('dialog[open] [aria-label=Teal]').click()");
    };
    await chooseOffice();
    await run(input('dialog[open] input', 'Office Bot'));
    await run("document.querySelector('dialog[open] form').requestSubmit()");
    await waitFor("document.querySelector('dialog[open] [role=alert]')?.textContent.includes('Connection failed. Try again.')");
    assert.equal(await run("document.querySelector('dialog[open] input').value"), "Office Bot");
    await run("document.querySelector('dialog[open] .form-footer button[type=button]').click()");
    await waitFor("!document.querySelector('dialog[open]')");
    await win.loadURL(`http://127.0.0.1:${server.address().port}/?reload=1`);
    await waitFor(`!!document.querySelector(${JSON.stringify(office)})`);
    await run(`document.querySelector(${JSON.stringify(office)}).click()`);
    await waitFor("!!document.querySelector('.desktop-sync')");
    await run(startCreateBot);
    await chooseOffice();
    assert.equal(await run("!!document.querySelector('dialog[open] [role=alert]')"), false);
    await run(input('dialog[open] input', 'Office Bot'));
    await waitFor("document.querySelector('dialog[open] .primary')?.disabled === false");
    await run("document.querySelector('dialog[open] form').requestSubmit()");
    await waitFor("!document.querySelector('dialog[open]') || document.querySelector('dialog[open] [role=alert]')");
    assert.equal(await run("document.querySelector('dialog[open] [role=alert]')?.textContent ?? ''"), "",
      JSON.stringify({ commands: remote.commands, lookups: remote.creationLookups,
        recent: await run("performance.getEntriesByType('resource').filter(e=>e.name.includes('bot-create')||e.name.includes('/commands')).map(e=>[new URL(e.name).pathname, e.responseStatus])") }));
    assert.equal(remote.commands.length, 1);
    const { commandId, ...sent } = remote.commands[0];
    assert.deepEqual(remote.creationLookups, [commandId, commandId]);
    await waitFor("[...document.querySelectorAll('.desktop-sync article')].some((article) => article.textContent.includes('Starter in Office'))");
    assert.match(commandId, /^[a-f0-9]{32}$/);
    assert.deepEqual(sent, { environmentId: remote.office, expectedDataEpoch: remote.epoch, type: "bot.create", target: "", payload: { name: "Office Bot", color: "teal", engine: "codex" } });
    await run("document.querySelector('.profile-button').click()");
    await waitFor("document.querySelector('.profile-menu:popover-open')");
    await run("[...document.querySelectorAll('.profile-menu button')].find(button => button.textContent.trim() === 'Settings').click()");
    await waitFor(`document.querySelector('nav[aria-label="Settings categories"] button')`);
    await run(`Array.from(document.querySelectorAll('nav[aria-label="Settings categories"] button')).find(button => button.textContent.trim() === 'Devices').click()`);
    await waitFor("document.querySelector('.device-settings .device-member-row')");
    assert.equal(await run("document.querySelector('.device-settings').textContent.includes('Shared Bot')"), false);
    await run("document.querySelector('[aria-label=\"Close settings\"]').click()");
    await waitFor("!document.querySelector('dialog[open]')");
    remote.announceLANNotice();
    await waitFor("document.querySelector('.desktop-sync article')?.textContent.includes('Starter in Office')");
    for (let i = 0; i < 360 && !delivered.length; i++) await new Promise((resolve) => setTimeout(resolve, 25));
    assert.deepEqual(delivered, [remote.lanNotice]);
    assert.equal(remote.failedNoticeReads(), 1, "a single temporary failure retried without another shell update");
    for (let i = 0; i < 100 && !remote.noticeReceiptSaved(); i++) await new Promise((resolve) => setTimeout(resolve, 25));
    assert.ok(remote.noticeReceiptSaved(), "LAN notice has a persisted local receipt");
    const noticeReads = remote.lanNoticeReads();
    remote.announceLANNotice();
    for (let i = 0; i < 160 && remote.lanNoticeReads() === noticeReads; i++) await new Promise((resolve) => setTimeout(resolve, 25));
    assert.ok(remote.lanNoticeReads() > noticeReads, "the next shell commit refreshed LAN notifications");
    notificationTarget = remote.lanNotice;
    win.webContents.send("device-notification-click");
    await waitFor("document.querySelector('.desktop-sync .sync-notice')?.textContent === 'Approval granted'")
      .catch(async (cause) => { throw Error(await run("document.querySelector('.desktop-sync')?.innerText"), { cause }); });
    assert.equal(remote.lanNoticeItemReads(), 1);
    assert.deepEqual(delivered, [remote.lanNotice], "a repeated LAN snapshot does not request a second OS notice");
    await run(`document.querySelector(${JSON.stringify(studio)}).click()`);
    await waitFor("document.querySelector('.desktop-sync article')?.textContent.includes('Latest in Studio') && document.querySelector('#sync-draft')?.isContentEditable");
    const recoveredText = "Send after a lost local response";
    await run(`{
      const field = document.querySelector('#sync-draft');
      field.textContent = ${JSON.stringify(recoveredText)};
      field.dispatchEvent(new Event('input', { bubbles: true }));
    }`);
    for (let i = 0; i < 100 && remote.studioDraft() !== recoveredText; i++) await new Promise((resolve) => setTimeout(resolve, 25));
    assert.equal(remote.studioDraft(), recoveredText);
    const previousStudioCommands = studioCommands().length;
    remote.dropNextStudioEnqueueResponse();
    await run("document.querySelector('#sync-draft').closest('form').requestSubmit()");
    await waitFor("document.querySelector('#sync-draft')?.textContent === '' && document.querySelector('#sync-draft').isContentEditable");
    assert.equal(remote.studioDraft(), "");
    assert.ok(remote.interruptedStudioEnqueue(), "the native cache committed before disconnecting");
    for (let i = 0; i < 100 && !remote.studioOutboxEmpty(); i++) await new Promise((resolve) => setTimeout(resolve, 25));
    assert.ok(remote.studioOutboxEmpty(), "the original queued command clears on delivery");
    assert.deepEqual(studioCommands().slice(previousStudioCommands).map(({ commandId, payload }) => [commandId, payload.text, payload.runId]),
      [[remote.interruptedStudioEnqueue(), recoveredText, undefined]], "the new message goes to the conversation while the Worker is running");
    const handoffAction = (index) => `[...document.querySelectorAll('.desktop-sync button')]
      .filter((button) => button.textContent === 'Start work from this history')[${index}].click()`;
    const writeDraft = (text) => run(`{
      const field = document.querySelector('#sync-draft');
      field.textContent = ${JSON.stringify(text)};
      field.dispatchEvent(new Event('input', { bubbles: true }));
    }`);
    await run(handoffAction(0));
    await writeDraft("The competing first request");
    await run("document.querySelector('#sync-draft').closest('form').requestSubmit()");
    await waitFor("[...document.querySelectorAll('.desktop-sync button')].some((button) => button.textContent === 'Open first message')");
    assert.equal(await run("document.querySelector('.error-toast')?.textContent.includes('Work started') ?? false"), false);
    assert.equal(await run("document.querySelector('#sync-draft').textContent"), "The competing first request");
    assert.equal(remote.studioDraft(), "The competing first request");
    await run("[...document.querySelectorAll('.desktop-sync button')].find((button) => button.textContent === 'Open first message').click()");
    await waitFor("document.querySelector('[data-message-id=studio-user].sync-focused') !== null");
    await run(handoffAction(0));
    await writeDraft("Start once despite a lost reply");
    const review = "document.querySelector('#sync-draft').closest('form').querySelector('input[type=checkbox]')";
    await waitFor(`${review} && !${review}.checked`);
    assert.deepEqual(await run(`[getComputedStyle(${review}.closest('label')).display, ${review}.getBoundingClientRect().width]`), ["flex", 14]);
    assert.ok(await run("[...document.querySelector('#sync-draft').closest('form').querySelectorAll('button')].find((button) => button.classList.contains('send-button')).disabled"));
    await run("document.querySelector('#sync-draft').closest('form').requestSubmit()");
    assert.equal(remote.handoffCommands.length, 1);
    await run(`${review}.click()`);
    await run("document.querySelector('#sync-draft').closest('form').requestSubmit()");
    await waitFor("[...document.querySelectorAll('.desktop-sync button')].some((button) => button.textContent === 'Check receipt' && !button.disabled)");
    assert.equal(remote.studioDraft(), "Start once despite a lost reply");
    assert.ok(remote.studioHandoffAttempt(), "the original handoff command is stored locally");
    const handoffPostsBeforeManualLookup = remote.handoffCommands.length;
    const studioProbe = remote.pauseStudioProbe({ disconnect: true });
    try {
      const offlineStudio = '[aria-label="Shared Bot · Studio · Offline"]';
      await waitFor(`document.querySelector(${JSON.stringify(offlineStudio)})`);
      assert.equal(await run(`document.querySelector(${JSON.stringify(studioAssistant)})?.getAttribute('aria-label')`), "Yobo · Assistant · Studio · Offline");
      await run(`document.querySelector(${JSON.stringify(office)}).click()`);
      await waitFor("document.querySelector('.desktop-sync article')?.textContent.includes('Final in Office')");
      await studioProbe.waitForStart();
      await run(`{
        window.studioPlaceholders = [];
        const workspace = document.querySelector('.desktop-sync');
        window.studioObserver = new MutationObserver(() => {
          const placeholder = workspace.querySelector('p.sync-empty')?.textContent;
          if (placeholder) studioPlaceholders.push(placeholder);
        });
        studioObserver.observe(workspace, { childList: true, subtree: true, characterData: true });
        document.querySelector(${JSON.stringify(offlineStudio)}).click();
      }`);
      await waitFor("document.querySelector('.desktop-sync article')?.textContent.includes('Latest in Studio')");
      assert.deepEqual(await run(`studioObserver.disconnect(); studioPlaceholders.filter((text) => text !== 'Loading…')`), []);
    } finally {
      studioProbe.release();
    }
    await waitFor("[...document.querySelectorAll('.desktop-sync button')].some((button) => button.textContent === 'Check receipt' && !button.disabled)");
    await run("[...document.querySelectorAll('.desktop-sync button')].find((button) => button.textContent === 'Check receipt').click()");
    await waitFor("document.querySelector('#sync-draft')?.textContent === '' && document.querySelector('#sync-draft').isContentEditable");
    assert.equal(remote.studioDraft(), "");
    assert.equal(remote.studioHandoffAttempt(), undefined);
    assert.equal(remote.handoffCommands.length, handoffPostsBeforeManualLookup, "looking up the receipt must not post again");
    const [competingHandoff, timedOutHandoff, ...httpRetries] = remote.handoffCommands;
    assert.deepEqual([competingHandoff, timedOutHandoff].map(({ payload }) => [payload.handoffId, payload.text]), [
      ["started-handoff", "The competing first request"], ["interrupted-handoff", "Start once despite a lost reply"],
    ]);
    for (const retry of httpRetries) assert.deepEqual(retry, timedOutHandoff);
    assert.equal(timedOutHandoff.payload.reviewedRecoveryId, remote.epoch);
    assert.deepEqual(remote.handoffLookups, Array(2).fill(timedOutHandoff.commandId));
    const oldHandoff = { ...timedOutHandoff, commandId: "6".repeat(32), expectedDataEpoch: "0".repeat(32),
      payload: { ...timedOutHandoff.payload, text: "Unconfirmed before restore" } };
    remote.seedStudioHandoffAttempt(oldHandoff);
    remote.setStudioReapproval(true);
    await run(`window.dispatchEvent(new CustomEvent("yobo:retry-device-environment", { detail: "peer-fixture/${remote.studio}" }))`);
    await waitFor("document.querySelector('.desktop-sync .sync-empty')?.textContent === 'Host approval required after restore'");
    for (let i = 0; i < 100 && !remote.studioRecoveryCacheReset(); i++) await new Promise((resolve) => setTimeout(resolve, 25));
    assert.ok(remote.studioRecoveryCacheReset(), "restore cleared remote details from the native partition");
    assert.deepEqual(remote.studioHandoffAttempt(), oldHandoff);
    assert.equal(remote.studioDraft(), oldHandoff.payload.text);
    remote.setStudioReapproval(false);
    await run(`window.dispatchEvent(new CustomEvent("yobo:retry-device-environment", { detail: "peer-fixture/${remote.studio}" }))`);
    await waitFor("[...document.querySelectorAll('.desktop-sync article')].some((row) => row.textContent.includes('Unconfirmed before restore') && row.textContent.includes('The original result needs review on the host.'))");
    await waitFor("document.querySelector('#sync-draft')?.textContent === '' && document.querySelector('#sync-draft').isContentEditable");
    const nextStudioCommand = studioCommands().length;
    await writeDraft("Send in the restored generation");
    await run("document.querySelector('#sync-draft').closest('form').requestSubmit()");
    await waitFor("document.querySelector('#sync-draft')?.textContent === '' && document.querySelector('#sync-draft').isContentEditable");
    for (let i = 0; i < 100 && studioCommands().length === nextStudioCommand; i++) await new Promise((resolve) => setTimeout(resolve, 25));
    assert.deepEqual(studioCommands().slice(nextStudioCommand).map(({ expectedDataEpoch, payload }) => [expectedDataEpoch, payload.text]),
      [[remote.epoch, "Send in the restored generation"]]);
    assert.deepEqual(remote.studioHandoffAttempt(), oldHandoff);
    assert.equal(remote.handoffCommands.length, handoffPostsBeforeManualLookup);
    assert.deepEqual(remote.handoffLookups, Array(2).fill(timedOutHandoff.commandId));
    await run(handoffAction(2));
    await writeDraft("Start new work after restore");
    await run("document.querySelector('#sync-draft').closest('form').requestSubmit()");
    await waitFor("document.querySelector('#sync-draft')?.textContent === '' && document.querySelector('#sync-draft').isContentEditable");
    const [freshHandoff] = remote.handoffCommands.slice(handoffPostsBeforeManualLookup);
    assert.equal(remote.handoffCommands.length, handoffPostsBeforeManualLookup + 1);
    assert.notEqual(freshHandoff.commandId, oldHandoff.commandId);
    assert.equal(freshHandoff.expectedDataEpoch, remote.epoch);
    assert.equal(freshHandoff.payload.handoffId, "fresh-handoff");
    assert.equal(freshHandoff.payload.text, "Start new work after restore");
    assert.deepEqual(remote.studioHandoffAttempt(), [oldHandoff]);
    assert.deepEqual(failures.filter((message) => !/status of (408|409|502)|ERR_EMPTY_RESPONSE/.test(message)), [],
      "production modules and assets load without unexpected renderer errors");
    assert.deepEqual(cleared, [remote.studio], "restoring Studio clears only Studio notifications");
    remote.revokeOffice();
    for (let i = 0; i < 160 && remote.noticeReceiptSaved(); i++) await new Promise((resolve) => setTimeout(resolve, 25));
    assert.deepEqual(cleared, [remote.studio, remote.office], "revoking Office now clears its notifications");
    assert.equal(remote.noticeReceiptSaved(), false);
    assert.deepEqual(delivered, [remote.lanNotice]);
    await waitFor("document.querySelector('.desktop-sync article')?.textContent.includes('Latest in Studio')");
    assert.ok(await run("document.querySelector('#sync-draft')?.isContentEditable"));
    const nativeConnectionCard = ".desktop-sync [data-connection-request='native-connect']";
    await waitFor(`document.querySelector(${JSON.stringify(nativeConnectionCard + " button")})`);
    assert.equal(await run(`document.querySelector(${JSON.stringify(nativeConnectionCard + " h4")}).textContent`), "Gmail · Waiting for connection");
    const failure = ".desktop-sync [data-message-id='studio-interrupted']";
    await waitFor(`document.querySelector(${JSON.stringify(failure)})?.textContent.includes('GitHub monitor · Interrupted')`);
    assert.ok(await run(`!document.querySelector(${JSON.stringify(failure)}).textContent.includes(' · interrupted')`));
    await run(`document.querySelector(${JSON.stringify(nativeConnectionCard + " button")}).click()`);
    const accountTrigger = `${nativeConnectionCard} .select-trigger[aria-label="Choose an account"]`;
    await waitFor(`document.querySelector(${JSON.stringify(accountTrigger)})`);
    await run(`document.querySelector(${JSON.stringify(accountTrigger)}).click()`);
    const accountOptions = `${nativeConnectionCard} [role="listbox"]:popover-open [role="option"]`;
    const mailbox = `[...document.querySelectorAll(${JSON.stringify(accountOptions)})].find((option) => option.textContent.includes('Work mail'))`;
    await waitFor(mailbox);
    await run(`${mailbox}.click()`);
    const durationTrigger = `${nativeConnectionCard} .select-trigger[aria-label="Access duration"]`;
    await waitFor(`document.querySelector(${JSON.stringify(durationTrigger)}) && document.querySelector(${JSON.stringify(nativeConnectionCard)}).textContent.includes('Inbox')`);
    assert.ok(await run(`!document.querySelector(${JSON.stringify(nativeConnectionCard + " select")})`));
    assert.deepEqual(await run(`(() => {
      const permissions = document.querySelector(${JSON.stringify(nativeConnectionCard + " .connector-permissions")});
      const resources = permissions.querySelector(".connector-resource-list");
      return {
        fieldsetBorder: getComputedStyle(resources.closest("fieldset")).borderTopWidth,
        resourceBorder: getComputedStyle(resources).borderTopWidth,
        toolLayout: getComputedStyle(permissions.querySelector(".connector-operations")).display,
      };
    })()`), { fieldsetBorder: "0px", resourceBorder: "1px", toolLayout: "grid" });
    const { release: resumeStudio } = remote.pauseStudioProbe();
    try {
      remote.seedPendingStudioReply();
      await run(`window.dispatchEvent(new CustomEvent("yobo:retry-device-environment", { detail: "peer-fixture/${remote.studio}" }))`);
      await waitFor("document.querySelector('.desktop-sync .reply-feedback .bot-avatar[data-activity=waiting]') && document.querySelector('.desktop-sync .reply-step-text')?.textContent === 'Connecting'");
      assert.ok(await run("!!document.querySelector('.desktop-sync .message.assistant > .bot-avatar')"));
    } finally {
      resumeStudio();
    }
    const changeLanguage = (language) => {
      snapshot.state.settings.language = language;
      snapshot.sequence++;
      for (const stream of localEventStreams) stream.write(`data: ${snapshot.sequence}\n\n`);
    };
    changeLanguage("zh-CN");
    await waitFor(`document.querySelector(${JSON.stringify(failure + " summary")})?.textContent === ${JSON.stringify(simplified["Technical details"])}`);
    assert.ok(await run(`document.querySelector(${JSON.stringify(failure)}).textContent.includes(${JSON.stringify(simplified.Interrupted)})`));
    const completed = '.desktop-sync [data-message-id="studio-completed"]';
    assert.ok(await run(`document.querySelector(${JSON.stringify(completed)}).textContent.includes(${JSON.stringify(simplified.Completed)})`));
    const localizedStop = errors.find(({ en }) => en === stopNotice).zh;
    assert.ok(await run(`document.querySelector('[data-message-id="studio-notice"]').textContent.includes(${JSON.stringify(localizedStop)})`));
    await waitFor(`document.querySelector('.bot-row[aria-label^="Shared Bot · Studio"] small')?.textContent.includes(${JSON.stringify(localizedStop)})`);
    assert.equal(await run(`document.querySelector(${JSON.stringify(studioAssistant + ' strong')})?.textContent`), simplified["Yobo · Assistant"]);
    await waitFor(`document.querySelector(${JSON.stringify(studio)})`);
    await run(`document.querySelector(${JSON.stringify(studio)}).dispatchEvent(new MouseEvent('contextmenu', { bubbles: true }))`);
    const deniedMove = `document.querySelector(${JSON.stringify(`.sidebar-menu [aria-label="${simplified["Move to"]}"][aria-disabled=true]`)})`;
    await waitFor(deniedMove);
    const localizedDenial = errors.find(({ code }) => code === "access_revoked").zh;
    assert.equal(await run(`document.getElementById((${deniedMove}).getAttribute('aria-describedby')).textContent`), localizedDenial);
    await run("document.querySelector('.sidebar-menu').hidePopover()");
    await waitFor("!document.querySelector('.sidebar-menu')");
    changeLanguage("en");
    await waitFor(`document.querySelector(${JSON.stringify(failure)})?.textContent.includes('GitHub monitor · Interrupted')`);
    const deleteOption = "document.querySelector('.sidebar-menu:popover-open [aria-label=Delete][aria-disabled=false]')";
    const openDeleteDialog = async () => {
      await waitFor(`document.querySelector(${JSON.stringify(studio)})`);
      await run(`document.querySelector(${JSON.stringify(studio)}).dispatchEvent(new MouseEvent('contextmenu', { bubbles: true }))`);
      await waitFor(deleteOption);
      await run(`${deleteOption}.click()`);
      await waitFor("document.querySelector('dialog[open] .sidebar-dialog')?.textContent.includes('This Bot will be deleted from Studio')");
    };
    await openDeleteDialog();
    await run("document.querySelector('.sidebar-dialog button.secondary').click()");
    await waitFor("!document.querySelector('.sidebar-dialog')");
    assert.equal(remote.deletions.length, 0);
    await openDeleteDialog();
    const confirmDelete = "document.querySelector('.sidebar-dialog .danger-button').click()";
    await run(confirmDelete);
    await waitFor("document.querySelector('.sidebar-dialog [role=alert]')?.textContent.includes('The Bot is busy.')");
    await run(confirmDelete);
    await waitFor(`!document.querySelector('.sidebar-dialog, .desktop-sync') && !document.querySelector(${JSON.stringify(studio)})`);
    assert.equal(remote.deletions.length, 2);
    assert.deepEqual(remote.deletions[0], remote.deletions[1]);
    assert.equal(remote.deletions[0].target, "remote-bot");
    assert.equal(remote.deletions[0].expectedDataEpoch, remote.epoch);
    assert.equal(await run(`document.querySelector(${JSON.stringify(studioAssistant)})?.getAttribute('aria-label')`), "Yobo · Assistant · Studio");
    await run("document.querySelector('.profile-button').click()");
    await waitFor("document.querySelector('.profile-menu:popover-open')");
    await run("[...document.querySelectorAll('.profile-menu button')].find(button => button.textContent.trim() === 'Settings').click()");
    await run("[...document.querySelectorAll('nav[aria-label=\"Settings categories\"] button')].find(button => button.textContent.trim() === 'Devices').click()");
    await waitFor("document.querySelector('.device-settings .device-heading h3')?.textContent === 'Devices'");
    assert.equal(await run("document.querySelector('.device-settings').textContent.includes('LoomX Account')"), false);
  } catch (error) {
    console.error(error);
    process.exitCode = 1;
    throw error;
  } finally {
    win?.destroy();
    initialWindow?.destroy();
    server?.closeAllConnections();
    if (server) await new Promise((resolve) => server.close(resolve));
    fs.rmSync(out, { recursive: true, force: true });
    setImmediate(() => app.exit(process.exitCode || 0));
  }
});

function notificationWorkspaceFixture(id = "a", name = "Notification host", route = "/notification-host", epoch = "d") {
  const { publicKey, privateKey } = generateKeyPairSync("ed25519");
  const encodedKey = publicKey.export({ format: "der", type: "spki" }).subarray(-32).toString("base64url");
  const environment = { id: id.repeat(32), profile: "lan", name, publicKey: encodedKey, trusted: true };
  const scope = "b".repeat(32);
  const item = "c".repeat(32);
  const baseCursor = { environmentId: environment.id, dataEpoch: epoch.repeat(32), authorizationVersion: 1, sequence: 5 };
  const botId = "notification-bot";
  const openApproval = "1".repeat(32), passiveApproval = "2".repeat(32), oldApproval = "3".repeat(32);
  const approvalHTML = '<p id="approval-html-content">Mail content</p>\n<p>Second line</p>';
  const fileApproval = "7".repeat(32), issueApproval = "8".repeat(32), commentApproval = "9".repeat(32), nativeApproval = "a".repeat(32);
  const issueBody = '<p id="approval-issue-body">Issue details</p>\nSecond line';
  const commentBody = '<p id="approval-comment-body">Comment details</p>\nSecond line';
  const fileContents = '<p id="approval-file-content">Proposed text</p>\nSecond line';
  const approval = (id, status, revision) => ({ kind: "approval", id, botId, conversationId: scope, revision,
    position: id, value: { operation: id === fileApproval ? "write_file" : id === issueApproval ? "app_github_create_issue_fixture"
      : id === commentApproval ? "app_github_create_issue_comment_fixture" : id === nativeApproval ? "item/fileChange/requestApproval" : "Send a message", status, digest: id } });
  const connectOnce = "4".repeat(32), connectPassive = "5".repeat(32), connectRemember = "6".repeat(32);
  const connectionRequest = (id, status, revision) => ({ kind: "connectionRequest", id, botId, conversationId: scope, revision,
    position: id, value: { workItemId: id, appId: "gmail", status, expires: "2099-01-01T00:00:00Z" } });
  const streams = new Set();
  const connectionDecisions = [];
  const createdBots = [];
  const botCreationReceiptReads = [];
  let botCreationResponse, releaseBotCreation, botCreationReceipt, dropBotCreationReceipt;
  let connectionReceipt, receiptReads = 0;
  let reads = 0;
  const detail = {
    cursor: { ...baseCursor, scope }, executionRevision: 1, permissions: ["view", "send", "approve"], workspaceRef: "workspace",
    approvals: [approval(openApproval, "pending", 1), approval(passiveApproval, "pending", 1), approval(oldApproval, "approved", 1), approval(fileApproval, "pending", 1), approval(issueApproval, "pending", 1), approval(commentApproval, "pending", 1), approval(nativeApproval, "pending", 1)],
    connectionRequests: [connectOnce, connectPassive, connectRemember].map((id) => connectionRequest(id, "pending", 1)),
    messages: [{ kind: "message", id: "notification-message", botId, conversationId: scope, revision: 1,
      value: { role: "assistant", text: "Notification conversation" } }],
  };
  const publishApprovalChanges = (changes) => {
    const fromCursor = detail.cursor;
    const throughCursor = { ...fromCursor, sequence: fromCursor.sequence + 1 };
    detail.cursor = throughCursor;
    detail.approvals = detail.approvals.map((record) => changes.find(({ id }) => id === record.id) ?? record);
    const commit = { scope, fromCursor, throughCursor, changes };
    for (const stream of streams) stream.write(`event: commit\ndata: ${JSON.stringify(commit)}\n\n`);
  };
  let outcome = "approved";
  let denied = false;
  let details = 0;
  let items = 0;
  let detailHold, releaseDetail;
  return {
    environment, route, epoch: baseCursor.dataEpoch, scope, item, openApproval, passiveApproval, oldApproval, approvalHTML, fileApproval, fileContents, issueApproval, issueBody, commentApproval, commentBody, nativeApproval,
    connectOnce, connectPassive, connectRemember,
    connectionDecisions: () => connectionDecisions,
    createdBots: () => createdBots,
    botCreationReceiptReads: () => botCreationReceiptReads,
    holdBotCreationResponse() {
      dropBotCreationReceipt = true;
      botCreationResponse = new Promise((resolve) => { releaseBotCreation = resolve; });
    },
    loseBotCreationResponse() { releaseBotCreation(); },
    restoreBotCreation() {
      baseCursor.dataEpoch = "0".repeat(32);
      detail.cursor = { ...detail.cursor, dataEpoch: baseCursor.dataEpoch };
    },
    connectionReceiptReads: () => receiptReads,
    enableManageBot() { detail.permissions = [...detail.permissions, "manage_bot_permissions"]; },
    publishConnectionSkip() {
      const fromCursor = detail.cursor;
      const throughCursor = { ...fromCursor, sequence: fromCursor.sequence + 1 };
      const change = connectionRequest(connectPassive, "skipped", 2);
      detail.cursor = throughCursor;
      detail.connectionRequests = detail.connectionRequests.map((request) => request.id === change.id ? change : request);
      const commit = { scope, fromCursor, throughCursor, changes: [change] };
      for (const stream of streams) stream.write(`event: commit\ndata: ${JSON.stringify(commit)}\n\n`);
    },
    approvalReads: () => reads,
    publishApproval() {
      publishApprovalChanges([approval(openApproval, "approved", 2), approval(passiveApproval, "rejected", 3)]);
    },
    decide(status) { outcome = status; },
    counts: () => ({ details, items }),
    holdDetail() { detailHold = new Promise((resolve) => { releaseDetail = resolve; }); },
    releaseDetail() { releaseDetail(); detailHold = undefined; },
    denyDetail() { denied = true; },
    handle(request, response, url, json) {
      const prefix = route + "/sync/v1";
      if (!url.pathname.startsWith(prefix + "/")) return false;
      const endpoint = url.pathname.slice(prefix.length);
      if (endpoint === "/descriptor") {
        const challenge = url.searchParams.get("challenge");
        const signature = sign(null, Buffer.from(`yobo-sync/1\n${environment.id}\n${challenge}`), privateKey).toString("base64url");
        json({ environmentId: environment.id, protocol: 1, publicKey: encodedKey, challenge, signature });
        return true;
      }
      assert.match(request.headers["x-yobo-proof"], /^[A-Za-z0-9_-]{86}$/);
      assert.match(request.headers["x-yobo-nonce"], /^[0-9a-f]{32}$/);
      if (endpoint === "/shell") json({ name: environment.name, cursor: { ...baseCursor, scope: "" }, permissions: {}, environmentPermissions: ["create_bot"],
        bots: [{ kind: "bot", id: botId, botId, revision: 1, value: { name: "Notification Bot", conversationId: scope } }] });
      else if (endpoint === `/conversations/${scope}`) {
        details++;
        if (denied) response.writeHead(403).end();
        else if (detailHold) void detailHold.then(() => json(detail));
        else json(detail);
      } else if (endpoint === `/conversations/${scope}/notification-items/${item}`) {
        items++;
        json({ kind: "approval", status: outcome });
      } else if (endpoint === "/commands") {
        let body = "";
        request.on("data", (part) => { body += part; });
        request.on("end", () => {
          const command = JSON.parse(body);
          if (command.type === "bot.create") {
            createdBots.push(command);
            botCreationReceipt = { commandId: command.commandId, conversationId: scope };
            assert.equal(command.expectedDataEpoch, baseCursor.dataEpoch);
            if (botCreationResponse) return void botCreationResponse.then(() => {
              response.statusCode = 502;
              json({ error: "connection_failed" });
            });
            return json(botCreationReceipt);
          }
          if (command.type === "connection.decide") {
            assert.ok([connectOnce, connectRemember].includes(command.target));
            connectionDecisions.push(command.payload);
            detail.connectionRequests = detail.connectionRequests.map((request) => request.id === command.target
              ? connectionRequest(request.id, "selected", 2) : request);
            const receipt = { commandId: command.commandId, workId: command.payload.workItemId };
            if (command.target === connectRemember) {
              connectionReceipt = receipt;
              response.statusCode = 502;
              return json({ error: "connection_failed" });
            }
            return json(receipt);
          }
          if (command.type !== "approval.decide") return json({ commandId: command.commandId });
          if (command.target === passiveApproval) {
            assert.deepEqual(command.payload, { decision: "deferred", digest: passiveApproval });
            publishApprovalChanges([approval(passiveApproval, "deferred", 2)]);
            return json({ commandId: command.commandId });
          }
          if ([fileApproval, issueApproval, commentApproval].includes(command.target)) {
            assert.deepEqual(command.payload, { decision: "approved", digest: command.target });
            publishApprovalChanges([approval(command.target, "approved", 2)]);
            return json({ commandId: command.commandId });
          }
          assert.deepEqual([command.target, command.payload], [openApproval, { decision: "rejected", digest: openApproval }]);
          response.statusCode = 400;
          json({ error: "command_rejected" });
        });
      } else if (botCreationReceipt && endpoint === `/commands/${botCreationReceipt.commandId}`) {
        const original = createdBots.find(({ commandId }) => commandId === botCreationReceipt.commandId);
        assert.equal(url.searchParams.get("expectedDataEpoch"), original.expectedDataEpoch);
        botCreationReceiptReads.push(botCreationReceipt.commandId);
        if (dropBotCreationReceipt) {
          dropBotCreationReceipt = false;
          response.statusCode = 502;
          json({ error: "connection_failed" });
        } else if (original.expectedDataEpoch !== baseCursor.dataEpoch) {
          response.statusCode = 409;
          json({ error: "data_epoch_changed" });
        } else json(botCreationReceipt);
      } else if (connectionReceipt && endpoint === `/commands/${connectionReceipt.commandId}`) {
        assert.equal(url.searchParams.get("expectedDataEpoch"), baseCursor.dataEpoch);
        receiptReads++;
        json(connectionReceipt);
      } else if (/^\/connection-requests\/[a-f0-9]{32}$/.test(endpoint)) {
        const access = detail.connectionRequests.find(({ id }) => endpoint === `/connection-requests/${id}`);
        assert.ok(access);
        json({ status: access.value.status, reason: "Choose mailbox access", accounts: [{
          id: "fixture-mail", alias: "Work mail", subject: "mail@example.test", actions: ["mail_read_message"], canRead: true, canSend: false,
        }] });
      } else if (/^\/connection-requests\/[a-f0-9]{32}\/accounts\/fixture-mail\/resources$/.test(endpoint)) {
        json([{ id: "inbox", name: "Inbox" }]);
      } else if (endpoint === `/approvals/${openApproval}`) {
        reads++;
        json(approval(openApproval, "approved", 2).value);
      } else if (endpoint === `/approvals/${passiveApproval}`) {
        const { value } = detail.approvals.find(({ id }) => id === passiveApproval);
        json({ ...value, canApprove: true, details: { "HTML source": approvalHTML } });
      } else if (endpoint === `/approvals/${nativeApproval}`) {
        json(approval(nativeApproval, "pending", 1).value);
      } else if (endpoint === `/approvals/${fileApproval}`) {
        const { value } = detail.approvals.find(({ id }) => id === fileApproval);
        json({ ...value, canApprove: true, details: { Action: "Replace file", After: fileContents, Before: "", "File path": "notes/report.txt" } });
      } else if (endpoint === `/approvals/${issueApproval}`) {
        const { value } = detail.approvals.find(({ id }) => id === issueApproval);
        json({ ...value, canApprove: true, details: { Body: issueBody, Milestone: 3, Title: "Fix issue", Repository: "octo/demo",
          Labels: ["bug"], Account: "Work · octocat", Assignees: ["octocat"], Action: "Create GitHub issue" } });
      } else if (endpoint === `/approvals/${commentApproval}`) {
        const { value } = detail.approvals.find(({ id }) => id === commentApproval);
        json({ ...value, canApprove: true, details: { Body: commentBody, Repository: "octo/demo", "Issue number": 27,
          Account: "Work · octocat", Action: "Add GitHub issue comment" } });
      } else if (endpoint === "/subscriptions") json({ id: "notification-stream" });
      else if (endpoint === "/subscriptions/notification-stream/events") {
        response.writeHead(200, { "Content-Type": "text/event-stream" });
        response.write(": connected\n\n");
        streams.add(response);
        response.on("close", () => streams.delete(response));
      } else response.writeHead(404).end();
      return true;
    },
  };
}

function remoteWorkspaceFixture() {
  const office = "a".repeat(32), studio = "b".repeat(32), epoch = "c".repeat(32);
  const { publicKey, privateKey } = generateKeyPairSync("ed25519");
  const encodedKey = publicKey.export({ format: "jwk" }).x;
  const names = { [office]: "Office", [studio]: "Studio" };
  const registry = Object.entries(names).map(([id, name]) => ({
    id, name, publicKey: encodedKey, route: "https://" + name.toLowerCase() + ".local:8443", profile: "peer-fixture", online: true,
  }));
  const cached = new Map();
  const lanNotice = { environment: office, conversation: "e".repeat(32), item: "f".repeat(32) };
  let noticeAvailable = false;
  let failedNoticeReads = 0;
  let studioSearch;
  let officeRevoked = false;
  let officeCanDelete = false;
  let studioNeedsReapproval = false;
  let studioProbe;
  let nextOfficeRead;
  let officeSavedHistory;
  let studioRecoveryCacheReset = false;
  let noticeReads = 0;
  let noticeItemReads = 0;
  const command = (id, text) => ({ commandId: id.repeat(32), environmentId: office, expectedDataEpoch: epoch, type: "message.send",
    target: "office-background", payload: { text, workspaceRef: "office-workspace", executionRevision: 1 } });
  const profileHash = createHash("sha256").update("peer-fixture").digest("hex");
  const officeCache = `/v1/device-sync/client/cache/${profileHash}/${office}`;
  const officeOutbox = `${officeCache}/outbox/office-background`;
  const officeIdleScopes = Array.from({ length: 5 }, (_, index) => "office-idle-" + index);
  let idleOutboxReads = 0;
  cached.set(`${officeCache}/outbox/metadata/indexed`, ["office-session", "office-second-page", ...officeIdleScopes]);
  cached.set(officeOutbox, [{ command: command("d", "Already accepted"), attempted: true, executionRevision: 1 },
    { command: command("e", "Send after reconnect"), executionRevision: 1 }]);
  const studioCache = `/v1/device-sync/client/cache/${profileHash}/${studio}`;
  const studioImage = Buffer.from('<svg xmlns="http://www.w3.org/2000/svg" width="320" height="180"><rect width="320" height="180" fill="steelblue"/></svg>');
  const studioImageChecksum = createHash("sha256").update(studioImage).digest("hex");
  const studioImageReads = [];
  const studioGallery = [
    { id: "studio-before", value: { name: "before.svg", checksum: studioImageChecksum, size: studioImage.length } },
    { id: "studio-notes", value: { name: "notes.txt", checksum: "fixture", size: 5 } },
    { id: "studio-after", value: { name: "after.svg", checksum: studioImageChecksum, size: studioImage.length } },
    { id: "studio-config", value: { name: "sample.yml", workspacePath: "config/sample.yml", checksum: "fixture", size: 12 } },
  ].map((file) => ({ ...file, kind: "file", revision: 1, conversationId: "studio-session" }));
  cached.set(`${studioCache}/file/studio-after/${studioImageChecksum}`, studioImage);
  cached.set(`${studioCache}/file/studio-notes/fixture`, Buffer.from("notes"));
  cached.set(`${studioCache}/file/studio-config/fixture`, Buffer.from("ready: true\n"));
  const studioOutbox = `${studioCache}/outbox/studio-session`;
  const studioDraft = `${studioCache}/draft/studio-session`;
  const studioDraftWrites = [];
  let dropStudioEnqueueResponse = false;
  let interruptedStudioEnqueue;
  cached.set(`${studioCache}/outbox-index`, ["studio-session"]);
  cached.set(studioOutbox, [{ command: { ...command("3", "Needs host reconciliation"), environmentId: studio,
    target: "studio-session", expectedDataEpoch: "0".repeat(32) }, attempted: true }, ...["f", "1", "2"].map((id) => ({
    command: { ...command(id, `Studio message ${id}`), environmentId: studio, target: "studio-session" },
    ...(id === "2" ? { continueRunId: "old-studio-run" } : {}),
  }))]);
  const stopCommands = [];
  let studioRunStarted = false;
  let studioRunInDetail = false;
  const studioFinishedRuns = Array.from({ length: 100 }, (_, i) => ({
    kind: "run", id: `finished-${i}`, revision: 1, value: { status: "completed", phase: "done" },
  }));
  const commands = [];
  const deletions = [];
  let studioShellSequence = 23;
  let deletedBotReceipt;
  const answerCommands = [];
  const creationLookups = [];
  const deviceGrants = [];
  let directoryVersion = 5;
  const phone = { id: "1".repeat(64), name: "QA Phone", pending: true, environmentPermissions: [], bots: { "remote-bot": [] } };
  const messageCommands = [];
  const editCommands = [];
  let studioEditRevision;
  let studioEditResult = "conflict";
  let studioTail = "b";
  const handoffCommands = [];
  const handoffReceipts = new Map();
  const handoffLookups = [];
  const cancelledQueue = [];
  const uploaded = new Map();
  const receiptLookups = [];
  const officeSubscriptions = [];
  const officeReads = [];
  const officeStreams = new Map();
  const studioStreams = new Set();
  let officeSubscriptionCursors;
  let openedOfficeStreams = 0;
  let officeSequence = 23;
  let studioSequence = 23;
  let rosterReads = 0;
  let snapshotReads = 0;
  let terminal = false;
  let resolveOfficeStream;
  const officeStream = new Promise((resolve) => { resolveOfficeStream = resolve; });
  const cursor = (id, scope = "", sequence = id === office ? officeSequence : scope === "studio-session" ? studioSequence : !scope ? studioShellSequence : 23) =>
    ({ environmentId: id, dataEpoch: epoch, authorizationVersion: 2, sequence, scope });
  const bot = (id, scope) => ({ kind: "bot", id: "remote-bot", botId: "remote-bot", revision: id === office ? officeSequence - 22 : 1,
    value: { name: "Shared Bot", conversationId: scope, summary: id === studio ? "GitHub monitor · " + stopNotice : "",
      ...(id === studio && { summaryPresentation: { routineNoticeName: "GitHub monitor" } }),
      unread: 0, activeRuns: id === office && !terminal ? 1 : 0 } });
  const message = (scope, id, text) => ({ kind: "message", id, botId: "remote-bot", conversationId: scope, revision: 1, value: { role: "assistant", text } });
  const secondOfficeDetail = () => ({ cursor: cursor(office, "office-second-page"), botId: "second-bot", permissions: ["view"],
    messages: [message("office-second-page", "office-second-message", "Second Office history")] });
  const officeConfig = { engine: "codex", model: "office-test-model", revisions: { execution: 1 } };
  cached.set(`${officeCache}/models/codex`, { dataEpoch: epoch, authorizationVersion: 2, fetchedAt: Date.now(),
    models: [{ id: "office-test-model", label: "Office Test Model" }] });
  function handle(request, response, url, json) {
    const pathname = url.pathname;
    if (pathname.startsWith("/v1/device-sync/client/cache/")) {
      if (request.method === "GET" && pathname.startsWith(`${officeCache}/outbox/office-idle-`)) idleOutboxReads++;
      if (request.method === "GET" && pathname.endsWith("/registry/environments")) json(registry);
      else if (request.method === "GET" && cached.has(pathname)) {
        const value = cached.get(pathname);
        if (officeSavedHistory && pathname === `${officeCache}/history/office-session`) {
          officeSavedHistory.onRead();
          void officeSavedHistory.pending.then(() => { if (!response.destroyed) json(value); });
          return true;
        }
        if (Buffer.isBuffer(value)) response.writeHead(200, { "Content-Type": "application/octet-stream" }).end(value);
        else json(value);
      }
      else if (request.method === "PUT") {
        const save = (value) => {
          cached.set(pathname, value);
          if (pathname === studioDraft) studioDraftWrites.push(value);
          if (request.headers["x-yobo-consume-draft"] === "true") {
            cached.set(pathname.replace("/outbox/", "/draft/"), "");
            if (pathname === studioOutbox && dropStudioEnqueueResponse) {
              dropStudioEnqueueResponse = false;
              interruptedStudioEnqueue = value.at(-1).command.commandId;
              response.destroy();
              return;
            }
          }
          response.writeHead(204).end();
        };
        if (request.headers["content-type"] === "application/octet-stream") readBytes(request, save);
        else readJSON(request, save);
      } else if (request.method === "DELETE") {
        const keepOutgoing = url.searchParams.get("keepOutgoing") === "true";
        for (const key of cached.keys()) {
          if (key !== pathname && !(pathname.endsWith("/") && key.startsWith(pathname))) continue;
          if (!keepOutgoing || !/^(?:draft\/|outbox\/|outbox-files\/|outbox-index$)/.test(key.slice(pathname.length))) cached.delete(key);
        }
        if (keepOutgoing && pathname === studioCache + "/") studioRecoveryCacheReset = !cached.has(`${studioCache}/detail/studio-session`);
        response.writeHead(204).end();
      } else response.writeHead(404).end();
      return true;
    }
    const location = /^\/v1\/device-sync\/client\/environments\/([^/]+)\/sync\/v1(\/.*)$/.exec(pathname);
    if (!location) return false;
    const [, id, endpoint] = location;
    const name = names[id];
    if (!name || request.headers["x-yobo-host-key"] !== encodedKey) {
      response.writeHead(403).end();
      return true;
    }
    if (studioNeedsReapproval && id === studio && endpoint !== "/descriptor") {
      response.writeHead(409, { "Content-Type": "application/json" }).end('{"error":"device_reapproval_required"}');
      return true;
    }
    if (officeRevoked && id === office && endpoint !== "/descriptor") {
      response.writeHead(403, { "Content-Type": "application/json" }).end('{"error":"access_revoked"}');
      return true;
    }
    const scope = name.toLowerCase() + "-session";
    if (endpoint === "/shell" || endpoint.startsWith("/conversations/")) snapshotReads++;
    if (id === office && (endpoint === "/descriptor" || endpoint === "/shell" || endpoint.startsWith("/conversations/"))) officeReads.push(endpoint);
    if (id === office && nextOfficeRead && (endpoint === nextOfficeRead.path || endpoint + url.search === nextOfficeRead.path)) {
      const { markStarted, pending, markClosed, reply } = nextOfficeRead;
      nextOfficeRead = undefined;
      response.once("close", markClosed);
      markStarted();
      void pending.then(() => {
        if (response.destroyed) return;
        if (reply) json(reply);
        else response.writeHead(403, { "Content-Type": "application/json" }).end('{"error":"access_revoked"}');
      });
      return true;
    }
    switch (endpoint) {
    case `/files/studio-before/versions/${studioImageChecksum}`:
      assert.equal(id, studio);
      assert.equal(url.searchParams.get("conversation"), "studio-session");
      assert.equal(request.headers.range, `bytes=0-${studioImage.length - 1}`);
      studioImageReads.push("studio-before");
      response.writeHead(206, { "Content-Type": "application/octet-stream" }).end(studioImage);
      break;
    case "/descriptor": {
      const challenge = url.searchParams.get("challenge");
      const signature = sign(null, Buffer.from(`yobo-sync/1\n${id}\n${challenge}`), privateKey).toString("base64url");
      const respond = () => {
        if (!response.destroyed) json({ environmentId: id, protocol: 1, publicKey: encodedKey, challenge, signature });
      };
      if (id === studio && studioProbe) {
        studioProbe.markStarted();
        void studioProbe.pending.then(respond);
      }
      else respond();
      break;
    }
    case "/shell": {
      const shell = { name, cursor: cursor(id), permissions: { "remote-bot": ["view"] }, environmentPermissions: ["create_bot"],
        creation: { engines: ["codex"], defaultEngine: "codex" }, bots: [bot(id, scope)] };
      if (id === studio) {
        shell.environmentPermissions.push("delete_bot");
        shell.botGroups = [{ id: "ungrouped", name: "Ungrouped" }, { id: "weekly", name: "Weekly" }];
        shell.bots[0].value.pinned = true;
        if (deletedBotReceipt) shell.bots.shift();
        shell.bots.push({ kind: "bot", id: "studio-assistant", botId: "studio-assistant", revision: 1, position: "000000",
          value: { name: "Yobo", conversationId: "studio-assistant-chat", summary: "Assistant history", unread: 1,
            migration: { blocker: "migration_unavailable", routines: 0 } } });
        shell.bots.push({ kind: "bot", id: "studio-yobo", botId: "studio-yobo", revision: 1, position: "000002",
          value: { name: "Yobo", conversationId: "studio-yobo-chat", summary: "Ordinary Bot",
            migration: { blocker: "migration_unavailable", routines: 0 } } });
      }
      if (id === office) {
        shell.environmentPermissions.push("manage_devices");
        if (officeCanDelete) shell.environmentPermissions.push("delete_bot");
        const after = url.searchParams.get("after");
        if (!after) shell.nextAfter = "remote-bot";
        else {
          assert.equal(after, "remote-bot");
          const second = bot(id, "office-second-page");
          shell.cursor.sequence++;
          shell.bots = [{ ...second, id: "second-bot", botId: "second-bot", position: "2", value: { ...second.value, name: "Second Page Bot", activeRuns: 0 } }];
          shell.bots.push({ kind: "bot", id: "office-assistant", botId: "office-assistant", revision: 1, position: "9",
            value: { name: "Yobo", conversationId: "office-assistant-chat", isAssistant: true } });
          for (const id of ["office-background", ...officeIdleScopes]) shell.bots.push({ ...second, id, botId: id, position: `3-${id}`,
            value: { ...second.value, name: id, conversationId: id, activeRuns: 0 } });
        }
      }
      json(shell);
      break;
    }
    case `/conversations/${scope}`:
      json({ cursor: cursor(id, scope), messages: [message(scope, "latest", id === office && terminal ? "Final in Office" : `Latest in ${name}`),
        ...(id === studio ? [
          { ...message(scope, "studio-gallery", "Shared images"), value: { role: "user", text: "Shared images", files: studioGallery.map(({ id }) => id) } },
          { ...message(scope, "automatic-question", ""), value: { role: "assistant", text: "", source: "event_task", question: {
            text: "Approve DingTalk request once?", options: ["Approve once and reply"], workItemId: "automatic-work", presentedAt: "2026-12-03T09:00:00Z",
          } } },
          { ...message(scope, "studio-interrupted", ""), value: { role: "assistant", text: "GitHub monitor · interrupted\n\ncontext canceled",
            workResult: { routineName: "GitHub monitor", workStatus: "interrupted", bodyStart: "GitHub monitor · interrupted".length,
              bodyEnd: "GitHub monitor · interrupted\n\n".length, hasResult: false, hasError: true, held: true },
          } },
          { ...message(scope, "studio-completed", ""), value: { role: "assistant", text: "GitHub monitor · completed\n\nChecked 22 PRs.",
            workResult: { routineName: "GitHub monitor", workStatus: "completed", bodyStart: "GitHub monitor · completed".length,
              bodyEnd: "GitHub monitor · completed\n\nChecked 22 PRs.".length, hasResult: true, hasError: false },
          } },
          { ...message(scope, "studio-notice", ""), value: { role: "assistant", text: "GitHub monitor · " + stopNotice,
            routineNoticeName: "GitHub monitor" } },
          { ...message(scope, "studio-user", "Original Studio message"), value: { role: "user", text: "Original Studio message" } },
        ] : [])],
        ...(id === studio ? {
          files: studioGallery,
          editBase: { messageId: "studio-user", messageVersion: "a".repeat(64), tailVersion: studioTail.repeat(64) },
          handoffs: ["started-handoff", "interrupted-handoff", "fresh-handoff"].map((id) => ({ kind: "handoff", id, revision: 1,
            value: { started: false, reference: false, recoveryReviewId: id === "interrupted-handoff" ? epoch : undefined },
          })),
          connectionRequests: [{ kind: "connectionRequest", id: "native-connect", revision: 1,
            value: { workItemId: "native-work", appId: "gmail", status: "pending", expires: "2099-01-01T00:00:00Z" } }],
        } : {}),
        permissions: id === studio ? ["view", "send", "files", "approve", "manage_bot_permissions"] : ["view", "configure"],
        ...(id === office ? { botConfig: officeConfig } : {}),
        workspaceRef: "office-workspace", workspaceLabel: id === studio ? "Project Y" : undefined, executionRevision: id === studio ? studioEditRevision ?? (studioRunStarted ? 2 : 1) : 1,
        ...(id === studio && studioRunStarted ? {
          runs: studioRunInDetail ? [{ kind: "run", id: "studio-run", revision: 1,
            value: { status: "running", attemptEpoch: "studio-attempt", phase: "worker" } }] : studioFinishedRuns,
        } : {}) });
      break;
    case "/conversations/office-second-page":
      json(secondOfficeDetail());
      break;
    case "/connection-requests/native-connect":
      assert.equal(id, studio);
      json({ status: "pending", accounts: [{ id: "fixture-mail", alias: "Work mail", subject: "mail@example.test",
        actions: ["mail_read_message"], canRead: true, canSend: false }] });
      break;
    case "/connection-requests/native-connect/accounts/fixture-mail/resources":
      assert.equal(id, studio);
      json([{ id: "inbox", name: "Inbox" }]);
      break;
    case `/conversations/${scope}/history`:
      assert.equal(url.searchParams.get("at"), "old-report");
      json({ cursor: cursor(id, scope), messages: [message(scope, "old-report", "Frozen report in Office history")] });
      break;
    case "/lan-notifications":
      if (id === office) noticeReads++;
      if (id === office && noticeAvailable && !failedNoticeReads) {
        failedNoticeReads++;
        response.writeHead(503, { "Content-Type": "application/json" }).end(JSON.stringify({ error: "connection_failed" }));
        break;
      }
      json(id === office && noticeAvailable ? [{ conversation: lanNotice.conversation, item: lanNotice.item }] : []);
      break;
    case `/conversations/${lanNotice.conversation}`:
      json({ cursor: cursor(id, lanNotice.conversation), messages: [message(lanNotice.conversation, "notice", "Latest LAN approval")], permissions: ["view"] });
      break;
    case `/conversations/${lanNotice.conversation}/notification-items/${lanNotice.item}`:
      noticeItemReads++;
      json({ kind: "approval", status: "approved" });
      break;
    case "/conversations/created-session":
      json({ cursor: cursor(id, "created-session"), messages: [message("created-session", "hello", `Starter in ${name}`)], permissions: ["view"] });
      break;
    case "/search":
      if (id === studio && studioSearch) {
        const { wait, markStarted } = studioSearch;
        markStarted();
        void wait.then(() => { if (!response.destroyed) json({ messages: [] }); });
        break;
      }
      json({ messages: id === office && url.searchParams.get("q") === "frozen report" ? [message(scope, "old-report", "Frozen report")] : [] });
      break;
    case "/subscriptions":
      readJSON(request, ({ scopes }) => {
        if (id === office) {
          if (officeSubscriptions.length === 0) assert.equal(scopes[0]?.sequence, 23, "the stream starts at the first shell page");
          officeSubscriptions.push(scopes.map(({ scope }) => scope));
          officeSubscriptionCursors = scopes;
        }
        json({ id: "test-stream" });
      });
      break;
    case "/subscriptions/test-stream/events":
      response.writeHead(200, { "Content-Type": "text/event-stream" });
      response.write(": connected\n\n");
      if (id === office) {
        openedOfficeStreams++;
        response.write(`event: background_scopes\ndata: ${JSON.stringify(terminal ? [] : ["office-session"])}\n\n`);
        officeStreams.set(response, officeSubscriptionCursors);
        response.once("close", () => officeStreams.delete(response));
        resolveOfficeStream();
      } else if (id === studio) {
        studioStreams.add(response);
        response.once("close", () => studioStreams.delete(response));
      }
      break;
    case `/commands/${"d".repeat(32)}`:
      assert.equal(id, office);
      assert.equal(url.searchParams.get("expectedDataEpoch"), epoch);
      receiptLookups.push("d".repeat(32));
      json({ commandId: "d".repeat(32), conversationId: "office-background" });
      break;
    case "/devices":
      assert.equal(id, office);
      json({ authorizationVersion: directoryVersion, devices: [phone] });
      break;
    case "/uploads":
      readJSON(request, (upload) => { uploaded.set(upload.uploadId, upload); json({ offset: 0 }); });
      break;
    case "/commands":
      readJSON(request, (command) => {
        assert.equal(id, command.environmentId);
        if (command.type === "device.grant") {
          assert.equal(id, office);
          assert.equal(command.target, phone.id);
          assert.equal(command.payload.authorizationVersion, directoryVersion);
          directoryVersion++;
          phone.pending = false;
          if (command.payload.environmentPermissions) phone.environmentPermissions = command.payload.environmentPermissions;
          if (command.payload.bots) Object.assign(phone.bots, command.payload.bots);
          deviceGrants.push(command);
          json({ commandId: command.commandId });
        } else if (command.type === "conversation.stop" || command.type === "run.stop") {
          stopCommands.push(command);
          json({ commandId: command.commandId });
        } else if (command.type === "command.cancel") {
          cancelledQueue.push(command.payload.commandId);
          json({ commandId: command.commandId });
        } else if (command.type === "handoff.start") {
          handoffCommands.push(command);
          const receipt = { commandId: command.commandId, conversationId: command.target, messageId: "studio-user", workId: "studio-handoff-work" };
          if (command.payload.handoffId === "started-handoff") {
            response.writeHead(409, { "Content-Type": "application/json" }).end(JSON.stringify({ error: "handoff_already_started", receipt }));
          } else if (command.payload.handoffId === "fresh-handoff") {
            json(receipt);
          } else {
            handoffReceipts.set(command.commandId, receipt);
            response.writeHead(408, { "Content-Type": "application/json" }).end('{"error":"connection_failed"}');
          }
        } else if (command.type === "work.answer") {
          answerCommands.push(command);
          json({ commandId: command.commandId, workId: command.target });
        } else if (command.type === "message.send" && command.payload.editMessageId) {
          editCommands.push(command);
          if (studioEditResult === "accept" && command.payload.executionRevision === studioEditRevision) {
            json({ commandId: command.commandId, conversationId: command.target });
          } else {
            const failure = studioEditResult === "harness"
              ? { error: "edit_harness_mismatch", current: { requiredHarness: "codex" } }
              : { error: "command_conflict" };
            response.writeHead(409, { "Content-Type": "application/json" }).end(JSON.stringify(failure));
          }
        } else if (command.type === "message.send") {
          assert.equal(url.searchParams.get("sendMode"), "online");
          if (command.payload.workspaceRef === "old-workspace") {
            response.writeHead(409, { "Content-Type": "application/json" }).end('{"error":"execution_context_changed"}');
            return;
          }
          messageCommands.push(command);
          const newStudioRun = id === studio && !studioRunStarted;
          if (newStudioRun) studioRunStarted = true;
          json({ commandId: command.commandId, conversationId: command.target,
            ...(newStudioRun ? { runId: "studio-run", startedRun: true } : {}) });
        } else if (command.type === "bot.create") {
          commands.push(command);
          response.writeHead(502, { "Content-Type": "application/json" }).end('{"error":"connection_failed"}');
        } else if (command.type === "bot.delete") {
          assert.equal(id, studio);
          deletions.push(command);
          if (deletions.length === 1) {
            response.writeHead(409, { "Content-Type": "application/json" }).end('{"error":"bot_delete_busy"}');
          } else {
            const fromCursor = cursor(studio);
            deletedBotReceipt = { commandId: command.commandId, botId: command.target, botDeleted: true, committedCursor: ++studioShellSequence };
            const commit = { scope: "", fromCursor, throughCursor: cursor(studio), changes: [{ kind: "bot", id: command.target, revision: studioShellSequence }] };
            for (const stream of studioStreams) stream.write(`event: commit\ndata: ${JSON.stringify(commit)}\n\n`);
            response.writeHead(502, { "Content-Type": "application/json" }).end('{"error":"connection_failed"}');
          }
        } else {
          json({ commandId: command.commandId });
        }
      });
      break;
    default: {
      if (deletedBotReceipt && endpoint === `/commands/${deletedBotReceipt.commandId}`) {
        assert.equal(id, studio);
        assert.equal(url.searchParams.get("expectedDataEpoch"), epoch);
        json(deletedBotReceipt);
        break;
      }
      const creation = commands.find(({ commandId }) => endpoint === `/commands/${commandId}`);
      if (creation) {
        assert.equal(id, creation.environmentId);
        assert.equal(url.searchParams.get("expectedDataEpoch"), epoch);
        creationLookups.push(creation.commandId);
        if (creationLookups.length === 1) {
          response.writeHead(502, { "Content-Type": "application/json" }).end('{"error":"connection_failed"}');
        } else json({ commandId: creation.commandId, conversationId: "created-session" });
        break;
      }
      if (endpoint.startsWith("/commands/") && cancelledQueue.includes(endpoint.slice(10))) {
        assert.equal(url.searchParams.get("expectedDataEpoch"), epoch);
        json({ commandId: endpoint.slice(10), cancelled: true });
        break;
      }
      if (endpoint.startsWith("/commands/") && handoffReceipts.has(endpoint.slice(10))) {
        assert.equal(id, studio);
        assert.equal(url.searchParams.get("expectedDataEpoch"), epoch);
        handoffLookups.push(endpoint.slice(10));
        if (handoffLookups.length === 1) {
          response.writeHead(502, { "Content-Type": "application/json" }).end('{"error":"connection_failed"}');
        } else json(handoffReceipts.get(endpoint.slice(10)));
        break;
      }
      if (endpoint.startsWith("/commands/")) {
        response.writeHead(404, { "Content-Type": "application/json" }).end('{"error":"command_not_recorded"}');
        break;
      }
      const upload = /^\/uploads\/([a-f0-9]{32})(\/complete)?$/.exec(endpoint);
      if (!upload || !uploaded.has(upload[1])) {
        response.writeHead(404).end();
        break;
      }
      const record = uploaded.get(upload[1]);
      if (upload[2]) {
        assert.equal(createHash("sha256").update(record.bytes).digest("hex"), record.checksum);
        json({ fileId: "copied-file" });
      } else readBytes(request, (bytes) => { record.bytes = bytes; json({ offset: bytes.length }); });
      break;
    }
    }
    return true;
  }
  const seedLegacyPendingMessages = () => {
    const source = Buffer.from("attachment bytes");
    const uploadId = "9".repeat(32);
    cached.set(`${studioCache}/outbox-files/studio-session/${"4".repeat(32)}/${uploadId}`, source);
    const blocked = (id, text, reason) => ({ command: { ...command(id, text), environmentId: studio, target: "studio-session",
      payload: { text, workspaceRef: "old-workspace", executionRevision: 1 } }, attempted: true, blocked: reason });
    cached.set(studioOutbox, [...cached.get(studioOutbox),
      blocked("5", "Withdraw failed message", "command_rejected"),
      { ...blocked("4", "Resume previous message", "execution_context_changed"), attachments: [{ uploadId, name: "notes.txt", size: source.length,
        checksum: createHash("sha256").update(source).digest("hex") }] }]);
  };
  const terminalDetailCached = () => [...cached.entries()].some(([key, value]) =>
    key.endsWith("/detail/office-session") && value.messages?.some(({ value }) => value.text === "Final in Office"));
  const commitOffice = () => {
    const fromCursor = cursor(office);
    officeSequence++;
    const throughCursor = cursor(office);
    const commit = { scope: "", fromCursor, throughCursor, changes: [bot(office, "office-session")] };
    for (const stream of officeStreams.keys()) stream.write(`event: commit\ndata: ${JSON.stringify(commit)}\n\n`);
  };
  const disconnectOffice = (abrupt, commit = true) => {
    if (commit) commitOffice();
    for (const stream of officeStreams.keys()) {
      if (abrupt) setTimeout(() => stream.destroy(), 100);
      else stream.end();
    }
    return officeSequence;
  };
  const officeUsesCursors = (shell, detail) => [...officeStreams.values()].some((scopes) =>
    scopes.length === 2 && scopes[0].scope === "" && scopes[0].sequence === shell &&
    scopes[1].scope === "office-session" && scopes[1].sequence === detail);
  const officeResumedAt = (sequence) => officeUsesCursors(sequence, 23);
  const resetOfficeScope = (scope) => {
    assert.ok(officeStreams.size, "Office opened a stream before the reset");
    for (const stream of officeStreams.keys()) {
      stream.end(`event: reset_required\ndata: ${JSON.stringify({ scope })}\n\n`);
    }
  };
  const finishOffice = async () => {
    await officeStream;
    terminal = true;
    commitOffice();
    for (const stream of officeStreams.keys()) stream.write("event: background_scopes\ndata: []\n\n");
  };
  let studioLiveRevision = 0;
  const studioLiveRun = { runId: "studio-run", attemptEpoch: "studio-attempt", position: { id: "studio-live", beforeMessageId: "studio-user" }, status: "running", startByte: 0 };
  const commitStudioRunPhase = (phase) => {
    const scope = "studio-session";
    const fromCursor = cursor(studio, scope);
    const throughCursor = cursor(studio, scope, ++studioSequence);
    const changes = [{ kind: "run", id: studioLiveRun.runId, revision: studioSequence,
      value: { status: studioLiveRun.status, attemptEpoch: studioLiveRun.attemptEpoch, phase } }];
    const refreshedFile = { ...studioGallery[0], revision: studioSequence };
    const commit = { scope, fromCursor, throughCursor, changes: phase === "summarizing" ? [...changes, refreshedFile] : changes };
    for (const stream of studioStreams) stream.write(`event: commit\ndata: ${JSON.stringify(commit)}\n\n`);
  };
  const setStudioExecutionPaused = (executionPaused, view) => {
    const scope = "studio-session";
    const fromCursor = cursor(studio, scope);
    const throughCursor = cursor(studio, scope, ++studioSequence);
    const changes = [{ kind: "conversation", id: scope, revision: studioSequence,
      value: { view, executionPaused, executionRevision: studioEditRevision ?? (studioRunStarted ? 2 : 1) } }];
    for (const stream of studioStreams) stream.write(`event: commit\ndata: ${JSON.stringify({ scope, fromCursor, throughCursor, changes })}\n\n`);
  };
  const publishStudioFrames = async (frames) => {
    for (let i = 0; i < 100 && !studioStreams.size; i++) await new Promise((resolve) => setTimeout(resolve, 25));
    assert.ok(studioStreams.size, "Studio opened a live stream");
    for (const [name, chunk] of frames) {
      const runs = (Array.isArray(chunk) ? chunk : [chunk]).map(run => ({ ...studioLiveRun, ...run }));
      const frame = { scope: "studio-session", liveRevision: ++studioLiveRevision, runs };
      for (const stream of studioStreams) stream.write(`event: ${name}\ndata: ${JSON.stringify(frame)}\n\n`);
    }
  };
  const publishStudioProgress = (steps = []) => publishStudioFrames([
    ["live_snapshot", { text: "", steps, fromByte: 0, throughByte: 0 }],
  ]);
  const publishStudioNote = () => publishStudioFrames([
    ["live_delta", { text: "", fromByte: 0, throughByte: 0,
      steps: [{ kind: "note", target: "Found the record. Checking its details.", status: "reported" }, { kind: "command", status: "running" }] }],
  ]);
  const studioWorker = { runId: "studio-worker", attemptEpoch: "worker-attempt", parentId: "studio-run", worker: true, position: { id: "" },
    text: "", fromByte: 0, throughByte: 0, steps: [{ kind: "note", status: "reported", target: "Worker progress." }, { kind: "command", status: "running" }] };
  const publishStudioParentAndWorker = () => publishStudioFrames([["live_snapshot", [
    { text: "", fromByte: 0, throughByte: 0,
      steps: [{ kind: "note", target: "Checking the account before starting work.", status: "reported" }, { kind: "command", status: "running" }] },
    studioWorker,
  ]]]);
  const studioReading = { ...studioWorker, steps: [...studioWorker.steps.slice(0, 1), { kind: "read", status: "running" }] };
  const publishStudioWorkerReading = (status = "queued", steps = []) => publishStudioFrames([["live_snapshot", [
    { text: "", fromByte: 0, throughByte: 0 },
    studioReading,
    { runId: "studio-independent", status, steps, position: { id: "" }, text: "", fromByte: 0, throughByte: 0 },
  ]]]);
  const publishStudioWorkerOnly = () => publishStudioFrames([["live_snapshot", studioReading]]);
  const publishStudioLive = () => {
    const text = "Live in Studio ";
    const length = Buffer.byteLength(text);
    return publishStudioFrames([
      ["live_snapshot", { text, fromByte: 0, throughByte: length }],
      ["live_delta", { text: "🌙", fromByte: length, throughByte: length + 4 }],
    ]);
  };
  return { office, studio, epoch, commands, deletions, creationLookups, deviceGrants, messageCommands, editCommands, answerCommands, handoffCommands, handoffLookups, receiptLookups, handle, officeSubscriptions, officeReads, secondOfficeDetail, studioDraftWrites,
    disconnectOffice, officeResumedAt, officeUsesCursors, officeStreamCount: () => openedOfficeStreams, resetOfficeScope, finishOffice,
    terminalDetailCached, commitStudioRunPhase, setStudioExecutionPaused, publishStudioProgress, publishStudioNote, publishStudioLive, lanNotice, studioImageReads,
    publishStudioParentAndWorker, publishStudioWorkerReading, publishStudioWorkerOnly, stopCommands,
    upgradeOfficeDeletion: () => { officeCanDelete = true; },
    idleOutboxReads: () => idleOutboxReads,
    failedNoticeReads: () => failedNoticeReads,
    holdStudioSearch() {
      const { promise: wait, resolve } = Promise.withResolvers();
      let markStarted;
      const started = new Promise((ready, reject) => {
        const timeout = setTimeout(() => reject(Error("Studio search did not start")), 3000);
        markStarted = () => { clearTimeout(timeout); ready(); };
      });
      studioSearch = { wait, markStarted };
      return { started, release: () => { studioSearch = undefined; resolve(); } };
    },
    holdOfficeSavedHistory() {
      const key = `${officeCache}/history/office-session`;
      const recent = cached.get(`${officeCache}/detail/office-session`);
      assert.ok(recent);
      cached.set(key, { ...recent, savedAt: Date.now(), messages: [
        ...Array.from({ length: 600 }, (_, index) => message("office-session", `saved-${index}`, "Earlier saved Office message")),
        ...recent.messages,
      ] });
      const { promise: pending, resolve } = Promise.withResolvers();
      let reads = 0;
      officeSavedHistory = { pending, onRead: () => { reads++; } };
      return { reads: () => reads, release: () => { officeSavedHistory = undefined; cached.delete(key); resolve(); } };
    },
    holdNextOfficeRead(path, reply) {
      const { promise: started, resolve: markStarted } = Promise.withResolvers();
      const { promise: pending, resolve: release } = Promise.withResolvers();
      let closed = false;
      nextOfficeRead = { path, markStarted, pending, reply, markClosed: () => { closed = true; } };
      const observed = new Promise((resolve, reject) => {
        const timer = setTimeout(() => reject(Error(`Office did not request ${path}`)), 5000);
        void started.then(() => { clearTimeout(timer); resolve(); });
      });
      return { started: observed, release, aborted: () => closed };
    },
    pauseStudioProbe({ disconnect = false } = {}) {
      const { promise: pending, resolve } = Promise.withResolvers();
      const { promise: started, resolve: markStarted } = Promise.withResolvers();
      studioProbe = { pending, markStarted };
      if (disconnect) for (const stream of studioStreams) stream.end();
      const waitForStart = () => new Promise((ready, reject) => {
        const timer = setTimeout(() => reject(Error("Studio did not start reconnecting")), 3000);
        void started.then(() => { clearTimeout(timer); ready(); });
      });
      return { waitForStart, release: () => { studioProbe = undefined; resolve(); } };
    },
    seedPendingStudioReply() {
      const key = `${studioCache}/detail/studio-session`;
      const detail = cached.get(key);
      assert.ok(detail, "Studio has a cached conversation before reconnecting");
      const messages = detail.messages.map((row) => row.id === "studio-user" ? { ...row, value: { ...row.value, runId: "studio-run" } } : row);
      cached.set(key, { ...detail, messages, runs: [{ id: "studio-run", value: { status: "running" } }] });
    },
    includeStudioRunInDetail: () => { studioRunInDetail = true; },
    setStudioEdit: (revision, result, tail = "b") => { studioEditRevision = revision; studioEditResult = result; studioTail = tail; },
    announceLANNotice: () => { noticeAvailable = true; commitOffice(); },
    revokeOffice: () => { officeRevoked = true; commitOffice(); },
    noticeReceiptSaved: () => !!cached.get(officeCache + "/lan-notifications")?.items[lanNotice.item],
    lanNoticeReads: () => noticeReads, lanNoticeItemReads: () => noticeItemReads,
    readCounts: () => ({ roster: rosterReads, snapshots: snapshotReads }),
    groupStatus(active) {
      rosterReads++;
      return { name: "Local", environmentId: "local", members: active ? registry : [] };
    },
    seedLegacyPendingMessages, cancelledQueue, uploadedAttachment: () => [...uploaded.values()][0]?.bytes,
    officeOutboxEmpty: () => cached.get(officeOutbox)?.length === 0,
    setStudioReapproval: (waiting) => {
      studioNeedsReapproval = waiting;
      if (waiting) for (const stream of studioStreams) stream.end();
    },
    studioRecoveryCacheReset: () => studioRecoveryCacheReset,
    studioDraft: () => cached.get(studioDraft),
    studioHandoffAttempt: () => cached.get(`${studioCache}/draft/handoff/studio-session`),
    seedStudioHandoffAttempt: (attempt) => {
      cached.set(`${studioCache}/draft/handoff/studio-session`, attempt);
      cached.set(studioDraft, attempt.payload.text);
    },
    dropNextStudioEnqueueResponse: () => { dropStudioEnqueueResponse = true; },
    interruptedStudioEnqueue: () => interruptedStudioEnqueue,
    studioOutboxEmpty: () => cached.get(studioOutbox)?.every(({ command }) => command.expectedDataEpoch !== epoch),
    studioOldOutbox: () => cached.get(studioOutbox)?.find(({ command }) => command.expectedDataEpoch !== epoch) };
}

function readJSON(request, consume) {
  let body = "";
  request.setEncoding("utf8");
  request.on("data", (chunk) => { body += chunk; });
  request.on("end", () => consume(JSON.parse(body)));
}

function readBytes(request, consume) {
  const chunks = [];
  request.on("data", (chunk) => chunks.push(chunk));
  request.on("end", () => consume(Buffer.concat(chunks)));
}
