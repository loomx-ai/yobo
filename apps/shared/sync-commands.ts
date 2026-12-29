// Generated from the host dispatcher and payload contracts. Run make contracts.
export type CommandType =
  | "message.send"
  | "handoff.start"
  | "messages.read"
  | "conversation.stop"
  | "run.stop"
  | "approval.decide"
  | "connection.decide"
  | "question.select"
  | "work.answer"
  | "routine.control"
  | "routine.patch"
  | "bot.model.set"
  | "bot.identity.patch"
  | "bot.sidebar.move"
  | "bot.group.create"
  | "bot.group.rename"
  | "bot.patch"
  | "bot.create"
  | "bot.delete"
  | "device.grant"
  | "command.cancel";

export type SyncPayloads = {
  "message.send":
    | { text: string; workspaceRef: string; executionRevision?: number; files?: Array<string>; quote?: { messageId: string; text: string }; runId?: never; attemptEpoch?: never; questionId?: never; editMessageId?: never; messageVersion?: never; tailVersion?: never }
    | { text: string; workspaceRef: string; executionRevision?: number; files?: Array<string>; quote?: { messageId: string; text: string }; runId: string; attemptEpoch: string; questionId?: never; editMessageId?: never; messageVersion?: never; tailVersion?: never }
    | { text: string; workspaceRef: string; executionRevision?: number; files?: Array<string>; quote?: { messageId: string; text: string }; runId?: never; attemptEpoch?: never; questionId: string; editMessageId?: never; messageVersion?: never; tailVersion?: never }
    | { text: string; workspaceRef: string; executionRevision: number; files?: Array<string>; quote?: { messageId: string; text: string }; runId?: never; attemptEpoch?: never; questionId?: never; editMessageId: string; messageVersion: string; tailVersion: string };
  "handoff.start":
    | { text: string; workspaceRef: string; handoffId: string; executionRevision?: number; reviewedRecoveryId?: string };
  "work.answer":
    | { questionId: string; text: string };
  "routine.control":
    | { action: "pause" | "pause_stop" | "resume" | "run"; expectedVersion: number };
  "routine.patch":
    | { name: string; expectedNameRevision: number; instructions?: never; expectedInstructionRevision?: never }
    | { name?: never; expectedNameRevision?: never; instructions: string; expectedInstructionRevision: number }
    | { name: string; expectedNameRevision: number; instructions: string; expectedInstructionRevision: number };
  "bot.group.rename":
    | { name: string };
};
