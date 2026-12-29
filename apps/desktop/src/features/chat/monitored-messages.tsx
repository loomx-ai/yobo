import { Fragment, useContext, useEffect, useLayoutEffect, useRef, useState } from "react";
import { ArrowLeftRight, RefreshCw, UserRound } from "lucide-react";
import { api } from "../../../../shared/api";
import { SyncError, type Cursor, type DeviceConnection } from "../../../../shared/device-sync";
import type { MonitoredMessagePage } from "../../../../shared/schema";
import { Select } from "../../components/select";
import { LocaleContext, useT } from "../../i18n";
import { Avatar } from "../bots/identity/avatar";
import { AppIcon } from "../connectors/app-icon";
import { ChatHeader } from "./chat-layout";
import { ChatMessage, MessageTime } from "./transcript/messages";
import { chatTimeFormat, startsTimeGroup } from "./transcript/message-time";
import { useConversationScroll } from "./transcript/use-conversation-scroll";
import "./monitored-messages.css";

type MonitoredTask = { id: string; name: string; stateVersion: number; eventTrigger?: { kind: string } };
type MessageSource = {
  conversation: string;
  tasks: MonitoredTask[];
  offline: boolean;
  latest?: string;
  remote?: { cursor: Cursor; connection: DeviceConnection; signal: AbortSignal };
  onError: (message: string) => void;
};
export type MonitoredMessagesProps = MessageSource & {
  bot: { id: string; name: string; color?: string };
  onToggleNav: () => void;
  onClose: () => void;
};

export default function MonitoredMessages({ bot, onToggleNav, onClose, ...source }: MonitoredMessagesProps) {
  const t = useT();
  const title = useRef<HTMLDivElement>(null);
  const { tasks } = source;
  const [selected, select] = useState("");
  const [refresh, setRefresh] = useState(0);
  const routine = tasks.length > 1 && tasks.some(task => task.id === selected) ? selected : "";
  const listKey = JSON.stringify([routine, refresh, tasks.map(task => [task.id, task.stateVersion])]);
  const icon = <AppIcon app="dingtalk-personal" size={16} />;
  useLayoutEffect(() => { title.current?.focus({ preventScroll: true }); }, []);
  return <div className="channel-chat monitored-messages" onKeyDown={event => {
    if (event.key === "Escape" && !event.defaultPrevented && !document.querySelector("dialog[open], [popover]:popover-open")) onClose();
  }}>
    <ChatHeader onToggleNav={onToggleNav}>
      <div className="chat-pill exchange-pill channel-chat-pill" ref={title} tabIndex={-1}>
        <button type="button" aria-label={t("Open chat with {name}", { name: bot.name })} onClick={onClose}>
          <Avatar bot={bot} size={24} /><span>{bot.name}</span>
        </button>
        <ArrowLeftRight size={14} aria-hidden="true" />
        {tasks.length > 1
          ? <Select compact label={t("Monitored messages")} value={routine} onChange={select}
              options={[{ value: "", label: t("All tasks"), icon }, ...tasks.map(task => ({ value: task.id, label: task.name, icon }))]} />
          : <span className="channel-chat-source" title={t("Monitored messages")}>{icon}{t("Monitored messages")}</span>}
        <button type="button" className="icon-button" title={t("Refresh messages")} aria-label={t("Refresh messages")}
          disabled={source.offline} onClick={() => setRefresh(n => n + 1)}><RefreshCw size={15} /></button>
      </div>
    </ChatHeader>
    {source.offline ? <div className="transcript"><p className="sync-empty" role="status">{t("Connection unavailable")}</p></div>
      : <MessageList key={listKey} {...source} routine={routine} />}
    <div className="exchange-footer"><button onClick={onClose}>{t("Close conversation")}</button></div>
  </div>;
}

