import { useEffect, useLayoutEffect, useRef, useState } from "react";
import { api } from "../../../../../shared/api";
import type { FileRecord, Message, MessageQuote, SendMessageInput, WorkInput } from "../../../../../shared/schema";
import { mentionedBotIds, trimMentionDraft, type MentionDraft } from "./bot-mentions";
import { answerConflict, answerIsCurrent, selectAnswer, type AnswerTarget } from "./answer-target";
import type { MentionInputHandle } from "./mention-input";

export type SkillDraft = { conversationId: string; text: string; ref: NonNullable<MentionDraft["appRefs"]>[number] };

type DraftQuote = { quote: MessageQuote; sourceRole?: string };

type Submission =
  | { kind: "message"; draft: MentionDraft; files: FileRecord[]; quote?: MessageQuote; questionId: string; reminderId?: string }
  | { kind: "quick-answer"; text: string; questionId: string; workItemId?: string }
  | { kind: "work-reply"; draft: MentionDraft; quote?: MessageQuote; questionId: string; workItemId: string };

export function useChatComposer({
  botId, conversationId, navigationVersion, messages, workdir, offline, refresh, onError, skillDraft,
}: {
  botId: string;
  conversationId?: string;
  navigationVersion: number;
  messages: Message[];
  workdir: string;
  offline: boolean;
  refresh: () => Promise<unknown>;
  onError: (error: string) => void;
  skillDraft?: SkillDraft;
}) {
  const [draft, setDraft] = useState<MentionDraft>({ text: "", mentions: [] });
  const [draftQuote, setDraftQuote] = useState<DraftQuote>();
  const [reminderId, setReminderId] = useState<string>();
  const [files, setFiles] = useState<FileRecord[]>([]);
  const [busy, setBusy] = useState(false);
  const [pendingQuestion, setAnswerTarget] = useState<AnswerTarget & { text: string; quote?: DraftQuote }>();
  const currentDraft = useRef(draft);
  currentDraft.current = draft;
  const attachedFiles = useRef(files);
  attachedFiles.current = files;
  const operationOwner = useRef({ busy: false, done: Promise.resolve() });
  const unconfirmed = useRef(new Map<string, { id: string; text: string }>());
  const textarea = useRef<MentionInputHandle>(null);
  const upload = useRef<HTMLInputElement>(null);

  const workReply = pendingQuestion?.workItemId;
  const context = workReply ? pendingQuestion?.quote : draftQuote;
  const quote = context?.quote;
  useEffect(() => {
    if (!skillDraft || skillDraft.conversationId !== conversationId) return;
    setDraft((current) => ({
      ...current, text: current.text ? current.text + "\n\n" + skillDraft.text : skillDraft.text,
      appRefs: [...(current.appRefs ?? []).filter((ref) => ref.appId !== skillDraft.ref.appId), skillDraft.ref],
    }));
    const frame = requestAnimationFrame(() => textarea.current?.focus());
    return () => cancelAnimationFrame(frame);
  }, [skillDraft]);

  function clearDraft() {
    setDraft({ text: "", mentions: [] });
    setDraftQuote(undefined);
    setReminderId(undefined);
    setFiles([]);
  }

  useLayoutEffect(() => {
    // A pending operation can finish after navigation. It still owns only its original draft.
    const owner = { busy: false, done: Promise.resolve() };
    operationOwner.current = owner;
    setBusy(false);
    unconfirmed.current = new Map();
    setAnswerTarget(undefined);
    clearDraft();
    if (upload.current) upload.current.value = "";
    return () => {
      if (operationOwner.current === owner) operationOwner.current = { busy: false, done: Promise.resolve() };
    };
  }, [botId, conversationId, navigationVersion]);

  function setQuote(message?: MessageQuote, sourceRole?: string) {
    const value = message && { quote: message, sourceRole };
    if (workReply) {
      setAnswerTarget((target) => target && target.id === pendingQuestion?.id ? { ...target, quote: value } : target);
    } else {
      setDraftQuote(value);
      setReminderId(undefined);
    }
  }

  function startRemindedWork(message: Message, suggestedText: string) {
    if (!message.reminder || pendingQuestion || busy) return;
    setReminderId(message.reminder.id);
    setDraftQuote({ quote: { messageId: message.id, text: message.text }, sourceRole: message.role });
    setDraft((current) => current.text.trim() ? current : { ...current, text: suggestedText });
    textarea.current?.focus();
  }

  function captureOperation() {
    const owner = operationOwner.current;
    return () => operationOwner.current === owner;
  }

  async function postInput(path: string, payload: Omit<SendMessageInput, "requestId"> | Omit<WorkInput, "requestId">) {
    // Replies, edits and the ordinary draft can each be awaiting a receipt.
    // Keep the original key until this exact submission is acknowledged.
    const requests = unconfirmed.current;
    const signature = JSON.stringify([path, payload]);
    const request = requests.get(signature) ?? { id: crypto.randomUUID(), text: payload.text };
    requests.set(signature, request);
    await api(path, { ...payload, requestId: request.id });
    requests.delete(signature);
  }

  async function runComposerAction(action: (current: () => boolean) => Promise<void>) {
    const owner = operationOwner.current;
    if (owner.busy) return;
    owner.busy = true;
    let release!: () => void;
    owner.done = new Promise<void>((resolve) => { release = resolve; });
    setBusy(true);
    const current = () => operationOwner.current === owner;
    try {
      await action(current);
    } catch (error) {
      if (current()) onError((error as Error).message);
    } finally {
      if (current()) {
        owner.busy = false;
        setBusy(false);
      }
      release();
    }
  }

  async function send(submission: Submission) {
    const outgoing = trimMentionDraft(submission.kind === "quick-answer" ? { text: submission.text, mentions: [] } : submission.draft);
    const fileIds = submission.kind === "message" ? submission.files.map((file) => file.id) : [];
    if ((!outgoing.text && (submission.questionId || !fileIds.length)) || busy || !conversationId || offline) return;
    const { questionId } = submission;
    const workItemId = submission.kind === "message" ? undefined : submission.workItemId;
    const quote = submission.kind === "quick-answer" ? undefined : submission.quote;
    const path = workItemId ? `/work-items/${workItemId}/inputs` : `/conversations/${conversationId}/messages`;
    const payload = workItemId
      ? { questionId, text: outgoing.text, quote } satisfies Omit<WorkInput, "requestId">
      : {
          questionId, text: outgoing.text, quote, workdir, files: fileIds,
          mentions: outgoing.mentions,
          targetBotIds: submission.kind === "message" ? mentionedBotIds(submission.draft) : [],
          appRefs: outgoing.appRefs || [],
          reminderId: submission.kind === "message" ? submission.reminderId : undefined,
        } satisfies Omit<SendMessageInput, "requestId">;
    return runComposerAction(async (current) => {
      await postInput(path, payload);
      if (!current()) return;
      // A quick choice or a late receipt must not turn unsent reply text into a new chat.
      if (submission.kind === "quick-answer" ? !currentDraft.current.text : currentDraft.current === submission.draft) {
        setAnswerTarget((target) => target?.id === questionId ? undefined : target);
      }
      if (submission.kind !== "quick-answer") {
        setDraft((currentDraft) => currentDraft !== submission.draft ? currentDraft :
          submission.kind === "work-reply" ? { ...currentDraft, text: "", mentions: [] } : { text: "", mentions: [] });
      }
      if (submission.kind === "message") {
        if (quote) setDraftQuote((currentQuote) => currentQuote?.quote === quote ? undefined : currentQuote);
        if (submission.reminderId) setReminderId((currentId) => currentId === submission.reminderId ? undefined : currentId);
        if (fileIds.length) {
          const committed = new Set(fileIds);
          setFiles((currentFiles) => currentFiles.filter((file) => !committed.has(file.id)));
        }
      }
      await refresh();
      if (current()) textarea.current?.focus();
    });
  }

  function submitDraft() {
    if (pendingQuestion && !answerIsCurrent(pendingQuestion, conversationId, messages.find((m) => m.id === pendingQuestion.id))) {
      onError(answerConflict);
      return;
    }
    const questionId = pendingQuestion?.id || "";
    return workReply
      ? send({ kind: "work-reply", workItemId: workReply, questionId, draft, quote })
      : send({ kind: "message", questionId, draft, files, quote, reminderId });
  }

  async function attach(selected: FileList | File[] | null) {
    if (!selected?.length || !conversationId || workReply) return;
    const selectedFiles = Array.from(selected);
    const owner = operationOwner.current;
    // Consecutive pastes wait for the current upload/send without losing images.
    while (owner.busy) {
      await owner.done;
      if (operationOwner.current !== owner) return;
    }
    return runComposerAction(async (current) => {
      try {
        for (const file of selectedFiles.slice(0, 10 - attachedFiles.current.length)) {
          if (file.size > 20 * 1024 * 1024) throw Error("Attachments must not exceed 20 MiB.");
          const form = new FormData();
          form.append("file", file);
          const added = await api<FileRecord>("/conversations/" + conversationId + "/files", form);
          if (!current()) return;
          setFiles((previous) => [...previous, added].slice(0, 10));
        }
        await refresh();
      } finally {
        if (current() && upload.current) upload.current.value = "";
      }
    });
  }

  function quickAnswer(message: Message, text: string) {
    const target = { conversationId: message.conversationId, id: message.id, workItemId: message.question?.workItemId };
    if (!answerIsCurrent(target, conversationId, message)) return onError(answerConflict);
    return send({ kind: "quick-answer", text, questionId: target.id, workItemId: target.workItemId });
  }

  function startAnswer(message: Message) {
    return runComposerAction(async (current) => {
      if (!message.question || message.conversationId !== conversationId) throw Error(answerConflict);
      const target = selectAnswer(conversationId, message.id, message);
      await api(`/questions/${target.id}/select`, {});
      if (!current()) return;
      setAnswerTarget({ ...target, text: message.question.text });
      textarea.current?.focus();
      await refresh();
    });
  }

  async function editMessage(message: Message, edited: MentionDraft) {
    if (busy || offline || !conversationId) return false;
    let sent = false;
    await runComposerAction(async (current) => {
      const outgoing = trimMentionDraft(edited);
      const payload = {
        ...outgoing, files: message.files || [], targetBotIds: mentionedBotIds(outgoing),
        editMessageId: message.id, workdir, quote: message.quote,
      };
      await postInput(`/conversations/${conversationId}/messages`, payload);
      if (!current()) return;
      sent = true;
      await refresh();
    });
    return sent;
  }

  async function startIntroduction() {
    if (busy) return;
    return runComposerAction(async (current) => {
      await api("/bots/" + botId + "/introduction", {});
      if (current()) await refresh();
    });
  }

  return {
    draft, setDraft, clearDraft, busy, quote, quoteRole: context?.sourceRole, setQuote, pendingQuestion, workReply, captureOperation,
    textarea, upload, attach, submitDraft, editMessage, quickAnswer, startAnswer, startIntroduction, startRemindedWork,
    hasFiles: files.length > 0,
    hasUnconfirmedSend: () => [...unconfirmed.current.values()].some((request) => request.text === draft.text.trim()),
    composerFiles: workReply ? [] : files,
    composerApps: workReply ? [] : draft.appRefs ?? [],
    cancelAnswer: () => setAnswerTarget(undefined),
    removeAttachment: (id: string) => setFiles((current) => current.filter((file) => file.id !== id)),
    removeApp: (id: string) => setDraft((current) => ({ ...current, appRefs: current.appRefs?.filter((ref) => ref.appId !== id) })),
  };
}
