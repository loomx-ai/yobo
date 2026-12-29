import type { CommandType, SyncPayloads } from "./sync-commands";
import { clearNativePartitionNotifications, deleteNativeCache, nativeCache, nativeDeviceRequest } from "./device-sync-native.ts";
import { readDeviceStream } from "./device-sync-stream.ts";
import type { BotGroup, ConversationView, Delivery, EventTrigger, MigrationSummary, ModelOption, ProgressStep, RoutineSchedule } from "./schema";

const encoder = new TextEncoder();
const decoder = new TextDecoder();
export const randomID = () => hex(crypto.getRandomValues(new Uint8Array(16)));

const hex = (data: ArrayBuffer | Uint8Array) => Array.from(new Uint8Array(data instanceof Uint8Array ? data.buffer : data))
  .map((byte) => byte.toString(16).padStart(2, "0")).join("");
const hash = async (data: BufferSource) => hex(await crypto.subtle.digest("SHA-256", data));
export { hash as sha256 };
const b64 = (bytes: ArrayBuffer) => btoa(String.fromCharCode(...new Uint8Array(bytes))).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
const unb64 = (value: string) => Uint8Array.from(atob(value.replace(/-/g, "+").replace(/_/g, "/")), (byte) => byte.charCodeAt(0));

export interface Environment {
  id: string;
  name: string;
  publicKey: string;
  routes: string[];
  profile: string;
  trusted: boolean;
  disabled?: boolean;
  native?: boolean;
}
export interface Cursor {
  environmentId: string;
  dataEpoch: string;
  authorizationVersion: number;
  scope: string;
  sequence: number;
}
type MessageTextReference = { bytes: number; checksum: string; snapshot?: string; replay?: true };
export interface Row<T = Record<string, unknown>> {
  id: string;
  kind: string;
  botId: string;
  conversationId?: string;
  position?: string;
  commandId?: string;
  revision: number;
  value?: T;
  textReference?: MessageTextReference;
}
export type Bot = {
  name: string; conversationId: string; summary: string; unread: number; engine: string; model: string; color?: string; avatar?: string; role?: string;
  activeRuns: number; pendingApprovals?: number; pendingQuestions?: number; migration?: MigrationSummary; modelNeedsSelection?: boolean;
  summaryPresentation?: Pick<Message, "workResult" | "routineNoticeName">;
  group?: string; groupId?: string; pinned?: boolean; isAssistant?: boolean;
};
export type Message = {
  role: string; text: string; runId: string; unread: boolean; created?: string; files?: string[];
  source?: "event_task";
  routineNoticeName?: string;
  selectedApps?: string[];
  historical?: boolean; senderName?: string; quoteSourceRole?: string; quote?: { messageId: string; text: string };
  workResult?: Pick<Delivery, "routineName" | "workStatus" | "held" | "recovered" | "nextAt"> & {
    bodyStart: number; bodyEnd: number; hasError: boolean; hasResult: boolean;
  };
  question?: { text: string; options: string[]; multiSelect?: boolean; answer?: string; workItemId?: string; resolution?: string; presentedAt?: string };
};
export type Approval = { operation: string; digest: string; status: string };
export type ConnectionRequest = { workItemId: string; appId: string; status: string; expires: string };
type Run = { attemptEpoch?: string; status: string; phase: string };
export type SharedFile = { name: string; workspacePath?: string; checksum: string; size: number };
export type ReferenceFile = SharedFile & { id: string; messageId?: string };
type Handoff = { started: boolean; reference: boolean; startedMessageId?: string; recoveryReviewId?: string };
export type HandoffPage = { context: string; before?: string; files?: ReferenceFile[] };
export type Routine = {
  name: string; enabled: boolean; nextAt?: string; stateVersion: number; holdReason?: string; migrationIdentity?: string;
  schedule?: RoutineSchedule; eventTrigger?: Pick<EventTrigger, "kind" | "workflow" | "scope" | "condition">; listenerStatus?: string; eventActionBlocked?: boolean;
};
export type Live = {
  runId: string; parentId?: string; worker?: boolean; attemptEpoch?: string; text: string; position: { id: string; created?: string; beforeMessageId?: string }; status: string;
  steps?: Pick<ProgressStep, "kind" | "status" | "target">[]; startByte?: number; fromByte?: number; throughByte?: number;
};
export interface Shell { name: string; cursor: Cursor; bots: Row<Bot>[]; nextAfter?: string; permissions: Record<string, string[]>; environmentPermissions?: string[]; receivedAt?: number;
  creation?: { engines: string[]; defaultEngine: string }; botGroups?: BotGroup[] }
