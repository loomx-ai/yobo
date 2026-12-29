const assert = require("node:assert/strict");
const fs = require("node:fs");
const os = require("node:os");
const path = require("node:path");
const test = require("node:test");
const temp = require("temp");

test("Windows installer temporary files support sync and callback cleanup with literal paths", async () => {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), "yobo-packaging-"));
  temp.track();
  try {
    for (const sync of [true, false]) {
      const dir = temp.mkdirSync({ dir: root, prefix: "[installer]-" });
      const file = temp.openSync({ dir: root, prefix: "[installer]-" });
      fs.closeSync(file.fd);
      fs.writeFileSync(path.join(dir, "nested.txt"), "test");
      const kept = path.join(root, "keep.txt");
      fs.writeFileSync(kept, "keep");

      const counts = sync ? temp.cleanupSync() : await temp.cleanup();
      assert.deepEqual(counts, { files: 1, dirs: 1 });
      assert.equal(fs.existsSync(dir), false);
      assert.equal(fs.existsSync(file.path), false);
      assert.equal(fs.readFileSync(kept, "utf8"), "keep");
    }
  } finally {
    fs.rmSync(root, { recursive: true, force: true });
  }
});
