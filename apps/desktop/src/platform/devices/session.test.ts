import { deepEqual, equal } from "node:assert/strict";
import { test } from "node:test";
import { setImmediate } from "node:timers/promises";
import { DeviceConnection, SyncError, type Commit, type Detail, type Environment, type Shell } from "../../../../shared/device-sync.ts";
import { activeConnectionStates, connectionKey, recentDetail, reconnectDetail, runDeviceSession, type Connected } from "./session.ts";

function selection(scope: string) {
  const value = { scope, signal: new AbortController().signal };
  return () => value;
}

test("the selected environment never projects another profile's state", () => {
  const lan: Environment = { id: "same-host", profile: "lan", name: "host", publicKey: "", routes: [], trusted: true };
  const account = { ...lan, profile: "owner" };
  const accountState: Connected = { status: "Online" };
  const states = { [connectionKey(account)]: accountState };
  equal(activeConnectionStates([account], states)[account.id], accountState);
  deepEqual(activeConnectionStates([lan], states), {});
});

test("persisted recent history keeps the latest page and a cursor for evicted messages", () => {
  const messages = Array.from({ length: 60 }, (_, index) => ({
    id: String(index), kind: "message", botId: "bot", revision: index, position: String(index),
  }));
  const detail = {
    cursor: { environmentId: "host", dataEpoch: "epoch", authorizationVersion: 1, scope: "talk", sequence: 60 },
    workspaceRef: "workspace", executionRevision: 1, permissions: [], channel: false, before: "", messages,
  };
  const recent = recentDetail(detail);
  equal(recent.messages.length, 50);
  equal(recent.before, "10");
  equal(recent.messages.at(-1)?.id, "59");
  equal(detail.messages.length, 60);
});


test("reconnecting saved history refreshes its command context without advancing the timeline cursor", () => {
  const previous: Detail = {
    cursor: { environmentId: "host", dataEpoch: "epoch", authorizationVersion: 1, scope: "talk", sequence: 6 },
    workspaceRef: "old-reference", workspaceLabel: "Project X", executionRevision: 2, permissions: ["view", "send"],
    channel: false, before: "", messages: [{ id: "saved", kind: "message", botId: "bot", revision: 1 }], savedAt: 10,
    editBase: { messageId: "saved", messageVersion: "message-version", tailVersion: "tail-version" },
  };
  const fresh: Detail = {
    ...previous, cursor: { ...previous.cursor, sequence: 10 }, messages: [], savedAt: undefined, editBase: undefined,
    workspaceRef: "new-reference", workspaceLabel: "Project Y", executionRevision: 3,
  };
  const merged = reconnectDetail(fresh, previous);
  equal(merged.cursor, previous.cursor);
  equal(merged.messages, previous.messages);
  equal(merged.savedAt, previous.savedAt);
  equal(merged.workspaceRef, fresh.workspaceRef);
  equal(merged.workspaceLabel, "Project Y");
  equal(merged.executionRevision, 3);
  equal(merged.editBase, undefined);
  equal(reconnectDetail({ ...fresh, workspaceLabel: undefined }, previous).workspaceLabel, undefined);
});

