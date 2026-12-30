#!/usr/bin/env bash
set -euo pipefail

version=${1:?Missing candidate version}
if [[ "$(node -p "require('./apps/package.json').version")" != "$version" ]]; then
  (cd apps && npm version "$version" --ignore-scripts --no-git-tag-version)
fi
node - "$version" <<'NODE'
const manifest = require("./apps/package.json");
const lock = require("./apps/package-lock.json");
if (![manifest, lock, lock.packages[""]].every(entry => entry.version === process.argv[2])) {
  throw Error("Manifest and lockfile must match the candidate version");
}
NODE
git add -- apps/package.json apps/package-lock.json