export type EditBase = { messageId: string; messageVersion: string; tailVersion: string };
export type BotConfig = {
  engine: string; model: string; reasoningEffort?: string; serviceTier?: string; instructions?: string; approvalMode?: string;
  editIdentity?: boolean;
  revisions: { execution?: number; instructions?: number };
};
export type HostModelCatalog = { models: ModelOption[]; runtimes: Record<string, string> };
type DingTalkConversationSummary = { id: string; created: string; kind?: string; name?: string; sender?: string };
export interface Detail {
  view?: ConversationView;
  cursor: Cursor; workspaceRef: string; workspaceLabel?: string; executionRevision: number; permissions: string[]; channel: boolean; before: string;
  botId?: string;
  dingTalkConversations?: DingTalkConversationSummary[];
  editBase?: EditBase;
  needsWorkdir?: boolean;
  executionPaused?: boolean;
  botConfig?: BotConfig;
  messages: Row<Message>[]; approvals?: Row<Approval>[]; connectionRequests?: Row<ConnectionRequest>[]; runs?: Row<Run>[]; files?: Row<SharedFile>[]; handoffs?: Row<Handoff>[];
  routines?: Row<Routine>[];
  savedAt?: number; missingFiles?: number; missingFileIds?: string[]; historyIncludesFiles?: boolean;
  removedMessages?: string[]; receivedAt?: number;
}
type AtLeastOne<T> = { [K in keyof T]: Pick<T, K> & Partial<Omit<T, K>> }[keyof T];
type ExecutionPatch = { engine: string; model: string; approvalMode: string };
type BotPatch =
  | (AtLeastOne<ExecutionPatch & { instructions: string }> & { expectedRevision: number; expectedFields?: never })
  | (AtLeastOne<ExecutionPatch> & { expectedRevision?: never; expectedFields: { execution: number; instructions?: never }; instructions?: never })
  | (AtLeastOne<ExecutionPatch> & { expectedRevision?: never; expectedFields: { execution: number; instructions: number }; instructions: string })
  | { expectedRevision?: never; expectedFields: { instructions: number; execution?: never }; instructions: string; engine?: never; model?: never; approvalMode?: never };
type Payloads = SyncPayloads & {
  "messages.read": { messageIds: string[] };
  "conversation.stop": { version: string };
  "run.stop": { attemptEpoch: string };
  "approval.decide": { digest: string; decision: string; remember?: boolean };
  "connection.decide": { workItemId: string; connectionId?: string; actions?: string[]; resources?: string[]; recipients?: string[]; remember?: boolean; skip?: boolean };
  "question.select": Record<string, never>;
  "bot.model.set": { expectedConfigRevision: number; expectedEngine: string; engine: string; model: string; reasoningEffort?: string; serviceTier?: string };
  "bot.identity.patch": AtLeastOne<{ name: string; color: string; avatar: string }>;
  "bot.patch": BotPatch;
  "bot.sidebar.move": { groupId: string; unpin?: boolean };
  "bot.group.create": { name: string };
  "bot.create": { name: string; engine?: string; color?: string; avatar?: string };
  "bot.delete": Record<string, never>;
  "device.grant": { authorizationVersion: number } & AtLeastOne<{ environmentPermissions: string[]; bots: Record<string, string[]> }>;
  "command.cancel": { commandId: string };
};
// A removed command must also lose its payload definition.
type Envelope = Exclude<keyof Payloads, CommandType> extends never ? { commandId: string; environmentId: string; expectedDataEpoch: string; target: string } : never;
// A cached envelope can be read before its type is narrowed. Fields belonging
// only to other commands are absent and cannot be supplied by the builder.
type PayloadKeys = { [K in CommandType]: string extends keyof Payloads[K] ? never : keyof Payloads[K] }[CommandType];
export type Command<T extends CommandType = CommandType> = {
  [K in T]: Envelope & { type: K; payload: Payloads[K] & Partial<Record<Exclude<PayloadKeys, keyof Payloads[K]>, never>> }
}[T];
export type BuildCommand = <K extends CommandType, P extends Payloads[NoInfer<K>]>(
  type: K, target: string, payload: P & Partial<Record<Exclude<keyof P, keyof Payloads[K]>, never>>,
) => Command<K>;
export function commandBuilder(environmentId: string, expectedDataEpoch: string): BuildCommand {
  return <K extends CommandType>(type: K, target: string, payload: Payloads[K]) =>
    ({ commandId: randomID(), environmentId, expectedDataEpoch, type, target, payload }) as Command<K>;
}
export interface Commit { scope: string; fromCursor: Cursor; throughCursor: Cursor; changes: Row[]; botGroups?: Row<BotGroup[]> }
export interface Receipt { commandId: string; botId?: string; conversationId?: string; messageId?: string; workId?: string; runId?: string; startedRun?: boolean; cancelled?: boolean; groupId?: string; botDeleted?: boolean }
export interface Pending {
  command: Command; attempted?: boolean; blocked?: string;
  attachments?: { uploadId: string; name: string; size: number; checksum: string }[];
}

