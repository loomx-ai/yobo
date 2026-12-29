import { useCallback, useSyncExternalStore } from "react";
import { api } from "../../../../../shared/api.ts";
import type { DingTalkChannel } from "../../../../../shared/schema.ts";
import { dingTalkPath } from "./channel-model.ts";

type ChannelSnapshot = { rows?: DingTalkChannel[]; error?: string };
export type UpdateChannels = (rows: DingTalkChannel[]) => DingTalkChannel[];
type Dependencies = {
  read: (signal: AbortSignal) => Promise<DingTalkChannel[]>;
  poll: (tick: () => void) => () => void;
  visible: () => boolean;
  watchVisibility: (notify: () => void) => () => void;
};

export function createDingTalkChannelQuery(deps: Dependencies) {
  let state: ChannelSnapshot = {};
  let active: { controller: AbortController; done: Promise<void>; trailing?: Promise<void> } | undefined;
  let generation = 0;
  let stopPoll: (() => void) | undefined;
  let stopVisibility: (() => void) | undefined;
  const listeners = new Map<() => void, boolean>();

  function publish(next: ChannelSnapshot) {
    state = next;
    for (const listener of listeners.keys()) listener();
  }

  function read() {
    if (active) return active.done;
    const controller = new AbortController();
    const { signal } = controller;
    const done = Promise.resolve().then(async () => {
      try {
        if (signal.aborted) return;
        const rows = await deps.read(signal);
        if (!signal.aborted) publish({ rows });
      } catch (error) {
        if (signal.aborted) return;
        publish({ rows: state.rows, error: (error as Error).message });
        throw error;
      } finally {
        if (active?.controller === controller) active = undefined;
      }
    });
    active = { controller, done };
    return done;
  }

  function refresh(update?: UpdateChannels): Promise<void> {
    if (!listeners.size) return Promise.resolve();
    const flight = active;
    if (flight && !flight.trailing) {
      const lifetime = generation;
      // A read started before the mutation committed cannot publish its result.
      flight.controller.abort();
      flight.trailing = flight.done.catch(() => {}).then(() => {
        if (generation === lifetime) return read();
      });
    }
    if (update && state.rows) publish({ ...state, rows: update(state.rows) });
    return flight?.trailing ?? read();
  }

  function tick() {
    if (listeners.size && deps.visible() && !active) void read().catch(() => {});
  }

  function syncPoll() {
    const shouldPoll = deps.visible() && [...listeners.values()].some(Boolean);
    if (shouldPoll && !stopPoll) stopPoll = deps.poll(tick);
    if (!shouldPoll && stopPoll) {
      stopPoll();
      stopPoll = undefined;
    }
  }

  function subscribe(listener: () => void, poll: boolean) {
    const first = !listeners.size;
    const wasPolling = !!stopPoll;
    listeners.set(listener, poll);
    if (first) {
      stopVisibility = deps.watchVisibility(() => {
        syncPoll();
        tick();
      });
    }
    syncPoll();
    if (first || (!wasPolling && stopPoll)) tick();
    return () => {
      listeners.delete(listener);
      syncPoll();
      if (!listeners.size) {
        stopVisibility?.();
        stopVisibility = undefined;
        generation++;
        active?.controller.abort();
        active = undefined;
        state = {};
      }
    };
  }

  return { subscribe, getSnapshot: () => state, refresh };
}

const channels = createDingTalkChannelQuery({
  read: async (signal) => {
    const rows = await api<DingTalkChannel[]>(dingTalkPath, undefined, undefined, signal);
    if (!Array.isArray(rows)) throw Error("Request failed");
    return rows;
  },
  poll: (tick) => {
    const timer = setInterval(tick, 1800);
    return () => clearInterval(timer);
  },
  visible: () => document.visibilityState === "visible",
  watchVisibility: (notify) => {
    document.addEventListener("visibilitychange", notify);
    return () => document.removeEventListener("visibilitychange", notify);
  },
});

export function useDingTalkChannels(visible = true, poll = true) {
  const subscribe = useCallback((listener: () => void) =>
    visible ? channels.subscribe(listener, poll) : () => {}, [visible, poll]);
  const state = useSyncExternalStore(subscribe, channels.getSnapshot);
  return { ...state, refresh: channels.refresh };
}
