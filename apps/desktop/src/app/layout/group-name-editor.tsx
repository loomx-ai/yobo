import { useEffect, useRef, useState } from "react";
import { Check, X } from "lucide-react";
import { useErrorT, useT } from "../../i18n";

export function GroupNameEditor({ name, onSave, onDone }: {
  name: string;
  onSave: (name: string) => Promise<void>;
  onDone: (restoreFocus: boolean) => void;
}) {
  const t = useT();
  const errorT = useErrorT();
  const [draft, setDraft] = useState(name);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const finishing = useRef(false);
  const original = useRef(name);
  const input = useRef<HTMLInputElement>(null);
  useEffect(() => {
    input.current?.focus({ preventScroll: true });
    input.current?.select();
    input.current?.scrollIntoView({ block: "nearest" });
  }, []);
  const finish = async (action: "save" | "blur" | "cancel") => {
    if (finishing.current) return;
    finishing.current = true;
    const value = draft.trim();
    if (action !== "cancel" && value && value !== original.current && value !== name) {
      setBusy(true);
      setError("");
      try {
        await onSave(value);
      } catch (e) {
        finishing.current = false;
        setBusy(false);
        setError((e as Error).message);
        return;
      }
    }
    onDone(action !== "blur");
  };
  return <div className="group-name-editor"
    onBlur={(e) => { if (!e.currentTarget.contains(e.relatedTarget)) void finish("blur"); }}
    onKeyDown={(e) => {
      if (e.nativeEvent.isComposing || e.keyCode === 229) return;
      if (e.key === "Enter" && e.target === input.current) {
        e.preventDefault();
        void finish("save");
      } else if (e.key === "Escape") {
        e.preventDefault();
        e.stopPropagation();
        void finish("cancel");
      }
    }}>
    <input ref={input} className="group-name-input" aria-label={t("Group name")} maxLength={30}
      value={draft} readOnly={busy} aria-busy={busy} aria-invalid={!!error}
      onChange={(e) => { setDraft(e.target.value); setError(""); }} />
    <button className="icon-button group-save" type="button" title={t("Save")} aria-label={t("Save")} disabled={busy}
      onMouseDown={(e) => e.preventDefault()} onClick={() => void finish("save")}><Check size={16} /></button>
    <button className="icon-button" type="button" title={t("Cancel")} aria-label={t("Cancel")} disabled={busy}
      onMouseDown={(e) => e.preventDefault()} onClick={() => void finish("cancel")}><X size={16} /></button>
    {error && <p className="error-text" role="alert">{errorT(error)}</p>}
  </div>;
}
