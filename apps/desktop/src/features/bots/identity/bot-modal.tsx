import { useState, useRef, useEffect } from "react";
import type { Bot } from "../../../../../shared/schema";
import { agents } from "../../../agents";
import { Modal } from "../../../components/modal";
import { Select } from "../../../components/select";
import { AgentIcon } from "../../../components/agent-icon";
import { AvatarColors, BOT_COLORS } from "./avatar";
import { AvatarEditor, type AvatarSource } from "./avatar-editor";
import { useT, useErrorT } from "../../../i18n";

type BotDestination = { value: string; label: string; online: boolean; engines: string[]; defaultEngine: string };

export function BotModal({
  initial,
  defaultBot,
  defaultEngine,
  avatarSource,
  onClose,
  onSave,
  destinations = [],
  saveError,
}: {
  initial: Bot | null;
  defaultBot?: Bot;
  defaultEngine: string;
  avatarSource: (device: string) => AvatarSource;
  onClose: () => void;
  onSave: (b: Bot, destination: string) => Promise<void>;
  destinations?: BotDestination[];
  saveError?: string;
}) {
  const t = useT();
  const errorT = useErrorT();
  const [b, setB] = useState<Bot>(
    () =>
      initial || {
        id: crypto.randomUUID().replaceAll("-", ""),
        name: "",
        role: "",
        instructions: "",
        engine: defaultBot?.engine || defaultEngine,
        model: defaultBot?.model || "",
        reasoningEffort: defaultBot?.reasoningEffort || "",
        serviceTier: defaultBot?.serviceTier || "",
        color: BOT_COLORS[Math.floor(Math.random() * BOT_COLORS.length)].value,
      },
  );
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const [device, setDevice] = useState("");
  const [deviceAgents, setDeviceAgents] = useState<Record<string, string>>({});
  const destination = destinations.find((entry) => entry.value === device);
  const selectedAgent = deviceAgents[device];
  const agent = device ? selectedAgent && destination?.engines.includes(selectedAgent) ? selectedAgent : destination?.defaultEngine ?? "" : b.engine;
  const agentDetails = agents.find(({ engine }) => engine === b.engine);
  const cannotCreate = !!device && (!destination?.online || !destination.engines.includes(agent));
  const nameInput = useRef<HTMLInputElement>(null);
  useEffect(() => {
    nameInput.current?.focus();
    nameInput.current?.select();
  }, []);
  return (
    <Modal title={initial ? t("Edit Bot") : t("Create Bot")} onClose={() => { if (!busy) onClose(); }} closeOnBackdrop={!busy}>
      <form
        className="modal-content bot-form"
        onSubmit={(e) => {
          e.preventDefault();
          if (busy || cannotCreate || !b.name.trim()) return;
          setError("");
          setBusy(true);
          void onSave({ ...b, name: b.name.trim(), engine: agent }, device)
            .catch((e) => setError(e.message))
            .finally(() => setBusy(false));
        }}
      >
        <div className="bot-form-avatar">
          <AvatarEditor key={device} bot={{ ...b, engine: agent }} inForm visible={!busy}
            source={avatarSource(device)} onSave={async (change) => setB((previous) => ({ ...previous, ...change }))} />
        </div>
        <input
          className="bot-name"
          aria-label={t("Name")}
          required
          maxLength={30}
          ref={nameInput}
          value={b.name}
          onChange={(e) => setB({ ...b, name: e.target.value })}
          placeholder={t("Give your Bot a name")}
        />
        {!b.avatar && <AvatarColors value={b.color} onChange={(color) => setB({ ...b, color })} disabled={busy} />}
        {!initial && (destinations.length > 0 || !!device) && <label>
          {t("Owning device")}
          <Select label={t("Owning device")} value={device} disabled={busy} onChange={setDevice}
            options={[{ value: "", label: t("This device") }, ...destinations.map((entry) => ({
              value: entry.value, label: entry.online ? entry.label : `${entry.label} · ${t("Offline")}`,
            }))]} />
        </label>}
        <label>
          {t("Agent")}
          <Select
            label={t("Agent")}
            value={agent}
            disabled={busy || !!device && !destination?.online}
            options={agents.filter(({ engine }) => !device || destination?.engines.includes(engine))
              .map(({ engine, name }) => ({ value: engine, label: t(name), icon: <AgentIcon engine={engine} size={18} /> }))}
            onChange={(engine) => {
              if (device) setDeviceAgents({ ...deviceAgents, [device]: engine });
              else if (engine !== b.engine)
                setB({ ...b, engine, model: "", reasoningEffort: "", serviceTier: "" });
            }}
          />
        </label>
        {!!device && !destination?.online && <p className="muted" role="status">{t("The owning device is offline.")}</p>}
        {!!device && destination?.online && !destination.engines.length && <p className="muted" role="status">{t("No Agent is ready on this device.")}</p>}
        {initial && (
          <details className="bot-advanced">
            <summary>{t("Role and more settings")}</summary>
            <label>
              {t("Role")}
              <input
                maxLength={80}
                value={b.role}
                onChange={(e) => setB({ ...b, role: e.target.value })}
                placeholder={t("For example: research and writing")}
              />
            </label>
            <label>
              {t("Model")}
              <span className="subtle">{t("Optional")}</span>
              <input
                value={b.model}
                onChange={(e) => setB({ ...b, model: e.target.value, reasoningEffort: "" })}
                placeholder={t(agentDetails?.defaultModel ?? "Default model")}
              />
            </label>
            <label>
              {t("Bio")}
              <textarea
                rows={4}
                value={b.instructions}
                onChange={(e) => setB({ ...b, instructions: e.target.value })}
                placeholder={t("What should this Bot do, and how should it work?")}
              />
            </label>
          </details>
        )}
        {(error || saveError) && <p className="error-text" role="alert">{error ? errorT(error) : saveError}</p>}
        <div className="form-footer">
          <button type="button" className="secondary" onClick={onClose} disabled={busy}>
            {t("Cancel")}
          </button>
          <button className="primary" disabled={busy || cannotCreate || !b.name.trim()}>
            {busy ? t("Saving…") : initial ? t("Save changes") : t("Create Bot")}
          </button>
        </div>
      </form>
    </Modal>
  );
}
