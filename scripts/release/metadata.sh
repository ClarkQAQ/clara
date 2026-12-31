#!/usr/bin/env bash
set -euo pipefail

revision="$(git rev-parse HEAD)"
test "$revision" = "$GITHUB_SHA"
test "$(git rev-parse --is-shallow-repository)" = false
count="$(git rev-list --count HEAD)"
web="$(git rev-parse HEAD:web HEAD:modules HEAD:custom HEAD:cmd/clara-modules HEAD:go.mod HEAD:buf.yaml HEAD:scripts/release/build-web.sh | sha256sum)"
lock="$(git rev-parse HEAD:web/bun.lock)"
{
  echo "version=r$count.g${revision:0:12}"
  echo "web=${web%% *}"
  echo "lock=$lock"
} >> "$GITHUB_OUTPUT"