test("the open remote Bot loads DingTalk conversations when its channel count changes", async ({ mock }) => {
  const environment: Environment = { id: "host", name: "Host", publicKey: "", profile: "lan", routes: [], trusted: false };
  const cursor = { environmentId: "host", dataEpoch: "epoch", authorizationVersion: 1, scope: "talk", sequence: 1 };
  const shell: Shell = { name: "Host", cursor: { ...cursor, scope: "" }, permissions: {}, bots: [] };
  const detail: Detail = { cursor, botId: "bot", workspaceRef: "", executionRevision: 3,
    permissions: ["view"], channel: false, before: "", messages: [] };
  const dingTalkConversations = [{ id: "ding", created: "2026-12-02T01:00:00Z", kind: "direct" }];
  const connection = new DeviceConnection(environment, "https://host.test");
  let detailReads = 0;
  mock.method(DeviceConnection, "open", async () => connection);
  mock.method(connection, "json", async (path: string) => {
    if (path === "/shell") return shell;
    equal(path, "/conversations/talk");
    return ++detailReads === 1 ? detail : { ...detail, cursor: { ...cursor, sequence: 2 }, dingTalkConversations };
  });
  const stream: DeviceConnection["stream"] = async (_scopes, receive, signal, connected) => {
    connected?.();
    await receive("commit", { scope: cursor.scope, fromCursor: cursor, throughCursor: { ...cursor, sequence: 2 },
      changes: [{ id: "talk", kind: "conversation", botId: "bot", revision: 2,
        value: { executionRevision: 3, dingTalkConversationCount: 1 } }] });
    if (!signal.aborted) await new Promise<void>((resolve) => signal.addEventListener("abort", () => resolve(), { once: true }));
  };
  mock.method(connection, "stream", stream);
  Reflect.set(globalThis, "window", new EventTarget());
  Reflect.set(globalThis, "document", new EventTarget());
  let current: Connected = { status: "Connecting" };
  const controller = new AbortController();
  const session = runDeviceSession(environment, selection("talk"), () => current, (next) => { current = next; }, controller.signal, () => {});
  try {
    await setImmediate();
    equal(detailReads, 2);
    equal(current.status, "Online");
    equal(current.detail?.cursor.sequence, 2);
    deepEqual(current.detail?.dingTalkConversations, dingTalkConversations);
  } finally {
    controller.abort();
    await session;
    Reflect.deleteProperty(globalThis, "window");
    Reflect.deleteProperty(globalThis, "document");
  }
});

test("failed and stalled background snapshots leave the sidebar and open conversation online", async ({ mock }) => {
  mock.timers.enable({ apis: ["setTimeout"] });
  mock.method(Math, "random", () => 0.5);
  const environment: Environment = { id: "host", name: "Host", publicKey: "", profile: "lan", routes: [], trusted: false };
  const cursor = { environmentId: "host", dataEpoch: "epoch", authorizationVersion: 1, sequence: 1, scope: "" };
  const shell: Shell = { name: "Host", cursor, permissions: {}, bots: ["failed", "stalled"].map((id) => ({
    id, kind: "bot", botId: id, revision: 1,
    value: { name: id, conversationId: id, summary: "", unread: 0, engine: "", model: "", activeRuns: 1 },
  })) };
  const detail = (scope: string): Detail => ({ cursor: { ...cursor, scope }, workspaceRef: "", executionRevision: 1,
    permissions: ["view"], channel: false, before: "", messages: [] });
  const connection = new DeviceConnection(environment, "https://host.test");
  let resolveStalled!: (value: Detail) => void;
  const stalled = new Promise<Detail>((resolve) => { resolveStalled = resolve; });
  let releaseHeaders!: () => void;
  const pendingHeaders = new Promise<void>((resolve) => { releaseHeaders = resolve; });
  let probes = 0;
  let failedReads = 0;
  mock.method(DeviceConnection, "open", async () => { probes++; return connection; });
  mock.method(connection, "json", async (path: string) => {
    if (path === "/shell") return shell;
    if (path === "/conversations/stalled") return stalled;
    if (path === "/conversations/failed" && ++failedReads === 1) throw new SyncError(503, "subscription_unavailable");
    return detail(path.split("/").at(-1)!);
  });
  const subscriptions: { scopes: string[]; required?: number; receive: Parameters<DeviceConnection["stream"]>[1] }[] = [];
  const stream: DeviceConnection["stream"] = async (cursors, receive, signal, connected, required) => {
    subscriptions.push({ scopes: cursors.map(({ scope }) => scope), required, receive });
    if (subscriptions.length === 2) await pendingHeaders;
    connected?.();
    await receive("background_scopes", ["failed", "stalled"]);
    if (!signal.aborted) await new Promise<void>((resolve) => signal.addEventListener("abort", () => resolve(), { once: true }));
  };
  mock.method(connection, "stream", stream);
  Reflect.set(globalThis, "window", new EventTarget());
  Reflect.set(globalThis, "document", new EventTarget());
  const controller = new AbortController();
  const statuses: Connected["status"][] = [];
  let current: Connected = { status: "Connecting" };
  const session = runDeviceSession(environment, selection("selected"), () => current, (next) => {
    current = next;
    statuses.push(next.status);
  }, controller.signal, () => {}, true);
  try {
    await setImmediate();
    equal(current.connection, connection);
    equal(current.status, "Online");
    deepEqual(subscriptions.at(-1)?.scopes, ["", "selected"]);
    const receive = subscriptions[0].receive;
    const bot = shell.bots[0];
    await receive("commit", { scope: "", fromCursor: cursor, throughCursor: { ...cursor, sequence: 2 },
      changes: [{ ...bot, revision: 2, value: { ...bot.value, summary: "Sidebar update" } }] });
    const selected = detail("selected").cursor;
    await receive("commit", { scope: "selected", fromCursor: selected, throughCursor: { ...selected, sequence: 2 },
      changes: [{ id: "reply", kind: "message", botId: "selected", revision: 2, value: { text: "New reply" } }] });
    equal(current.shell?.bots[0].value?.summary, "Sidebar update");
    equal(current.detail?.messages[0].value?.text, "New reply");
    mock.timers.tick(750);
    await setImmediate();
    deepEqual(subscriptions.at(-1)?.scopes, ["", "selected", "failed"]);
    resolveStalled(detail("stalled"));
    await setImmediate();
    equal(subscriptions.length, 2);
    window.dispatchEvent(new Event("online"));
    releaseHeaders();
    await setImmediate();
    deepEqual(subscriptions.at(-1)?.scopes, ["", "selected", "failed", "stalled"]);
    equal(subscriptions.at(-1)?.required, 2);
    equal(current.detail?.messages[0].id, "reply");
    equal(probes, 1);
    equal(statuses.includes("Reconnecting") || statuses.includes("Offline"), false);
  } finally {
    controller.abort();
    releaseHeaders();
    resolveStalled(detail("stalled"));
    await session;
    Reflect.deleteProperty(globalThis, "window");
    Reflect.deleteProperty(globalThis, "document");
  }
});

