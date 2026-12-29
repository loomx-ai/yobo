import { useCallback, useEffect, useMemo, useState } from "react";
import { cache, SyncError, type CacheFence, type Cursor, type DeviceConnection, type HostModelCatalog } from "../../../../../shared/device-sync";
import type { ConversationCache } from "../../../platform/devices/conversation-cache";
import type { Connected } from "../../../platform/devices/session";
import { createCatalogCache } from "../../bots/models/model-catalog";

type StoredCatalog = Pick<Cursor, "dataEpoch" | "authorizationVersion"> & {
  models: HostModelCatalog["models"];
  runtimes?: HostModelCatalog["runtimes"];
};

// The session replaces its fence when the device cache is purged or restored.
const deviceCatalogs = new WeakMap<CacheFence, ReturnType<typeof createCatalogCache>>();

function catalogsFor(fence?: CacheFence) {
  if (!fence) return createCatalogCache();
  let catalogs = deviceCatalogs.get(fence);
  if (!catalogs) {
    catalogs = createCatalogCache();
    deviceCatalogs.set(fence, catalogs);
  }
  return catalogs;
}

async function fetchCatalog(connection: DeviceConnection, fence: CacheFence,
  cursor: Pick<Cursor, "scope" | "dataEpoch" | "authorizationVersion">, engine: string) {
  const { scope, dataEpoch, authorizationVersion } = cursor;
  try {
    const catalog = await connection.json<HostModelCatalog>(
      `/conversations/${encodeURIComponent(scope)}/models/${encodeURIComponent(engine)}`, undefined, AbortSignal.timeout(15_000));
    void cache<StoredCatalog>(connection.environment, "models/" + engine,
      { dataEpoch, authorizationVersion, models: catalog.models, runtimes: catalog.runtimes }, fence).catch(() => {});
    return catalog;
  } catch (error) {
    if (error instanceof SyncError && error.status === 404) throw Error("model_catalog_needs_update");
    if (error instanceof SyncError && (error.status === 403 || error.message === "model_catalog_unavailable")) throw error;
    throw Error("model_catalog_unavailable");
  }
}

export function usePreloadHostModels(current?: Connected) {
  const { connection, shell, fence } = current ?? {};
  useEffect(() => {
    if (!connection || !fence || !shell || shell.nextAfter) return;
    const catalogs = catalogsFor(fence);
    for (const { id, value } of shell.bots) {
      if (!value?.engine || !value.conversationId || catalogs.read(value.engine) ||
          !shell.permissions[id]?.includes("configure") || (value.migration && value.migration.owner.phase !== "active")) continue;
      const cursor = { ...shell.cursor, scope: value.conversationId };
      void catalogs.load(value.engine, () => fetchCatalog(connection, fence, cursor, value.engine)).catch(() => {});
    }
  }, [connection, shell, fence]);
}

export function useHostModelCatalog(access: ConversationCache, current: Connected, cursor: Cursor, engine?: string) {
  const { connection, fence } = current;
  const allowed = !!engine;
  const store = useMemo(() => catalogsFor(allowed ? fence : undefined), [fence, allowed]);
  const { scope, dataEpoch, authorizationVersion } = cursor;
  const [read, setRead] = useState<{ access: ConversationCache; engine: string; catalog: StoredCatalog | null }>();
  useEffect(() => {
    if (!engine || store.read(engine)?.catalog) return;
    let active = true;
    void access.entry<StoredCatalog>("models/" + engine).catch(() => undefined).then((catalog) => {
      if (!active) return;
      const current = catalog?.dataEpoch === dataEpoch && catalog.authorizationVersion === authorizationVersion;
      setRead({ access, engine, catalog: current ? catalog : null });
    });
    return () => { active = false; };
  }, [access, engine, dataEpoch, authorizationVersion, store]);

  const load = useCallback((target: string, refresh = false) =>
    store.load(target, async () => {
      if (!connection || !fence || !engine) throw Error("model_catalog_unavailable");
      return fetchCatalog(connection, fence, { scope, dataEpoch, authorizationVersion }, target);
    }, refresh), [store, connection, fence, engine, dataEpoch, authorizationVersion, scope]);

  const cached = !engine ? null : read?.access === access && read.engine === engine ? read.catalog : undefined;
  return { store, load, cached };
}
