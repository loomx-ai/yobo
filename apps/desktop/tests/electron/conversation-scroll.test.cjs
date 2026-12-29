const assert = require("node:assert/strict");
const fs = require("node:fs");
const os = require("node:os");
const path = require("node:path");
const test = require("node:test");
const { setTimeout: delay } = require("node:timers/promises");
const { buildRenderer } = require("./renderer-build.cjs");

test("switching Bots restores the last reading position and follows the bottom through layout changes", async () => {
  const { app, BrowserWindow } = require("electron");
  const out = fs.mkdtempSync(path.join(os.tmpdir(), "yobo-conversation-scroll-"));
  let win;
  try {
    await buildRenderer({
      stdin: { loader: "tsx", resolveDir: path.resolve(__dirname, "../../src"), contents: `
        import { DeviceConnection } from "../../shared/device-sync";
        const now = new Date().toISOString();
        const bot = { id: "local", name: "Local", engine: "codex", model: "", color: "blue" };
        const bots = [bot, { ...bot, id: "other", name: "Other" }, ...Array.from({ length: 12 }, (_, index) =>
          ({ ...bot, id: "filler-" + index, name: "Bot " + index }))];
        const state = { settings: { theme: "light", language: "en", workdir: "/tmp" }, bots,
          conversations: bots.map(({ id }) => ({ id, botId: id, workdir: "/tmp" })),
          messages: Array.from({ length: 16 }, (_, index) => ({ id: "local-" + index, conversationId: "local",
            role: "assistant", text: "Local message " + index, created: now })), runs: [], routines: [], workItems: [],
          deliveries: [], approvals: [], tools: [], files: [], connectionRequests: [] };
        const host = { id: "host", name: "Host", profile: "lan", route: "http://127.0.0.1:1", publicKey: "host-key" };
        const cursor = (scope) => ({ environmentId: host.id, scope, sequence: 1, dataEpoch: "current", authorizationVersion: 1 });
        const remoteBot = { id: "remote-bot", kind: "bot", revision: 1,
          value: { name: "Remote", engine: "codex", model: "", color: "teal", conversationId: "remote", activeRuns: 0 } };
        const neighbor = { ...remoteBot, id: "neighbor-bot", value: { ...remoteBot.value, name: "Neighbor", conversationId: "neighbor" } };
        const message = (position, lines = 1) => ({ id: "remote-" + position, kind: "message", botId: remoteBot.id,
          conversationId: "remote", position: String(position).padStart(3, "0"), revision: 1,
          value: { role: "assistant", text: Array(lines).fill("Report " + position).join("\\n\\n"), created: now } });
        let messages = Array.from({ length: 12 }, (_, index) => message(index + 8));
        let refresh;
        window.pauseRemoteRefresh = (position) => {
          messages = [...messages, message(position, 20)];
          if (position === 21) messages.unshift(message(7, 10));
          refresh = new Promise((resolve) => { window.finishRemoteRefresh = resolve; });
        };
        DeviceConnection.open = async (environment) => ({
          environment,
          json: async (endpoint) => {
            if (endpoint === "/shell") return { cursor: cursor(""), name: host.name, bots: [remoteBot, neighbor], permissions: {} };
            if (endpoint === "/conversations/neighbor") return { cursor: cursor("neighbor"), botId: neighbor.id,
              messages: [], channel: false, before: "", permissions: [] };
            if (endpoint !== "/conversations/remote") throw Error("Unexpected device request: " + endpoint);
            await refresh;
            return { cursor: cursor("remote"), botId: remoteBot.id, messages, channel: false, before: "", permissions: [] };
          },
          stream: async (_cursors, _receive, signal, opened) => {
            opened();
            if (!signal.aborted) await new Promise((resolve) => signal.addEventListener("abort", resolve, { once: true }));
          },
        });
        const cache = new Map();
        window.addEventListener("error", (event) => console.error(event.error?.stack));
        window.desktop = { platform: "darwin" };
        window.EventSource = class { close() {} };
        window.fetch = async (url, options) => {
          if (String(url).split("?")[0] === "/v1/state") return Response.json({ sequence: 1, state, runtimes: [], streams: {} });
          if (url === "/v1/account") return Response.json({ userId: "", email: "", signingIn: false });
          if (url === "/v1/device-sync/group") return Response.json({ environmentId: "local-host", members: [host] });
          if (url.startsWith("/v1/device-sync/client/cache/")) {
            if (options.method === "PUT") cache.set(url, options.body);
            return cache.has(url) ? new Response(cache.get(url)) : new Response(null, { status: 404 });
          }
          return Response.json({});
        };
        void import("./main");
      ` },
      bundle: true, outfile: path.join(out, "app.js"), jsx: "automatic",
      define: { "process.env.NODE_ENV": '"production"' },
    });
    fs.writeFileSync(path.join(out, "index.html"), '<!doctype html><link rel="stylesheet" href="app.css"><div id="root"></div><script src="app.js"></script>');
    await app.whenReady();
    win = new BrowserWindow({ width: 1100, height: 800, show: false, webPreferences: { backgroundThrottling: false } });
    win.webContents.on("console-message", (event) => {
      if (event.level === "error") console.error(event.message);
    });
    await win.loadFile(path.join(out, "index.html"));
    const run = (script) => win.webContents.executeJavaScript(script);
    const waitFor = async (label, expression) => {
      const deadline = Date.now() + 5000;
      while (Date.now() < deadline) {
        if (await run(`!!(${expression})`)) return;
        await delay(20);
      }
      assert.fail("Timed out: " + label);
    };
    const remoteRow = "document.querySelector('.bot-row[aria-label^=Remote]')";
    const remote = "document.querySelector('.desktop-sync .transcript')";
    const local = "document.querySelector('.main:not([hidden]):not(.desktop-sync) .transcript')";
    const clickBot = (name) => run(`document.querySelector('.bot-row[aria-label="${name}"]').click()`);
    const paint = "new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)))";
    const readBottom = (transcript) => run(`(() => {
      const el = ${transcript};
      return el.scrollHeight - el.clientHeight - el.scrollTop;
    })()`);
    const readOffset = (transcript, message, scroll = false) => run(`(() => {
      const el = ${transcript};
      const row = el.querySelector('#chat-message-${message}');
      const offset = () => row.getBoundingClientRect().top - el.getBoundingClientRect().top;
      if (${scroll}) el.scrollTop += offset() + 10;
      return offset();
    })()`);
    await waitFor("remote Bot in the sidebar", remoteRow);
    await run(`${remoteRow}.click()`);
    await waitFor("initial remote history", `${remote}?.querySelector('[data-message-id=remote-19]')`);
    await run(paint);
    assert.ok((await readBottom(remote)) <= 1, "first visit is at the bottom");

    await clickBot("Neighbor · Host");
    await waitFor("other Bot on the same host", `${remote}?.querySelector('.intro-state')`);
    await run("window.pauseRemoteRefresh(20)");
    await run(`{
      // A late layout change can land before the scroll event from restoring the cached transcript.
      const expandLastReply = (event) => {
        if (event.target !== ${remote}) return;
        document.removeEventListener('scroll', expandLastReply, true);
        event.target.querySelector('[data-message-id=remote-19] .message-content').style.minHeight = '900px';
      };
      document.addEventListener('scroll', expandLastReply, true);
      ${remoteRow}.click();
    }`);
    await waitFor("cached history on return", `${remote}?.querySelector('[data-message-id=remote-19]')`);
    await run(paint);
    assert.equal(await run(`${remote}.querySelector('[data-message-id=remote-19] .message-content').style.minHeight`), "900px");
    const cachedDistance = await readBottom(remote);
    assert.ok(cachedDistance <= 1, `cached history stopped ${cachedDistance}px above the bottom`);
    await run("window.finishRemoteRefresh()");
    await waitFor("fresh remote history", `${remote}?.querySelector('[data-message-id=remote-20]')`);
    await run(paint);
    const distance = await readBottom(remote);
    assert.ok(distance <= 1, `refreshed history stopped ${distance}px above the bottom`);

    const [width, height] = win.getContentSize();
    win.setContentSize(width, height - 150);
    await waitFor("shorter window", `innerHeight === ${height - 150}`);
    await run(paint);
    assert.ok((await readBottom(remote)) <= 1, "resizing the viewport keeps the bottom visible");

    // Expand the last message and scroll up in the same frame.
    const remoteOffset = await run(`(() => {
      const el = ${remote};
      el.querySelector('[data-message-id=remote-20] .message-content').style.minHeight = '900px';
      const offset = () => el.querySelector('#chat-message-remote-12').getBoundingClientRect().top - el.getBoundingClientRect().top;
      el.scrollTop += offset() + 10;
      return offset();
    })()`);
    assert.ok(Math.abs(remoteOffset + 10) <= 1, "the remote conversation can be scrolled to the middle");
    await run(paint);
    assert.ok(Math.abs(await readOffset(remote, "remote-12") - remoteOffset) <= 1, "expanding a message keeps an upward scroll");
    await clickBot("Local");
    await waitFor("remote conversation unmounted again", `!${remote}`);
    await run("window.pauseRemoteRefresh(21)");
    await run(`${remoteRow}.click()`);
    await waitFor("cached reading position on return", `${remote}?.querySelector('[data-message-id=remote-20]')`);
    await run(paint);
    assert.ok(Math.abs(await readOffset(remote, "remote-12") - remoteOffset) <= 1, "cached history restores the reading position");
    await run("window.finishRemoteRefresh()");
    await waitFor("fresh history with earlier and newer messages", `${remote}?.querySelector('[data-message-id=remote-21]')`);
    await run(paint);
    assert.ok(Math.abs(await readOffset(remote, "remote-12") - remoteOffset) <= 1, "refresh preserves the same message on screen");

    await clickBot("Local");
    await waitFor("local conversation", `${local}?.querySelector('#chat-message-local-5')`);
    const localOffset = await readOffset(local, "local-5", true);
    assert.ok(Math.abs(localOffset + 10) <= 1, "the local conversation can be scrolled to the middle");
    await run(paint);
    await clickBot("Other");
    await waitFor("other conversation", `${local}?.querySelector('.intro-state')`);
    await clickBot("Local");
    await waitFor("local conversation on return", `${local}?.querySelector('#chat-message-local-5')`);
    await run(paint);
    assert.ok(Math.abs(await readOffset(local, "local-5") - localOffset) <= 1, "local Bots also restore the reading position");

    const sidebarList = "document.querySelector('.bot-list')";
    const scrollbars = await run(`(() => {
      const sidebar = document.querySelector('.sidebar').getBoundingClientRect();
      const resizer = document.querySelector('.sidebar-resizer').getBoundingClientRect();
      const list = ${sidebarList};
      const chat = ${local};
      return {
        listAtEdge: list.getBoundingClientRect().right === sidebar.right,
        chatAtEdge: chat.getBoundingClientRect().right === chat.closest('.main').getBoundingClientRect().right,
        resizerClearsThumb: resizer.left >= sidebar.right,
        bothOverflow: [list, chat].every(area => area.scrollHeight > area.clientHeight),
      };
    })()`);
    assert.deepEqual(scrollbars, { listAtEdge: true, chatAtEdge: true, resizerClearsThumb: true, bothOverflow: true });
    const visible = (area) => `${area}.hasAttribute('data-scrollbar-visible')`;
    const bothHidden = `!${visible(sidebarList)} && !${visible(local)}`;
    await waitFor("both scrollbars hide while idle", bothHidden);
    const point = await run(`(() => {
      const rect = ${sidebarList}.getBoundingClientRect();
      return { x: Math.round(rect.left + rect.width / 2), y: Math.round(rect.top + 20) };
    })()`);
    win.webContents.sendInputEvent({ type: "mouseMove", ...point });
    await waitFor("pointer entry reveals the sidebar scrollbar", visible(sidebarList));
    await waitFor("the sidebar scrollbar hides with a stationary pointer", bothHidden);
    win.webContents.sendInputEvent({ type: "mouseWheel", ...point, deltaY: -60 });
    await waitFor("wheel scrolling reveals the sidebar scrollbar", `${sidebarList}.scrollTop > 0 && ${visible(sidebarList)}`);
    await run(`(() => {
      for (const area of [${sidebarList}, ${local}]) {
        const limit = area.scrollHeight - area.clientHeight;
        area.scrollTop += area.scrollTop >= limit / 2 ? -40 : 40;
      }
    })()`);
    await waitFor("the sidebar and chat scrollbars both appear while scrolling", `${visible(local)} && ${visible(sidebarList)}`);
    if (process.env.YOBO_SCROLLBAR_SCREENSHOT_DIR) {
      fs.writeFileSync(path.join(process.env.YOBO_SCROLLBAR_SCREENSHOT_DIR, "scrollbars.png"), (await win.webContents.capturePage()).toPNG());
    }
    await waitFor("both scrollbars hide after scrolling", bothHidden);
    if (process.env.YOBO_SCROLLBAR_SCREENSHOT_DIR) {
      fs.writeFileSync(path.join(process.env.YOBO_SCROLLBAR_SCREENSHOT_DIR, "scrollbars-idle.png"), (await win.webContents.capturePage()).toPNG());
    }
    const thumb = await run(`(() => {
      const list = ${sidebarList};
      const rect = list.getBoundingClientRect();
      return { x: Math.round(rect.right - 2), y: Math.round(rect.top + (list.scrollTop + 50) * list.clientHeight / list.scrollHeight),
        scrollTop: list.scrollTop };
    })()`);
    win.webContents.sendInputEvent({ type: "mouseMove", x: thumb.x, y: thumb.y });
    win.webContents.sendInputEvent({ type: "mouseDown", x: thumb.x, y: thumb.y, button: "left", clickCount: 1 });
    win.webContents.sendInputEvent({ type: "mouseMove", x: thumb.x, y: thumb.y + 50, modifiers: ["leftButtonDown"] });
    win.webContents.sendInputEvent({ type: "mouseUp", x: thumb.x, y: thumb.y + 50, button: "left", clickCount: 1 });
    await waitFor("the scrollbar thumb can be dragged against the divider", `${sidebarList}.scrollTop > ${thumb.scrollTop}`);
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