for (const reason of ["configuration change", "cursor gap"]) {
  test(`a background ${reason} refreshes only that conversation`, async ({ mock }) => {
    const environment: Environment = { id: "host", name: "Host", publicKey: "", profile: "lan", routes: [], trusted: false };
    const cursor = { environmentId: "host", dataEpoch: "epoch", authorizationVersion: 1, sequence: 1, scope: "" };
    const shell: Shell = { name: "Host", cursor, permissions: {}, bots: [{ id: "bot", kind: "bot", botId: "bot", revision: 1,
      value: { name: "Bot", conversationId: "background", summary: "", unread: 0, engine: "", model: "", activeRuns: 1 },
    }] };
    const detail = (scope: string, sequence = 1, executionRevision = 1): Detail => ({ cursor: { ...cursor, scope, sequence },
      workspaceRef: "", executionRevision, permissions: ["view"], channel: false, before: "", messages: [] });
    const connection = new DeviceConnection(environment, "https://host.test");
    const paths: string[] = [];
    let probes = 0;
    let backgroundReads = 0;
    let releaseDetail!: () => void;
    const pausedDetail = new Promise<void>((resolve) => { releaseDetail = resolve; });
    mock.method(DeviceConnection, "open", async () => { probes++; return connection; });
    mock.method(connection, "json", async (path: string) => {
      paths.push(path);
      if (path === "/shell") return shell;
      if (path === "/conversations/selected") return detail("selected");
      equal(path, "/conversations/background");
      if (++backgroundReads === 1) return detail("background");
      await pausedDetail;
      return detail("background", 3, 2);
    });
    let advertised: Commit["fromCursor"][] = [];
    let send!: (batch: Commit) => Promise<void>;
    const stream: DeviceConnection["stream"] = async (cursors, receive, signal, connected) => {
      advertised = cursors;
      await receive("background_scopes", ["background"]);
      await new Promise<void>((resolve, reject) => {
        send = (batch) => receive("commit", batch).catch(reject);
        connected?.();
        if (signal.aborted) resolve();
        else signal.addEventListener("abort", () => resolve(), { once: true });
      });
    };
    mock.method(connection, "stream", stream);
    Reflect.set(globalThis, "window", new EventTarget());
    Reflect.set(globalThis, "document", new EventTarget());
    const controller = new AbortController();
    let current: Connected = { status: "Connecting" };
    const session = runDeviceSession(environment, selection("selected"), () => current, (next) => { current = next; },
      controller.signal, () => {}, true);
    try {
      await setImmediate();
      deepEqual(advertised.map(({ scope }) => scope), ["", "selected", "background"]);
      const background = detail("background").cursor;
      await send({ scope: "background", fromCursor: reason === "configuration change" ? background : { ...background, sequence: 2 },
        throughCursor: { ...background, sequence: 3 }, changes: reason === "cursor gap" ? [] : [{
          id: "background", kind: "conversation", botId: "bot", revision: 3, value: { executionRevision: 2 },
        }] });
      await setImmediate();
      deepEqual(advertised.map(({ scope }) => scope), ["", "selected"]);
      equal(backgroundReads, 2);
      equal(current.status, "Online");
      const selected = detail("selected").cursor;
      await send({ scope: "selected", fromCursor: selected, throughCursor: { ...selected, sequence: 2 }, changes: [] });
      equal(current.detail?.cursor.sequence, 2);
      releaseDetail();
      await setImmediate();
      deepEqual(advertised.map(({ scope, sequence }) => [scope, sequence]), [["", 1], ["selected", 2], ["background", 3]]);
      deepEqual(paths, ["/shell", "/conversations/selected", "/conversations/background", "/conversations/background"]);
      equal(probes, 1);
    } finally {
      controller.abort();
      releaseDetail();
      await session;
      Reflect.deleteProperty(globalThis, "window");
      Reflect.deleteProperty(globalThis, "document");
    }
  });
}

