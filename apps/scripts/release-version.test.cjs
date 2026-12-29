const { test } = require("node:test");
const assert = require("node:assert/strict");
const { nextVersion } = require("./release-version.cjs");

test("release candidates increment numerically and promote to stable", () => {
  const tags = ["0.1.1-rc.10", "0.1.1-rc.9"];
  assert.equal(nextVersion("0.1.0", [], "rc"), "0.1.1-rc.1");
  assert.equal(nextVersion("0.1.0", tags, "rc"), "0.1.1-rc.11");
  assert.equal(nextVersion("0.1.0", tags, "patch"), "0.1.1");
  assert.equal(nextVersion("0.1.0", [...tags, "0.1.1"], "patch"), "0.1.2");
  assert.equal(nextVersion("0.1.0", tags, "minor"), "0.2.0");
  assert.equal(nextVersion("0.1.0", tags, "major"), "1.0.0");
  assert.equal(nextVersion("0.1.0", tags, "rc", "1.0.0-rc.1"), "1.0.0-rc.1");
});

test("release versions reject duplicates, downgrades and invalid channels", () => {
  for (const version of ["0.1.1", "0.1.0", "0.1.2-rc.1", "v1.0.0", "1.0.0\nbad", "1.0.00"]) {
    assert.throws(() => nextVersion("0.1.0", ["0.1.1"], "patch", version));
  }
  assert.throws(() => nextVersion("0.1.0", [], "rc", "1.0.0"));
});
