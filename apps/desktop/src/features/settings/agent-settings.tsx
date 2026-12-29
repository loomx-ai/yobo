import { useEffect, useRef, useState } from "react";
import { ArrowLeft, ChevronRight, Download, ExternalLink, LoaderCircle, RefreshCw, Search } from "lucide-react";
import type { Runtime, Settings } from "../../../../shared/schema";
import { runtimeLabels } from "../../../../shared/status";
import { agents } from "../../agents";
import { AgentIcon } from "../../components/agent-icon";
import { IconButton } from "../../components/icon-button";
import { useErrorT, useSearchMatcher, useT } from "../../i18n";
import { getDesktop } from "../../platform/desktop";

export function AgentSettings({ settings, runtimes, selected, onSelect, onUpdate, onFlush, onRefresh, onPrepare, onError, onKey }: {
  settings: Settings;
  runtimes: Runtime[];
  selected?: string;
  onSelect: (engine?: string) => void;
  onUpdate: (patch: Partial<Settings>, debounce?: boolean) => void;
  onFlush: () => void;
  onRefresh: () => void;
  onPrepare: (engine: string) => void;
  onError: (error: string) => void;
  onKey: (key: string) => Promise<void>;
}) {
  const t = useT();
  const errorText = useErrorT();
  const desktop = getDesktop();
  const [query, setQuery] = useState("");
  const [key, setKey] = useState("");
  const [busy, setBusy] = useState(false);
  const [notice, setNotice] = useState("");
  const headingRef = useRef<HTMLHeadingElement>(null);
  const cardRefs = useRef(new Map<string, HTMLButtonElement>());
  const runtime = runtimes.find((r) => r.engine === selected);
  const activeEngine = runtime?.engine;
  useEffect(() => {
    if (!activeEngine) return;
    const frame = requestAnimationFrame(() => headingRef.current?.focus());
    return () => cancelAnimationFrame(frame);
  }, [activeEngine]);
  const activeAgent = agents.find((agent) => agent.engine === activeEngine);
  const pathKey = activeAgent?.pathKey;
  const external = activeAgent && "setup" in activeAgent ? activeAgent : undefined;
  const antigravity = activeEngine === "antigravity";
  const opencode = activeEngine === "opencode";
  const windowsQoder = activeEngine === "qoder" && desktop?.platform === "win32";
  const requiresSetup = !!runtime && ["missing", "failed", "incompatible"].includes(runtime.status);
  const matches = useSearchMatcher(query);
  const rows = runtimes.map((runtime) => {
    const agent = agents.find(({ engine }) => engine === runtime.engine);
    return { runtime, name: agent?.name ?? runtime.engine, searchTerms: agent?.searchTerms };
  });
  const visible = rows.filter(({ runtime, name, searchTerms }) => matches(`${name} ${runtime.engine}`, searchTerms));
  const back = () => {
    onFlush();
    onSelect(undefined);
    setKey("");
    setNotice("");
    requestAnimationFrame(() => { if (selected) cardRefs.current.get(selected)?.focus(); });
  };
  const signIn = () => {
    if (!runtime || busy) return;
    if (!desktop) {
      setNotice(t(runtime.engine === "qoder"
        ? "Run qoder login in a terminal, then detect agents again."
        : "Run codex login in a terminal, then detect agents again."));
      return;
    }
    setBusy(true);
    void (runtime.engine === "qoder" ? desktop.loginQoder() : desktop.loginCodex())
      .then((result) => {
        if (result.error) onError(result.error);
        else onRefresh();
      })
      .catch((error) => onError(error.message))
      .finally(() => setBusy(false));
  };

  return <>
    <div className="settings-heading settings-detail-heading">
      {runtime && <IconButton icon={ArrowLeft} label={t("Back to agents")} onClick={back} />}
      <h3 id="agent-settings-heading" ref={headingRef} tabIndex={-1}>{rows.find((row) => row.runtime === runtime)?.name ?? t("Agent")}</h3>
      {(!runtime || external || antigravity || opencode || windowsQoder) && <IconButton icon={RefreshCw} label={t("Detect agents again")} onClick={onRefresh} />}
    </div>
    {runtime ? (
      <section className="agent-details" aria-labelledby="agent-settings-heading">
        <div className="agent-detail-row">
          <span className="agent-detail-label">{t("Version")}</span>
          <div className="agent-detail-value">
            <span>{runtime.version || t("Not prepared")}</span>
            {requiresSetup && !opencode && !external && (antigravity ? (
              <a className="secondary agent-download" href="https://antigravity.google/download/" target="_blank" rel="noopener noreferrer">
                {t("Get Antigravity CLI")}<ExternalLink size={13} />
              </a>
            ) : pathKey && settings[pathKey] ? (
              <button className="secondary" onClick={() => onUpdate({ [pathKey]: "" })}>
                {t("Clear path and detect again")}
              </button>
            ) : !windowsQoder && (
              <button className="secondary" onClick={() => onPrepare(runtime.engine)}>
                <Download size={14} />{t("Set up a compatible version")}
              </button>
            ))}
          </div>
        </div>
        {runtime.progress && <p className="agent-feedback" role="status">{errorText(runtime.progress)}</p>}
        {runtime.error && <p className="agent-feedback error-text" role="alert">{errorText(runtime.error)}</p>}
        {opencode && runtime.status !== "ready" && !runtime.error && (
          <p className="agent-feedback" role="status">{t("Install OpenCode V2 yourself. Yobo does not download it.")}</p>
        )}
        <div className="agent-detail-row">
          <span className="agent-detail-label">{t("Account")}</span>
          {external ? (
            <span>{t("Managed by the CLI")}</span>
          ) : opencode ? (
            <span>{runtime.authenticated ? t("Uses the models configured in OpenCode") : t("Not prepared")}</span>
          ) : runtime.authenticated ? <span className="success-text">{t("Connected")}</span> : antigravity ? (
            <span className="agent-detail-value">
              {runtime.status === "authentication_required" ? t("Run agy acp --login in a terminal, then detect agents again.") : t("Not connected")}
            </span>
          ) : runtime.engine === "deepseek" ? (
            <form className="agent-key-form" onSubmit={(event) => {
              event.preventDefault();
              if (busy || !key.trim()) return;
              setBusy(true);
              void onKey(key).then(() => { setKey(""); onRefresh(); })
                .catch((error) => onError(error.message)).finally(() => setBusy(false));
            }}>
              <input type="password" autoComplete="off" aria-label={t("DeepSeek API Key")}
                placeholder={t("DeepSeek API Key")} value={key} onChange={(event) => setKey(event.target.value)} />
              <button className="secondary" disabled={!key.trim() || busy}>{t("Connect")}</button>
            </form>
          ) : (
            <button className="secondary" onClick={signIn} disabled={busy}>
              {busy && <LoaderCircle className="spin" size={13} />}
              {t(runtime.engine === "qoder" ? "Sign in to Qoder" : "Sign in to Codex")}<ExternalLink size={13} />
            </button>
          )}
        </div>
        {external && runtime.status !== "ready" && <p className="agent-feedback">{external.setup}</p>}
        {(opencode || external) && (
          <p className="agent-feedback">{t("This agent has no automatic reviewer. In Automatic mode every request still needs your approval.")}</p>
        )}
        {(pathKey || external) && <label className="agent-path">
          {t("Path")}
          <input aria-label={t("Executable path")} value={(pathKey ? settings[pathKey] : settings.acpPaths?.[runtime.engine]) || ""}
            placeholder={runtime.path || t("Detect local installation automatically")}
            onChange={(event) => onUpdate(pathKey ? { [pathKey]: event.target.value }
              : { acpPaths: { ...settings.acpPaths, [runtime.engine]: event.target.value } }, true)} onBlur={onFlush} />
        </label>}
        {notice && <p className="agent-feedback" role="status">{notice}</p>}
      </section>
    ) : <>
      <label className="agent-search">
        <Search size={15} aria-hidden="true" />
        <input type="search" aria-label={t("Search agents")} placeholder={t("Search agents…")}
          value={query} onChange={(event) => setQuery(event.target.value)} />
      </label>
      <div className="agent-grid">
        {visible.map(({ runtime: r, name }) => (
          <button type="button" className="section-card agent-card" key={r.engine} aria-label={name}
            aria-describedby={`agent-status-${r.engine}`} title={name}
            ref={(node) => { if (node) cardRefs.current.set(r.engine, node); else cardRefs.current.delete(r.engine); }}
            onClick={() => {
              onSelect(r.engine);
              setNotice("");
            }}>
            <span className={"engine-logo " + r.engine} aria-hidden="true">
              <AgentIcon engine={r.engine} size={21} />
            </span>
            <span className="agent-identity"><strong>{name}</strong><small>{r.version || t("Not prepared")}</small></span>
            <span className="agent-card-actions">
              <span id={`agent-status-${r.engine}`} className={"agent-status " + r.status}>
                {["detecting", "installing"].includes(r.status) ? <LoaderCircle className="spin" size={11} /> : <span className="agent-status-dot" />}
                {t(runtimeLabels[r.status] || "Not prepared")}
              </span>
              <ChevronRight size={14} aria-hidden="true" />
            </span>
          </button>
        ))}
      </div>
      {!visible.length && <p className="agent-empty" role="status">{t("No matching agents")}</p>}
    </>}
  </>;
}
