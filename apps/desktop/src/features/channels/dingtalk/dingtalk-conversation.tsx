import { Fragment, useEffect, useLayoutEffect, useRef, useState } from "react";
import { ArrowLeftRight, CircleAlert, Clock, LoaderCircle, PanelLeft, Square, UserRound } from "lucide-react";
import { api } from "../../../../../shared/api";
import type { Bot, Conversation, DingTalkDeliveryStatus, FileRecord, Snapshot } from "../../../../../shared/schema";
import { isActive } from "../../../../../shared/status";
import { Select } from "../../../components/select";
import { useT } from "../../../i18n";
import { useConversationScroll } from "../../chat/transcript/use-conversation-scroll";
import { useLocalVisibleReads } from "../../chat/transcript/use-unread-messages";
import { Avatar, BOT_COLORS } from "../../bots/identity/avatar";
import type { BotReplies } from "../../chat/transcript/reply-state";
import { isImageAttachment } from "../../chat/image-attachment";
import { ChatMessage, Execution, MessageTime, locateChatMessage } from "../../chat/transcript/messages";
import { chatTimeFormat, startsTimeGroup } from "../../chat/transcript/message-time";
import { AppIcon } from "../../connectors/app-icon";
import { ConnectorWorkCards } from "../../connectors/work-cards";
import { statusKey } from "./channel-model";
import { useDingTalkChannels, type UpdateChannels } from "./use-dingtalk-channels";
import "./dingtalk-channels.css";

