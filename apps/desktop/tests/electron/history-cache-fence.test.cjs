const assert = require("node:assert/strict");
const { createServer } = require("node:http");
const { setTimeout: timeout } = require("node:timers/promises");
const path = require("node:path");
const { app, BrowserWindow } = require("electron");
const { buildSync } = require("esbuild");

const server = createServer((_request, response) => response.end("<title>History cache test</title>"));
const bundle = buildSync({ stdin: { resolveDir: path.join(__dirname, "../../.."), contents: `
    export * from "./shared/device-sync.ts";
    export { historyManifestDigest } from "./desktop/src/platform/devices/history-download.ts";
    export { runDeviceSession } from "./desktop/src/platform/devices/session.ts";
    export { useDeviceHistorySearch } from "./desktop/src/features/devices/search.ts";
    export { createRoot } from "react-dom/client";
    export { createElement } from "react";
  ` }, bundle: true, write: false,
  platform: "browser", format: "iife", globalName: "deviceSync" }).outputFiles[0].text;

app.whenReady().then(async () => {
  await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve));
  const windows = [new BrowserWindow({ show: false }), new BrowserWindow({ show: false })];
  try {
    const url = "http://127.0.0.1:" + server.address().port;
    await Promise.all(windows.map(async (window) => {
      await window.loadURL(url);
      await window.webContents.executeJavaScript(`${bundle}; globalThis.sync = deviceSync;
        globalThis.environment = { profile: "test", id: "host-a", trusted: true };`);
    }));
    const [downloader, authorization] = windows.map((window) => async (script) => {
      const timer = new AbortController();
      try {
        return await Promise.race([
          window.webContents.executeJavaScript(script),
          timeout(8000, undefined, { signal: timer.signal }).then(() => { throw Error("Chromium step timed out: " + script.slice(0, 100)); }),
        ]);
      } finally { timer.abort(); }
    });
    await downloader(`(async () => {
      globalThis.historyFence = await sync.captureCacheFence(environment);
      await sync.cache(environment, "history-download/talk/pages/previous/0", ["old"], historyFence);
    })()`);
    await authorization(`sync.purgeCache(environment)`);
    assert.equal(await downloader(`sync.cache(environment, "history-download/talk/pages/previous/0")`), undefined);
    const blocked = await downloader(`sync.cache(environment, "history/talk", { savedAt: 1 }, historyFence)
      .then(() => "accepted", (error) => error.message)`);
    assert.equal(blocked, "access_revoked");
    assert.equal(await authorization(`sync.cache(environment, "history/talk")`), undefined);
    await authorization(`(async () => {
      const fresh = await sync.captureCacheFence(environment);
      await sync.cache(environment, "history/talk", { savedAt: 2 }, fresh);
    })()`);
    await downloader(`sync.purgeCacheIfCurrent(environment, historyFence)`);
    assert.deepEqual(await authorization(`sync.cache(environment, "history/talk")`), { savedAt: 2 });
    await downloader(`(async () => {
      const scoped = { ...environment, id: "epoch-check", profile: "lan" };
      const cursor = (scope, dataEpoch) => ({ environmentId: scoped.id, scope, dataEpoch, sequence: 1, authorizationVersion: 1 });
      const shell = { cursor: cursor("", "before"), bots: [], permissions: {} };
      const prior = await sync.captureCacheFence(scoped);
      await sync.cache(scoped, "shell", shell);
      await sync.cache(scoped, "history/talk", { savedAt: 1 });
      await sync.cache(scoped, "outbox-index", ["talk"]);
      await sync.cache(scoped, "outbox/talk", [{ command: { commandId: "old-command", expectedDataEpoch: "before" }, attempted: true }]);
      await sync.cache(scoped, "outbox-files/talk/old-command/file", new Uint8Array([10, 20]));
      await sync.cache(scoped, "draft/talk", "draft text");
      const controller = new AbortController();
      let state;
      sync.DeviceConnection.open = async () => ({
        json: async (endpoint) => {
          if (endpoint !== "/shell") throw Error("unexpected request " + endpoint);
          return { ...shell, cursor: cursor("", "after") };
        },
        stream: async () => { controller.abort(); },
      });
      const selection = { scope: "", signal: controller.signal };
      await sync.runDeviceSession(scoped, () => selection, () => state, (next) => { state = next; }, controller.signal, () => controller.abort());
      globalThis.epochReset = {
        shell: (await sync.cache(scoped, "shell")).cursor.dataEpoch,
        oldHistory: await sync.cache(scoped, "history/talk") === undefined,
        index: await sync.cache(scoped, "outbox-index"),
        outbox: await sync.cache(scoped, "outbox/talk"),
        attachment: Array.from(await sync.cache(scoped, "outbox-files/talk/old-command/file")),
        draft: await sync.cache(scoped, "draft/talk"),
        oldWrite: await sync.cache(scoped, "detail/talk", {}, prior).then(() => "accepted", (error) => error.message),
      };
      await sync.purgeCache(scoped);
      epochReset.outboxClearedAfterRevocation = await sync.cache(scoped, "outbox/talk") === undefined;
    })()`);
    assert.deepEqual(await downloader(`epochReset`), { shell: "after", oldHistory: true, index: ["talk"],
      outbox: [{ command: { commandId: "old-command", expectedDataEpoch: "before" }, attempted: true }],
      attachment: [10, 20], draft: "draft text", oldWrite: "access_revoked", outboxClearedAfterRevocation: true });

    for (const failure of ["detail", "subscription", "revoked", "grant-changed"]) {
      const result = await downloader(`(async () => {
        const failure = ${JSON.stringify(failure)};
        const scoped = { ...environment, id: "scope-" + failure };
        const cursor = { environmentId: scoped.id, scope: "", sequence: 1, dataEpoch: "current", authorizationVersion: 2 };
        const bot = (id) => ({ id, kind: "bot", revision: 1, value: { conversationId: id } });
        const shell = { cursor, bots: [bot("removed"), bot("other")], permissions: {} };
        const detail = { cursor: { ...cursor, scope: "removed" }, botId: "removed", messages: [], permissions: ["view"] };
        await sync.cache(scoped, "shell", shell);
        await sync.cache(scoped, "detail/removed", detail);
        await sync.cache(scoped, "history/removed", { ...detail, savedAt: 1 });
        await sync.cache(scoped, "detail/removed/message-text/content", "body");
        await sync.cache(scoped, "history/other", { savedAt: 2 });
        await sync.cache(scoped, "draft/other", "keep me");
        await sync.cache(scoped, "outbox/other", ["queued"]);
        await sync.cache(scoped, "outbox-index", ["other"]);
        await sync.cache(scoped, "outbox-files/other/command/file", new Uint8Array([7]));
        const controller = new AbortController();
        let state, denied = false, leaked = false;
        const subscriptions = [];
        const reject = () => { denied = true; throw new sync.SyncError(403, "access_revoked"); };
        sync.DeviceConnection.open = async () => ({
          json: async (path) => {
            if (path === "/shell") {
              if (!denied) return shell;
              if (failure === "revoked") reject();
              return { ...shell, cursor: { ...cursor, sequence: 2, authorizationVersion: failure === "grant-changed" ? 3 : 2 },
                bots: [bot("other")] };
            }
            if (path !== "/conversations/removed") throw Error(path);
            if (failure === "detail") reject();
            return detail;
          },
          stream: async (cursors) => {
            subscriptions.push(cursors.map(({ scope }) => scope));
            if (!denied) reject();
            controller.abort();
          },
        });
        const selection = { scope: "removed", signal: controller.signal };
        await sync.runDeviceSession(scoped, () => selection, () => state, (next) => {
          if (denied && (next.detail || next.shell?.bots.some(row => row.id === "removed"))) leaked = true;
          state = next;
          if (state.status === "Authorization required") controller.abort();
        }, controller.signal, () => controller.abort(), true);
        return {
          subscriptions, leaked, status: state.status,
          removed: await Promise.all(["history/removed", "detail/removed", "detail/removed/message-text/content"].map(key => sync.cache(scoped, key))),
          other: await Promise.all(["history/other", "draft/other", "outbox/other", "outbox-index", "outbox-files/other/command/file"]
            .map(async key => { const entry = await sync.cache(scoped, key); return entry instanceof Uint8Array ? Array.from(entry) : entry; })),
        };
      })()`);
      const revoked = failure === "revoked" || failure === "grant-changed";
      assert.deepEqual(result, {
        subscriptions: [...(failure === "detail" ? [] : [["", "removed"]]), ...(revoked ? [] : [[""]])],
        leaked: false, status: revoked ? "Authorization required" : "Online",
        removed: [undefined, undefined, undefined],
        other: revoked ? Array(5).fill(undefined) : [{ savedAt: 2 }, "keep me", ["queued"], ["other"], [7]],
      }, failure);
    }

    const search = await downloader(`(async () => {
      const entries = [{ ...environment, id: "search", profile: "peer-test", native: true }];
      const entry = entries[0];
      const root = sync.createRoot(document.body.appendChild(document.createElement("div")));
      const cursor = { environmentId: entry.id, scope: "", sequence: 1, dataEpoch: "current", authorizationVersion: 2 };
      const bot = id => ({ id, kind: "bot", revision: 1, value: { conversationId: id } });
      const hit = id => ({ id, botId: id, conversationId: id, value: { text: "match-" + id } });
      const connection = { environment: entry, route: "local", json: async () => ({ messages: [hit("old"), hit("added")] }) };
      const permissions = { old: ["view"] };
      const shell = { cursor, permissions, bots: [bot("old")] };
      const streamed = { ...shell, bots: [bot("old"), bot("added")] };
      const removed = { ...shell, bots: [bot("added")] };
      const realFetch = fetch;
      let offlineGrant = ["view"], results;
      globalThis.fetch = async (path) => {
        if (!path.includes("/client/cache/")) throw Error("Unexpected request");
        if (!path.endsWith("/history/added")) return new Response(null, { status: 404 });
        return Response.json({ cursor: { ...cursor, scope: "added" }, permissions: offlineGrant, messages: [hit("added")] });
      };
      function Search({ state }) {
        results = sync.useDeviceHistorySearch(entries, { search: state }, "match").map(hit => hit.text);
        return null;
      }
      const show = async (shell, online, expected) => {
        const state = { shell, connection: online ? connection : undefined };
        root.render(sync.createElement(Search, { state }));
        await new Promise(resolve => setTimeout(resolve, 350));
        for (let i = 0; i < 25 && results?.length !== expected; i++) await new Promise(resolve => setTimeout(resolve, 20));
        return results;
      };
      try {
        const values = [await show(shell, true, 1), await show(streamed, true, 2), await show(removed, true, 1),
          await show({ ...removed, permissions: { added: [] } }, true, 0), await show(removed, false, 1),
          await show({ ...removed, cursor: { ...cursor, authorizationVersion: 3 } }, false, 0)];
        offlineGrant = [];
        values.push(await show(removed, false, 0));
        return values;
      } finally { globalThis.fetch = realFetch; root.unmount(); }
    })()`);
    assert.deepEqual(search, [["match-old"], ["match-old", "match-added"], ["match-added"], [], ["match-added"], [], []]);

    const quota = await downloader(`(async () => {
      const scoped = { ...environment, id: "quota-check" };
      const size = 23 * 1024 * 1024;
      await sync.cache(scoped, "detail/seen", new Uint8Array(size));
      await sync.cache(scoped, "detail/stale", new Uint8Array(size));
      await new Promise((resolve) => setTimeout(resolve, 5));
      await sync.cache(scoped, "detail/seen");
      await sync.cache(scoped, "history/keep", { savedAt: 2 });
      await sync.cache(scoped, "outbox/keep", { commandId: "pending" });
      await sync.cache(scoped, "detail/new", new Uint8Array(size));
      const state = {
        seen: (await sync.cache(scoped, "detail/seen"))?.byteLength,
        stale: await sync.cache(scoped, "detail/stale") === undefined,
        latest: (await sync.cache(scoped, "detail/new"))?.byteLength,
        saved: (await sync.cache(scoped, "history/keep"))?.savedAt,
        pending: (await sync.cache(scoped, "outbox/keep"))?.commandId,
      };
      await sync.purgeCache(scoped);
      return state;
    })()`);
    assert.deepEqual(quota, { seen: 23 * 1024 * 1024, stale: true, latest: 23 * 1024 * 1024, saved: 2, pending: "pending" });
    await downloader(`(async () => {
      environment.profile = "lan";
      const cursor = (scope, sequence) => ({ environmentId: "host-a", scope, sequence, dataEpoch: "epoch-1", authorizationVersion: 1 });
      const bytes = new Uint8Array([1, 2, 3]);
      globalThis.newFileChecksum = await sync.sha256(bytes);
      const file = (id) => ({ id, kind: "file", botId: "bot", conversationId: "talk", revision: 1,
        value: { name: id, size: bytes.byteLength, checksum: newFileChecksum } });
      const message = (id) => ({ id, kind: "message", botId: "bot", conversationId: "talk", revision: 1, value: { text: id }});
      const detail = { cursor: cursor("talk", 12), workspaceRef: "workspace", executionRevision: 1, permissions: [],
        channel: false, before: "more", messages: [message("recent-message")], files: [file("recent-file")] };
      await sync.cache(environment, "history/talk", { ...detail, cursor: cursor("talk", 10), savedAt: 123, historyIncludesFiles: true,
        before: "", messages: [...detail.messages, message("older-message")], files: [...detail.files, file("older-file")] });
      let requests = 0;
      const controller = new AbortController();
      let lateResponse;
      const late = new Promise((resolve) => { lateResponse = resolve; });
      globalThis.releaseLateDetail = () => lateResponse({ ...detail, executionRevision: 2 });
      let readingLateDetail;
      globalThis.lateDetailStarted = new Promise((resolve) => { readingLateDetail = resolve; });
      globalThis.sessionStates = [];
      sync.DeviceConnection.open = async () => ({
        file: async (id, _file, _signal, source) => {
          if (source?.conversation !== "talk") throw Error("missing conversation scope for live file replay");
          if (id === "missing-file") throw new sync.SyncError(404, "file_version_missing");
          return bytes;
        },
        json: async (endpoint) => {
          if (endpoint === "/shell") return { cursor: cursor("", 12), bots: [], permissions: {} };
          if (++requests === 1) return detail;
          readingLateDetail();
          return late;
        },
        stream: async (cursors, onEvent) => {
          globalThis.reconnectCursors = cursors;
          await onEvent("commit", { scope: "talk", fromCursor: cursor("talk", 10), throughCursor: cursor("talk", 11),
            changes: [{ ...file("new-file"), revision: 11 }, { ...file("missing-file"), revision: 11 }] });
          await onEvent("commit", { scope: "talk", fromCursor: cursor("talk", 11), throughCursor: cursor("talk", 12),
            changes: [{ ...message("late-message"), revision: 12 }, { kind: "conversation", value: { executionRevision: 2 } }] });
        },
      });
      const publish = (next) => sessionStates.push({ status: next.status, detail: next.detail });
      const selection = { scope: "talk", signal: controller.signal };
      globalThis.sessionDone = sync.runDeviceSession(environment, () => selection, () => sessionStates.at(-1), publish, controller.signal,
        () => { publish({ status: "Authorization required" }); controller.abort(); });
    })()`);
    await downloader(`lateDetailStarted`);
    assert.deepEqual(await downloader(`reconnectCursors.map(({scope, sequence}) => [scope, sequence])`), [["", 12], ["talk", 10]]);
    const online = await downloader(`sessionStates.find((state) => state.status === "Online").detail`);
    assert.deepEqual(online.messages.map(({ id }) => id), ["recent-message", "older-message"]);
    assert.deepEqual(online.files.map(({ id }) => id), ["recent-file", "older-file"]);
    const replayed = await downloader(`sync.cache(environment, "history/talk")`);
    assert.deepEqual(replayed.files.map(({ id }) => id).sort(), ["missing-file", "new-file", "older-file", "recent-file"]);
    assert.deepEqual(replayed.missingFileIds, ["missing-file"]);
    assert.deepEqual(await downloader(`sync.cache(environment, "file/new-file/" + newFileChecksum).then((bytes) => Array.from(bytes))`), [1, 2, 3]);
    assert.equal(replayed.cursor.sequence, 11);
    await authorization(`environment.profile = "lan"; sync.purgeCache(environment)`);
    await downloader(`releaseLateDetail(); sessionDone`);
    assert.equal(await downloader(`sessionStates.at(-1).status`), "Authorization required");
    assert.equal(await downloader(`sessionStates.some((state) => state.detail?.messages.some(({id}) => id === "late-message"))`), false);
    assert.equal(await authorization(`sync.cache(environment, "history/talk")`), undefined);
    assert.equal(await authorization(`sync.cache(environment, "shell")`), undefined);

    await downloader(`(async () => {
      environment.profile = "lan";
      const cursor = (scope, sequence) => ({ environmentId: environment.id, scope, sequence, dataEpoch: "epoch-1", authorizationVersion: 1 });
      const detail = { cursor: cursor("talk", 20), before: "more", channel: false, permissions: ["files"],
        workspaceRef: "workspace", executionRevision: 1, messages: [], files: [] };
      const fileBytes = new Uint8Array([1, 2, 3]);
      const checksum = await sync.sha256(fileBytes);
      const record = (kind, id, position, value) => ({ kind, id, position, value, botId: "bot", conversationId: "talk", revision: 20 });
      const file = record("file", "offline-file", "1", { name: "offline.txt", size: fileBytes.length, checksum });
      const saved = { ...detail, cursor: cursor("talk", 10), before: "", savedAt: 100, historyIncludesFiles: true,
        messages: [record("message", "prior-message", "1", { text: "prior" })], files: [file] };
      await sync.cache(environment, "history/talk", saved);
      await sync.cache(environment, "file/" + file.id + "/" + checksum, fileBytes);
      let requests = 0;
      let fetchingPage;
      globalThis.resetPageStarted = new Promise((resolve) => { fetchingPage = resolve; });
      let servePage;
      const page = new Promise((resolve) => { servePage = resolve; });
      const items = [record("message", "snapshot-message", "2", { text: "snapshot" }), file];
      const manifestDigest = await sync.historyManifestDigest(items);
      globalThis.releaseResetPage = () => servePage({ before: "", items });
      const controller = new AbortController();
      let session;
      globalThis.resetHasFiles = false;
      sync.DeviceConnection.open = async () => ({
        json: async (endpoint, body) => {
          if (endpoint === "/shell") return { cursor: cursor("", 20), bots: [], permissions: {} };
          if (endpoint === "/conversations/talk") return detail;
          if (endpoint.endsWith("/history-snapshots")) {
            resetHasFiles = body.files;
            return { ...cursor("talk", 20), snapshotId: "replacement", deviceId: "device", files: body.files,
              firstPageToken: "first:replacement", manifestDigest };
          }
          if (endpoint.includes("?before=")) { fetchingPage(); return page; }
          if (endpoint.includes("?after=")) return { items: [], more: false };
          return { cursor: cursor("talk", 20) };
        },
        file: () => { throw Error("cached attachment should be reused"); },
        stream: async (_cursors, onEvent) => {
          if (++requests === 1) await onEvent("reset_required", {});
          else controller.abort();
        },
      });
      const selection = { scope: "talk", signal: controller.signal };
      globalThis.resetSessionDone = sync.runDeviceSession(environment, () => selection, () => session, (state) => { session = state; },
        controller.signal, () => controller.abort());
    })()`);
    await downloader(`resetPageStarted`);
    assert.equal(await downloader(`resetHasFiles`), true);
    assert.equal(await downloader(`sync.cache(environment, "history/talk").then((detail) => detail.savedAt)`), 100);
    await downloader(`releaseResetPage(); resetSessionDone`);
    const reset = await downloader(`sync.cache(environment, "history/talk")`);
    assert.equal(reset.cursor.sequence, 20);
    assert.deepEqual(reset.messages.map(({ id }) => id), ["snapshot-message"]);
    assert.deepEqual(reset.files.map(({ id }) => id), ["offline-file"]);
    assert.equal(reset.missingFiles, 0);

    const identity = await downloader(`(async () => {
      const controller = new AbortController();
      const stored = { cursor: { environmentId: environment.id, scope: "", sequence: 1, dataEpoch: "epoch-1", authorizationVersion: 1 }, bots: [] };
      await sync.cache(environment, "shell", stored);
      let current;
      sync.DeviceConnection.open = async () => { throw new sync.SyncError(409, "host_identity_changed"); };
      const selection = { scope: "", signal: controller.signal };
      await sync.runDeviceSession(environment, () => selection, () => current, (next) => { current = next; }, controller.signal,
        () => controller.abort());
      return { status: current.status, cleared: !await sync.cache(environment, "shell") };
    })()`);
    assert.deepEqual(identity, { status: "Host identity changed", cleared: true });

    await downloader(`(async () => {
      environment.profile = "native";
      environment.native = true;
      const realFetch = fetch;
      globalThis.sessionCacheIO = [];
      let recover = false;
      globalThis.fetch = async (url, init) => {
        if (!url.includes("/client/cache/")) return realFetch(url, init);
        sessionCacheIO.push(init.method ?? "GET");
        if (init.method === "DELETE") return new Response(null, { status: recover ? 204 : 503 });
        return new Response(JSON.stringify({ stale: !recover }));
      };
      globalThis.recoverNativeCache = () => { recover = true; };
      await sync.purgeCache(environment).catch(() => {});
    })()`);
    assert.equal(await downloader(`sync.cache(environment, "shell").then(() => "read", (error) => error.message)`), "storage_unavailable");
    assert.deepEqual(await downloader(`sessionCacheIO`), ["DELETE", "DELETE"]);
    await downloader(`recoverNativeCache(); sync.captureCacheFence(environment)`);
    assert.deepEqual(await downloader(`sync.cache(environment, "shell")`), { stale: false });
    assert.deepEqual(await downloader(`sessionCacheIO`), ["DELETE", "DELETE", "DELETE", "GET"]);
    console.log("history cache revocation, native purge recovery, full reconnect, and forced reset passed in Chromium");
  } finally {
    windows.forEach((window) => window.destroy());
    await new Promise((resolve) => server.close(resolve));
  }
}).then(() => app.exit(0), (error) => { console.error(error); app.exit(1); });
