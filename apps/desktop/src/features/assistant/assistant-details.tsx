import { useState } from "react";
import { Bell } from "lucide-react";
import { assistantCommand } from "../../../../shared/api";
import { useT } from "../../i18n";

export function AssistantDetails({ enabled, engine, status, offline, refresh, onError }: {
  enabled: boolean;
  engine: string;
  status?: string;
  offline: boolean;
  refresh: () => Promise<unknown>;
  onError: (message: string) => void;
}) {
  const t = useT();
  const [saving, setSaving] = useState(false);

  async function toggle() {
    setSaving(true);
    try {
      await assistantCommand({ action: "settings", enabled: !enabled });
      await refresh();
    } catch (error) {
      onError((error as Error).message);
    } finally {
      setSaving(false);
    }
  }

  const problem = engine === "antigravity" ? "Antigravity cannot check messages for proactive reminders."
    : status === "The current assistant model is unavailable for observation. Check its settings and sign-in." ||
      status === "The current assistant model timed out while observing." ? status : undefined;
  return <>
    <button type="button" role="switch" className="detail-link assistant-details"
      aria-checked={enabled} disabled={offline || saving} onClick={() => void toggle()}>
      <Bell size={17} aria-hidden="true" />
      <span>{t("Proactive reminders")}</span>
      <span className="assistant-switch" aria-hidden="true" />
    </button>
    {enabled && problem && <p className="assistant-status" role="status">{t(problem)}</p>}
  </>;
}
