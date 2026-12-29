import { useState } from "react";
import { MoreHorizontal } from "lucide-react";
import { api } from "../../../../../shared/api";
import type { Connection } from "../../../../../shared/schema";
import { useErrorT, useT } from "../../../i18n";
import { connectorAccountAlias } from "../connector-copy";
import { needsConnectorReconnect } from "../permissions/connector-access";
import { disconnect, isConnected } from "./connection";

export function AccountRow({ connection, refresh, reconnect, disconnectInHeader }: {
  connection: Connection; refresh: () => Promise<unknown>; reconnect?: () => void; disconnectInHeader: boolean;
}) {
  const t = useT();
  const errorT = useErrorT();
  const needsReconnect = needsConnectorReconnect(connection);
  const active = isConnected(connection);
  const displayAlias = connectorAccountAlias(t, connection);
  const [alias, setAlias] = useState(connection.alias);
  const [editing, setEditing] = useState(false);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const act = async (work: () => Promise<unknown>) => {
    setBusy(true); setError("");
    try {
      try { await work(); } finally { await refresh(); }
    } catch (e) { setError((e as Error).message); }
    finally { setBusy(false); }
  };
  return <section className="connector-account">
    <div className="connector-account-header"><div className="connector-grow"><strong>{displayAlias}</strong>{(displayAlias !== connection.subject || connection.organization) && <small>{connection.subject}{connection.organization && ` · ${connection.organization}`}</small>}</div><span className={`connector-account-status ${active ? "connected" : ""}`}>{t(needsReconnect && connection.status === "active" ? "Reconnect required" : active ? "Connected" : "Disconnected")}</span>
      {(connection.status !== "disconnected" || reconnect) && <details className="connector-more"><summary aria-label={t("Manage")}><MoreHorizontal size={18} /></summary><div>
        {connection.status === "active" && <button onClick={(e) => { e.currentTarget.closest("details")?.removeAttribute("open"); setAlias(connection.alias); setEditing(!editing); }}>{t("Rename")}</button>}
        {reconnect && <button className="connector-reconnect" disabled={busy} onClick={reconnect}>{t("Reconnect")}</button>}
        {connection.status === "active" && !disconnectInHeader && <button disabled={busy} onClick={(e) => { e.currentTarget.closest("details")?.removeAttribute("open"); if (window.confirm(t("Disconnect this account and revoke its Bot permissions?"))) act(() => disconnect(connection)); }}>{t("Disconnect")}</button>}
        {connection.status === "revocation_pending" && <button disabled={busy} onClick={() => act(() => disconnect(connection))}>{t("Retry revocation")}</button>}
      </div></details>}
    </div>
    {editing && <form className="row" onSubmit={(e) => { e.preventDefault(); act(async () => { await api(`/connections/${connection.id}`, { alias, expectedRevision: connection.revision }, "PATCH"); setEditing(false); }); }}><input aria-label={t("Account alias")} maxLength={100} value={alias} onChange={(e) => setAlias(e.target.value)} /><button disabled={busy}>{t("Save")}</button></form>}
    {connection.notice && <p className="connector-muted">{errorT(connection.notice)}</p>}
    {error && <p role="alert" className="connector-error">{errorT(error)}</p>}
  </section>;
}
