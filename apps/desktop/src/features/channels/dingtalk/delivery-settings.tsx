import { useId, useState } from "react";
import { api } from "../../../../../shared/api";
import type { DingTalkAccount as Account, DingTalkChannel as Channel, DingTalkReplySettings as Reply, Snapshot } from "../../../../../shared/schema";
import { Select } from "../../../components/select";
import { useT } from "../../../i18n";
import { getDesktop } from "../../../platform/desktop";
import { config, customName, dingTalkPath, notificationLabel, statusKey, type SaveSettings } from "./channel-model";
import { SaveButton, SettingGroup, SettingRow, SettingSwitch } from "./settings-fields";

type Translate = ReturnType<typeof useT>;
const replyLabel = (mode: string, t: Translate) => mode === "markdown" ? "Markdown" : t(mode === "card" ? "AI card" : "Automatic");

export function RobotSettings({ account: a, displayName, save, act, busy }: { account: Account; displayName: string; save: SaveSettings; act: (fn: () => Promise<unknown>) => Promise<boolean>; busy: boolean }) {
  const t = useT();
  const [reply, setReply] = useState(a.reply);
  const [verifiedTemplate, setVerifiedTemplate] = useState("");
  const [workspace, setWorkspace] = useState(a.workspace);
  const [name, setName] = useState(customName(a));
  const templateId = useId();
  const nameId = useId();
  const directoryId = useId();
  const change = (patch: Partial<Reply>) => setReply((current) => ({ ...current, ...patch }));
  const template = reply.template.trim();
  return <div className="dingtalk-form">
    <SettingGroup title={t("Message replies")}>
      <SettingRow label={t("Reply style")} description={t(reply.mode === "markdown" ? "Reply with Markdown text."
        : reply.mode === "card" ? "If a card cannot be delivered, reply with Markdown." : "Use a card when available, otherwise use Markdown.")}>
        <Select label={t("Reply style")} value={reply.mode || "auto"} options={["auto", "markdown", "card"].map((value) => ({ value, label: replyLabel(value, t) }))}
          onChange={(mode) => change({ mode })} />
      </SettingRow>
      <SettingSwitch label={t("React to the original message")} checked={!reply.noReaction} onChange={(on) => change({ noReaction: !on })} />
    </SettingGroup>
    {reply.mode !== "markdown" && <SettingGroup title={t("AI card settings")}>
      <SettingRow label={<label htmlFor={templateId}>{t("Template ID")}</label>} description={t("Without a template, replies use Markdown.")} className="dingtalk-input-row">
        <div className="dingtalk-row-control">
          <input id={templateId} value={reply.template} maxLength={160} onChange={(e) => change({ template: e.target.value })} />
          <button className="secondary" disabled={busy || !template || a.disabled} onClick={() => void act(async () => {
            setVerifiedTemplate("");
            await api(dingTalkPath + "/" + a.id + "/template", { template });
            setVerifiedTemplate(template);
          })}>{t("Verify template")}</button>
        </div>
      </SettingRow>
      {verifiedTemplate && template === verifiedTemplate && <p className="setting-row muted" role="status">{t("Template accepted by DingTalk. Delivery has not been tested.")}</p>}
      <SettingSwitch label={t("Stream the reply")} description={t("Use a template with a streaming content field.")}
        checked={!reply.noStream} onChange={(on) => change({ noStream: !on })} />
    </SettingGroup>}
    <SettingGroup title={t("Task progress display")}>
      <SettingRow label={t("Tool progress")}><Select label={t("Tool progress")} value={reply.progress || "off"} options={[
          { value: "off", label: t("Off") }, { value: "switch", label: t("When the tool changes") }, { value: "all", label: t("Every tool call") },
      ]} onChange={(progress) => change({ progress })} /></SettingRow>
      <SettingSwitch label={t("Show interim messages")} checked={reply.interim} onChange={(interim) => change({ interim })} />
      <SettingSwitch label={t("Show public reasoning summaries")} description={t("Only summaries supplied by the executor are shown. Some models do not provide them.")}
        checked={reply.reasoning} onChange={(reasoning) => change({ reasoning })} />
    </SettingGroup>
    <SettingGroup title={t("Robot details")}>
      <SettingRow label={<label htmlFor={nameId}>{t("Robot name")}</label>} className="dingtalk-input-row">
        <div className="dingtalk-row-control"><input id={nameId} value={name} placeholder={displayName} onChange={(e) => setName(e.target.value)} /></div>
      </SettingRow>
      <SettingRow label={<label htmlFor={directoryId}>{t("Authorized directory (optional)")}</label>}
        description={t("DingTalk tasks use the Bot’s tools and approval settings. This directory is where tasks start.")} className="dingtalk-input-row">
        <div className="dingtalk-row-control">
          <input id={directoryId} value={workspace} onChange={(e) => setWorkspace(e.target.value)} />
          {getDesktop() && <button className="secondary" onClick={() => void getDesktop()?.chooseDirectory().then((p) => { if (p) setWorkspace(p); })}>{t("Choose")}</button>}
        </div>
      </SettingRow>
    </SettingGroup>
    <SaveButton label={t("Save robot settings")} disabled={busy || reply.mode !== "markdown" && !!template && template !== a.reply.template && template !== verifiedTemplate}
      onClick={() => {
        if (workspace && workspace !== a.workspace && !window.confirm(t("Use this directory for DingTalk tasks?"))) return;
        const next = { ...reply, template: reply.mode === "markdown" ? a.reply.template : template, noStream: reply.mode === "markdown" ? a.reply.noStream : reply.noStream };
        void save({ ...config(a), name, workspace, reply: next }).then((saved) => { if (saved) setReply((current) => current === reply ? next : current); });
      }} />
  </div>;
}