type SnapshotQuota = { availableBytes: number; textOnlyAvailable: boolean };

export class SyncError extends Error {
  readonly status: number;
  readonly snapshotQuota?: SnapshotQuota;
  readonly current?: unknown;
  readonly receipt?: Pick<Receipt, "conversationId" | "messageId">;
  constructor(status: number, code: string, snapshotQuota?: SnapshotQuota, current?: unknown,
    receipt?: Pick<Receipt, "conversationId" | "messageId">) {
    super(code);
    this.status = status;
    this.snapshotQuota = snapshotQuota;
    this.current = current;
    this.receipt = receipt;
  }
}

export async function request<T>(result: Promise<Response>): Promise<T> {
  const response = await result;
  if (!response.ok) {
    const error = await response.json().catch(() => ({}));
    const quota = error.snapshotQuota;
    const snapshotQuota = response.status === 429 && error.error === "snapshot_quota" &&
      Number.isSafeInteger(quota?.availableBytes) && quota.availableBytes >= 0 && typeof quota.textOnlyAvailable === "boolean"
      ? { availableBytes: quota.availableBytes, textOnlyAvailable: quota.textOnlyAvailable } : undefined;
    const receipt = error.receipt;
    const started = response.status === 409 && error.error === "handoff_already_started" &&
      typeof receipt?.conversationId === "string" && typeof receipt.messageId === "string"
      ? { conversationId: receipt.conversationId, messageId: receipt.messageId } : undefined;
    throw new SyncError(response.status, error.error || "connection_failed", snapshotQuota, error.current, started);
  }
  return response.json() as Promise<T>;
}

const db = () => new Promise<IDBDatabase>((resolve, reject) => {
  const open = indexedDB.open("yobo-device-sync", 2);
  open.onupgradeneeded = ({ oldVersion }) => {
    if (oldVersion < 1) open.result.createObjectStore("entries");
    open.result.createObjectStore("cacheUsage", { keyPath: "key" }).createIndex("partition", "partition");
  };
  open.onsuccess = () => resolve(open.result);
  open.onerror = () => reject(open.error);
});

async function entry<T>(key: string, value?: T, deleteKey?: string): Promise<T | undefined> {
  const database = await db();
  try {
    return await new Promise((resolve, reject) => {
      const tx = database.transaction("entries", value === undefined ? "readonly" : "readwrite");
      const store = tx.objectStore("entries");
      tx.onerror = () => reject(tx.error ?? new Error("storage_unavailable"));
      tx.onabort = () => reject(tx.error ?? new Error("storage_unavailable"));
      try {
        const result = value === undefined ? store.get(key) : store.put(value, key);
        if (deleteKey) store.delete(deleteKey);
        tx.oncomplete = () => resolve(value === undefined ? result.result : value);
      } catch (error) {
        tx.abort();
        reject(error);
      }
    });
  } finally { database.close(); }
}

function isOutgoingCacheEntry(name: string) {
  return name === "key" || name === "outbox-index" || ["draft/", "outbox/", "outbox-files/"].some((kind) => name.startsWith(kind));
}

async function deleteEntries(prefix: string, generation?: { key: string; value: CacheGeneration }, exact = false, keepOutgoing = false) {
  const database = await db();
  try {
    await new Promise<void>((resolve, reject) => {
      const tx = database.transaction(["entries", "cacheUsage"], "readwrite");
      const store = tx.objectStore("entries");
      const keys = exact ? prefix : IDBKeyRange.bound(prefix, prefix + "\uffff");
      if (keepOutgoing) {
        const pending = store.openKeyCursor(keys);
        pending.onsuccess = () => {
          const cursor = pending.result;
          if (!cursor) return;
          if (!isOutgoingCacheEntry(String(cursor.key).slice(prefix.length))) store.delete(cursor.key);
          cursor.continue();
        };
      } else store.delete(keys);
      tx.objectStore("cacheUsage").delete(keys);
      if (generation) store.put(generation.value, generation.key);
      tx.oncomplete = () => resolve();
      tx.onerror = () => reject(tx.error);
      tx.onabort = () => reject(tx.error);
    });
  } finally { database.close(); }
}

