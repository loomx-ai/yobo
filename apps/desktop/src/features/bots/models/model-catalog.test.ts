import assert from "node:assert/strict";
import test from "node:test";
import { catalogKey, compatibleEffort, createModelCatalog, effortDescriptions, effortLabels, orderedEfforts, selectedEffort, selectedModel } from "./model-catalog.ts";
import { translator } from "../../../i18n.ts";
import simplified from "../../../../../shared/locales/zh-CN.json" with { type: "json" };
import traditional from "../../../../../shared/locales/zh-TW.json" with { type: "json" };
import type { ModelOption, Runtime } from "../../../../../shared/schema.ts";

const models: ModelOption[] = [
  { id: "internal-sol-id", label: "GPT-6.1-Sol", isDefault: true, reasoningEfforts: [{ reasoningEffort: "high", description: "Think more" }] },
  { id: "internal-terra-id", label: "GPT-6.1 Terra", reasoningEfforts: [{ reasoningEffort: "low", description: "Fast" }] },
];

test("display names survive Bot picker remounts and concurrent loads share a request", async () => {
  let calls = 0;
  let resolve!: (models: ModelOption[]) => void;
  const catalog = createModelCatalog(() => { calls++; return new Promise((done) => { resolve = done; }); });
  const firstBot = catalog.load("codex", "codex-v1");
  const secondBot = catalog.load("codex", "codex-v1");
  assert.equal(firstBot, secondBot);
  resolve(models);
  await firstBot;
  assert.equal(await catalog.load("codex", "codex-v1"), models);
  assert.equal(calls, 1);
  assert.equal(selectedModel(catalog.get("codex-v1")!, "internal-terra-id")?.label, "GPT-6.1 Terra");
  assert.equal(selectedModel(catalog.get("codex-v1")!, "internal-sol-id")?.label, "GPT-6.1-Sol");
});

test("refresh coalesces requests, keeps the last result on failure, and updates every picker on success", async () => {
  let calls = 0;
  const catalog = createModelCatalog(async () => {
    calls++;
    if (calls === 2) throw Error("offline");
    return calls === 1 ? models : [];
  });
  await catalog.load("codex", "key");
  const changes: boolean[] = [];
  const unsubscribe = catalog.subscribe(() => changes.push(catalog.read("key")!.loading));
  const refresh = catalog.load("codex", "key", true);
  assert.equal(catalog.load("codex", "key", true), refresh);
  assert.equal(catalog.get("key"), models);
  await assert.rejects(refresh, /offline/);
  assert.equal(await catalog.load("codex", "key"), models);
  assert.equal(catalog.read("key")?.error?.message, "offline");
  await catalog.load("codex", "key", true);
  assert.deepEqual(await catalog.load("codex", "key"), []);
  assert.equal(catalog.read("key")?.error, undefined);
  assert.deepEqual(changes, [true, false, true, false]);
  unsubscribe();
  assert.equal(calls, 3);
});

test("failed lookups are not cached and can be retried", async () => {
  let failing = true;
  const catalog = createModelCatalog(async () => { if (failing) throw Error("offline"); return models; });
  await assert.rejects(catalog.load("qoder", "key"), /offline/);
  assert.equal(catalog.get("key"), undefined);
  failing = false;
  assert.equal(await catalog.load("qoder", "key"), models);
});

test("empty catalogs are cached and a changed runtime loads a new catalog", async () => {
  let calls = 0;
  const catalog = createModelCatalog(async () => { calls++; return []; });
  await catalog.load("qoder", "qoder-v1");
  await catalog.load("qoder", "qoder-v1");
  assert.equal(calls, 1);
  await catalog.load("qoder", "qoder-v2");
  assert.equal(calls, 2);
});

test("switching Claude accounts refreshes available models on the same connector", () => {
  const connector = { engine: "claude", path: "/claude-agent-acp", version: "0.120.1", status: "ready", authMode: "cli", authenticated: true };
  assert.notEqual(catalogKey("claude", { ...connector, account: "first@example.com" }),
    catalogKey("claude", { ...connector, account: "second@example.com" }));
});

