import { Quote, X } from "lucide-react";
import type { MessageQuote as QuoteData } from "../../../../shared/schema";
import { useT } from "../../i18n";

export function quoteSourceName(role: string | undefined, me: string, bot: string) {
  return role === "user" ? me : role === "assistant" ? bot : "";
}

export function MessageQuote({ quote, source, onLocate, onRemove }: {
  quote: QuoteData;
  source: string;
  onLocate?: () => void;
  onRemove?: () => void;
}) {
  const t = useT();
  const excerpt = <>
    <Quote size={14} aria-hidden="true" />
    {source && <strong>{source}</strong>}
    <span>{quote.text.replace(/\s+/gu, " ").trim()}</span>
  </>;
  return <div className="message-quote">
    {onLocate
      ? <button className="quote-preview" type="button" title={t("Go to quoted message")} onClick={onLocate}>{excerpt}</button>
      : <div className="quote-preview">{excerpt}</div>}
    {onRemove && <button className="quote-remove icon-button" type="button" title={t("Remove quote")} aria-label={t("Remove quote")} onClick={onRemove}><X size={14} /></button>}
  </div>;
}
