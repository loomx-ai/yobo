import React, { useRef, useState } from "react";
import {
  CheckCircle2,
  LoaderCircle,
  ShieldCheck,
  AlertCircle,
  Reply,
  Check,
  RefreshCw,
  Pencil,
} from "lucide-react";
import type { Bot, Message, Run, Approval, FileRecord, Snapshot, Connection } from "../../../../../shared/schema";
import { labels, isActive } from "../../../../../shared/status";
import { useT, useErrorT } from "../../../i18n";
import { Avatar, BOT_COLORS } from "../../bots/identity/avatar";
import { WebMarkdown, WebLink } from "../markup/web-links-view";
import { findWebLinks, hasMessageTable } from "../markup/web-links";
import { CopyButton } from "../../../components/copy-button";
import { replyState, type BotReplies, type replyProgress } from "./reply-state";
import { exchangeAuthors, messageMentions, type ConversationRow } from "./bot-exchanges";
import { engineLabel, mentionLabel, type MentionDraft } from "../composer/bot-mentions";
import { MentionInput, type MentionInputHandle } from "../composer/mention-input";
import { AppIcon } from "../../connectors/app-icon";
import { connectorName } from "../../connectors/connector-copy";
import { Modal } from "../../../components/modal";
import type { chatTimeFormat } from "./message-time";
import { LocalMessageAttachments } from "./message-attachments";
import { MessageQuote } from "../message-quote";
import { ApprovalActions, ApprovalPanel } from "./approval-panel";

type TimeFormat = ReturnType<typeof chatTimeFormat>;
type ReplyBot = { id: string; color?: string };

export function locateChatMessage(messageId: string) {
  const message = document.getElementById("chat-message-" + messageId);
  if (!message) return false;
  message.scrollIntoView({ block: "center", behavior: "instant" });
  message.focus({ preventScroll: true });
  return true;
}

export function MessageTime({ created, format, separator = false }: {
  created: string;
  format: TimeFormat;
  separator?: boolean;
}) {
  const t = useT();
  const date = new Date(created);
  if (!Number.isFinite(date.getTime())) return null;
  return (
    <time dateTime={created} className={separator ? "conversation-date" : "message-time"}>
      {separator ? `${format.day(date, t)} ${format.groupClock(date)}` : format.clock(date, t)}
    </time>
  );
}

export function StreamingReply({
  bot,
  text,
  displayText = text,
  onCopyError,
  externalMedia = true,
}: {
  bot: ReplyBot & Pick<Bot, "name">;
  text: string;
  displayText?: string;
  onCopyError?: () => void;
  externalMedia?: boolean;
}) {
  const t = useT();
  return (
    <article
      className="message assistant message-with-reply-avatar"
      aria-label={t("{name} is replying", { name: bot.name })}
      aria-busy="true"
    >
      <Avatar bot={bot} size={26} activity="replying" />
      <div className="message-row streaming-reply">
        <div className="message-stack">
          <ChatMarkdownBody text={displayText} typing onCopyError={onCopyError}
            preview={externalMedia ? undefined : false} showImages={externalMedia ? undefined : false} />
        </div>
      </div>
    </article>
  );
}

function ChatMarkdownBody({ text, typing, preview, showImages, before, after, contentRef, onCopyError, bubbleClass = "message-body" }: {
  text: string;
  typing?: boolean;
  preview?: boolean;
  showImages?: boolean;
  before?: React.ReactNode;
  after?: React.ReactNode;
  contentRef?: React.Ref<HTMLDivElement>;
  onCopyError?: () => void;
  bubbleClass?: string;
}) {
  const standalone = !!onCopyError && hasMessageTable(text);
  const content = <div ref={contentRef} className={"message-content" + (typing ? " typing" : "") + (standalone ? " chat-markdown" : "")}>
    <WebMarkdown preview={preview} showImages={showImages} onTableCopyError={standalone ? onCopyError : undefined}>{text}</WebMarkdown>
  </div>;
  if (!standalone) return <div className={bubbleClass}>{before}{(text || typing) && content}{after}</div>;
  return <div className="chat-blocks">
    {before && <div className={bubbleClass}>{before}</div>}
    {content}
    {after && <div className={bubbleClass}>{after}</div>}
  </div>;
}
function StatusIcon({ status }: { status: string }) {
  return status === "completed" ? (
    <CheckCircle2 size={15} className="success-text" />
  ) : ["running", "waiting_dependency", "cancelling"].includes(status) ? (
    <LoaderCircle size={15} className="spin" />
  ) : status === "waiting_approval" ? (
    <ShieldCheck size={15} className="warning-text" />
  ) : ["failed", "interrupted"].includes(status) ? (
    <AlertCircle size={15} className="error-text" />
  ) : (
    <span className="status-dot" />
  );
}

