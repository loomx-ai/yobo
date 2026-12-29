const fs = require("node:fs");
const path = require("node:path");
const { randomUUID } = require("node:crypto");

const actions = {
  surface: "chat assistant bots routines files connectors channels devices settings account",
  feature: "new_chat model_picker bot_editor delegation attach preview approval connector_link routine_editor reminder device_pair channel_setup search history",
  account: "sign_in_started sign_in_ok sign_in_failed sign_in_cancelled sign_out_started sign_out_ok sign_out_failed",
  preview: "image document audio video archive other",
  file: "opened open_failed preview_failed",
  conversation: "switched history_loaded history_failed",
};
function readChoice(dir) {
  try {
    if (!fs.lstatSync(dir).isDirectory()) return "invalid";
  } catch (error) { return error.code === "ENOENT" ? "new" : "invalid"; }
  try {
    const choice = fs.readFileSync(path.join(dir, "choice"), "utf8");
    return ["on", "off", "pending"].includes(choice) ? choice : "invalid";
  } catch { return "invalid"; }
}
function writeChoice(dir, choice) {
  fs.mkdirSync(dir, { recursive: true, mode: 0o700 });
  const temporary = path.join(dir, randomUUID());
  fs.writeFileSync(temporary, choice, { mode: 0o600, flag: "wx", flush: true });
  fs.renameSync(temporary, path.join(dir, "choice"));
}
function blocked(env) {
  return [env.DO_NOT_TRACK, env.YOBO_TELEMETRY_DISABLED, env.CI].some(value => /^(1|true)$/i.test(value || ""));
}
function install({ app, ipcMain, validate, session, host, locale, stable }) {
  let owner = randomUUID();
  let active, timer, launched = false, surface, since, minute, counts = {}, epoch = 0;
  let started, last, interactions, activeMinute, foregroundMinute, retry, connecting;
  const version = stable && app.getVersion();
  function target() {
    const local = session();
    if (app.isPackaged && stable && local?.statistics?.version === version && /^http:\/\/127\.0\.0\.1:\d+$/.test(local.url)) return local;
  }
  async function post(local, op, extra = {}) {
    const response = await fetch(local.url + "/local/statistics", {
      method: "POST", redirect: "error", signal: AbortSignal.timeout(2000),
      headers: { Authorization: local.statistics.secret, "Content-Type": "application/json" },
      body: JSON.stringify({ op, owner, version, host: host(), ...extra }),
    });
    if (!response.ok) throw Error("Statistics unavailable.");
    if (op === "preview") return response.json();
  }
  function note(kind, value, amount = 1) {
    if (!active || active !== target() || blocked(process.env)) return;
    void post(active, "ui", { kind, value, amount, locale: locale().split("-")[0] === "zh" ? "zh" : "en" }).catch(() => {});
  }
  function endSession() {
    if (started) {
      note("session", "session_duration_hist", Math.min(Date.now(), last + 1800000) - started);
      note("session", "actions_per_session_hist", interactions);
    }
    started = undefined;
  }
  function pause() {
    epoch++;
    clearTimeout(retry);
    if (timer) clearInterval(timer);
    const prior = active || connecting;
    endSession();
    connecting = active = surface = started = undefined;
    if (prior) {
      const release = post(prior, "pause").catch(() => {});
      owner = randomUUID();
      return release;
    }
  }
  function reconnect(local, source, generation) {
    if (generation !== epoch || local !== target()) return;
    clearTimeout(retry);
    retry = setTimeout(() => {
      if (generation === epoch) void start(source).catch(() => {});
    }, 30000);
    retry.unref();
  }
  async function start(source) {
    const local = target();
    if (!local || active === local || connecting === local || blocked(process.env) || readChoice(local.statistics.dir) !== "on") return;
    const generation = ++epoch;
    const lease = owner;
    connecting = local;
    try {
      await post(local, "renew", { source });
    } catch (error) {
      reconnect(local, source, generation);
      throw error;
    } finally {
      if (generation === epoch) connecting = undefined;
    }
    if (generation !== epoch || local !== target()) {
      await post(local, "pause", { owner: lease }).catch(() => {});
      return;
    }
    active = local;
    clearInterval(timer);
    timer = setInterval(() => {
      if (local !== target() || blocked(process.env) || readChoice(local.statistics.dir) !== "on") return pause();
      void post(local, "renew").catch(() => {
        if (generation !== epoch) return;
        clearInterval(timer);
        active = undefined;
        reconnect(local, source, generation);
      });
      if (started && Date.now() - last >= 1800000) endSession();
    }, 30000);
    timer.unref();
    if (!launched && source !== "explicit") {
      launched = true;
      note("launch", "reopen");
      note("performance", "workspace_loads");
      note("host", host() === "child" ? "started" : "reused");
    }
  }
  ipcMain.handle("statistics", async (event, op, value) => {
    validate(event);
    if (event.senderFrame !== event.sender.mainFrame) throw Error("Untrusted frame.");
    const local = target();
    if (!local) return op === "status" ? { enabled: false, unavailable: true } : undefined;
    const dir = local.statistics.dir;
    let choice = readChoice(dir);
    if (op === "off" || choice === "pending" || choice === "invalid" && op === "on") {
      const generation = ++epoch;
      clearTimeout(retry);
      if (timer) clearInterval(timer);
      connecting = active = surface = started = activeMinute = foregroundMinute = undefined;
      writeChoice(dir, "pending");
      await post(local, "off");
      if (generation !== epoch) return { enabled: false };
      owner = randomUUID();
      writeChoice(dir, "off");
      choice = "off";
    }
    if (blocked(process.env)) {
      await pause();
      if (op === "ready") await post(local, "suspend").catch(() => {});
      return { enabled: choice === "on", blocked: true };
    }
    if ((op === "shown" && choice === "new") || (op === "on" && choice === "off")) {
      writeChoice(dir, "on");
      choice = "on";
    }
    if (op === "shown" || op === "ready" || op === "on") await start(op === "on" ? "explicit" : "default");
    if (op === "preview" && active === local) return post(local, "preview");
    if (op === "action" && active === local) {
      if (typeof value !== "string" || value.length > 50) return;
      const [kind, key] = value.split("/");
      if (kind === "load" && /^\d{1,9}$/.test(key) && Number(key) <= 604800000) {
        value = "load";
      }
      const now = Date.now(), period = Math.floor(now / 60000);
      if (period !== minute) { minute = period; counts = { total: 0 }; }
      if (++counts.total > 120 || (counts[value] = (counts[value] || 0) + 1) > 30) return;
      if (value === "load" && key) {
        note("performance", "conversation_loads");
        note("performance", "conversation_hist", Number(key));
        if (Number(key) >= 3000) note("performance", "slow_loads");
        return;
      }
      if (kind === "interaction" || kind === "foreground") {
        if (foregroundMinute !== period) { foregroundMinute = period; note("session", "foreground_minutes"); }
        if (kind === "foreground") return;
        if (started && (now - last >= 1800000 || now - started >= 86400000)) endSession();
        if (!started) {
          started = now; interactions = 0;
          note("session", "sessions_started"); note("session", "sessions_active");
        }
        last = now; interactions++;
        if (activeMinute !== period) { activeMinute = period; note("session", "active_minutes"); }
        note("session", "interactions");
        return;
      }
      if (kind === "surface" || kind === "hidden") {
        if (surface === key) return;
        if (surface) note("visible", surface, Math.max(0, now - since));
        surface = undefined;
        if (kind === "hidden") return;
      }
      if (Object.hasOwn(actions, kind) && actions[kind].split(" ").includes(key)) {
        if (kind === "surface") { surface = key; since = now; }
        note(kind, key);
      }
      return;
    }
    return { enabled: choice === "on", notice: choice === "new", invalid: choice === "invalid" };
  });
  return { note, pause, resume: () => start("default").catch(() => {}) };
}
module.exports = { install, blocked, readChoice, writeChoice };