type Identity = { key: CryptoKey; id: string };
const profileKeys = new Map<string, Promise<Identity>>();
function identity(profile: string) {
  const cached = profileKeys.get(profile);
  if (cached) return cached;
  const name = "identity/" + profile;
  const pending = (async () => navigator.locks.request("yobo/device-key/" + profile, async () => {
    const prior = await entry<Identity>(name);
    if (prior) return prior;
    const keys = await crypto.subtle.generateKey("Ed25519", false, ["sign", "verify"]) as CryptoKeyPair;
    const raw = await crypto.subtle.exportKey("raw", keys.publicKey);
    const result = { key: keys.privateKey, id: await hash(raw) };
    await entry(name, result);
    return result;
  }))();
  profileKeys.set(profile, pending);
  return pending;
}
export const deviceID = async (profile: string) => (await identity(profile)).id;

const prefix = (environment: Environment) => `cache/${environment.profile}/${environment.id}/`;
const revisions = new Map<string, number>();
const generationKey = (scope: string) => `generation/${scope}`;
type CacheGeneration = string | { pendingNativePurge: string; keepOutgoing?: boolean };
export type CacheFence = { scope: string; local: number; persisted?: string };

export async function captureCacheFence(environment: Environment): Promise<CacheFence> {
  const scope = prefix(environment);
  const local = revisions.get(scope) ?? 0;
  return navigator.locks.request(scope, async () => ({ scope, local, persisted: await cacheGeneration(environment, scope) }));
}

async function cacheGeneration(environment: Environment, scope: string) {
  const key = generationKey(scope);
  const generation = await entry<CacheGeneration>(key);
  if (typeof generation !== "object") return generation;
  if (!environment.native) throw Error("storage_unavailable");
  await deleteNativeCache(environment.profile, environment.id, "", generation.keepOutgoing);
  await entry(key, generation.pendingNativePurge);
  return generation.pendingNativePurge;
}

async function cacheFenceCurrent(scope: string, fence: CacheFence) {
  if (scope !== fence.scope) return false;
  const persisted = await entry<CacheGeneration>(generationKey(scope));
  return fence.persisted === persisted && fence.local === (revisions.get(scope) ?? 0);
}

export function withCurrentCacheFence<T>(environment: Environment, fence: CacheFence, use: () => T) {
  const scope = prefix(environment);
  return navigator.locks.request(scope, async () => {
    if (!await cacheFenceCurrent(scope, fence)) throw new SyncError(403, "access_revoked");
    return use();
  });
}

export const assertCacheFence = (environment: Environment, fence: CacheFence) => withCurrentCacheFence(environment, fence, () => {});

export function onCachePurged(environment: Environment, listener: () => void) {
  const channel = new BroadcastChannel(prefix(environment));
  channel.onmessage = listener;
  return () => channel.close();
}

export const purgeCache = (environment: Environment) => purgePartition(environment);
export const purgeCacheIfCurrent = (environment: Environment, fence: CacheFence) => purgePartition(environment, fence);
export const resetCacheForDataEpoch = (environment: Environment, fence: CacheFence) => purgePartition(environment, fence, true);

async function purgePartition(environment: Environment, fence?: CacheFence, keepOutgoing = false) {
  const scope = prefix(environment);
  const advance = () => revisions.set(scope, (revisions.get(scope) ?? 0) + 1);
  if (!fence) advance();
  await navigator.locks.request(scope, async () => {
    if (fence) {
      if (!await cacheFenceCurrent(scope, fence)) return;
      advance();
    }
    await clearNativePartitionNotifications(environment);
    const id = randomID();
    await deleteEntries(scope, { key: generationKey(scope), value: environment.native ? { pendingNativePurge: id, keepOutgoing } : id },
      false, keepOutgoing);
    const channel = new BroadcastChannel(scope);
    channel.postMessage(null);
    channel.close();
    if (environment.native) await cacheGeneration(environment, scope);
  });
}
export async function clearCacheSection(environment: Environment, name: string, fence?: CacheFence) {
  if (!environment.trusted) return;
  const scope = prefix(environment);
  await navigator.locks.request(scope, async () => {
    if (fence && !await cacheFenceCurrent(scope, fence)) throw new SyncError(403, "access_revoked");
    if (environment.native) await deleteNativeCache(environment.profile, environment.id, name);
    else await deleteEntries(scope + name, undefined, !name.endsWith("/"));
  });
}
type DraftToConsume = { name: string; text: string };

