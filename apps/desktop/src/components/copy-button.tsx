import { useEffect, useState } from "react";
import { Check, Copy } from "lucide-react";
import { copyText } from "../platform/clipboard";
import { useT } from "../i18n";

export function CopyButton({ text, label, onError, compact = false, className = compact ? undefined : "secondary" }: {
  text: string;
  label: string;
  onError: () => void;
  compact?: boolean;
  className?: string;
}) {
  const t = useT();
  const [copied, setCopied] = useState(false);
  useEffect(() => {
    setCopied(false);
  }, [text]);
  return (
    <button
      type="button"
      className={className}
      title={label}
      aria-label={copied ? t("Copied") : label}
      onMouseLeave={() => setCopied(false)}
      onBlur={() => setCopied(false)}
      onClick={async (event) => {
        const button = event.currentTarget;
        try {
          await copyText(text);
          setCopied(button.matches(":hover, :focus-visible:not(:where([data-pointer-input] *))"));
        } catch {
          setCopied(false);
          onError();
        }
      }}
    >
      {copied ? <Check size={compact ? 16 : 14} /> : <Copy size={compact ? 16 : 14} />}
      {!compact && label}
    </button>
  );
}
