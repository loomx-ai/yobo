import React, { useState, useRef, useEffect, useLayoutEffect, useCallback } from "react";
import {
  ArrowLeftRight,
  ChevronRight,
  AlertCircle,
  Plus,
  Paperclip,
  Folder,
  ShieldCheck,
  FileText,
  X,
} from "lucide-react";
import { api } from "../../../../../shared/api";
import { isActive } from "../../../../../shared/status";
import type {
  AssistantSettings,
  Bot,
  FileRecord,
  Snapshot,
  SetModelInput,
  ResolveApprovalInput,
  Run,
} from "../../../../../shared/schema";
import { useT, useErrorT } from "../../../i18n";
import { directoryLabel } from "../../../platform/paths";
import { ConversationView, ConversationInput, ConversationTimeline, ConversationMessage } from "../conversation-view";
import { conversationActions, streamAnchors } from "../conversation-model";
import { useLocalVisibleReads, useLocalReadCommand } from "../transcript/use-unread-messages";
import { Modal } from "../../../components/modal";
import { Avatar, BOT_COLORS } from "../../bots/identity/avatar";
import { ModelPicker } from "../../bots/models/model-picker";
import { mergeMigrationDraft, useMigrationDraft } from "../../devices/migration";
import { useChatComposer, type SkillDraft } from "../composer/use-chat-composer";
import { conversationRows, pairMessages } from "../transcript/bot-exchanges";
import { replyState, type BotReplies } from "../transcript/reply-state";
import { useConversationScroll } from "../transcript/use-conversation-scroll";
import { MessageQuote, quoteSourceName } from "../message-quote";
import { streamTypingKey, useReplyTyping } from "../transcript/reply-typing";
import { StreamingReply, ExchangeMessages, ExchangeSummary, Execution, locateChatMessage } from "../transcript/messages";
import { chatTimeFormat } from "../transcript/message-time";
import { ConnectorWorkCards } from "../../connectors/work-cards";
import { DingTalkEventConnection, dingTalkEventKind, dingTalkSetupStatus } from "../../routines/dingtalk-event-connection";
import { AppIcon } from "../../connectors/app-icon";
import { connectorName } from "../../connectors/connector-copy";
import { ApprovalPicker } from "../composer/approval-picker";
import { useComposerMultiline } from "../composer/use-composer-multiline";
import { ImageAttachment, isImageAttachment } from "../image-attachment";
import { AssistantIntro, ReminderActions } from "../../assistant/assistant-chat";
import { ChatBotPill, ChatHeader } from "../chat-layout";
import { useChatHistory } from "../chat-history-links";