test("startup preloads only Bot agents once, waits for ready runtimes, and leaves failures retryable", async () => {
  const calls: string[] = [];
  let failing = true;
  const catalog = createModelCatalog(async (engine) => {
    calls.push(engine);
    if (engine === "qoder" && failing) throw Error("offline");
    return models;
  });
  const bots = ["codex", "qoder", "codex", "qoder"].map((engine) => ({ engine }));
  const runtimes = ["codex", "qoder", "deepseek"].map((engine) => ({ engine, path: `/${engine}`, version: "1", status: "ready", authMode: "account", authenticated: true }));
  await catalog.preload([], runtimes);
  assert.deepEqual(calls, []);
  runtimes[1].status = "detecting";
  await catalog.preload(bots, runtimes);
  assert.deepEqual(calls, ["codex"]);
  runtimes[1].status = "ready";
  await catalog.preload(bots, runtimes);
  await catalog.preload(bots, runtimes);
  assert.deepEqual(calls, ["codex", "qoder"]);
  assert.equal(catalog.get(catalogKey("codex", runtimes[0])), models);
  assert.equal(catalog.get(catalogKey("qoder", runtimes[1])), undefined);
  failing = false;
  await catalog.load("qoder", catalogKey("qoder", runtimes[1]));
  assert.deepEqual(calls, ["codex", "qoder", "qoder"]);
  runtimes[0].version = "2";
  await catalog.preload(bots, runtimes);
  assert.deepEqual(calls, ["codex", "qoder", "qoder", "codex"]);
});

test("startup and picker queries share a queue capped at five concurrent agents, including after failures", async () => {
  const started: string[] = [];
  const finish: Array<() => void> = [];
  let active = 0;
  let peak = 0;
  const catalog = createModelCatalog((engine) => {
    started.push(engine);
    peak = Math.max(peak, ++active);
    return new Promise<ModelOption[]>((resolve, reject) => {
      finish.push(() => {
        active--;
        if (engine === "agent-0") reject(Error("offline"));
        else resolve(models);
      });
    });
  });
  const runtimes = Array.from({ length: 8 }, (_, i) => ({ engine: `agent-${i}`, path: `/agent-${i}`, version: "1", status: "ready", authMode: "account", authenticated: true }));
  const bots = runtimes.flatMap(({ engine }) => [{ engine }, { engine }]);
  const preload = catalog.preload(bots, runtimes);
  const picker = catalog.load("agent-7", catalogKey("agent-7", runtimes[7]));
  const otherPicker = catalog.load("other-agent", "other-agent");
  assert.equal(started.length, 5);
  assert.equal(active, 5);
  // Resolving or rejecting one query releases one slot to the next agent.
  for (let i = 0; i < 9; i++) {
    assert.ok(finish[i], `query ${i} did not start`);
    finish[i]();
    await new Promise<void>((resolve) => setImmediate(resolve));
  }
  await preload;
  assert.equal(await picker, models);
  assert.equal(await otherPicker, models);
  assert.equal(new Set(started).size, 9);
  assert.equal(started.length, 9);
  assert.equal(active, 0);
  assert.equal(peak, 5);
});

test("catalog identities separate engines and runtime installations", () => {
  const runtime = { path: "/codex", version: "1", authMode: "account", status: "ready" } as Runtime;
  assert.notEqual(catalogKey("codex", runtime), catalogKey("qoder", runtime));
  assert.notEqual(catalogKey("codex", runtime), catalogKey("codex", { ...runtime, path: "/new-codex" }));
  assert.notEqual(catalogKey("codex", runtime), catalogKey("codex", { ...runtime, version: "2" }));
  assert.notEqual(catalogKey("qwen", runtime), catalogKey("qwen", { ...runtime, credentialRevision: 2 }));
});

test("model switches retain supported efforts and reset incompatible ones, including the default model", () => {
  assert.equal(compatibleEffort(models, "internal-sol-id", "high"), "high");
  assert.equal(compatibleEffort(models, "", "high"), "high");
  assert.equal(compatibleEffort(models, "internal-terra-id", "high"), "");
  assert.equal(compatibleEffort(models, "missing", "high"), "");
  assert.equal(compatibleEffort([], "", "high"), "");
  assert.equal(compatibleEffort(models, "internal-sol-id", ""), "");
});

