import { useEffect, useRef, useState } from "react";
import {
  assertCacheFence, cache, captureCacheFence, clearCacheSection, DeviceConnection, mergeRows, onCachePurged, purgeCacheIfCurrent, resetCacheForDataEpoch, sameCursor, SyncError,
  type Bot, type CacheFence, type Commit, type Cursor, type Detail, type Environment, type Live, type Row, type Shell,
} from "../../../../shared/device-sync.ts";
import { readMessageRows } from "../../../../shared/device-sync-text.ts";
import { applyLiveFrame, visibleLiveRuns, type LiveFrame } from "../../../../shared/device-sync-live.ts";
import { getDesktop } from "../desktop.ts";
import { useDeviceOutbox } from "./outbox.ts";
import { downloadHistory, historyCacheLock, saveHistoryFile } from "./history-download.ts";

type ConnectionStatus = "Connecting" | "Storage unavailable" | "Paused" | "Online" | "Reconnecting" | "Update Yobo to reconnect" |
  "Host identity changed" | "Authorization required" | "Host approval required after restore" | "Resynchronizing" | "Waiting for host approval" | "Offline";
export type Connected = {
  fence?: CacheFence; connection?: DeviceConnection; shell?: Shell; detail?: Detail; live?: Live[];
  status: ConnectionStatus; checkedCache?: string; conversation?: string; notification?: string;
};
type Selection = { scope: string; notification?: string; signal: AbortSignal };
export type Publish = (environment: Environment, state: Connected) => void;
export const connectionKey = ({ id, profile }: Environment) => `${profile}/${id}`;
export const retryEnvironment = (environment: Environment) => {
  window.dispatchEvent(new CustomEvent("yobo:retry-device-environment", { detail: connectionKey(environment) }));
};

export function activeConnectionStates(entries: Environment[], sessions: Record<string, Connected>) {
  const states: Record<string, Connected> = {};
  for (const entry of entries) {
    const state = sessions[connectionKey(entry)];
    if (state) states[entry.id] = state;
  }
  return states;
}
const knownChanges = new Set(["bot", "conversation", "message", "run", "approval", "connectionRequest", "file", "work", "handoff", "routine", "delivery"]);

export function useDeviceSession(environment: Environment, selected: string, publish: Publish, desktop = false, notification?: string) {
  const [restart, setRestart] = useState(0);
  const latest = useRef<Connected>({ status: "Connecting" });
  const [current, setCurrent] = useState<Connected>(latest.current);
  const selection = useRef<Selection>(null);
  useDeviceOutbox(environment, current.shell?.nextAfter ? undefined : current.connection, current.shell);
  useEffect(() => {
    const controller = new AbortController();
    selection.current = { scope: selected, notification, signal: controller.signal };
    return () => controller.abort();
  }, [selected, notification]);
  useEffect(() => {
    const reconnect = () => setRestart((old) => old + 1);
    const retry = (event: Event) => {
      if ((event as CustomEvent<string>).detail === connectionKey(environment)) reconnect();
    };
    window.addEventListener("yobo:retry-device-environment", retry);
    return () => {
      window.removeEventListener("yobo:retry-device-environment", retry);
    };
  }, [environment]);
  useEffect(() => {
    const controller = new AbortController();
    const update = (next: Connected) => {
      if (controller.signal.aborted) return;
      latest.current = next;
      setCurrent(next);
      publish(environment, next);
    };
    void runDeviceSession(environment, () => selection.current!, () => latest.current, update, controller.signal, () => {
      update({ status: "Authorization required" });
      controller.abort();
      setRestart((old) => old + 1);
    }, desktop).catch(() => update({ status: "Storage unavailable" }));
    return () => controller.abort();
  }, [environment, publish, restart, desktop]);
}

function sameAuthority(a: Cursor, b: Cursor) {
  return a.environmentId === b.environmentId && a.dataEpoch === b.dataEpoch && a.authorizationVersion === b.authorizationVersion;
}

function visibleCachedDetail(shell: Shell | undefined, detail: Detail | undefined) {
  if (!shell || !detail) return detail;
  if (!sameAuthority(detail.cursor, shell.cursor)) return;
  // Deleting a Bot also hides its cached channel conversations, which may
  // still be addressed by an old notification.
  if (detail.botId && !shell.bots.some((bot) => bot.id === detail.botId && bot.value)) return;
  return detail;
}