export function ExecutionStatus({ status }: { status: string }) {
  const t = useT();
  if (isActive({ status }) || status === "completed") return null;
  return <div className={"execution-status " + (status === "failed" ? "failed" : "")}>
    <StatusIcon status={status} /><span>{t(labels[status])}</span>
  </div>;
}
export function ExchangeSummary({
  row,
  self,
  bots,
  runs,
  onOpen,
}: {
  row: Exclude<ConversationRow, { kind: "message" }>;
  self: string;
  bots: Bot[];
  runs: Run[];
  onOpen: (id: string) => void;
}) {
  const t = useT();
  const peers = [
    ...new Set(row.messages.map((m) => (m.fromBotId === self ? m.toBotId! : m.fromBotId!))),
  ];
  return (
    <div className="exchange-summary">
      <span>
        {t(row.kind === "sent" ? "Messaged" : "{count} messages with:", {
          count: row.messages.length,
        })}
      </span>
      {peers.map((id) => {
        const peer = bots.find((b) => b.id === id);
        const work = runs.filter((r) =>
          row.messages.some((m) => m.runId === r.id && (m.fromBotId === id || m.toBotId === id)),
        );
        const status =
          work.find((r) => isActive(r))?.status ||
          work.find((r) => ["failed", "cancelled", "interrupted"].includes(r.status))?.status;
        return (
          <span className="exchange-summary-peer" key={id}>
            <button
              className="exchange-peer"
              onClick={() => onOpen(id)}
              aria-label={t("View messages with {name}", { name: peer?.name || t("Removed Bot") })}
            >
              {peer && <Avatar bot={peer} size={16} />}
              <span>{peer ? mentionLabel(peer, bots) : t("Removed Bot")}</span>
            </button>
            {status && (
              <span className="exchange-status" title={t(labels[status])}>
                <StatusIcon status={status} />
                <span>{t(labels[status])}</span>
              </span>
            )}
          </span>
        );
      })}
    </div>
  );
}

export function ExchangeMessages({
  messages,
  bots,
  files,
  runs,
  timeFormat,
  showDates = true,
  onBot,
  onFile,
  onCopyError,
}: {
  messages: Message[];
  bots: Bot[];
  files: FileRecord[];
  runs: Run[];
  timeFormat: TimeFormat;
  showDates?: boolean;
  onBot: (id: string) => void;
  onFile: (file: FileRecord) => void;
  onCopyError: () => void;
}) {
  const t = useT();
  return (
    <>
      {exchangeAuthors(messages).map((group) => {
        const author = bots.find((b) => b.id === group.botId);
        return (
          <React.Fragment key={group.id}>
            {showDates && group.showTime && <MessageTime separator created={group.messages[0].created} format={timeFormat} />}
            <section className="exchange-author-group">
              <button
                className="exchange-avatar"
                disabled={!author}
                onClick={() => author && onBot(author.id)}
                aria-label={t("Open chat with {name}", { name: author?.name || t("Removed Bot") })}
              >
                {author ? <Avatar bot={author} size={24} /> : <span>?</span>}
              </button>
              <div className="exchange-bubbles">
                <div
                  className="exchange-author-name"
                  style={{ color: BOT_COLORS.find((c) => c.value === author?.color)?.swatch }}
                >
                  {author ? mentionLabel(author, bots) : t("Removed Bot")}
                </div>
                {group.messages.map((m) => {
                  const r = runs.find((r) => r.id === m.runId);
                  const attachments = (m.files || []).flatMap((id) => files.filter((file) => file.id === id));
                  const showStatus = r && ((m.exchangeKind === "request" && isActive(r)) || (m.exchangeKind === "reply" && r.status !== "completed"));
                  return (
                    <div className="exchange-bubble-row" data-read-message={m.id} key={m.id}>
                      <ChatMarkdownBody text={m.text} bubbleClass="exchange-bubble" onCopyError={onCopyError} after={(!!attachments.length || showStatus) && <>
                        <LocalMessageAttachments files={attachments} onOpen={onFile} />
                        {showStatus && (
                            <div className="exchange-status">
                              <StatusIcon status={r.status} />
                              {t(labels[r.status])}
                            </div>
                          )}
                      </>} />
                      <MessageTime created={m.created} format={timeFormat} />
                    </div>
                  );
                })}
              </div>
            </section>
          </React.Fragment>
        );
      })}
      {!messages.length && <p className="muted">{t("No messages yet")}</p>}
    </>
  );
}

