import { ChevronRight, MessagesSquare } from "lucide-react";
import type { Bot } from "../../../../../shared/schema";
import { useT } from "../../../i18n";
import { appliesTo, customName, type ChannelEntry } from "./channel-model";
import { useDingTalkChannels } from "./use-dingtalk-channels";

export function DingTalkBotEntry({ bot, visible, onOpen }: { bot: Bot; visible: boolean; onOpen: (entry: ChannelEntry) => void }) {
  const t = useT();
  const { rows } = useDingTalkChannels(visible, false);
  const matches = rows?.filter((r) => appliesTo(r.account, bot.id)) || [];
  return <>
    {matches.map((r) => <button key={r.account.id} className="detail-link" onClick={() => onOpen({ account: r.account.id })}>
      <MessagesSquare size={17} /><span>{customName(r.account) || (r.account.defaultBot === bot.id ? bot.name : t("DingTalk robot"))}</span>
      <small>{t(r.account.defaultBot === bot.id ? "Default Bot" : "Receives by rule")}</small><ChevronRight size={14} />
    </button>)}
    <button className="detail-link" onClick={() => onOpen(matches.length || !rows ? {} : { setup: true })}>
      <MessagesSquare size={17} /><span>{t(matches.length || !rows ? "Chat channels" : "Connect DingTalk")}</span><ChevronRight size={14} />
    </button>
  </>;
}
