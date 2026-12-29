import { useEffect, useRef, useState } from "react";
import { LoaderCircle, Sparkles } from "lucide-react";
import { api } from "../../../../../shared/api";
import type { AvatarResult } from "../../../../../shared/schema";
import { agents } from "../../../agents";
import { AgentIcon } from "../../../components/agent-icon";
import { Select } from "../../../components/select";
import { useT } from "../../../i18n";
import { Avatar } from "./avatar";
import type { AvatarBot, AvatarSource } from "./avatar-editor";
import { defaultAvatarAgent, nativeImage, decodeAvatar, encodeAvatar } from "./avatar-image";

export function AvatarGenerator({ bot, source, saving, onUse }: {
  bot: AvatarBot; source: AvatarSource; saving: boolean; onUse: (avatar: string) => void;
}) {
  const t = useT();
  const connection = Array.isArray(source) ? undefined : source.connection;
  const path = !Array.isArray(source) && source.botId ? "/bot-avatars?botId=" + encodeURIComponent(source.botId) : "/bot-avatars";
  const [remote, setRemote] = useState<string[]>();
  const [choice, setChoice] = useState("");
  const [prompt, setPrompt] = useState(() => [bot.name.trim(), bot.role?.trim()].filter(Boolean).join(" · ").slice(0, 500));
  const [results, setResults] = useState<string[]>([]);
  const [selected, setSelected] = useState(0);
  const [failure, setFailure] = useState<"native" | "svg" | "">("");
  const [working, setWorking] = useState(false);
  const task = useRef<AbortController | null>(null);
  useEffect(() => {
    const controller = new AbortController();
    if (connection) {
      void connection.json<string[]>(path, undefined, controller.signal)
        .then((value) => { if (!controller.signal.aborted) setRemote(value); })
        .catch(() => { if (!controller.signal.aborted) setRemote([]); });
    }
    return () => { controller.abort(); task.current?.abort(); };
  }, [connection, path]);
  const available = Array.isArray(source) ? source : remote;
  const options = agents.filter((a) => available?.includes(a.engine)).map(({ engine, name }) => ({
    value: engine, label: t(name) + " · " + (nativeImage(engine) ? t("Image generation") : t("SVG drawing")),
    icon: <AgentIcon engine={engine} size={16} />,
  }));
  const engine = choice && available?.includes(choice) ? choice : defaultAvatarAgent(bot.engine ?? "", available ?? []);
  const busy = saving || working;
  const canGenerate = !!engine && !!prompt.trim() && !busy;
  const generate = async (svg = !nativeImage(engine)) => {
    if (!canGenerate || task.current) return;
    const controller = new AbortController();
    task.current = controller;
    setFailure("");
    setWorking(true);
    const body = { engine, prompt: prompt.trim(), svg };
    try {
      const { image } = connection
        ? await connection.json<AvatarResult>(path, body, controller.signal)
        : await api<AvatarResult>(path, body, "POST", controller.signal);
      if (!image.startsWith(svg ? "data:image/svg+xml;base64," : "data:image/png;base64,")) throw Error("Invalid avatar");
      const avatar = encodeAvatar(await decodeAvatar(image));
      if (!controller.signal.aborted) {
        setResults((items) => [...items, avatar]);
        setSelected(results.length);
      }
    } catch {
      if (!controller.signal.aborted) setFailure(svg ? "svg" : "native");
    } finally {
      if (!controller.signal.aborted) {
        task.current = null;
        setWorking(false);
      }
    }
  };
  const preview = results[selected];
  return <div className="avatar-generator">
    <div className="avatar-preview" aria-busy={working}>
      <Avatar bot={preview ? { id: bot.id, avatar: preview } : bot} size={112} />
      {working && <span role="status"><LoaderCircle size={22} />{t("Generating…")}</span>}
    </div>
    {results.length > 1 && <div className="avatar-candidates">
      {results.map((avatar, i) => <button type="button" key={i} aria-label={t("Avatar {number}", { number: i + 1 })}
        aria-pressed={i === selected} disabled={busy} onClick={() => setSelected(i)}>
        <Avatar bot={{ id: bot.id, avatar }} size={34} />
      </button>)}
    </div>}
    <textarea maxLength={500} rows={3} aria-label={t("Avatar description")} disabled={busy}
      placeholder={t("Describe the avatar you want")} value={prompt}
      onChange={(e) => { setPrompt(e.target.value); setFailure(""); }} />
    {options.length > 1
      ? <Select value={engine} label={t("Avatar Agent")} disabled={busy} options={options}
          onChange={(next) => { setChoice(next); setFailure(""); }} />
      : <div className="avatar-agent">{options.length ? <>{options[0].icon}{options[0].label}</>
        : available ? t("No Agent is ready on this device.") : t("Loading…")}</div>}
    {failure && <div role="alert" className="error-text">
      {t("Avatar generation failed.")}
      {failure === "native" && <button className="avatar-link" type="button" disabled={!canGenerate}
        onClick={() => void generate(true)}>{t("Draw with SVG instead")}</button>}
    </div>}
    <div className="avatar-actions">
      {working ? <button type="button" className="secondary" onClick={() => {
        task.current?.abort(); task.current = null; setWorking(false);
      }}>{t("Cancel")}</button> : <>
        <button type="button" className={preview ? "secondary" : "primary"} disabled={!canGenerate} onClick={() => void generate()}>
          {!preview && <Sparkles size={15} />}{preview ? t("Generate another") : t("Generate")}
        </button>
        {preview && <button type="button" className="primary" disabled={saving} onClick={() => onUse(preview)}>{t("Use avatar")}</button>}
      </>}
    </div>
  </div>;
}
