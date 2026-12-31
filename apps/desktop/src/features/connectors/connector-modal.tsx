import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { ArrowLeft, Box, ChevronDown, ChevronRight, ExternalLink, Plug, Plus, Check, LoaderCircle, MoreHorizontal, Search, X } from "lucide-react";
import { api } from "../../../../shared/api";
import type { AppRef, AppSkill, ConnectorApp, ConnectorLinkInput, State, Connection } from "../../../../shared/schema";
import type { TranslationKey } from "../../../../shared/locales/translation-key";
import { Modal } from "../../components/modal";
import { IconButton } from "../../components/icon-button";
import { Select } from "../../components/select";
import { useT, useErrorT, useSearchMatcher } from "../../i18n";
import { getDesktop } from "../../platform/desktop";
import { GrantEditor } from "./permissions/permissions";
import { accountTools, isWriteAction, useActionLabel } from "./permissions/connector-access";
import { AccountRow } from "./accounts/account-row";
import { disconnect, isConnected } from "./accounts/connection";
import searchAliases from "../../../../shared/locales/search-aliases.json" with { type: "json" };
import { ConnectorToolSelection } from "./permissions/tool-selection";
import { ConnectorToolPreview } from "./catalog/tool-preview";
import { ConnectorSetupForm, useConnectorSetup } from "./accounts/connector-setup";
import { useConnectorLinks } from "./accounts/use-connector-links";
import { catalogDescription, featured, useConnectorCatalog } from "./catalog/connector-catalog";
import { connectorAccountAlias, connectorName, connectorCategoryKey, connectorCategoryLabel, connectorMethodLabel, localizedConnectorName, useConnectorLocale } from "./connector-copy";
import { AppIcon } from "./app-icon";
import { DeviceAccess, macApp } from "./catalog/device-access";
import { DingTalkEventConnection, dingTalkEventApp } from "../routines/dingtalk-event-connection";
import "./connectors.css";

const catalogPage = 48;
const visibleCategoryCount = 5;
const visibleSkillCount = 5;
const multiAccountApps = new Set(["github", "gmail", "netease_mail", "126", "163"]);
type AppMutation = { pending?: "remove" | "add" | "disconnect"; error?: string };

function homepage(raw?: string) {
  try {
    const url = new URL(raw ?? "");
    if (url.protocol === "https:" && !url.username && !url.password) return url;
  } catch {}
}

