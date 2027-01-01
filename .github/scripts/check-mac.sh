#!/usr/bin/env bash
set -euo pipefail
umask 022
test "$RUNNER_ENVIRONMENT" = github-hosted
test "$GITHUB_REPOSITORY" = loomx-ai/yobo
test "$GITHUB_REF" = refs/heads/verify/desktop-0.2.1
test "$(uname -m)" = arm64
sw_vers -productVersion
base="Yobo-0.2.1-mac-arm64"
old=/Applications/Yobo.app
test ! -e "$old"
case "$PREVIOUS" in
  0.1.0) oldsum=05082666b67e55da8018ed18f2de80a553f08a74af26d949be962e781e08978b ;;
  0.2.0) oldsum=b5a658866364974c3a0ac97de6d14d8372b5876afd57b6e4eeb876b324763ad5 ;;
  *) exit 1 ;;
esac
[[ "$DIGEST" =~ ^[0-9a-f]{64}$ ]]
cd "$RUNNER_TEMP"
curl -q -fLsS --retry 3 --retry-all-errors --proto '=https' -o previous.zip "https://github.com/loomx-ai/yobo/releases/download/v$PREVIOUS/Yobo-$PREVIOUS-mac-arm64.zip"
echo "$oldsum  previous.zip" | shasum -a 256 -c -
echo "$DIGEST  $base.zip" | shasum -a 256 -c -
shasum -a 256 -c "$base.sha256"
mkdir -p install next test
ditto -x -k previous.zip install
ditto -x -k "$base.zip" next
ln "$base.zip" "test/$base.zip"
mv install/Yobo.app "$old"
next="$RUNNER_TEMP/next/Yobo.app"
for app in "$old" "$next"; do
  codesign --verify --deep --strict "$app"
  xcrun stapler validate "$app"
  spctl --assess --type execute --verbose "$app"
done
test "$(plutil -extract CFBundleShortVersionString raw "$old/Contents/Info.plist")" = "$PREVIOUS"
test "$(plutil -extract CFBundleShortVersionString raw "$next/Contents/Info.plist")" = 0.2.1
requirement=$(codesign -d -r- "$old" 2>&1 | sed -n 's/^designated => //p')
test -n "$requirement"
codesign --verify -R="$requirement" "$next"
hdiutil verify "$base.dmg" >/dev/null
codesign --verify --strict "$base.dmg"
xcrun stapler validate "$base.dmg"
spctl --assess -t open --context context:primary-signature -vv "$base.dmg"
mount="$RUNNER_TEMP/mounted"
mkdir "$mount"
hdiutil attach "$base.dmg" -readonly -nobrowse -mountpoint "$mount"
trap 'hdiutil detach "$mount" >/dev/null || true' EXIT
test "$(readlink "$mount/Applications")" = /Applications
codesign --verify --deep --strict "$mount/Yobo.app"
xcrun stapler validate "$mount/Yobo.app"
python3 "$GITHUB_WORKSPACE/.github/scripts/verify-app.py" "$next" "$mount/Yobo.app"
hdiutil detach "$mount"
trap - EXIT
cd "$GITHUB_WORKSPACE"
xcrun swiftc .github/scripts/relaunch.swift -o "$RUNNER_TEMP/confirm-relaunch"
app="$old/Contents/MacOS/Yobo"
testscript=.github/scripts/check-installed.cjs
catalog=apps/shared/agent-catalog.json
if ! node "$testscript" "$app" upgrade "$catalog"; then
  plutil -extract CFBundleShortVersionString raw "$old/Contents/Info.plist" || true
  for report in "$HOME"/Library/Caches/ai.loomx.yobo.ShipIt/ShipIt*.log; do
    if test -s "$report"; then
      tail -15 "$report" | sed -E 's#(https?|file)://[^ ]+#[URL]#g;s#[a-zA-Z0-9_-]{36,}#[redacted]#g' | cut -c1-240
    fi
  done
  exit 1
fi
"$RUNNER_TEMP/confirm-relaunch"
sleep 4
pkill -TERM -x Yobo || true
sleep 3
codesign --verify --deep --strict "$old"
test "$(plutil -extract CFBundleShortVersionString raw "$old/Contents/Info.plist")" = 0.2.1
test -s "$RUNNER_TEMP/test-storage/yobo.sqlite"
# Check a private snapshot including any remaining WAL, without writing to the test profile.
db="$RUNNER_TEMP/test-storage/yobo.sqlite"
test -s "$db"
verify_dir=$(mktemp -d "$RUNNER_TEMP/db-snapshot-XXXXXX")
cp "$db" "$verify_dir/yobo.sqlite"
if test -s "$db-wal"; then cp "$db-wal" "$verify_dir/yobo.sqlite-wal"; fi
test "$(sqlite3 "$verify_dir/yobo.sqlite" 'pragma quick_check')" = ok
test "$(sqlite3 "$verify_dir/yobo.sqlite" "select count(*) from sqlite_master where type='table'")" -gt 0
python3 .github/scripts/verify-app.py "$next" "$old"
xcrun stapler validate "$old"
spctl --assess --type execute --verbose "$old"
echo "Installed 0.2.1 matches the signed ZIP. Previous database present and healthy."
node "$testscript" "$app" new "$catalog"
