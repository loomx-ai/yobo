import {
  assertCacheFence, cache, captureCacheFence, clearCacheSection, mergeRows, purgeCacheIfCurrent, sha256, SyncError,
  type CacheFence, type Cursor, type Detail, type DeviceConnection, type Environment, type Message, type Row, type SharedFile,
} from "../../../../shared/device-sync.ts";

import { readMessageRows } from "../../../../shared/device-sync-text.ts";

type Snapshot = {
  snapshotId: string; deviceId: string; sequence: number; files: boolean;
  dataEpoch: string; authorizationVersion: number; manifestDigest: string; firstPageToken: string;
};
type SavedPages = { snapshotId: string; count: number };
type Progress = Snapshot & SavedPages & { before: string; pageDone: boolean; reuse?: SavedPages };
type HistoryDownloadProgress = { pages: number; records: number; files?: number; totalFiles?: number };
type Page = { items: (Row & { unchanged?: true })[]; before: string };
type HistoryStore = {
  read<T>(name: string): Promise<T | undefined>;
  write<T>(name: string, value: T): Promise<void>;
  clear(prefix: string): Promise<void>;
  assertCurrent(): Promise<void>;
};

const key = (item: Row) => item.kind + "/" + item.id;
const pagePrefix = (snapshot: SavedPages) => `pages/${snapshot.snapshotId}/`;
const checksumPattern = /^[a-f0-9]{64}$/;
const expired = (error: unknown) => error instanceof SyncError && error.status === 410 && error.message === "snapshot_expired";

function hasManifest(snapshot: Snapshot) {
  return typeof snapshot.manifestDigest === "string" && checksumPattern.test(snapshot.manifestDigest) &&
    typeof snapshot.firstPageToken === "string" && snapshot.firstPageToken.length > 0;
}

export function historyManifestDigest(rows: Row[]) {
  const utf8 = new TextEncoder();
  const fields = rows.map((row) => {
    const file = row.kind === "file" ? row.value as SharedFile | undefined : undefined;
    if (!row.id || !row.position || !Number.isSafeInteger(row.revision) || row.revision <= 0 ||
        (row.kind === "file" && (!file || !Number.isSafeInteger(file.size) || file.size < 0 || typeof file.checksum !== "string")))
      throw Error("The host returned an invalid history manifest entry.");
    return [row.kind, row.id, row.position, String(row.revision), file ? String(file.size) : "", file?.checksum ?? ""]
      .map((field) => `${utf8.encode(field).length}:${field}`).join("");
  });
  return sha256(utf8.encode(fields.join("")));
}

function sameScope(current: Cursor, incoming: Cursor) {
  return current.environmentId === incoming.environmentId && current.scope === incoming.scope &&
    current.dataEpoch === incoming.dataEpoch && current.authorizationVersion === incoming.authorizationVersion;
}

export const historyCacheLock = (environment: Environment, conversation: string) =>
  `yobo/history/${environment.profile}/${environment.id}/${conversation}`;

export async function downloadHistory(environment: Environment, connection: Pick<DeviceConnection, "file" | "json">,
  detail: Detail, files: boolean, signal: AbortSignal, onProgress: (progress: HistoryDownloadProgress) => void, sessionFence?: CacheFence) {
  const fence = sessionFence ?? await captureCacheFence(environment);
  const assertCurrent = async () => {
    signal.throwIfAborted();
    await assertCacheFence(environment, fence);
    signal.throwIfAborted();
  };
  const store: HistoryStore = {
    read: (name) => cache(environment, name, undefined, fence, signal),
    write: async (name, value) => {
      signal.throwIfAborted();
      if (await cache(environment, name, value, fence, signal) === undefined) throw new SyncError(403, "access_revoked");
    },
    clear: (prefix) => clearCacheSection(environment, prefix, fence),
    assertCurrent,
  };
  return navigator.locks.request(historyCacheLock(environment, detail.cursor.scope), { signal }, async () => {
    try {
      return await runHistoryDownload(connection, store, detail, files, signal, onProgress);
    } catch (error) {
      if (error instanceof SyncError && (error.status === 403 || error.message === "data_epoch_changed")) {
        await purgeCacheIfCurrent(environment, fence);
      }
      throw error;
    }
  });
}

