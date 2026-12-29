import assert from "node:assert/strict";
import test from "node:test";
import type { Settings, Snapshot } from "../../../../shared/schema.ts";
import { createSnapshotStore } from "./snapshot-store.ts";

const initial: Settings = {
  workdir: "/workspace",
  theme: "system",
  language: "system",
  codexPath: "",
  deepseekPath: "",
  qoderPath: "",
  opencodePath: "",
  defaultEngine: "codex",
};
function snapshot(sequence = 1, settings = initial): Snapshot {
  return {
    sequence,
    runtimes: [],
    streams: {},
    state: {
      appInstalls: [], connections: [], connectionGrants: [], connectionRequests: [], connectorIntents: [], connectorReceipts: [],
      routines: [], workItems: [], deliveries: [], environmentHold: "",
      settings: { ...settings },
      bots: [],
      conversations: [],
      messages: [],
      runs: [],
      files: [],
      approvals: [],
      tools: [],
    },
  };
}
function deferred<T>() {
  let resolve!: (value: T) => void;
  let reject!: (error: Error) => void;
  const promise = new Promise<T>((done, fail) => {
    resolve = done;
    reject = fail;
  });
  return { promise, resolve, reject };
}
const settled = () => new Promise<void>((resolve) => setImmediate(resolve));
function fixture(overrides: Partial<Parameters<typeof createSnapshotStore>[0]> = {}) {
  let handlers!: Parameters<Parameters<typeof createSnapshotStore>[0]["events"]>[1];
  let tick!: () => void;
  let closes = 0;
  let cancelled = 0;
  let opens = 0;
  let server = snapshot();
  const store = createSnapshotStore({
    connect: async () => {},
    read: async () => server,
    writeSettings: async (settings) => {
      server = snapshot(server.sequence + 1, settings);
      return settings;
    },
    events: (_sequence, callbacks) => {
      handlers = callbacks;
      opens++;
      return () => {
        closes++;
      };
    },
    poll: (callback) => {
      tick = callback;
      return () => {
        cancelled++;
      };
    },
    ...overrides,
  });
  return {
    store,
    events: () => handlers,
    tick: () => tick(),
    counts: () => ({ opens, closes, cancelled }),
  };
}

test("SSE bursts, polling and explicit refresh share a read and one trailing read", async () => {
  const reads: ReturnType<typeof deferred<Snapshot>>[] = [];
  const f = fixture({
    read: () => {
      const next = deferred<Snapshot>();
      reads.push(next);
      return next.promise;
    },
  });
  f.store.start();
  await settled();
  reads[0].resolve(snapshot(1));
  await settled();
  f.events().message();
  await settled();
  for (let i = 0; i < 20; i++) f.events().message();
  f.tick();
  const refresh = f.store.refresh();
  assert.equal(reads.length, 2);
  reads[1].resolve(snapshot(2));
  await settled();
  assert.equal(reads.length, 3);
  reads[2].resolve(snapshot(3));
  await refresh;
  assert.equal(reads.length, 3);
  assert.equal(f.store.getSnapshot().data?.sequence, 3);
  f.store.stop();
});

test("a reconnect refreshes state, stale snapshots cannot roll it back, and disposal closes all sources", async () => {
  let next = snapshot(8);
  const f = fixture({ read: async () => next });
  f.store.start();
  await settled();
  f.events().error();
  assert.equal(f.store.getSnapshot().offline, true);
  next = snapshot(9);
  f.events().open();
  await settled();
  assert.equal(f.store.getSnapshot().data?.sequence, 9);
  assert.equal(f.store.getSnapshot().offline, false);
  next = snapshot(2);
  await f.store.refresh();
  assert.equal(f.store.getSnapshot().data?.sequence, 9);
  const state = f.store.getSnapshot();
  f.store.stop();
  const stopped = f.store.getSnapshot();
  f.events().message();
  f.events().open();
  f.events().error();
  await settled();
  assert.equal(f.store.getSnapshot(), stopped);
  assert.equal(stopped.data, state.data);
  assert.deepEqual(f.counts(), { opens: 1, closes: 1, cancelled: 1 });
});

test("late connection/read completions cannot create a source or publish after disposal", async () => {
  for (const phase of ["connect", "read"] as const) {
    const pending = deferred<Snapshot>();
    const f = fixture(
      phase === "connect"
        ? {
            connect: async () => {
              await pending.promise;
            },
          }
        : { read: () => pending.promise },
    );
    let updates = 0;
    f.store.subscribe(() => {
      updates++;
    });
    f.store.start();
    await settled();
    f.store.stop();
    pending.resolve(snapshot(99));
    await settled();
    assert.equal(updates, 0, phase);
    assert.equal(f.store.getSnapshot().data, undefined, phase);
    assert.deepEqual(f.counts(), { opens: 0, closes: 0, cancelled: 1 });
  }
});