export async function cache<T>(environment: Environment, name: string, value?: T, fence?: CacheFence, signal?: AbortSignal,
  draft?: DraftToConsume): Promise<T | undefined> {
  if (!environment.trusted) return;
  const scope = prefix(environment);
  const generation = revisions.get(scope) ?? 0;
  return navigator.locks.request(scope, { signal }, async () => {
    if (fence && !await cacheFenceCurrent(scope, fence)) throw new SyncError(403, "access_revoked");
    signal?.throwIfAborted();
    if (generation !== (revisions.get(scope) ?? 0)) return;
    if (!fence) await cacheGeneration(environment, scope);
    signal?.throwIfAborted();
    if (environment.native) {
      const { profile, id } = environment;
      const saved = draft && await nativeCache<string>(profile, id, draft.name);
      signal?.throwIfAborted();
      return nativeCache(profile, id, name, value, draft && saved === draft.text);
    }
    const storageKey = scope + name;
    const kind = name.split("/", 1)[0];
    const recent = kind === "detail";
    const saved = ["history", "file", "history-download", "incoming-copy"].includes(kind);
    const budget = recent ? { partition: scope + "recent", limit: 64 << 20, evict: true }
      : saved ? { partition: scope + "saved", limit: 512 << 20, evict: false } : undefined;
    let key = await entry<CryptoKey>(scope + "key");
    if (value === undefined) {
      const encoded = await entry<{ nonce: Uint8Array<ArrayBuffer>; bytes: ArrayBuffer; binary?: boolean }>(storageKey);
      if (encoded && key) {
        const raw = await crypto.subtle.decrypt({ name: "AES-GCM", iv: encoded.nonce, additionalData: encoder.encode(storageKey) }, key, encoded.bytes);
        if (recent) await touchBrowserCache(storageKey);
        return (encoded.binary ? new Uint8Array(raw) : JSON.parse(decoder.decode(raw))) as T;
      }
      return;
    }
    if (!key) {
      key = await crypto.subtle.generateKey({ name: "AES-GCM", length: 256 }, false, ["encrypt", "decrypt"]);
      await entry(scope + "key", key);
    }
    const nonce = crypto.getRandomValues(new Uint8Array(12));
    const binary = value instanceof Uint8Array;
    const raw = binary ? new Uint8Array(value) : encoder.encode(JSON.stringify(value));
    const bytes = await crypto.subtle.encrypt({ name: "AES-GCM", iv: nonce, additionalData: encoder.encode(storageKey) }, key, raw);
    let removeDraft: string | undefined;
    if (draft) {
      const draftKey = scope + draft.name;
      const encoded = await entry<{ nonce: Uint8Array<ArrayBuffer>; bytes: ArrayBuffer }>(draftKey);
      if (encoded) {
        const plaintext = await crypto.subtle.decrypt({ name: "AES-GCM", iv: encoded.nonce, additionalData: encoder.encode(draftKey) }, key, encoded.bytes);
        if (JSON.parse(decoder.decode(plaintext)) === draft.text) removeDraft = draftKey;
      }
    }
    signal?.throwIfAborted();
    if (budget) await writeBrowserCache(storageKey, { nonce, bytes, binary }, budget);
    else await entry(storageKey, { nonce, bytes, binary }, removeDraft);
    return value;
  });
}

type CacheUsage = { key: string; size: number; touched: number; partition: string };

async function touchBrowserCache(key: string) {
  const database = await db();
  try {
    await new Promise<void>((resolve, reject) => {
      const tx = database.transaction("cacheUsage", "readwrite");
      const usage = tx.objectStore("cacheUsage");
      const existing = usage.get(key);
      existing.onsuccess = () => {
        if (existing.result) usage.put({ ...existing.result, touched: Date.now() });
      };
      tx.oncomplete = () => resolve();
      tx.onabort = () => reject(tx.error);
    });
  } finally { database.close(); }
}

