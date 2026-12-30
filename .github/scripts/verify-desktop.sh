#!/usr/bin/env bash
set -euo pipefail

cd artifacts
for suffix in mac-arm64-preview.dmg win-x64-preview.exe linux-x64-preview.AppImage; do
  file="Yobo-$VERSION-$suffix"
  (
    cd "${file%.*}"
    test -s "$file"
    test -s "$file.sha256"
    sha256sum "$file" | diff - <(sed -E 's/^([0-9a-f]{64}) \*/\1  /' "$file.sha256") >&2
  )
done
test "$(find . -type f | wc -l)" -eq 6
sha256sum ./*/* | sha256sum | cut -d' ' -f1
