import { useEffect, useRef, useState } from "react";
import { ChevronRight, LoaderCircle, RefreshCw, Search } from "lucide-react";
import type { Runtime, Settings } from "../../../../shared/schema";
import { api } from "../../../../shared/api";
import { runtimeLabels } from "../../../../shared/status";
import { agents } from "../../agents";
import { AgentIcon } from "../../components/agent-icon";
import { IconButton } from "../../components/icon-button";
import { useSearchMatcher, useT } from "../../i18n";
import { AgentSetup, keyProviders } from "./agent-setup";

export function AgentSettings({ settings, runtimes, selected, onSelect, onUpdate, onFlush, onRefresh, onPrepare, onError, onKey }: {
  settings: Settings;
  runtimes: Runtime[];
  selected?: string;
  onSelect: (engine?: string) => void;
  onUpdate: (patch: Partial<Settings>, debounce?: boolean) => Promise<void> | undefined;
  onFlush: () => void;
  onRefresh: () => Promise<unknown>;
  onPrepare: (engine: string) => Promise<void>;
  onError: (error: string) => void;
  onKey: (key: string) => Promise<void>;
}) {
  const t = useT();
  const [query, setQuery] = useState("");
  const headingRef = useRef<HTMLHeadingElement>(null);
  const cardRefs = useRef(new Map<string, HTMLButtonElement>());
  const runtime = runtimes.find((entry) => entry.engine === selected);
  const activeEngine = runtime?.engine;
  useEffect(() => {
    if (!activeEngine) return;
    const frame = requestAnimationFrame(() => headingRef.current?.focus());
    return () => cancelAnimationFrame(frame);
  }, [activeEngine]);
  const matches = useSearchMatcher(query);
  const back = () => {
    onFlush();
    onSelect(undefined);
    requestAnimationFrame(() => { if (selected) cardRefs.current.get(selected)?.focus(); });
  };
  const detect = () => api("/runtimes/detect", {}).then(onRefresh).catch((error) => onError(error.message));
  if (runtime) {
    const agent = agents.find((entry) => entry.engine === runtime.engine);
    const pathKey = agent?.pathKey;
    return <AgentSetup key={runtime.engine} name={agent?.name ?? runtime.engine} runtime={runtime} headingRef={headingRef}
      path={(pathKey ? settings[pathKey] : settings.acpPaths?.[runtime.engine]) || ""}
      onPath={(path) => onUpdate(pathKey ? { [pathKey]: path } : { acpPaths: { ...settings.acpPaths, [runtime.engine]: path } })}
      onBack={back} onDetect={detect} onRefresh={onRefresh} onKey={onKey} onPrepare={() => onPrepare(runtime.engine)} />;
  }
  const visible = runtimes.map((runtime) => {
    const agent = agents.find(({ engine }) => engine === runtime.engine);
    return { runtime, name: agent?.name ?? runtime.engine, searchTerms: agent?.searchTerms };
  }).filter(({ runtime, name, searchTerms }) => matches(`${name} ${runtime.engine}`, searchTerms));
  return <>
    <div className="settings-heading settings-detail-heading">
      <h3 id="agent-settings-heading">{t("Agent")}</h3>
      <IconButton icon={RefreshCw} label={t("Detect agents again")} onClick={detect} />
    </div>
    <label className="agent-search">
      <Search size={15} aria-hidden="true" />
      <input type="search" aria-label={t("Search agents")} placeholder={t("Search agents…")}
        value={query} onChange={(event) => setQuery(event.target.value)} />
    </label>
    <div className="agent-grid">
      {visible.map(({ runtime, name }) => (
        <button type="button" className="section-card agent-card" key={runtime.engine} aria-label={name}
          aria-describedby={`agent-status-${runtime.engine}`} title={name}
          ref={(node) => { if (node) cardRefs.current.set(runtime.engine, node); else cardRefs.current.delete(runtime.engine); }}
          onClick={() => onSelect(runtime.engine)}>
          <span className={"engine-logo " + runtime.engine} aria-hidden="true">
            <AgentIcon engine={runtime.engine} size={21} />
          </span>
          <span className="agent-identity"><strong>{name}</strong><small>{runtime.version || t("Not prepared")}</small></span>
          <span className="agent-card-actions">
            <span id={`agent-status-${runtime.engine}`} className={"agent-status " + runtime.status}>
              {["detecting", "installing"].includes(runtime.status) ? <LoaderCircle className="spin" size={11} /> : <span className="agent-status-dot" />}
              {runtime.status === "authentication_required" && keyProviders[runtime.engine]
                ? t("API key required") : t(runtimeLabels[runtime.status] || "Not prepared")}
            </span>
            <ChevronRight size={14} aria-hidden="true" />
          </span>
        </button>
      ))}
    </div>
    {!visible.length && <p className="agent-empty" role="status">{t("No matching agents")}</p>}
  </>;
}
