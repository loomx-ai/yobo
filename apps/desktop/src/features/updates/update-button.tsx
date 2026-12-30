import { useEffect, useState } from "react";
import { ArrowRight, Check, Download, LoaderCircle, RotateCcw } from "lucide-react";
import { Modal } from "../../components/modal";
import { useT } from "../../i18n";
import { getDesktop, type DesktopUpdate } from "../../platform/desktop";
import { Avatar } from "../bots/identity/avatar";
import { captureMigrationDraft } from "../devices/migration";
import "./update-button.css";

function megabytes(bytes: number) {
  return Number((bytes / 1_000_000).toFixed(1));
}

export function UpdateButton({ botId, address }: { botId: string; address: string }) {
  const t = useT();
  const updates = getDesktop()?.updates;
  const [state, setState] = useState<DesktopUpdate>();
  const [confirm, setConfirm] = useState<string>();
  const [details, setDetails] = useState(false);
  const [installed, setInstalled] = useState(() => sessionStorage.getItem("yobo-updated"));
  useEffect(() => updates?.subscribe(setState), [updates]);
  useEffect(() => {
    if (!installed) return;
    sessionStorage.removeItem("yobo-updated");
    const timer = window.setTimeout(() => setInstalled(null), 3200);
    return () => window.clearTimeout(timer);
  }, [installed]);
  useEffect(() => {
    if (state?.phase !== "ready") return;
    void updates?.finish(state.version, { botId, address, draft: captureMigrationDraft(address) ?? "" });
  }, [state, updates, botId, address]);
  if (!updates) return null;
  if (!state) return installed ? <div className="update-success" role="status">
    <Check size={16} aria-hidden="true" />{t("Updated to Yobo {version}", { version: installed })}
  </div> : null;

  const { phase, version, size, received = 0 } = state;
  const available = phase === "available";
  const downloading = phase === "downloading";
  const failed = phase === "failed";
  const percent = Math.floor(100 * received / size);
  const open = available && confirm === version;
  const label = available ? t("Download update · Yobo {version}", { version })
    : failed ? t("Update failed. Click to retry.")
    : downloading ? t("Downloading {percent}% · {received} / {size} MB", { percent, received: megabytes(received), size: megabytes(size) })
    : phase === "waiting" ? t("Yobo will restart when active work finishes.")
    : phase === "restarting" ? t("Restarting Yobo…") : t("Installing update…");
  function download() {
    setConfirm(undefined);
    setDetails(false);
    void updates?.download(version);
  }
  return <>
    <button type="button" className="icon-button update-button" data-phase={phase}
      aria-label={label} title={available ? label : undefined}
      aria-haspopup={available ? "dialog" : undefined} aria-expanded={available ? open : undefined}
      aria-disabled={!available && !failed && !downloading || undefined}
      onClick={() => {
        if (available) setConfirm(version);
        else if (failed) download();
        else if (downloading) setDetails(!details);
      }}
      onBlur={() => setDetails(false)}
      onKeyDown={event => { if (event.key === "Escape") setDetails(false); }}>
      {available ? <Download size={21} aria-hidden="true" />
        : failed ? <RotateCcw size={20} aria-hidden="true" />
        : downloading ? <span className="update-ring" role="progressbar" aria-label={t("Download update")} aria-valuenow={percent}>
          <svg width="32" height="32" viewBox="0 0 32 32" fill="none" stroke="currentColor" strokeWidth="2.5" aria-hidden="true">
            <circle cx="16" cy="16" r="14" opacity=".17" />
            <circle cx="16" cy="16" r="14" transform="rotate(-90 16 16)" strokeLinecap="round"
              pathLength="100" strokeDasharray={`${percent} 100`} />
          </svg>
          {percent}%
        </span>
        : <LoaderCircle size={20} className="spin" aria-hidden="true" />}
      {!available && <span className="update-label" data-pinned={details} aria-hidden="true">{label}</span>}
    </button>
    {open && <Modal headerless title={t("Update Yobo?")} className="update-modal" onClose={() => setConfirm(undefined)}>
      <div className="modal-content">
        <Avatar bot={{ id: "yobo", color: "purple" }} size={58} />
        <h2>{t("Update Yobo?")}</h2>
        <div className="update-version">{state.current} <ArrowRight size={14} /> {version} · {t("{size} MB", { size: megabytes(size) })}</div>
        <p>{t("Yobo will install the update and restart automatically after downloading.")}</p>
        <div className="update-actions">
          <button type="button" className="secondary" autoFocus onClick={() => setConfirm(undefined)}>{t("Later")}</button>
          <button type="button" className="primary" onClick={download}>{t("Download update")}</button>
        </div>
      </div>
    </Modal>}
  </>;
}