function MentionedMessage({
  message,
  run,
  bots,
  onBot,
  preview,
}: {
  message: Message;
  run?: Run;
  bots: Bot[];
  onBot: (id: string) => void;
  preview: boolean;
}) {
  const t = useT();
  const mentions = messageMentions(message, run, bots);
  let offset = 0;
  const content: React.ReactNode[] = [];
  const appendText = (text: string, base: number) => {
    let start = 0;
    for (const link of findWebLinks(text)) {
      content.push(text.slice(start, link.start));
      content.push(
        <WebLink key={`link:${base + link.start}`} href={link.href} preview={preview}>
          {link.text}
        </WebLink>,
      );
      start = link.end;
    }
    content.push(text.slice(start));
  };
  for (const mention of mentions) {
    if (mention.start < offset || mention.end > message.text.length) continue;
    appendText(message.text.slice(offset, mention.start), offset);
    const bot = bots.find((b) => b.id === mention.botId);
    content.push(
      <button
        key={`${mention.start}:${mention.botId}`}
        className="message-bot-mention"
        disabled={!bot}
        onClick={() => bot && onBot(bot.id)}
        aria-label={t("Open chat with {name}", { name: bot?.name || t("Removed Bot") })}
      >
        {bot && <Avatar bot={bot} size={18} />}
        <span>
          {bot ? mentionLabel(bot, bots) : message.text.slice(mention.start, mention.end)}
        </span>
      </button>,
    );
    offset = mention.end;
  }
  appendText(message.text.slice(offset), offset);
  return <div className="mentioned-message-text">{content}</div>;
}

