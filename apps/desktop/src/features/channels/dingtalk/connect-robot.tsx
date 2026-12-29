import { useId, useRef, useState, type FormEvent } from "react";
import { ArrowUpRight, X } from "lucide-react";
import { api } from "../../../../../shared/api";
import type { Bot, DingTalkAccount as Account } from "../../../../../shared/schema";
import { IconButton } from "../../../components/icon-button";
import { useErrorT, useT } from "../../../i18n";
import { dingTalkPath } from "./channel-model";
import { ChannelHeading, Field } from "./settings-fields";

export function ConnectRobot({ bot, replace, onBack, onConnected }: { bot?: Bot; replace?: Account; onBack: () => void; onConnected: (a: Account) => void }) {
  const t = useT();
  const errorText = useErrorT();
  const [helpOpen, setHelpOpen] = useState(false);
  const helpId = useId();
  const helpToggle = useRef<HTMLButtonElement>(null);
  const closeHelp = () => { setHelpOpen(false); helpToggle.current?.focus({ preventScroll: true }); };
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const [clientId, setClientId] = useState(replace?.clientId || "");
  const [secret, setSecret] = useState("");
  const submit = async (event: FormEvent) => {
    event.preventDefault();
    if (replace && clientId.trim() !== replace.clientId && !window.confirm(t("Switch to another robot? Set its sender permissions and enable groups again."))) return;
    setBusy(true);
    setError("");
    try {
      const a = await api<Account>(dingTalkPath, { clientId, secret, bot: bot?.id || "", replace: replace?.id || "" });
      setSecret("");
      onConnected(a);
    } catch (e) { setError((e as Error).message); }
    finally { setBusy(false); }
  };
  return <>
    <ChannelHeading title={t("Use an existing DingTalk robot")} onBack={onBack} />
    {bot && <p className="muted">{t("Default Bot")} · {bot.name}</p>}
    {error && <p className="error-text" role="alert">{errorText(error)}</p>}
    <div className="dingtalk-credentials" onKeyDown={(e) => {
      if (e.key === "Escape" && helpOpen) {
        e.preventDefault();
        e.stopPropagation();
        closeHelp();
      }
    }}>
      <form className="dingtalk-form" onSubmit={(e) => void submit(e)}>
        <div className="dingtalk-field">
          <div className="dingtalk-credential-label">
            <label htmlFor={helpId + "-client-id"}>{t("Client ID")}</label>
            <button type="button" className="dingtalk-credential-link" ref={helpToggle}
              aria-expanded={helpOpen} aria-controls={helpId} onClick={() => setHelpOpen(!helpOpen)}>
              {t("Where are the credentials?")}
            </button>
          </div>
          <input id={helpId + "-client-id"} value={clientId} onChange={(e) => setClientId(e.target.value)} required autoComplete="off" />
        </div>
        <Field label={t("Client Secret")}><input type="password" value={secret} onChange={(e) => setSecret(e.target.value)} required autoComplete="new-password" /></Field>
        <div className="dingtalk-actions"><button className="primary" disabled={busy}>{t("Connect")}</button></div>
      </form>
      <aside className="dingtalk-credential-help" id={helpId} aria-labelledby={helpId + "-title"} hidden={!helpOpen}>
        <header>
          <h4 id={helpId + "-title"}>{t("Find app credentials")}</h4>
          <IconButton icon={X} label={t("Close credential help")} onClick={closeHelp} />
        </header>
        <ol>
          <li>{t("In the DingTalk Developer Console, select the app that owns the robot.")}</li>
          <li>{t("On the credentials page, copy the Client ID and Client Secret.")}</li>
        </ol>
        <a className="dingtalk-credential-link" href="https://open-dev.dingtalk.com/" target="_blank" rel="noreferrer">
          {t("Open DingTalk Developer Console")} <ArrowUpRight size={13} aria-hidden="true" />
        </a>
        <details>
          <summary>{t("Trouble connecting or receiving messages?")}</summary>
          <p>{t("Check that the app has a robot enabled in Stream mode, is published, and is visible to the people who will use it.")}</p>
        </details>
      </aside>
    </div>
  </>;
}
