import type { ProgressStep, Run, Snapshot } from "../../../../../shared/schema.ts";
import type { TranslationKey } from "../../../../../shared/locales/translation-key.ts";
import { isActive, labels } from "../../../../../shared/status.ts";
import type { AvatarActivity } from "../../bots/identity/avatar-motion.ts";

type Feedback = { activity: AvatarActivity; action: TranslationKey };
export type BotReplies = ReadonlyMap<string, Feedback>;

type ReplyRun = { status: string; phase?: string; role?: string; worker?: boolean };

export function isWorkerRun(run: Omit<ReplyRun, "status">): boolean {
  return run.worker === true || run.role === "worker" || run.phase === "worker";
}

// Compatibility for hosts without the conversation view.
export function legacyReplyStatus(status: string, children: readonly ReplyRun[], pending = false) {
  if (pending) return "waiting_approval";
  if (status === "waiting_dependency") {
    if (children.some((child) => child.status === "waiting_approval")) return "waiting_approval";
    if (children.some((child) => child.status === "waiting_input")) return "waiting_input";
  }
  return status;
}

export function currentReplyRun<T extends ReplyRun>(runs: readonly T[], matches: (run: T) => boolean): T | undefined {
  const routers = runs.filter((run) => !isWorkerRun(run));
  const candidates = routers.length ? routers : runs;
  return candidates.findLast((run) => run.status !== "queued" && matches(run))
    ?? candidates.findLast((run) => run.status !== "queued")
    ?? candidates.find(matches)
    ?? candidates[0];
}

export function currentBotReplies(snapshot: Snapshot, conversationId?: string): BotReplies {
  const replies = new Map<string, Feedback>();
  const active = snapshot.state.runs.filter(isActive);
  for (const bot of snapshot.state.bots) {
    const runs = active.filter((run) => run.botId === bot.id);
    const inConversation = (run: Run) => run.conversationId === conversationId;
    const foreground = runs.filter((run) => inConversation(run) && run.status !== "queued");
    const primary = conversationId && snapshot.conversationViews?.[conversationId]?.progressRunId;
    const run = (primary && runs.find((run) => run.id === primary)) || currentReplyRun(foreground.length ? foreground : runs, inConversation);
    if (run) {
      replies.set(bot.id, replyState(run, snapshot));
      continue;
    }
    const awaiting = snapshot.state.workItems.find((work) => work.botId === bot.id &&
      (work.status === "waiting_approval" || work.status === "waiting_input"));
    if (awaiting) replies.set(bot.id, { activity: "waiting", action: awaiting.status === "waiting_approval" ? "Awaiting confirmation" : "Awaiting input" });
  }
  return replies;
}

const toolActions: Record<string, Feedback> = {
  list_files: { activity: "reading", action: "Listing files" },
  read_file: { activity: "reading", action: "Reading files" },
  read_batch: { activity: "reading", action: "Reading files" },
  write_file: { activity: "working", action: "Writing a file" },
  publish_file: { activity: "working", action: "Preparing files" },
};
const looking: Feedback = { activity: "reading", action: "Looking at the image" };
const processingWork: Feedback = { activity: "working", action: "Processing work" };

const stepActions: Record<string, TranslationKey> = {
  read: "Reading files", write: "Writing a file", edit: "Editing a file", list: "Listing files",
  command: "Processing work", search: "Searching files", web: "Searching the web", fetch: "Reading a webpage",
  image: "Looking at the image", publish: "Preparing files", tool: "Processing work", note: "Progress update",
  start_work: "Starting work", delegate: "Delegating work", ask_user: "Preparing a question",
  report_work: "Reporting results", routine_list: "Checking routines", routine_save: "Saving a routine",
  routine_control: "Managing a routine", schedule_follow_up: "Scheduling a follow-up",
  resolve_work_question: "Applying your answer", app_request_access: "Requesting app access",
  app_describe_action: "Checking an app action", app: "Using an app",
  mail_search: "Searching mail", mail_read: "Reading mail",
};

type FeedbackStep = Pick<ProgressStep, "kind" | "status" | "target">;

function stepFeedback(step: FeedbackStep): Feedback {
  const reading = ["read", "list", "search", "web", "fetch", "image"].includes(step.kind);
  return { action: stepActions[step.kind] ?? "Processing work", activity: reading ? "reading" : "working" };
}