async function writeBrowserCache(key: string, encoded: { nonce: Uint8Array; bytes: ArrayBuffer; binary: boolean },
  budget: { partition: string; limit: number; evict: boolean }) {
  const database = await db();
  try {
    await new Promise<void>((resolve, reject) => {
      const tx = database.transaction(["entries", "cacheUsage"], "readwrite");
      const entries = tx.objectStore("entries");
      const usage = tx.objectStore("cacheUsage");
      const scan = usage.index("partition").getAll(budget.partition);
      let exceeded = false;
      scan.onsuccess = () => {
        const rows: CacheUsage[] = scan.result;
        const others = rows.filter((item) => item.key !== key);
        const size = encoded.nonce.byteLength + encoded.bytes.byteLength;
        let used = size + others.reduce((total, item) => total + item.size, 0);
        if (size > budget.limit || (!budget.evict && used > budget.limit)) {
          exceeded = true;
          tx.abort();
          return;
        }
        if (used > budget.limit) {
          for (const item of others.sort((a, b) => a.touched - b.touched || a.key.localeCompare(b.key))) {
            usage.delete(item.key);
            entries.delete(item.key);
            used -= item.size;
            if (used <= budget.limit) break;
          }
        }
        entries.put(encoded, key);
        usage.put({ key, size, touched: rows.find((item) => item.key === key)?.touched ?? Date.now(), partition: budget.partition });
      };
      tx.oncomplete = () => resolve();
      tx.onabort = () => reject(exceeded || tx.error?.name === "QuotaExceededError"
        ? new SyncError(507, "storage_unavailable") : tx.error);
    });
  } finally { database.close(); }
}

async function probe(route: string, environment: Environment, signal?: AbortSignal) {
  const nonce = randomID();
  const path = route + "/sync/v1/descriptor?challenge=" + nonce;
  const data = await request<{ protocol: number; environmentId: string; publicKey: string; challenge: string; signature: string }>(
    nativeDeviceRequest(environment, route, `/sync/v1/descriptor?challenge=${nonce}`, { signal }) ??
      fetch(path, { signal, redirect: "error" }),
  );
  if (data.protocol !== 1 || data.environmentId !== environment.id || data.publicKey !== environment.publicKey || data.challenge !== nonce)
    throw new SyncError(409, "host_identity_changed");
  const key = await crypto.subtle.importKey("raw", unb64(environment.publicKey), "Ed25519", false, ["verify"]);
  if (!await crypto.subtle.verify("Ed25519", key, unb64(data.signature), encoder.encode(`yobo-sync/1\n${environment.id}\n${nonce}`)))
    throw new SyncError(409, "host_identity_changed");
}

export class DeviceConnection {
  readonly environment: Environment;
  readonly route: string;

  constructor(environment: Environment, route: string) {
    this.environment = environment;
    this.route = route;
  }

  static async open(environment: Environment, signal?: AbortSignal) {
    const candidates = environment.routes.map(async (route) => {
      await probe(route, environment, AbortSignal.any([AbortSignal.timeout(6000), ...(signal ? [signal] : [])]));
      return new DeviceConnection(environment, route);
    });
    return Promise.any(candidates).catch((error: AggregateError) => {
      const mismatched = error.errors.find((reason) => reason instanceof SyncError && reason.message === "host_identity_changed");
      const rejected = error.errors.find((reason) => reason instanceof SyncError &&
        (reason.status === 401 || reason.status === 403 || reason.status === 426) && reason.message !== "connection_failed");
      throw mismatched ?? rejected ?? error;
    });
  }

  private async fetch(path: string, method: string, body?: object | Uint8Array<ArrayBuffer>, signal?: AbortSignal, range?: string) {
    const raw = body instanceof Uint8Array ? body : encoder.encode(body === undefined ? "" : JSON.stringify(body));
    const target = "/sync/v1" + path;
    const headers = {
      ...(body === undefined ? {} : { "Content-Type": body instanceof Uint8Array ? "application/octet-stream" : "application/json" }),
      ...(range ? { Range: range } : {}),
    };
    const native = nativeDeviceRequest(this.environment, this.route, target, { method, signal, headers, body: body === undefined ? undefined : raw });
    if (native) return native;
    const key = await identity(this.environment.profile);
    const nonce = randomID();
    const time = Math.floor(Date.now() / 1000).toString();
    const proof = ["yobo-sync/1", this.environment.id, key.id, location.origin, method, target, await hash(raw), time, nonce].join("\n");
    const signature = b64(await crypto.subtle.sign("Ed25519", key.key, encoder.encode(proof)));
    return fetch(this.route + target, {
      method, signal, redirect: "error", cache: "no-store", credentials: "omit",
      headers: {
        "X-Yobo-Device": key.id, "X-Yobo-Time": time, "X-Yobo-Nonce": nonce, "X-Yobo-Proof": signature,
        ...headers,
      },
      body: body === undefined ? undefined : raw,
    });
  }

