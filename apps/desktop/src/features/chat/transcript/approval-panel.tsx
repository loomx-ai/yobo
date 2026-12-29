import { ShieldCheck } from "lucide-react";
import type { ReactNode } from "react";
import { useT } from "../../../i18n";

export function ApprovalPanel({ deferred, children, id }: { deferred?: boolean; children: ReactNode; id?: string }) {
  const t = useT();
  return <article className="approval-card" data-approval-id={id}>
    <div className="row"><ShieldCheck size={18} />
      <strong>{deferred ? t("Deferred, awaiting your decision") : t("Confirmation required")}</strong>
    </div>
    {children}
  </article>;
}

export function ApprovalActions({ onDecide, canApprove = true, deferred, disabled }: {
  onDecide: (status: "approved" | "rejected" | "deferred") => void;
  canApprove?: boolean;
  deferred?: boolean;
  disabled?: boolean;
}) {
  const t = useT();
  return <div className="approval-actions">
    {canApprove && <button className="primary" disabled={disabled} onClick={() => onDecide("approved")}>{t("Approve once")}</button>}
    <button className="secondary" disabled={disabled} onClick={() => onDecide("rejected")}>{t("Reject")}</button>
    <button className="text-button" disabled={disabled || deferred} onClick={() => onDecide("deferred")}>{t("Defer")}</button>
  </div>;
}
