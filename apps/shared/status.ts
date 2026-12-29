import type { Run } from "./schema.ts";
import type { TranslationKey } from "./locales/translation-key.ts";

export const labels: Record<string, TranslationKey> = {
  active: "Working",
  waiting_input: "Awaiting input",
  missed: "Missed",
  queued: "Queued",
  running: "Working",
  waiting_approval: "Awaiting confirmation",
  waiting_dependency: "Executing work",
  completed: "Completed",
  failed: "Failed",
  cancelled: "Stopped",
  cancelling: "Stopping",
  interrupted: "Interrupted",
};
export const runtimeLabels: Record<string, TranslationKey> = {
  ready: "Ready",
  missing: "Not installed",
  detecting: "Detecting",
  installing: "Setting up",
  authentication_required: "Sign-in required",
  incompatible: "Incompatible version",
  unsupported: "Unsupported version",
  failed: "Setup failed",
};
export const isActive = (r: Pick<Run, "status">) =>
  !["completed", "failed", "cancelled", "interrupted", "missed"].includes(r.status);
