const { randomUUID } = require("node:crypto");
const { execFile } = require("node:child_process");
const { promisify } = require("node:util");
const fs = require("node:fs/promises");
const path = require("node:path");
const run = promisify(execFile);
const bundleID = "ai.loomx.yobo";
const label = bundleID + ".host";
const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));
const xml = (value) => String(value).replace(/[&<>"']/g, (char) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&apos;" })[char]);

function launchJob(label, binary, args, environment, log, packaged, keepAlive = false) {
  const argumentsXML = [binary, ...args].map((item) => "<string>" + xml(item) + "</string>").join("");
  const environmentXML = Object.entries(environment).filter(([, value]) => value)
    .map(([key, value]) => "<key>" + xml(key) + "</key><string>" + xml(value) + "</string>").join("");
  return `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>Label</key><string>${label}</string><key>ProgramArguments</key><array>${argumentsXML}</array>
<key>EnvironmentVariables</key><dict>${environmentXML}</dict>
<key>RunAtLoad</key><true/>
${packaged ? `<key>AssociatedBundleIdentifiers</key><array><string>${bundleID}</string></array>` : ""}
${keepAlive ? "<key>KeepAlive</key><true/><key>ThrottleInterval</key><integer>5</integer>" : ""}
<key>StandardErrorPath</key><string>${xml(log)}</string>
</dict></plist>
`;
}

module.exports = function backgroundHost({ home, profile, supported, packaged }) {
  const agents = path.join(home, "Library", "LaunchAgents");
  const plist = path.join(agents, label + ".plist");
  const announce = path.join(profile, "background-host.json");
  const report = path.join(profile, "background-host-check.json");
  const domain = supported ? "gui/" + process.getuid() : "";
  const target = domain + "/" + label;
  async function enabled() {
    if (!supported) return false;
    try { await fs.access(plist); return true; } catch (e) {
      if (e.code === "ENOENT") return false;
      throw e;
    }
  }
  async function reachable(known) {
    let session;
    try {
      const stat = await fs.stat(announce);
      if (stat.mode & 0o077 || stat.uid !== process.getuid()) return;
      session = JSON.parse(await fs.readFile(announce, "utf8"));
      if (typeof session.token !== "string" || !/^http:\/\/127\.0\.0\.1:\d+$/.test(session.url) || !Number.isInteger(session.pid) || session.pid < 2) return;
      if (session.pid === known?.pid && session.url === known.url && session.token === known.token) return;
      process.kill(session.pid, 0);
      const response = await fetch(session.url + "/v1/device-sync", { redirect: "error", signal: AbortSignal.timeout(750),
        headers: { Authorization: "Bearer " + session.token } });
      if (response.ok) return session;
    } catch {}
  }
  async function wait() {
    for (let i = 0; i < 40; i++) {
      const session = await reachable();
      if (session) return session;
      await sleep(200);
    }
    throw Error("The background host did not start.");
  }
  async function loaded() {
    try {
      await run("/bin/launchctl", ["print", target]);
      return true;
    } catch (error) {
      if (error.code === 113) return false; // launchd service not found
      throw error;
    }
  }
  async function load() {
    if (!(await loaded())) await run("/bin/launchctl", ["bootstrap", domain, plist]);
    return wait();
  }
  async function configure(binary, args, environment) {
    await fs.mkdir(agents, { recursive: true });
    await fs.mkdir(profile, { recursive: true });
    const document = launchJob(label, binary, [...args, "--announce", announce], environment, path.join(profile, "background-host.log"), packaged, true);
    const temporary = plist + "." + process.pid;
    await fs.writeFile(temporary, document, { mode: 0o600 });
    await fs.rename(temporary, plist);
  }
  async function check(binary, args, environment, plan) {
    await fs.mkdir(profile, { recursive: true });
    const temporary = await fs.mkdtemp(path.join(profile, ".background-check-"));
    const checkLabel = label + ".check." + randomUUID();
    const job = path.join(temporary, checkLabel + ".plist");
    const input = path.join(temporary, "plan.json");
    const output = path.join(temporary, "result.json");
    const checkArgs = [...args, "--check-background-host", input, "--announce", output];
    const document = launchJob(checkLabel, binary, checkArgs, environment, path.join(temporary, "launch.log"), packaged);
    let registered = false;
    try {
      await fs.writeFile(input, JSON.stringify(plan), { mode: 0o600 });
      await fs.writeFile(job, document, { mode: 0o600 });
      await run("/bin/launchctl", ["bootstrap", domain, job]);
      registered = true;
      const deadline = Date.now() + 30000;
      while (Date.now() < deadline) {
        const result = await fs.readFile(output, "utf8").catch((error) => {
          if (error.code !== "ENOENT") throw error;
        });
        if (result) {
          if (JSON.parse(result).environmentId !== plan.environmentId) throw Error("Mismatched background environment");
          await fs.rename(output, report);
          return;
        }
        await sleep(200);
      }
      throw Error("Background host check timed out");
    } finally {
      if (registered) await run("/bin/launchctl", ["bootout", domain + "/" + checkLabel]).catch(() => {});
      await fs.rm(temporary, { recursive: true, force: true });
    }
  }
  async function lastCheck() {
    const raw = await fs.readFile(report, "utf8").catch((error) => {
      if (error.code !== "ENOENT") throw error;
    });
    return raw ? JSON.parse(raw) : undefined;
  }
  async function stop(preserveConfiguration = false) {
    const previous = await reachable();
    try { await run("/bin/launchctl", ["bootout", target]); } catch (error) {
      if (await loaded()) throw error;
    }
    if (!preserveConfiguration && await enabled()) await fs.rename(plist, plist + ".disabled");
    if (previous) {
      for (let i = 0; i < 40; i++) {
        try { process.kill(previous.pid, 0); } catch { return; }
        await sleep(200);
      }
      throw Error("The background host is still stopping.");
    }
  }
  return { supported, enabled, load, reachable, configure, check, lastCheck, stop };
};
