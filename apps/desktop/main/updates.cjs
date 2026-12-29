module.exports = function startUpdates(app, updater, dialog, translate, repository, note) {
  if (!repository) return;
  let busy = false;
  const reset = () => { busy = false; };
  updater.on("error", () => { note?.("update", "failed"); reset(); });
  updater.on("update-available", () => note?.("update", "available"));
  updater.on("update-not-available", reset);
  updater.on("update-downloaded", () => {
    note?.("update", "downloaded");
    dialog.showMessageBox({
      type: "info", message: translate("Yobo will update the next time you quit the app."),
    }).catch(() => {});
  });
  const check = () => {
    if (busy) return;
    busy = true;
    try {
      updater.setFeedURL({ url: `https://update.electronjs.org/${repository}/darwin-${process.arch}/${app.getVersion()}` });
      note?.("update", "checks");
      updater.checkForUpdates();
    } catch {
      reset();
    }
  };
  check();
  const timer = setInterval(check, 24 * 60 * 60 * 1000);
  timer.unref();
  app.once("will-quit", () => clearInterval(timer));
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