export function ChatWorkspace({ loadOlder, loadNewer, jumpLatest,
  replies,
  hidden,
  navigationVersion,
  data,
  bot,
  importedHistory,
  assistant,
  assistantIntroVisible,
  onAssistantSettings,
  messageTargetId,
  onMessageLocated,
  onLocateHistory,
  onOpenChannelEvidence,
  offline,
  readOnly = false,
  environment = "",
  migrationAction,
  locale,
  workdir,
  chooseDir,
  showDetails,
  detailTrigger,
  refresh,
  onChooseBot,
  onToggleDetails,
  onHideDetails,
  onToggleNav,
  onSettings,
  onError: setError,
  previewFile,
  onConnectors,
  skillDraft,
  channelHistoryUnread,
  onChannelHistory,
}: {
  hidden?: boolean;
  navigationVersion: number;
  loadOlder?: () => void;
  loadNewer?: () => void;
  jumpLatest?: () => void;
  data: Snapshot;
  replies: BotReplies;
  bot: Bot;
  importedHistory?: React.ReactNode;
  assistant?: AssistantSettings;
  assistantIntroVisible?: boolean;
  onAssistantSettings?: () => void;
  messageTargetId?: string;
  onMessageLocated?: () => void;
  onLocateHistory?: (messageId: string) => void;
  onOpenChannelEvidence?: (conversationId: string, messageId: string) => void;
  offline: boolean;
  readOnly?: boolean;
  environment?: string;
  migrationAction?: React.ReactNode;
  locale: string;
  workdir: string;
  chooseDir: () => void;
  showDetails: boolean;
  detailTrigger: React.RefObject<HTMLButtonElement | null>;
  refresh: () => Promise<unknown>;
  onChooseBot: (id: string) => void;
  onToggleDetails: () => void;
  onHideDetails: () => void;
  onToggleNav: () => void;
  onSettings: () => void;
  onError: (error: string) => void;
  previewFile: (file: FileRecord) => void;
  onConnectors: (appId: string) => void;
  skillDraft?: SkillDraft;
  channelHistoryUnread: boolean;
  onChannelHistory?: () => void;
}) {
  const onCopyError = useCallback(() => setError("Copy failed. Please try again."), [setError]);
  const t = useT();
  const errorT = useErrorT();
  const composer = useRef<HTMLDivElement>(null);
  const [exchangePeer, setExchangePeer] = useState<string | null>(null);
  const composerMenu = useRef<HTMLDivElement>(null);
  const [reviewEnvironment, setReviewEnvironment] = useState(false);
  const transcript = useRef<HTMLDivElement>(null);
  const typedReply = useReplyTyping(data);
  const st = data.state;
  const conv = st.conversations.find((c) => c.botId === bot.id && !c.source);
  const view = conv && data.conversationViews?.[conv.id];
  const messages = (st?.messages || []).filter((m) => m.conversationId === conv?.id);
  const history = useChatHistory({
    bot, conversation: conv?.id ?? "", offline, onToggleNav, onError: setError, onOpen: onHideDetails,
    navigationKey: `${conv?.id}/${navigationVersion}/${messageTargetId ?? ""}`,
    onChannelHistory, unread: channelHistoryUnread,
    tasks: conv && !hidden && !exchangePeer ? st.routines.filter(r => !r.deleted && r.botId === bot.id && r.conversationId === conv.id) : [],
    latest: st.workItems.findLast(w => w.conversationId === conv?.id && w.source === "event_task")?.id,
  });
  const chatVisible = !hidden && !history.view;
  const readScope = !chatVisible || offline || readOnly || data.page && data.page.conversation !== conv?.id ? undefined : conv?.id;
  const markRead = useLocalReadCommand(readScope, refresh);
  useLocalVisibleReads(transcript, exchangePeer ? readScope : undefined, messages, refresh, exchangePeer ?? "");
  const {
    draft, setDraft, clearDraft, busy, quote, quoteRole, setQuote, pendingQuestion, workReply,
    captureOperation, textarea, upload, attach, submitDraft, editMessage, quickAnswer,
    startAnswer, startIntroduction, startRemindedWork, hasFiles, composerFiles, composerApps, cancelAnswer,
    removeAttachment, removeApp,
    hasUnconfirmedSend,
  } = useChatComposer({
    botId: bot.id, conversationId: conv?.id, navigationVersion, messages, workdir,
    offline, refresh, onError: setError, skillDraft,
  });
  const text = draft.text;
  const mustConfigure = !!(bot.modelNeedsSelection || conv?.needsWorkdir && !workdir);
  const migrationReady = !busy && !pendingQuestion && !hasUnconfirmedSend();
  useMigrationDraft(environment && conv ? environment + "/" + conv.id : "", !hidden && !readOnly && migrationReady,
    () => migrationReady ? text : undefined, (text) => setDraft((current) => ({
      ...current, text: mergeMigrationDraft(current.text, text),
    })));
  const runtime = data.runtimes.find((r) => r.engine === bot.engine);
  const composerMultiline = useComposerMultiline(history.view ? null : composer, text, Boolean(runtime?.supportsApprovalModes));
  const runs = (st?.runs || []).filter((r) => r.conversationId === conv?.id);
  const active = runs.filter((r) => isActive(r));
  const activeReplies = active.map((run) => ({ run, ...replyState(run, data) }));
  const streamingKeys = new Map<string, string>();
  const anchors = streamAnchors(messages, loadNewer ? [] : activeReplies.flatMap(({ run, stream }) => {
    if (!stream) return [];
    const position = data.streamPositions?.[run.id] ?? { id: `stream:${run.id}`, created: messages.at(-1)?.created ?? run.updated };
    return [{ runId: run.id, position, stream, run }];
  }), view);
  const repliesBefore = (anchor?: string) => (anchors.get(anchor) ?? []).map(({ position, stream, run }) => {
    streamingKeys.set(position.id, streamTypingKey(data, run.id));
    return { id: position.id, role: "assistant" as const, runId: run.id, conversationId: run.conversationId,
      text: stream, created: position.created };
  });
  const transcriptMessages = [...messages.flatMap(m => [...repliesBefore(m.id), m]), ...repliesBefore()];
  const visibleRows = conversationRows(transcriptMessages, bot.id);
  const timeFormat = React.useMemo(() => chatTimeFormat(locale), [locale]);
  const peerBot = st?.bots.find((b) => b.id === exchangePeer);
  const exchangeMessages = exchangePeer ? pairMessages(messages, bot?.id || "", exchangePeer) : [];
  const lastUserMessage = messages.filter((m) => m.role === "user" && !m.exchangeKind).at(-1);
  const introduction = runs.find((r) => r.requestId === "introduction:" + bot?.id);
  const greetingStream = activeReplies.find(({ run }) => run.id === introduction?.id)?.stream;
  const exchangeRequests = messages.filter((m) => m.exchangeKind === "request");
  const exchangeRunIds = new Set(exchangeRequests.filter((m) => !m.historical).map((m) => m.runId));
  const chatProgressRunIds = new Set(activeReplies.filter(({ run, pending }) => {
    if (run.id === introduction?.id && !messages.length) return !greetingStream;
    const presentation = view?.progress?.[run.id];
    if (presentation) return !presentation.nested;
    if (messages.some((m) => m.role === "user" && m.runId === run.id)) return true;
    if (active.some((parent) => parent.id === run.parentId)) return false;
    if (run.botId !== bot.id && !pending.length) return false;
    return !exchangeRequests.some((m) => m.runId === run.id);
  }).map(({ run }) => run.id));
  const progressRuns = st.runs.filter((run) => isActive(run) && (chatProgressRunIds.has(run.id) || exchangeRunIds.has(run.id)));
  const actions = conversationActions(view, progressRuns, run => run.id, lastUserMessage, !readOnly);
  const { progress: progressRun } = actions;
  const composerExpanded = Boolean(composerMultiline || quote || composerFiles.length || composerApps.length);
  useLayoutEffect(() => {
    setExchangePeer(null);
    setReviewEnvironment(false);
  }, [bot.id, conv?.id, navigationVersion]);
  const scrollKey = !exchangePeer && conv ? `local/${conv.id}` : undefined;
  const { showLatest, keepPosition } = useConversationScroll(transcript, scrollKey, chatVisible, messages[0]?.id);
  const detached = !!loadNewer;
  const visibleConversation = chatVisible ? scrollKey : undefined;
  const previousMessages = useRef<{ conversation?: string; tail?: string; detached: boolean }>(undefined);
  useLayoutEffect(() => {
    const previous = previousMessages.current;
    previousMessages.current = { conversation: visibleConversation, tail: messages.at(-1)?.id, detached };
    if (!detached && visibleConversation && previous?.conversation === visibleConversation && !previous.detached &&
        previous.tail !== messages.at(-1)?.id && !messages.at(-1)?.reminder) showLatest();
  }, [visibleConversation, messages.at(-1)?.id, showLatest, detached]);
  const act = async (fn: () => Promise<unknown>) => {
    const current = captureOperation();
    try {
      await fn();
      await refresh();
    } catch (e) {
      if (current()) setError((e as Error).message);
    }
  };
  const execution = (r: Run) => <Execution key={r.id} run={r} snapshot={data} replies={replies} showProgress={r.id === progressRun?.id}
    onResolve={(p, decision) => void act(() => api(`/approvals/${p.id}/resolve`, {
      digest: p.digest, decision,
    } satisfies ResolveApprovalInput))}
    onSummary={() => void act(() => api(`/runs/${r.id}/summarize`, {}))} />;
  const openExchange = (id: string) => {
    onHideDetails();
    setExchangePeer(id);
  };
  useEffect(() => {
    if (!exchangePeer) return;
    const close = (event: KeyboardEvent) => {
      if (
        event.key === "Escape" &&
        !showDetails &&
        !document.querySelector("dialog[open], [popover]:popover-open")
      )
        setExchangePeer(null);
    };
    window.addEventListener("keydown", close);
    return () => window.removeEventListener("keydown", close);
  }, [exchangePeer, showDetails]);
  const chooseBot = (id: string) => {
    setExchangePeer(null);
    onChooseBot(id);
    clearDraft();
  };
  const quoteSource = (messageId?: string, sourceRole?: string) =>
    quoteSourceName(sourceRole ?? (messageId && messages.find((m) => m.id === messageId)?.role), t("Me"), bot.name);
  const locateQuote = (messageId: string) => {
    if (!messages.some((message) => message.id === messageId)) {
      return (data.page?.before || data.page?.after) && onLocateHistory ? () => onLocateHistory(messageId) : undefined;
    }
    return () => locateChatMessage(messageId);
  };
  const targetPresent = !!messageTargetId && messages.some((message) => message.id === messageTargetId);
  useEffect(() => {
    if (!messageTargetId || !targetPresent || !chatVisible) return;
    if (exchangePeer) {
      setExchangePeer(null);
      return;
    }
    const frame = requestAnimationFrame(() => {
      if (locateChatMessage(messageTargetId)) onMessageLocated?.();
    });
    return () => cancelAnimationFrame(frame);
  }, [messageTargetId, targetPresent, chatVisible, exchangePeer, onMessageLocated]);
  if (history.view) return <main className="main">{history.view}</main>;
  return (
    <main className="main" hidden={hidden}>
      <ChatHeader onToggleNav={onToggleNav}>
        {exchangePeer ? (
          <div className="chat-pill exchange-pill" aria-label={t("Conversation between Bots")}>
            <button
              onClick={() => chooseBot(bot.id)}
              aria-label={t("Open chat with {name}", { name: bot.name })}
            >
              <Avatar bot={bot} size={24} activity={replies.get(bot.id)?.activity ?? "idle"} />
              <span>{bot.name}</span>
            </button>
            <ArrowLeftRight size={14} aria-hidden="true" />
            <button
              disabled={!peerBot}
              onClick={() => peerBot && chooseBot(peerBot.id)}
              aria-label={t("Open chat with {name}", { name: peerBot?.name || t("Removed Bot") })}
            >
              {peerBot && <Avatar bot={peerBot} size={24} activity={replies.get(peerBot.id)?.activity ?? "idle"} />}
              <span>{peerBot?.name || t("Removed Bot")}</span>
            </button>
          </div>
        ) : (
          <>
            <ChatBotPill bot={bot} activity={replies.get(bot.id)?.activity} trigger={detailTrigger}
              expanded={showDetails} controls="bot-details" onClick={onToggleDetails} />
            <ModelPicker
              key={bot.id}
              bot={bot}
              runtimes={data.runtimes}
              disabled={offline || readOnly || busy}
              disabledTitle={offline ? t("Connection unavailable") : undefined}
              onSave={async (engine, model, reasoningEffort, serviceTier) => {
                await api(
                  `/bots/${bot.id}/model`,
                  {
                    expectedEngine: bot.engine,
                    engine,
                    model,
                    reasoningEffort,
                    serviceTier,
                  } satisfies SetModelInput,
                  "PUT",
                );
                await refresh();
              }}
            />
            {importedHistory}
          </>
        )}
      </ChatHeader>
      {migrationAction && <div className="sync-empty">{migrationAction}</div>}
      {!readOnly && bot.modelNeedsSelection && <p className="sync-empty" role="status">{t("Choose a model available on this device.")}</p>}
      {!readOnly && conv?.needsWorkdir && !workdir && <div className="sync-empty">
        <button className="secondary" onClick={chooseDir}>{t("Choose working directory")}</button>
      </div>}
      {assistant?.enabled && assistantIntroVisible && !exchangePeer && onAssistantSettings && <AssistantIntro key={assistant.botId}
        settings={assistant} refresh={refresh} onSettings={onAssistantSettings} />}
      {!exchangePeer && !hidden && conv && history.links}
      {st.environmentHold && <div className="connection-banner"><AlertCircle size={14}/>{t("Execution paused for environment check")}<button onClick={() => setReviewEnvironment(true)}>{t("Review")}</button></div>}
      {st.environmentHold && reviewEnvironment && <Modal title={t("Execution paused for environment check")} onClose={() => setReviewEnvironment(false)}>
        <form className="modal-content sync-recovery-form" onSubmit={(event) => {
          event.preventDefault();
          void act(async () => { await api("/environment/check", { confirmed: true, recoveryId: st.restoredQueue?.recoveryId }); setReviewEnvironment(false); });
        }}>
          <p>{errorT(st.environmentHold)}</p>
          {!!st.restoredQueue?.count && <p>{t("Verified unstarted tasks will resume after this check.")} ({st.restoredQueue.count})</p>}
          <label className="sync-toggle"><input type="checkbox" required /><span>{t("I checked that previous commands have stopped and reviewed their effects.")}</span></label>
          <button className="primary">{t("Resume execution")}</button>
        </form>
      </Modal>}
      {offline && (
        <div className="connection-banner">
          <AlertCircle size={14} />
          {t("Connection interrupted. Your work will resume after reconnecting.")}
          <button onClick={() => void act(refresh)}>{t("Retry")}</button>
        </div>
      )}
      {exchangePeer ? (
        <div
          key="exchange"
          className="transcript exchange-transcript"
          ref={transcript}
          role="region"
          aria-label={t("Conversation between Bots")}
        >
          <div className="chat-column exchange-column">
            <ExchangeMessages
              messages={exchangeMessages}
              bots={st.bots}
              files={st.files}
              runs={st.runs}
              timeFormat={timeFormat}
              onBot={chooseBot}
              onFile={previewFile}
              onCopyError={onCopyError}
            />
          </div>
        </div>
      ) : (
        <ConversationView key={scrollKey} viewport={transcript} scope={readScope} empty={!messages.length}
          unread={messages.filter(m => m.unread).map(m => m.id)} markRead={markRead}
          progress={progressRuns.length > 0 && progressRuns.map(execution)}>
          {loadOlder && <button className="secondary" onClick={() => { keepPosition(); loadOlder(); }}>{t("Load older messages")}</button>}
            {!messages.length && <div className="conversation-date">{t("Today")}</div>}
            {messages.length === 0 ? (
              <div className="intro-state" role="status">
                {introduction && isActive(introduction) ? (
                  greetingStream && <StreamingReply
                    bot={bot}
                    onCopyError={onCopyError}
                    text={greetingStream}
                    displayText={typedReply(
                      streamTypingKey(data, introduction.id),
                      greetingStream,
                    )}
                  />
                ) : (
                  <>
                    <p>
                      {(introduction?.error && errorT(introduction.error)) ||
                        t("Send a message to start chatting with {name}.", { name: bot.name })}
                    </p>
                    <div className="row">
                      {!st!.runs.some((r) => r.requestId === "introduction:" + bot.id) ||
                      introduction ? (
                        <button
                          className="secondary"
                          disabled={busy || offline}
                          onClick={() => void startIntroduction()}
                        >
                          {introduction ? t("Retry introduction") : t("Let Bot say hello")}
                        </button>
                      ) : null}
                      {runtime?.status !== "ready" && (
                        <button className="text-button" onClick={() => onSettings()}>
                          {t("Set up agent")}
                        </button>
                      )}
                    </div>
                  </>
                )}
              </div>
            ) : (
              <ConversationTimeline rows={visibleRows} timeFormat={timeFormat}
                created={row => row.kind === "message" ? row.message.created : row.messages[0].created}>
                {(row) => {
                  if (row.kind === "reply")
                    return (
                      <ExchangeMessages
                        messages={row.messages}
                        bots={st.bots}
                        files={st.files}
                        runs={runs}
                        timeFormat={timeFormat}
                        showDates={false}
                        onBot={chooseBot}
                        onFile={previewFile}
                        onCopyError={onCopyError}
                      />
                    );
                  if (row.kind !== "message")
                    return (
                      <ExchangeSummary
                        row={row}
                        self={bot.id}
                        bots={st!.bots}
                        runs={st!.runs}
                        onOpen={openExchange}
                      />
                    );
                  const m = row.message;
                  const evidenceMessageId = m.reminder?.evidenceMessageId;
                  const evidenceConversationId = m.reminder?.evidenceConversationId;
                  const locateEvidence = !evidenceMessageId ? undefined :
                    (evidenceConversationId && evidenceConversationId !== conv?.id)
                      ? st.conversations.some((c) => c.id === evidenceConversationId && c.botId === bot.id && c.source?.startsWith("dingtalk:")) &&
                        (data.page || st.messages.some((m) => m.id === evidenceMessageId && m.conversationId === evidenceConversationId)) &&
                        onOpenChannelEvidence
                        ? () => onOpenChannelEvidence(evidenceConversationId, evidenceMessageId) : undefined
                      : locateQuote(evidenceMessageId);
                  const streamingKey = streamingKeys.get(m.id);
                  if (streamingKey) return (
                    <StreamingReply bot={bot} text={m.text} displayText={typedReply(streamingKey, m.text)} onCopyError={onCopyError} />
                  );
                  return (
                    <>
                      <ConversationMessage actions={actions}
                        key={navigationVersion}
                        message={m}
                        replyBot={bot}
                        timeFormat={timeFormat}
                        bots={st!.bots}
                        run={runs.find((r) => r.id === m.runId)}
                        onBot={chooseBot}
                        displayText={m.reminder ? m.text : typedReply(`message:${m.id}`, m.text)}
                        files={st!.files}
                        connections={st.connections}
                        onFile={previewFile}
                        onCopyError={onCopyError}
                        onQuote={readOnly ? undefined : (value) => {
                          setQuote({ messageId: m.id, text: value }, m.role);
                          textarea.current?.focus();
                          textarea.current?.setSelectionRange(text.length, text.length);
                        }}
                        quoteSource={quoteSource(m.quote?.messageId, m.quoteSourceRole)}
                        onLocateQuote={m.quote && locateQuote(m.quote.messageId)}
                        inlineActions={m.reminder && <ReminderActions reminder={m.reminder} refresh={refresh}
                          canAct={!!assistant?.enabled && !offline}
                          onLocate={locateEvidence}
                          onContinue={!busy && !pendingQuestion ? () => startRemindedWork(m, t("Continue working on this reminder.")) : undefined} />}
                        onAnswer={(answer) => void quickAnswer(m, answer)}
                        onStartAnswer={() => void startAnswer(m)}
                        onEdit={edited => editMessage(m, edited)}
                        disabled={busy || offline || readOnly}
                      />
                      {m.role === "user" &&
                        runs
                          .filter((r) => r.id === m.runId && !isActive(r) && messages.findLast((item) => item.role === "user" && item.runId === r.id)?.id === m.id)
                          .map(execution)}
                    </>
                  );
                }}
              </ConversationTimeline>
            )}
            {loadNewer && <button className="secondary" onClick={() => { keepPosition(); loadNewer(); }}>{t("Load newer messages")}</button>}
            {jumpLatest && <button className="secondary history-latest" onClick={() => { showLatest(); jumpLatest(); }}>{t("Back to latest messages")}</button>}
            {conv && <ConnectorWorkCards state={st} conversationId={conv.id} refresh={refresh} onConnect={onConnectors} />}
            {!readOnly && conv && st.routines.filter((r) => r.conversationId === conv.id && !r.deleted && !r.migrationDependency &&
              r.eventTrigger?.kind === dingTalkEventKind && dingTalkSetupStatus(r.listenerStatus)).map((r) =>
              <DingTalkEventConnection key={r.id} routine={r} showName disabled={offline} refresh={refresh} />)}
        </ConversationView>
      )}
      {readOnly ? <p className="sync-empty" role="status">{t("This conversation is read-only while its ownership is being verified.")}</p> : exchangePeer ? (
        <div className="exchange-footer">
          <button onClick={() => setExchangePeer(null)}>{t("Close conversation")}</button>
        </div>
      ) : (
        <div className="composer-dock">
          <div className="composer-wrap">
            {pendingQuestion && <div className="answer-target"><span>{t("Answering")}: {pendingQuestion.text}</span><button onClick={cancelAnswer}>{t("Cancel reply")}</button></div>}
            <div className="composer" ref={composer} data-expanded={composerExpanded}>
              {(quote || composerFiles.length > 0) && <div className="composer-context">
                {quote && <MessageQuote quote={quote} source={quoteSource(quote.messageId, quoteRole)} onLocate={locateQuote(quote.messageId)} onRemove={() => {
                  setQuote(undefined);
                  textarea.current?.focus();
                }} />}
                {composerFiles.length > 0 && (
                  <div className="attachments">
                    {composerFiles.map((f) => (
                      isImageAttachment(f) ? <ImageAttachment key={f.id} file={f} gallery={composerFiles}
                        onRemove={() => removeAttachment(f.id)} /> : <span key={f.id}>
                        <FileText size={14} />
                        {f.name}
                        <button
                          aria-label={t("Remove ") + f.name}
                          onClick={() => removeAttachment(f.id)}
                        >
                          <X size={13} />
                        </button>
                      </span>
                    ))}
                  </div>
                )}
              </div>}
              {composerApps.length > 0 && <div className="connector-selected-apps">{composerApps.map((ref) => <button key={ref.appId} className="connector-selection-chip" title={t("Selected for this message only; access still requires permission.")} onClick={() => removeApp(ref.appId)}><AppIcon app={ref.appId} size={13} />{ref.skillId && ref.label ? ref.label : connectorName(t, ref.appId)}<X size={12} /></button>)}</div>}
              {!workReply && <><button
                className="composer-add icon-button"
                aria-label={t("Attachments and working directory")}
                popoverTarget="composer-options"
                disabled={busy}
              >
                <Plus size={21} />
              </button>
              <div
                className="floating-menu composer-options"
                id="composer-options"
                popover="auto"
                ref={composerMenu}
              >
                <button
                  onClick={() => {
                    upload.current?.click();
                    composerMenu.current?.hidePopover();
                  }}
                >
                  <Paperclip size={17} />
                  {t("Attach local files")}
                </button>
                <button
                  title={workdir}
                  onClick={() => {
                    void chooseDir();
                    composerMenu.current?.hidePopover();
                  }}
                >
                  <Folder size={17} />
                  <span>{directoryLabel(workdir) || t("Choose working directory")}</span>
                  <ChevronRight size={14} />
                </button>
                <p>
                  <ShieldCheck size={13} />
                  {t("New work starts in this directory.")}
                </p>
              </div></>}
              {runtime?.supportsApprovalModes && <ApprovalPicker key={`approval:${bot.id}`} value={bot.approvalMode} compact={!composerMultiline && !quote && !composerApps.length} disabled={busy || offline || active.length > 0}
                onSave={async (approvalMode) => {
                  await api(`/bots/${bot.id}/approval-mode`, { approvalMode }, "PUT");
                  await refresh();
                }} />}
              <input
                ref={upload}
                type="file"
                multiple
                hidden
                onChange={(e) => void attach(e.target.files)}
              />
              <ConversationInput
                key={bot.id}
                inputRef={textarea}
                draft={draft}
                connections={st.connections || []}
                showAppSuggestions={!workReply}
                bots={st!.bots}
                identity={bot} answering={!!pendingQuestion} busy={busy} offline={offline} files={hasFiles}
                canSend={!((!text.trim() && (!!pendingQuestion || !hasFiles)) || busy || offline || mustConfigure)}
                stopping={actions.stopping} stop={conv && actions.stopVersion ? () => void act(() =>
                  api("/conversations/" + conv.id + "/stop", { version: actions.stopVersion })) : undefined}
                color={(b) =>
                  BOT_COLORS.find((c) => c.value === b.color)?.swatch || "var(--primary)"
                }
                onChange={setDraft}
                onSend={() => { if (!mustConfigure) void submitDraft(); }}
                onPasteImages={workReply ? undefined : (images) => void attach(images)}
              />
            </div>
          </div>
        </div>
      )}
    </main>
  );
}
