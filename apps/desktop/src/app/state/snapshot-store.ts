import { isActive } from "../../../../shared/status.ts";
import type { Settings, Snapshot } from "../../../../shared/schema.ts";

type SnapshotState = {
  data?: Snapshot;
  settingsDraft: Partial<Settings>;
  offline: boolean;
  error: string;
};
type Events = { message: () => void; open: () => void; error: () => void };
type Dependencies = {
  connect: () => Promise<void>;
  read: () => Promise<Snapshot>;
  writeSettings: (settings: Settings) => Promise<Settings>;
  events: (sequence: number, handlers: Events) => () => void;
  poll?: (tick: () => void) => () => void;
};

// Owns server state for one mounted workspace. Invalidations share one read
// plus a trailing read. Each caller settles once a read covers its invalidation,
// even if more events keep arriving; the remaining work continues independently.
// Native EventSource reconnects itself; polling also retries failed setup.
export function createSnapshotStore(deps: Dependencies) {
  let state: SnapshotState = { settingsDraft: {}, offline: false, error: "" };
  const listeners = new Set<() => void>();
  let generation = 0;
  let running = false;
  let connected = false;
  let closeEvents: (() => void) | undefined;
  let cancelPoll: (() => void) | undefined;
  let flight: object | undefined;
  let requested = 0;
  let waiters: {
    revision: number;
    resolve: (snapshot: Snapshot) => void;
    reject: (error: Error) => void;
  }[] = [];
  let settingsVersion = 0;
  // Unlike read subscriptions, this queue survives stop/start. A PUT already
  // sent to the server cannot be cancelled by disposing a UI generation.
  let writes = Promise.resolve();
  let settingsNeedRefresh = false;
  const unsentWrites = new Map<number, (error: Error) => void>();
  let patchId = 0;
  const patches = new Map<number, Partial<Settings>>();
  const publish = (patch: Partial<SnapshotState>) => {
    state = { ...state, ...patch };
    for (const listener of listeners) listener();
  };
  const draft = () => Object.assign({}, ...patches.values()) as Partial<Settings>;
  const retry = () => {
    if (!running) return;
    requested++;
    readNext();
  };

  function settle(through: number, result?: Snapshot, error?: Error) {
    const ready = waiters.filter((waiter) => waiter.revision <= through);
    waiters = waiters.filter((waiter) => waiter.revision > through);
    for (const waiter of ready) {
      if (error) waiter.reject(error);
      else waiter.resolve(result!);
    }
  }

  function readNext() {
    if (!running || flight) return;
    const active = {};
    flight = active;
    const epoch = generation;
    const current = () => running && epoch === generation;
    let through = requested;
    void (async () => {
      try {
        if (!connected) {
          await deps.connect();
          if (!current()) return;
          connected = true;
        }
        // Everything requested before this read starts is covered by its result.
        through = requested;
        const version = settingsVersion;
        const result = await deps.read();
        if (!current()) return;
        // A settings response may have committed while this read was in flight.
        // Retain that response until a read started after the commit arrives.
        const ownerChanged = !!result.page?.instance && !!state.data?.page?.instance &&
          result.page.instance !== state.data.page.instance;
        if (ownerChanged) {
          closeEvents?.();
          closeEvents = undefined;
        }
        if (!state.data || ownerChanged || result.sequence >= state.data.sequence) {
          const data =
            version !== settingsVersion && state.data
              ? { ...result, state: { ...result.state, settings: state.data.state.settings } }
              : result;
          if (data !== state.data || state.offline || state.error) publish({ data, offline: false, error: "" });
        } else publish({ offline: false });
        if (!closeEvents) {
          closeEvents = deps.events(state.data!.sequence, {
            message: () => {
              if (current()) retry();
            },
            open: () => {
              if (current()) {
                publish({ offline: false });
                retry();
              }
            },
            error: () => {
              if (current()) publish({ offline: true });
            },
          });
        }
        settle(through, result);
      } catch (error) {
        if (!current()) return;
        const failure = error instanceof Error ? error : new Error(String(error));
        publish({ offline: true, ...(!state.data ? { error: failure.message } : {}) });
        settle(through, undefined, failure);
      } finally {
        if (flight === active) {
          flight = undefined;
          // Do not discard a late invalidation or keep completed callers waiting
          // for it. Start the next read independently of their promises.
          if (current() && requested > through) readNext();
        }
      }
    })();
  }

  function refresh(): Promise<Snapshot> {
    if (!running) return Promise.reject(new Error("Workspace synchronization is stopped"));
    return new Promise((resolve, reject) => {
      waiters.push({ revision: ++requested, resolve, reject });
      readNext();
    });
  }

  function start() {
    if (running) return;
    running = true;
    generation++;
    cancelPoll = deps.poll
      ? deps.poll(retry)
      : (() => {
          let timer: ReturnType<typeof setTimeout>;
          const schedule = () => {
            const active = state.data?.state.runs?.some(isActive);
            timer = setTimeout(() => { retry(); schedule(); }, active ? 1000 : 2500);
          };
          schedule();
          return () => clearTimeout(timer);
        })();
    retry();
  }

  function stop() {
    running = false;
    generation++;
    connected = false;
    closeEvents?.();
    closeEvents = undefined;
    cancelPoll?.();
    cancelPoll = undefined;
    flight = undefined;
    settle(requested, undefined, new Error("Workspace synchronization is stopped"));
    patches.clear();
    state = { ...state, settingsDraft: {} };
    settingsNeedRefresh = true;
    const stopped = new Error("Workspace synchronization is stopped");
    for (const reject of unsentWrites.values()) reject(stopped);
    unsentWrites.clear();
  }

  function saveSettings(patch: Partial<Settings>) {
    if (!running || !state.data) return Promise.reject(new Error("Settings are not loaded"));
    const id = ++patchId;
    const epoch = generation;
    const current = () => running && epoch === generation;
    const requireCurrent = () => {
      if (!current()) throw new Error("Workspace synchronization is stopped");
    };
    patches.set(id, patch);
    publish({ settingsDraft: draft() });
    let resolve!: () => void;
    let reject!: (error: Error) => void;
    const result = new Promise<void>((done, fail) => {
      resolve = done;
      reject = fail;
    });
    unsentWrites.set(id, reject);
    const saved = writes.then(async () => {
      requireCurrent();
      if (settingsNeedRefresh) {
        // A previous generation may have committed after this generation's
        // initial snapshot, including when its response was lost. Re-read after
        // that PUT settles before composing another whole settings document.
        await refresh();
        requireCurrent();
        settingsNeedRefresh = false;
      }
      unsentWrites.delete(id);
      const settings = await deps.writeSettings({ ...state.data!.state.settings, ...patch });
      // Report the actual outcome of a sent write to its caller, but never
      // publish its response into a different mounted generation.
      if (!current()) return;
      settingsVersion++;
      publish({ data: { ...state.data!, state: { ...state.data!.state, settings } } });
      await refresh().catch(() => {});
    });
    const cleanup = () => {
      unsentWrites.delete(id);
      patches.delete(id);
      if (current()) publish({ settingsDraft: draft() });
    };
    // Keep the internal chain attached to the real request even if stop() has
    // already rejected an unsent caller. Later generations cannot overtake it.
    writes = saved.then(
      () => {
        cleanup();
        resolve();
      },
      (error: Error) => {
        // A failed response does not prove that the server rejected the write.
        // Reconcile before another full-document PUT, including within a generation.
        settingsNeedRefresh = true;
        cleanup();
        reject(error);
      },
    );
    return result;
  }

  return {
    getSnapshot: () => state,
    subscribe: (listener: () => void) => {
      listeners.add(listener);
      return () => {
        listeners.delete(listener);
      };
    },
    start,
    stop,
    refresh,
    saveSettings,
  };
}
