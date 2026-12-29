import { useState } from "react";
import { ArrowDown, ArrowUp, Plus, Trash2 } from "lucide-react";
import { api } from "../../../../../shared/api";
import type { Bot, DingTalkChannel as Channel, DingTalkRule as Rule } from "../../../../../shared/schema";
import { IconButton } from "../../../components/icon-button";
import { Select } from "../../../components/select";
import { useErrorT, useT } from "../../../i18n";
import { config, dingTalkPath, statusKey, type ChannelDetail, type SaveSettings } from "./channel-model";
import { ChannelRow, Field, SaveButton, SettingGroup, SettingRow, SettingSwitch } from "./settings-fields";

type Kind = "" | "direct" | "group";
const newRule = (): Rule => ({ kind: "", conversation: "", sender: "", bot: "", disabled: false });

export function Routing({ channel, bots, detail, openDetail, closeDetail, save, busy }: { channel: Channel; bots: Bot[]; detail?: ChannelDetail; openDetail: (d: ChannelDetail) => void; closeDetail: () => void; save: SaveSettings; busy: boolean }) {
  const t = useT();
  const a = channel.account;
  const rules = a.rules || [];
  const [defaultBot, setDefault] = useState(a.defaultBot);
  const botOptions = bots.map((b) => ({ value: b.id, label: b.name }));
  const kinds = [{ value: "", label: t("Any allowed conversation") }, { value: "direct", label: t("Private chat") }, { value: "group", label: t("Group chat") }];
  const chats = [...new Map([
    ...channel.conversations.map((c) => [c.chat, { value: c.chat, kind: c.kind, label: c.kind === "direct" ? t("Private chat") + " · " + (c.sender || c.chat) : c.chat }] as const),
    ...(a.groups || []).map((g) => [g.id, { value: g.id, kind: "group", label: g.name || g.id }] as const),
  ]).values()].filter((chat) => chat.value);
  const members = [...new Map([
    ...(a.members || []).map((id) => [id, id] as const),
    ...(a.groups || []).flatMap((group) => (group.members || []).map((id) => [id, id] as const)),
    ...channel.conversations.map((c) => [c.sender, c.sender] as const),
    ...(a.owner ? [[a.owner, t("Me")] as const] : []),
  ]).entries()].filter(([id]) => id).map(([value, label]) => ({ value, label }));
  const saveRules = (next: Rule[]) => save({ ...config(a), rules: next });
  if (detail?.kind === "match") return <RoutingMatch channel={channel} bots={bots} kinds={kinds.slice(1)} chats={chats} members={members.filter((member) => member.value !== a.owner)} />;
  if (detail?.kind === "rule" && (detail.index < 0 || rules[detail.index])) {
    const i = detail.index;
    return <RuleEditor key={i} rule={rules[i]} index={i} count={rules.length} bots={botOptions} kinds={kinds} chats={chats} members={members} busy={busy}
      onSave={async (rule, delta = 0) => {
        const next = [...rules];
        if (i < 0) next.push(rule);
        else {
          next.splice(i, 1);
          next.splice(i + delta, 0, rule);
        }
        if (await saveRules(next)) closeDetail();
      }}
      onRemove={async () => {
        if (window.confirm(t("Remove this routing rule?")) && await saveRules(rules.filter((_, j) => j !== i))) closeDetail();
      }} />;
  }
  return <div className="dingtalk-form">
    <div className="dingtalk-section-heading">
      <h4>{t("Routing rules")}</h4>
      <button className="secondary" onClick={() => openDetail({ kind: "match" })}>{t("Test routing")}</button>
    </div>
    <p className="muted">{t("Enabled rules are checked from top to bottom. The first match wins.")}</p>
    <div className="section-card dingtalk-panel">{rules.map((r, i) => {
      const covered = rules.slice(0, i).findIndex((p) => !p.disabled && (!p.kind || p.kind === r.kind) && (!p.conversation || p.conversation === r.conversation) && (!p.sender || p.sender === r.sender));
      const earlier = rules[covered];
      const conflict = earlier && earlier.kind === r.kind && earlier.conversation === r.conversation && earlier.sender === r.sender && earlier.bot !== r.bot;
      return <div className="dingtalk-rule" key={i}>
        <ChannelRow label={`${i + 1}. ${chats.find((c) => c.value === r.conversation)?.label || r.conversation || kinds.find((k) => k.value === r.kind)?.label} → ${bots.find((b) => b.id === r.bot)?.name || t("Choose a Bot")}`}
          description={members.find((m) => m.value === r.sender)?.label || r.sender}
          value={t(r.disabled ? "Disabled" : "Enabled")} onClick={() => openDetail({ kind: "rule", index: i })} />
        {covered >= 0 && !r.disabled && <p className="muted dingtalk-rule-note">{t(conflict ? "Conflicts with earlier rule" : "Covered by earlier rule")} {covered + 1}</p>}
      </div>;
    })}</div>
    {!rules.length && <p className="muted dingtalk-note">{t("No routing rules yet. Allowed messages use the default below.")}</p>}
    <div className="dingtalk-actions"><button className="secondary" disabled={busy} onClick={() => openDetail({ kind: "rule", index: -1 })}><Plus size={15} />{t("Add rule")}</button></div>
    <SettingGroup title={t("When no rule matches")}>
      <SettingRow label={t("Default Bot")}><Select label={t("Default Bot")} value={defaultBot} options={[{ value: "", label: t("Ignore unmatched messages") }, ...botOptions]} onChange={setDefault} /></SettingRow>
    </SettingGroup>
    <SaveButton label={t("Save default settings")} disabled={busy || defaultBot === a.defaultBot} onClick={() => void save({ ...config(a), defaultBot })} />
  </div>;
}

