import { useEffect, useState } from "react";
import {
  cache, captureCacheFence, clearCacheSection, sendQueued, sha256, SyncError,
  type Command, type DeviceConnection, type Environment, type Pending, type Shell,
} from "../../../../shared/device-sync.ts";

const partition = ({ profile, id }: Environment) => `${profile}/${id}`;
const index = "outbox-index";
// Keep the repair marker with outgoing records across data epoch resets.
const repairedScopes = "outbox/metadata/indexed";
const queuedPath = (scope: string) => `outbox/${scope}`;
export const handoffAttemptsKey = (scope: string) => `draft/handoff/${scope}`;
export const savedHandoffAttempts = (saved?: Command | Command[]) => Array.isArray(saved) ? saved : saved ? [saved] : [];
export const queuedFiles = (scope: string, id: string) => `outbox-files/${scope}/${id}/`;
export type OutboxChange = { partition: string };
export const outboxChanged = (environment: Environment) => {
  window.dispatchEvent(new CustomEvent<OutboxChange>("yobo:device-outbox", { detail: { partition: partition(environment) } }));
};
export const lockOutbox = <T,>(environment: Environment, scope: string, signal: AbortSignal | undefined, run: () => Promise<T>) =>
  navigator.locks.request(`yobo/outbox/${partition(environment)}/${scope}`, { signal }, run);

type OutboxAddress = { environment: string; conversation: string };

// Ownership can change while a different conversation is open or the app is closed.
// Inspect only the selected owner's previous addresses, including unindexed legacy queues.
export function usePendingOutboxes(entries: Environment[], candidates: OutboxAddress[]) {
  const key = JSON.stringify(candidates);
  const [result, setResult] = useState<{ entries: Environment[]; key: string; pending: OutboxAddress[] }>();
  useEffect(() => {
    const sources = (JSON.parse(key) as OutboxAddress[]).flatMap((address) => {
      const entry = entries.find((item) => item.id === address.environment);
      return entry?.trusted && !entry.disabled ? [{ address, entry }] : [];
    });
    if (!sources.length) return;
    let read: AbortController;
    const refresh = (event?: Event) => {
      const changed = (event as CustomEvent<OutboxChange> | undefined)?.detail?.partition;
      if (changed && !sources.some(({ entry }) => partition(entry) === changed)) return;
      read?.abort();
      read = new AbortController();
      const { signal } = read;
      void Promise.all(sources.map(async ({ address, entry }) => {
        const queue = await cache<Pending[]>(entry, queuedPath(address.conversation), undefined, undefined, signal).catch(() => undefined);
        return queue?.length ? [address] : [];
      })).then((queues) => {
        if (!signal.aborted) setResult({ entries, key, pending: queues.flat() });
      });
    };
    refresh();
    window.addEventListener("yobo:device-outbox", refresh);
    return () => { read.abort(); window.removeEventListener("yobo:device-outbox", refresh); };
  }, [entries, key]);
  return result?.entries === entries && result.key === key ? result.pending : [];
}

export async function repairOutboxIndex(environment: Environment, scopes: string[], signal: AbortSignal, access: OutboxStorage) {
  await lockOutbox(environment, repairedScopes, signal, async () => {
    const repaired = new Set(await access.entry<string[]>(repairedScopes));
    const unchecked = [...new Set(scopes)].filter((scope) => !repaired.has(scope));
    if (!unchecked.length) return;
    const indexed = new Set(await access.entry<string[]>(index));
    for (const scope of unchecked) {
      if (!indexed.has(scope)) {
        await lockOutbox(environment, scope, signal, async () => {
          if ((await access.entry<Pending[]>(queuedPath(scope)))?.length)
            await updateOutboxIndex(environment, scope, true, signal, access);
        });
      }
      repaired.add(scope);
    }
    if (!await access.entry(repairedScopes, [...repaired])) throw new SyncError(403, "access_revoked");
  });
}

export async function updateOutboxIndex(environment: Environment, scope: string, present: boolean, signal: AbortSignal, access: OutboxStorage) {
  await lockOutbox(environment, "", signal, async () => {
    const previous = await access.entry<string[]>(index) ?? [];
    if (previous.includes(scope) === present) return;
    const next = present ? [...previous, scope] : previous.filter((entry) => entry !== scope);
    if (!await access.entry(index, next)) throw new SyncError(403, "access_revoked");
  });
}

type OutboxStorage = {
  entry<T>(name: string, value?: T): Promise<T | undefined>;
  clear(name: string): Promise<void>;
};

export async function queuedAttachment(access: OutboxStorage, scope: string, item: Pending, attachment: NonNullable<Pending["attachments"]>[number]) {
  const bytes = await access.entry<Uint8Array<ArrayBuffer>>(queuedFiles(scope, item.command.commandId) + attachment.uploadId);
  if (!bytes || bytes.byteLength !== attachment.size || await sha256(bytes) !== attachment.checksum)
    throw new SyncError(409, "queued_attachment_unavailable");
  return new File([bytes], attachment.name);
}

