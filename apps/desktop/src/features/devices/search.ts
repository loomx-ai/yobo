import { useEffect, useRef, useState } from "react";
import { assertCacheFence, cache, captureCacheFence, type Cursor, type Detail, type Environment, type Message, type Row } from "../../../../shared/device-sync";
import type { Connected } from "../../platform/devices/session";

export type RemoteAddress = { environment: string; conversation: string; message?: string; botId?: string };
type Coverage = "Saved full history" | "Cached history";
type Hit = { address: RemoteAddress; text: string; host: string; coverage?: Coverage; bot: string };
type Results = { entries: Environment[]; key: string; byHost: Record<string, Hit[]> };

function authority(cursor: Cursor | undefined) {
  return cursor ? `${cursor.environmentId}/${cursor.dataEpoch}/${cursor.authorizationVersion}` : "";
}

function searchableBots(entry: Environment, current?: Connected) {
  const shell = current?.shell;
  if (!shell || shell.cursor.environmentId !== entry.id) return [];
  // A paired desktop receives viewable Bots on the live stream before the
  // next permissions snapshot. A partial shell may still contain old rows.
  const paired = entry.native && entry.profile.startsWith("peer-") && !shell.nextAfter;
  return shell.bots.flatMap(({ id, value }) => {
    const grant = shell.permissions[id];
    return value && (grant ? grant.includes("view") : paired) ? [id] : [];
  });
}

export function useDeviceHistorySearch(entries: Environment[], status: Record<string, Connected>, query: string) {
  const [results, setResults] = useState<Results>();
  const sessions = useRef(status);
  sessions.current = status;
  const term = query.trim().toLowerCase();
  const key = JSON.stringify([term, entries.map((entry) => {
    const current = status[entry.id];
    return [authority(current?.shell?.cursor), current?.connection?.route, current?.fence?.local, current?.fence?.persisted,
      term.length >= 2 ? searchableBots(entry, current) : undefined];
  })]);
  useEffect(() => {
    setResults(undefined);
    if (term.length < 2) return;
    const controller = new AbortController();
    const { signal } = controller;
    const timer = setTimeout(() => {
      for (const entry of entries) {
        if (entry.disabled) continue;
        const current = sessions.current[entry.id];
        if (!current?.shell || (current.connection && current.connection.environment !== entry)) continue;
        void searchHost(entry, current, term, signal).then((hits) => {
          if (!hits.length || signal.aborted) return;
          setResults((previous) => ({
            entries, key, byHost: { ...(previous?.entries === entries && previous.key === key ? previous.byHost : {}), [entry.id]: hits },
          }));
        }).catch(() => {});
      }
    }, 250);
    return () => { controller.abort(); clearTimeout(timer); };
  }, [entries, key, term]);
  if (results?.entries !== entries || results.key !== key) return [];
  return entries.flatMap((entry) => {
    const current = status[entry.id];
    const visible = new Set(searchableBots(entry, current));
    return entry.disabled ? [] : results.byHost[entry.id]?.filter((hit) =>
      !!hit.address.conversation && visible.has(hit.bot) &&
      (!!hit.coverage || current.connection?.environment === entry)) ?? [];
  });
}

async function searchHost(entry: Environment, current: Connected, term: string, signal: AbortSignal) {
  const host = current.shell?.name || entry.name;
  const match = (row: Row<Message>, coverage?: Coverage): Hit => ({
    address: { environment: entry.id, conversation: row.conversationId ?? "", message: row.id },
    text: row.value?.text ?? "", host, coverage, bot: row.botId,
  });
  if (current.connection) {
    const remote = await current.connection.json<{ messages: Row<Message>[] | null }>("/search?q=" + encodeURIComponent(term), undefined, signal);
    if (current.fence) await assertCacheFence(entry, current.fence);
    return (remote.messages ?? []).map((row) => match(row));
  }
  if (!entry.trusted) return [];
  const fence = current.fence ?? await captureCacheFence(entry);
  const granted = authority(current.shell?.cursor);
  const conversations = new Set(current.shell?.bots.flatMap((bot) => bot.value?.conversationId ? [bot.value.conversationId] : []));
  if (current.detail) conversations.add(current.detail.cursor.scope);
  const cached = await Promise.all([...conversations].map(async (id) => {
    const read = (path: string) => cache<Detail>(entry, path + "/" + id, undefined, fence, signal).catch(() => undefined);
    return await read("history") ?? read("detail");
  }));
  await assertCacheFence(entry, fence);
  return cached.flatMap((detail) => {
    if (!detail || authority(detail.cursor) !== granted || !detail.permissions.includes("view")) return [];
    return detail.messages.filter((row) => row.value?.text.toLowerCase().includes(term)).slice(-10)
      .map((row) => match(row, detail.savedAt ? "Saved full history" : "Cached history"));
  });
}