export async function runHistoryDownload(connection: Pick<DeviceConnection, "json" | "file">,
  store: HistoryStore, detail: Detail, files: boolean, signal: AbortSignal, onProgress: (progress: HistoryDownloadProgress) => void) {
  const { scope, dataEpoch, authorizationVersion } = detail.cursor;
  const path = `/conversations/${encodeURIComponent(scope)}/history-snapshots`;
  const staging = "history-download/" + scope + "/";
  const readPages = async (pages: SavedPages) => {
    const rows: Row[] = [];
    for (let i = 0; i < pages.count; i++) {
      await store.assertCurrent();
      const previous = await store.read<Row[]>(staging + pagePrefix(pages) + i);
      if (!previous) return undefined;
      rows.push(...previous);
    }
    return rows;
  };
  const create = async (old?: Progress): Promise<Progress> => {
    const snapshot = await connection.json<Snapshot>(path, { expectedDataEpoch: dataEpoch,
      expectedAuthorizationVersion: authorizationVersion, files }, signal);
    if (snapshot.dataEpoch !== dataEpoch || snapshot.authorizationVersion !== authorizationVersion || snapshot.files !== files ||
        !snapshot.deviceId || !snapshot.snapshotId || !Number.isSafeInteger(snapshot.sequence))
      throw new SyncError(403, "history_authorization_changed");
    if (!hasManifest(snapshot)) throw Error("The host did not return a history manifest.");
    let reuse: SavedPages | undefined;
    if (old && snapshot.deviceId && old.deviceId === snapshot.deviceId) {
      reuse = old.count ? { snapshotId: old.snapshotId, count: old.count } : old.reuse;
    }
    const next = { ...snapshot, before: snapshot.firstPageToken, count: 0, pageDone: false, reuse };
    await store.write(staging + "progress", next);
    if (old) {
      for (const pages of [old, old.reuse]) {
        if (pages && pages.snapshotId !== reuse?.snapshotId) await store.clear(staging + pagePrefix(pages));
      }
    }
    return next;
  };

  await store.assertCurrent();
  let progress = await store.read<Progress>(staging + "progress");
  if (progress && (progress.files !== files || progress.dataEpoch !== dataEpoch ||
      progress.authorizationVersion !== authorizationVersion || !progress.deviceId)) {
    await store.clear(staging);
    progress = undefined;
  }
  if (!progress || !hasManifest(progress)) progress = await create(progress);
  for (let restarted = false;; restarted = true) {
    const endpoint = path + "/" + encodeURIComponent(progress.snapshotId);
    const release = () => connection.json(endpoint, { expectedDataEpoch: dataEpoch, release: true }, signal).catch(() => {});
    try {
      const savedPages = await readPages(progress);
      if (!savedPages) {
        await store.clear(staging + pagePrefix(progress));
        progress = { ...progress, before: progress.firstPageToken, count: 0, pageDone: false };
        await store.write(staging + "progress", progress);
      }
      let rows = savedPages ?? [];
      const reusable = progress.reuse ? (await readPages(progress.reuse)) ?? [] : [];
      onProgress({ pages: progress.count, records: rows.length });
      while (!progress.pageDone) {
        const position = progress.before === progress.firstPageToken ? "" : progress.before;
        const candidates = historyCandidates(reusable, position);
        const params = new URLSearchParams({ before: progress.before });
        if (candidates.size) {
          const hints = JSON.stringify([...candidates.values()].map(({ kind, id, revision }) => ({ kind, id, revision })));
          if (new TextEncoder().encode(hints).length <= 6144) params.set("known", hints);
        }
        let page: Page = await connection.json<Page>(endpoint + "?" + params, undefined, signal);
        let items = resolvePage(page, position, candidates, scope, files);
        if (!items && params.has("known")) {
          params.delete("known");
          page = await connection.json<Page>(endpoint + "?" + params, undefined, signal);
          items = resolvePage(page, position, new Map(), scope, files);
        }
        if (!items) throw Error("The host returned an invalid history page.");
        await readMessageRows(connection, items, detail.cursor, signal);
        await store.write(staging + pagePrefix(progress) + progress.count, items);
        rows.push(...items);
        progress = { ...progress, count: progress.count + 1, before: page.before, pageDone: !page.before };
        await store.write(staging + "progress", progress);
        onProgress({ pages: progress.count, records: rows.length });
      }
      if (await historyManifestDigest(rows) !== progress.manifestDigest) {
        await store.clear(staging);
        void release();
        throw Error("The history download does not match the host manifest.");
      }
      const fileSource = { snapshot: progress.snapshotId, conversation: scope };
      const pages = progress.count;
      const checkedVersions = new Map<string, boolean>();
      const versionKey = ({ id, value }: Row<SharedFile>) => `${id}/${value?.checksum}/${value?.size}`;
      const saveFiles = async (items: Row<SharedFile>[]) => {
        const missing: string[] = [];
        let count = items.filter((item) => checkedVersions.get(versionKey(item)) === true).length;
        const report = () => onProgress({ pages, records: rows.length, files: count, totalFiles: items.length });
        report();
        for (const item of items) {
          await store.assertCurrent();
          const { id, value } = item;
          if (!value) throw Error("The host returned an invalid history file.");
          const version = versionKey(item);
          let saved = checkedVersions.get(version);
          if (saved === undefined) {
            saved = checksumPattern.test(value.checksum) && await saveHistoryFile(connection, store, id, value, signal, fileSource);
            checkedVersions.set(version, saved);
            if (saved) count++;
            report();
          }
          if (!saved) missing.push(id);
        }
        return missing;
      };
      const baselineFiles = rows.filter((item) => item.kind === "file") as Row<SharedFile>[];
      if (baselineFiles.length) await saveFiles(baselineFiles);
      const finish = await connection.json<{ cursor: Cursor }>(endpoint, { expectedDataEpoch: dataEpoch }, signal);
      if (!sameScope(detail.cursor, finish.cursor)) throw new SyncError(403, "history_authorization_changed");
      if (!Number.isSafeInteger(finish.cursor.sequence) || finish.cursor.sequence < progress.sequence)
        throw Error("The host returned an invalid history cursor.");
      let sequence = progress.sequence, position = "", more = true;
      while (more) {
        const query = new URLSearchParams({ after: String(sequence), key: position });
        const result: { items: Row[]; more: boolean } = await connection.json(endpoint + "?" + query, undefined, signal);
        for (const item of result.items) {
          const nextPosition = key(item);
          if (item.conversationId !== scope || (item.kind !== "message" && (!files || item.kind !== "file")) ||
              item.revision < sequence || item.revision > finish.cursor.sequence ||
              (item.revision === sequence && (!position || nextPosition <= position))) throw Error("The host returned invalid history changes.");
          sequence = item.revision;
          position = nextPosition;
        }
        if (result.more && !result.items.length) throw Error("The host returned incomplete history changes.");
        rows = mergeRows(rows, result.items);
        more = result.more;
      }
      await readMessageRows(connection, rows, finish.cursor, signal);
      const savedFiles = rows.filter((item) => item.kind === "file") as Row<SharedFile>[];
      const missingFileIds = files ? await saveFiles(savedFiles) : [];
      // Cached attachments can skip every network read after replay. Recheck before publishing.
      const final = await connection.json<{ cursor: Cursor }>(endpoint, { expectedDataEpoch: dataEpoch }, signal);
      if (!sameScope(detail.cursor, final.cursor)) throw new SyncError(403, "history_authorization_changed");
      if (final.cursor.sequence !== finish.cursor.sequence) throw Error("The host changed the history cursor.");
      await store.assertCurrent();
      const saved: Detail = { ...detail, cursor: finish.cursor, before: "", savedAt: Date.now(), missingFiles: missingFileIds.length, missingFileIds, historyIncludesFiles: files,
        messages: rows.filter((item) => item.kind === "message") as Row<Message>[], files: files ? savedFiles : detail.files };
      await store.write("history/" + scope, saved);
      await store.clear(staging);
      await store.assertCurrent();
      void release();
      return saved;
    } catch (error) {
      if (restarted || !expired(error)) throw error;
      await store.assertCurrent();
      progress = await create(progress);
    }
  }
}