test("superseded selections keep the desktop stream within its background scope limit", async ({ mock }) => {
  const environment: Environment = { id: "host", name: "Host", publicKey: "", profile: "lan", routes: [], trusted: false };
  const cursor = { environmentId: "host", dataEpoch: "epoch", authorizationVersion: 1, scope: "", sequence: 1 };
  const background = Array.from({ length: 10 }, (_, index) => `active-${index}`);
  const shell: Shell = { name: "Host", cursor, permissions: {}, bots: [...background, "first"].map((id) => ({
    id, kind: "bot", botId: id, revision: 1,
    value: { name: id, conversationId: id, summary: "", unread: 0, engine: "", model: "", activeRuns: 1 },
  })) };
  const connection = new DeviceConnection(environment, "https://host.test");
  mock.method(DeviceConnection, "open", async () => connection);
  let held = false;
  let initialRead = true;
  mock.method(connection, "json", async (path: string, _body: undefined, signal: AbortSignal) => {
    if (path === "/shell") return shell;
    const scope = path.split("/").at(-1)!;
    if (scope === background[0]) {
      if (!initialRead) {
        held = true;
        return new Promise((_resolve, reject) => signal.addEventListener("abort", () => reject(signal.reason), { once: true }));
      }
      initialRead = false;
    }
    return { cursor: { ...cursor, scope }, permissions: ["view"], messages: [] };
  });
  const subscriptions: string[][] = [];
  let receive!: Parameters<DeviceConnection["stream"]>[1];
  const stream: DeviceConnection["stream"] = async (cursors, onEvent, signal, connected) => {
    receive = onEvent;
    subscriptions.push(cursors.map(({ scope }) => scope));
    connected?.();
    await receive("background_scopes", background);
    if (!signal.aborted) await new Promise<void>((resolve) => signal.addEventListener("abort", () => resolve(), { once: true }));
  };
  mock.method(connection, "stream", stream);
  Reflect.set(globalThis, "window", new EventTarget());
  Reflect.set(globalThis, "document", new EventTarget());
  let current: Connected = { status: "Connecting" };
  let change = new AbortController();
  let selected = { scope: "first", signal: change.signal };
  const select = (scope: string) => {
    const previous = change;
    change = new AbortController();
    selected = { scope, signal: change.signal };
    previous.abort();
  };
  const controller = new AbortController();
  const session = runDeviceSession(environment, () => selected, () => current,
    (next) => { current = next; }, controller.signal, () => {}, true);
  try {
    await setImmediate();
    deepEqual(subscriptions.at(-1), ["", "first", ...background]);
    const run = { runId: "work", attemptEpoch: "attempt", position: { id: "reply" }, status: "running",
      text: "A", startByte: 0, fromByte: 0, throughByte: 1 };
    await receive("live_snapshot", { scope: "first", liveRevision: 1, runs: [] });
    await receive("live_snapshot", { scope: background[0], liveRevision: 1, runs: [run] });
    const progress = { ...run, text: "B", fromByte: 1, throughByte: 2, steps: [{ kind: "note", target: "Checking details" }] };
    await receive("live_delta", { scope: background[0], liveRevision: 2, runs: [progress] });
    const view = { progressRunId: "work", progress: { work: { status: "running" } }, stopVersion: "current" };
    const fromCursor = { ...cursor, scope: background[0] };
    await receive("commit", { scope: background[0], fromCursor, throughCursor: { ...fromCursor, sequence: 2 },
      changes: [{ kind: "conversation", id: background[0], revision: 2, value: { view } }] });
    deepEqual(current.live, [], "background progress does not replace the foreground preview");
    select(background[0]);
    await setImmediate();
    equal(held, true);
    deepEqual(current.live, [{ ...progress, text: "AB", fromByte: 0 }], "show real progress before the detail request returns");
    deepEqual(current.detail?.view, view, "apply the owner's controls alongside the background progress");
    select("idle");
    await setImmediate();
    deepEqual(subscriptions.at(-1), ["", "idle", ...background]);
    equal(current.status, "Online");
    equal(current.detail?.cursor.scope, "idle");
    equal(current.live, undefined);
    await receive("live_snapshot", { scope: background[0], liveRevision: 1, runs: [] });
    select(background[0]);
    await setImmediate();
    deepEqual(current.live, [], "an empty snapshot on a new subscription clears the previous preview");
  } finally {
    controller.abort();
    await session;
    Reflect.deleteProperty(globalThis, "window");
    Reflect.deleteProperty(globalThis, "document");
  }
});


