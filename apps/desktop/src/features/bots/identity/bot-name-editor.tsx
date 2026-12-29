import { useState, useRef, useEffect } from "react";
import type { Bot } from "../../../../../shared/schema";
import { useT, useErrorT } from "../../../i18n";
export function BotNameEditor({
  bot,
  visible,
  onSave,
}: {
  bot: Pick<Bot, "name">;
  visible: boolean;
  onSave: (name: string) => Promise<void>;
}) {
  const t = useT();
  const errorT = useErrorT();
  const [editing, setEditing] = useState(false);
  const [name, setName] = useState(bot.name);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const saving = useRef(false);
  const cancelled = useRef(false);
  const input = useRef<HTMLInputElement>(null);
  const trigger = useRef<HTMLButtonElement>(null);
  useEffect(() => {
    if (editing) {
      input.current?.focus();
      input.current?.setSelectionRange(name.length, name.length);
    }
  }, [editing]);
  useEffect(() => {
    if (!visible) setEditing(false);
  }, [visible]);
  const save = async () => {
    if (saving.current || cancelled.current) return;
    const trimmed = name.trim();
    if (!trimmed || trimmed === bot.name) {
      setEditing(false);
      return;
    }
    saving.current = true;
    setBusy(true);
    setError("");
    try {
      await onSave(trimmed);
      setEditing(false);
    } catch (e) {
      setError((e as Error).message);
    } finally {
      saving.current = false;
      setBusy(false);
    }
  };
  return (
    <div className="bot-name-editor">
      {editing ? (
        <span className="bot-name-field">
          <span className="bot-name-measure" aria-hidden="true">
            {name || t("Name")}
          </span>
          <input
            ref={input}
            className="bot-name-input"
            aria-label={t("Bot name")}
            placeholder={t("Name")}
            aria-invalid={!!error}
            aria-describedby={error ? "bot-name-error" : undefined}
            maxLength={30}
            value={name}
            readOnly={busy}
            aria-busy={busy}
            onChange={(e) => {
              setName(e.target.value);
              setError("");
            }}
            onBlur={() => void save()}
            onKeyDown={(e) => {
              if (e.nativeEvent.isComposing) return;
              if (e.key === "Enter") {
                e.preventDefault();
                void save();
              } else if (e.key === "Escape") {
                e.preventDefault();
                e.stopPropagation();
                if (saving.current) return;
                cancelled.current = true;
                setEditing(false);
                requestAnimationFrame(() => trigger.current?.focus());
              }
            }}
          />
        </span>
      ) : (
        <h2>
          <button
            ref={trigger}
            type="button"
            className="bot-name-edit"
            title={t("Edit name")}
            aria-label={t("Edit Bot name")}
            onClick={() => {
              cancelled.current = false;
              setName(bot.name);
              setError("");
              setEditing(true);
            }}
          >
            {bot.name}
          </button>
        </h2>
      )}
      {editing && error && (
        <p id="bot-name-error" className="error-text" role="alert">
          {errorT(error)}
        </p>
      )}
    </div>
  );
}