type RoutingOption = { value: string; label: string };
type RoutingOptions = { kinds: RoutingOption[]; chats: (RoutingOption & { kind: string })[]; members: RoutingOption[] };

function RoutingConditions({ kinds, chats, members, kind, conversation, sender, onKind, onChat, onSender, testing = false, disabled = false }: RoutingOptions & {
  kind: string; conversation: string; sender: string; onKind: (kind: Kind) => void; onChat: (id: string) => void; onSender: (id: string) => void; testing?: boolean; disabled?: boolean;
}) {
  const t = useT();
  const knownChats = chats.filter((c) => !kind || c.kind === kind);
  const choices = (options: RoutingOption[], current: string, empty: string) => [
    { value: "", label: empty }, ...options,
    ...(current && !options.some((o) => o.value === current) ? [{ value: current, label: current }] : []),
  ];
  return <>
    <SettingGroup title={t(testing ? "Test message" : "When the message comes from")}>
      <SettingRow label={t("Conversation type")}><Select label={t("Conversation type")} value={kind} options={kinds} disabled={disabled}
        onChange={(next) => onKind(next as Kind)} /></SettingRow>
      <SettingRow label={t("Conversation")}><Select label={t("Conversation")} value={conversation}
        options={choices(knownChats, conversation, t(testing ? "Not set" : "Any allowed conversation"))} onChange={onChat} disabled={disabled} /></SettingRow>
      <SettingRow label={t("Sender")}><Select label={t("Sender")} value={sender}
        options={choices(members, sender, t(testing ? "Me" : "Any allowed sender"))} onChange={onSender} disabled={disabled} /></SettingRow>
    </SettingGroup>
    <SettingGroup title={t("Match by ID")}>
      <div className="dingtalk-field-grid">
        <Field label={t("Conversation ID (optional)")}><input value={conversation} onChange={(e) => onChat(e.target.value)} disabled={disabled} /></Field>
        <Field label={t("Sender ID (optional)")}><input value={sender} onChange={(e) => onSender(e.target.value)} disabled={disabled} /></Field>
      </div>
    </SettingGroup>
  </>;
}

