import { useContext, useEffect, useRef, useState, type Ref } from "react";
import {
  ArrowLeft, ArrowUpRight, ChevronRight, CircleCheck, CircleUserRound, Download,
  FolderOpen, Globe, KeyRound, LoaderCircle, RefreshCw, ShieldCheck,
} from "lucide-react";
import { api } from "../../../../shared/api";
import type { Runtime } from "../../../../shared/schema";
import { AgentIcon } from "../../components/agent-icon";
import { IconButton } from "../../components/icon-button";
import { Select } from "../../components/select";
import { LocaleContext, useErrorT, useT } from "../../i18n";
import "./agent-setup.css";

export const keyProviders: Record<string, string> = {
  deepseek: "DeepSeek", qwen: "DashScope", mimo: "Xiaomi MiMo", opencode: "OpenCode Zen",
  opencode2: "OpenCode Zen", droid: "Factory", goose: "OpenAI", hermes: "OpenRouter",
  kilo: "Kilo Gateway", muse: "Meta", omp: "OpenAI", pi: "OpenAI",
};
const signInNames: Record<string, string> = {
  claude: "Claude", copilot: "GitHub", cursor: "Cursor", gemini: "Google", grok: "Grok", kimi: "Kimi", minimax: "MiniMax",
};

export function AgentSetup({ name, runtime, headingRef, path, onPath, onBack, onDetect, onRefresh, onPrepare, onKey }: {
  name: string;
  runtime: Runtime;
  headingRef: Ref<HTMLHeadingElement>;
  path: string;
  onPath: (path: string) => Promise<void> | undefined;
  onBack: () => void;
  onDetect: () => Promise<unknown>;
  onRefresh: () => Promise<unknown>;
  onPrepare: () => Promise<void>;
  onKey: (key: string) => Promise<void>;
}) {
  const t = useT();
  const errorText = useErrorT();
  const locale = useContext(LocaleContext);
  const [draft, setDraft] = useState(path);
  const [expanded, setExpanded] = useState<"path" | "permissions">();
  const [error, setError] = useState("");
  const [signingIn, setSigningIn] = useState(false);
  const [pending, setPending] = useState<"detect" | "install">();
  const [region, setRegion] = useState(locale === "zh-CN" ? "cn" : "global");
  const [key, setKey] = useState("");
  const [editingKey, setEditingKey] = useState(false);
  const login = useRef<AbortController | null>(null);
  useEffect(() => () => login.current?.abort(), []);
  useEffect(() => setDraft(path), [path]);
  useEffect(() => {
    setKey("");
    setEditingKey(false);
    setError("");
    login.current?.abort();
  }, [runtime.path]);
  const { engine, status, authMode } = runtime;
  const provider = keyProviders[engine];
  const keyLabel = engine === "qwen" ? t("DashScope API key (Beijing)") : t("{provider} API key", { provider });
  const regional = engine === "zcode" || engine === "minimax" || (engine === "kimi" && !/^v?1\./.test(runtime.version));
  const installing = pending === "install" || status === "installing";
  const detecting = pending === "detect" || status === "detecting" || runtime.progress === "Detecting";
  const busy = signingIn || installing || detecting;
  const connected = status === "ready" && runtime.authenticated;
  const installed = connected || status === "authentication_required";
  const failed = !busy && ["failed", "incompatible", "unsupported"].includes(status);
  const checkFailed = failed && status === "failed" && !!runtime.version && !!runtime.error;
  const failedPath = !busy && !!path && !installed && !checkFailed;
  const local = authMode === "local";
  const apiKey = authMode === "api_key";
  const showKey = provider && installed && (!connected || editingKey);
  const version = runtime.version?.replace(/^(\d)/, "v$1") || "";
  const summary = detecting ? t("Detecting") : installing ? t("Installing…")
    : failedPath ? t("Check the executable path") : failed ? errorText(runtime.error || t("Setup failed"))
    : installed ? (engine === "claude" ? t("Connector {version}", { version }) : version)
    : engine === "claude" ? t("Connector not found") : t("Not installed");
  const account = signingIn ? t("Waiting for browser approval…") : detecting ? t("Detecting") : connected
    ? apiKey ? t("API key configured") : local ? t("Local configuration") : runtime.account || (provider ? t("Configured") : t("Signed in"))
    : installed ? t("Not signed in") : provider ? t("Configure after installation") : t("Sign in after installation");

  const detect = async (nextPath = path) => {
    setError("");
    setPending("detect");
    try {
      if (nextPath === path) await onDetect();
      else await onPath(nextPath);
    } finally {
      setPending(undefined);
    }
  };
  const install = async () => {
    setError("");
    setPending("install");
    try {
      await onPrepare();
    } finally {
      setPending(undefined);
    }
  };
  const signIn = async () => {
    if (login.current || busy || (provider && !key.trim())) return;
    const controller = new AbortController();
    login.current = controller;
    setError("");
    setSigningIn(true);
    try {
      if (engine === "deepseek") await onKey(key.trim());
      else {
        const options = { path: runtime.path, region: regional ? region : undefined, key: provider ? key.trim() : undefined };
        await api(`/runtimes/${engine}/login`, options, "POST", controller.signal);
        await onRefresh();
      }
      setEditingKey(false);
      setKey("");
    } catch (cause) {
      if (!controller.signal.aborted) {
        setError((cause as Error).message);
        await onRefresh().catch(() => {});
      }
    } finally {
      login.current = null;
      setSigningIn(false);
    }
  };
  const cancel = () => {
    if (signingIn) login.current?.abort();
    else void api(`/runtimes/${engine}/cancel-install`, {}).then(onRefresh).catch((cause) => setError(cause.message));
  };

  return <section className="agent-details agent-setup" aria-labelledby="agent-settings-heading">
    <div className="setup-toolbar">
      <button type="button" className="text-button" aria-label={t("Back to agents")} onClick={onBack}>
        <ArrowLeft size={16} />{t("Agent")}
      </button>
      {!checkFailed && <IconButton icon={RefreshCw} label={t("Check again")} onClick={() => void detect()} disabled={busy} />}
    </div>
    <div className="setup-header">
      <span className={"setup-logo " + engine}><AgentIcon engine={engine} size={34} /></span>
      <div className="setup-title">
        <h3 id="agent-settings-heading" ref={headingRef} tabIndex={-1}>{name}</h3>
        <div role="status" className={failed || failedPath ? "error-text" : ""}>
          {(detecting || installing) && <LoaderCircle className="spin" size={13} />}{summary}
        </div>
      </div>
      {installing || (signingIn && !provider) ? <button type="button" className="secondary" onClick={cancel} disabled={!!pending}>{t("Cancel")}</button>
        : detecting ? null
        : checkFailed ? <button type="button" className="primary" onClick={() => void detect()}>{t("Check again")}</button>
        : failedPath ? <button type="button" className="primary" onClick={() => void detect("")}>{t("Clear path and detect again")}</button>
        : !installed ? <button type="button" className="primary" onClick={() => void install()}>
          <Download size={15} />{failed ? t("Retry") : t("Download and install")}
        </button>
        : showKey ? null
        : !connected ? <button type="button" className="primary" onClick={() => void signIn()}>
          {t("Sign in to {provider}", { provider: signInNames[engine] ?? name })}<ArrowUpRight size={15} />
        </button>
        : <span className="success-text"><CircleCheck size={16} />{apiKey ? t("Configured") : local ? t("Ready") : t("Connected")}</span>}
    </div>
    {error && <p className="error-text" role="alert">{errorText(error)}</p>}
    <div className="setup-options">
      <div>
        {showKey ? <form className="setup-key" onSubmit={(event) => { event.preventDefault(); void signIn(); }}>
          <label htmlFor="agent-api-key"><KeyRound size={17} />{keyLabel}</label>
          <div className="setup-key-actions">
            <input id="agent-api-key" type="password" autoComplete="off" aria-label={keyLabel} placeholder={keyLabel}
              value={key} disabled={busy} maxLength={512} onChange={(event) => setKey(event.target.value)} />
            {editingKey && <button type="button" className="secondary" disabled={busy}
              onClick={() => { setKey(""); setEditingKey(false); }}>{t("Cancel")}</button>}
            <button type="submit" className="primary" disabled={busy || !key.trim()}>
              {signingIn && <LoaderCircle className="spin" size={14} />}{t("Save key")}
            </button>
          </div>
        </form> : <div className="setup-row">
          <CircleUserRound size={17} />{t("Account")}
          <span className="setup-value" role="status">
            {signingIn && <LoaderCircle className="spin" size={13} />}{account}
          </span>
          {connected && !busy && engine === "claude" && !apiKey &&
            <button type="button" className="secondary" onClick={() => void signIn()}>{t("Switch account")}</button>}
          {connected && !busy && provider && <button type="button" className={local ? "primary" : "secondary"}
            onClick={() => setEditingKey(true)}>{apiKey ? t("Replace key") : t("Add API key")}</button>}
        </div>}
      </div>
      {regional && installed && !connected && <div className="setup-row setting-row">
        <Globe size={17} />{t("Account region")}
        <Select label={t("Account region")} value={region} disabled={busy} onChange={setRegion}
          options={[{ value: "cn", label: t("Mainland China") }, { value: "global", label: t("Global") }]} />
      </div>}
      <div>
        <button type="button" className="setup-row setup-path" aria-expanded={expanded === "path"}
          onClick={() => setExpanded(expanded === "path" ? undefined : "path")}>
          <FolderOpen size={17} />{engine === "claude" ? t("Connector path") : t("Executable path")}
          <span className="setup-value">{path ? t("Custom") : t("Auto-detect")}</span><ChevronRight size={15} />
        </button>
        {expanded === "path" && <form className="setup-extra" onSubmit={(event) => {
          event.preventDefault();
          if (!busy) void detect(draft.trim());
        }}>
          <input aria-label={t("Executable path")} placeholder={runtime.path || t("Detect local installation automatically")}
            value={draft} disabled={busy} spellCheck={false} onChange={(event) => setDraft(event.target.value)} />
          <button type="submit" className="secondary" disabled={busy}>{t("Detect")}</button>
        </form>}
      </div>
      {!["codex", "deepseek", "qoder", "antigravity"].includes(engine) && <div>
        <button type="button" className="setup-row" aria-expanded={expanded === "permissions"}
          onClick={() => setExpanded(expanded === "permissions" ? undefined : "permissions")}>
          <ShieldCheck size={17} />{t("Permission requests")}
          <span className="setup-value">{t("Ask every time")}</span><ChevronRight size={15} />
        </button>
        {expanded === "permissions" && <p className="setup-extra">{t("This agent has no automatic reviewer. In Automatic mode every request still needs your approval.")}</p>}
      </div>}
    </div>
  </section>;
}
