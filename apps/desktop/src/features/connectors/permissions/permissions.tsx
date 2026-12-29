import { useEffect, useState } from "react";
import { api } from "../../../../../shared/api";
import type { Connection, ConnectionGrant, ConnectorResource } from "../../../../../shared/schema";
import { useT, useErrorT, useSearchMatcher } from "../../../i18n";
import { accountAllowsTool, catalogAction, isWriteAction, mailTools, useActionLabel, usesCatalogTools } from "./connector-access";
import "./permissions.css";

export type PermissionSelection = { actions: string[]; resources: string[]; recipients: string[] };

type ResourceLoader = (id: string) => Promise<ConnectorResource[]>;
const localResources: ResourceLoader = (id) => api(`/connections/${id}/resources`);

export function PermissionFields({ connection, initial, onChange, disabled = false, supported = [], loadResources = localResources, scoped = false }: {
  connection: Pick<Connection, "id" | "appId" | "actions" | "canRead" | "canSend">;
  initial?: ConnectionGrant; onChange: (selection: PermissionSelection) => void; disabled?: boolean; supported?: string[];
  loadResources?: ResourceLoader; scoped?: boolean;
}) {
  const t = useT();
  const actionLabel = useActionLabel(!scoped);
  const errorT = useErrorT();
  const [resources, setResources] = useState<ConnectorResource[] | null>(null);
  const [error, setError] = useState("");
  const [actions, setActions] = useState(initial?.actions || []);
  const [selected, setSelected] = useState(initial?.resources || []);
  const [recipients, setRecipients] = useState((initial?.recipients || []).join("\n"));
  const [search, setSearch] = useState("");
  const matches = useSearchMatcher(search);
  const generic = usesCatalogTools(connection);
  useEffect(() => {
    if (generic) return;
    let live = true;
    void loadResources(connection.id).then((r) => { if (live) setResources(r); }).catch((e: Error) => { if (live) { setError(e.message); setResources([]); } });
    return () => { live = false; };
  }, [connection.id, generic, loadResources]);
  const publish = (nextActions = actions, nextResources = selected, nextRecipients = recipients) => onChange({ actions: nextActions, resources: nextResources, recipients: nextRecipients.split(/\n/).map((v) => v.trim().toLowerCase()).filter(Boolean) });
  const available = scoped ? connection.actions ?? [] : generic ? [...new Set([...(connection.actions ?? []), ...supported])].filter(catalogAction) : mailTools(connection.appId);
  return <div className="connector-permissions">
    <p className="connector-muted">{t(connection.appId === "github" ? "The Bot can request the tools you select. GitHub checks access to the target, and each write requires approval." : generic ? "Selected tools can access this account. Each write requires approval." : "Account access is scoped to this Bot. Writes follow its approval mode.")}</p>
    {!generic && <fieldset disabled={disabled}><legend>{t("Resources")}</legend>
      {resources === null ? <p role="status">{t("Loading resources…")}</p> : resources.length === 0 ? <small>{t("No resources available.")}</small> : <div className="connector-resource-list">{resources.map((r) => <label key={r.id}><input type="checkbox" checked={selected.includes(r.id)} onChange={(e) => { const next = e.target.checked ? [...selected, r.id] : selected.filter((id) => id !== r.id); setSelected(next); publish(actions, next); }} /><span>{r.name}<small>{r.id !== r.name && r.id}</small></span></label>)}</div>}
      {error && <p role="alert" className="connector-error">{errorT(error)}</p>}
    </fieldset>}
    {(scoped ? available.length : supported.length) > 12 && <input type="search" aria-label={t("Search tools")} placeholder={t("Search tools")} value={search} onChange={(e) => setSearch(e.target.value)} />}
    {[false, true].map((write) => {
      const group = available.filter((a) => isWriteAction(a) === write && matches(a, actionLabel(a)));
      return !!group.length && <fieldset key={String(write)} disabled={disabled}><legend>{t(write ? "Ask before writing" : "Read")}</legend><div className="connector-operations">{group.map((a) => {
        const unavailable = !accountAllowsTool(connection, a);
        return <label key={a}><input type="checkbox" disabled={unavailable || (generic && actions.length >= 128 && !actions.includes(a))} checked={!unavailable && actions.includes(a)} onChange={(e) => { const next = e.target.checked ? [...actions, a] : actions.filter((id) => id !== a); setActions(next); publish(next); }} /><span>{actionLabel(a)}{unavailable && <small className="connector-muted">{t("Not authorized for this account")}</small>}</span></label>;
      })}</div></fieldset>;
    })}
    {!generic && <label>{t("Allowed recipient addresses")}<textarea rows={2} placeholder={t("One address per line")} value={recipients} disabled={disabled} onChange={(e) => { setRecipients(e.target.value); publish(actions, selected, e.target.value); }} /></label>}
  </div>;
}

export function GrantEditor({ connection, botId, grant, refresh, supported }: {
  connection: Connection; botId: string; grant?: ConnectionGrant; refresh: () => Promise<unknown>; supported?: string[];
}) {
  const t = useT();
  const errorT = useErrorT();
  const initial = grant && { ...grant, actions: grant.actions.filter((action) => accountAllowsTool(connection, action)) };
  const [selection, setSelection] = useState<PermissionSelection>({
    actions: initial?.actions ?? [],
    resources: grant?.resources || [], recipients: grant?.recipients || [],
  });
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  return <form onSubmit={(e) => {
    e.preventDefault(); setBusy(true); setError("");
    void api(`/bots/${botId}/connection-grants/${connection.id}`, { expectedRevision: grant?.revision || 0, ...selection }, "PUT").then(refresh).catch((e: Error) => setError(e.message)).finally(() => setBusy(false));
  }}>
    <PermissionFields connection={connection} initial={initial} disabled={busy} onChange={setSelection} supported={supported} />
    {error && <p className="connector-error" role="alert">{errorT(error)}</p>}
    <button className="primary" disabled={busy}>{t("Save permissions")}</button>
  </form>;
}