export async function saveHistoryFile(connection: Pick<DeviceConnection, "file">, store: Pick<HistoryStore, "read" | "write">,
  id: string, file: SharedFile, signal: AbortSignal, source?: { snapshot?: string; conversation: string }) {
  const name = `file/${id}/${file.checksum}`;
  const stored = await store.read<Uint8Array<ArrayBuffer>>(name);
  if (stored && stored.byteLength === file.size && await sha256(stored) === file.checksum) return true;
  try {
    const bytes = await connection.file(id, file, signal, source);
    await store.write(name, bytes);
    return true;
  } catch (error) {
    if (error instanceof SyncError && (error.status === 404 && error.message === "file_version_missing" ||
        error.status === 409 && error.message === "file_version_changed")) return false;
    throw error;
  }
}

function historyCandidates(rows: Row[], before: string) {
  let start = 0, end = rows.length;
  while (before && start < end) {
    const middle = Math.floor((start + end) / 2);
    if ((rows[middle].position ?? "") < before) end = middle;
    else start = middle + 1;
  }
  return new Map(rows.slice(start, start + 50).map((item) => [key(item), item]));
}

function resolvePage(page: Page, before: string, candidates: ReadonlyMap<string, Row>, scope: string, files: boolean) {
  if (typeof page.before !== "string" || !Array.isArray(page.items)) return undefined;
  const items: Row[] = [];
  let last = before;
  for (const item of page.items) {
    const { unchanged, ...row } = item;
    if (!row.position || (last && row.position >= last) || row.conversationId !== scope ||
        (row.kind !== "message" && (!files || row.kind !== "file"))) return undefined;
    last = row.position;
    if (unchanged) {
      const previous = candidates.get(key(row));
      if (row.value !== undefined || previous?.revision !== row.revision || previous.position !== row.position ||
          previous.conversationId !== row.conversationId || previous.botId !== row.botId || previous.value === undefined || previous.textReference) return undefined;
      items.push({ ...row, value: previous.value });
    } else {
      if (row.value === undefined) return undefined;
      items.push(row);
    }
  }
  if (page.before && (!items.length || page.before !== last)) return undefined;
  return items;
}