export function ChatMessage({
  message: m,
  replyBot,
  timeFormat,
  bots,
  run,
  onBot,
  displayText,
  files,
  connections,
  onFile,
  onCopyError,
  onQuote,
  quoteSource,
  onLocateQuote,
  onAnswer,
  onStartAnswer,
  onEdit,
  onRequestEdit,
  editBlocked: busyEditing = false,
  editHarness,
  disabled,
  externalMedia = true,
  attachmentsFirst = false,
  attachmentContent,
  footer,
  inlineActions,
}: {
  message: Message & { diagnostic?: string };
  replyBot?: ReplyBot;
  timeFormat: TimeFormat;
  bots: Bot[];
  run?: Run;
  onBot: (id: string) => void;
  displayText: string;
  files: FileRecord[];
  connections?: Connection[];
  onFile: (f: FileRecord) => void;
  onCopyError: () => void;
  onQuote?: (text: string) => void;
  quoteSource: string;
  onLocateQuote?: () => void;
  onAnswer?: (answer: string) => void;
  onStartAnswer?: () => void;
  onEdit?: (draft: MentionDraft) => Promise<boolean>;
  onRequestEdit?: () => void;
  editBlocked?: boolean;
  editHarness?: string;
  disabled: boolean;
  externalMedia?: boolean;
  attachmentsFirst?: boolean;
  attachmentContent?: React.ReactNode;
  footer?: React.ReactNode;
  inlineActions?: React.ReactNode;
}) {
  const t = useT();
  const typing = m.role === "assistant" && !m.question && displayText !== m.text;
  const [appSelection, setAppSelection] = useState(false);
  const [editDraft, setEditDraft] = useState<MentionDraft | null>(null);
  const editor = useRef<MentionInputHandle>(null);
  const editTrigger = useRef<HTMLButtonElement>(null);
  const editBlocked = busyEditing || !!editHarness;
  const editError = useErrorT();
  const content = useRef<HTMLDivElement>(null);
  const submitting = useRef(false);
  const editing = Boolean(editDraft && onEdit);
  const appRefs = editing ? editDraft?.appRefs : m.appRefs;
  const cancelEdit = () => {
    setEditDraft(null);
    requestAnimationFrame(() => editTrigger.current?.focus());
  };
  const submitEdit = async () => {
    if (!editDraft || !onEdit || disabled || editBlocked || submitting.current || (!editDraft.text.trim() && !m.files?.length)) return;
    submitting.current = true;
    try {
      if (await onEdit(editDraft)) setEditDraft(null);
    } finally {
      submitting.current = false;
    }
  };
  const attachments = (m.files || []).flatMap((id) => files.filter((file) => file.id === id));
  const selectedQuote = () => {
    const selection = window.getSelection();
    return selection?.rangeCount && content.current?.contains(selection.getRangeAt(0).commonAncestorContainer)
      ? selection.toString().trim()
      : "";
  };
  const attachmentList = attachmentContent ?? (attachments.length > 0 &&
    <LocalMessageAttachments key={m.id} files={attachments} onOpen={onFile} />);
  const before = (m.quote || !!appRefs?.length || (attachmentsFirst && attachmentList)) && <>
    {m.quote && <MessageQuote quote={m.quote} source={quoteSource} onLocate={onLocateQuote} />}
    {!!appRefs?.length && <div className="connector-selected-apps">{appRefs.map((ref) => <button className="connector-selection-chip" key={ref.appId} onClick={() => setAppSelection(true)}><AppIcon app={ref.appId} size={13} />{connectorName(t, ref.appId)}</button>)}</div>}
    {attachmentsFirst && attachmentList}
  </>;
  const after = (inlineActions || m.diagnostic || (m.question && onAnswer) || (!attachmentsFirst && attachmentList)) && <>
    {m.question && onAnswer && (
      <QuestionCard key={m.id} message={m} onAnswer={onAnswer} onStartAnswer={onStartAnswer} disabled={disabled} />
    )}
    {!attachmentsFirst && attachmentList}
    {m.diagnostic && <details><summary>{t("Technical details")}</summary><pre>{m.diagnostic}</pre></details>}
    {inlineActions}
  </>;
  const bubbleClass = m.question ? "message-body has-question" : "message-body";
  const isReply = m.role === "assistant";
  const avatar = isReply && replyBot;
  const quoteLabel = t(isReply ? "Quote reply" : "Quote message");
  const hasMentions = m.role === "user" && messageMentions(m, run, bots).length > 0;
  return (
    <article id={"chat-message-" + m.id} data-read-message={m.id} tabIndex={-1} className={"message " + m.role + (editing ? " editing" : "") +
      (avatar ? " message-with-reply-avatar" : "")} aria-busy={typing}>
      {avatar && <Avatar bot={avatar} size={26} activity={typing ? "replying" : "idle"} />}
      <div className="message-row">
        <div className="message-stack">
          {editing && editDraft ? (
            <div className={bubbleClass}>
              {before}
              <form className="message-editor" onSubmit={(event) => { event.preventDefault(); void submitEdit(); }}
                onKeyDown={(event) => {
                  if (event.key === "Escape" && !event.defaultPrevented && !event.nativeEvent.isComposing && event.keyCode !== 229 && !submitting.current) {
                    event.stopPropagation();
                    cancelEdit();
                  }
                }}>
                <MentionInput inputRef={editor} draft={editDraft} onChange={setEditDraft} onSend={() => void submitEdit()}
                  bots={bots} connections={connections} self={run?.botId || ""} label={t("Edit message")} placeholder={t("Message… Type @ to choose a Bot")}
                  avatar={(bot, size) => <Avatar bot={bot} size={size} />}
                  color={(bot) => BOT_COLORS.find((c) => c.value === bot.color)?.swatch || "var(--primary)"} />
                <div className="message-edit-buttons">
                  <button type="button" className="secondary" disabled={submitting.current} onClick={cancelEdit}>{t("Cancel")}</button>
                  <button type="submit" className="primary" disabled={disabled || editBlocked || (!editDraft.text.trim() && !m.files?.length)}>{t("Send")}</button>
                </div>
              </form>
              {after}
            </div>
          ) : hasMentions ? (
            <div className={bubbleClass}>
              {before}
              <div className="message-content" ref={content}><MentionedMessage message={m} run={run} bots={bots} onBot={onBot} preview={externalMedia} /></div>
              {after}
            </div>
          ) : <ChatMarkdownBody text={displayText} typing={typing} preview={externalMedia} showImages={externalMedia} before={before} after={after}
            contentRef={content} bubbleClass={bubbleClass} onCopyError={onCopyError} />}
        </div>
        <div className="message-actions">
          {(isReply || m.role === "user" || m.role === "external") && m.text && !editing && (
            <div className="reply-buttons" role="group" aria-label={t(isReply ? "Reply actions" : "Message actions")}>
              {onQuote && <button
                type="button"
                title={quoteLabel}
                aria-label={quoteLabel}
                disabled={typing}
                onMouseDown={(event) => { if (selectedQuote()) event.preventDefault(); }}
                onClick={() => {
                  const selected = selectedQuote();
                  if (selected) window.getSelection()?.removeAllRanges();
                  onQuote(selected || content.current?.innerText.trim() || m.text);
                }}
              >
                <Reply size={16} />
              </button>}
              <CopyButton compact text={m.text} label={t(isReply ? "Copy reply" : "Copy")} onError={onCopyError} />
            </div>
          )}
          {(onEdit || onRequestEdit) && !editing && <button ref={editTrigger} type="button" className="icon-button" aria-label={t("Edit message")}
            title={editHarness ? editError(`Switch back to ${engineLabel(editHarness, t)} to edit this message.`)
              : editBlocked ? t("Finish or stop current work before editing the last message.") : t("Edit message")}
            disabled={disabled || editBlocked} onClick={() => {
              if (onRequestEdit) return onRequestEdit();
              setEditDraft({ text: m.text, mentions: messageMentions(m, run, bots), appRefs: m.appRefs });
              requestAnimationFrame(() => { editor.current?.focus(); editor.current?.setSelectionRange(m.text.length, m.text.length); });
            }}><Pencil size={15} /></button>}
          <MessageTime created={m.created} format={timeFormat} />
        </div>
      </div>
      {footer}
      {appSelection && <Modal title={t("App selection")} onClose={() => setAppSelection(false)}><div className="connector-body"><p>{t("Selected for this message only; access still requires permission.")}</p>{appRefs?.map((ref) => <p key={ref.appId}>{connectorName(t, ref.appId)}{(ref.label || ref.connectionId) && <><br /><small>{ref.label || ref.connectionId}</small></>}</p>)}</div></Modal>}
    </article>
  );
}
function QuestionCard({
  message,
  onAnswer,
  onStartAnswer,
  disabled,
}: {
  message: Message;
  onAnswer: (answer: string) => void;
  onStartAnswer?: () => void;
  disabled: boolean;
}) {
  const t = useT();
  const question = message.question!;
  const [selected, setSelected] = useState<string[]>([]);
  if (question.resolution === "recovery_review") return <section className="question-card">
    <h3>{question.text}</h3><p className="muted">{t("Result needs review")}</p>
  </section>;
  if (!question.presentedAt && !question.answer) return <section className="question-card"><h3>{question.text}</h3><p className="muted">{t("Queued behind another question.")}</p><button className="text-button" disabled={disabled} onClick={onStartAnswer}>{t("Answer this question")}</button></section>;
  return (
    <section className="question-card" aria-label={question.text}>
      <h3>{question.text}</h3>
      {question.options.map((option, i) => (
        <button
          key={option}
          disabled={disabled || Boolean(question.answer)}
          aria-pressed={
            question.multiSelect ? selected.includes(option) : question.answer === option
          }
          onClick={() => {
            if (!question.multiSelect) onAnswer(option);
            else
              setSelected(
                selected.includes(option)
                  ? selected.filter((v) => v !== option)
                  : [...selected, option],
              );
          }}
        >
          <span className="suggestion-key">
            {selected.includes(option) ? <Check size={14} /> : String.fromCharCode(65 + i)}
          </span>
          <span>{option}</span>
        </button>
      ))}
      {question.answer ? (
        <p className="question-note">
          <Check size={13} />
          {t("Answered: ")}
          {question.answer}
        </p>
      ) : (
        <>
          {question.multiSelect && (
            <button
              className="secondary question-submit"
              disabled={disabled || !selected.length}
              onClick={() => onAnswer(selected.join("；"))}
            >
              {t("Confirm selection")}
            </button>
          )}
          <button className="text-button" disabled={disabled} onClick={onStartAnswer}>{t("Write an answer")}</button>
        </>
      )}
    </section>
  );
}
export function ReplyFeedback({ bot, cue, motion = cue.activity, seconds = 0 }: {
  bot?: ReplyBot;
  cue: ReturnType<typeof replyProgress>;
  motion?: ReturnType<typeof replyProgress>["activity"];
  seconds?: number;
}) {
  const t = useT();
  const { activity, action, context, milestone, previous } = cue;
  const label = milestone || (previous ? t(previous.status) + " · " + t(previous.action) : [t(action), context].filter(Boolean).join(" · "));
  return <div className="reply-feedback" role="status">
    {bot && <Avatar bot={bot} size={26} activity={motion} />}
    <span className="reply-step-text" data-in-progress={activity !== "idle" && activity !== "waiting"} title={label}>{label}</span>
    {seconds > 0 && <small aria-hidden="true">{t("{seconds}s", { seconds })}</small>}
  </div>;
}

