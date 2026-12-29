import { commandBuilder, type BuildCommand } from "../../../../../shared/device-sync";
import { AlertCircle, ArrowLeft, ArrowLeftRight, ChevronRight, Ellipsis, FileText, Folder, Paperclip, Plus, X } from "lucide-react";
import { Fragment, startTransition, useCallback, useContext, useEffect, useId, useLayoutEffect, useMemo, useRef, useState, useSyncExternalStore, type ComponentProps } from "react";
import { createPortal } from "react-dom";
import {
  DeviceConnection, mergeRows, randomID, sendQueued, sha256, SyncError,
  type Approval, type BotConfig, type Command, type Detail, type Environment, type Message, type Pending, type Receipt, type Row, type SharedFile,
} from "../../../../../shared/device-sync";
import { answerCommand, readEditableMessage, sameScope, selectRemoteAnswer, type RemoteDraft } from "./composer-actions";
import { isActive } from "../../../../../shared/status";
import { MessageText } from "./message-text";
import { formatSyncedWorkResult } from "../../routines/work-messages";
import { connectionKey, retryEnvironment, type Connected } from "../../../platform/devices/session";
import { HandoffPreview, HandoffRecoveryReview, useHandoffError } from "../../devices/handoff";
import { useConversationCache, type ConversationCache } from "../../../platform/devices/conversation-cache";
import type { DraftAttachments } from "../../../platform/devices/draft-attachments";
import { useHostModelCatalog } from "./host-model-catalog";
import { handoffAttemptsKey, lockOutbox, outboxChanged, queuedAttachment, queuedFiles, savedHandoffAttempts, updateOutboxIndex, type OutboxChange } from "../../../platform/devices/outbox";
import { SyncSelect } from "../../devices/select";
import { ConnectionAccessCard } from "./connection-access";
import { RoutineOptions } from "./routine-options";
import { mergeMigrationDraft, useMigrationDraft } from "../../devices/migration";
import { LocaleContext, translator, useErrorT, useT } from "../../../i18n";
import { engineLabel } from "../composer/bot-mentions";
import { NotificationResult } from "../../devices/notification";
import { Select } from "../../../components/select";
import { Avatar } from "../../bots/identity/avatar";
import { BotInstructionsModal } from "../../bots/identity/bot-instructions-modal";
import { BotProfile } from "../../bots/details/bot-profile";
import { ModelPicker } from "../../bots/models/model-picker";
import { botDetailsId } from "../../bots/details/details-panel";
import type { RemoteDetails } from "../../devices/desktop";
import { ChatBotPill, ChatHeader } from "../chat-layout";
import { useChatHistory } from "../chat-history-links";
import { imageAttachmentType, ImagePreview, isImageAttachment } from "../image-attachment";
import { MessageAttachments } from "../transcript/message-attachments";
import { MessageQuote, quoteSourceName } from "../message-quote";
import { type MentionInputHandle } from "../composer/mention-input";
import { ApprovalPicker } from "../composer/approval-picker";
import { RoutineList } from "../../routines/bot-routines";
import { useComposerMultiline } from "../composer/use-composer-multiline";
import { ExecutionStatus, ReplyFeedback, StreamingReply } from "../transcript/messages";
import { ApprovalActions, ApprovalPanel } from "../transcript/approval-panel";
import { chatTimeFormat, startsTimeGroup } from "../transcript/message-time";
import { legacyReplyStatus, isWorkerRun, replyProgress } from "../transcript/reply-state";
import { useConversationScroll } from "../transcript/use-conversation-scroll";
import { AppIcon } from "../../connectors/app-icon";
import { AgentIcon } from "../../../components/agent-icon";
import { ConversationView, ConversationInput, ConversationTimeline, ConversationMessage } from "../conversation-view";
import { conversationActions, streamAnchors } from "../conversation-model";
import { FileActions, FilePreviewBody } from "../../files/file-results";
import type { FilePreview } from "../../files/use-file-preview";
const actionError = (error: unknown) => error instanceof DOMException && error.name === "QuotaExceededError"
  ? "storage_unavailable" : (error as Error).message;
type ApprovalPreview = Approval & { canApprove?: boolean; details?: Record<string, unknown> };
type HistoryPage = Pick<Detail, "cursor" | "messages" | "before" | "files">;
type MessageAttachment = Row<SharedFile> & { value: SharedFile };

const noDraftFiles: File[] = [];
const loadDraftImage = (file: File) => file.slice(0, file.size, imageAttachmentType(file.name));

function approvalLabel(operation: string) {
  switch (operation) {
    case "write_file":
    case "item/fileChange/requestApproval":
      return "Write file";
    case "run_command":
    case "item/commandExecution/requestApproval":
      return "Run local command";
    case "item/permissions/requestApproval":
      return "Agent requests permission";
    default:
      return "Agent requests permission";
  }
}

const migrationDraft = "migration_draft";
const migrationDelivered = "migration_delivered";

function downloadBlob(blob: Blob, name: string) {
  const link = document.createElement("a");
  link.href = URL.createObjectURL(blob);
  link.download = name;
  link.click();
  setTimeout(() => URL.revokeObjectURL(link.href), 1000);
}

function ApprovalCard({ id, approval, hostName, connection, access, act, command }: {
  id: string; approval: Approval; hostName: string; connection?: DeviceConnection; access: ConversationCache;
  act: (fn: () => Promise<unknown>) => void;
  command: BuildCommand;
}) {
  const t = useT();
  const pending = approval.status === "pending" || approval.status === "deferred";
  const [seen, setSeen] = useState(pending);
  const [preview, setPreview] = useState<ApprovalPreview>();
  useEffect(() => { if (pending) setSeen(true); }, [pending]);
  if (access.signal.aborted || (!pending && !seen)) return null;

  const readPreview = (signal: AbortSignal) => connection!.json<ApprovalPreview>("/approvals/" + encodeURIComponent(id), undefined, signal);
  const decide = (decision: "approved" | "rejected" | "deferred") => act(async () => {
    const signal = access.signal;
    try {
      await connection!.json("/commands", command("approval.decide", id, { decision, digest: approval.digest }), signal);
    } catch (error) {
      if (signal.aborted || !(error instanceof SyncError) || !["command_rejected", "execution_context_changed"].includes(error.message)) throw error;
      const current = await readPreview(signal);
      if (current.digest !== approval.digest || !["approved", "rejected", "expired", "cancelled"].includes(current.status)) throw error;
      if (!signal.aborted) setPreview(current);
    }
  });
  const status = pending && preview && preview.status !== "pending" ? preview.status : approval.status;
  const details = preview?.details;
  const filePreview = approval.operation === "write_file";
  const githubIssuePreview = details?.Action === "Create GitHub issue";
  const githubCommentPreview = details?.Action === "Add GitHub issue comment";
  const labels = filePreview ? ["Action", "File path", "Before", "After"] as const
    : githubIssuePreview ? ["Action", "Account", "Repository", "Title", "Body", "Assignees", "Labels", "Milestone"] as const
    : githubCommentPreview ? ["Action", "Account", "Repository", "Issue number", "Body"] as const : undefined;
  const entries: [string, unknown][] = !details ? [] : labels
    ? labels.filter((label) => Object.hasOwn(details, label)).map((label) => [label, details[label]])
    : Object.entries(details).filter(([, value]) => !!value);
  return <ApprovalPanel id={id} deferred={status === "deferred"}>
    <div className="sync-row">
      <span>{t(approvalLabel(approval.operation))}</span>
      {(status === "pending" || status === "deferred") && <button className="secondary" disabled={!connection} onClick={() => act(async () => {
        const signal = access.signal;
        const current = await readPreview(signal);
        if (!signal.aborted && current.digest === approval.digest) setPreview(current);
      })}>{t("Review action")}</button>}
    </div>
    {status !== "pending" && status !== "deferred" && <NotificationResult notification={{ kind: "approval", status }} />}
    {(status === "pending" || status === "deferred") && <>
      {!connection && <p>{t("Connect to {host} to review this approval.", { host: hostName })}</p>}
      {entries.length > 0 && <dl>{entries.map(([label, value]) => {
        const literalText = githubIssuePreview || githubCommentPreview || label === "Body" || label === "HTML source" || label === "File path" || label === "Before" || label === "After";
        const translatedLabel = label === "HTML source" ? label : labels?.find((key) => key === label);
        const heading = translatedLabel ? t(translatedLabel) : label;
        let text = Array.isArray(value) ? value.join(", ") : String(value);
        if (label === "Action" && (value === "Create file" || value === "Replace file" || value === "Create GitHub issue" || value === "Add GitHub issue comment")) text = t(value);
        if ((label === "Before" || label === "After") && value === "") text = t("Empty file");
        return <div key={label}>
          <dt>{heading}</dt>
          <dd style={literalText ? { whiteSpace: "pre-wrap", overflowWrap: "anywhere" } : undefined}>{text}</dd>
        </div>;
      })}</dl>}
      {preview && !preview.canApprove && <p>{t("Review the full operation on the host to approve it.")}</p>}
      <ApprovalActions onDecide={decide} canApprove={preview?.canApprove === true} disabled={!connection} deferred={status === "deferred"} />
    </>}
  </ApprovalPanel>;
}

