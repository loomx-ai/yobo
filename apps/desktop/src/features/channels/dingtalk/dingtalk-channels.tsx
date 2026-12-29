import { useEffect, useRef, useState } from "react";
import { ChevronRight, Plus } from "lucide-react";
import { api } from "../../../../../shared/api";
import type { DingTalkAccount as Account, DingTalkChannel as Channel, Snapshot } from "../../../../../shared/schema";
import type { TranslationKey } from "../../../../../shared/locales/translation-key";
import { useErrorT, useT } from "../../../i18n";
import { accessLabel, appliesTo, config, customName, dingTalkPath, notificationLabel, statusKey, type ChannelDetail, type ChannelEntry, type SaveSettings } from "./channel-model";
import { ConnectRobot } from "./connect-robot";
import { NotificationSettings, RobotSettings } from "./delivery-settings";
import { Routing } from "./routing-settings";
import { Access, Groups, GroupSettings } from "./sender-settings";
import { ChannelHeading, ChannelRow } from "./settings-fields";
import { useDingTalkChannels, type UpdateChannels } from "./use-dingtalk-channels";
import "./dingtalk-channels.css";

type Section = "groups" | "access" | "routing" | "health" | "history" | "reply" | "notifications";
const historyOnly = (row?: Channel) => row?.status === "migrated" || row?.status === "migration_recovery";

