import { useId, type ReactNode } from "react";
import { ArrowLeft, ChevronRight } from "lucide-react";
import { IconButton } from "../../../components/icon-button";
import { useT } from "../../../i18n";

export function ChannelHeading({ title, onBack, action }: { title: string; onBack: () => void; action?: ReactNode }) {
  const t = useT();
  return <div className="settings-heading settings-detail-heading">
    <IconButton icon={ArrowLeft} label={t("Back")} onClick={onBack} />
    <h3>{title}</h3>
    {action}
  </div>;
}

export function Field({ label, children }: { label: string; children: ReactNode }) {
  return <label className="dingtalk-field"><span>{label}</span>{children}</label>;
}

export function ChannelRow({ label, description, value, onClick }: { label: string; description?: string; value?: ReactNode; onClick: () => void }) {
  return <button type="button" className="setting-row dingtalk-row" onClick={onClick}>
    <span className="dingtalk-row-copy"><span>{label}</span>{description && <small className="muted">{description}</small>}</span>
    <span className="dingtalk-trailing">{value != null && <span className="muted">{value}</span>}<ChevronRight size={15} aria-hidden="true" /></span>
  </button>;
}

export function SettingGroup({ title, children }: { title: string; children: ReactNode }) {
  return <section className="dingtalk-setting-group">
    {title && <h4>{title}</h4>}
    <div className="section-card dingtalk-panel">{children}</div>
  </section>;
}

export function SettingRow({ label, description, children, className = "" }: { label: ReactNode; description?: string; children: ReactNode; className?: string }) {
  return <div className={"setting-row " + className}>
    <div className="dingtalk-row-copy">{label}{description && <small className="muted">{description}</small>}</div>
    {children}
  </div>;
}

export function SettingSwitch({ label, description, checked, onChange, disabled }: { label: string; description?: string; checked: boolean; onChange: (on: boolean) => void; disabled?: boolean }) {
  const id = useId();
  return <label className="setting-row dingtalk-switch-row">
    <span className="dingtalk-row-copy"><span id={id}>{label}</span>{description && <small className="muted" id={id + "-help"}>{description}</small>}</span>
    <input type="checkbox" role="switch" className="dingtalk-switch" aria-labelledby={id} aria-describedby={description ? id + "-help" : undefined}
      checked={checked} disabled={disabled} onChange={(e) => onChange(e.target.checked)} />
  </label>;
}

export function SaveButton({ label, disabled, onClick }: { label: string; disabled: boolean; onClick: () => void }) {
  return <div className="dingtalk-footer"><button type="button" className="primary" disabled={disabled} onClick={onClick}>{label}</button></div>;
}