function retryableConnectionError(error: unknown) {
  return error instanceof AggregateError || error instanceof TypeError ||
    (error instanceof SyncError && (["subscription_unavailable", "stream_gap"].includes(error.message) ||
      [408, 429, 500, 502, 503, 504].includes(error.status)));
}

function detailContext({ permissions, channel, workspaceRef, workspaceLabel, executionRevision, executionPaused, needsWorkdir, botConfig, editBase, botId, dingTalkConversations, view }: Detail) {
  return { permissions, channel, workspaceRef, workspaceLabel, executionRevision, executionPaused, needsWorkdir, botConfig, editBase, botId, dingTalkConversations, view };
}

export function reconnectDetail(fresh: Detail, previous?: Detail): Detail {
  if (!previous?.savedAt || !sameAuthority(previous.cursor, fresh.cursor) ||
      previous.cursor.scope !== fresh.cursor.scope || previous.cursor.sequence > fresh.cursor.sequence) return fresh;
  return { ...previous, ...detailContext(fresh) };
}

export function recentDetail(detail: Detail): Detail {
  const messages = detail.messages.slice(-50);
  if (messages.length === detail.messages.length) return detail;
  return { ...detail, messages, before: messages[0]?.position ?? detail.before };
}

export async function runDeviceSession(environment: Environment, getSelection: () => Selection,
  currentState: () => Connected, update: (state: Connected) => void, signal: AbortSignal, invalidate: () => void, desktop = false) {
  let fence: CacheFence | undefined;
  let removeRouteListener: (() => void) | undefined;
  const assertCurrent = async () => {
    signal.throwIfAborted();
    if (fence) await assertCacheFence(environment, fence);
    signal.throwIfAborted();
  };
  function write<T>(name: string, value: T, writeSignal = signal) {
    return cache(environment, name, value, fence, writeSignal);
  }
  const removeListener = environment.trusted ? onCachePurged(environment, () => {
    const previous = fence;
    if (!previous || signal.aborted) return;
    void assertCacheFence(environment, previous).catch(() => {
      if (fence === previous && !signal.aborted) invalidate();
    });
  }) : undefined;
  try {
    fence = environment.trusted ? await captureCacheFence(environment) : undefined;
    const cached = <T,>(name: string, readSignal = signal) => cache<T>(environment, name, undefined, fence, readSignal).catch(() => undefined);
    const readCachedDetail = async (scope: string, readSignal = signal, recentOnly = false) => {
      if (!scope) return;
      const saved = recentOnly ? undefined : await cached<Detail>("history/" + scope, readSignal);
      return saved ?? cached<Detail>("detail/" + scope, readSignal);
    };
    const cachedShell = await cached<Shell>("shell");
    let selection = getSelection();
    let selected = selection.scope;
    const cachedDetail = await readCachedDetail(selected);
    await assertCurrent();
    const previous = currentState();
    const retained = selection.notification && previous?.detail?.cursor.scope === selected ? previous.detail : undefined;
    const awaitingAuthorization = previous?.status === "Authorization required" || previous?.status === "Host approval required after restore";
    const initialStatus = awaitingAuthorization && !cachedShell && !cachedDetail ? previous.status : "Connecting";
    const initialShell = cachedShell ?? (retained ? previous?.shell : undefined);
    update({ shell: initialShell, detail: visibleCachedDetail(initialShell, retained ?? cachedDetail),
      checkedCache: selected, status: environment.disabled ? "Paused" : initialStatus });
    if (environment.disabled) {
      if (!signal.aborted)
        await new Promise<void>((resolve) => signal.addEventListener("abort", () => resolve(), { once: true }));
      return;
    }
    let projectedSelection = selection;
    const projectSelection = async (backgroundDetail?: Detail, live?: Live[]) => {
      const previous = currentState();
      const cacheSignal = AbortSignal.any([signal, selection.signal]);
      const detail = previous.detail?.cursor.scope === selected ? previous.detail :
        backgroundDetail ?? await readCachedDetail(selected, cacheSignal, desktop && !!previous.connection);
      await assertCurrent();
      cacheSignal.throwIfAborted();
      const allowed = detail?.cursor.scope === selected && detail.cursor.environmentId === environment.id &&
        !!visibleCachedDetail(previous.shell, detail);
      update({ ...previous, checkedCache: selected, conversation: undefined, notification: undefined, live: allowed ? live : undefined,
        detail: allowed ? detail : undefined });
      projectedSelection = selection;
    };
    let routeChange = new AbortController();
    let routeSignal = AbortSignal.any([signal, routeChange.signal]);
    const assertRouteCurrent = async (attempt = routeSignal) => {
      await assertCurrent();
      attempt.throwIfAborted();
    };
    const onRoute = async <T,>(operation: (attempt: AbortSignal) => Promise<T>, scopeSignal?: AbortSignal) => {
      const attempt = scopeSignal ? AbortSignal.any([routeSignal, scopeSignal]) : routeSignal;
      attempt.throwIfAborted();
      try {
        return await operation(attempt);
      } finally {
        attempt.throwIfAborted();
      }
    };
    let streamPhase: "opening" | "open" | undefined;
    const reprobe = () => {
      if (!streamPhase) routeChange.abort();
    };
    const visible = () => { if (!document.hidden) reprobe(); };
    const removeResume = desktop ? getDesktop()?.onSystemResume?.(reprobe) : undefined;
    window.addEventListener("online", reprobe);
    document.addEventListener("visibilitychange", visible);
    removeRouteListener = () => {
      window.removeEventListener("online", reprobe);
      document.removeEventListener("visibilitychange", visible);
      removeResume?.();
    };
    let delay = 750;
    const wait = async (delay: number, retrySignal: AbortSignal) => {
      if (retrySignal.aborted) return;
      await new Promise<void>((resolve) => {
        const done = () => {
          clearTimeout(timer);
          retrySignal.removeEventListener("abort", done);
          resolve();
        };
        const timer = setTimeout(done, delay * (0.8 + Math.random() * 0.4));
        retrySignal.addEventListener("abort", done, { once: true });
      });
    };
    const waitToRetry = async () => {
      await wait(delay, AbortSignal.any([routeSignal, selection.signal]));
      delay = Math.min(30000, delay * 2);
    };
    const openConnection = async () => {
      routeChange.abort();
      routeChange = new AbortController();
      routeSignal = AbortSignal.any([signal, routeChange.signal]);
      return onRoute((attempt) => DeviceConnection.open(environment, attempt), desktop ? selection.signal : undefined);
    };
    const selectionCancelled = (error: unknown) => selection.signal.aborted && (error === selection.signal.reason ||
      (error instanceof DOMException && error.name === "AbortError" && !routeSignal.aborted));
    let reset = false;
    let scopes: string[] = [];
    // A deleted Bot and a revoked device both return 403. Hide the projection
    // immediately and recheck the device grant before removing other Bots' drafts.
    let denied: { selection: Selection; cursor: Cursor; botId?: string } | undefined;
    connect: while (!signal.aborted) {
      selection = getSelection();
      selected = selection.scope;
      const stopBackground = new AbortController();
      try {
        if (!denied && projectedSelection !== selection) await projectSelection();
        let connection = await openConnection();
        const readSnapshot = <T,>(path: string, scopeSignal?: AbortSignal) =>
          onRoute((attempt) => connection.json<T>(path, undefined, attempt), scopeSignal);
        const readShellPages = async (shell: Shell, scopeSignal?: AbortSignal) => {
          const seen = new Set<string>();
          let after: string | undefined = shell.nextAfter;
          while (after) {
            if (seen.has(after)) throw new SyncError(409, "reset_required");
            seen.add(after);
            const page: Shell = await readSnapshot<Shell>("/shell?after=" + encodeURIComponent(after), scopeSignal);
            await assertRouteCurrent();
            if (page.cursor.dataEpoch !== shell.cursor.dataEpoch) throw new SyncError(409, "reset_required");
            if (page.cursor.scope !== "" || !sameAuthority(page.cursor, shell.cursor)) throw new SyncError(403, "access_revoked");
            if (page.cursor.sequence < shell.cursor.sequence) throw new SyncError(409, "reset_required");
            shell.bots = mergeRows(shell.bots, page.bots);
            after = page.nextAfter;
          }
          delete shell.nextAfter;
        };
        let unavailable: Selection | undefined;
        const loadSelectedDetail = async (shell: Shell, refreshHistory: boolean) => {
          if (!selected || selection === unavailable) return;
          const attempt = AbortSignal.any([routeSignal, selection.signal]);
          const retained = currentState().detail;
          const fresh = await readSnapshot<Detail>("/conversations/" + encodeURIComponent(selected), selection.signal);
          await assertRouteCurrent(attempt);
          if (fresh.cursor.dataEpoch !== shell.cursor.dataEpoch) throw new SyncError(409, "reset_required");
          if (fresh.cursor.scope !== selected || !sameAuthority(fresh.cursor, shell.cursor)) throw new SyncError(403, "access_revoked");
          // A previously saved offline copy is useful during connection setup. Once online,
          // the desktop reads and pages through the owner's current conversation.
          let detail = fresh;
          if (!desktop) {
            if (retained?.savedAt && retained.cursor.scope === selected && retained.cursor.sequence > fresh.cursor.sequence)
              throw new SyncError(409, "history_cache_changed");
            detail = reconnectDetail(fresh, retained);
            if (refreshHistory && detail.savedAt) {
              detail = await downloadHistory(environment, connection, fresh, detail.historyIncludesFiles === true, attempt, () => {}, fence);
            }
          }
          if (detail.cursor.sequence >= fresh.cursor.sequence) detail = { ...detail, receivedAt: Date.now() };
          if (!detail.savedAt) await write("detail/" + selected, detail, attempt);
          await assertRouteCurrent(attempt);
          return detail;
        };
        const { shell: old, detail: previous } = currentState();
        // A pending reconnect must yield to the desktop's next cached conversation.
        const shellSignal = desktop ? selection.signal : undefined;
        const shell = await readSnapshot<Shell>("/shell", shellSignal);
        await assertRouteCurrent();
        if (shell.cursor.environmentId !== environment.id || shell.cursor.scope !== "") throw new SyncError(403, "access_revoked");
        const priorCursor = denied?.cursor ?? old?.cursor ?? previous?.cursor;
        if (priorCursor && priorCursor.dataEpoch !== shell.cursor.dataEpoch) {
          update({ status: "Resynchronizing" });
          scopes = [];
          if (fence) {
            const priorFence = fence;
            fence = undefined;
            await resetCacheForDataEpoch(environment, priorFence);
            fence = await captureCacheFence(environment);
          }
          reset = false;
          denied = undefined;
        } else if ((denied && !sameAuthority(denied.cursor, shell.cursor)) ||
            (old && !sameAuthority(old.cursor, shell.cursor)) || (previous && !sameAuthority(previous.cursor, shell.cursor))) {
          throw new SyncError(403, "access_revoked");
        }
        await assertRouteCurrent();
        if (shell.nextAfter) {
          const retained = currentState();
          const oldBots = retained.shell && sameAuthority(retained.shell.cursor, shell.cursor) ? retained.shell.bots : [];
          if (!denied) update({ ...retained, connection, shell: { ...shell, bots: mergeRows(oldBots, shell.bots) }, status: "Connecting" });
          await readShellPages(shell, shellSignal);
        }
        routeSignal.throwIfAborted();
        if (denied) {
          const { selection: rejected, botId, cursor } = denied;
          const { scope } = rejected;
          if (shell.cursor.sequence < cursor.sequence) throw new SyncError(409, "reset_required");
          const stillVisible = shell.bots.some(({ id, value }) => value && (id === botId || value.conversationId === scope));
          if (stillVisible) throw new SyncError(403, "access_revoked");
          // Only this conversation disappeared. Do not subscribe to its stale
          // cursor or restore it from a previous offline snapshot.
          unavailable = rejected;
          if (fence) {
            for (const key of ["detail/" + scope, "detail/" + scope + "/", "history/" + scope, "history-download/" + scope + "/"])
              await clearCacheSection(environment, key, fence);
          }
          denied = undefined;
        }
        shell.receivedAt = Date.now();
        await write("shell", shell);
        await assertRouteCurrent();
        const initial = currentState();
        update({ ...initial, fence, shell, detail: visibleCachedDetail(shell, initial.detail) });
        const background = new Map<string, Detail>();
        // Live revisions restart on subscription changes. Keep only the visible runs
        // across switches, and rebuild delta bases from each stream's snapshots.
        const liveByScope = new Map<string, Live[]>();
        const frames = new Map<string, LiveFrame>();
        const backgroundReads = new Map<string, { controller: AbortController; retain: boolean }>();
        let subscriptionChange: AbortController | undefined;
        let backgroundFailure: { reason: unknown } | undefined;
        const stopBackgroundRead = (id: string) => {
          backgroundReads.get(id)?.controller.abort();
          backgroundReads.delete(id);
        };
        const startBackgroundRead = (id: string, retain: boolean, deferred = false) => {
          const pending = backgroundReads.get(id);
          if (pending?.retain === retain) return;
          pending?.controller.abort();
          const controller = new AbortController();
          backgroundReads.set(id, { controller, retain });
          const attempt = AbortSignal.any([routeSignal, stopBackground.signal, controller.signal]);
          const read = async () => {
            let backoff = deferred ? 750 : 0;
            do {
              if (backoff) await wait(backoff, attempt);
              const request = AbortSignal.any([attempt, AbortSignal.timeout(12000)]);
              const fresh = await readSnapshot<Detail>("/conversations/" + encodeURIComponent(id), request).catch((error) => {
                attempt.throwIfAborted();
                if (error instanceof SyncError && (error.status === 401 || error.status === 426 ||
                    ["host_identity_changed", "device_reapproval_required", "reset_required"].includes(error.message))) throw error;
              });
              await assertRouteCurrent(attempt);
              if (getSelection().scope === id) return;
              if (fresh) {
                if (fresh.cursor.dataEpoch !== shell.cursor.dataEpoch) throw new SyncError(409, "reset_required");
                if (fresh.cursor.scope !== id || !sameAuthority(fresh.cursor, shell.cursor)) throw new SyncError(403, "access_revoked");
                fresh.receivedAt = Date.now();
                await write("detail/" + id, fresh, attempt);
                if (retain && !attempt.aborted && getSelection().scope !== id) {
                  background.set(id, fresh);
                  if (streamPhase === "open") subscriptionChange?.abort();
                }
                return;
              }
              backoff = backoff ? Math.min(30000, backoff * 2) : 750;
            } while (retain);
          };
          void read().catch((reason) => {
            if (!attempt.aborted) {
              backgroundFailure = { reason };
              subscriptionChange?.abort();
            }
          }).finally(() => {
            if (backgroundReads.get(id)?.controller === controller) backgroundReads.delete(id);
          });
        };
        const refreshBackground = (nextScopes: string[], finalize: boolean, switching: boolean, expiredScope?: string) => {
          for (const id of liveByScope.keys()) {
            if (id !== selected && !nextScopes.includes(id)) liveByScope.delete(id);
          }
          for (const id of background.keys()) {
            if (!nextScopes.includes(id)) background.delete(id);
          }
          for (const id of scopes) {
            if (nextScopes.includes(id)) continue;
            stopBackgroundRead(id);
            if (finalize && id !== selected) startBackgroundRead(id, false);
          }
          for (const id of nextScopes) {
            if (!background.has(id)) startBackgroundRead(id, true, switching && !finalize && id !== expiredScope);
          }
          scopes = nextScopes;
        };
        let planned: string[] = [];
        const backgroundScopes = () => planned.filter((id) => id !== selected);
        let finalizeBackground = false;
        let resetScope: string | undefined;
        const requestScopeReset = (scope: string): never => {
          liveByScope.delete(scope);
          resetScope = scope;
          throw new SyncError(409, "scope_reset_required");
        };
        const receive = async (type: string, data: unknown) => {
          await assertRouteCurrent();
          if (type === "background_scopes" && desktop) {
            if (!Array.isArray(data) || data.some((id) => typeof id !== "string" || !id)) throw new SyncError(409, "reset_required");
            planned = data;
            const next = backgroundScopes();
            const retired = scopes.some((id) => !next.includes(id));
            refreshBackground(next, true, false);
            if (retired) subscriptionChange?.abort();
            return;
          }
          if (type === "reset_required") {
            const scope = (data as { scope?: unknown } | null)?.scope;
            if (typeof scope === "string" && (scope === "" || scope === selected || background.has(scope))) requestScopeReset(scope);
            delay = 750;
            throw new SyncError(409, "reset_required");
          }
          if (type === "live_snapshot" || type === "live_delta") {
            const value = data as LiveFrame;
            const scope = value.scope;
            const current = currentState();
            const detail = scope === selected ? current.detail : background.get(scope);
            if (!detail || detail.cursor.scope !== scope) return;
            const prior = frames.get(scope);
            const next = applyLiveFrame(prior, type, value);
            if (!next && scope !== selected) requestScopeReset(scope);
            if (!next) throw new SyncError(409, "stream_gap");
            if (next === prior) return;
            frames.set(scope, next);
            const live = visibleLiveRuns(next.runs, detail);
            liveByScope.set(scope, live);
            if (scope === selected) update({ ...current, live });
            return;
          }
          if (type !== "commit") return;
          const batch = data as Commit;
          if (batch.scope !== batch.fromCursor.scope || batch.scope !== batch.throughCursor.scope ||
              !sameAuthority(batch.fromCursor, batch.throughCursor) || batch.throughCursor.sequence <= batch.fromCursor.sequence)
            throw new SyncError(409, "reset_required");
          if (batch.changes.some((change) => !knownChanges.has(change.kind))) throw new SyncError(426, "unsupported_sync_change");
          const current = currentState();
          if (batch.scope === "" && current.shell) {
            if (sameCursor(current.shell.cursor, batch.throughCursor)) return;
            if (!sameCursor(current.shell.cursor, batch.fromCursor)) throw new SyncError(409, "stream_gap");
            const next = { ...current.shell, receivedAt: Date.now(), cursor: batch.throughCursor,
              bots: mergeRows(current.shell.bots, batch.changes as Row<Bot>[]),
              botGroups: batch.botGroups ? batch.botGroups.value : current.shell.botGroups };
            await write("shell", next);
            await assertCurrent();
            update({ ...currentState(), shell: next });
          }
          const scope = batch.scope;
          const prior = scope === selected ? current.detail : background.get(scope);
          if (prior) {
            if (sameCursor(prior.cursor, batch.throughCursor)) return;
            if (!sameCursor(prior.cursor, batch.fromCursor)) {
              if (scope !== selected && sameAuthority(prior.cursor, batch.fromCursor)) requestScopeReset(scope);
              throw new SyncError(409, "stream_gap");
            }
            const next = { ...prior, receivedAt: Date.now(), cursor: batch.throughCursor };
            const changedMessages = batch.changes.filter((change) => change.kind === "message") as Detail["messages"];
            next.messages = mergeRows(next.messages, changedMessages);
            const removed = new Set(next.removedMessages ?? []);
            for (const change of changedMessages) {
              if (change.value) removed.delete(change.id);
              else removed.add(change.id);
            }
            next.removedMessages = [...removed].slice(-5000);
            next.approvals = mergeRows(next.approvals ?? [], batch.changes.filter((change) => change.kind === "approval") as NonNullable<Detail["approvals"]>);
            next.connectionRequests = mergeRows(next.connectionRequests ?? [], batch.changes.filter((change) => change.kind === "connectionRequest") as NonNullable<Detail["connectionRequests"]>);
            const changedRuns = batch.changes.filter((change) => change.kind === "run") as NonNullable<Detail["runs"]>;
            next.runs = mergeRows(next.runs ?? [], changedRuns);
            const live = liveByScope.get(scope);
            if (live) {
              const removedRuns = new Set(changedRuns.filter((row) => !row.value).map((row) => row.id));
              liveByScope.set(scope, visibleLiveRuns(live, next, removedRuns));
            }
            const changedFiles = batch.changes.filter((change) => change.kind === "file") as NonNullable<Detail["files"]>;
            next.files = mergeRows(next.files ?? [], changedFiles);
            next.handoffs = mergeRows(next.handoffs ?? [], batch.changes.filter((change) => change.kind === "handoff") as NonNullable<Detail["handoffs"]>);
            next.routines = mergeRows(next.routines ?? [], batch.changes.filter((change) => change.kind === "routine") as NonNullable<Detail["routines"]>);
            const config = batch.changes.findLast((change) => change.kind === "conversation");
            if (config?.value) next.view = config.value.view as Detail["view"];
            if (typeof config?.value?.executionPaused === "boolean") next.executionPaused = config.value.executionPaused;
            if (config?.value && (config.value.executionRevision !== next.executionRevision ||
              (config.value.dingTalkConversationCount ?? 0) !== (next.dingTalkConversations?.length ?? 0))) {
              if (scope !== selected) requestScopeReset(scope);
              const refreshed = await readSnapshot<Detail>("/conversations/" + encodeURIComponent(scope), selection.signal);
              if (next.cursor.dataEpoch !== refreshed.cursor.dataEpoch) throw new SyncError(409, "reset_required");
              if (!sameAuthority(next.cursor, refreshed.cursor) || refreshed.cursor.scope !== scope)
                throw new SyncError(403, "access_revoked");
              Object.assign(next, detailContext(refreshed));
            }
            if (scope !== selected) {
              const bounded = recentDetail(next);
              await write("detail/" + scope, bounded);
              await assertCurrent();
              background.set(scope, bounded);
              return;
            }
            if (prior.savedAt) {
              const attempt = routeSignal;
              await navigator.locks.request(historyCacheLock(environment, selected), { signal: attempt }, async () => {
                const name = "history/" + selected;
                const saved = await cache<Detail>(environment, name, undefined, fence, signal);
                if (!saved || saved.savedAt !== prior.savedAt || !sameCursor(saved.cursor, prior.cursor))
                  throw new SyncError(409, "history_cache_changed");
                try {
                  await onRoute((current) => readMessageRows(connection, next.messages, next.cursor, current));
                } catch (error) {
                  if (!(error instanceof SyncError) || error.message !== "message_text_changed") throw error;
                  requestScopeReset(scope);
                }
                if (prior.historyIncludesFiles && changedFiles.length) {
                  const missing = new Set(prior.missingFileIds ?? []);
                  const fileCache = {
                    read: <T,>(key: string) => cache<T>(environment, key, undefined, fence, signal),
                    write: async <T,>(key: string, value: T) => {
                      if (await write(key, value) === undefined) throw new SyncError(403, "access_revoked");
                    },
                  };
                  for (const { id, value } of changedFiles) {
                    if (!value || await onRoute((current) => saveHistoryFile(connection, fileCache, id, value, current, { conversation: scope }))) missing.delete(id);
                    else missing.add(id);
                  }
                  next.missingFileIds = [...missing];
                  next.missingFiles = missing.size + (prior.missingFileIds ? 0 : prior.missingFiles ?? 0);
                }
                attempt.throwIfAborted();
                await write(name, next);
              });
            } else {
              await write("detail/" + selected, recentDetail(next));
            }
            await assertCurrent();
            const latest = currentState();
            update({ ...latest, detail: next, live: liveByScope.get(scope) });
          }
        };
        let reconnect = false;
        let loadedSelection: Selection | undefined;
        while (!signal.aborted) {
          selection = getSelection();
          selected = selection.scope;
          const switching = loadedSelection !== undefined && loadedSelection !== selection;
          const expiredScope = resetScope;
          let openedAt: number | undefined;
          try {
            const currentShell = currentState().shell ?? shell;
            if (selected) stopBackgroundRead(selected);
            if (projectedSelection !== selection) {
              const previous = currentState().detail;
              await projectSelection(background.get(selected), liveByScope.get(selected));
              if (previous && previous.cursor.scope !== selected &&
                  planned.includes(previous.cursor.scope)) {
                background.set(previous.cursor.scope, recentDetail(previous));
              }
            }
            if (reconnect) connection = await openConnection();
            if (loadedSelection !== selection) {
              const detail = await loadSelectedDetail(currentShell, reset);
              const live = liveByScope.get(selected);
              if (live && detail) liveByScope.set(selected, visibleLiveRuns(live, detail));
              update({ ...currentState(), detail, live: detail && liveByScope.get(selected), conversation: selected, notification: selection.notification,
                ...(!reconnect && { status: "Online", connection }) });
              loadedSelection = selection;
              if (resetScope === selected) resetScope = undefined;
              delay = 750;
              reset = false;
            }
            if (resetScope !== undefined) {
              if (resetScope === "") {
                const fresh = await readSnapshot<Shell>("/shell");
                await assertRouteCurrent();
                if (fresh.cursor.dataEpoch !== currentShell.cursor.dataEpoch) throw new SyncError(409, "reset_required");
                if (fresh.cursor.scope !== "" || !sameAuthority(fresh.cursor, currentShell.cursor)) throw new SyncError(403, "access_revoked");
                await readShellPages(fresh);
                fresh.receivedAt = Date.now();
                await write("shell", fresh);
                await assertCurrent();
                update({ ...currentState(), shell: fresh });
                finalizeBackground = true;
              } else if (resetScope === selected) {
                const detail = await loadSelectedDetail(currentShell, true);
                update({ ...currentState(), detail, live: undefined });
              } else {
                background.delete(resetScope);
              }
              resetScope = undefined;
            }
            const nextScopes = backgroundScopes();
            refreshBackground(nextScopes, finalizeBackground, switching, expiredScope);
            finalizeBackground = false;
            await assertRouteCurrent();
            if (backgroundFailure) throw backgroundFailure.reason;
            const current = currentState();
            const required = [(current.shell ?? shell).cursor, ...(current.detail ? [current.detail.cursor] : [])];
            const cursors = [...required, ...nextScopes.flatMap((id) => {
              const detail = background.get(id);
              return detail ? [detail.cursor] : [];
            })];
            frames.clear();
            const change = new AbortController();
            subscriptionChange = change;
            const streamSignal = AbortSignal.any([routeSignal, selection.signal, change.signal]);
            streamPhase = "opening";
            await connection.stream(cursors, receive, streamSignal, () => {
              streamSignal.throwIfAborted();
              streamPhase = "open";
              openedAt = Date.now();
              if (reconnect) {
                reconnect = false;
                update({ ...currentState(), status: "Online", connection });
              }
              if (nextScopes.some((id) => background.has(id) && !cursors.some(({ scope }) => scope === id))) change.abort();
            }, required.length);
            streamSignal.throwIfAborted();
          } catch (error) {
            if (signal.aborted) break;
            if (backgroundFailure) throw backgroundFailure.reason;
            if (selectionCancelled(error)) continue;
            if (subscriptionChange?.signal.aborted && (error === subscriptionChange.signal.reason ||
                error instanceof DOMException && error.name === "AbortError" && !routeSignal.aborted)) continue;
            if (error instanceof SyncError && error.message === "scope_reset_required") {
              reconnect = false;
              continue;
            }
            if (selected && selection !== unavailable && error instanceof SyncError && error.status === 403 && error.message === "access_revoked") {
              const previous = currentState();
              denied = { selection, cursor: previous.shell?.cursor ?? shell.cursor, botId: previous.detail?.botId };
              update({ status: "Connecting" });
              await assertCurrent();
              scopes = [];
              continue connect;
            }
            if (!loadedSelection && !reconnect) throw error;
            if (!((routeChange.signal.aborted && (error === routeChange.signal.reason || (error instanceof DOMException && error.name === "AbortError"))) ||
                retryableConnectionError(error))) throw error;
          } finally {
            subscriptionChange = undefined;
            streamPhase = undefined;
          }
          await assertCurrent();
          for (const id of backgroundReads.keys()) stopBackgroundRead(id);
          if (openedAt !== undefined && Date.now() - openedAt > 10000) delay = 750;
          liveByScope.clear();
          update({ ...currentState(), status: openedAt === undefined && reconnect ? "Offline" : "Reconnecting", connection: undefined, live: undefined });
          reconnect = true;
          await waitToRetry();
        }
      } catch (error) {
        stopBackground.abort();
        if (signal.aborted) break;
        if (selectionCancelled(error)) continue;
        if (routeChange.signal.aborted && error === routeChange.signal.reason) {
          const previous = currentState();
          if (previous.connection) update({ ...previous, status: "Reconnecting", connection: undefined, live: undefined });
          continue;
        }
        if (error instanceof SyncError && error.status === 426) {
          update({ ...currentState(), status: "Update Yobo to reconnect", connection: undefined, live: undefined });
          return;
        }
        const changed = error instanceof SyncError && error.message === "host_identity_changed";
        const reapproval = error instanceof SyncError && error.status === 409 && error.message === "device_reapproval_required";
        const rejected = error instanceof SyncError && (error.status === 401 || error.status === 403);
        if (signal.aborted) break;
        const previous = currentState();
        if (changed || reapproval || rejected) {
          denied = undefined;
          const pending = error instanceof SyncError && error.message === "device_approval_pending";
          const status = changed ? "Host identity changed" : reapproval ? "Host approval required after restore" :
            pending ? "Waiting for host approval" : "Authorization required";
          update({ status });
          scopes = [];
          if (fence && (previous.shell || previous.detail || (!pending && previous.status !== status))) {
            const priorFence = fence;
            fence = undefined;
            try {
              if (reapproval) await resetCacheForDataEpoch(environment, priorFence);
              else await purgeCacheIfCurrent(environment, priorFence);
            } catch (error) {
              if (!changed) throw error;
            }
            if (!changed && !signal.aborted) fence = await captureCacheFence(environment);
          }
          if (changed) return;
        } else if (error instanceof SyncError && error.message === "history_cache_changed") {
          const saved = await cache<Detail>(environment, "history/" + selected, undefined, fence, signal);
          await assertCurrent();
          update({ ...currentState(), detail: saved ?? currentState().detail, status: "Reconnecting", connection: undefined, live: undefined });
        } else if (error instanceof SyncError && error.message === "reset_required") {
          reset = true;
          update({ ...currentState(), status: "Resynchronizing", connection: undefined, live: undefined });
        } else if (previous.status !== "Host approval required after restore" && previous.status !== "Authorization required") {
          update({ ...previous, status: "Offline", connection: undefined, live: undefined });
        }
      } finally {
        stopBackground.abort();
      }
      await waitToRetry();
    }
  } catch (error) {
    if (!signal.aborted && error instanceof SyncError && error.status === 403) invalidate();
    else if (!signal.aborted) throw error;
  } finally {
    removeRouteListener?.();
    removeListener?.();
  }
}
