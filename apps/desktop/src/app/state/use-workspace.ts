import { workspaceReader } from "./workspace-reader";
import { useCallback, useEffect, useState, useSyncExternalStore } from "react";
import { api, request } from "../../../../shared/api";
import type { Settings } from "../../../../shared/schema";
import { createSnapshotStore } from "./snapshot-store";
import { usageAction } from "../../platform/desktop";

export function useWorkspace() {
  const [reader] = useState(() => workspaceReader((path, tag) => request(path, undefined, "GET", undefined, tag)));
  const [store] = useState(() =>
    createSnapshotStore({
      connect: async () => {
        await api("/session", {});
      },
      read: reader.read,
      writeSettings: (settings) => api<Settings>("/settings", settings, "PUT"),
      events: (sequence, handlers) => {
        const source = new EventSource("/v1/events?after=" + sequence);
        source.onmessage = handlers.message;
        source.onopen = handlers.open;
        source.onerror = handlers.error;
        return () => source.close();
      },
    }),
  );
  const state = useSyncExternalStore(store.subscribe, store.getSnapshot);
  useEffect(() => {
    store.start();
    return store.stop;
  }, [store]);
  const selectPage = useCallback((id: string, target?: string, artifacts?: string) => {
    if (reader.select(id, target, artifacts)) {
      const started = performance.now();
      void store.refresh().then(() => usageAction(`load/${Math.round(performance.now() - started)}`)).catch(() => usageAction("conversation/history_failed"));
    }
  }, [reader, store]);
  const navigate = useCallback((direction: "older" | "newer" | "latest") => {
    reader[direction]();
    usageAction("feature/history");
    return store.refresh().then(result => { usageAction("conversation/history_loaded"); return result; }, error => {
      usageAction("conversation/history_failed");
      throw error;
    });
  }, [reader, store]);
  return { ...state, selectPage, navigate, refresh: store.refresh, saveSettings: store.saveSettings };
}
