import { useEffect, useState } from "react";
import type { ConnectorApp } from "../../../../../shared/schema";
import { useT } from "../../../i18n";
import { getDesktop, type MacAppPermission } from "../../../platform/desktop";

export const macApp: ConnectorApp = {
  id: "this-mac", name: "This Mac", description: "Check this Mac’s privacy permissions for Yobo.",
  installed: false, notice: "", actions: [],
};

export function DeviceAccess() {
  const t = useT();
  const [status, setStatus] = useState<Record<MacAppPermission, string> | null>();
  const [error, setError] = useState(false);
  useEffect(() => {
    let live = true;
    const check = () => void getDesktop()?.macAppAccess?.().then((next) => {
      if (live) { setStatus(next); setError(false); }
    }).catch(() => { if (live) setError(true); });
    check();
    window.addEventListener("focus", check);
    return () => { live = false; window.removeEventListener("focus", check); };
  }, []);
  return <section className="connector-detail-section">
    <h4 className="connector-section-label">{t("Device access")}</h4>
    <div className="section-card">
      {(["screen", "accessibility"] as const).map((permission) => <div key={permission} className="connector-account connector-account-header">
        <strong className="connector-grow">{t(permission === "screen" ? "Screen recording" : "Accessibility")}</strong>
        <span className="connector-account-status">{t(status === undefined && !error ? "Checking…" :
          !status || status[permission] === "unknown" ? "Status unavailable" :
          status[permission] === "granted" ? "Allowed" : status[permission] === "restricted" ? "Restricted" : "Not allowed")}</span>
        <button className="connector-pill" onClick={() => void getDesktop()?.macAppSettings?.(permission).catch(() => setError(true))}>{t("Open System Settings")}</button>
      </div>)}
    </div>
    <p className="connector-muted">{t("These settings are managed by macOS. They do not give Bots screen or accessibility tools.")}</p>
    {error && <p role="alert" className="connector-error">{t("Couldn't read or open macOS privacy settings.")}</p>}
  </section>;
}
