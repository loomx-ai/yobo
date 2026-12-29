import { useEffect, useState, type ReactNode } from "react";
import type { Connection, ConnectorResource } from "../../../../shared/schema";
import { Select } from "../../components/select";
import { useErrorT, useT } from "../../i18n";
import { AppIcon } from "./app-icon";
import { connectorAccountAlias, connectorName, useLocalizedConnectorName } from "./connector-copy";
import { PermissionFields, type PermissionSelection } from "./permissions/permissions";
import "./connectors.css";

export type AccessAccount = Pick<Connection, "id" | "alias" | "subject" | "actions" | "canRead" | "canSend">;

export function ConnectionAccessFrame({ id, appId, status, onExpand, children }: {
  id: string; appId: string; status: string; onExpand?: () => void; children?: ReactNode;
}) {
  const t = useT();
  const name = useLocalizedConnectorName(appId) ?? connectorName(t, appId);
  const pending = status === "pending";
  const [seen, setSeen] = useState(pending);
  useEffect(() => { if (pending) setSeen(true); }, [pending]);
  if (!pending && !seen) return null;
  const label = pending ? "Waiting for connection" : status === "skipped" ? "Connection request skipped." :
    status === "expired" ? "Expired" : status === "cancelled" ? "Connection request closed." : "Connection access granted.";
  return <article className="connector-work-card connection-access-card" data-connection-request={id}>
    <header><AppIcon app={appId} size={17} /><h4 role={pending ? undefined : "status"}>{name} · {t(label)}</h4></header>
    {pending && (children ?? <button className="secondary" disabled={!onExpand} onClick={onExpand}>{t("Choose an account")}</button>)}
  </article>;
}

export function ConnectionAccessFields({ appId, reason, accounts, accountID, onAccount, remember, onRemember,
  busy, error, onPermissions, loadResources, scoped, connect, allow, skip, cancel }: {
  appId: string; reason?: string; accounts: AccessAccount[]; accountID: string; onAccount: (id: string) => void;
  remember: boolean; onRemember?: (remember: boolean) => void; busy: boolean; error: string;
  onPermissions: (selection: PermissionSelection) => void; loadResources?: (id: string) => Promise<ConnectorResource[]>;
  scoped?: boolean; connect?: () => void; allow?: () => void; skip: () => void; cancel?: () => void;
}) {
  const t = useT();
  const errorT = useErrorT();
  const account = accounts.find((item) => item.id === accountID);
  return <>
    {reason && <p>{errorT(reason)}</p>}
    {accounts.length > 0 && <div className="connector-select-field">
      <span>{t("Choose an account")}</span>
      <Select label={t("Choose an account")} value={accountID} disabled={busy}
        options={[{ value: "", label: t("Choose an account") }, ...accounts.map((item) => ({ value: item.id,
          label: [connectorAccountAlias(t, { ...item, appId }), item.subject].filter(Boolean).join(" · ") }))]}
        onChange={onAccount} />
    </div>}
    {connect ? <button className="text-button" disabled={busy} onClick={connect}>{t(accounts.length ? "Add another account" : "Connect account")}</button> :
      !accounts.length && <p>{t("Connect an account on the host to grant access.")}</p>}
    {account && <>
      <PermissionFields key={account.id} connection={{ ...account, appId }} disabled={busy} onChange={onPermissions} loadResources={loadResources} scoped={scoped} />
      {onRemember ? <div className="connector-select-field">
        <span>{t("Access duration")}</span>
        <Select label={t("Access duration")} value={remember ? "remember" : "work"} disabled={busy}
          options={[{ value: "work", label: t("Only this work") }, { value: "remember", label: t("Also allow this Bot in future") }]}
          onChange={(value) => onRemember(value === "remember")} />
      </div> : <p>{t("Only this work")}</p>}
    </>}
    {error && <p role="alert" className="connector-error">{errorT(error)}</p>}
    <div className="connector-actions">
      <button className="primary" disabled={busy || !account || !allow} onClick={allow}>{t("Allow selected access")}</button>
      <button className="secondary" disabled={busy} onClick={skip}>{t("Skip")}</button>
      {cancel && <button className="secondary" disabled={busy} onClick={cancel}>{t("Cancel")}</button>}
    </div>
  </>;
}
