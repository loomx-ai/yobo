import { useEffect, useRef, useState } from "react";
import { useT } from "../../i18n";
import { getDesktop, usageAction } from "../../platform/desktop";

export function Statistics({ surface }: { surface?: string }) {
  const t = useT();
  const api = getDesktop()?.statistics;
  const [status, setStatus] = useState<Awaited<ReturnType<NonNullable<typeof api>>>>();
  const [preview, setPreview] = useState("");
  const [error, setError] = useState(false);
  const [busy, setBusy] = useState(false);
  const revision = useRef(0);
  const inSettings = surface === undefined;
  useEffect(() => {
    const refresh = () => {
      const current = ++revision.current;
      setPreview("");
      void api?.(inSettings ? "status" : "ready").then(value => {
        if (current !== revision.current) return;
        setStatus(value);
        setError(false);
      }).catch(() => { if (current === revision.current) setError(true); });
    };
    refresh();
    window.addEventListener("statistics-change", refresh);
    return () => { revision.current++; window.removeEventListener("statistics-change", refresh); };
  }, [api, inSettings]);
  useEffect(() => {
    if (!surface || !status?.enabled || status.blocked) return;
    const page = () => usageAction(document.hidden ? "hidden" : `surface/${surface}`);
    const interact = (event: Event) => {
      if (event.isTrusted && !document.hidden && !(event instanceof KeyboardEvent && event.repeat)) usageAction("interaction");
    };
    page();
    const tick = window.setInterval(() => { if (!document.hidden) usageAction("foreground"); }, 60000);
    document.addEventListener("visibilitychange", page);
    document.addEventListener("pointerdown", interact);
    document.addEventListener("keydown", interact);
    return () => {
      window.clearInterval(tick);
      document.removeEventListener("visibilitychange", page);
      document.removeEventListener("pointerdown", interact);
      document.removeEventListener("keydown", interact);
    };
  }, [surface, status?.enabled, status?.blocked]);
  if (!inSettings || !api || (!status && !error)) return null;
  const change = async (op: "off" | "on" | "preview") => {
    const current = ++revision.current;
    setBusy(true);
    setError(false);
    setPreview("");
    try {
      const result = await api(op);
      if (current !== revision.current) return;
      if (op === "preview") setPreview(JSON.stringify(result, null, 2) || "");
      else { setStatus(result); window.dispatchEvent(new Event("statistics-change")); }
    } catch { if (current === revision.current) setError(true); }
    finally { setBusy(false); }
  };
  const description = t("Help improve Yobo by sharing feature usage, model usage, performance and error counts with PostHog in the US under a random ID. Chat and file contents are excluded.");
  const controls = <>
    {status?.blocked && <p>{t("Paused by environment settings.")}</p>}
    {(error || status?.invalid) && <p role="alert">{t("Statistics unavailable. Try again.")}</p>}
    <div className="statistics-actions">
      {status?.enabled && !status.blocked && <button type="button" className="text-button" aria-expanded={!!preview}
        disabled={busy} onClick={() => preview ? setPreview("") : void change("preview")}>
        {preview ? t("Hide payload") : t("View payload")}</button>}
    </div>
    {preview && <>
      <p>{t("Requests are sampled at 5% and generation attempts at 1%. Events include timestamps. PostHog sees the source IP. Retries expire after 24 hours. The cloud retention period is 3 months. Monthly cleanup can take about another month.")}</p>
      <p>{t("Turning this off clears local statistics. To request cloud deletion, copy the random ID below before turning this off and contact support@loomx.ai.")}</p>
      <pre>{preview}</pre>
    </>}
  </>;
  return <section className="settings-section" aria-labelledby="privacy-heading">
    <h4 id="privacy-heading">{t("Privacy")}</h4>
    <div className="section-card settings-group statistics">
      <div className="setting-row">
        <label htmlFor="statistics-switch">{t("Share usage statistics")}</label>
        <input id="statistics-switch" type="checkbox" role="switch" aria-describedby="statistics-description"
          checked={!!status?.enabled} disabled={busy || !!status?.unavailable || (status?.blocked && !status.enabled)}
          onChange={event => void change(event.target.checked ? "on" : "off")} />
      </div>
      <p id="statistics-description">{status?.unavailable ? t("Usage statistics are disabled in this version.") :
        <>{description} {t("Turning this off stops reporting and clears statistics on this device.")}</>}</p>
      {controls}
    </div>
  </section>;
}