test("a native variant resolves to its family and effort while raw catalogs still resolve exact IDs", () => {
  const family: ModelOption = {
    id: "gemini-4-neon", label: "Gemini 4 Neon", isDefault: true, defaultReasoningEffort: "medium",
    reasoningEfforts: [
      { reasoningEffort: "medium", description: "", nativeModelId: "gemini-4-neon-medium" },
      { reasoningEffort: "high", description: "", nativeModelId: "gemini-4-neon-high" },
    ],
  };
  const legacy: ModelOption = { id: "gemini-4-neon-high", label: "Gemini 4 Neon (High)" };
  const selection = selectedModel([family], legacy.id);
  assert.equal(selection, family);
  assert.equal(selectedEffort(selection, legacy.id), "high");
  assert.equal(selectedEffort(selection, legacy.id, "medium"), "medium");
  assert.equal(selectedEffort(family, family.id), "");
  assert.equal(selectedEffort(selectedModel([family], ""), ""), "");
  assert.equal(selectedModel([family, legacy], legacy.id), legacy);
  assert.equal(selectedModel([legacy], legacy.id), legacy);
  assert.equal(selectedEffort(legacy, legacy.id), "");
});

test("a saved short ID resolves the host's model and efforts without guessing provider prefixes", () => {
  const saved = "gpt-6.1-terra";
  const visible = { ...models[1], id: `codex/${saved}` };
  const alias = { ...visible, aliasId: saved };
  assert.equal(selectedModel([visible], saved), undefined);
  assert.equal(selectedModel([alias], saved)?.label, "GPT-6.1 Terra");
  assert.equal(compatibleEffort([alias], saved, "low"), "low");
  const direct = { id: saved, label: "Direct" };
  assert.equal(selectedModel([alias, direct], saved), direct);
});

test("Qoder thinking off is preserved only for models that advertise it", () => {
  const qoder: ModelOption[] = [
    { id: "auto", label: "Auto", isDefault: true },
    { id: "qmodel", label: "Qwen", reasoningEfforts: [{ reasoningEffort: "none", description: "None" }, { reasoningEffort: "medium", description: "Medium" }] },
    { id: "kmodel", label: "Kimi", reasoningEfforts: [{ reasoningEffort: "high", description: "High" }] },
  ];
  assert.equal(compatibleEffort(qoder, "qmodel", "none"), "none");
  assert.equal(compatibleEffort(qoder, "kmodel", "none"), "");
  assert.equal(compatibleEffort(qoder, "", "none"), "");
  assert.equal(compatibleEffort(qoder, "qmodel", "high"), "");
});

test("native reasoning choices display from off to high without changing their values or catalog order", () => {
  const native = ["xhigh", "low", "medium", "none", "new-level"].map((reasoningEffort) => ({ reasoningEffort, description: reasoningEffort }));
  assert.deepEqual(orderedEfforts(native).map((option) => option.reasoningEffort), ["none", "low", "medium", "xhigh", "new-level"]);
  assert.deepEqual(native.map((option) => option.reasoningEffort), ["xhigh", "low", "medium", "none", "new-level"]);
});

test("reasoning levels use consistent labels and descriptions in every language", () => {
  const levels = ["low", "medium", "high", "xhigh", "max", "ultra"];
  assert.deepEqual(levels.map((level) => effortLabels[level]), ["Low", "Medium", "High", "Extra high", "Max", "Ultra"]);
  assert.deepEqual(orderedEfforts([...levels].reverse().map((reasoningEffort) => ({ reasoningEffort, description: "" }))).map((option) => option.reasoningEffort), levels);
  assert.deepEqual(levels.map((level) => translator("en")(effortLabels[level])), ["Low", "Medium", "High", "Extra high", "Max", "Ultra"]);
  for (const catalog of [simplified, traditional]) {
    for (const key of [...Object.values(effortLabels), ...Object.values(effortDescriptions)]) {
      assert.ok(Object.hasOwn(catalog, key), key);
    }
    assert.equal(catalog.Max, "Max");
    assert.match(catalog[effortLabels.persistent], /^\p{Script=Han}+$/u);
    assert.match(catalog[effortDescriptions.persistent], /\p{Script=Han}/u);
  }
});
