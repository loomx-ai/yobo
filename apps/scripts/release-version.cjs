const { execFileSync } = require("node:child_process");

function parseVersion(version) {
  const match = /^(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)(?:-rc\.([1-9]\d*))?$/.exec(version);
  if (!match) throw Error("Expected X.Y.Z or X.Y.Z-rc.N");
  const parts = match.slice(1).map(Number);
  if (!parts.slice(0, match[4] ? 4 : 3).every(Number.isSafeInteger)) throw Error("Invalid version number");
  return [...parts.slice(0, 3), match[4] ? parts[3] : Infinity];
}

function compare(left, right) {
  const other = parseVersion(right);
  for (const [index, value] of parseVersion(left).entries()) {
    if (value !== other[index]) return value - other[index];
  }
  return 0;
}

function nextVersion(current, tags, kind, explicit) {
  const latest = tags.reduce((best, tag) => compare(tag, best) > 0 ? tag : best, current);
  const [major, minor, patch, candidate] = parseVersion(latest);
  const stable = `${major}.${minor}.${patch}`;
  const versions = {
    major: `${major + 1}.0.0`,
    minor: `${major}.${minor + 1}.0`,
    patch: candidate === Infinity ? `${major}.${minor}.${patch + 1}` : stable,
    rc: candidate === Infinity ? `${major}.${minor}.${patch + 1}-rc.1` : `${stable}-rc.${candidate + 1}`,
  };
  const version = explicit || versions[kind];
  if (compare(version, latest) <= 0) throw Error("Release version must increase");
  if ((kind === "rc") !== version.includes("-rc.")) throw Error("Version does not match release channel");
  return version;
}

if (require.main === module) {
  const tags = execFileSync("git", ["tag", "-l", "v[0-9]*"], { encoding: "utf8" })
    .split("\n").filter(Boolean).map(tag => tag.slice(1));
  console.log(nextVersion(require("../package.json").version, tags, process.env.KIND, process.env.VERSION));
}

module.exports = { nextVersion };
