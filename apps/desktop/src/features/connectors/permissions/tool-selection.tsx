import { ChevronDown } from "lucide-react";
import type { ConnectorSetup } from "../../../../../shared/schema";
import { useT } from "../../../i18n";
import { useConnectorLocale } from "../connector-copy";
import { useActionLabel } from "./connector-access";
import { ConnectorToolCopy } from "./tool-copy";

export function ConnectorToolSelection({ available, selected, tools, onChange, disabled, catalog = false }: {
  available: string[]; selected: string[]; tools?: ConnectorSetup["tools"]; onChange: (actions: string[]) => void; disabled?: boolean; catalog?: boolean;
}) {
  const t = useT();
  const locale = useConnectorLocale();
  const actionLabel = useActionLabel();
  const count = available.filter((action) => selected.includes(action)).length;
  const allSelected = available.length > 0 && count === available.length;
  const toggle = (action: string) => {
    let next = selected.includes(action) ? selected.filter((a) => a !== action) : [...selected, action];
    if (["mail_reply_message","mail_forward_message"].includes(action) && next.includes(action) && !next.includes("mail_read_message")) next.push("mail_read_message");
    if (action === "mail_read_message" && !next.includes(action)) next = next.filter((a) => !["mail_reply_message","mail_forward_message"].includes(a));
    onChange(available.filter((a) => next.includes(a)));
  };
  return <section className="connector-tool-section">
    <div className="connector-tool-heading">
      <h4 className="connector-section-label">{t("Tools")}</h4>
      <label><input type="checkbox" checked={allSelected} disabled={disabled || available.length === 0}
        ref={(input) => { if (input) input.indeterminate = count > 0 && !allSelected; }}
        onChange={(event) => onChange(event.currentTarget.checked ? [...available] : [])} />{t("Select all tools")}</label>
    </div>
    <details className="section-card connector-tool-list">
      <summary><span>{t(catalog ? "{enabled}/{total} tools selected" : "{enabled}/{total} tools enabled", { enabled: count, total: available.length })}</span><ChevronDown size={16}/></summary>
      {available.map((action) => {
        const label = actionLabel(action);
        return <div className="connector-tool-row" key={action}>
          <ConnectorToolCopy label={label} description={tools?.[action]?.[locale]} />
          <button type="button" role="switch" aria-label={label} aria-checked={selected.includes(action)} disabled={disabled} onClick={() => toggle(action)}><span/></button>
        </div>;
      })}
    </details>
  </section>;
}