export function DingTalkConversation({ loadOlder, loadNewer, jumpLatest, conversation, conversations, data, bot, replies, locale, offline, messageTargetId, onMessageLocated,
  onSelect, onClose, onToggleNav, onOpenFile, onConnectors, onError, refresh }: {
  conversation: Conversation;
  conversations: Conversation[];
  loadOlder?: () => void;
  loadNewer?: () => void;
  jumpLatest?: () => void;
  data: Snapshot;
  bot: Bot;
  replies: BotReplies;
  locale: string;
  offline: boolean;
  messageTargetId?: string;
  onMessageLocated?: () => void;
  onSelect: (id: string) => void;
  onClose: () => void;
  onToggleNav: () => void;
  onOpenFile: (file: FileRecord) => void;
  onConnectors: (appId: string) => void;
  onError: (error: string) => void;
  refresh: () => Promise<unknown>;
}) {
  const t = useT();
  const { rows: channels = [], refresh: refreshChannels } = useDingTalkChannels();
  const [busyActions, setBusyActions] = useState<string[]>([]);
  const transcript = useRef<HTMLDivElement>(null);
  const title = useRef<HTMLDivElement>(null);
  const { state } = data;
  const messages = state.messages.filter((m) => m.conversationId === conversation.id);
  const { showLatest, keepPosition } = useConversationScroll(transcript, "channel/" + conversation.id, true, messages[0]?.id);
  useLocalVisibleReads(transcript, offline ? undefined : conversation.id, messages, refresh);
  const imageIds = new Set(state.files.filter(isImageAttachment).map((f) => f.id));
  const runs = state.runs.filter((r) => r.conversationId === conversation.id && isActive(r));
  const resolvedQuestions = new Set(messages.filter((m) => m.question?.resolution).map((m) => m.id));
  const deliveries = channels.flatMap((row) => row.deliveries).filter((d) =>
    d.conversation === conversation.id && d.state !== "sent" && !d.notificationTarget &&
    (!d.messageId || !resolvedQuestions.has(d.messageId)));
  const messageIds = new Set(messages.map((m) => m.id));
  const targetPresent = !!messageTargetId && messageIds.has(messageTargetId);
  const receiptsByMessage = new Map<string, DingTalkDeliveryStatus[]>();
  for (const delivery of deliveries) {
    const key = delivery.messageId && messageIds.has(delivery.messageId) ? delivery.messageId : "";
    const receipts = receiptsByMessage.get(key);
    if (receipts) receipts.push(delivery);
    else receiptsByMessage.set(key, [delivery]);
  }
  const otherReceipts = receiptsByMessage.get("") ?? [];
  const channelIcon = <AppIcon app="dingtalk_bot" size={16} />;
  const chatLabel = (c: Conversation) => {
    for (const row of channels) {
      const target = row.conversations.find((item) => item.id === c.id);
      if (target) {
        const label = target.kind === "group" ? row.account.groups?.find((g) => g.id === target.chat)?.name || t("Group chat") : t("Private chat");
        return { label, description: [row.account.name === row.account.clientId ? "" : row.account.name, target.sender].filter(Boolean).join(" · ") || new Date(c.created).toLocaleString(locale) };
      }
    }
    return { label: new Date(c.created).toLocaleString(locale) };
  };
  const format = chatTimeFormat(locale);
  const act = async (action: () => Promise<unknown>) => {
    try { await action(); await refresh(); }
    catch (error) { onError((error as Error).message); }
  };
  const submit = (path: string, update?: UpdateChannels) => {
    setBusyActions((current) => [...current, path]);
    void act(async () => {
      await api(path, {});
      if (update) await refreshChannels(update);
    })
      .finally(() => setBusyActions((current) => current.filter((item) => item !== path)));
  };
  const renderReceipts = (receipts: DingTalkDeliveryStatus[]) => <div className="channel-delivery-statuses">
    {receipts.map((d) => {
      const path = `/channels/dingtalk/deliveries/${encodeURIComponent(d.id)}/retry`;
      const sending = d.state === "sending" || busyActions.includes(path);
      const file = d.fileId && state.files.find((f) => f.id === d.fileId)?.name;
      const stateKey = sending ? "sending" : d.state;
      const Icon = sending ? LoaderCircle : stateKey === "pending" ? Clock : CircleAlert;
      return <div className="channel-delivery" key={d.id} data-state={stateKey}>
        <span className="channel-delivery-label" role="status" id={"dingtalk-delivery-" + d.id}>
          <Icon size={13} className={sending ? "spin" : undefined} aria-hidden="true" />
          <span>{t(statusKey(stateKey))}{file && ` · ${file}`}</span>
        </span>
        {d.canRetry && d.state === "failed" && <button type="button" className="text-button channel-action"
          disabled={offline || sending} aria-describedby={"dingtalk-delivery-" + d.id}
          onClick={() => submit(path, (current) => current.map((row) => ({
            ...row, deliveries: row.deliveries.map((item) => item.id === d.id && item.state === "failed" ? { ...item, state: "pending" } : item),
          })))}>{t("Resend")}</button>}
      </div>;
    })}
  </div>;
  useLayoutEffect(() => {
    title.current?.focus({ preventScroll: true });
  }, [conversation.id]);
  useEffect(() => {
    if (!messageTargetId || !targetPresent) return;
    const frame = requestAnimationFrame(() => {
      if (locateChatMessage(messageTargetId)) onMessageLocated?.();
    });
    return () => cancelAnimationFrame(frame);
  }, [messageTargetId, targetPresent, onMessageLocated]);
  return <main className="main channel-chat" onKeyDown={(event) => {
    if (event.key === "Escape" && !event.defaultPrevented && !document.querySelector("dialog[open], [popover]:popover-open")) onClose();
  }}>
    <header className="chat-header">
      <button className="mobile-toggle icon-button" aria-label={t("Toggle sidebar")} onClick={onToggleNav}><PanelLeft size={18} /></button>
      <div className="chat-pill exchange-pill channel-chat-pill" ref={title} tabIndex={-1}>
        <button type="button" aria-label={t("Open chat with {name}", { name: bot.name })} onClick={onClose}>
          <Avatar bot={bot} size={24} activity={replies.get(bot.id)?.activity ?? "idle"} /><span>{bot.name}</span>
        </button>
        <ArrowLeftRight size={14} aria-hidden="true" />
        {conversations.length > 1
          ? <Select compact value={conversation.id} label={t("DingTalk conversations")} options={conversations.map((c) => ({ value: c.id, icon: channelIcon, ...chatLabel(c) }))} onChange={onSelect} />
          : <span className="channel-chat-source" role="img" aria-label={t("DingTalk")} title={t("DingTalk")}>{channelIcon}</span>}
      </div>
    </header>
    <div className="transcript channel-transcript" role="region" aria-label={t("DingTalk conversations")} ref={transcript}>
      <div className="chat-column">
          {loadOlder && <button className="secondary" onClick={() => { keepPosition(); loadOlder(); }}>{t("Load older messages")}</button>}
        {messages.map((m, index) => {
          const inbound = m.role === "user";
          const hasImage = inbound && m.files?.some((id) => imageIds.has(id));
          // Older inbound messages stored leading image markers in the caption.
          const text = hasImage && !m.source ? m.text.replace(/^(?:\[Image\]\s*)+/, "") : m.text;
          const sender = inbound ? m.senderName || t("DingTalk user") : bot.name;
          const receipts = receiptsByMessage.get(m.id);
          const resolution = m.question?.resolution;
          const summary = resolution === "expired" ? state.runs.find((r) => r.id === m.runId)?.report?.summary : undefined;
          const status = resolution === "expired" ? t("Question expired") : resolution === "handled" ? t("Already handled") : "";
          const footer = receipts ? renderReceipts(receipts) : summary
            ? <details className="channel-question-status"><summary>{status}</summary><p>{summary}</p></details>
            : status && <span className="channel-question-status">{status}</span>;
          return <Fragment key={m.id}>
            {startsTimeGroup(m.created, messages[index - 1]?.created) && <MessageTime separator created={m.created} format={format} />}
            <section className={"exchange-author-group channel-author-group" + (inbound ? " inbound" : "")}>
              <span className="channel-author-avatar" aria-hidden="true">
                {inbound ? <UserRound size={16} /> : <Avatar bot={bot} size={24} />}
              </span>
              <div className="channel-author-messages">
                <div className="exchange-author-name" style={{ color: inbound ? undefined : BOT_COLORS.find((c) => c.value === bot.color)?.swatch }}>{sender}</div>
                <ChatMessage message={m} displayText={m.question?.text || text} attachmentsFirst={hasImage} timeFormat={format} bots={[]}
                  files={state.files} onBot={() => {}} onFile={onOpenFile} onCopyError={() => onError("Copy failed. Please try again.")}
                  quoteSource={t("DingTalk")} disabled={offline} externalMedia={false} footer={footer} />
              </div>
            </section>
          </Fragment>;
        })}
        {loadNewer && <button className="secondary" onClick={() => { keepPosition(); loadNewer(); }}>{t("Load newer messages")}</button>}
        {jumpLatest && <button className="secondary history-latest" onClick={() => { showLatest(); jumpLatest(); }}>{t("Back to latest messages")}</button>}
        {!messages.length && <p className="muted">{t("No messages yet")}</p>}
        {runs.map((r) => {
          const path = `/runs/${r.id}/cancel`;
          return <div className="channel-task" key={r.id}>
            <Execution run={r} snapshot={data} replies={replies} showWorkerSteps onResolve={(p, decision) => void act(() => api("/approvals/" + p.id + "/resolve", { digest: p.digest, decision }))}
              controls={<button type="button" className="text-button channel-action" aria-label={t("Stop current run")}
                disabled={offline || r.status === "cancelling" || busyActions.includes(path)} onClick={() => submit(path)}>
                <Square size={10} fill="currentColor" aria-hidden="true" />{t("Stop")}
              </button>} />
          </div>;
        })}
        <ConnectorWorkCards state={state} conversationId={conversation.id} refresh={refresh} onConnect={onConnectors} />
        {!!otherReceipts.length && <details className="channel-other-deliveries" key={conversation.id}>
          <summary>{t("Other DingTalk deliveries")} <span>{otherReceipts.length}</span></summary>
          {renderReceipts(otherReceipts)}
        </details>}
      </div>
    </div>
    <div className="exchange-footer"><button onClick={onClose}>{t("Close conversation")}</button></div>
  </main>;
}