export function Execution({
  run: r,
  snapshot,
  replies,
  onResolve,
  onSummary,
  controls,
  showProgress = true,
  showWorkerSteps = false,
}: {
  run: Run;
  snapshot: Snapshot;
  replies: BotReplies;
  onResolve: (p: Approval, d: string) => void;
  onSummary?: () => void;
  controls?: React.ReactNode;
  showProgress?: boolean;
  showWorkerSteps?: boolean;
}) {
  const t = useT();
  const errorT = useErrorT();
  const cue = replyState(r, snapshot, showWorkerSteps);
  const { pending, status, active, feedback, stream, action, activity, seconds } = cue;
  const motion = activity === "waiting" || activity === "idle" ? activity : replies.get(r.botId)?.activity ?? activity;
  const bot = snapshot.state.bots.find((b) => b.id === r.botId);
  const showFeedback = showProgress && feedback && (!stream || action !== "Replying");
  const showStatus = !active && status !== "completed";
  if (!controls && !showFeedback && !showStatus && !pending.length && !r.error && r.phase !== "summary_failed")
    return null;
  const indicator = <ReplyFeedback bot={bot} cue={cue} motion={motion} seconds={seconds} />;
  return (
    <div className="execution">
      {controls ? (
        <div className="execution-controls">
          {showProgress && feedback && indicator}
          {controls}
        </div>
      ) : showFeedback ? (
        indicator
      ) : showStatus && <ExecutionStatus status={status} />}
      {pending.filter((p) => !p.intentId).map((p) => (
        <ApprovalPanel key={p.id} deferred={p.status === "deferred"}>
          <p>
            {p.tool === "write_file"
              ? t("Write file")
              : p.tool === "run_command"
                ? t("Run local command")
                : t("Agent requests permission")}
          </p>
          {p.tool === "write_file" || p.tool === "run_command" ? (
            <code>{String(p.arguments.path || p.arguments.command || "")}</code>
          ) : (
            <pre>{JSON.stringify(p.arguments, null, 2)}</pre>
          )}
          <small>
            {t("Working directory: ")}
            {r.workdir}
          </small>
          {typeof p.arguments.content === "string" && (
            <details>
              <summary>{t("Preview changes")}</summary>
              <pre>{p.arguments.content}</pre>
            </details>
          )}
          {p.tool === "run_command" && (
            <p className="muted">{t("Run this command in the working directory using the local environment and network.")}</p>
          )}
          <ApprovalActions deferred={p.status === "deferred"} onDecide={(decision) => onResolve(p, decision)} />
        </ApprovalPanel>
      ))}
      {r.error && (
        <div className="run-error">
          <AlertCircle size={15} />
          <span>{errorT(r.error)}</span>
        </div>
      )}
      {r.phase === "summary_failed" && onSummary && (
        <button className="secondary" onClick={onSummary}>
          <RefreshCw size={13} />
          {t("Retry summary (keep existing files)")}
        </button>
      )}
    </div>
  );
}
