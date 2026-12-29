import { ArrowUp, ChevronRight, LoaderCircle, PanelLeft, Pause } from "lucide-react";
import type { ReactNode, Ref } from "react";
import { useT } from "../../i18n";
import { Avatar } from "../bots/identity/avatar";
import type { AvatarActivity } from "../bots/identity/avatar-motion";

export function ChatHeader({ onToggleNav, children }: { onToggleNav: () => void; children?: ReactNode }) {
  const t = useT();
  return <header className="chat-header">
    <button className="mobile-toggle icon-button" aria-label={t("Toggle sidebar")} onClick={onToggleNav}>
      <PanelLeft size={18} />
    </button>
    {children}
  </header>;
}

export function ChatBotPill({ bot, activity, trigger, expanded, controls, onClick }: {
  bot: { id: string; name: string; color?: string };
  activity?: AvatarActivity;
  trigger?: Ref<HTMLButtonElement>;
  expanded?: boolean;
  controls?: string;
  onClick: () => void;
}) {
  const t = useT();
  return <button ref={trigger} className="chat-pill" aria-label={t("Details for {name}", { name: bot.name })}
    aria-expanded={expanded} aria-controls={controls} onClick={onClick}>
    <Avatar bot={bot} size={28} activity={activity ?? "idle"} />
    <span className="chat-pill-name">{bot.name}</span>
    <span className="chat-pill-chevron" aria-hidden="true"><ChevronRight size={16} /></span>
  </button>;
}

export function ChatSendButton({ disabled, busy, stop, submit, offline, onClick }: {
  disabled: boolean; busy?: boolean; stop?: boolean; submit?: boolean; offline?: boolean; onClick?: () => void;
}) {
  const t = useT();
  const label = t(stop ? "Stop current run" : "Send message");
  const offlineHint = offline ? t("Reconnect to the host to send messages.") : undefined;
  return <div className="composer-toolbar"><div className="row" title={offlineHint ?? label}>
    <button type={submit ? "submit" : "button"} className="send-button"
      aria-label={label} aria-description={offlineHint} disabled={disabled} onClick={onClick}>
      {stop ? <Pause size={16} fill="currentColor" /> : busy ? <LoaderCircle className="spin" size={18} /> : <ArrowUp size={19} />}
    </button>
  </div></div>;
}
