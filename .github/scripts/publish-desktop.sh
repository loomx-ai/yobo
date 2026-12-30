#!/usr/bin/env bash
set -euo pipefail

test "$GITHUB_EVENT_NAME" = workflow_dispatch
test "$GITHUB_REF" = refs/heads/main
test "$(git rev-parse HEAD)" = "$GITHUB_SHA"
test "$(git write-tree)" = "$TREE"
tag="v$VERSION"
trailer="Yobo-Release-Run: $GITHUB_RUN_ID"

if git show-ref --verify --quiet "refs/tags/$tag"; then
  test "$(git show -s --format=%P "$tag")" = "$GITHUB_SHA"
  test "$(git rev-parse "$tag^{tree}")" = "$TREE"
  git show -s --format=%B "$tag" | grep -Fxq "$trailer"
else
  git config user.name 'github-actions[bot]'
  git config user.email '41898282+github-actions[bot]@users.noreply.github.com'
  git commit --allow-empty -m "chore(release): prepare Yobo $tag" -m "$trailer"
  test "$(git rev-parse 'HEAD^{tree}')" = "$TREE"
  gh auth setup-git
  git push origin "HEAD:refs/tags/$tag"
fi

releases=$(gh api --paginate "repos/$GITHUB_REPOSITORY/releases?per_page=100" --jq '.[].tag_name')
if ! grep -Fxq "$tag" <<< "$releases"; then
  flags=(--verify-tag --draft)
  if [[ "$KIND" == rc ]]; then flags+=(--prerelease); fi
  gh release create "$tag" "${flags[@]}" --title "Yobo $tag" --generate-notes
fi
release=$(gh release view "$tag" --json isDraft,isPrerelease,databaseId)
test "$(jq -r .isDraft <<< "$release")" = true
if [[ "$KIND" != rc ]]; then
  test "$(jq -r .isPrerelease <<< "$release")" = false
  echo "Sign and verify $tag locally before uploading production files. See RELEASING.md." >> "$GITHUB_STEP_SUMMARY"
  exit 0
fi

test "$(jq -r .isPrerelease <<< "$release")" = true
release_id=$(jq -r .databaseId <<< "$release")
remote_assets() {
  gh api --paginate "repos/$GITHUB_REPOSITORY/releases/$release_id/assets" \
    --jq '.[] | [.name, .digest] | @tsv' | sort
}

expected=$(for file in artifacts/*/*; do
  printf '%s\tsha256:%s\n' "${file##*/}" "$(sha256sum "$file" | cut -d' ' -f1)"
done | sort)
existing=$(remote_assets)
while IFS= read -r asset; do
  if [[ -n "$asset" ]] && ! grep -Fxq -- "$asset" <<< "$expected"; then
    echo "Unexpected file or digest in the $tag draft. Check the existing assets before retrying." >&2
    exit 1
  fi
done <<< "$existing"
for file in artifacts/*/*; do
  if ! cut -f1 <<< "$existing" | grep -Fxq "${file##*/}"; then
    gh release upload "$tag" "$file"
  fi
done
test "$(remote_assets)" = "$expected"
gh release edit "$tag" --draft=false --prerelease --latest=false \
  --title "Yobo $tag (preview, no notarization or production signatures)"
