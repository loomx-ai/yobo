import { useEffect, useState } from "react";
import { LoaderCircle, Plug } from "lucide-react";
import { api } from "../../../../../shared/api";
import type { Connection, ConnectorLinkInput, ConnectorSetup } from "../../../../../shared/schema";
import { Select } from "../../../components/select";
import { useT } from "../../../i18n";
import { ConnectorToolSelection } from "../permissions/tool-selection";
import { withCatalogCopy } from "../catalog/catalog-copy";
import { connectorCredentialDescription, connectorCredentialLabel, connectorMethodLabel, useConnectorLocale } from "../connector-copy";

export function useConnectorSetup(appId?: string) {
  const [result, setResult] = useState<{ appId: string; setup?: ConnectorSetup; error?: string }>();
  const [reload, setReload] = useState(0);
  useEffect(() => {
    if (!appId) return;
    let live = true;
    void api<ConnectorSetup>(`/connector-apps/${appId}/setup`).then(withCatalogCopy).then((result) => {
      if (!live) return;
      const methods = result.methods.filter((m) => (m.type !== "oauth2" || m.managed) &&
        (appId !== "github" || m.type !== "custom_credential"));
      setResult({ appId, setup: { ...result, methods } });
    }).catch((e: Error) => { if (live) setResult({ appId, error: e.message }); });
    return () => { live = false; };
  }, [appId, reload]);
  return { ...(result?.appId === appId ? result : undefined), retry: () => { setResult(undefined); setReload((n) => n + 1); } };
}

export function ConnectorSetupForm({ appId, setup, busy, connect, replacing }: {
  appId: string; setup: ConnectorSetup; busy: boolean; connect: (input: ConnectorLinkInput) => Promise<void>; replacing?: Connection;
}) {
  const t = useT();
  const locale = useConnectorLocale();
  const [methodType, setMethodType] = useState(replacing?.authType ?? "");
  const [credentials, setCredentials] = useState<Record<string, string>>({});
  const [alias, setAlias] = useState("");
  const [selection, setSelection] = useState<string[]>();
  const method = setup.methods.find((m) => m.type === methodType) ?? setup.methods.find((m) => m.managed) ?? setup.methods[0];
  if (!method) return <p role="alert" className="connector-error">{t("This desktop version has no connection method for this app.")}</p>;
  const fields = method.type === "oauth2" ? [] : method.fields ?? [];
  const prior = replacing?.actions?.filter((action) => method.actions?.includes(action));
  const defaults = method.defaultActions ?? (appId === "github" ? method.actions?.filter((action) => action.startsWith("read.")) : method.actions);
  const actions = selection ?? (prior?.length ? prior : defaults);
  return <form className="connector-link-form" onSubmit={(e) => {
    e.preventDefault();
    const submitted = Object.fromEntries(fields.map((field) => [field.id, credentials[field.id] ?? field.defaultValue ?? ""]));
    setCredentials({});
    void connect({ alias, email: "", authorizationCode: "", read: true, send: true, authType: method.type, credentials: submitted, actions });
  }}>
    {appId === "github" && <p className="connector-description">{t(method.type === "oauth2" ?
      "GitHub will ask for access to public and private repositories and other account permissions. Choose which tools Yobo can use. Each write requires approval." :
      "Select the tools you want to use. Yobo filters classic tokens by granted scopes. For fine-grained tokens, GitHub checks access when each tool runs.")}</p>}
    {appId === "netease_mail" && <p className="connector-description">{t("Use the client authorization code from your mailbox settings, never your web login password.")}</p>}
    {appId !== "github" && appId !== "netease_mail" && fields.length > 0 && <p className="connector-description">{t("Enter the credentials from the provider's settings.")}</p>}
    {!replacing && (appId === "github" || appId === "gmail") && method.type === "oauth2" && <label>{t("Account alias")}<input maxLength={100} value={alias} onChange={(e) => setAlias(e.target.value)} /></label>}
    {setup.methods.length > 1 && <div className="connector-select-field">
      <span>{t("Connection method")}</span>
      <Select label={t("Connection method")} disabled={busy} value={method.type}
        options={setup.methods.map((m) => ({ value: m.type, label: connectorMethodLabel(locale, m) }))}
        onChange={(type) => {
          if (type === method.type) return;
          setCredentials({}); setSelection(undefined); setMethodType(type);
        }} />
    </div>}
    {fields.map((field) => {
      const description = connectorCredentialDescription(locale, field.description);
      return <label key={field.id}>{connectorCredentialLabel(locale, field.label, field.id)}
      {field.inputType === "textarea" || field.inputType === "json" ? <textarea
        value={credentials[field.id] ?? field.defaultValue ?? ""} required={field.required} disabled={busy} autoComplete="off"
        onChange={(e) => setCredentials({ ...credentials, [field.id]: e.target.value })} /> : <input
        type={field.secret || field.inputType === "password" ? "password" : "text"} value={credentials[field.id] ?? field.defaultValue ?? ""}
        required={field.required} disabled={busy} autoComplete={field.secret ? "new-password" : "off"}
        onChange={(e) => setCredentials({ ...credentials, [field.id]: e.target.value })} />}
      {description && <small className="connector-muted">{description}</small>}
    </label>;
    })}
    {method.actions && method.actions.length > 0 && <ConnectorToolSelection catalog key={method.type} available={method.actions} selected={actions ?? []} tools={setup.tools} disabled={busy} onChange={setSelection} />}
    <button className="primary" disabled={busy || !actions?.length}>{busy ? <LoaderCircle className="spin" size={16} /> : <Plug size={16} />}{t(method.type === "oauth2" ? "Continue in browser" : "Connect account")}</button>
  </form>;
}