  json<T>(path: string, body?: object, signal?: AbortSignal) {
    if (body === undefined && /^\/conversations\/[^/?]+(?:\/history|\/history-snapshots\/[^/?]+)?(?:\?|$)/.test(path)) {
      path += (path.includes("?") ? "&" : "?") + "text_refs=1";
    }
    return request<T>(this.fetch(path, body === undefined ? "GET" : "POST", body, signal));
  }

  async stream(scopes: Cursor[], receive: (event: string, value: unknown) => Promise<void>, signal: AbortSignal,
    connected?: () => void, requiredScopes = scopes.length) {
    const optional = this.environment.native && this.environment.profile.startsWith("peer-") && requiredScopes < scopes.length;
    const query = "multipart=1&live_delta=1&text_refs=1" + (optional ? `&required_scopes=${requiredScopes}` : "");
    const { id } = await this.json<{id: string}>("/subscriptions?" + query, { scopes }, signal);
    const response = await this.fetch(`/subscriptions/${id}/events`, "GET", undefined, signal);
    if (response.status === 404) throw new SyncError(response.status, "subscription_unavailable");
    if (!response.ok) await request(Promise.resolve(response));
    if (!response.body) throw new SyncError(502, "subscription_unavailable");
    connected?.();
    await readDeviceStream(response.body, receive, signal, () => new SyncError(409, "reset_required"));
  }

  file(fileID: string, file: SharedFile, signal?: AbortSignal, source?: { snapshot?: string; conversation: string }) {
    const query = source ? new URLSearchParams({ conversation: source.conversation }) : undefined;
    if (source?.snapshot) query?.set("snapshot", source.snapshot);
    const path = `/files/${encodeURIComponent(fileID)}/versions/${encodeURIComponent(file.checksum)}` + (query ? "?" + query : "");
    return this.fileVersion(path, file, signal);
  }

  referenceFile(handoff: string, file: ReferenceFile, signal?: AbortSignal) {
    if (!file.messageId) return this.file(file.id, file, signal);
    const query = new URLSearchParams({ file: file.id, message: file.messageId, version: file.checksum });
    return this.fileVersion(`/handoffs/${encodeURIComponent(handoff)}?${query}`, file, signal);
  }

  private fileVersion(path: string, file: SharedFile, signal?: AbortSignal) {
    return readSharedFile(file, (range) => this.fetch(path, "GET", undefined, signal, range), signal);
  }

  async upload(file: File, command: Pick<Command, "target" | "expectedDataEpoch">, uploadId: string, signal?: AbortSignal) {
    const bytes = new Uint8Array(await file.arrayBuffer());
    const expectedDataEpoch = command.expectedDataEpoch;
    const started = await this.json<{ offset?: number }>("/uploads", { uploadId, conversationId: command.target, expectedDataEpoch,
      size: file.size, name: file.name, checksum: await hash(bytes) }, signal);
    const writeChunk = (offset: number, chunk: Uint8Array<ArrayBuffer>) =>
      request<{ offset: number }>(this.fetch(`/uploads/${uploadId}?offset=${offset}&expectedDataEpoch=${expectedDataEpoch}`, "PATCH", chunk, signal));
    const checkOffset = (offset: number, minimum: number) => {
      if (!Number.isSafeInteger(offset) || offset < minimum || offset > file.size)
        throw new SyncError(409, "invalid_upload_offset");
      return offset;
    };
    const initialOffset = started.offset === undefined || (started.offset === 0 && file.size === 0)
      ? (await writeChunk(0, new Uint8Array())).offset
      : started.offset;
    for (let offset = checkOffset(initialOffset, 0); offset < file.size;) {
      const chunk = bytes.slice(offset, offset + (1 << 20));
      offset = checkOffset((await writeChunk(offset, chunk)).offset, offset + chunk.length);
    }
    return this.json<{fileId: string}>(`/uploads/${uploadId}/complete`, { expectedDataEpoch }, signal);
  }
}