function RuleEditor({ rule, index, count, bots, busy, onSave, onRemove, ...options }: RoutingOptions & {
  rule?: Rule; index: number; count: number; bots: RoutingOption[]; busy: boolean; onSave: (rule: Rule, delta?: number) => Promise<void>; onRemove: () => Promise<void>;
}) {
  const t = useT();
  const [draft, setDraft] = useState(rule || newRule());
  const [delta, setDelta] = useState(0);
  const change = (patch: Partial<Rule>) => setDraft((current) => ({ ...current, ...patch }));
  return <div className="dingtalk-form">
    <RoutingConditions {...options} kind={draft.kind} conversation={draft.conversation} sender={draft.sender}
      onKind={(kind) => change({ kind, conversation: "" })} onChat={(conversation) => change({ conversation })} onSender={(sender) => change({ sender })} />
    <SettingGroup title={t("Routing result")}>
      <SettingRow label={t("Receiving Bot")}><Select label={t("Receiving Bot")} value={draft.bot}
        options={[{ value: "", label: t("Choose a Bot") }, ...bots]} onChange={(bot) => change({ bot })} /></SettingRow>
      <SettingSwitch label={t("Enable this rule")} checked={!draft.disabled} onChange={(on) => change({ disabled: !on })} />
      {index >= 0 && <SettingRow label={t("Rule priority")}>
        <div className="dingtalk-actions">
          <IconButton icon={ArrowUp} label={t("Move up")} disabled={busy || index + delta <= 0} onClick={() => setDelta(delta - 1)} />
          <span>{index + delta + 1} / {count}</span>
          <IconButton icon={ArrowDown} label={t("Move down")} disabled={busy || index + delta >= count - 1} onClick={() => setDelta(delta + 1)} />
        </div>
      </SettingRow>}
    </SettingGroup>
    {index >= 0 && <button className="secondary dingtalk-disconnect" disabled={busy} onClick={() => void onRemove()}><Trash2 size={14} />{t("Remove rule")}</button>}
    <SaveButton label={t("Save rule")} disabled={busy || !draft.disabled && !bots.some((b) => b.value === draft.bot)}
      onClick={() => void onSave({ ...draft, conversation: draft.conversation.trim(), sender: draft.sender.trim() }, delta)} />
  </div>;
}

function RoutingMatch({ channel, bots, ...options }: RoutingOptions & { channel: Channel; bots: Bot[] }) {
  const t = useT();
  const errorText = useErrorT();
  const a = channel.account;
  const [sample, setSample] = useState({ kind: "direct" as Kind, conversation: "", staff: "", mention: true, text: "" });
  const [result, setResult] = useState<{ reason: string; rule: number; bot: string }>();
  const [error, setError] = useState("");
  const [checking, setChecking] = useState(false);
  const change = (patch: Partial<typeof sample>) => { setSample({ ...sample, ...patch }); setResult(undefined); setError(""); };
  const check = async () => {
    setChecking(true);
    setError("");
    setResult(undefined);
    try {
      const staff = sample.staff.trim();
      setResult(await api<NonNullable<typeof result>>(dingTalkPath + "/" + a.id + "/match", {
        ...sample, staff, conversation: sample.conversation.trim(), sender: staff || a.owner || "",
      }));
    } catch (e) { setError((e as Error).message); }
    finally { setChecking(false); }
  };
  const botName = bots.find((b) => b.id === result?.bot)?.name;
  const ordinary = a.groups?.find((g) => g.id === sample.conversation.trim())?.ordinary;
  return <div className="dingtalk-form">
    <p className="muted">{t("Tests saved rules without starting a Bot or sending a message.")}</p>
    <RoutingConditions {...options} testing disabled={checking} kind={sample.kind} conversation={sample.conversation} sender={sample.staff}
      onKind={(kind) => change({ kind, conversation: "" })} onChat={(conversation) => change({ conversation })} onSender={(staff) => change({ staff })} />
    {sample.kind === "group" && <SettingGroup title="">
      <SettingSwitch label={t("Robot was mentioned")} checked={sample.mention} disabled={checking} onChange={(mention) => change({ mention })} />
      {!sample.mention && ordinary && <div className="dingtalk-field-grid"><Field label={t("Sample message")}><input value={sample.text} disabled={checking} onChange={(e) => change({ text: e.target.value })} /></Field></div>}
    </SettingGroup>}
    <SaveButton label={t("Check match")} disabled={checking} onClick={() => void check()} />
    {result && <p role="status" className="dingtalk-note">{result.reason === "rule" ? t("Matched rule {number}", { number: result.rule }) : t(statusKey(result.reason))}{botName && " → " + botName}</p>}
    {error && <p role="alert" className="error-text">{errorText(error)}</p>}
  </div>;
}
