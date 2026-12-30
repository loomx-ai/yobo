const { createHash } = require("node:crypto");
const fs = require("node:fs");
const path = require("node:path");
const { pathToFileURL } = require("node:url");

function stableVersion(value) {
  return typeof value === "string" && /^(0|[1-9]\d{0,8})\.(0|[1-9]\d{0,8})\.(0|[1-9]\d{0,8})$/.test(value);
}

function candidate(release, current, arch) {
  if (release?.prerelease || release?.draft || !release?.tag_name?.startsWith("v")) return;
  const version = release.tag_name.slice(1);
  if (!stableVersion(version) || version.localeCompare(current, "en", { numeric: true }) <= 0) return;
  const name = `Yobo-${version}-mac-${arch}.zip`;
  const asset = release.assets?.find(entry => entry.name === name && entry.state === "uploaded");
  if (!Number.isSafeInteger(asset?.size) || asset.size <= 0 || !/^sha256:[a-f0-9]{64}$/.test(asset.digest)) return;
  return { version, name, size: asset.size, digest: asset.digest };
}

async function downloadArchive(response, archive, offer, progress) {
  if (response.status !== 200 || !response.body) throw Error("Update download failed.");
  const file = await fs.promises.open(archive, "wx", 0o600);
  try {
    const hash = createHash("sha256");
    let received = 0;
    let percent = 0;
    for await (const chunk of response.body) {
      received += chunk.byteLength;
      if (received > offer.size) throw Error("Unexpected update size.");
      hash.update(chunk);
      await file.writeFile(chunk);
      const next = Math.floor(100 * received / offer.size);
      if (next !== percent) progress(received);
      percent = next;
    }
    if (received !== offer.size || `sha256:${hash.digest("hex")}` !== offer.digest)
      throw Error("Update verification failed.");
  } finally {
    await file.close();
  }
}

module.exports = function startUpdates({ app, updater, repository, note, notify, restart, fetchURL = fetch }) {
  if (!repository || !/^[a-z0-9-]+\/[a-z0-9_-][a-z0-9_.-]*$/i.test(repository)) return;
  const current = app.getVersion();
  if (!stableVersion(current)) return;
  let offer, state, directory, retry;
  let checking = false;
  const lifetime = new AbortController();
  function publish(phase, received) {
    state = phase && { phase, current, version: offer.version, size: offer.size, received };
    if (!lifetime.signal.aborted) notify(state);
  }
  function cleanup() {
    if (!directory) return;
    try {
      fs.rmSync(directory, { recursive: true, force: true });
    } catch {}
    directory = undefined;
  }
  function fail() {
    cleanup();
    clearTimeout(retry);
    if (!offer || lifetime.signal.aborted) return;
    note?.("update", "failed");
    publish("failed");
  }
  async function check() {
    if (checking || (state && !["available", "failed"].includes(state.phase))) return;
    checking = true;
    try {
      note?.("update", "checks");
      const response = await fetchURL(`https://api.github.com/repos/${repository}/releases/latest`, {
        headers: { Accept: "application/vnd.github+json" },
        signal: AbortSignal.any([lifetime.signal, AbortSignal.timeout(20000)]),
      });
      if (!response.ok && response.status !== 404) throw Error("Release check failed.");
      const next = response.ok ? candidate(await response.json(), current, process.arch) : undefined;
      if (lifetime.signal.aborted || (state && !["available", "failed"].includes(state.phase))) return;
      if (next?.version === offer?.version && next?.digest === offer?.digest) return;
      offer = next;
      if (offer) note?.("update", "available");
      publish(offer && "available");
    } catch {
      if (!lifetime.signal.aborted) note?.("update", "failed");
    } finally {
      checking = false;
    }
  }
  async function download(version) {
    if (!offer || version !== offer.version || !["available", "failed"].includes(state.phase)) return;
    publish("downloading", 0);
    try {
      directory = await fs.promises.mkdtemp(path.join(app.getPath("temp"), "yobo-update-"));
      lifetime.signal.throwIfAborted();
      const archive = path.join(directory, offer.name);
      const url = `https://github.com/${repository}/releases/download/v${version}/${offer.name}`;
      const response = await fetchURL(url, {
        signal: AbortSignal.any([lifetime.signal, AbortSignal.timeout(20 * 60 * 1000)]),
      });
      await downloadArchive(response, archive, offer, received => publish("downloading", received));
      const feed = path.join(directory, "update.json");
      await fs.promises.writeFile(feed, JSON.stringify({ name: version, url: pathToFileURL(archive).href }), {
        flag: "wx", mode: 0o600,
      });
      lifetime.signal.throwIfAborted();
      publish("installing");
      updater.setFeedURL({ url: pathToFileURL(feed).href });
      if (state.phase === "installing") updater.checkForUpdates();
    } catch {
      fail();
    }
  }
  async function finish(version, context) {
    if (state?.phase !== "ready" || version !== offer.version) return;
    publish("restarting");
    try {
      if (!await restart(version, context)) {
        publish("waiting");
        retry = setTimeout(() => publish("ready"), 5000);
        retry.unref();
      }
    } catch {
      fail();
    }
  }
  updater.on("error", fail);
  updater.on("update-not-available", fail);
  updater.on("update-downloaded", () => {
    if (state?.phase !== "installing") return;
    cleanup();
    note?.("update", "downloaded");
    publish("ready");
  });
  void check();
  const timer = setInterval(check, 24 * 60 * 60 * 1000);
  timer.unref();
  app.once("before-quit", () => {
    lifetime.abort();
    clearInterval(timer);
    clearTimeout(retry);
    cleanup();
  });
  return { status: () => state, download, finish };
};

module.exports.refreshHost = async function refreshHost({ session, digest, request, background, binary, args, environment, onBusy }) {
  if (session.serverSha256 === digest) return session;
  try {
    await request("/device-sync/handover", {});
    await background.configure(binary, args, environment);
    await background.stop(true);
  } catch (error) {
    await request("/device-sync/handover", { cancel: true }).catch(() => {});
    if (error.code !== "HOST_BUSY") throw error;
    await onBusy();
    return session;
  }
  const replacement = await background.load();
  if (replacement.serverSha256 !== digest) throw Error("The background host did not start.");
  return replacement;
};