test("network recovery interrupts an outstanding route probe", async ({ mock }) => {
  const environment: Environment = { id: "host", name: "Host", publicKey: "", profile: "lan", routes: [], trusted: false };
  const shell: Shell = { name: "Host", cursor: { environmentId: "host", dataEpoch: "epoch", authorizationVersion: 1, scope: "", sequence: 1 }, permissions: {}, bots: [] };
  const connection = new DeviceConnection(environment, "https://host.test");
  let probes = 0;
  let firstProbe: AbortSignal | undefined;
  mock.method(DeviceConnection, "open", async (_environment: Environment, signal: AbortSignal) => {
    if (++probes > 1) return connection;
    firstProbe = signal;
    return new Promise<DeviceConnection>((_resolve, reject) => {
      signal.addEventListener("abort", () => reject(signal.reason), { once: true });
    });
  });
  mock.method(connection, "json", async () => shell);
  const stream: DeviceConnection["stream"] = async (_cursors, _receive, signal) => {
    if (!signal?.aborted) await new Promise<void>((resolve) => signal?.addEventListener("abort", () => resolve(), { once: true }));
  };
  mock.method(connection, "stream", stream);
  const browser = new EventTarget();
  Reflect.set(globalThis, "window", browser);
  Reflect.set(globalThis, "document", new EventTarget());
  let current: Connected = { status: "Connecting" };
  const controller = new AbortController();
  const session = runDeviceSession(environment, selection(""), () => current, (next) => { current = next; }, controller.signal, () => {});
  try {
    await setImmediate();
    equal(probes, 1);
    browser.dispatchEvent(new Event("online"));
    await setImmediate();
    equal(firstProbe?.aborted, true);
    equal(probes, 2);
    equal(current.status, "Online");
    equal(current.connection, connection);
  } finally {
    controller.abort();
    await session;
    Reflect.deleteProperty(globalThis, "window");
    Reflect.deleteProperty(globalThis, "document");
  }
});