export function ConnectorModal({ open, onClose, state, refresh, initialBotId, initialAppId, connectOnOpen, signedIn, onSignIn, onDraft }: {
  open: boolean; onClose: () => void; state: State; refresh: () => Promise<unknown>; initialBotId?: string; initialAppId?: string;
  connectOnOpen?: boolean; signedIn: boolean; onSignIn: (appId?: string) => void; onDraft?: (text: string, ref: AppRef) => void;
}) {
  const t = useT();
  const errorT = useErrorT();
  const locale = useConnectorLocale(open);
  const actionLabel = useActionLabel(open);
  const { apps, catalogLoading, catalogFailed, reloadCatalog } = useConnectorCatalog(open, signedIn, state.appInstalls);
  const catalogBody = useRef<HTMLDivElement>(null);
  const catalogEnd = useRef<HTMLDivElement>(null);
  const backButton = useRef<HTMLButtonElement>(null);
  const catalogPosition = useRef<{ top: number; id: string } | null>(null);
  const returnFocus = useRef(false);
  const [limit, setLimit] = useState(catalogPage);
  const [tab, setTab] = useState("all");
  const [category, setCategory] = useState("");
  const [selected, setSelected] = useState("");
  const [search, setSearch] = useState("");
  const [skillId, setSkillId] = useState("");
  const [showAllSkills, setShowAllSkills] = useState(false);
  const [botChoice, setBotChoice] = useState("");
  const [accountChoice, setAccountChoice] = useState("");
  const [toolsOpen, setToolsOpen] = useState(false);
  const [form, setForm] = useState<ConnectorLinkInput>({ alias: "", email: "", authorizationCode: "", read: true, send: true });
  const [adding, setAdding] = useState<false | "details" | "catalog">(false);
  const [replacing, setReplacing] = useState<Connection>();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [appMutations, setAppMutations] = useState<Record<string, AppMutation>>({});
  const finishLink = useCallback(() => { setAdding(false); setReplacing(undefined); }, []);
  const links = useConnectorLinks({ open, appId: selected, links: state.appLinks, refresh, onSettled: finishLink, onError: setError });
  const { attempt, pendingID } = links;
  useEffect(() => {
    if (!open || !initialAppId) return;
    setSelected(initialAppId); setSkillId(""); setShowAllSkills(false); setAccountChoice(""); setBotChoice(""); setToolsOpen(false);
    if (connectOnOpen) {
      catalogPosition.current = { top: 0, id: initialAppId };
      setAdding("catalog");
    }
  }, [open, initialAppId, connectOnOpen]);
  const app = apps.find((a) => a.id === selected);
  const appMutation = appMutations[selected];
  const removing = appMutation?.pending === "remove";
  const detailBusy = busy || !!appMutation?.pending;
  const installed = state.appInstalls?.find((install) => install.id === selected)?.enabled ?? app?.installed;
  const device = app?.id === macApp.id;
  const pureSkills = app?.id === "yobo-writing";
  const dingTalkEvents = app?.id === dingTalkEventApp;
  const { setup, error: setupError, retry: retrySetup } = useConnectorSetup(open && app?.catalogDriven ? app.id : undefined);
  const mailboxAuth = app?.id === "126" || app?.id === "163";
  const selectedActions = form.actions ?? (app?.actions.length ? app.actions : undefined);
  const authorizationPage = `https://mail.${app?.id === "126" ? "126" : "163"}.com/html/authcode/index.html`;
  const appAccounts = signedIn ? (state.connections || []).filter((c) => c.appId === selected) : [];
  const activeAccounts = appAccounts.filter((c) => c.status === "active");
  const accounts = appAccounts.filter((c) => c.status !== "disconnected");
  const singleActiveAccount = accounts.length === 1 ? activeAccounts[0] : undefined;
  const connected = signedIn ? (state.connections || []).filter(isConnected) : [];
  const toolAccounts = accounts.filter(isConnected);
  const currentBot = state.bots.find((b) => b.id === initialBotId);
  const toolBot = state.bots.find((b) => b.id === botChoice) ?? currentBot;
  const toolAccount = toolAccounts.find((c) => c.id === accountChoice) ?? toolAccounts[0];
  const toolGrant = state.connectionGrants?.find((g) => g.botId === toolBot?.id && g.connectionId === toolAccount?.id && !g.workItemId);
  const eligibleTools = toolAccount ? accountTools(toolAccount) : [];
  const enabledTools = eligibleTools.filter((action) => toolGrant?.actions.includes(action)).length;
  const previewTools = [...new Set(setup?.methods.flatMap((m) => m.actions ?? []) ?? app?.actions ?? [])];
  const noConnectionMethod = setup?.methods.length === 0;
  const canConnect = !device && !pureSkills && !dingTalkEvents && !noConnectionMethod && (!app?.catalogDriven || !!setup);
  const hasConnector = !!app && (canConnect || accounts.length > 0);
  const skills = app?.skills ?? [];
  const features = [
    hasConnector && t("1 app"),
    device && t("Device access"),
    skills.length > 0 && t(skills.length === 1 ? "1 skill" : "{count} skills", { count: skills.length }),
  ].filter(Boolean);
  const referenceTools = toolAccounts.length === 0 && previewTools.length === 0
    ? Object.keys(setup?.tools ?? {}).sort((a, b) => Number(isWriteAction(a)) - Number(isWriteAction(b))) : [];
  const methods = [...new Set(setup?.methods.map((m) => connectorMethodLabel(locale, m)))];
  const categories = [...new Set(setup?.categories?.map((category) => connectorCategoryLabel(locale, category)))];
  const website = homepage(app?.homepageUrl);
  const describeApp = (app: ConnectorApp) => catalogDescription(app, locale, t);
  const description = setup?.overview?.[locale] || setup?.summary?.[locale] ||
    (app && describeApp(app)) || setup?.description;
  const connectedIDs = new Set(connected.map((c) => c.appId));
  const myIDs = new Set([...(state.appInstalls ?? []).filter((a) => a.enabled).map((a) => a.id), ...connectedIDs,
    ...(state.appLinks ?? []).map((a) => a.appId), ...links.pendingAttemptApps,
    ...((state.connections ?? []).filter((c) => c.status === "revocation_pending").map((c) => c.appId))]);
  const myIcons = apps.filter((a) => myIDs.has(a.id)).slice(0, 4);
  const term = search.trim();
  const matches = useSearchMatcher(term);
  const catalogCategories = useMemo(() => {
    const options = new Map<string, { value: string; label: string; count: number }>();
    for (const app of apps) {
      for (const name of app.categories ?? []) {
        const value = connectorCategoryKey(name);
        const option = options.get(value);
        if (option) option.count++;
        else options.set(value, { value, label: connectorCategoryLabel(locale, name), count: 1 });
      }
    }
    return [...options.values()].sort((a, b) => b.count - a.count || a.label.localeCompare(b.label, locale));
  }, [apps, locale]);
  const activeCategory = tab === "all" && catalogCategories.some((option) => option.value === category) ? category : "";
  const resetCatalogPage = () => {
    setLimit(catalogPage);
    if (catalogBody.current) catalogBody.current.scrollTop = 0;
  };
  const pickCategory = (value: string) => { setCategory(value); resetCatalogPage(); };
  const appName = (a: ConnectorApp) => a.id === macApp.id ? t("This Mac") : a.id === "yobo-writing" ? t("Writing") :
    a.id === "netease_mail" ? t("NetEase Mail") : localizedConnectorName(locale, a.id) ?? connectorName(t, a.id, a.name);
  const matchingSkill = (a: ConnectorApp) => term ? a.skills?.find((s) => matches(s.id, s.title, s.summary, t(s.title as TranslationKey), t(s.summary as TranslationKey))) : undefined;
  const rank = (a: ConnectorApp) => (myIDs.has(a.id) ? -30 : 0) +
    ((featured.indexOf(a.id) + 1) || (a.id === macApp.id || a.skills?.length ? 9 : 10));
  const matching = apps.filter((a) => {
    if ((a.id === "126" || a.id === "163") && !myIDs.has(a.id)) return false;
    if (tab !== "all" && !myIDs.has(a.id)) return false;
    if (activeCategory && !a.categories?.some((name) => connectorCategoryKey(name) === activeCategory)) return false;
    return !term || matches(a.id, a.name, appName(a), a.id === "netease_mail" ? searchAliases.netease_mail : undefined)
      || matches(describeApp(a), a.summary?.en, a.summary?.["zh-CN"], a.summary?.["zh-TW"]) || !!matchingSkill(a);
  });
  if (apps.some((a) => a.catalogDriven)) matching.sort((a, b) => rank(a) - rank(b));
  const showCatalogEnd = open && !app && matching.length > limit;
  useLayoutEffect(() => {
    const root = catalogBody.current;
    const end = catalogEnd.current;
    if (!showCatalogEnd || !root || !end) return;
    const observer = new IntersectionObserver(([entry]) => {
      if (entry?.isIntersecting) setLimit(limit + catalogPage);
    }, { root, rootMargin: "0px 0px 240px" });
    observer.observe(end);
    return () => {
      observer.disconnect();
      observer.takeRecords();
    };
  }, [showCatalogEnd, limit, term, tab, activeCategory]);
  useLayoutEffect(() => {
    if (!open || !catalogBody.current) return;
    if (app) {
      catalogBody.current.scrollTop = 0;
      backButton.current?.focus({ preventScroll: true });
      if (skillId) {
        const skill = catalogBody.current.querySelector<HTMLElement>(`[data-skill="${CSS.escape(skillId)}"] summary`);
        skill?.scrollIntoView({ block: "nearest" });
        skill?.focus({ preventScroll: true });
      }
    } else if (returnFocus.current && catalogPosition.current) {
      const { id, top } = catalogPosition.current;
      catalogBody.current.scrollTop = top;
      catalogBody.current.querySelector<HTMLElement>(`[data-app="${CSS.escape(id)}"] .connector-app-details`)?.focus({ preventScroll: true });
      returnFocus.current = false;
    }
  }, [open, app?.id, skillId]);
  const resetForm = () => { setForm({ alias: "", email: "", authorizationCode: "", read: true, send: true }); setAdding(false); setReplacing(undefined); setError(""); };
  const start = (account?: Connection) => {
    if (!signedIn) { onSignIn(); return; }
    resetForm();
    links.clear();
    setReplacing(account);
    if (account && mailboxAuth) setForm({ alias: "", email: account.subject, authorizationCode: "", read: true, send: true });
    setAdding("details");
  };
  const back = () => {
    if (busy) return;
    if (adding !== "details") { returnFocus.current = true; setSelected(""); setSkillId(""); }
    resetForm();
  };
  const act = async (work: () => Promise<unknown>) => { if (busy) return; setBusy(true); setError(""); try { await work(); await refresh(); } catch (e) { setError((e as Error).message); } finally { setBusy(false); } };
  const mutateApp = async (pending: NonNullable<AppMutation["pending"]>, work: () => Promise<unknown>) => {
    if (!app || detailBusy) return;
    const id = app.id;
    setAppMutations((current) => ({ ...current, [id]: { pending } }));
    let error: string | undefined;
    try {
      await work();
      await refresh();
    } catch (e) {
      error = (e as Error).message;
      await refresh();
    } finally {
      setAppMutations((current) => ({ ...current, [id]: { error } }));
    }
  };
  const link = (input: ConnectorLinkInput) => act(async () => {
    if (!app) return;
    await links.begin({ ...input, alias: replacing?.alias ?? input.alias, replaceConnectionId: replacing?.id }, () => setAdding(false));
  });
  const check = () => act(links.check);
  const cancel = () => act(links.cancel);
  const close = () => { resetForm(); onClose(); };
  const skillState = (skill: AppSkill) => {
    const account = skill.actions?.length ? toolAccount : undefined;
    const missing = (skill.actions ?? []).filter((a) => !account?.canRead || !account.actions?.includes(a));
    const grant = state.connectionGrants?.find((g) => g.botId === initialBotId && g.connectionId === account?.id && !g.workItemId);
    const denied = (skill.actions ?? []).filter((a) => !grant?.actions.includes(a));
    const reason = !installed ? t(pureSkills ? "Add this app before using its skill." : "Connect an account before using this skill.") :
      skill.actions?.length && !account ? t("Connect an account before using this skill.") :
      missing.length ? t("Account tools missing: {tools}", { tools: missing.map(actionLabel).join(", ") }) :
      denied.length ? t("Allow these tools for the current Bot: {tools}", { tools: denied.map(actionLabel).join(", ") }) :
      !onDraft ? t("Open a Yobo conversation to use this skill.") : "";
    return { account, reason };
  };
  const openApp = (a: ConnectorApp, skill?: AppSkill) => {
    catalogPosition.current = { top: catalogBody.current?.scrollTop ?? 0, id: a.id };
    resetForm(); setSelected(a.id); setSkillId(skill?.id ?? ""); setBotChoice(""); setAccountChoice(""); setToolsOpen(false);
    setShowAllSkills(!!skill && (a.skills?.findIndex((s) => s.id === skill.id) ?? -1) >= visibleSkillCount);
  };
  const cards = (items: ConnectorApp[]) => <div className="connector-catalog">{items.map((a) => {
    const connected = connectedIDs.has(a.id);
    const pending = links.isPending(a.id);
    const skill = matchingSkill(a);
    const connect = a.connectable && !myIDs.has(a.id) && !pending && !skill && !appMutations[a.id]?.pending;
    return <div className="connector-app-row" key={a.id} data-app={a.id}>
      <button type="button" className="connector-app-details" onClick={() => openApp(a, skill)}>
      <AppIcon app={a.id} iconUrl={a.iconUrl} size={26}/>
      <span className="connector-grow connector-app-copy">
        <strong>{appName(a)}</strong>
        <small>{skill ? t("Skill: {name}", { name: t(skill.title as TranslationKey) }) : describeApp(a) || t("No description available.")}</small>
      </span>
      {!connect && <span className={`connector-row-status ${connected ? "connected" : "connector-connect-button"}`}>{connected && <Check size={15}/>}<span>{t(pending ? "Waiting for authorization" : connected ? "Connected" : myIDs.has(a.id) ? a.id === "yobo-writing" ? "Added" : "Not connected" : "View details")}</span></span>}
      </button>
      {connect && <button type="button" className="connector-row-status connector-connect-button connector-quick-connect" aria-label={t("Connect to {app}", { app: appName(a) })} onClick={() => {
        if (!signedIn) { onSignIn(a.id); return; }
        openApp(a); setAdding("catalog");
      }}>{t("Connect")}</button>}
    </div>;
  })}</div>;
  const visible = matching.slice(0, limit);
  const defaultCatalog = tab === "all" && !term && !activeCategory;
  const recommended = visible.filter((a) => featured.slice(0, 4).includes(a.id));
  const local = visible.filter((a) => a.id === macApp.id);
  const skillApps = visible.filter((a) => a.skills?.length && !recommended.includes(a));
  const others = visible.filter((a) => !recommended.includes(a) && !local.includes(a) && !skillApps.includes(a));
  if (!open) return null;
  return <Modal wide headerless title={t("Apps")} onClose={close}>
    <div className={`connector-shell${app ? " connector-detail-shell" : ""}`}>
      <header className="connector-toolbar">
        {app || tab === "added" ? <button ref={backButton} type="button" className="icon-button" aria-label={t("Back to apps")} title={t("Back to apps")} onClick={app ? back : () => { setTab("all"); setSearch(""); resetCatalogPage(); }}><ArrowLeft size={18}/></button> : <span/>}
        <IconButton icon={X} label={t("Close")} onClick={close}/>
      </header>
      <div className="connector-body" ref={catalogBody}>
      {app ? <>
        <div className="connector-detail-heading">
          <AppIcon app={app.id} iconUrl={app.iconUrl} size={32} />
          <div className="connector-grow connector-detail-copy">
            <h3>{appName(app)}</h3>
          </div>
          {!adding && !device && <div className="connector-detail-actions">
            {pureSkills && !installed && <button className="primary" disabled={detailBusy} onClick={() => void mutateApp("add", () => api(`/connector-apps/${app.id}/install`, {}))}><Plus size={15}/>{t("Add")}</button>}
            {canConnect && !pendingID && !activeAccounts.length && <button className="primary connector-add-account" disabled={detailBusy} onClick={() => start()}>{t("Connect account")}</button>}
            {singleActiveAccount && canConnect && !pendingID && <button className="connector-reconnect" disabled={detailBusy} onClick={() => start(singleActiveAccount)}>{t("Reconnect")}</button>}
            {singleActiveAccount && <button className="connector-disconnect" disabled={detailBusy} onClick={() => {
              if (window.confirm(t("Disconnect this account and revoke its Bot permissions?"))) void mutateApp("disconnect", () => disconnect(singleActiveAccount));
            }}>{t("Disconnect")}</button>}
            {(installed || removing) && <details className="connector-more"><summary aria-label={t("Manage app")}><MoreHorizontal size={18}/></summary><div>
              <button className="connector-remove-app" disabled={detailBusy} aria-busy={removing}
                onClick={() => { if (window.confirm(t(pureSkills ? "Remove this app and its skills?" : "Remove this app and revoke all its accounts and Bot permissions?"))) void mutateApp("remove", () => api(`/connector-apps/${app.id}/install`, undefined, "DELETE")); }}>
                {removing && <LoaderCircle className="spin" size={15} aria-hidden="true"/>}{t(removing ? "Removing app…" : "Remove app")}
              </button>
            </div></details>}
          </div>}
        </div>
        {description && <p className="connector-description connector-detail-description">{description}</p>}
        {dingTalkEvents && <DingTalkEventConnection installed={installed} refresh={refresh} />}
        {adding ? app.catalogDriven ? attempt?.status !== "pending" && (
          setupError ? <p role="alert" className="connector-error">{t("Couldn't load connector details.")} <button onClick={retrySetup}>{t("Retry")}</button></p> :
          setup ? <ConnectorSetupForm key={app.id} appId={app.id} setup={setup} busy={busy} connect={link} replacing={replacing} /> :
          <p role="status">{t("Loading connection options…")}</p>
        ) : <form className="connector-link-form" onSubmit={(e) => {
          e.preventDefault();
          void link({ ...form, alias: mailboxAuth ? "" : form.alias, actions: selectedActions });
          setForm((v) => ({ ...v, authorizationCode: "" }));
        }}>

          {!mailboxAuth && <label>{t("Account alias")}<input maxLength={100} value={form.alias} onChange={(e) => setForm({ ...form, alias: e.target.value })} /></label>}
          {mailboxAuth && <><label>{t("Email address")}<input type="email" required autoComplete="off" value={form.email} onChange={(e) => setForm({ ...form, email: e.target.value })} /></label><label><span className="connector-code-heading"><span>{t("Client authorization code")}</span><a href={authorizationPage} target="_blank" rel="noopener noreferrer">{t("Get authorization code")}<ExternalLink size={12}/></a></span><input type="password" aria-label={t("Client authorization code")} required autoComplete="new-password" value={form.authorizationCode} onChange={(e) => setForm({ ...form, authorizationCode: e.target.value })} /></label><small className="connector-code-instructions">{t("Click Get authorization code, sign in to your mailbox and enable IMAP/SMTP. Select Add authorization password and complete verification, then paste the generated code above.")}</small></>}
          {selectedActions && <ConnectorToolSelection key={app.id} available={app.actions} selected={selectedActions} disabled={busy} onChange={(actions) => setForm({ ...form, actions, read: actions.some((a) => !isWriteAction(a)), send: actions.some(isWriteAction) })}/>}
          <button className="primary" disabled={busy || selectedActions?.length === 0}>{busy ? <LoaderCircle className="spin" size={16} /> : <Plug size={16} />}{t(mailboxAuth ? "Connect account" : "Continue in browser")}</button>
        </form> : <>
          {setupError && <p role="alert" className="connector-error">{t("Couldn't load connector details.")} <button onClick={retrySetup}>{t("Retry")}</button></p>}
          {noConnectionMethod && <p className="connector-muted connector-availability">{t("This desktop version has no connection method for this app.")}</p>}
          {device && <DeviceAccess/>}
          {accounts.length > 0 && <section className="connector-detail-section"><h4 className="connector-section-label">{t("Accounts")}</h4><div className="section-card connector-accounts">
            {accounts.map((c) => <AccountRow key={c.id} connection={c} refresh={refresh} disconnectInHeader={c === singleActiveAccount}
              reconnect={!canConnect || detailBusy || pendingID || c === singleActiveAccount || c.status === "revocation_pending" ? undefined : () => start(c)} />)}
            {!!activeAccounts.length && multiAccountApps.has(app.id) && canConnect && !pendingID && <button className="connector-account connector-add-another" disabled={detailBusy} onClick={() => start()}><Plus size={15}/>{t("Add another account")}</button>}
          </div></section>}
          {hasConnector && <section className="connector-detail-section"><h4 className="connector-section-label">{t("Apps")} <span>1</span></h4>
            <div className="section-card"><div className="connector-feature-row">
              <AppIcon app={app.id} iconUrl={app.iconUrl} size={18} />
              <div className="connector-grow"><strong>{appName(app)}</strong><small>{t("Connector")}</small></div>
            </div></div>
          </section>}
          {(toolAccounts.length > 0 || previewTools.length > 0 || referenceTools.length > 0) && <section className="connector-detail-section"><h4 className="connector-section-label">{t("Tools")}</h4>
            {toolAccount && toolBot && <details className="section-card connector-tool-list" open={toolsOpen} onToggle={(e) => setToolsOpen(e.currentTarget.open)}>
              <summary>{toolBot.name} · {t("{enabled}/{total} tools enabled", { enabled: enabledTools, total: eligibleTools.length })}<ChevronDown size={15}/></summary>
              {toolsOpen && <div className="connector-grant-body">
                <div className="connector-grant-selects">
                  <div className="connector-select-field"><span>{t("Bot")}</span><Select label={t("Bot")} value={toolBot.id} options={state.bots.map((b) => ({ value: b.id, label: b.name }))} onChange={setBotChoice}/></div>
                  {toolAccounts.length > 1 && <div className="connector-select-field"><span>{t("Account")}</span><Select label={t("Account")} value={toolAccount.id} options={toolAccounts.map((a) => ({ value: a.id, label: connectorAccountAlias(t, a), description: a.subject }))} onChange={setAccountChoice}/></div>}
                </div>
                <GrantEditor key={JSON.stringify([toolBot.id, toolAccount.id, toolAccount.revision, toolGrant?.revision])} connection={toolAccount} botId={toolBot.id} grant={toolGrant} refresh={refresh} supported={previewTools}/>
              </div>}
            </details>}
            {toolAccounts.length === 0 && previewTools.length > 0 && <ConnectorToolPreview key={app.id} actions={previewTools} tools={setup?.tools}
              summary={t("{count} tools supported", { count: previewTools.length })}/>}
            {referenceTools.length > 0 && <ConnectorToolPreview key={app.id} actions={referenceTools} tools={setup?.tools}
              summary={t("{count} OpenConnector tools · reference only", { count: referenceTools.length })}/>}
          </section>}
          {skills.length > 0 && <section className="connector-detail-section"><h4 className="connector-section-label">{t("Skills")} <span>{skills.length}</span></h4>
            <div className="section-card">
            {(showAllSkills ? skills : skills.slice(0, visibleSkillCount)).map((skill) => {
              const { reason, account } = skillState(skill);
              return <details key={skill.id} data-skill={skill.id} className="connector-skill" open={skill.id === skillId || undefined}>
                <summary className="connector-feature-row">
                  <Box size={17} aria-hidden="true"/>
                  <span className="connector-grow"><strong>{t(skill.title as TranslationKey)}</strong><small>{t(skill.summary as TranslationKey)}</small></span>
                  <ChevronDown size={15} aria-hidden="true"/>
                </summary>
                <div className="connector-grant-body">
                  <p className="connector-muted">{skill.actions?.length ? t("Requires: {tools}", { tools: skill.actions.map(actionLabel).join(", ") }) : t("Uses the current Bot. No account required.")}</p>
                  {account && currentBot && <p className="connector-muted">{currentBot.name} · {connectorAccountAlias(t, account)}</p>}
                  <p className="connector-skill-example">{t(skill.example as TranslationKey)}</p>
                  {reason && <p className="connector-muted">{reason}</p>}
                  <button className="connector-pill" disabled={!!reason || detailBusy} onClick={() => {
                    if (!skillState(skill).reason) { close(); onDraft?.(t(skill.example as TranslationKey), { appId: app.id, skillId: skill.id, connectionId: account?.id, label: t(skill.title as TranslationKey) }); }
                  }}>{t("Put in chat")}</button>
                </div>
              </details>;
            })}
            {skills.length > visibleSkillCount && <button className="connector-more-skills" aria-expanded={showAllSkills} onClick={() => {
              if (showAllSkills && skills.findIndex((skill) => skill.id === skillId) >= visibleSkillCount) setSkillId("");
              setShowAllSkills(!showAllSkills);
            }}>{t(showAllSkills ? "Show fewer skills" : "{count} more skills", { count: skills.length - visibleSkillCount })}</button>}
            </div>
          </section>}
          {(features.length > 0 || website || categories.length > 0 || methods.length > 0 || noConnectionMethod) && <section className="connector-detail-section"><h4 className="connector-section-label">{t("Information")}</h4><dl className="section-card connector-info">
            {features.length > 0 && <><dt>{t("Features")}</dt><dd>{features.join(locale === "en" ? ", " : "、")}</dd></>}
            {website && <><dt>{t("Website")}</dt><dd><a href={website.href} target="_blank" rel="noopener noreferrer">{website.hostname}</a></dd></>}
            {(features.length > 0 || noConnectionMethod) && <><dt>{t("Availability")}</dt><dd>{t(noConnectionMethod && !hasConnector ? "Reference only" : "Built in")}</dd></>}
            {categories.length > 0 && <><dt>{t("Categories")}</dt><dd>{categories.join(" · ")}</dd></>}
            {methods.length > 0 && <><dt>{t("Connection method")}</dt><dd>{methods.join(" / ")}</dd></>}
          </dl></section>}
        </>}
        {pendingID && <div className="connector-notice"><p role="status">{t("Authorization pending. Complete the browser step, then check again.")}</p><div className="connector-actions">
          <button disabled={busy} onClick={() => void check()}>{t("Check connection")}</button>
          {getDesktop()?.openConnectorAuthorization && <button disabled={busy} onClick={() => void act(() => getDesktop()!.openConnectorAuthorization(pendingID))}>{t("Continue in browser")}</button>}
          <button disabled={busy} onClick={() => void cancel()}>{t("Cancel authorization")}</button>
        </div></div>}
        {!adding && attempt && ["failed", "expired", "canceled"].includes(attempt.status) && <p role="status" className="connector-notice">{attempt.notice ? errorT(attempt.notice) : t(attempt.status === "expired" ? "Connection expired. Start again." : attempt.status === "failed" ? "Connection failed. Try again." : "Authorization canceled.")}</p>}
        {!adding && appMutation?.error && <p role="alert" className="connector-error">{errorT(appMutation.error)}</p>}
      </> : <>
        <div className="connector-catalog-heading"><h2>{t(tab === "all" ? "Apps" : "My apps")}</h2>{tab === "all" && <button className="connector-connected-filter" onClick={() => { setTab("added"); setSearch(""); resetCatalogPage(); }}><span className="connector-connected-icons">{myIcons.map((a) => <AppIcon key={a.id} app={a.id} iconUrl={a.iconUrl} size={14}/>)}</span><span>{t("My apps")}</span><ChevronRight size={15}/></button>}</div>
        <div className="connector-search"><Search size={17}/><input type="search" aria-label={t("Search")} placeholder={t("Search apps and skills")} value={search} onChange={(e) => { setSearch(e.target.value); resetCatalogPage(); }} /></div>
        {tab === "all" && catalogCategories.length > 0 && <div className="connector-categories" role="group" aria-label={t("Categories")}>
          <button type="button" aria-pressed={!activeCategory} onClick={() => pickCategory("")}>{t("All apps")}</button>
          {catalogCategories.slice(0, visibleCategoryCount).map(({ value, label }) => <button type="button" key={value} aria-pressed={activeCategory === value} onClick={() => pickCategory(value)}>{label}</button>)}
          {catalogCategories.length > visibleCategoryCount && <Select label={t("More")} value={activeCategory} options={catalogCategories.slice(visibleCategoryCount)} onChange={pickCategory} />}
        </div>}
        {!catalogLoading && catalogFailed && tab === "all" && <p className="connector-notice" role="alert">{t("Couldn't load the desktop connector list.")} <button onClick={reloadCatalog}>{t("Retry")}</button></p>}
        {defaultCatalog ? ([
          ["Recommended", recommended], ["This Mac", local], ["Skill apps", skillApps], ["More apps", others],
        ] as const).map(([title, items]) => !!items.length && <section key={title} className="connector-catalog-section"><h3>{t(title)}</h3>{cards(items)}</section>) : cards(visible)}
        {showCatalogEnd && <div ref={catalogEnd} aria-hidden="true" />}
        {tab === "added" && myIDs.size === 0 ? <p className="connector-empty">{t("No apps added yet.")}</p>
          : (term || activeCategory) && !catalogLoading && !matching.length && <p className="connector-empty">{t("No matching apps.")}</p>}
      </>}
      {error && <p role="alert" className="connector-error">{errorT(error)}{mailboxAuth && adding && /^(IMAP|SMTP)\b/.test(error) && <> <a href={authorizationPage} target="_blank" rel="noopener noreferrer">{t("Open mailbox settings")}<ExternalLink size={12}/></a></>}</p>}
      </div>
    </div>
  </Modal>;
}