async function drainConversation(environment: Environment, connection: DeviceConnection, access: OutboxStorage,
  scope: string, epoch: string, signal: AbortSignal) {
  for (;;) {
    const result = await lockOutbox(environment, scope, signal, async () => {
      const queue = await access.entry<Pending[]>(queuedPath(scope)) ?? [];
      if (!queue.length) {
        await updateOutboxIndex(environment, scope, false, signal, access);
        return "finished";
      }
      const write = async (pending: Pending[]) => {
        signal.throwIfAborted();
        if (!await access.entry(queuedPath(scope), pending)) throw new SyncError(403, "access_revoked");
        outboxChanged(environment);
      };
      const current: Pending[] = [];
      const previous: Pending[] = [];
      let markedPrevious = false;
      for (const item of queue) {
        if (item.command.expectedDataEpoch === epoch) {
          current.push(item);
        } else if (item.blocked === "data_epoch_changed") {
          previous.push(item);
        } else {
          previous.push({ ...item, blocked: "data_epoch_changed" });
          markedPrevious = true;
        }
      }
      if (markedPrevious) await write([...previous, ...current]);
      const next = current.findIndex(({ blocked }) => !blocked || blocked === "execution_context_changed");
      if (next === -1) return "finished";
      const [item, ...rest] = current.slice(next);
      previous.push(...current.slice(0, next));
      const mark = { ...item, attempted: true, blocked: undefined };
      if (!item.attempted || item.blocked) await write([...previous, mark, ...rest]);
      try {
        const receipt = await sendQueued(connection, item, signal, {
          conversationMessage: true,
          prepare: item.attachments?.length ? async (envelope) => {
            if (envelope.type !== "message.send") throw new SyncError(400, "invalid_request");
            const files: string[] = [];
            for (const attachment of item.attachments!) {
              const file = await queuedAttachment(access, scope, item, attachment);
              files.push((await connection.upload(file, envelope, attachment.uploadId, signal)).fileId);
            }
            return { ...envelope, payload: { ...envelope.payload, files } };
          } : undefined,
        });
        if (receipt.commandId !== item.command.commandId) throw new SyncError(502, "connection_failed");
      } catch (error) {
        signal.throwIfAborted();
        if (!(error instanceof SyncError) || error.status >= 500 || error.status === 408 || error.status === 429) return "retry";
        const blocked = error.message === "execution_context_changed" ? "command_rejected" : error.message;
        await write([...previous, { ...mark, blocked }, ...rest]);
        return "continue";
      }
      await write([...previous, ...rest]);
      if (!previous.length && !rest.length) await updateOutboxIndex(environment, scope, false, signal, access);
      if (item.attachments?.length) await access.clear(queuedFiles(scope, item.command.commandId));
      return "continue";
    });
    if (result !== "continue") return result === "retry";
  }
}

export function useDeviceOutbox(environment: Environment, connection?: DeviceConnection, shell?: Shell) {
  const epoch = shell?.cursor.dataEpoch;
  const botScopes = JSON.stringify(shell?.bots.flatMap(({ value }) => value?.conversationId ? [value.conversationId] : []) ?? []);
  useEffect(() => {
    if (!environment.trusted || environment.disabled || !epoch || connection?.environment !== environment) return;
    const controller = new AbortController();
    const { signal } = controller;
    const fence = captureCacheFence(environment);
    const access: OutboxStorage = {
      entry: async (name, value) => cache(environment, name, value, await fence, signal),
      clear: async (name) => clearCacheSection(environment, name, await fence),
    };
    let running = false;
    let requested = false;
    let repaired = false;
    let timer: ReturnType<typeof setTimeout> | undefined;
    const flush = () => {
      if (signal.aborted) return;
      if (running) { requested = true; return; }
      running = true;
      requested = false;
      clearTimeout(timer);
      void (async () => {
        if (!repaired) {
          await repairOutboxIndex(environment, JSON.parse(botScopes), signal, access);
          repaired = true;
        }
        const scopes = await access.entry<string[]>(index) ?? [];
        const results = await Promise.allSettled(scopes.map((scope) => drainConversation(environment, connection, access, scope, epoch, signal)));
        return results.some((result) => result.status === "rejected" || result.value);
      })().catch(() => true).then((retry) => {
        running = false;
        if (signal.aborted) return;
        if (retry) timer = setTimeout(flush, 1500);
        else if (requested) flush();
      });
    };
    const changed = (event: Event) => {
      const { detail } = event as CustomEvent<OutboxChange>;
      if (detail?.partition !== partition(environment)) return;
      flush();
    };
    window.addEventListener("yobo:device-outbox", changed);
    flush();
    return () => {
      controller.abort();
      clearTimeout(timer);
      window.removeEventListener("yobo:device-outbox", changed);
    };
  }, [environment, connection, epoch, botScopes]);
}
