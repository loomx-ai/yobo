import { useEffect, useRef, useState, type ReactNode } from "react";
import { readVisibleMessageText } from "../../../../../shared/device-sync-text.ts";
import type { Cursor, DeviceConnection, Message, Row } from "../../../../../shared/device-sync.ts";
import { useT } from "../../../i18n";
import type { ConversationCache } from "../../../platform/devices/conversation-cache";

export function MessageText({ row, cursor, connection, access, onError, children }: {
  row: Row<Message>;
  cursor: Cursor;
  connection?: DeviceConnection;
  access: ConversationCache;
  onError: (message: string) => void;
  children: (text: string, more: ReactNode) => ReactNode;
}) {
  const t = useT();
  const pending = useRef<AbortController | undefined>(undefined);
  const [loading, setLoading] = useState(false);
  const [body, setBody] = useState<{ signal: AbortSignal; text: string }>();
  const reference = row.textReference;
  const cacheKey = reference && `detail/${cursor.scope}/message-text/${cursor.dataEpoch}/${cursor.authorizationVersion}/${row.id}/${row.revision}/${reference.checksum}`;
  useEffect(() => {
    if (!cacheKey) return;
    const signal = access.signal;
    let mounted = true;
    void access.entry<string>(cacheKey).then((text) => {
      if (mounted && !signal.aborted && typeof text === "string") setBody({ signal, text });
    }).catch(() => {});
    return () => { mounted = false; };
  }, [access, cacheKey]);
  useEffect(() => () => pending.current?.abort(), []);
  const load = async () => {
    if (pending.current || !connection) return;
    const controller = new AbortController();
    const authority = access.signal;
    const signal = AbortSignal.any([controller.signal, authority]);
    pending.current = controller;
    setLoading(true);
    try {
      const full = await readVisibleMessageText(connection, row, cursor, signal);
      if (!signal.aborted && full.value) {
        setBody({ signal: authority, text: full.value.text });
        if (cacheKey) void access.entry(cacheKey, full.value.text).catch(() => {});
      }
    } catch (error) {
      if (!signal.aborted) onError((error as Error).message);
    } finally {
      pending.current = undefined;
      if (!controller.signal.aborted) setLoading(false);
    }
  };
  const expanded = !!body && !body.signal.aborted && body.signal === access.signal;
  return children(expanded ? body.text : row.value?.text ?? "",
    row.textReference && !expanded && (connection
      ? <button className="secondary" type="button" disabled={loading} onClick={load}>{t(loading ? "Loading…" : "Show full message")}</button>
      : <p>{t("Connect to load the full message.")}</p>));
}