export async function readSharedFile(file: SharedFile, fetchRange: (range?: string) => Promise<Response>, signal?: AbortSignal) {
  if (!Number.isSafeInteger(file.size) || file.size < 0 || file.size > 20 * (1 << 20)) throw new SyncError(409, "file_version_changed");
  const bytes = new Uint8Array(file.size);
  for (let offset = 0; offset < file.size || offset === 0;) {
    const end = Math.min(file.size, offset + (1 << 20)) - 1;
    const range = file.size ? `bytes=${offset}-${end}` : undefined;
    signal?.throwIfAborted();
    let response = await fetchRange(range);
    for (let retry = 0; response.status === 429 && retry < 3; retry++) {
      await response.body?.cancel();
      await new Promise<void>((resolve) => setTimeout(resolve, 1000));
      signal?.throwIfAborted();
      response = await fetchRange(range);
    }
    if (!response.ok) {
      const body = await response.json().catch(() => ({}));
      throw new SyncError(response.status, body.error ?? "file_unavailable");
    }
    const reader = response.body?.getReader();
    const limit = end + 1;
    if (reader) {
      try {
        for (;;) {
          const { done, value } = await reader.read();
          if (done) break;
          if (offset + value.length > limit) {
            await reader.cancel().catch(() => {});
            throw new SyncError(409, "file_version_changed");
          }
          bytes.set(value, offset);
          offset += value.length;
        }
      } finally {
        reader.releaseLock();
      }
    }
    if (offset !== limit) throw new SyncError(409, "file_version_changed");
    if (offset === file.size) break;
  }
  if (await hash(bytes) !== file.checksum) throw new SyncError(409, "file_version_changed");
  return bytes;
}

export function mergeRows<T>(prior: Row<T>[], changes: Row<T>[]) {
  const rows = new Map(prior.map((row) => [row.kind + "/" + row.id, row]));
  for (const row of changes) {
    const key = row.kind + "/" + row.id;
    if ((rows.get(key)?.revision ?? 0) > row.revision) continue;
    if (row.value === undefined) rows.delete(key);
    else rows.set(key, row);
  }
  return [...rows.values()].sort((a, b) => (a.position ?? "").localeCompare(b.position ?? ""));
}

export function sameCursor(a: Cursor, b: Cursor) {
  return a.environmentId === b.environmentId && a.dataEpoch === b.dataEpoch &&
    a.authorizationVersion === b.authorizationVersion && a.scope === b.scope && a.sequence === b.sequence;
}

export async function sendQueued(connection: DeviceConnection, pending: Pending, signal?: AbortSignal, handlers?: {
  conversationMessage?: boolean;
  beforeRetry?: () => Promise<void>;
  prepare?: (command: Command) => Promise<Command>;
}) {
  const command = pending.command;
  const receipt = () => connection.json<Receipt>(`/commands/${command.commandId}?expectedDataEpoch=${command.expectedDataEpoch}`, undefined, signal);
  if (pending.attempted) {
    try {
      return await receipt();
    } catch (error) {
      if (!(error instanceof SyncError) || error.message !== "command_not_recorded") throw error;
    }
    await handlers?.beforeRetry?.();
  }
  const prepared = handlers?.prepare ? await handlers.prepare(command) : command;
  if (!handlers?.conversationMessage || prepared.type !== "message.send" || prepared.payload.editMessageId || prepared.payload.questionId) {
    return connection.json<Receipt>("/commands", prepared, signal);
  }

  // Older queues may have attached a Run. Ordinary messages now follow their conversation.
  const { runId: _runId, attemptEpoch: _attemptEpoch, ...payload } = prepared.payload;
  const submit = async (workspaceRef: string) => {
    try {
      return await connection.json<Receipt>("/commands?sendMode=online", { ...prepared, payload: { ...payload, workspaceRef } }, signal);
    } catch (error) {
      if (!(error instanceof SyncError) || error.message !== "command_conflict") throw error;
      // A previous request with the same ID may have committed while we refreshed the directory.
      try {
        return await receipt();
      } catch (lookupError) {
        if (!(lookupError instanceof SyncError) || lookupError.message !== "command_not_recorded") throw lookupError;
        throw error;
      }
    }
  };

  try {
    return await submit(payload.workspaceRef);
  } catch (error) {
    if (!(error instanceof SyncError) || error.message !== "execution_context_changed") throw error;
    const current = await connection.json<Detail>("/conversations/" + encodeURIComponent(command.target), undefined, signal);
    if (current.cursor.dataEpoch !== command.expectedDataEpoch) throw new SyncError(409, "data_epoch_changed");
    if (!current.workspaceRef || current.workspaceRef === payload.workspaceRef) throw new SyncError(409, "command_rejected");
    try {
      return await submit(current.workspaceRef);
    } catch (retryError) {
      if (retryError instanceof SyncError && retryError.message === "execution_context_changed") {
        throw new SyncError(503, "connection_failed");
      }
      throw retryError;
    }
  }
}