for (const heldPath of ["/shell", "/shell?after=bot", "/conversations/talk"]) {
  test(`network recovery replaces a route with a pending ${heldPath} snapshot`, async ({ mock }) => {
    const environment: Environment = { id: "host", name: "Host", publicKey: "", profile: "lan", routes: [], trusted: false };
    const cursor = { environmentId: "host", dataEpoch: "epoch", authorizationVersion: 1, scope: "", sequence: 1 };
    const shell: Shell = { name: "Old route", cursor, permissions: {}, bots: [], nextAfter: "bot" };
    const detail: Detail = { cursor: { ...cursor, scope: "talk" }, workspaceRef: "new-directory", executionRevision: 3,
      permissions: ["view"], channel: false, before: "", messages: [] };
    const oldRoute = new DeviceConnection(environment, "https://old.test");
    const newRoute = new DeviceConnection(environment, "https://new.test");
    let probes = 0;
    let pending: AbortSignal | undefined;
    mock.method(DeviceConnection, "open", async () => ++probes === 1 ? oldRoute : newRoute);
    mock.method(oldRoute, "json", async (path: string, _body: undefined, signal: AbortSignal) => {
      if (path !== heldPath) return path === "/shell" ? { ...shell } : { ...shell, nextAfter: undefined };
      pending = signal;
      return new Promise((_resolve, reject) => {
        signal.addEventListener("abort", () => reject(new SyncError(403, "access_revoked")), { once: true });
      });
    });
    mock.method(newRoute, "json", async (path: string) => path === "/shell"
      ? { ...shell, name: "New route", nextAfter: undefined } : detail);
    const stream: DeviceConnection["stream"] = async (_cursors, _receive, signal) => {
      if (!signal.aborted) await new Promise<void>((resolve) => signal.addEventListener("abort", () => resolve(), { once: true }));
    };
    mock.method(newRoute, "stream", stream);
    const browser = new EventTarget();
    Reflect.set(globalThis, "window", browser);
    Reflect.set(globalThis, "document", new EventTarget());
    let current: Connected = { status: "Connecting" };
    const statuses: Connected["status"][] = [];
    const controller = new AbortController();
    const session = runDeviceSession(environment, selection("talk"), () => current, (next) => {
      current = next;
      statuses.push(next.status);
    }, controller.signal, () => {});
    try {
      await setImmediate();
      equal(probes, 1);
      equal(pending?.aborted, false);
      browser.dispatchEvent(new Event("online"));
      await setImmediate();
      equal(pending?.aborted, true);
      equal(probes, 2);
      equal(current.status, "Online");
      equal(current.connection, newRoute);
      equal(current.shell?.name, "New route");
      equal(current.detail?.workspaceRef, "new-directory");
      equal(statuses.includes("Authorization required"), false);
    } finally {
      controller.abort();
      await session;
      Reflect.deleteProperty(globalThis, "window");
      Reflect.deleteProperty(globalThis, "document");
    }
  });
}

test("a host reset rechecks device authorization promptly after a network outage", async ({ mock }) => {
  mock.timers.enable({ apis: ["setTimeout"] });
  mock.method(Math, "random", () => 0.5);
  const environment: Environment = { id: "host", name: "Host", publicKey: "", profile: "lan", routes: [], trusted: false };
  const shell: Shell = { name: "Host", cursor: { environmentId: "host", dataEpoch: "epoch", authorizationVersion: 1, scope: "", sequence: 1 }, permissions: {}, bots: [] };
  const connection = new DeviceConnection(environment, "https://host.test");
  let reachable = true;
  let revoked = false;
  mock.method(DeviceConnection, "open", async () => {
    if (!reachable) throw new TypeError("network unavailable");
    return connection;
  });
  mock.method(connection, "json", async () => {
    if (revoked) throw new SyncError(403, "access_revoked");
    return shell;
  });
  const stream: DeviceConnection["stream"] = async (_scopes, receive, _signal, connected) => {
    connected?.();
    if (revoked) await receive("reset_required", {});
    reachable = false;
    throw new TypeError("network unavailable");
  };
  mock.method(connection, "stream", stream);
  Reflect.set(globalThis, "window", new EventTarget());
  Reflect.set(globalThis, "document", new EventTarget());
  let current: Connected = { status: "Connecting" };
  const controller = new AbortController();
  const session = runDeviceSession(environment, selection(""), () => current, (next) => { current = next; }, controller.signal, () => {});
  try {
    await setImmediate();
    equal(current.status, "Reconnecting");
    mock.timers.tick(750);
    await setImmediate();
    equal(current.status, "Offline");
    reachable = true;
    revoked = true;
    mock.timers.tick(1500);
    await setImmediate();
    equal(current.status, "Resynchronizing");
    mock.timers.tick(750);
    await setImmediate();
    equal(current.status, "Authorization required");
    equal(current.shell, undefined);
  } finally {
    controller.abort();
    await session;
    Reflect.deleteProperty(globalThis, "window");
    Reflect.deleteProperty(globalThis, "document");
  }
});