function MessageList({ conversation, remote, latest, routine, tasks, onError }: MessageSource & { routine: string }) {
  const t = useT();
  const locale = useContext(LocaleContext);
  const [page, setPage] = useState<MonitoredMessagePage>();
  const [loading, setLoading] = useState(true);
  const [failure, setFailure] = useState<"update" | "failed">();
  const [request, setRequest] = useState<MonitoredMessagePage>({ messages: [] });
  const { connection, signal: access } = remote ?? {};
  const { dataEpoch, authorizationVersion } = remote?.cursor ?? {};
  // Refresh the newest page as work arrives. Leave older pages in place while reading.
  const watch = request.before ? undefined : latest;
  useEffect(() => {
    const controller = new AbortController();
    const signal = access ? AbortSignal.any([access, controller.signal]) : controller.signal;
    const query = new URLSearchParams();
    if (routine) query.set("routine", routine);
    if (request.before) query.set("before", request.before);
    if (dataEpoch) {
      query.set("dataEpoch", dataEpoch);
      query.set("authorizationVersion", String(authorizationVersion));
    }
    const path = `/conversations/${encodeURIComponent(conversation)}/monitored-messages` + (query.size ? "?" + query : "");
    setLoading(true);
    setFailure(undefined);
    const read = connection ? connection.json<MonitoredMessagePage>(path, undefined, signal)
      : api<MonitoredMessagePage>(path, undefined, "GET", signal);
    void read.then(next => {
      if (signal.aborted) return;
      setPage({ ...next, messages: [...request.messages, ...next.messages] });
    }).catch(error => {
      if (signal.aborted) return;
      if (error instanceof SyncError && [401, 403, 409].includes(error.status)) setPage(undefined);
      setFailure(error instanceof SyncError && error.status === 404 ? "update" : "failed");
    }).finally(() => {
      if (!signal.aborted) setLoading(false);
    });
    return () => controller.abort();
  }, [conversation, connection, access, dataEpoch, authorizationVersion, routine, request, watch]);

  const transcript = useRef<HTMLDivElement>(null);
  const { keepPosition } = useConversationScroll(transcript, undefined, true, page?.messages.at(-1)?.id);
  const format = chatTimeFormat(locale);
  const messages = page?.messages.toReversed() ?? [];
  return <div className="transcript channel-transcript monitored-list" role="region" aria-label={t("Monitored messages")}
    ref={transcript} aria-busy={loading}>
    <div className="chat-column">
      {failure ? <div role="alert">{failure === "update" ? t("Update Yobo on the host to view monitored messages.") : t("Could not load monitored messages.")}
        {failure !== "update" && <button className="text-button" onClick={() => setRequest(page ? { ...request } : { messages: [] })}>{t("Retry")}</button>}
      </div> : loading ? <p className="muted" role="status">{t("Loading…")}</p>
        : page?.before ? <button className="secondary" onClick={() => { keepPosition(); setRequest(page); }}>{t("Load older messages")}</button>
        : !messages.length && <p className="muted" role="status">{t("No matching messages yet")}</p>}
      {messages.map(({ id, receivedAt, kind, routineId, message }, index) => {
        const label = kind === "approval" ? t("Approval task") : kind === "mention" ? t("Group mention") : t("Private chat");
        const name = !routine && tasks.find(task => task.id === routineId)?.name;
        const quote = message?.quote ? { text: message.quote, messageId: "" } : undefined;
        const forwarded = message?.forwarded;
        const text = message?.text || (quote || forwarded?.length ? "" : t(message ? "No text in this event" : "Message content was not retained"));
        return <Fragment key={id}>
          {startsTimeGroup(receivedAt, messages[index - 1]?.receivedAt) && <MessageTime separator created={receivedAt} format={format} />}
          <section className="exchange-author-group channel-author-group inbound">
            <span className="channel-author-avatar" aria-hidden="true"><UserRound size={16} /></span>
            <div className="channel-author-messages">
              <div className="exchange-author-name">{[message?.sender, label, name].filter(Boolean).join(" · ")}</div>
              <ChatMessage message={{ id, conversationId: conversation, role: "external", text, created: receivedAt, quote }}
                displayText={text} timeFormat={format} bots={[]} files={[]} onBot={() => {}} onFile={() => {}}
                onCopyError={() => onError("Copy failed. Please try again.")} quoteSource={t("DingTalk")} disabled externalMedia={false}
                attachmentContent={!!forwarded?.length && <details className="monitored-forwarded">
                  <summary>{t("Forwarded messages")} ({forwarded.length})</summary>
                  {forwarded.map((line, i) => <p key={i}>{line}</p>)}
                </details>} />
            </div>
          </section>
        </Fragment>;
      })}
    </div>
  </div>;
}
