import { useState } from "react";
import { api } from "../../../../../shared/api";
import type { DingTalkAccount as Account, DingTalkChannel as Channel, DingTalkGroup as Group } from "../../../../../shared/schema";
import { Select } from "../../../components/select";
import { useT } from "../../../i18n";
import { accessLabel, config, dingTalkPath, type SaveSettings } from "./channel-model";
import { ChannelRow, Field, SaveButton, SettingGroup, SettingRow, SettingSwitch } from "./settings-fields";

type Translate = ReturnType<typeof useT>;
const accessOptions = (t: Translate, hasOrg: boolean) => ["owner", "members", "organization"].map((value) => ({ value, label: t(accessLabel(value)), disabled: value !== "owner" && !hasOrg }));
const memberIDs = (text: string) => [...new Set(text.split(/\s+/).filter(Boolean))];

export function Groups({ account: a, openGroup }: { account: Account; openGroup: (id: string) => void }) {
  const t = useT();
  return <>
    {!!a.groups?.length && <div className="section-card dingtalk-panel">{a.groups.map((g) =>
      <ChannelRow key={g.id} label={g.name || g.id} description={t(g.shared ? "Shared by group" : "Separate per member")}
        value={t(g.enabled ? accessLabel(g.access) : "Disabled")} onClick={() => openGroup(g.id)} />)}</div>}
    <div className="dingtalk-note"><strong>{t("Add a DingTalk group")}</strong>
      <p className="muted">{t("Add the robot to a DingTalk group and mention it yourself. Then open the group here to allow other members.")}</p>
    </div>
  </>;
}

export function GroupSettings({ group, hasOrg, save, busy }: { group: Group; hasOrg: boolean; save: (g: Group) => Promise<boolean>; busy: boolean }) {
  const t = useT();
  const [draft, setDraft] = useState(group);
  const [members, setMembers] = useState((group.members || []).join("\n"));
  const ids = memberIDs(members);
  const invalidSenders = draft.access === "members" && !draft.includeOwner && !ids.length;
  const change = (patch: Partial<Group>) => setDraft((current) => ({ ...current, ...patch }));
  return <div className="dingtalk-form">
    <SettingGroup title={t("Group settings")}>
      <SettingSwitch label={t("Allow this group to use the robot")} checked={draft.enabled} onChange={(enabled) => change({ enabled })} />
      {draft.enabled && <>
        <SettingRow label={t("Who can send instructions in this group")}><Select label={t("Who can send instructions in this group")}
          value={draft.access || "owner"} options={accessOptions(t, hasOrg)} onChange={(access) => change({ access })} /></SettingRow>
        {draft.access === "members" && <>
          <SettingSwitch label={t("Include me")} checked={!!draft.includeOwner} onChange={(includeOwner) => change({ includeOwner })} />
          <div className="dingtalk-field-grid"><Field label={t("Organization member IDs, one per line")}><textarea value={members} onChange={(e) => setMembers(e.target.value)} /></Field></div>
          {invalidSenders && <p className="setting-row muted">{t("Choose at least one group sender.")}</p>}
        </>}
      </>}
      <SettingRow label={t("Group history")} description={t("Group replies are visible to everyone in the group. Changing history mode starts a fresh conversation.")}>
        <Select label={t("Group history")} value={draft.shared ? "shared" : "separate"} options={[{ value: "separate", label: t("Separate per member") }, { value: "shared", label: t("Shared by group") }]}
          onChange={(value) => change({ shared: value === "shared" })} />
      </SettingRow>
    </SettingGroup>
    <SettingGroup title={t("Group triggers")}>
      {group.ordinary ? <>
        <SettingRow label={t("Group triggers")}><Select label={t("Group triggers")} value={draft.wake || "mention"} options={[
          { value: "mention", label: t("Require a mention") }, { value: "any", label: t("No mention required") }, { value: "word", label: t("Mention or wake word") },
        ]} onChange={(wake) => change({ wake })} /></SettingRow>
        {draft.wake === "word" && <>
          <div className="dingtalk-field-grid"><Field label={t("Wake word")}><input value={draft.keyword} onChange={(e) => change({ keyword: e.target.value })} /></Field></div>
          <SettingSwitch label={t("Use regular expression")} checked={draft.regex} onChange={(regex) => change({ regex })} />
        </>}
      </> : <p className="setting-row muted">{t("A real mention is required. Ordinary group messages and wake words are unavailable until DingTalk delivers those events.")}</p>}
    </SettingGroup>
    <SaveButton label={t("Save group settings")} disabled={busy || draft.enabled && invalidSenders || draft.wake === "word" && group.ordinary && !draft.keyword.trim()} onClick={() => {
      if (draft.shared !== group.shared && !window.confirm(t("Start fresh history for this group?"))) return;
      if (draft.enabled && draft.access === "organization" && draft.access !== group.access && !window.confirm(t("Allow any member of your organization in this group to use the Bot’s tools?"))) return;
      const permissions = draft.enabled ? { access: draft.access || "owner", members: ids, includeOwner: draft.includeOwner } : {};
      void save({ ...group, ...permissions, enabled: draft.enabled, shared: draft.shared, ...(group.ordinary ? { wake: draft.wake, keyword: draft.keyword, regex: draft.regex } : {}) });
    }} />
  </div>;
}

export function Access({ row, save, act, busy }: { row: Channel; save: SaveSettings; act: (fn: () => Promise<unknown>) => Promise<boolean>; busy: boolean }) {
  const t = useT();
  const a = row.account;
  const [access, setAccess] = useState(a.access);
  const [members, setMembers] = useState((a.members || []).join("\n"));
  return <div className="dingtalk-form">
    <SettingGroup title={t("Sender permissions")}>
      <SettingRow label={t("Allowed senders")}><Select label={t("Allowed senders")} value={access}
        options={accessOptions(t, !!a.org)} onChange={setAccess} /></SettingRow>
      {access === "members" && <div className="dingtalk-field-grid"><Field label={t("Organization member IDs, one per line")}><textarea value={members} onChange={(e) => setMembers(e.target.value)} /></Field></div>}
    </SettingGroup>
    {access === "owner" && !a.disabled && <SettingGroup title={t("DingTalk identity")}>
      {a.owner ? <p className="setting-row">{t("Identity verified")}</p> : <>
        <p className="setting-row muted">{t("Send a private message to the robot in DingTalk, then confirm your account here.")}</p>
        {(row.bindingCandidates || []).map((candidate) => <SettingRow key={candidate.id} label={candidate.name || candidate.identity} description={candidate.name ? candidate.identity : undefined}>
          <button className="secondary" disabled={busy} onClick={() => void act(() => api(dingTalkPath + "/" + a.id + "/bind-owner", { candidate: candidate.id }))}>{t("This is me")}</button>
        </SettingRow>)}
      </>}
    </SettingGroup>}
    <SaveButton label={t("Save sender permissions")} disabled={busy} onClick={() => {
      if (access === "organization" && a.access !== access && !window.confirm(t("Allow organization members to use the Bot’s tools in private chats?"))) return;
      void save({ ...config(a), access, members: memberIDs(members) });
    }} />
  </div>;
}
