const { test } = require("node:test");
const assert = require("node:assert/strict");
const { nextVersion, verifyVersion } = require("./release-version.cjs");

test("only the first explicit stable patch may match the manifest", () => {
  const current = "0.1.0";
  assert.equal(nextVersion(current, [], "patch", current), current);
  assert.equal(nextVersion(current, [], "patch"), "0.1.1");
  assert.equal(verifyVersion(current, [current], "patch", current), current);
  for (const kind of ["rc", "minor", "major"]) {
    assert.throws(() => nextVersion(current, [], kind, current));
  }
  for (const tag of ["0.0.1", "0.1.0-rc.1", current, "0.1.1"]) {
    assert.throws(() => nextVersion(current, [tag], "patch", current), /must increase/);
  }
  assert.throws(() => nextVersion(current, [], "patch", "0.0.1"), /must increase/);
  assert.throws(() => nextVersion("0.1.0-rc.1", [], "patch", "0.1.0-rc.1"), /channel/);
});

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
  assert.throws(() => nextVersion("0.1.0", [], "unknown", "1.0.0"));
  assert.throws(() => nextVersion("0.1.0", [], "patch", "9007199254740992.0.0"));
});

test("publication can resume the planned version until a newer tag exists", () => {
  const planned = "0.1.1-rc.2";
  const tags = ["0.1.1-rc.1", planned];
  assert.equal(verifyVersion("0.1.0", [], "rc", planned), planned);
  assert.equal(verifyVersion("0.1.0", tags, "rc", planned), planned);
  assert.throws(() => nextVersion("0.1.0", tags, "rc", planned), /must increase/);
  assert.throws(() => verifyVersion("0.1.0", [...tags, "0.1.1"], "rc", planned), /must increase/);
  assert.throws(() => verifyVersion("0.1.0", tags, "rc", ""), /Missing planned version/);
});
