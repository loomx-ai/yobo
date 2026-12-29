const assert = require("node:assert/strict");
const fs = require("node:fs");
const os = require("node:os");
const path = require("node:path");
const test = require("node:test");
const { app, BrowserWindow } = require("electron");
const { buildRenderer } = require("./renderer-build.cjs");

test("migrated outboxes survive restart, cancellation failures and repeated returns to a local draft", async () => {
  const out = fs.mkdtempSync(path.join(os.tmpdir(), "yobo-migration-drafts-"));
  let win;
  try {
    await buildRenderer({
      stdin: { loader: "tsx", resolveDir: path.resolve(__dirname, "../../src"), contents: `
        import { createRoot } from "react-dom/client";
        import { App } from "./app/App";
        import { DeviceConnection, sha256 } from "../../shared/device-sync";
        const owner = { identity: "moved", version: 1, proof: "signed", phase: "active",
          address: { environmentId: "local", conversationId: "chat", botId: "bot" } };
        const state = { settings: { theme: "light", language: "en", workdir: "/tmp" },
          bots: [{ id: "bot", name: "Local", engine: "codex", model: "", color: "blue" }],
          conversations: [{ id: "chat", botId: "bot", workdir: "/tmp" }], migrationBots: { bot: { owner, routines: 0 } },
          messages: [], runs: [], routines: [], workItems: [], deliveries: [], approvals: [], tools: [], files: [], connectionRequests: [] };
        const host = { id: "host", name: "Host", profile: "peer-fixture", route: "", publicKey: "host-key" };
        const cursor = (scope) => ({ environmentId: host.id, scope, sequence: 1, dataEpoch: "epoch", authorizationVersion: 1 });
        const remote = { id: "previous", kind: "bot", revision: 1, value: { name: "Previous", engine: "codex", model: "",
          color: "teal", conversationId: "old", activeRuns: 0, migration: { owner: { ...owner, phase: "retired" }, routines: 0 } } };
        const queue = ["First", "Second", "Delivered"].map((text) => ({
          command: { commandId: "fixture-command-" + text, environmentId: host.id, expectedDataEpoch: "epoch", target: "old",
            type: "message.send", payload: { text, workspaceRef: "dir" } }, attempted: true, blocked: "migration_read_only" }));
        const cache = new Map([["outbox/old", queue]]);
        window.queue = () => cache.get("outbox/old");
        window.posts = [];
        window.removed = [];
        const bytes = new TextEncoder().encode("queued attachment");
        HTMLAnchorElement.prototype.click = function() { window.downloaded = this.download; };
        let lost = false;
        DeviceConnection.open = async (environment) => ({
          environment,
          json: async (endpoint, command) => {
            if (endpoint === "/shell") return { cursor: cursor(""), name: host.name, bots: [remote], permissions: {} };
            if (endpoint === "/conversations/old") return { cursor: cursor("old"), botId: remote.id,
              messages: [], channel: false, permissions: ["view", "files"] };
            if (endpoint === "/commands") {
              posts.push({ type: command.type, id: command.payload.commandId, blocked: window.queue().find(
                (item) => item.command.commandId === command.payload.commandId)?.blocked });
              if (!lost) { lost = true; throw new TypeError("Lost cancellation response"); }
              return { commandId: command.commandId };
            }
            if (endpoint.startsWith("/commands/")) {
              const commandId = endpoint.split("/")[2].split("?")[0];
              return { commandId, conversationId: "old", cancelled: commandId !== "fixture-command-Delivered" };
            }
            throw Error("Unexpected device request " + endpoint);
          },
          stream: async (_cursors, _receive, signal, opened) => {
            opened();
            if (!signal.aborted) await new Promise(resolve => signal.addEventListener("abort", resolve, { once: true }));
          },
        });
        window.desktop = { platform: "darwin" };
        window.EventSource = class { close() {} };
        window.fetch = async (url, options) => {
          if (url.split("?")[0] === "/v1/state") return Response.json({ sequence: 1, state, runtimes: [], streams: {} });
          if (url === "/v1/account") return Response.json({ userId: "", email: "", signingIn: false });
          if (url === "/v1/device-sync/group") return Response.json({ environmentId: "local", members: [host] });
          if (url.startsWith("/v1/device-sync/client/cache/")) {
            const key = url.split("/host/")[1];
            if (options.method === "DELETE") { window.removed.push(key); return new Response(); }
            if (key.startsWith("outbox-files/")) return new Response(bytes, { headers: { "Content-Type": "application/octet-stream" } });
            if (options.method === "PUT") cache.set(key, JSON.parse(options.body));
            return cache.has(key) ? Response.json(cache.get(key)) : new Response(null, { status: 404 });
          }
          return Response.json({});
        };
        window.button = (label, message) => [...document.querySelectorAll("button")].find(button =>
          !button.disabled && button.textContent === label && (!message || button.closest("article")?.querySelector("p")?.textContent === message));
        window.field = () => document.querySelector(".main:not([hidden]):not(.desktop-sync) .mention-editor");
        const root = createRoot(document.getElementById("root"));
        let key = 0;
        window.restart = () => root.render(<App key={++key} />);
        sha256(bytes).then(checksum => {
          for (const item of queue.slice(1)) item.attachments = [{
            uploadId: "upload", name: item.command.payload.text + ".txt", size: bytes.byteLength, checksum,
          }];
          restart();
        });
      ` },
      bundle: true, outfile: path.join(out, "app.js"), jsx: "automatic",
      define: { "process.env.NODE_ENV": '"production"' },
    });
    fs.writeFileSync(path.join(out, "index.html"), '<!doctype html><div id="root"></div><script src="app.js"></script>');
    await app.whenReady();
    win = new BrowserWindow({ width: 1100, height: 800, show: false,
      webPreferences: { partition: "migration-drafts", backgroundThrottling: false } });
    win.webContents.on("console-message", (event) => { if (event.level === "error") console.error(event.message); });
    await win.loadFile(path.join(out, "index.html"));
    const run = script => win.webContents.executeJavaScript(script);
    const wait = predicate => run(`(async () => {
      for (let i = 0; i < 200; i++) {
        if (${predicate}) return;
        await new Promise(resolve => setTimeout(resolve, 20));
      }
      throw Error(${JSON.stringify(predicate)} + " | " + document.body.textContent.slice(0, 500));
    })()`);
    const click = async (label, message = "") => {
      const expression = `button(${JSON.stringify(label)}, ${JSON.stringify(message)})`;
      await wait(expression);
      await run(expression + ".click()");
    };
    const review = () => click("Review messages queued on the previous device");
    const restore = message => click("Restore to the migrated draft", message);
    await review();
    await restore("First");
    await wait("document.querySelector('.error-toast')?.textContent.includes('Lost cancellation response')");
    assert.equal(await run("window.queue()[0].attempted"), true);
    await run("restart()");
    await wait("field()?.isContentEditable");
    await run("field().textContent = 'Local'; field().dispatchEvent(new Event('input', { bubbles: true }))");
    await review();
    await restore("First");
    await wait("field()?.textContent === 'Local\\n\\nFirst'");
    await review();
    await click("Back to the migrated conversation");
    await wait("field()?.textContent === 'Local\\n\\nFirst'");
    await review();
    await restore("Second");
    await wait("field()?.textContent === 'Local\\n\\nFirst\\n\\nSecond'");
    await review();
    await restore("Delivered");
    await wait("button('Remove saved copy', 'Delivered') && !button('Restore to the migrated draft', 'Delivered')");
    assert.deepEqual(await run("window.removed"), []);
    await click("Second.txt", "Second");
    await wait("window.downloaded === 'Second.txt'");
    await click("Remove saved copy", "Delivered");
    await wait("window.queue().length === 2 && window.removed.length === 1");
    await click("Back to the migrated conversation");
    await wait("field()?.textContent === 'Local\\n\\nFirst\\n\\nSecond'");
    await run("restart()");
    await wait("field()?.textContent === ''");
    await review();
    await restore("First");
    await wait("field()?.textContent === 'First'");
    assert.deepEqual(await run("posts"), ["First", "First", "Second", "Delivered"].map(id => ({
      type: "command.cancel", id: "fixture-command-" + id, blocked: "migration_draft",
    })));
    await review();
    await click("Remove saved copy", "First");
    await click("Remove saved copy", "Second");
    await wait("window.queue().length === 0 && window.removed.length === 2");
    assert.deepEqual(await run("window.removed"), ["Delivered", "Second"].map(id => "outbox-files/old/fixture-command-" + id + "/"));
    await click("Back to the migrated conversation");
    await wait("field()?.textContent === 'First' && !button('Review messages queued on the previous device')");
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
