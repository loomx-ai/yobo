import { useEffect, useId, useRef, useState, useSyncExternalStore } from "react";
import { ArrowLeft, Check, ChevronDown, ChevronRight, Infinity as InfinityIcon, LoaderCircle, RefreshCw, Search } from "lucide-react";
import type { Bot, ModelOption, Runtime } from "../../../../../shared/schema";
import { SyncError, type HostModelCatalog } from "../../../../../shared/device-sync";
import type { useHostModelCatalog } from "../../chat/remote/host-model-catalog";
import { agents } from "../../../agents";
import { AgentIcon } from "../../../components/agent-icon";
import { EffortSlider, SpeedIcon, speedTierLabel } from "./effort-slider";
import { useErrorT, useSearchMatcher, useT } from "../../../i18n";
import { catalogKey, compatibleEffort, effortLabels, modelCatalog, selectedEffort, selectedModel } from "./model-catalog";

type ModelSelection = Pick<Bot, "engine" | "model" | "reasoningEffort" | "serviceTier">;

export function ModelPicker({ bot: confirmed, executionRevision, runtimes, host, canLoadHostModels = false, disabled, disabledTitle, onSave }: {
  bot: ModelSelection;
  executionRevision?: number;
  runtimes?: Runtime[];
  host?: ReturnType<typeof useHostModelCatalog>;
  canLoadHostModels?: boolean;
  disabled: boolean;
  disabledTitle?: string;
  onSave: (engine: string, model: string, reasoningEffort: string, serviceTier: string) => Promise<void>;
}) {
  const t = useT();
  const errorText = useErrorT();
  const id = useId();
  const menu = useRef<HTMLDivElement>(null);
  const trigger = useRef<HTMLButtonElement>(null);
  const search = useRef<HTMLInputElement>(null);
  const agentTrigger = useRef<HTMLButtonElement>(null);
  // A remote write can be acknowledged before the updated Bot config arrives.
  // Keep the pill and slider on the same selection until that revision advances.
  const [pending, setPending] = useState<ModelSelection & { revision?: number }>();
  const [writing, setWriting] = useState(false);
  const [preview, setPreview] = useState<{ model: ModelOption; effort: string }>();
  const pendingSettings = pending && pending.revision === executionRevision &&
    pending.engine === confirmed.engine && pending.model === confirmed.model ? pending : undefined;
  const bot = pendingSettings ?? confirmed;
  const saving = writing || !!pendingSettings;
  const keyFor = (target: string) => host ? target : catalogKey(target, runtimes?.find((runtime) => runtime.engine === target));
  const currentRuntime = runtimes?.find((runtime) => runtime.engine === bot.engine);
  const currentKey = keyFor(bot.engine);
  const [draftEngine, setDraftEngine] = useState(bot.engine);
  const [open, setOpen] = useState(false);
  const draftKey = keyFor(draftEngine);
  const [view, setView] = useState<"models" | "agents">("models");
  const [query, setQuery] = useState("");
  const [error, setError] = useState("");
  const agent = agents.find((agent) => agent.engine === draftEngine);
  const defaultLabel = t("Default model");
  const store = host?.store ?? modelCatalog;
  const currentEntry = useSyncExternalStore(store.subscribe, () => store.read(currentKey));
  const draftEntry = useSyncExternalStore(store.subscribe, () => store.read(draftKey));
  const currentCatalog = currentEntry?.catalog ?? host?.cached;
  const currentModel = selectedModel(currentCatalog?.models ?? [], bot.model);
  const previewEffort = preview && preview.model === currentModel ? preview.effort : null;
  const currentEffort = previewEffort ?? selectedEffort(currentModel, bot.model, bot.reasoningEffort);
  const displayName = currentModel?.label;
  const hostLabel = displayName === bot.model ? undefined : displayName;
  const hidePill = !!host && !!bot.model && !hostLabel && !currentCatalog && !currentEntry?.error;
  const current = bot.model ? (host ? hostLabel || t("Model") : displayName || bot.model) : defaultLabel;
  const selection = draftEngine === bot.engine ? bot.model : "";
  const catalog = draftKey === currentKey ? currentCatalog : draftEntry?.catalog;
  const lookupError = draftEntry?.error;
  const unavailable = (lookupError instanceof SyncError && lookupError.status === 403) ||
    lookupError?.message === "model_catalog_needs_update";
  const reportedRuntimes = lookupError instanceof SyncError && lookupError.message === "model_catalog_unavailable"
    ? (lookupError.current as Pick<HostModelCatalog, "runtimes"> | undefined)?.runtimes
    : undefined;
  const hostRuntimes = reportedRuntimes ?? catalog?.runtimes ?? currentCatalog?.runtimes;
  const options = catalog?.models ?? [];
  const model = selectedModel(options, selection);
  const selected = selection ? model?.id ?? selection : "";
  const hostBlocked = !!host && disabled;
  const loading = !!draftEntry?.loading;
  const waitingForHost = !!host && (!catalog || unavailable);
  const modelDisabled = disabled || saving || loading || waitingForHost;
  const effort = selectedEffort(model, selection, bot.reasoningEffort);
  const effortLabel = effortLabels[currentEffort] ? t(effortLabels[currentEffort]) : currentEffort;
  const showModelSettings = draftEngine === bot.engine && (!!model?.reasoningEfforts?.length || !!model?.serviceTiers?.length);
  const showCurrentEffort = !!currentEffort || !!currentModel?.reasoningEfforts?.length;
  const showCurrentSpeed = !!currentModel?.serviceTiers?.length;
  const currentTier = currentModel?.serviceTiers?.find((tier) => tier.id === bot.serviceTier);
  const pillLabel = [current, showCurrentEffort ? effortLabel : "", showCurrentSpeed ? speedTierLabel(currentTier, t) : ""].filter(Boolean).join(" · ");
  const loadHostModels = host?.load;
  useEffect(() => {
    if (store.read(currentKey)) return;
    if (loadHostModels) {
      if (canLoadHostModels && host?.cached === null) void loadHostModels(bot.engine).catch(() => {});
    } else if (currentRuntime?.status === "ready") {
      void modelCatalog.load(bot.engine, currentKey).catch(() => {});
    }
  }, [bot.engine, currentKey, store, loadHostModels, canLoadHostModels, host?.cached, currentRuntime?.status]);

  useEffect(() => {
    if (!open || hostBlocked || catalog) return;
    if (loadHostModels && draftKey === currentKey && host?.cached === undefined) return;
    const request = loadHostModels ? loadHostModels(draftEngine) : modelCatalog.load(draftEngine, draftKey);
    void request.catch(() => {}); // The catalog entry carries the error for this Agent.
  }, [open, hostBlocked, catalog, draftEngine, draftKey, currentKey, loadHostModels, host?.cached]);

  const refresh = () => {
    setError("");
    const request = loadHostModels ? loadHostModels(draftEngine, true) : modelCatalog.load(draftEngine, draftKey, true);
    void request.catch(() => {});
  };
  useEffect(() => {
    if (hostBlocked && menu.current?.matches(":popover-open")) menu.current.hidePopover();
  }, [hostBlocked]);
  const matches = useSearchMatcher(query);
  const rows = waitingForHost ? [] : [
    { id: "", label: defaultLabel },
    ...options,
  ].filter((option) => matches(`${option.id} ${option.label}`));
  const readyAgents = agents.filter((agent) => {
    const status = host ? hostRuntimes?.[agent.engine] : runtimes?.find((runtime) => runtime.engine === agent.engine)?.status;
    return status === "ready";
  });
  const filteredAgents = readyAgents.filter((agent) => matches(`${agent.engine} ${agent.name} ${agent.searchTerms}`));
  const hostAgentsLoading = !!host && !hostRuntimes && loading;
  const visibleError = view === "models" || (host && !hostRuntimes) ? error || lookupError?.message : "";

  const showModels = (target: string) => {
    setError("");
    setDraftEngine(target);
    setView("models");
    setQuery("");
    requestAnimationFrame(() => search.current?.focus());
  };
  const save = async (model: string, chosenEffort?: string, chosenTier?: string) => {
    if (modelDisabled) return false;
    setWriting(true);
    setError("");
    try {
      const nextEffort = chosenEffort ?? (draftEngine === bot.engine ? compatibleEffort(options, model, effort) : "");
      const compatibleTier = draftEngine === bot.engine && selectedModel(options, model)?.serviceTiers?.some((tier) => tier.id === bot.serviceTier);
      const tier = chosenTier ?? (compatibleTier ? bot.serviceTier || "" : "");
      if (chosenEffort !== undefined) {
        setPending({ engine: bot.engine, model: bot.model, reasoningEffort: nextEffort, serviceTier: tier, revision: executionRevision });
      }
      await onSave(draftEngine, model, nextEffort, tier);
      // Local saves already await a workspace refresh.
      if (executionRevision === undefined) setPending(undefined);
      return true;
    } catch (e) {
      setPending(undefined);
      setError((e as Error).message);
      return false;
    } finally {
      setWriting(false);
    }
  };

  return (
    <div className="model-picker" hidden={hidePill && !open} aria-busy={saving} data-saving={saving && !disabled && !loading}>
      <button
        ref={trigger}
        type="button"
        className="model-pill"
        popoverTarget={id}
        aria-label={`${t("Choose model")}：${pillLabel}`}
        aria-haspopup="dialog"
        title={disabled ? disabledTitle ?? t("Choose model") : `${agents.find((agent) => agent.engine === bot.engine)?.name} · ${pillLabel}\n${t("Changes apply to new messages.")}`}
        disabled={disabled || saving}
      >
        <AgentIcon engine={bot.engine} size={15} />
        {currentTier && <SpeedIcon tier={currentTier.id} />}
        <span>{current}</span>
        {currentEffort === "persistent" && <InfinityIcon className="model-pill-persistent" size={16} aria-hidden="true" />}
        {showCurrentEffort && <span className="model-pill-effort">· {effortLabel}</span>}
        <ChevronDown size={12} aria-hidden="true" />
      </button>
      <div
        id={id}
        ref={menu}
        popover="auto"
        role="dialog"
        aria-label={view === "agents" ? t("Choose agent") : t("Choose model")}
        className="floating-menu model-menu"
        onToggle={(event) => {
          if (event.target !== event.currentTarget) return;
          setOpen(event.newState === "open");
          if (event.newState === "open") {
            showModels(bot.engine);
          } else {
            trigger.current?.focus();
          }
          if (event.newState !== "open") return;
          const rect = trigger.current!.getBoundingClientRect();
          const width = Math.min(320, window.innerWidth - 24);
          menu.current!.style.top = `${rect.bottom + 8}px`;
          menu.current!.style.left = `${Math.max(12, Math.min(rect.right - width, window.innerWidth - width - 12))}px`;
          menu.current!.style.width = `${width}px`;
          menu.current!.style.maxHeight = `${Math.max(0, window.innerHeight - rect.bottom - 20)}px`;
        }}
        onKeyDown={(event) => {
          if ((event.target as HTMLElement).closest(".effort-control")) return;
          if (!["ArrowDown", "ArrowUp", "Home", "End"].includes(event.key)) return;
          if (event.target === search.current && ["Home", "End"].includes(event.key)) return;
          const rows = Array.from(menu.current?.querySelectorAll<HTMLButtonElement>('.model-options > [role="option"]:not(:disabled)') || []);
          if (!rows.length) return;
          event.preventDefault();
          const index = rows.indexOf(document.activeElement as HTMLButtonElement);
          const next = event.key === "Home" ? 0 : event.key === "End" ? rows.length - 1
            : index === -1 ? (event.key === "ArrowUp" ? rows.length - 1 : 0)
            : (index + (event.key === "ArrowDown" ? 1 : -1) + rows.length) % rows.length;
          rows[next]?.focus();
        }}
      >
        <div className="model-menu-heading">
          {view === "models" ? (
            <>
              <button ref={agentTrigger} type="button" className="model-agent-trigger" aria-label={t("Choose agent")} disabled={disabled || saving} onClick={() => {
                setView("agents");
                setQuery("");
                search.current?.focus();
              }}>
                <AgentIcon engine={draftEngine} size={18} />
                <strong>{agent?.name ?? draftEngine}</strong>
                <ChevronRight size={14} aria-hidden="true" />
              </button>
              <button type="button" className="icon-button model-refresh" aria-label={t("Refresh models")}
                title={t("Refresh models")} disabled={disabled || saving || loading} onClick={refresh}>
                <RefreshCw size={15} aria-hidden="true" className={loading ? "spin" : undefined} />
              </button>
            </>
          ) : (
            <button type="button" className="model-agent-trigger" aria-label={t("Back to models")} onClick={() => {
              setView("models");
              setQuery("");
              requestAnimationFrame(() => agentTrigger.current?.focus());
            }}>
              <ArrowLeft size={16} aria-hidden="true" />
              <strong>{t("Choose agent")}</strong>
            </button>
          )}
        </div>
        <label className="model-search">
          <Search size={14} aria-hidden="true" />
          <input ref={search} aria-label={view === "agents" ? t("Search agents") : t("Search models")} placeholder={view === "agents" ? t("Search agents…") : t("Search models…")} value={query} onChange={(e) => setQuery(e.target.value)} />
        </label>
        <div className="model-options" role="listbox" aria-label={view === "agents" ? t("Agent") : t("Model")} aria-busy={view === "agents" ? hostAgentsLoading : loading}>
          {view === "agents" ? filteredAgents.map((agent) => (
            <button type="button" role="option" aria-selected={agent.engine === draftEngine} key={agent.engine} disabled={disabled || saving} onClick={() => showModels(agent.engine)}>
              <AgentIcon engine={agent.engine} size={22} />
              <span className="agent-option-label">{agent.name}</span>
              {agent.engine === draftEngine && <Check size={15} />}
            </button>
          )) : rows.map((option) => (
            <button type="button" role="option" aria-selected={option.id === selected} key={option.id} disabled={modelDisabled} onClick={() => void save(option.id)}>
              <span>{option.label}</span>
              {option.id === selected && <Check size={15} />}
            </button>
          ))}
          {view === "models" && loading && !catalog && <p className="model-menu-note" role="status">{t("Loading models…")}</p>}
          {view === "models" && !loading && !waitingForHost && !rows.length && <p className="model-menu-note">{t("No matching models")}</p>}
          {view === "agents" && hostAgentsLoading && <p className="model-menu-note" role="status"><LoaderCircle size={13} className="spin" />{t("Loading…")}</p>}
          {view === "agents" && !hostAgentsLoading && !visibleError && !filteredAgents.length && <p className="model-menu-note">
            {readyAgents.length ? t("No matching agents") : t("No Agent is ready on this device.")}
          </p>}
        </div>
        {view === "models" && !waitingForHost && showModelSettings && model && <div className="model-effort-footer">
          <EffortSlider key={`${draftEngine}:${model.id}`} model={model} effort={effort} serviceTier={bot.serviceTier || ""}
            preview={previewEffort} onPreview={(value) => setPreview(value === null ? undefined : { model, effort: value })}
            disabled={modelDisabled} onSave={(effort, tier) => save(model.aliasId === selection ? selection : selected, effort, tier)} />
        </div>}
        {visibleError && <p className="error-text" role="alert">{errorText(visibleError)}</p>}
      </div>
    </div>
  );
}
