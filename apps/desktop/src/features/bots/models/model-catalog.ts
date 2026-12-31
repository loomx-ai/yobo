import { api } from "../../../../../shared/api.ts";
import type { Bot, ModelOption, ReasoningOption, Runtime } from "../../../../../shared/schema.ts";
import type { TranslationKey } from "../../../../../shared/locales/translation-key.ts";

type Catalog = { models: ModelOption[]; runtimes?: Record<string, string> };
type Entry = { catalog?: Catalog; loading: boolean; error?: Error };

// One store per device. A refresh keeps the last successful result visible.
export function createCatalogCache() {
  const entries = new Map<string, Entry>();
  const listeners = new Set<() => void>();
  const pending = new Map<string, Promise<ModelOption[]>>();
  const waiting: Array<() => void> = [];
  let active = 0;
  const publish = (key: string, entry: Entry) => {
    entries.set(key, entry);
    for (const notify of listeners) notify();
  };
  const load = (key: string, fetchCatalog: () => Promise<Catalog>, refresh = false) => {
    const catalog = entries.get(key)?.catalog;
    if (catalog && !refresh) return Promise.resolve(catalog.models);
    const existing = pending.get(key);
    if (existing) return existing;
    publish(key, { catalog, loading: true });
    const request = (async () => {
      if (active < 5) active++;
      else await new Promise<void>((resolve) => waiting.push(resolve));
      try {
        const result = await fetchCatalog();
        publish(key, { catalog: result, loading: false });
        return result.models;
      } catch (error) {
        publish(key, { catalog, loading: false, error: error instanceof Error ? error : Error(String(error)) });
        throw error;
      } finally {
        const next = waiting.shift();
        if (next) next();
        else active--;
      }
    })().finally(() => pending.delete(key));
    pending.set(key, request);
    return request;
  };
  return {
    read: (key: string) => entries.get(key),
    subscribe(notify: () => void) {
      listeners.add(notify);
      return () => { listeners.delete(notify); };
    },
    load,
  };
}

export function createModelCatalog(fetchModels: (engine: string) => Promise<ModelOption[]>) {
  const cache = createCatalogCache();
  const load = (engine: string, key: string, refresh = false) =>
    cache.load(key, async () => ({ models: await fetchModels(engine) }), refresh);
  return {
    ...cache,
    get: (key: string) => cache.read(key)?.catalog?.models,
    load,
    preload(bots: Pick<Bot, "engine">[], runtimes: Runtime[]) {
      return Promise.allSettled(runtimes.filter((runtime) =>
        runtime.status === "ready" && bots.some((bot) => bot.engine === runtime.engine),
      ).map((runtime) => {
        const key = catalogKey(runtime.engine, runtime);
        if (cache.read(key)) return;
        return load(runtime.engine, key);
      }));
    },
  };
}

export const modelCatalog = createModelCatalog((engine) => api<ModelOption[]>(`/runtimes/${engine}/models`));

export function catalogKey(engine: string, runtime?: Runtime) {
  return JSON.stringify([engine, runtime?.path, runtime?.version, runtime?.authMode, runtime?.status, runtime?.defaultModel, runtime?.account, runtime?.credentialRevision]);
}

export function selectedModel(options: ModelOption[], model: string) {
  if (!model) return options.find((option) => option.isDefault);
  return options.find((option) => option.id === model) ??
    options.find((option) => option.aliasId === model) ??
    options.find((option) => option.reasoningEfforts?.some(({ nativeModelId }) => nativeModelId === model));
}

export function selectedEffort(model: ModelOption | undefined, modelID: string, effort = "") {
  if (effort || !modelID || model?.id === modelID) return effort;
  return model?.reasoningEfforts?.find(({ nativeModelId }) => nativeModelId === modelID)?.reasoningEffort ?? "";
}

export function compatibleEffort(options: ModelOption[], model: string, effort: string) {
  return selectedModel(options, model)?.reasoningEfforts?.some((option) => option.reasoningEffort === effort) ? effort : "";
}

export const effortLabels: Record<string, TranslationKey> = {
  "": "Default", none: "Thinking off", minimal: "Minimal", low: "Low", medium: "Medium", high: "High", xhigh: "Extra high", max: "Max", ultra: "Ultra",
  persistent: "Persistent",
};

export function orderedEfforts(options: ReasoningOption[]) {
  const order = Object.keys(effortLabels);
  const rank = (value: string) => {
    const index = order.indexOf(value);
    return index < 0 ? order.length : index;
  };
  return [...options].sort((a, b) => rank(a.reasoningEffort) - rank(b.reasoningEffort));
}

export const effortDescriptions: Record<string, TranslationKey> = {
  "": "Use the agent's default reasoning effort", none: "No additional reasoning", minimal: "Minimize reasoning time", low: "Prioritize response speed",
  medium: "Balance reasoning depth and response speed", high: "Deeper reasoning for complex problems, with a longer wait", xhigh: "More reasoning for complex problems, with a longer wait",
  max: "More reasoning for the hardest problems", ultra: "Highest reasoning effort; may use more time and quota",
  persistent: "Keep working on long tasks. This can use more tokens.",
};
