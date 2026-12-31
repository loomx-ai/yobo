#!/usr/bin/env bash
set -euo pipefail
umask 077

repo=$(pwd -P)
fixture=$(mktemp -d "${RUNNER_TEMP:-${TMPDIR:-/tmp}}/yobo-upgrade.XXXXXXXX")
cd "$fixture"
fixture=$(pwd -P)
keychain="$fixture/test.keychain-db"
identifier="ai.loomx.yobo.upgradetest.${fixture##*.}"
cleanup() {
  if [[ -f "$keychain" ]]; then security delete-keychain "$keychain"; fi
  rm -rf "$fixture" "$HOME/Library/Caches/$identifier.ShipIt"
}
trap cleanup EXIT

openssl_bin="$(brew --prefix openssl@3)/bin/openssl"
password=$("$openssl_bin" rand -hex 24)
keychains=("$keychain")
while IFS= read -r entry; do
  keychains+=("$entry")
done < <(security list-keychains -d user | sed -n 's/^[[:space:]]*"\(.*\)"$/\1/p')
security create-keychain -p "$password" "$keychain"
security list-keychains -d user -s "${keychains[@]}"
security unlock-keychain -p "$password" "$keychain"
"$openssl_bin" req -newkey rsa:2048 -nodes -keyout private.pem -x509 -days 1 -subj "/CN=Yobo Upgrade Test ${fixture##*.}" \
  -addext 'basicConstraints=critical,CA:FALSE' -addext 'keyUsage=critical,digitalSignature' \
  -addext 'extendedKeyUsage=critical,codeSigning' -out cert.pem
"$openssl_bin" pkcs12 -export -legacy -in cert.pem -inkey private.pem -out fixture.p12 -passout "pass:$password"
security import fixture.p12 -k "$keychain" -T /usr/bin/codesign -P "$password"
security set-key-partition-list -S apple-tool:,apple:,codesign: -s -k "$password" "$keychain" >/dev/null
identity=$("$openssl_bin" x509 -in cert.pem -noout -fingerprint -sha1 | cut -d= -f2 | tr -d ':')
security find-identity -p codesigning "$keychain" | grep -F "$identity"
security find-identity -p codesigning | grep -F "$identity"

make_bundle() {
  local bundle="$fixture/$1/Upgrade.app" version=$2
  local info="$bundle/Contents/Info.plist" entry="$bundle/Contents/Resources/app"
  ditto "$repo/apps/node_modules/electron/dist/Electron.app" "$bundle"
  if [[ "$1" == new ]]; then
    # Exercise ShipIt with real dependency notices, including the read-only Go module cache.
    node "$repo/apps/scripts/bundle-notices.mjs"
    ditto "$repo/dist/licenses" "$bundle/Contents/Resources/licenses"
  fi
  mkdir "$entry"
  cp "$repo/.github/scripts/upgrade.cjs" "$repo/apps/desktop/main/updates.cjs" "$entry/"
  printf '{"name":"yobo-upgrade-test","version":"%s","main":"upgrade.cjs"}\n' "$version" > "$entry/package.json"
  plutil -replace CFBundleIdentifier -string "$identifier" "$info"
  plutil -replace CFBundleName -string 'Yobo Upgrade Test' "$info"
  plutil -replace CFBundleVersion -string "$version" "$info"
  plutil -replace CFBundleShortVersionString -string "$version" "$info"
  node - "$repo" "$bundle" "$identity" <<'NODE'
const [repo, app, identity] = process.argv.slice(2);
const { createRequire } = require("node:module");
const local = createRequire(`${repo}/apps/package.json`);
const { signAsync } = createRequire(local.resolve("app-builder-lib/package.json"))("@electron/osx-sign");
signAsync({ app, identity, identityValidation: false, platform: "darwin",
  preAutoEntitlements: false, preEmbedProvisioningProfile: false,
  optionsForFile: () => ({ hardenedRuntime: false, timestamp: "none" }) })
  .catch(error => { console.error(error.message); process.exitCode = 1; });
NODE
  codesign --verify --deep --strict "$bundle"
}

mkdir -p old/profile old/downloads new
make_bundle old 0.0.1
make_bundle new 0.0.2
ditto -c -k --sequesterRsrc --keepParent new/Upgrade.app old/Yobo-0.0.2-mac-arm64.zip
old/Upgrade.app/Contents/MacOS/Electron
for ((attempt=0; attempt<90; attempt++)); do
  if [[ -f old/relaunched ]]; then break; fi
  sleep 1
done
test "$(cat old/relaunched)" = 0.0.2
test "$(plutil -extract CFBundleShortVersionString raw old/Upgrade.app/Contents/Info.plist)" = 0.0.2
codesign --verify --deep --strict old/Upgrade.app
