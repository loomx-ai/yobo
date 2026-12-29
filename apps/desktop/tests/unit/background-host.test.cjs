const assert = require("node:assert/strict");
const fs = require("node:fs/promises");
const os = require("node:os");
const path = require("node:path");
const test = require("node:test");
const vm = require("node:vm");

test("failed bootout preserves background mode while launchd still lists the job", async (t) => {
  const dir = await fs.mkdtemp(path.join(os.tmpdir(), "yobo-background-host-"));
  t.after(() => fs.rm(dir, { recursive: true, force: true }));
  const source = await fs.readFile(path.join(__dirname, "../../background-host.cjs"), "utf8");
  const module = { exports: {} };
  let status;
  const commands = [];
  vm.runInNewContext(source, {
    module,
    process: { pid: 100, getuid: () => 501 },
    require(name) {
      if (name !== "node:child_process") return require(name);
      return { execFile: (_path, [command], callback) => {
        commands.push(command);
        if (command === "bootout") return callback(Error("bootout failed"));
        assert.equal(command, "print");
        if (status) return callback(Object.assign(Error("launchctl print failed"), { code: status }));
        callback(null);
      } };
    },
  });
  const host = module.exports({ home: dir, profile: dir, supported: true, packaged: true });
  await host.configure("/fixture/server", [], {});
  const plist = await fs.readFile(path.join(dir, "Library/LaunchAgents/ai.loomx.yobo.host.plist"), "utf8");
  assert.match(plist, /<key>AssociatedBundleIdentifiers<\/key><array><string>ai\.loomx\.yobo<\/string><\/array>/);
  await assert.rejects(host.stop(), /bootout failed/);
  assert.equal(await host.enabled(), true);
  status = 5;
  await assert.rejects(host.stop(), /launchctl print failed/);
  assert.equal(await host.enabled(), true);
  status = 113;
  await host.stop();
  assert.equal(await host.enabled(), false);
  assert.deepEqual(commands, ["bootout", "print", "bootout", "print", "bootout", "print"]);
});
