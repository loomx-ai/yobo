#!/bin/sh
set -eu
cd "$(dirname "$0")/.."
check_dir=$(mktemp -d)
trap 'rm -rf "$check_dir"' EXIT
mkdir -p "$check_dir/server/contracts" "$check_dir/apps/shared"
go run ./scripts --root "$check_dir"
cmp contracts/openapi.json "$check_dir/server/contracts/openapi.json"
cmp contracts/event.schema.json "$check_dir/server/contracts/event.schema.json"
cmp ../apps/shared/schema.ts "$check_dir/apps/shared/schema.ts"
cmp contracts/sync.openapi.json "$check_dir/server/contracts/sync.openapi.json"
cmp ../apps/shared/sync-commands.ts "$check_dir/apps/shared/sync-commands.ts"
