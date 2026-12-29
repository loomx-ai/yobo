import { execFileSync } from "node:child_process";
import { readFileSync } from "node:fs";
import { createRequire } from "node:module";
import { dirname, join } from "node:path";
import { pathToFileURL } from "node:url";
import { isDeepStrictEqual } from "node:util";

const [launcher, provider] = process.argv.slice(1);
const require = createRequire(join(dirname(dirname(launcher)), "package.json"));
const own = (name) => import(pathToFileURL(require.resolve(`@deepseek-ai/${name}`)).href);

function standardProvider(account) {
  const { parseDocument } = require("yaml");
  const readProfile = (flag) => {
    const args = ["--profile", "web", flag];
    const script = process.platform === "win32" && /\.[cm]?js$/i.test(launcher);
    const dump = execFileSync(script ? process.execPath : launcher, script ? [launcher, ...args] : args, { encoding: "utf8" });
    const document = parseDocument(dump);
    if (document.errors.length) throw new Error("Invalid DeepSeek profile");
    return document.toJS();
  };
  const current = readProfile("--dump-config");
  const stock = readProfile("--dump-default-config");
  const routes = account
    ? ["llm", "credentials", "authorization", "deepseek-account", "llm-deepseek-account"]
    : ["llm", "credentials", "llm-deepseek"];
  const auth = stock.find((entry) => entry.id === "deepseek-auth");
  if (auth) {
    if (auth.name !== "@deepseek-ai/dsh-deepseek-auth") return;
    routes.push("deepseek-auth");
  }
  const standard = routes.every((id) => {
    const expected = stock.find((entry) => entry.id === id);
    return expected && !expected.disabled && isDeepStrictEqual(expected, current.find((entry) => entry.id === id));
  });
  if (!standard) return;
  const accountPlugin = stock.find((entry) => entry.id === "deepseek-account")?.name;
  if (account && !["@deepseek-ai/dsh-deepseek-account", "@deepseek-ai/dsh-deepseek-account-platform"].includes(accountPlugin)) return;
  return { auth: !!auth, accountPlugin: accountPlugin?.split("/")[1] };
}

async function observe() {
  const account = provider === "deepseek-account";
  if (!["deepseek-account", "deepseek-official"].includes(provider)) return { status: "unsupported" };
  const profile = standardProvider(account);
  if (!profile) return { status: "unsupported" };
  const { model, reasoningEffort, instructions, prompt } = JSON.parse(readFileSync(0, "utf8"));
  const { Context } = await own("cordis");
  const { default: Credentials } = await own("dsh-credentials-local");
  const { default: Llm, BlockAssembler, createUserMessage } = await own("dsh-llm");
  const ctx = new Context();
  try {
    await ctx.plugin(Credentials);
    if (account) {
      await ctx.plugin((await own("dsh-authorization")).default);
      await ctx.plugin((await own(profile.accountPlugin)).default);
    }
    if (profile.auth) await ctx.plugin((await own("dsh-deepseek-auth")).default);
    await ctx.plugin(Llm);
    await ctx.plugin(await own(account ? "dsh-llm-deepseek-account" : "dsh-llm-deepseek-api-key"));
    const signal = AbortSignal.timeout(28000);
    const controls = { provider, model, maxTokens: 4096, retryPolicy: { mode: "normal", maxRetries: 0 } };
    if (reasoningEffort) controls.reasoningEffort = reasoningEffort;
    const call = await ctx.llm.prepareCall(controls, signal, (settings) => settings);
    const assembler = new BlockAssembler();
    let usage;
    for await (const chunk of call.stream({
      ...call.config,
      signal,
      system: instructions,
      messages: [createUserMessage({ content: [{ type: "text", text: prompt }] })],
    })) {
      if (chunk.type === "usage" && chunk.usage) {
        const { inputTokens, outputTokens, cacheReadTokens, cacheWriteTokens, reasoningTokens, totalTokens } = chunk.usage;
        usage = { inputTokens, outputTokens, cacheReadTokens, cacheWriteTokens, reasoningTokens, totalTokens };
      }
      assembler.push(chunk);
    }
    const blocks = assembler.blocks();
    if (assembler.finish?.kind !== "stop" || blocks.some((block) => block.type === "tool-call")) {
      return { status: "failed", usage };
    }
    return { status: "ok", usage, text: blocks.filter((block) => block.type === "text").map((block) => block.text).join("") };
  } finally {
    await ctx.fiber.dispose();
  }
}

try {
  process.stdout.write(JSON.stringify(await observe()));
} catch (error) {
  const authentication = ["ACCOUNT_SIGN_IN_REQUIRED", "ACCOUNT_TOKEN_INVALID", "INVALID_CREDENTIAL"];
  process.stdout.write(JSON.stringify({ status: authentication.includes(error?.code) ? "authentication" : "failed" }));
}
