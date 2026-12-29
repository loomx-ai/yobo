import { useState } from "react";
import { ChevronDown } from "lucide-react";
import type { ConnectorSetup } from "../../../../../shared/schema";
import { useSearchMatcher, useT } from "../../../i18n";
import { useConnectorLocale } from "../connector-copy";
import { isWriteAction, useActionLabel } from "../permissions/connector-access";
import { ConnectorToolCopy } from "../permissions/tool-copy";

export function ConnectorToolPreview({ actions, tools, summary }: {
  actions: string[];
  tools?: ConnectorSetup["tools"];
  summary: string;
}) {
  const t = useT();
  const locale = useConnectorLocale();
  const actionLabel = useActionLabel();
  const [search, setSearch] = useState("");
  const term = search.trim();
  const matches = useSearchMatcher(term);
  const rows = actions.map((id) => ({
    id,
    label: actionLabel(id),
    description: tools?.[id]?.[locale],
  })).filter(({ id, label, description }) => matches(id, label, description));
  return <details className="section-card connector-tool-list">
    <summary><span>{summary}</span><ChevronDown size={15}/></summary>
    {actions.length > 12 && <div className="connector-tool-search"><input type="search" aria-label={t("Search tools")} placeholder={t("Search tools")} value={search} onChange={(e) => setSearch(e.target.value)}/></div>}
    {rows.map(({ id, label, description }) => <div className="connector-tool-row" key={id}>
      <ConnectorToolCopy label={label} description={description} />
      <small>{t(isWriteAction(id) ? "Write" : "Read")}</small>
    </div>)}
    {term && !rows.length && <p className="connector-tool-search">{t("No matching tools.")}</p>}
  </details>;
}