export function DingTalkChannels({ snapshot, initialBot, entry, onOpenConversation }: { snapshot: Snapshot; initialBot?: string; entry?: ChannelEntry; onOpenConversation?: (bot: string, conversation: string, archived: boolean) => void }) {
  const t = useT();
  const translateError = useErrorT();
  const { rows, error: readError, refresh } = useDingTalkChannels();
  const [id, setId] = useState(entry?.account || "");
  const [setup, setSetup] = useState<{ replace?: Account } | undefined>(entry?.setup ? {} : undefined);
  const [selectedSection, setSection] = useState<Section>();
  const [selectedDetail, setDetail] = useState<ChannelDetail>();
  const [filter, setFilter] = useState(initialBot);
  const [actionError, setError] = useState("");
  const error = actionError || readError;
  const [saved, setSaved] = useState(false);
  const [busy, setBusy] = useState(false);
  const act = async (fn: () => Promise<unknown>, update?: UpdateChannels) => {
    setBusy(true);
    setError("");
    setSaved(false);
    try { await fn(); await refresh(update); return true; }
    catch (e) { setError((e as Error).message); return false; }
    finally { setBusy(false); }
  };
  const row = rows?.find((x) => x.account.id === id);
  const a = row?.account;
  const readOnly = historyOnly(row);
  const section = readOnly && selectedSection !== "history" ? undefined : selectedSection;
  const detail = readOnly ? undefined : selectedDetail;
  const notificationTarget = row?.targets.find((target) => target.id === a?.notifyReceipt);
  const enabledCount = (count: number) => count > 0 ? t("{count} enabled", { count }) : undefined;
  const bot = snapshot.state.bots.find((b) => b.id === filter);
  const status = (row: Channel) => t(row.account.disabled && !historyOnly(row) ? "Disconnected" : statusKey(row.status));
  const connectionStatus = (row: Channel) => <span className="dingtalk-status" data-online={!row.account.disabled && row.status === "online"}>{status(row)}</span>;
  const displayName = (a: Account) => customName(a) || snapshot.state.bots.find((b) => b.id === a.defaultBot)?.name || t("DingTalk robot");
  const clearFeedback = () => { setError(""); setSaved(false); };
  const openSection = (next?: Section) => { clearFeedback(); setDetail(undefined); setSection(next); };
  const openDetail = (next?: ChannelDetail) => { clearFeedback(); setDetail(next); };
  const connected = (a: Account) => { setId(a.id); setSetup(undefined); openSection(); };
  const back = () => {
    clearFeedback();
    if (detail) setDetail(undefined);
    else if (section) setSection(undefined);
    else setId("");
  };
  const save: SaveSettings = async (p) => {
    if (!a || !await act(() => api(dingTalkPath + "/" + a.id, p, "PUT"))) return false;
    setSaved(true);
    return true;
  };
  const disconnect = () => {
    if (!a || a.disabled || busy || !window.confirm(t("Disconnect this DingTalk robot? All routes stop receiving and sending. Local history stays in Yobo."))) return;
    void act(() => api(dingTalkPath + "/" + a.id + "/disconnect", {}));
  };
  const remove = async () => {
    if (!a?.disabled || busy || !window.confirm(t("Delete this DingTalk channel? Its settings will be removed. Local conversations will stay in Yobo."))) return;
    await act(async () => {
      await api(dingTalkPath + "/" + a.id, undefined, "DELETE");
      setId("");
      openSection();
    }, (current) => current.filter((channel) => channel.account.id !== a.id));
  };
  const sectionLabels = { access: "Private chat", groups: "Group chats", routing: "Message routing", reply: "Robot settings", notifications: "Routine notifications", history: "DingTalk conversations", health: "Check connection" } satisfies Record<Section, TranslationKey>;
  const group = detail?.kind === "group" ? a?.groups?.find((g) => g.id === detail.id) : undefined;
  const detailTitle = detail?.kind === "rule" ? t(detail.index < 0 ? "Add rule" : "Edit rule")
    : detail?.kind === "match" ? t("Test routing") : group ? group.name || group.id : undefined;
  const channelRef = useRef<HTMLDivElement>(null);
  useEffect(() => {
    const scrollArea = channelRef.current?.closest(".settings-content");
    if (scrollArea) scrollArea.scrollTop = 0;
  }, [id, section, detail, setup]);

  return <div className="dingtalk-settings" ref={channelRef}>
    {error && !section && <p className="error-text" role="alert">{translateError(error)}</p>}
    {setup && !(readOnly && setup.replace?.id === id) ? (
      <ConnectRobot key={setup.replace?.id ?? filter ?? "new"} replace={setup.replace} bot={bot} onBack={() => setSetup(undefined)} onConnected={(account) => void act(async () => connected(account))} />
    ) : a && row ? <>
      <nav className="dingtalk-breadcrumbs" aria-label={t("Chat channels")}>
        <button type="button" onClick={() => { setId(""); openSection(); }}>{t("Chat channels")}</button>
        {section && <><ChevronRight size={13} aria-hidden="true" /><button type="button" onClick={() => openSection()}>{displayName(a)}</button></>}
        {detail && section && <><ChevronRight size={13} aria-hidden="true" /><button type="button" onClick={() => openDetail()}>{t(sectionLabels[section])}</button></>}
      </nav>
      <ChannelHeading title={detailTitle || (section ? t(sectionLabels[section]) : displayName(a))} onBack={back} action={!section && connectionStatus(row)} />
      {!section && <>
        <p className="muted">{[t("DingTalk"), a.org].filter(Boolean).join(" · ")}</p>
        {!readOnly && !a.disabled && !a.owner && <div className="dingtalk-note">
          <strong>{t("Confirm your DingTalk identity")}</strong>
          <p className="muted">{t("Send a private message to the robot in DingTalk, then confirm your account here.")}</p>
          <button className="primary" onClick={() => openSection("access")}>{t("Confirm identity")}</button>
        </div>}
        <div className="section-card dingtalk-panel">{(Object.keys(sectionLabels) as Section[]).filter((s) => !readOnly || s === "history").map((s) =>
          <ChannelRow key={s} label={t(sectionLabels[s])} onClick={() => openSection(s)} value={
            s === "groups" ? enabledCount((a.groups || []).filter((g) => g.enabled).length)
              : s === "routing" ? enabledCount((a.rules || []).filter((r) => !r.disabled).length)
              : s === "access" && !a.disabled && a.owner ? t(accessLabel(a.access))
              : s === "notifications" && notificationTarget ? notificationLabel(a, notificationTarget, t)
              : undefined
          } />)}</div>
        {!readOnly && (a.disabled ? <div className="dingtalk-actions">
          <button className="primary" disabled={busy} onClick={() => { clearFeedback(); setSetup({ replace: a }); }}>{t("Reconnect DingTalk")}</button>
          <button className="secondary dingtalk-disconnect" disabled={busy} onClick={() => void remove()}>{t("Delete DingTalk channel")}</button>
        </div>
          : <button className="secondary dingtalk-disconnect" disabled={busy} onClick={disconnect}>{t("Disconnect DingTalk")}</button>)}
      </>}
      {section === "routing" && <Routing key={a.id} channel={row} bots={snapshot.state.bots} detail={detail} openDetail={openDetail} closeDetail={() => setDetail(undefined)} save={save} busy={busy} />}
      {section === "groups" && (group
        ? <GroupSettings key={group.id} group={group} hasOrg={!!a.org} save={(change) => save({ ...config(a), groups: [change] })} busy={busy} />
        : <Groups account={a} openGroup={(id) => openDetail({ kind: "group", id })} />)}
      {section === "access" && <Access key={a.id} row={row} save={save} act={act} busy={busy} />}
      {section === "history" && (row.conversations.length ? <div className="section-card dingtalk-panel">
        {row.conversations.map((c) => <ChannelRow key={c.id}
          label={c.kind === "group" ? a.groups?.find((g) => g.id === c.chat)?.name || t("Group chat") : t("Private chat")}
          description={snapshot.state.bots.find((b) => b.id === c.bot)?.name}
          onClick={() => onOpenConversation?.(c.bot, c.id, readOnly)} />)}
      </div> : <p className="muted dingtalk-note">{t("No messages yet")}</p>)}
      {section === "reply" && <RobotSettings key={a.id} account={a} displayName={displayName(a)} save={save} act={act} busy={busy} />}
      {section === "notifications" && <NotificationSettings key={a.id} row={row} snapshot={snapshot} act={act} busy={busy} onSaved={() => setSaved(true)} />}
      {section === "health" && <>
        <dl className="section-card dingtalk-panel dingtalk-health">
          <div className="setting-row"><dt>{t("Connection")}</dt><dd>{connectionStatus(row)}</dd></div>
          <div className="setting-row"><dt>{t("Last incoming message")}</dt><dd>{a.lastInbound ? new Date(a.lastInbound).toLocaleString() : t("No messages yet")}</dd></div>
          <div className="setting-row"><dt>{t("Last routing decision")}</dt><dd>{a.lastDecision ? t(statusKey(a.lastDecision)) : "—"}</dd></div>
        </dl>
        {!a.disabled && <div className="dingtalk-note">
          <strong>{t("If the robot does not reply")}</strong>
          <p className="muted">{t("Send a private message to the robot in DingTalk to test the connection.")} {t("Mention the robot in DingTalk groups.")}</p>
          {(a.lastDecision === "sender_not_allowed" || a.lastDecision === "binding_pending") && <button className="secondary" onClick={() => openSection("access")}>{t(sectionLabels.access)}</button>}
          {(a.lastDecision === "group_not_enabled" || a.lastDecision === "group_sender_not_allowed") && <button className="secondary" onClick={() => openSection("groups")}>{t("Group chats")}</button>}
        </div>}
        {!a.disabled && <p className="muted">{t("Closing the window keeps DingTalk online. Quitting Yobo stops the connection until you reopen it.")}</p>}
        <div className="dingtalk-actions">
          {!a.disabled && <button className="secondary" disabled={busy} onClick={() => void act(() => api(dingTalkPath + "/" + a.id + "/reconnect", {}))}>{t("Reconnect")}</button>}
          <button className={a.disabled ? "primary" : "secondary"} disabled={busy} onClick={() => { clearFeedback(); setSetup({ replace: a }); }}>{t(a.disabled ? "Reconnect DingTalk" : "Update credentials or switch robot")}</button>
        </div>
      </>}
    </> : <>
      <div className="settings-heading"><h3>{t("Chat channels")}</h3>
        <button className="primary" onClick={() => { clearFeedback(); setSetup({}); }}><Plus size={16} />{t("Connect DingTalk")}</button>
      </div>
      {bot && <p className="muted">{bot.name} · <button className="text-button" onClick={() => setFilter(undefined)}>{t("Show all accounts")}</button></p>}
      <div className="section-card dingtalk-panel">
        {rows?.filter((r) => appliesTo(r.account, filter)).map((r) =>
          <ChannelRow key={r.account.id} label={displayName(r.account)}
            description={[t("DingTalk"), r.account.org, filter ? t(r.account.defaultBot === filter ? "Default Bot" : "Receives by rule") : ""].filter(Boolean).join(" · ")}
            value={connectionStatus(r)} onClick={() => { setId(r.account.id); openSection(); }} />)}
      </div>
      {rows && !rows.some((r) => appliesTo(r.account, filter)) && <p className="muted">{t("No DingTalk robots connected.")}</p>}
      {!rows && !error && <p role="status" className="muted">{t("Loading…")}</p>}
    </>}
    {error && section && <p className="error-text" role="alert">{translateError(error)}</p>}
    {saved && <p className="muted dingtalk-saved" role="status">{t("Channel settings saved")}</p>}
  </div>;
}