function RemoteModelPicker({ access, cursor, current, catalogAllowed, ...props }:
  Omit<ComponentProps<typeof ModelPicker>, "host"> & {
    access: ConversationCache; cursor: Detail["cursor"]; current: Connected; catalogAllowed: boolean;
  }) {
  const host = useHostModelCatalog(access, current, cursor, catalogAllowed ? props.bot.engine : undefined);
  return <ModelPicker {...props} host={host} />;
}

export function Conversation({ environment, current, detail, details, draftAttachments, onError, focusMessage, onToggleNav, onRecoverDraft, onSelectConversation }: {
  environment: Environment; current: Connected; detail: Detail; onError: (error: string) => void; focusMessage?: string;
  details: RemoteDetails;
  draftAttachments: DraftAttachments;
  onToggleNav: () => void;
  onRecoverDraft?: (text: string) => void;
  onSelectConversation: (id: string) => void;
}) {
  const locale = useContext(LocaleContext);
  const t = useMemo(() => translator(locale), [locale]);
  const timeFormat = useMemo(() => chatTimeFormat(locale), [locale]);
  const handoffError = useHandoffError();
  const errorText = useErrorT();
  const modelSelectionHint = t("Choose a model available on {device}.", { device: environment.name });
  const hostError = useCallback((message: string) => message === "migration_model_unavailable" ? modelSelectionHint : message, [modelSelectionHint]);
  const [draftState, setDraftState] = useState<RemoteDraft>("");
  const draft = typeof draftState === "string" ? draftState : draftState.text;
  const question = typeof draftState === "string" ? undefined : draftState.answer;
  const edit = typeof draftState === "string" ? undefined : draftState.edit;
  const draftRef = useRef(draft);
  draftRef.current = draft;
  const [chatQuote, setChatQuote] = useState<{ quote: NonNullable<Message["quote"]>; role?: string }>();
  const quote = edit ? edit.quote : chatQuote?.quote;
  const quoteRole = edit ? edit.quoteRole : chatQuote?.role;
  const [queue, setQueue] = useState<Pending[]>([]);
  const [readySignal, setReadySignal] = useState<AbortSignal>();
  const [submitting, setSubmitting] = useState(false);
  const [showMessages, setShowMessages] = useState(false);
  useEffect(() => { startTransition(() => setShowMessages(true)); }, []);
  const composerActionPending = useRef(false);
  const [older, setOlder] = useState<Row<Message>[]>([]);
  const [olderFiles, setOlderFiles] = useState<Row<SharedFile>[]>([]);
  const [selectedMessage, setSelectedMessage] = useState(focusMessage);
  const [filePreview, setFilePreview] = useState<{ row: MessageAttachment; signal: AbortSignal; result?: FilePreview<SharedFile> }>();
  const currentPreview = filePreview?.signal.aborted ? undefined : filePreview;
  const [focusedHistory, setFocusedHistory] = useState<HistoryPage & { message: string }>();
  const timeline = useRef<HTMLElement>(null);
  const earlier = useRef<HTMLDivElement>(null);
  const historyRequest = useRef<AbortSignal | undefined>(undefined);
  const historyAnchor = useRef<{ element: Element; top: number } | undefined>(undefined);
  const [historyError, setHistoryError] = useState(false);
  const compose = useRef<HTMLDivElement>(null);
  const editor = useRef<MentionInputHandle>(null);
  const upload = useRef<HTMLInputElement>(null);
  const composerForm = useRef<HTMLFormElement>(null);
  const composerMenu = useRef<HTMLDivElement>(null);
  const composerMenuId = useId();
  const [before, setBefore] = useState<string>();
  const [bioRevision, setBioRevision] = useState<number>();
  const [selectedHandoff, setSelectedHandoff] = useState("");
  const [reviewedHandoff, setReviewedHandoff] = useState("");
  const [handoffWorkspaces, setHandoffWorkspaces] = useState<{
    id: string;
    options: { workspaceRef: string; workspaceLabel: string; default?: boolean }[];
    executionRevision: number;
    selected: string;
  }>();
  const selectedWorkspaces = handoffWorkspaces?.id === selectedHandoff && selectedHandoff ? handoffWorkspaces : undefined;
  const sendWorkspaceRef = selectedWorkspaces?.selected ?? detail.workspaceRef;
  const sendExecutionRevision = selectedWorkspaces?.executionRevision ?? detail.executionRevision;
  const [handoffAttempts, setHandoffAttempts] = useState<Command[]>([]);
  const [startedHandoff, setStartedHandoff] = useState<{ id: string; messageId?: string; signal: AbortSignal }>();
  const attachmentScope = edit ? `${detail.cursor.scope}/edit/${edit.messageId}` : detail.cursor.scope;
  const draftFiles = useSyncExternalStore(draftAttachments.subscribe, () => draftAttachments.read(attachmentScope));
  const attachments = question ? noDraftFiles : draftFiles;
  const existingFiles = edit?.files ?? [];
  const hasFiles = !!(attachments.length || existingFiles.length);
  const draftGallery = attachments.map((source) => ({ source, name: source.name }));
  const setAttachments = (files: File[]) => draftAttachments.write(attachmentScope, files.slice(0, 10 - existingFiles.length));
  const [onlineSendAttempt, setOnlineSendAttempt] = useState<{
    signal: AbortSignal;
    command: Command;
    files: { file: File; uploadId: string }[];
    attempted: boolean;
    preserveDraft?: boolean;
  }>();
  const outbox = "outbox/" + detail.cursor.scope;
  const attachmentStage = (id: string) => queuedFiles(detail.cursor.scope, id);
  const draftKey = "draft/" + detail.cursor.scope;
  const handoffKey = handoffAttemptsKey(detail.cursor.scope);
  const access = useConversationCache(environment, detail.cursor.scope, detail.cursor.dataEpoch, detail.cursor.authorizationVersion);
  const updateDraft = useCallback((value: RemoteDraft) => {
    const signal = access.signal;
    if (signal.aborted) return;
    setDraftState(value);
    void access.saveDraft(value).catch((error) => { if (!signal.aborted) onError(actionError(error)); });
  }, [access, onError]);
  const setQuote = useCallback((quote?: Message["quote"], role?: string) => {
    if (edit) updateDraft({ text: draftRef.current, edit: { ...edit, quote, quoteRole: role } });
    else setChatQuote(quote && { quote, role });
  }, [edit, updateDraft]);
  const activeSend = onlineSendAttempt?.signal === access.signal ? onlineSendAttempt : undefined;
  const checkingSend = activeSend?.attempted === true;
  const ready = readySignal === access.signal && !readySignal.aborted;
  const migrationReady = ready && !submitting && !checkingSend && !edit && !question && !selectedHandoff;
  useMigrationDraft(environment.id + "/" + detail.cursor.scope, migrationReady, () => migrationReady ? draft : undefined, (text) => {
    updateDraft(mergeMigrationDraft(draft, text));
  });
  const currentHandoff = (item: Command) => item.expectedDataEpoch === detail.cursor.dataEpoch;
  const handoffAttempt = ready ? handoffAttempts.find(currentHandoff) : undefined;
  const olderHandoffs = ready ? handoffAttempts.filter((item) => !currentHandoff(item)) : [];
  const needsHostReview = (id: string) => olderHandoffs.some(({ payload }) => payload.handoffId === id);
  const composerLocked = !ready || submitting || !!handoffAttempt || checkingSend;
  const recentHandoff = startedHandoff?.signal === access.signal ? startedHandoff : undefined;
  const selectedCopy = detail.handoffs?.find((item) => item.id === selectedHandoff)?.value;
  const recoveryReviewId = selectedCopy?.recoveryReviewId;
  const reviewAccepted = !recoveryReviewId || reviewedHandoff === `${selectedHandoff}/${recoveryReviewId}`;
  const canUseSelectedHandoff = !selectedHandoff || (recentHandoff?.id !== selectedHandoff &&
    !!selectedCopy && !selectedCopy.started && (!needsHostReview(selectedHandoff) || !!recoveryReviewId) && reviewAccepted);
  useEffect(() => {
    const signal = access.signal;
    setChatQuote(undefined);
    setReadySignal(undefined);
    setOnlineSendAttempt(undefined);
    setOlder([]);
    setOlderFiles([]);
    setBefore(undefined);
    setHistoryError(false);
    void Promise.all([
      access.entry<RemoteDraft>(draftKey), access.entry<Pending[]>(outbox), access.entry<Command | Command[]>(handoffKey),
    ]).then(([record, items, saved]) => {
      if (!signal.aborted) {
        const attempts = savedHandoffAttempts(saved);
        const attempt = attempts.find((item) => item.expectedDataEpoch === detail.cursor.dataEpoch);
        if (record !== undefined && typeof record !== "string" && (!record || typeof record.text !== "string" || !!record.answer === !!record.edit)) {
          throw Error("storage_unavailable");
        }
        const sentByHandoff = typeof record === "string" && !attempt && attempts.some(({ payload }) => payload.text === record);
        setDraftState(sentByHandoff ? "" : record ?? "");
        setQueue(items ?? []);
        setHandoffAttempts(attempts);
        setSelectedHandoff(attempt ? String(attempt.payload.handoffId) : "");
        setReviewedHandoff("");
        setHandoffWorkspaces(undefined);
        setReadySignal(signal);
      }
    }).catch((err) => { if (!signal.aborted) onError(actionError(err)); });
  }, [access, detail.cursor.dataEpoch, draftKey, handoffKey, outbox, onError]);
  useEffect(() => {
    const signal = access.signal;
    let latest = 0;
    const refresh = (event: Event) => {
      if ((event as CustomEvent<OutboxChange>).detail?.partition !== connectionKey(environment)) return;
      const sequence = ++latest;
      void access.entry<Pending[]>(outbox).then((items) => {
        if (!signal.aborted && latest === sequence) setQueue(items ?? []);
      }).catch((error) => { if (!signal.aborted) onError(actionError(error)); });
    };
    window.addEventListener("yobo:device-outbox", refresh);
    return () => { latest++; window.removeEventListener("yobo:device-outbox", refresh); };
  }, [access, environment, onError, outbox]);
  const storeQueue = async (pending: Pending[], options?: {
    consumeDraft?: string; addedCommandId?: string;
  }) => {
    const consumeDraft = options?.consumeDraft;
    let saved = pending;
    try {
      if (!await access.entry(outbox, pending, consumeDraft === undefined ? undefined : { name: draftKey, text: consumeDraft })) throw new SyncError(403, "access_revoked");
    } catch (error) {
      if (!options?.addedCommandId || !environment.native || !(error instanceof TypeError)) throw error;
      // A lost response can follow a committed native cache transaction.
      const recovered = await access.entry<Pending[]>(outbox).catch(() => undefined);
      if (!recovered?.some(({ command }) => command.commandId === options.addedCommandId)) throw error;
      saved = recovered;
    }
    if (!saved.length) await updateOutboxIndex(environment, detail.cursor.scope, false, access.signal, access);
    if (!access.signal.aborted) setQueue(saved);
    outboxChanged(environment);
  };
  const releaseQueuedFiles = (item: Pending) => {
    if (item.attachments?.length)
      void access.clear(attachmentStage(item.command.commandId)).catch((error) => onError(actionError(error)));
  };
  const act = useCallback((fn: () => Promise<unknown>) => { onError(""); void fn().catch((err) => onError(hostError(actionError(err)))); }, [onError, hostError]);
  const actInComposer = useCallback((fn: () => Promise<unknown>) => {
    if (composerActionPending.current) return;
    composerActionPending.current = true;
    setSubmitting(true);
    act(async () => {
      try {
        await fn();
      } finally {
        composerActionPending.current = false;
        setSubmitting(false);
      }
    });
  }, [act]);
  const command = useMemo(() => commandBuilder(environment.id, detail.cursor.dataEpoch), [environment.id, detail.cursor.dataEpoch]);
  const chooseHandoffWorkspace = async (id: string) => {
    if (!connection) return;
    const signal = access.signal;
    const result = await connection.json<Pick<NonNullable<typeof handoffWorkspaces>, "options" | "executionRevision">>(
      `/handoffs/${encodeURIComponent(id)}/workspaces`, undefined, signal,
    );
    signal.throwIfAborted();
    setHandoffWorkspaces({ ...result, id, selected: result.options[0]?.workspaceRef ?? "" });
  };
  const updateHandoffAttempts = async (change: (previous: Command[]) => Command[]) => {
    const signal = access.signal;
    const update = async () => {
      const previous = environment.trusted ? savedHandoffAttempts(await access.entry<Command | Command[]>(handoffKey)) : handoffAttempts;
      const next = change(previous);
      if (environment.trusted && next !== previous) {
        if (!next.length) await access.clear(handoffKey);
        else if (!await access.entry(handoffKey, next)) throw new SyncError(403, "access_revoked");
      }
      signal.throwIfAborted();
      setHandoffAttempts(next);
      return next;
    };
    return environment.trusted ? lockOutbox(environment, handoffKey, signal, update) : update();
  };
  const startHandoff = async (id: string) => {
    const connection = current.connection;
    if (!connection || (!handoffAttempt && !draft.trim())) return;
    const signal = access.signal;
    signal.throwIfAborted();
    if (!handoffAttempt && !canUseSelectedHandoff) return;
    const envelope = handoffAttempt ?? command("handoff.start", detail.cursor.scope, {
      handoffId: id, text: draft, workspaceRef: sendWorkspaceRef, executionRevision: sendExecutionRevision,
      ...(recoveryReviewId ? { reviewedRecoveryId: recoveryReviewId } : {}),
    });
    const uncertain = (error: unknown) => error instanceof TypeError || error instanceof SyntaxError ||
      (error instanceof SyncError && (error.status === 408 || error.status === 429 ||
        error.status >= 500 && error.message !== "reference_unavailable"));
    const markStarted = (receipt: Pick<Receipt, "conversationId" | "messageId"> | undefined) => {
      const messageId = receipt?.conversationId === detail.cursor.scope && typeof receipt.messageId === "string"
        ? receipt.messageId : undefined;
      setStartedHandoff({ id, messageId, signal });
    };
    if (!handoffAttempt) {
      const attempts = await updateHandoffAttempts((previous) => previous.some(currentHandoff) ? previous : [...previous, envelope]);
      const existing = attempts.find(currentHandoff);
      if (existing && existing.commandId !== envelope.commandId) {
        setSelectedHandoff(String(existing.payload.handoffId));
        return;
      }
    }
    const removeAttempt = () => updateHandoffAttempts((previous) => previous.filter(({ commandId }) => commandId !== envelope.commandId));
    let lookingUpReceipt = false;
    const reconcile = () => {
      lookingUpReceipt = true;
      return sendQueued(connection, { command: envelope, attempted: true }, signal, {
        beforeRetry: async () => { lookingUpReceipt = false; },
      });
    };
    let receipt: Receipt;
    try {
      receipt = await (handoffAttempt ? reconcile() : connection.json<Receipt>("/commands", envelope, signal).catch((error) => {
        signal.throwIfAborted();
        if (!uncertain(error)) throw error;
        return reconcile();
      }));
      signal.throwIfAborted();
      if (receipt.commandId !== envelope.commandId) throw new SyncError(502, "connection_failed");
    } catch (error) {
      signal.throwIfAborted();
      if (error instanceof SyncError && ["data_epoch_changed", "device_reapproval_required"].includes(error.message)) {
        retryEnvironment(environment);
        throw Error(t("The original result needs review on the host."));
      }
      if (!lookingUpReceipt && error instanceof SyncError && !uncertain(error)) {
        await removeAttempt();
        signal.throwIfAborted();
        if (error.status === 409) setHandoffWorkspaces(undefined);
        if (error.message === "handoff_already_started") {
          markStarted(error.receipt);
          setSelectedHandoff("");
          return;
        }
      }
      throw Error(handoffError(error));
    }
    if (await access.entry<RemoteDraft>(draftKey) === envelope.payload.text) await access.entry(draftKey, "");
    await removeAttempt();
    signal.throwIfAborted();
    if (draftState === envelope.payload.text) setDraftState("");
    setSelectedHandoff("");
    markStarted(receipt);
  };
  const finishDraft = useCallback(async (queued: boolean) => {
    const signal = access.signal;
    signal.throwIfAborted();
    const previous = edit?.previous;
    // An ordinary queued message already consumed its draft in the outbox
    // transaction. Finishing an edit restores the chat it temporarily covered.
    if (!queued) await access.saveDraft(previous?.text ?? "");
    signal.throwIfAborted();
    setChatQuote(previous?.quote && { quote: previous.quote, role: previous.quoteRole });
    setDraftState(previous?.text ?? "");
    draftAttachments.consume(attachmentScope, attachments);
    setSelectedHandoff("");
  }, [access, edit, attachments, attachmentScope, draftAttachments]);
  const submitOnlineSend = useCallback(async (connection: DeviceConnection, attempt: NonNullable<typeof onlineSendAttempt>) => {
    const signal = attempt.signal;
    if (!attempt.attempted && attempt.files.length) {
      if (attempt.command.type !== "message.send") throw new SyncError(400, "invalid_request");
      const ids = [...(attempt.command.payload.files ?? [])];
      for (const { file, uploadId } of attempt.files) ids.push((await connection.upload(file, attempt.command, uploadId, signal)).fileId);
      attempt = { ...attempt, command: { ...attempt.command, payload: { ...attempt.command.payload, files: ids } } };
    }
    signal.throwIfAborted();
    setOnlineSendAttempt({ ...attempt, attempted: true });
    let lookingUpReceipt = attempt.attempted;
    try {
      const receipt = await sendQueued(connection, attempt, signal, {
        conversationMessage: attempt.command.type === "message.send" && !attempt.command.payload.editMessageId && !attempt.command.payload.questionId,
        beforeRetry: async () => { lookingUpReceipt = false; },
      });
      if (receipt.commandId !== attempt.command.commandId) throw new SyncError(502, "connection_failed");
    } catch (error) {
      signal.throwIfAborted();
      if (!lookingUpReceipt && error instanceof SyncError && error.status < 500 && error.status !== 408 && error.status !== 429 &&
          error.message !== "data_epoch_changed") setOnlineSendAttempt(undefined);
      throw error;
    }
    signal.throwIfAborted();
    if (!attempt.preserveDraft) await finishDraft(false);
    else if (question?.id === attempt.command.payload.questionId && !draftRef.current) updateDraft("");
    setOnlineSendAttempt(undefined);
  }, [finishDraft, question, updateDraft]);
  const send = async () => {
    const signal = access.signal;
    signal.throwIfAborted();
    const connection = current.connection;
    if (!connection) throw Error("Connect to the host to send this request.");
    if (activeSend?.attempted) {
      await submitOnlineSend(connection, activeSend);
      return;
    }
    const text = draft;
    if (!text.trim() && !hasFiles) return;
    let editRevision = edit?.executionRevision;
    if (edit && !sameScope(edit.scope, detail.cursor)) throw new SyncError(409, "command_conflict");
    if (edit?.refreshAfterHarnessMismatch) {
      const fresh = await connection.json<Detail>(`/conversations/${encodeURIComponent(detail.cursor.scope)}`, undefined, signal);
      signal.throwIfAborted();
      if (!sameScope(fresh.cursor, edit.scope) ||
          !fresh.permissions.includes("send") || fresh.channel || fresh.workspaceRef !== edit.workspaceRef ||
          fresh.editBase?.messageId !== edit.messageId || fresh.editBase.messageVersion !== edit.messageVersion ||
          fresh.editBase.tailVersion !== edit.tailVersion) {
        throw new SyncError(409, "command_conflict");
      }
      editRevision = fresh.executionRevision;
      updateDraft({ text, edit: { ...edit, executionRevision: fresh.executionRevision, refreshAfterHarnessMismatch: false } });
    }
    const canQueue = environment.trusted && typeof draftState === "string";
    const envelope = question ? answerCommand(command, detail, !!environment.native, question, text)
      : edit ? command("message.send", detail.cursor.scope, { text, workspaceRef: edit.workspaceRef, executionRevision: editRevision ?? edit.executionRevision,
        editMessageId: edit.messageId, messageVersion: edit.messageVersion, tailVersion: edit.tailVersion,
        ...(existingFiles.length ? { files: existingFiles.map(file => file.id) } : {}), ...(quote ? { quote } : {}) })
      : command("message.send", detail.cursor.scope, { text, workspaceRef: detail.workspaceRef, ...(quote ? { quote } : {}) });
    if (attachments.some((file) => file.size > 20 * (1 << 20))) throw Error("An attachment is larger than 20 MiB.");
    if (canQueue) {
      const pending: Pending = { command: envelope };
      const stage = attachmentStage(envelope.commandId);
      try {
        for (const file of attachments) {
          const uploadId = randomID();
          const bytes = new Uint8Array(await file.arrayBuffer());
          const checksum = await sha256(bytes);
          if (!await access.entry(stage + uploadId, bytes))
            throw Error("The device no longer has permission to queue attachments.");
          (pending.attachments ??= []).push({ uploadId, name: file.name, size: file.size, checksum });
        }
        await lockOutbox(environment, detail.cursor.scope, signal, async () => {
          await updateOutboxIndex(environment, detail.cursor.scope, true, signal, access);
          const current = await access.entry<Pending[]>(outbox) ?? [];
          await storeQueue([...current, pending], { consumeDraft: text, addedCommandId: envelope.commandId });
        });
      } catch (error) {
        if (!environment.native || !(error instanceof TypeError)) await access.clear(stage).catch(() => {});
        throw error;
      }
      await finishDraft(true);
    } else {
      let attempt = activeSend;
      if (!attempt || attempt.command.type !== envelope.type || attempt.command.target !== envelope.target ||
          JSON.stringify(attempt.command.payload) !== JSON.stringify(envelope.payload) ||
          attempt.files.length !== attachments.length || attempt.files.some(({ file }, index) => file !== attachments[index])) {
        attempt = { signal, command: envelope, files: attachments.map((file) => ({ file, uploadId: randomID() })), attempted: false };
        setOnlineSendAttempt(attempt);
      }
      await submitOnlineSend(connection, attempt);
    }
  };
  const beginEdit = useCallback(async (row: Row<Message>) => {
    const signal = access.signal;
    if (edit) return;
    const result = await readEditableMessage(current.connection!, detail.cursor, row, signal);
    signal.throwIfAborted();
    if (!result) throw Error(t("The conversation changed. Open the latest message to edit it."));
    setSelectedHandoff("");
    updateDraft({ ...result, edit: { ...result.edit, previous: { text: draftRef.current, quote, quoteRole } } });
    editor.current?.focus();
  }, [access, current.connection, detail.cursor, edit, quote, quoteRole, updateDraft, t]);
  const readAttachment = useCallback(async (row: MessageAttachment, signal: AbortSignal) => {
    const stored = await access.entry<Uint8Array<ArrayBuffer>>("file/" + row.id + "/" + row.value.checksum);
    signal.throwIfAborted();
    const bytes = stored ?? await current.connection?.file(row.id, row.value, signal, { conversation: detail.cursor.scope });
    signal.throwIfAborted();
    if (!bytes) throw Error(t("This file is not saved on this device."));
    return bytes;
  }, [access, current.connection, detail.cursor.scope, t]);
  const loadSharedImage = useCallback(async (row: MessageAttachment, previewSignal: AbortSignal) => {
    const bytes = await readAttachment(row, AbortSignal.any([previewSignal, access.signal]));
    return new Blob([bytes], { type: imageAttachmentType(row.value.name) });
  }, [readAttachment, access]);
  const download = useCallback(async (row: MessageAttachment) => {
    const signal = access.signal;
    const bytes = await readAttachment(row, signal).catch((error) => {
      if (!signal.aborted) throw error;
    });
    if (signal.aborted || !bytes) return;
    downloadBlob(new Blob([bytes], { type: "application/octet-stream" }), row.value.name);
  }, [access, readAttachment]);
  const downloadAttachment = useCallback((row: MessageAttachment) => act(() => download(row)), [act, download]);
  const previewAttachment = useCallback(async (row: MessageAttachment) => {
    const signal = access.signal;
    setFilePreview({ row, signal });
    if (!details.open) details.toggle();
    const unavailable = "Text preview is unavailable for this file.";
    let result: FilePreview<SharedFile>;
    try {
      if (row.value.size > 128 * 1024) throw Error(unavailable);
      const bytes = await readAttachment(row, signal);
      if (bytes.includes(0)) throw Error(unavailable);
      result = { file: row.value, text: new TextDecoder().decode(bytes), before: "" };
    } catch (error) {
      if (signal.aborted) return;
      result = { file: row.value, error: actionError(error) };
    }
    setFilePreview((current) => current?.row === row && current.signal === signal ? { row, signal, result } : current);
  }, [access, details.open, details.toggle, readAttachment]);
  const removeQueued = async (id: string, restoreDraft = false) => lockOutbox(environment, detail.cursor.scope, access.signal, async () => {
    const signal = access.signal;
    const scope = detail.cursor.scope;
    const currentQueue = await access.entry<Pending[]>(outbox) ?? [];
    const item = currentQueue.find((entry) => entry.command.commandId === id);
    if (!item || (restoreDraft ? !onRecoverDraft || item.blocked === migrationDelivered || !String(item.command.payload.text ?? "").trim() : !item.blocked)) return;
    signal.throwIfAborted();
    const conn = current.connection;
    if (item.command.expectedDataEpoch !== detail.cursor.dataEpoch || (!conn && item.attempted))
      throw Error(t("The original result needs review on the host."));
    const remove = async () => {
      await storeQueue(currentQueue.filter((entry) => entry !== item));
      releaseQueuedFiles(item);
    };
    // Stop delivery before cancelling. If the reply is lost or the app closes,
    // the old command and its text must still be available for reconciliation.
    const keepCopy = (attempted: boolean, blocked = migrationDraft) => storeQueue(currentQueue.map((entry) =>
      entry === item ? { ...entry, attempted, blocked } : entry));
    if (restoreDraft && item.blocked !== migrationDraft) await keepCopy(!!item.attempted);
    if (item.attempted && conn) {
      await conn.json("/commands", command("command.cancel", scope, { commandId: id }), signal);
      const previous = await conn.json<Receipt>(`/commands/${id}?expectedDataEpoch=${item.command.expectedDataEpoch}`, undefined, signal);
      if (previous.commandId !== id || (previous.conversationId && previous.conversationId !== scope))
        throw new SyncError(502, "connection_failed");
      if (!previous.cancelled) return restoreDraft && item.attachments?.length ? keepCopy(false, migrationDelivered) : remove();
      if (restoreDraft) await keepCopy(false);
    }
    if (!restoreDraft) return remove();
    signal.throwIfAborted();
    onRecoverDraft?.(String(item.command.payload.text ?? ""));
  });
  const latestRows = useMemo(() => mergeRows(detail.messages, detail.savedAt ? [] : older.filter((row) => !(detail.removedMessages ?? []).includes(row.id))),
    [detail.messages, detail.savedAt, older, detail.removedMessages]);
  useEffect(() => setSelectedMessage(focusMessage), [focusMessage]);
  const present = !!selectedMessage && latestRows.some((row) => row.id === selectedMessage);
  const connection = current.connection;
  const { scope, dataEpoch, authorizationVersion } = detail.cursor;
  const online = !!connection;
  const botId = detail.botId ?? detail.messages.find((row) => row.botId)?.botId;
  const bot = current.shell?.bots.find((row) => row.id === botId) ??
    current.shell?.bots.find((row) => row.value?.conversationId === scope);
  const identity = useMemo(() => ({ id: bot?.id ?? scope, name: bot?.value?.name ?? t("Conversation"), color: bot?.value?.color,
    avatar: bot?.value?.avatar, engine: bot?.value?.engine, role: bot?.value?.role }), [bot, scope, t]);
  const dingTalkConversations = detail.dingTalkConversations ?? [];
  const scrollKey = `remote/${connectionKey(environment)}/${dataEpoch}/${authorizationVersion}/${scope}`;
  const history = useChatHistory({
    bot: identity, conversation: scope, offline: !online, onToggleNav, onError,
    navigationKey: `${scrollKey}/${focusMessage ?? ""}`, onOpen: () => { if (details.open) details.toggle(); },
    remote: connection && { connection, cursor: detail.cursor, signal: access.signal },
    onChannelHistory: dingTalkConversations.length ? () => onSelectConversation(dingTalkConversations[0].id) : undefined,
    tasks: environment.native && !detail.channel ? (detail.routines ?? []).flatMap(({ id, value }) => value ? [{ ...value, id }] : []) : [],
    latest: detail.runs?.at(-1)?.id,
  });
  useEffect(() => {
    if (!selectedMessage || present || !connection) return;
    const controller = new AbortController();
    void connection.json<HistoryPage>(
      `/conversations/${scope}/history?at=${encodeURIComponent(selectedMessage)}`, undefined, controller.signal,
    ).then((page) => {
      if (!controller.signal.aborted) setFocusedHistory({ ...page, message: selectedMessage });
    }).catch((error) => { if (!controller.signal.aborted) onError(actionError(error)); });
    return () => controller.abort();
  }, [selectedMessage, present, connection, scope, dataEpoch, authorizationVersion, onError]);
  const openingSearchResult = !present && focusedHistory && focusedHistory.message === selectedMessage && sameScope(focusedHistory.cursor, detail.cursor) &&
    !(detail.removedMessages ?? []).includes(selectedMessage ?? "");
  const rows = openingSearchResult ? focusedHistory.messages : latestRows;
  const filesById = useMemo(() => new Map(mergeRows(
    openingSearchResult ? focusedHistory.files ?? [] : olderFiles, detail.files ?? [],
  ).flatMap((row) => {
    if (!row.value) return [];
    const version = `${row.id}/${row.value.checksum}`;
    return [[row.id, { name: row.value.name, workspacePath: row.value.workspacePath, source: { ...row, value: row.value }, version }] as const];
  })),
  [openingSearchResult, focusedHistory?.files, olderFiles, detail.files]);
  const hasEarlier = !history.view && showMessages && !openingSearchResult && !detail.savedAt && !!(before ?? detail.before);
  const loadEarlier = useCallback(async () => {
    const signal = access.signal;
    const token = before ?? detail.before;
    if (!connection || !token || historyRequest.current === signal) return;
    historyRequest.current = signal;
    setHistoryError(false);
    const path = `/conversations/${encodeURIComponent(scope)}/history`;
    const load = (token: string) => connection.json<HistoryPage>(`${path}?before=${encodeURIComponent(token)}`, undefined, signal);
    try {
      let reset = false;
      const page = await load(token).catch((error) => {
        if (!(error instanceof SyncError) || error.status !== 410 || error.message !== "snapshot_expired" || before === undefined) throw error;
        reset = true;
        return load(detail.before);
      });
      if (signal.aborted) return;
      if (page.cursor.environmentId !== environment.id || page.cursor.scope !== scope ||
          page.cursor.dataEpoch !== dataEpoch || page.cursor.authorizationVersion !== authorizationVersion) {
        setHistoryError(true);
        return;
      }
      const element = timeline.current?.querySelector("[data-message-id]");
      if (element) historyAnchor.current = { element, top: element.getBoundingClientRect().top };
      setOlder((previous) => mergeRows(reset ? [] : previous, page.messages));
      setOlderFiles((previous) => mergeRows(reset ? [] : previous, page.files ?? []));
      setBefore(page.before);
    } catch {
      if (!signal.aborted) setHistoryError(true);
    } finally {
      if (historyRequest.current === signal) historyRequest.current = undefined;
    }
  }, [access, before, connection, detail.before, environment.id, scope, dataEpoch, authorizationVersion]);
  useLayoutEffect(() => {
    const anchor = historyAnchor.current;
    historyAnchor.current = undefined;
    if (anchor?.element.isConnected && timeline.current) {
      timeline.current.scrollTop += anchor.element.getBoundingClientRect().top - anchor.top;
    }
  }, [older]);
  useEffect(() => {
    if (!connection || !hasEarlier || historyError || !earlier.current || !timeline.current) return;
    const observer = new IntersectionObserver(([entry]) => { if (entry.isIntersecting) void loadEarlier(); },
      { root: timeline.current });
    observer.observe(earlier.current);
    return () => observer.disconnect();
  }, [connection, hasEarlier, historyError, loadEarlier]);
  const markRead = useCallback((messageIds: string[]) =>
    connection!.json("/commands", command("messages.read", scope, { messageIds }), access.signal),
  [connection, command, scope, access]);
  const visibleCommands = useMemo(() => new Set(rows.map((row) => row.commandId)), [rows]);
  useEffect(() => {
    if (!showMessages || !selectedMessage || (!present && !openingSearchResult)) return;
    timeline.current?.querySelector(`[data-message-id="${CSS.escape(selectedMessage)}"]`)?.scrollIntoView({ block: "center" });
  }, [selectedMessage, present, openingSearchResult, showMessages]);
  const quoteSource = useCallback((messageId?: string, sourceRole?: string) =>
    quoteSourceName(sourceRole ?? (messageId && rows.find(({ id }) => id === messageId)?.value?.role), t("Me"), identity.name), [rows, t, identity.name]);
  const model = detail.botConfig ?? bot?.value;
  const mainConversation = bot?.value?.conversationId;
  const channelIcon = <AppIcon app="dingtalk_bot" size={16} />;
  const multiline = useComposerMultiline(history.view ? null : compose, draft, false);
  const live = useMemo(() => {
    const visible = (current.live ?? []).filter((run) => (!detail.view?.progress || detail.view.progress[run.runId]) && !rows.some((row) => row.id === run.position.id));
    const runIds = new Set(visible.map((run) => run.runId));
    const userRunIds = new Set(rows.flatMap(({ value }) => value?.role === "user" ? [value.runId] : []));
    return visible.map((run) => {
      const phase = detail.runs?.find((row) => row.id === run.runId)?.value?.phase;
      const presentation = detail.view?.progress?.[run.runId];
      const worker = presentation ? !!presentation.worker : isWorkerRun({ ...run, phase });
      const text = (worker && !detail.channel) || (presentation && presentation.status !== "running") ? "" : run.text.trim();
      const children = visible.filter((child) => child.parentId === run.runId);
      const running = children.filter((child) => child.status === "running");
      const steps = detail.channel ? [...running.flatMap((child) => child.steps ?? []), ...(run.steps ?? [])] : worker ? undefined : run.steps;
      const status = presentation?.status ?? legacyReplyStatus(run.status, children);
      const cue = replyProgress({ status, phase: worker ? "worker" : phase, text, steps,
        childWorking: presentation ? !!presentation.childWorking : running.length > 0 });
      const nested = presentation ? !!presentation.nested : !!run.parentId && runIds.has(run.parentId) && !userRunIds.has(run.runId);
      return { ...run, worker, streaming: !!text, cue, nested };
    });
  }, [current.live, rows, detail.runs, detail.channel, detail.view]);
  const pendingMessage = latestRows.at(-1)?.value;
  const progressId = detail.view?.progressRunId;
  const projected = progressId && detail.view?.progress?.[progressId];
  const waitingForSnapshot = current.live === undefined && !selectedMessage;
  const projectedCue = waitingForSnapshot && online && current.conversation === scope && projected
    ? replyProgress({ status: projected.status, childWorking: projected.childWorking, text: "",
      phase: projected.worker ? "worker" : detail.runs?.find((row) => row.id === progressId)?.value?.phase })
    : undefined;
  const awaitingLive = waitingForSnapshot && (detail.view ? !!projected : pendingMessage?.role === "user" &&
    detail.runs?.some(({ id, value }) => id === pendingMessage.runId && value && isActive(value)));
  const connectionStatus = online ? "Connecting" : current.status;
  const connectionCue = awaitingLive && (connectionStatus === "Connecting" || connectionStatus === "Offline" ||
    connectionStatus === "Reconnecting" || connectionStatus === "Resynchronizing") ? connectionStatus : undefined;
  const conversationBot = bot?.value;
  const migration = conversationBot?.migration;
  const migrationLocked = !!migration && migration.owner.phase !== "active";
  const canConfigure = detail.permissions.includes("configure");
  const canLoadHostModels = online && !migrationLocked && canConfigure;
  const canWrite = detail.permissions.includes("send") && !detail.channel && !migrationLocked && !onRecoverDraft;
  const botConfig = detail.botConfig;
  const editIdentity = online && !migrationLocked && !onRecoverDraft && botConfig?.editIdentity && !!botId;
  const editBio = canConfigure && !migrationLocked && !onRecoverDraft && !!botId;
  const executionRevision = botConfig?.revisions.execution;
  const updateIdentity = async (fields: Command<"bot.identity.patch">["payload"]) => {
    await connection!.json("/commands", command("bot.identity.patch", botId!, fields), access.signal);
  };
  const canAttach = (online || environment.trusted) && detail.permissions.includes("files") && !question && !selectedHandoff;
  const retrying = !!handoffAttempt || checkingSend;
  const canSend = online && ready && !submitting && (retrying ||
    (!!draft.trim() || hasFiles) && canUseSelectedHandoff && !!sendWorkspaceRef && !!sendExecutionRevision &&
      !conversationBot?.modelNeedsSelection && !detail.executionPaused);
  const active = current.live ?? [];
  const actions = useMemo(() => conversationActions(detail.view, live, run => run.runId, {
    id: rows.findLast(row => row.value?.role === "user")?.id,
    runId: latestRows.findLast(row => row.value?.role === "user")?.value?.runId,
  }, canWrite, true), [detail.view, live, rows, latestRows, canWrite]);
  const progressRun = actions.progress;
  const legacyTarget = active.length === 1 ? actions.legacyStop : undefined;
  const stopAttempt = useRef<Command | undefined>(undefined);
  const stopConversation = async () => {
    if (!connection) return;
    if (legacyTarget) return connection.json("/commands", command("run.stop", legacyTarget.runId, { attemptEpoch: legacyTarget.attemptEpoch ?? "" }));
    const version = actions.stopVersion;
    if (!version) return;
    const prior = stopAttempt.current;
    const reuse = prior?.payload.version === version && prior.target === scope && prior.environmentId === environment.id &&
      prior.expectedDataEpoch === detail.cursor.dataEpoch;
    const envelope = reuse ? prior : command("conversation.stop", scope, { version });
    stopAttempt.current = envelope;
    await sendQueued(connection, { command: envelope, attempted: reuse }, access.signal);
  };
  const renderLiveFeedback = useCallback((run: (typeof live)[number]) =>
    !run.nested && (detail.channel || run === progressRun) && (!run.streaming || run.cue.action !== "Replying") &&
      <div key={run.runId} className="execution"><ReplyFeedback bot={identity} cue={run.cue} /></div>, [detail.channel, identity, progressRun]);
  const renderLive = useCallback((run: (typeof live)[number]) => <Fragment key={run.runId}>
    {!canWrite && renderLiveFeedback(run)}
    {run.streaming && <StreamingReply bot={identity} text={run.text} externalMedia={false} onCopyError={() => onError("Copy failed. Please try again.")} />}
  </Fragment>, [canWrite, renderLiveFeedback, identity, onError]);
  const connectionFeedback = connectionCue && <div className="execution"><ReplyFeedback bot={identity}
    cue={projectedCue ?? { activity: "waiting", action: connectionCue, context: "", milestone: "", previous: undefined }} /></div>;
  const beginAnswer = useCallback(async (row: Row<Message>) => {
    const answer = selectRemoteAnswer(detail.cursor, row);
    if (!row.value?.question?.presentedAt) {
      await connection!.json("/commands", command("question.select", answer.id, {}), access.signal);
      access.signal.throwIfAborted();
    }
    setSelectedHandoff("");
    setChatQuote(undefined);
    updateDraft({ text: draftRef.current, answer });
    requestAnimationFrame(() => editor.current?.focus());
  }, [connection, command, access, detail.cursor, updateDraft]);
  const quickAnswer = useCallback(async (row: Row<Message>, text: string) => {
    const outgoing = answerCommand(command, detail, !!environment.native, selectRemoteAnswer(detail.cursor, row), text);
    await submitOnlineSend(connection!, { signal: access.signal, command: outgoing, files: [], attempted: false, preserveDraft: true });
  }, [access, command, connection, detail, environment.native, submitOnlineSend]);
  const terminalStatus = useMemo(() => {
    const terminalRuns = new Map(detail.runs?.flatMap(({ id, value }) => value && value.status !== "completed" && !isActive(value)
      ? [[id, value.status] as const] : []));
    const byMessage = new Map<string, string>();
    for (const { id, value } of rows.toReversed()) {
      if (value?.role !== "user") continue;
      const status = terminalRuns.get(value.runId);
      if (status) byMessage.set(id, status);
      terminalRuns.delete(value.runId);
    }
    return byMessage;
  }, [detail.runs, rows]);
  const renderedMessages = useMemo(() => {
    if (!showMessages) return [];
    return rows.flatMap((row, index) => {
      const value = row.value;
      if (!value) return [];
      const created = value.created ?? "";
      const canAnswer = value.source !== "event_task" || environment.native && detail.permissions.includes("approve");
      const status = !detail.channel && terminalStatus.get(row.id);
      const files = (value.files ?? []).flatMap((id) => {
        const file = filesById.get(id);
        return file ? [file] : [];
      });
      const content = <div data-message-id={row.id} className={row.id === selectedMessage ? "sync-focused" : undefined}>
          <MessageText key={row.revision} row={row} cursor={detail.cursor} connection={connection} access={access} onError={onError}>
            {(text, more) => {
              const message = formatSyncedWorkResult(value, text, locale);
              return <ConversationMessage actions={actions}
              message={{ id: row.id, conversationId: detail.cursor.scope, role: value.role, ...message, created, runId: value.runId, historical: value.historical,
                senderName: value.senderName, quote: value.quote, appRefs: value.selectedApps?.map((appId) => ({ appId })),
                question: value.question && { ...value.question, multiSelect: value.question.multiSelect ?? false } }}
              replyBot={identity}
              displayText={message.text} timeFormat={timeFormat} bots={[]} files={[]} onBot={() => {}} onFile={() => {}}
              onCopyError={() => onError("Copy failed. Please try again.")} quoteSource={quoteSource(value.quote?.messageId, value.quoteSourceRole)} externalMedia={false}
              onQuote={canWrite && !selectedHandoff && !question && !composerLocked ? (text) => {
                setQuote({ messageId: row.id, text }, value.role);
                editor.current?.focus();
              } : undefined}
              onLocateQuote={value.quote?.messageId ? () => setSelectedMessage(value.quote!.messageId) : undefined}
              onAnswer={(answer) => { if (canAnswer) actInComposer(() => quickAnswer(row, answer)); }}
              onStartAnswer={canAnswer ? () => actInComposer(() => beginAnswer(row)) : undefined}
              onRequestEdit={online && canWrite && !question ? () => actInComposer(() => beginEdit(row)) : undefined}
              disabled={!online || !canWrite || composerLocked || !!edit || !canAnswer || detail.executionPaused === true}
              inlineActions={more}
              attachmentContent={files.length > 0 && <MessageAttachments files={files}
                fileKey={(file) => `${dataEpoch}/${authorizationVersion}/${file.version}`}
                onOpen={(file) => void previewAttachment(file.source)}
                renderImage={(file) => <ImagePreview file={file} gallery={files} load={loadSharedImage}
                  lazy onDownload={downloadAttachment} />} />} />;
            }}
          </MessageText>
          {status && <div className="execution"><ExecutionStatus status={status} /></div>}
        </div>;
      return [{ id: row.id, content, created, showTime: startsTimeGroup(created, rows[index - 1]?.value?.created) }];
    });
  }, [showMessages, rows, filesById, selectedMessage, detail.cursor, dataEpoch, authorizationVersion, connection, access, onError,
    identity, timeFormat, locale, quoteSource, canWrite, selectedHandoff, question, beginAnswer, online, actions, actInComposer, beginEdit,
    composerLocked, edit, setQuote, loadSharedImage, downloadAttachment, previewAttachment, environment.native, detail.permissions, detail.channel,
    detail.executionPaused, detail.view, quickAnswer, terminalStatus]);
  const liveByAnchor = streamAnchors(rows.filter(row => row.value), live, detail.view);
  const { showLatest } = useConversationScroll(timeline, scrollKey, !history.view && !selectedMessage);
  if (history.view) return history.view;
  return <>
    <ChatHeader onToggleNav={onToggleNav}>
      {detail.channel && mainConversation ? <div className="chat-pill exchange-pill channel-chat-pill">
        <button type="button" aria-label={t("Open chat with {name}", { name: identity.name })} onClick={() => onSelectConversation(mainConversation)}>
          <Avatar bot={identity} size={24} /><span>{identity.name}</span>
        </button>
        <ArrowLeftRight size={14} aria-hidden="true" />
        {dingTalkConversations.length > 1 ? <Select compact value={detail.cursor.scope} label={t("DingTalk conversations")}
          onChange={onSelectConversation} options={dingTalkConversations.map(({ id, kind, name, sender, created }) => ({
            value: id, icon: channelIcon, label: name || (kind === "group" ? t("Group chat") : kind === "direct" ? t("Private chat") : t("DingTalk")),
            description: sender || new Date(created).toLocaleString(locale),
          }))} /> : <span className="channel-chat-source" role="img" aria-label={t("DingTalk")}>{channelIcon}</span>}
        <button type="button" className="icon-button" ref={details.trigger} aria-label={t("Conversation options")} aria-expanded={details.open}
          aria-controls={botDetailsId} onClick={details.toggle}>
          <Ellipsis size={16} />
        </button>
      </div> : <ChatBotPill bot={identity} activity={progressRun?.cue.activity ?? (bot?.value?.activeRuns ? "working" : "idle")}
        trigger={details.trigger} expanded={details.open} controls={botDetailsId} onClick={details.toggle} />}
      {!detail.channel && model && <RemoteModelPicker
        key={`${dataEpoch}/${authorizationVersion}`}
        bot={model}
        executionRevision={executionRevision}
        access={access} cursor={detail.cursor} current={current} catalogAllowed={canConfigure}
        canLoadHostModels={canLoadHostModels}
        disabled={!canLoadHostModels || !executionRevision}
        disabledTitle={!online ? t("Connection unavailable") : undefined}
        onSave={async (engine, model, reasoningEffort, serviceTier) => {
          const config = detail.botConfig;
          if (!connection || !botId || !config || !executionRevision) return;
          try {
            await connection.json("/commands", command("bot.model.set", botId, {
              expectedConfigRevision: executionRevision, expectedEngine: config.engine,
              engine, model, reasoningEffort, serviceTier,
            }), access.signal);
          } catch (error) {
            if (error instanceof SyncError && error.message === "command_conflict") {
              throw Error(t("The host settings changed while you were editing."));
            }
            throw error;
          }
        }}
      />}
    </ChatHeader>
    {!detail.channel && history.links}
    {!online && <div className="connection-banner"><AlertCircle size={14} />
      {t("Connection interrupted. Your work will resume after reconnecting.")}
      <button onClick={() => retryEnvironment(environment)}>{t("Retry")}</button>
    </div>}
    {detail.executionPaused && <div className="connection-banner" role="status"><AlertCircle size={14} />
      {t("Execution paused for environment check")} · {t("Review the environment on {host}.", { host: environment.name })}
    </div>}
    {details.open && details.target && createPortal(currentPreview && detail.permissions.includes("files") ? <>
      <div className="file-header"><button type="button" className="icon-button" aria-label={t("Bot details")} onClick={() => setFilePreview(undefined)}><ArrowLeft size={17} /></button>
        <strong className="file-title" title={currentPreview.row.value.name}>{currentPreview.row.value.name}</strong>
        {currentPreview.result && "text" in currentPreview.result && <FileActions text={currentPreview.result.text} download
          onOpen={() => downloadAttachment(currentPreview.row)} onError={onError} />}
      </div>
      {currentPreview.result && <FilePreviewBody key={currentPreview.row.id}
        preview={currentPreview.result} download onOpen={() => downloadAttachment(currentPreview.row)} />}
    </> : <>
      <BotProfile bot={identity} visible={details.open}
        source={connection && botId ? { connection, botId } : []}
        onSaveName={editIdentity ? (name) => updateIdentity({ name }) : undefined}
        onSaveAvatar={editIdentity ? updateIdentity : undefined} />
      {!detail.channel && <RoutineList>{(detail.routines ?? []).flatMap(({ id, value }) => value ? [
        <RoutineOptions key={id} id={id} value={value} locale={locale}
          canControl={canWrite && (!value.eventTrigger || !!environment.native && !(value.migrationIdentity && value.holdReason))}
          connection={connection} signal={access.signal} command={command} />,
      ] : [])}</RoutineList>}
      <div className="bot-detail-links">
        {editBio && botConfig?.instructions?.trim() && <button className="detail-link" aria-haspopup="dialog"
          onClick={() => setBioRevision(botConfig.revisions.instructions)}>
          <FileText size={17} /><span>{t("Bio")}</span><ChevronRight size={14} />
        </button>}
        {!detail.channel && model && <div className="detail-link detail-readout">
          <AgentIcon engine={model.engine} size={17} /><span>{model.engine === "deepseek" ? t("DeepSeek Harness") : engineLabel(model.engine, t)}</span>
        </div>}
        {!detail.channel && <div className="detail-link detail-readout">
          <Folder size={17} /><span>{t("Working directory")}</span><small>{detail.workspaceLabel || t("Not selected")}</small>
        </div>}
      </div>
      {editBio && bioRevision !== undefined && <BotInstructionsModal initial={botConfig?.instructions ?? ""} offline={!online}
        onClose={() => setBioRevision(undefined)} onSave={async (instructions) => {
          try {
            await connection!.json("/commands", command("bot.patch", botId!, {
              expectedFields: { instructions: bioRevision }, instructions,
            }), access.signal);
          } catch (error) {
            const current = error instanceof SyncError && error.message === "command_conflict" ? error.current as BotConfig | undefined : undefined;
            if (!current?.revisions.instructions) throw error;
            return { instructions: current.instructions ?? "", acceptRevision: () => setBioRevision(current.revisions.instructions) };
          }
        }} />}
    </>, details.target)}
    <ConversationView viewport={timeline} channel={!!detail.channel} scope={showMessages && connection ? scope : undefined}
      empty={!rows.length} unread={rows.flatMap(row => row.value?.unread ? [row.id] : [])} markRead={markRead}
      progress={canWrite && <>{live.map(renderLiveFeedback)}{connectionFeedback}</>}>
      {openingSearchResult && <button className="secondary" onClick={() => {
        showLatest();
        setSelectedMessage(undefined);
      }}>{t("Back to latest messages")}</button>}
      {hasEarlier && online && (historyError
        ? <button className="secondary" onClick={() => void loadEarlier()}>{t("Load older messages")}</button>
        : <div ref={earlier} className="sync-history-boundary" aria-hidden="true" />)}
      {!rows.length && !live.length && <>
        <div className="conversation-date">{t("Today")}</div>
        <div className="intro-state" role="status"><p>{detail.channel ? t("No messages yet") : t("Send a message to start chatting with {name}.", { name: identity.name })}</p></div>
      </>}
      <ConversationTimeline rows={renderedMessages} timeFormat={timeFormat} created={row => row.created}
        before={id => liveByAnchor.get(id)?.map(renderLive)}>
        {row => row.content}
      </ConversationTimeline>
      {!canWrite && connectionFeedback}
      {detail.permissions.includes("approve") && (detail.approvals ?? []).map(({ id, value }) => value && <ApprovalCard
        key={`${detail.cursor.dataEpoch}/${detail.cursor.authorizationVersion}/${id}/${value.digest}`}
        id={id} approval={value} hostName={current.shell?.name || environment.name}
        connection={current.connection} access={access} act={act} command={command} />)}
      {detail.permissions.includes("approve") && (detail.connectionRequests ?? []).map(({ id, value }) => value && <ConnectionAccessCard
        key={`${detail.cursor.dataEpoch}/${detail.cursor.authorizationVersion}/${id}`}
        id={id} request={value} connection={current.connection} access={access} command={command}
        canRemember={detail.permissions.includes("manage_bot_permissions")} />)}
      {(detail.handoffs ?? []).map((item) => {
        const recent = recentHandoff?.id === item.id ? recentHandoff : undefined;
        const messageId = item.value?.started
          ? (typeof item.value.startedMessageId === "string" ? item.value.startedMessageId : undefined)
          : recent?.messageId;
        return <HandoffPreview
          key={`${detail.cursor.dataEpoch}/${detail.cursor.authorizationVersion}/${item.id}`}
          id={item.id} reference={!!item.value?.reference} started={!!item.value?.started || !!recent} needsRecoveryReview={!!item.value?.recoveryReviewId} connection={current.connection}
          canDownload={detail.permissions.includes("files")}
          canStart={canWrite && !question && !edit && !attachments.length && !composerLocked &&
            (!needsHostReview(item.id) || !!item.value?.recoveryReviewId)}
          selected={selectedHandoff === item.id} start={() => { setHandoffWorkspaces(undefined); setReviewedHandoff(""); setSelectedHandoff(item.id); }}
          openStartedWork={messageId ? () => setSelectedMessage(messageId) : undefined} />;
      })}
      {olderHandoffs.map(({ commandId, payload }) => <article className="sync-queued-message" key={commandId}>
        <p>{String(payload.text ?? "")}</p>
        <small>{t("The original result needs review on the host.")}</small>
      </article>)}
      {queue.map((item) => {
        const { command, blocked, attempted, attachments } = item;
        if (!onRecoverDraft && command.expectedDataEpoch === dataEpoch && visibleCommands.has(command.commandId)) return null;
        const delivered = blocked === migrationDelivered;
        const savedCopy = delivered || (blocked === migrationDraft && !attempted);
        const hasText = !!String(command.payload.text ?? "").trim();
        const sendFailed = blocked && blocked !== "execution_context_changed" && blocked !== "data_epoch_changed";
        const canWithdraw = sendFailed && command.expectedDataEpoch === dataEpoch &&
          (detail.permissions.includes("send") || (onRecoverDraft && (savedCopy || !hasText)));
        return <article className="sync-queued-message" key={command.commandId}>
          <p>{String(command.payload.text ?? "")}</p>
          {attachments?.map((file) => <p key={file.uploadId}>{onRecoverDraft ?
            <button type="button" className="text-button" title={t("Download attachment")} onClick={() => act(async () => {
              const blob = await queuedAttachment(access, scope, item, file);
              if (!access.signal.aborted) downloadBlob(blob, file.name);
            })}>{file.name}</button> : file.name}</p>)}
          <small>{blocked === "data_epoch_changed" ? t("The original result needs review on the host.") :
            delivered ? t("Already sent") :
            savedCopy ? t("Saved draft copy") : blocked === migrationDraft ? t("Checking receipt") :
            sendFailed ? errorText(hostError(blocked)) : attempted ? t("Checking receipt") : online ? t("Sending…") : t("Queued on this device")}</small>
          {onRecoverDraft && !delivered && hasText && command.expectedDataEpoch === dataEpoch && <>
            {!!attachments?.length && <p>{t("Only the text will be restored. Reattach files before sending.")}</p>}
            <button className="secondary" type="button" disabled={!!attempted && !online}
              onClick={() => act(() => removeQueued(command.commandId, true))}>{t("Restore to the migrated draft")}</button>
          </>}
          {canWithdraw && <div className="sync-row">
            <button className="secondary" type="button" disabled={!online && !!attempted} onClick={() => act(() => removeQueued(command.commandId))}>
              {savedCopy ? t("Remove saved copy") : t("Withdraw queued message")}
            </button>
          </div>}
        </article>;
      })}
    </ConversationView>
    {migrationLocked && <p className="sync-empty" role="status">{t("This conversation is read-only while its ownership is being verified.")}</p>}
    {canWrite && conversationBot?.modelNeedsSelection && <p className="sync-empty" role="status">{modelSelectionHint}</p>}
    {canWrite && detail.needsWorkdir && <p className="sync-empty" role="status">{t("Choose the working directory on {device} before sending.", { device: environment.name })}</p>}
    {canWrite && <form ref={composerForm} className="composer-dock" onSubmit={(event) => {
      event.preventDefault();
      if (!canSend) return;
      const action = selectedHandoff && !checkingSend ? () => startHandoff(selectedHandoff) : send;
      actInComposer(() => action().catch((error) => {
        const submittedEdit = edit && (!checkingSend || activeSend?.command.payload.editMessageId === edit.messageId);
        if (submittedEdit && error instanceof SyncError && error.status === 409 && error.message !== "data_epoch_changed") {
          const required = (error.current as { requiredHarness?: unknown } | undefined)?.requiredHarness;
          if (error.message === "edit_harness_mismatch" && typeof required === "string") {
            updateDraft({ text: draft, edit: { ...edit, refreshAfterHarnessMismatch: true } });
            throw Error(errorText(`Switch back to ${engineLabel(required, t)} to edit this message.`));
          }
          throw Error(t("The conversation changed. Your edit is still in the draft."));
        }
        throw error;
      }));
    }}><div className="composer-wrap">
      {(handoffAttempt || checkingSend) && <small role="status">{t("Checking receipt")}</small>}
      {selectedHandoff && !handoffAttempt && <button className="secondary" type="button" disabled={submitting} onClick={() => setSelectedHandoff("")}>{t("Clear history selection")}</button>}
      {selectedHandoff && !handoffAttempt && online && (selectedWorkspaces?.options.length ?
        <SyncSelect native={environment.native} label={t("Working directory")} value={selectedWorkspaces.selected}
          onChange={(selected) => setHandoffWorkspaces({ ...selectedWorkspaces, selected })}
          options={selectedWorkspaces.options.map((option) => ({ value: option.workspaceRef,
            label: option.default ? `${t("Bot default directory")}${option.workspaceLabel ? ` · ${option.workspaceLabel}` : ""}` : option.workspaceLabel || t("Approved directory"),
          }))} /> :
        <button className="secondary" type="button" disabled={submitting || checkingSend}
          onClick={() => actInComposer(() => chooseHandoffWorkspace(selectedHandoff))}>{t("Choose working directory")}</button>)}
      {selectedHandoff && !selectedCopy?.started && !handoffAttempt && recoveryReviewId && <HandoffRecoveryReview
        checked={reviewAccepted} disabled={submitting} onChange={(checked) =>
          setReviewedHandoff(checked ? `${selectedHandoff}/${recoveryReviewId}` : "")} />}
      {(edit || question) && <div className="answer-target">
        <span>{edit ? t("Edit message") : t("Answering")}</span>
        <button type="button" disabled={composerLocked} onClick={() => {
          if (!edit) return updateDraft(draft);
          actInComposer(() => finishDraft(false));
        }}>{t("Cancel")}</button>
      </div>}
      <div className="composer" ref={compose} data-expanded={multiline || !!quote || hasFiles}>
        {((quote && !selectedHandoff && !question) || hasFiles) && <div className="composer-context">
          {quote && !selectedHandoff && !question && <MessageQuote quote={quote}
            source={quoteSource(quote.messageId, quoteRole)}
            onLocate={() => setSelectedMessage(quote.messageId)} onRemove={composerLocked ? undefined : () => { setQuote(undefined); editor.current?.focus(); }} />}
          {hasFiles && <div className="attachments">
            {edit && existingFiles.map(file => <span key={file.id}><FileText size={14} />{file.name}
              <button type="button" disabled={composerLocked} aria-label={t("Remove ") + file.name}
                onClick={() => updateDraft({ text: draft, edit: { ...edit, files: existingFiles.filter(item => item.id !== file.id) } })}><X size={13} /></button>
            </span>)}
            {draftGallery.map((file, index) => {
              const remove = () => setAttachments(attachments.filter((_, i) => i !== index));
              return isImageAttachment(file) ?
                <ImagePreview key={index} file={file} gallery={draftGallery} load={loadDraftImage}
                  onRemove={remove} removeDisabled={composerLocked} /> :
                <span key={index}><FileText size={14} />{file.name}
                  <button type="button" disabled={composerLocked} aria-label={t("Remove ") + file.name} onClick={remove}><X size={13} /></button>
                </span>;
            })}
          </div>}
        </div>}
        {canAttach && <>
          <button type="button" className="composer-add icon-button" aria-label={t("Attachments and working directory")}
            popoverTarget={composerMenuId} disabled={composerLocked}><Plus size={21} /></button>
          <div className="floating-menu composer-options" id={composerMenuId} popover="auto" ref={composerMenu}>
            <button type="button" onClick={() => { upload.current?.click(); composerMenu.current?.hidePopover(); }}>
              <Paperclip size={17} />{t("Attach local files")}
            </button>
            {detail.workspaceLabel && <p><Folder size={13} />{detail.workspaceLabel}</p>}
          </div>
          <input ref={upload} type="file" multiple hidden onChange={(event) => {
            setAttachments([...attachments, ...Array.from(event.target.files ?? [])]); event.target.value = "";
          }} />
        </>}
        {botConfig?.approvalMode !== undefined && executionRevision && <ApprovalPicker
          key={botId} hostName={environment.name} value={botConfig.approvalMode} compact={!multiline && !quote}
          disabled={composerLocked || !online || !!conversationBot?.activeRuns || active.length > 0}
          onSave={async (approvalMode) => {
            await connection!.json("/commands", command("bot.patch", botId!, {
              expectedFields: { execution: executionRevision }, approvalMode,
            }), access.signal);
          }} />}
        <ConversationInput id="sync-draft" plain disabled={composerLocked} inputRef={editor} draft={{ text: draft, mentions: [] }}
          identity={identity} answering={!!question} offline={!online} busy={submitting} files={hasFiles}
          retry={retrying} canSend={canSend} stopping={actions.stopping}
          stop={actions.stopVersion || legacyTarget ? () => actInComposer(stopConversation) : undefined}
          bots={[]} showAppSuggestions={false} color={() => "var(--primary)"}
          onSend={() => composerForm.current?.requestSubmit()} onPasteImages={canAttach ? (images) =>
            setAttachments([...draftAttachments.read(attachmentScope), ...images]) : undefined}
          onChange={({ text }) => updateDraft(typeof draftState === "string" ? text : { ...draftState, text })} />
      </div>
    </div></form>}
  </>;
}