test("polling retries failed session setup and a restarted store ignores the prior generation", async () => {
  let attempts = 0;
  const f = fixture({
    connect: async () => {
      if (++attempts === 1) throw Error("offline");
    },
  });
  f.store.start();
  await settled();
  assert.equal(f.store.getSnapshot().error, "offline");
  f.tick();
  await settled();
  assert.equal(f.store.getSnapshot().data?.sequence, 1);
  assert.equal(f.store.getSnapshot().error, "");
  const old = f.events();
  f.store.stop();
  f.store.start();
  await settled();
  old.error();
  assert.equal(f.store.getSnapshot().offline, false);
  assert.equal(attempts, 3);
  f.store.stop();
});

test("queued settings retain optimistic edits and compose from the latest successful save", async () => {
  let server = snapshot();
  const first = deferred<Settings>();
  const calls: Settings[] = [];
  const f = fixture({
    read: async () => server,
    writeSettings: async (settings) => {
      calls.push(settings);
      if (calls.length === 1) await first.promise;
      server = snapshot(server.sequence + 1, settings);
      return settings;
    },
  });
  f.store.start();
  await settled();
  const dark = f.store.saveSettings({ theme: "dark" });
  const english = f.store.saveSettings({ language: "en" });
  const light = f.store.saveSettings({ theme: "light" });
  await settled();
  assert.equal(calls.length, 1);
  assert.deepEqual(f.store.getSnapshot().settingsDraft, { theme: "light", language: "en" });
  first.resolve(calls[0]);
  await Promise.all([dark, english, light]);
  assert.deepEqual(
    calls.map((settings) => settings.theme),
    ["dark", "dark", "light"],
  );
  assert.equal(server.state.settings.language, "en");
  assert.equal(server.state.settings.workdir, initial.workdir);
  assert.deepEqual(f.store.getSnapshot().settingsDraft, {});
  f.store.stop();
});

test("a failed settings patch does not block later writes or leak rejected fields", async () => {
  const calls: Settings[] = [];
  let server = snapshot();
  const f = fixture({
    read: async () => server,
    writeSettings: async (settings) => {
      calls.push(settings);
      if (settings.workdir === "/missing") throw Error("Directory not found");
      server = snapshot(server.sequence + 1, settings);
      return settings;
    },
  });
  f.store.start();
  await settled();
  const rejected = f.store.saveSettings({ workdir: "/missing" });
  const accepted = f.store.saveSettings({ language: "en" });
  await assert.rejects(rejected, /Directory not found/);
  await accepted;
  assert.equal(calls[1].workdir, initial.workdir);
  assert.equal(f.store.getSnapshot().data?.state.settings.language, "en");
  assert.deepEqual(f.store.getSnapshot().settingsDraft, {});
  f.store.stop();
});

test("a read started before a settings commit cannot overwrite the committed preference", async () => {
  const pending = deferred<Snapshot>();
  let reads = 0;
  const f = fixture({
    read: async () =>
      ++reads === 2
        ? pending.promise
        : snapshot(1, reads === 1 ? initial : { ...initial, theme: "dark" }),
    writeSettings: async (settings) => settings,
  });
  f.store.start();
  await settled();
  const reading = f.store.refresh();
  const saving = f.store.saveSettings({ theme: "dark" });
  await settled();
  const observed: string[] = [];
  const unsubscribe = f.store.subscribe(() => {
    observed.push(f.store.getSnapshot().data!.state.settings.theme);
  });
  pending.resolve(snapshot(1));
  await Promise.all([reading, saving]);
  assert.ok(observed.length > 0);
  assert.ok(observed.every((theme) => theme === "dark"));
  assert.equal(f.store.getSnapshot().data?.state.settings.theme, "dark");
  unsubscribe();
  f.store.stop();
});

test("continuous invalidations do not hold a covered refresh or the settings queue hostage", async () => {
  let server = snapshot();
  const pending: { result: Snapshot; read: ReturnType<typeof deferred<Snapshot>> }[] = [];
  let started = false;
  const writes: Settings[] = [];
  const f = fixture({
    read: async () => {
      if (!started) {
        started = true;
        return server;
      }
      const read = deferred<Snapshot>();
      pending.push({ result: structuredClone(server), read });
      return read.promise;
    },
    writeSettings: async (settings) => {
      writes.push(settings);
      server = snapshot(server.sequence + 1, settings);
      return settings;
    },
  });
  f.store.start();
  await settled();
  let refreshed = false;
  const refresh = f.store.refresh().then(() => {
    refreshed = true;
  });
  await settled();
  f.events().message(); // A new event arrives before every outstanding read resolves.
  pending[0].read.resolve(pending[0].result);
  await settled();
  assert.equal(refreshed, true, "the caller completes while a newer read remains pending");
  assert.equal(pending.length, 2, "the trailing invalidation is still read");
  await refresh;

  let saved = false;
  const dark = f.store.saveSettings({ theme: "dark" }).then(() => {
    saved = true;
  });
  const english = f.store.saveSettings({ language: "en" });
  await settled();
  assert.equal(writes.length, 1);
  f.events().message();
  pending[1].read.resolve(pending[1].result);
  await settled();
  f.events().message();
  pending[2].read.resolve(pending[2].result);
  await settled();
  assert.equal(saved, true, "a covered settings save completes during a continuous stream");
  assert.equal(writes.length, 2, "the next queued write can start without waiting for silence");
  assert.equal(writes[1].theme, "dark");
  f.events().message();
  pending[3].read.resolve(pending[3].result);
  await settled();
  f.events().message();
  pending[4].read.resolve(pending[4].result);
  await Promise.all([dark, english]);
  assert.equal(f.store.getSnapshot().data?.state.settings.language, "en");
  f.store.stop();
  // This final read existed because no invalidation was thrown away. Its late
  // result is harmless after disposal and has no abandoned caller promise.
  pending[5].read.resolve(pending[5].result);
});