export function NotificationSettings({ row, snapshot, act, busy, onSaved }: { row: Channel; snapshot: Snapshot; act: (fn: () => Promise<unknown>) => Promise<boolean>; busy: boolean; onSaved: () => void }) {
  const t = useT();
  const a = row.account;
  const [target, setTarget] = useState(row.targets.some((x) => x.id === a.notifyReceipt) ? a.notifyReceipt || "" : "");
  const [routines, setRoutines] = useState(a.notifyRoutines || []);
  const selected = row.targets.find((x) => x.id === target);
  const notifyTest = row.deliveries.find((d) => d.notificationTarget === target);
  const availableRoutines = snapshot.state.routines.filter((r) => !r.deleted && !r.eventTrigger);
  const save = async () => {
    const chosen = target ? availableRoutines.filter((r) => routines.includes(r.id)).map((r) => r.id) : [];
    if (target && chosen.length && !window.confirm(t("Send results from these routines to the selected DingTalk chat?"))) return;
    if (await act(() => api(dingTalkPath + "/" + a.id + "/notifications", { target, routines: chosen }))) onSaved();
  };
  return <div className="dingtalk-form">
    <p className="muted">{t("Only selected routines send results here. Replies still go to the original chat.")}</p>
    <SettingGroup title={t("Default notification chat")}>
      <SettingRow label={t("Notification destination")}><Select label={t("Notification destination")} value={target} disabled={busy || a.disabled} options={[
        { value: "", label: t("Not set") }, ...row.targets.map((x) => ({ value: x.id, label: notificationLabel(a, x, t) })),
      ]} onChange={setTarget} /></SettingRow>
      {!a.disabled && !row.targets.length && <p className="setting-row muted">{t("Chat with the robot in DingTalk to make a destination available here.")}</p>}
      {selected?.kind === "group" && <p className="setting-row muted">{t("Notification results are visible to everyone in this group.")}</p>}
      {selected && !selected.verified && <SettingRow label={t("Verify destination")} description={t("Send a test notification before choosing routines.")}>
        <button className="secondary" disabled={busy || a.disabled || ["unknown", "pending", "sending"].includes(notifyTest?.state || "")} onClick={() => {
          if (window.confirm(t("Send a test notification to the selected DingTalk chat?"))) void act(() => api(dingTalkPath + "/" + a.id + "/notifications", { target, test: true }));
        }}>{t("Send test notification")}</button>
      </SettingRow>}
      {notifyTest && <p className="setting-row muted" role="status">{t(notifyTest.failureReason === "direct_send_blocked"
        ? "DingTalk blocked proactive private messages for this robot. Check its settings in DingTalk Open Platform or choose an enabled group."
        : statusKey(notifyTest.state))}</p>}
    </SettingGroup>
    {selected?.verified && <SettingGroup title={t("Routines")}>
      {availableRoutines.length ? availableRoutines.map((r) => <SettingSwitch key={r.id} label={r.name} disabled={busy || a.disabled}
        checked={routines.includes(r.id)} onChange={(on) => setRoutines((current) => on ? [...current, r.id] : current.filter((id) => id !== r.id))} />)
        : <p className="setting-row muted">{t("No routines to send yet.")}</p>}
    </SettingGroup>}
    <SaveButton label={t("Save notification settings")} disabled={busy || a.disabled || !!target && !selected?.verified} onClick={() => void save()} />
  </div>;
}
