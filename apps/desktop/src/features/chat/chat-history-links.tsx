import { lazy, Suspense, useLayoutEffect, useRef, useState } from "react";
import { ChevronRight } from "lucide-react";
import { useT } from "../../i18n";
import { AppIcon } from "../connectors/app-icon";
import { dingTalkEventKind } from "../routines/dingtalk-event-connection";
import type { MonitoredMessagesProps } from "./monitored-messages";

const MonitoredMessages = lazy(() => import("./monitored-messages"));

export function useChatHistory({ tasks, navigationKey, onOpen, onChannelHistory, unread, ...source }: Omit<MonitoredMessagesProps, "onClose"> & {
  navigationKey: string; onOpen: () => void; onChannelHistory?: () => void; unread?: boolean;
}) {
  const t = useT();
  const [opened, setOpened] = useState<string>();
  const trigger = useRef<HTMLButtonElement>(null);
  const restoreFocus = useRef(false);
  const monitors = tasks.filter(task => task.eventTrigger?.kind === dingTalkEventKind);
  const showing = opened === navigationKey && monitors.length > 0;
  useLayoutEffect(() => {
    if (showing) return;
    setOpened(undefined);
    if (restoreFocus.current) trigger.current?.focus({ preventScroll: true });
    restoreFocus.current = false;
  }, [showing]);
  const links = (onChannelHistory || monitors.length > 0) && <div className="chat-history-links">
    {onChannelHistory && <button type="button" className="channel-history-link" onClick={onChannelHistory}
      aria-description={unread ? t("Unread messages") : undefined}>
      <AppIcon app="dingtalk_bot" size={16} />{t("DingTalk conversations")}
      {unread && <span className="unread-dot" aria-hidden="true" />}
      <ChevronRight size={14} />
    </button>}
    {monitors.length > 0 && <button type="button" className="channel-history-link" ref={trigger}
      onClick={() => { onOpen(); setOpened(navigationKey); }}>
      <AppIcon app="dingtalk-personal" size={16} />{t("Monitored messages")}<ChevronRight size={14} />
    </button>}
  </div>;
  const view = showing && <Suspense fallback={<p className="sync-empty" role="status">{t("Loading…")}</p>}>
    <MonitoredMessages {...source} tasks={monitors} onClose={() => { restoreFocus.current = true; setOpened(undefined); }} />
  </Suspense>;
  return { links, view };
}