test("restarting keeps in-flight settings writes serialized and refreshes their committed fields", async () => {
  let server = snapshot();
  const first = deferred<void>();
  const calls: Settings[] = [];
  const f = fixture({
    read: async () => structuredClone(server),
    writeSettings: async (settings) => {
      calls.push(settings);
      if (calls.length === 1) await first.promise;
      server = snapshot(server.sequence + 1, settings);
      return settings;
    },
  });
  f.store.start();
  await settled();
  const dark = f.store.saveSettings({ theme: "dark" });
  await settled();
  f.store.stop();
  f.store.start();
  await settled();
  assert.equal(
    f.store.getSnapshot().data?.state.settings.theme,
    initial.theme,
    "restart can initially read before the old write commits",
  );
  const english = f.store.saveSettings({ language: "en" });
  await settled();
  assert.equal(calls.length, 1, "the new generation cannot overtake an in-flight PUT");
  first.resolve();
  await Promise.all([dark, english]);
  assert.equal(
    calls[1].theme,
    "dark",
    "the next write composes against the committed server value",
  );
  assert.equal(server.state.settings.theme, "dark");
  assert.equal(server.state.settings.language, "en");
  f.store.stop();
});

test("a restarted owner can restore an earlier cursor and replaces the previous event subscription", async () => {
  const page = (instance: string, seq: number) => ({ ...snapshot(seq), page: { instance, conversation: "", base: instance } });
  let next = page("first", 9);
  const f = fixture({ read: async () => next });
  f.store.start();
  await settled();
  next = page("first", 3);
  await f.store.refresh();
  assert.equal(f.store.getSnapshot().data?.sequence, 9);
  next = page("second", 2);
  await f.store.refresh();
  assert.equal(f.store.getSnapshot().data?.sequence, 2);
  assert.equal(f.counts().opens, 2);
  assert.equal(f.counts().closes, 1);
  f.store.stop();
});

test("stop rejects unsent settings changes without releasing the in-flight write", async () => {
  let server = snapshot();
  const first = deferred<void>();
  const calls: Settings[] = [];
  const f = fixture({
    read: async () => structuredClone(server),
    writeSettings: async (settings) => {
      calls.push(settings);
      if (calls.length === 1) await first.promise;
      server = snapshot(server.sequence + 1, settings);
      return settings;
    },
  });
  f.store.start();
  await settled();
  const dark = f.store.saveSettings({ theme: "dark" });
  const cancelled = f.store.saveSettings({ workdir: "/must-not-be-sent" });
  const cancellation = assert.rejects(cancelled, /stopped/i);
  await settled();
  f.store.stop();
  await cancellation;
  assert.equal(
    calls.length,
    1,
    "queued changes reject even while the previous PUT is still pending",
  );
  f.store.start();
  await settled();
  const english = f.store.saveSettings({ language: "en" });
  await settled();
  assert.equal(calls.length, 1);
  first.resolve();
  await Promise.all([dark, english]);
  assert.equal(calls.length, 2);
  assert.equal(server.state.settings.workdir, initial.workdir);
  assert.equal(server.state.settings.theme, "dark");
  assert.equal(server.state.settings.language, "en");
  f.store.stop();
});

test("a failed old-generation response requires an authoritative read before the next PUT", async () => {
  let server = snapshot();
  const first = deferred<void>();
  const calls: Settings[] = [];
  let rejectRefresh = false;
  const f = fixture({
    read: async () => {
      if (rejectRefresh) throw Error("offline read");
      return structuredClone(server);
    },
    writeSettings: async (settings) => {
      calls.push(settings);
      if (calls.length === 1) {
        await first.promise;
        // The response can fail after the server has committed the mutation.
        server = snapshot(server.sequence + 1, settings);
        throw Error("lost response");
      }
      server = snapshot(server.sequence + 1, settings);
      return settings;
    },
  });
  f.store.start();
  await settled();
  const old = f.store.saveSettings({ theme: "dark" });
  const oldFailure = assert.rejects(old, /lost response/);
  await settled();
  f.store.stop();
  f.store.start();
  await settled();
  rejectRefresh = true;
  const newer = f.store.saveSettings({ language: "en" });
  const blockedWrite = assert.rejects(newer, /offline read/);
  first.resolve();
  await Promise.all([oldFailure, blockedWrite]);
  assert.equal(
    calls.length,
    1,
    "never send a whole settings document from an unverified stale base",
  );
  rejectRefresh = false;
  await f.store.saveSettings({ language: "en" });
  assert.equal(calls[1].theme, "dark");
  assert.equal(server.state.settings.language, "en");
  f.store.stop();
});
