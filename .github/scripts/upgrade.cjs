const { app, autoUpdater } = require("electron");
const assert = require("node:assert/strict");
const { createHash } = require("node:crypto");
const fs = require("node:fs");
const path = require("node:path");
const { Readable } = require("node:stream");
const startUpdates = require("./updates.cjs");

const root = path.resolve(process.resourcesPath, "../../..");
const target = "0.0.2";
const fail = error => {
  console.error(error);
  app.exit(1);
};
app.setPath("userData", path.join(root, "profile"));
app.setPath("temp", path.join(root, "downloads"));
app.disableHardwareAcceleration();
process.on("unhandledRejection", fail);
process.on("uncaughtException", fail);
app.whenReady().then(() => {
  if (app.getVersion() === target) {
    fs.writeFileSync(path.join(root, "relaunched"), target, { flag: "wx" });
    app.exit(0);
    return;
  }
  assert.equal(app.getVersion(), "0.0.1");
  const name = `Yobo-${target}-mac-${process.arch}.zip`;
  const archive = path.join(root, name);
  const digest = `sha256:${createHash("sha256").update(fs.readFileSync(archive)).digest("hex")}`;
  const size = fs.statSync(archive).size;
  let downloads = 0;
  let received = 0;
  let busy = true;
  const phases = [];
  autoUpdater.on("error", fail);
  const control = startUpdates({
    app, updater: autoUpdater, repository: "example/yobo",
    fetchURL: async url => {
      if (url === "https://api.github.com/repos/example/yobo/releases/latest") {
        return Response.json({ tag_name: `v${target}`, draft: false, prerelease: false,
          assets: [{ state: "uploaded", name, size, digest }] });
      }
      assert.equal(url, `https://github.com/example/yobo/releases/download/v${target}/${name}`);
      downloads++;
      if (downloads === 1) return new Response(Buffer.alloc(123));
      return new Response(Readable.toWeb(fs.createReadStream(archive)));
    },
    notify: status => {
      if (status.phase !== "downloading" || !status.received) {
        phases.push(status.phase);
        console.log(status.phase);
      }
      if (status.phase === "available" || status.phase === "failed") {
        assert.equal(downloads, status.phase === "available" ? 0 : 1);
        setImmediate(() => void control.download(target));
      }
      if (status.phase === "downloading" && status.received) {
        assert.ok(status.received > received);
        received = status.received;
      }
      if (status.phase === "installing") {
        assert.equal(downloads, 2);
        assert.equal(received, size);
      }
      if (status.phase === "ready") setImmediate(() => void control.finish(target, {}));
    },
    restart: async version => {
      assert.equal(version, target);
      if (busy) {
        busy = false;
        return false;
      }
      assert.deepEqual(phases, ["available", "downloading", "failed", "downloading", "installing",
        "ready", "restarting", "waiting", "ready", "restarting"]);
      autoUpdater.quitAndInstall();
      return true;
    },
  });
  setTimeout(() => fail(new Error("Native upgrade timed out")), 90000);
}).catch(fail);