export function replyProgress({ status, phase, text, steps = [], tool, subject = "", childWorking = false }: {
  status: string;
  phase?: string;
  text: string;
  steps?: readonly FeedbackStep[];
  tool?: Feedback;
  subject?: string;
  childWorking?: boolean;
}) {
  const latest = steps.at(-1);
  const runningStep = steps.findLast(step => step.status === "running");
  let cue: Feedback = { activity: "thinking", action: "Started" };
  let context = "";
  let milestone = "";
  let previous: { action: TranslationKey; status: TranslationKey } | undefined;
  if (!isActive({ status })) cue = { activity: "idle", action: labels[status] ?? "Working" };
  else if (status === "waiting_approval") cue = { activity: "waiting", action: "Awaiting confirmation" };
  else if (status === "waiting_input") cue = { activity: "waiting", action: "Awaiting input" };
  else if (status === "cancelling") cue = { activity: "waiting", action: "Stopping" };
  else if (status === "queued") cue = { activity: "thinking", action: phase === "worker" ? "Starting work" : "Preparing reply" };
  else if (latest?.kind === "model_change" && latest.status === "failed")
    cue = { activity: "thinking", action: "Could not switch models. The additional message was not sent." };
  else if (text && !latest) cue = { activity: "replying", action: "Replying" };
  else if (runningStep) {
    cue = stepFeedback(runningStep);
    if (latest?.kind === "note" || runningStep.kind === "command" || runningStep.kind === "tool") {
      milestone = steps.findLast(step => step.kind === "note")?.target ?? "";
    } else if (["fetch", "web", "publish", "routine_save", "app_request_access"].includes(runningStep.kind)) {
      context = runningStep.target ?? "";
    }
  }
  else if (tool) cue = tool;
  else if (latest) {
    cue = processingWork;
    milestone = steps.findLast(step => step.kind === "note")?.target ?? "";
    if (!milestone && latest.kind !== "command" && latest.kind !== "tool") {
      previous = { action: stepFeedback(latest).action, status: latest.status === "failed" ? "Last step failed" : "Last step completed" };
    }
  }
  else if (phase === "summarizing") {
    cue = { activity: "replying", action: "Summarizing results" };
    context = subject;
  }
  else if (status === "waiting_dependency" && !childWorking) cue = { activity: "waiting", action: "Waiting for work to finish" };
  else if (childWorking || phase === "worker") {
    cue = processingWork;
    context = subject;
  }
  return { ...cue, context, milestone, previous };
}

export function replyState(run: Run, snapshot: Snapshot, showWorkerSteps = false) {
  const active = isActive(run);
  const presentation = snapshot.conversationViews?.[run.conversationId]?.progress?.[run.id];
  const worker = presentation ? !!presentation.worker : isWorkerRun(run);
  const children = snapshot.state.runs.filter((child) => child.parentId === run.id && child.conversationId === run.conversationId);
  const liveChildren = children.filter(isActive);
  const approvalRuns = new Set([run.id, ...liveChildren.filter((child) => child.status !== "cancelling").map((child) => child.id)]);
  const pending = active && run.status !== "cancelling" ? snapshot.state.approvals.filter(
    (approval) => approvalRuns.has(approval.runId) && ["pending", "deferred"].includes(approval.status),
  ) : [];
  const status = presentation?.status ?? legacyReplyStatus(run.status, liveChildren, pending.length > 0);
  const text = (showWorkerSteps || !worker) && status === "running" && ["router", "summarizing", "introduction"].includes(run.phase)
    ? snapshot.streams[run.id]?.trim() || ""
    : "";
  const position = snapshot.streamPositions?.[run.id];
  const persisted = Boolean(text) && snapshot.state.messages.some((message) =>
    message.runId === run.id && message.conversationId === run.conversationId && message.role === "assistant" &&
    (position ? message.id === position.id : message.text.trim() === text));
  const stream = persisted ? "" : text;
  const ownChildren = liveChildren.filter((child) => child.botId === run.botId && child.status === "running");
  const activityRuns = new Map((showWorkerSteps ? ownChildren : []).map((child) => [child.id, child.engine]));
  if (run.status === "running" && (showWorkerSteps || !worker)) activityRuns.set(run.id, run.engine);
  const tool = snapshot.state.tools.findLast((item) => activityRuns.has(item.runId) && item.status === "running");
  const toolCue = tool
    ? tool.name === "native.imageView" && activityRuns.get(tool.runId) === "codex"
      ? looking : toolActions[tool.name] ?? processingWork
    : snapshot.viewingImageRunIds?.some((id) => activityRuns.has(id)) ? looking : undefined;
  const steps = Array.from(activityRuns.keys()).flatMap(id => snapshot.runProgress?.[id] ?? []);
  const workRun = (showWorkerSteps ? ownChildren.at(-1) : undefined) ?? run;
  const workItem = workRun.workItemId && snapshot.state.workItems.find(w => w.id === workRun.workItemId);
  const subject = ((workItem && workItem.routineName) || workRun.goal || "").replace(/\s+/g, " ").trim();
  const brief = subject.length > 80 ? subject.slice(0, 79) + "…" : subject;
  const cue = replyProgress({ status, phase: worker ? "worker" : run.phase, text, steps, tool: toolCue,
    subject: worker && !showWorkerSteps ? "" : brief, childWorking: presentation ? !!presentation.childWorking : ownChildren.length > 0 });
  const seconds = active && (showWorkerSteps || !worker) && !cue.milestone && !cue.previous && (cue.action === "Started" || cue.action === "Processing work")
    ? Math.floor((workRun.activeElapsedMs ?? 0) / 1000) : 0;
  return { children, pending, status, active, feedback: active && !persisted, stream, seconds, ...cue };
}
