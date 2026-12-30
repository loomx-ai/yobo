#!/usr/bin/env bash
set -euo pipefail

publisher=$PWD/.github/scripts/publish-desktop.sh
verifier=$PWD/.github/scripts/verify-desktop.sh
stage=$PWD/.github/scripts/stage-desktop.sh
fixture=$(mktemp -d)
trap 'rm -rf "$fixture"' EXIT
cd "$fixture"
unset GH_TOKEN GITHUB_TOKEN
export GITHUB_REPOSITORY=example/desktop GITHUB_RUN_ID=123 GITHUB_EVENT_NAME=workflow_dispatch
export GITHUB_REF=refs/heads/main GITHUB_STEP_SUMMARY=$fixture/summary
export KIND=patch VERSION=0.1.0

git init --quiet --bare origin.git
git init --quiet -b main desktop
cd desktop
git remote add origin "$fixture/origin.git"
mkdir apps
echo '{"name":"fixture","version":"0.1.0"}' > apps/package.json
echo '{"name":"fixture","version":"0.1.0","lockfileVersion":3,"packages":{"":{"name":"fixture","version":"0.1.0"}}}' > apps/package-lock.json
git add apps
git -c user.name=fixture -c user.email=fixture@example.org commit --quiet -m initial
GITHUB_SHA=$(git rev-parse HEAD)
export GITHUB_SHA TREE

gh() {
  case "$1 $2" in
    'auth setup-git') ;;
    'api --paginate')
      if [[ "$3" == */assets ]]; then cat remote
      elif [[ -f draft ]]; then echo "v$VERSION"
      fi ;;
    'release view') cat draft ;;
    'release create')
      [[ " $* " == *" --draft "* ]] || return 1
      local preview=false
      if [[ " $* " == *" --prerelease "* ]]; then preview=true; fi
      printf '{"isDraft":true,"isPrerelease":%s,"databaseId":42}\n' "$preview" > draft
      echo draft >> writes ;;
    'release upload')
      printf '%s\tsha256:%s\n' "${4##*/}" "$(sha256sum "$4" | cut -d' ' -f1)" >> remote
      echo upload >> writes ;;
    'release edit')
      [[ " $* " == *" --draft=false "* && " $* " == *" --prerelease "* && " $* " == *" --latest=false "* ]] || return 1
      echo published >> writes ;;
    *) return 1 ;;
  esac
}
export -f gh

publish_and_restage() {
  bash "$stage" "$VERSION"
  TREE=$(git write-tree)
  bash "$publisher"
  git fetch --quiet origin --tags
  test "$(git rev-parse "v$VERSION^")" = "$GITHUB_SHA"
  test "$(git rev-parse "v$VERSION^{tree}")" = "$TREE"
  git switch --quiet --detach "$GITHUB_SHA"
  bash "$stage" "$VERSION"
}

expect_no_writes() {
  : > writes
  if bash "$publisher" 2> failure; then echo "Unexpected publication success" >&2; exit 1; fi
  test ! -s writes
}

: > remote
publish_and_restage
git diff --exit-code HEAD
test "$(cat writes)" = draft
test ! -s remote
: > writes
bash "$publisher"
test ! -s writes
GITHUB_RUN_ID=456 expect_no_writes
echo '{}' > apps/package-lock.json
if bash "$stage" "$VERSION" 2> failure; then exit 1; fi
git restore apps/package-lock.json
rm draft

export KIND=rc VERSION=1.0.0-rc.1
for suffix in mac-arm64-preview.dmg win-x64-preview.exe linux-x64-preview.AppImage; do
  name="Yobo-$VERSION-$suffix"
  mkdir -p "artifacts/${name%.*}"
  (
    cd "artifacts/${name%.*}"
    echo "$suffix" > "$name"
    if [[ "$name" == *.exe ]]; then
      sha256sum -b "$name" > "$name.sha256"
    else
      sha256sum "$name" > "$name.sha256"
    fi
  )
done
digest=$(bash "$verifier")
[[ "$digest" =~ ^[0-9a-f]{64}$ ]]
installer="artifacts/${name%.*}/$name"
cp "$installer.sha256" original
sed 's/preview/other/' original > "$installer.sha256"
if bash "$verifier" 2> failure; then exit 1; fi
cat original original > "$installer.sha256"
if bash "$verifier" 2> failure; then exit 1; fi
mv original "$installer.sha256"
echo changed >> "$installer"
if bash "$verifier" 2> failure; then exit 1; fi
echo "$suffix" > "$installer"
test "$(bash "$verifier")" = "$digest"

publish_and_restage
test "$TREE" != "$(git rev-parse 'HEAD^{tree}')"
test "$(grep -c '^upload$' writes)" -eq 6
test "$(tail -1 writes)" = published

sed '1d' remote > partial
mv partial remote
: > writes
bash "$publisher"
test "$(cat writes)" = $'upload\npublished'

GITHUB_REF=refs/heads/feature expect_no_writes
GITHUB_RUN_ID=456 expect_no_writes
TREE=other expect_no_writes
printf 'unexpected\tsha256:wrong\n' > remote
expect_no_writes
printf '%s\tsha256:wrong\n' "$name" > remote
expect_no_writes
: > remote
echo '{"isDraft":false,"isPrerelease":true,"databaseId":42}' > draft
expect_no_writes
