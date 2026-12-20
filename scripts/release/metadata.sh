#!/usr/bin/env bash
set -euo pipefail

revision="$(git rev-parse HEAD)"
test "$revision" = "$GITHUB_SHA"
test "$(git rev-parse --is-shallow-repository)" = false
count="$(git rev-list --count HEAD)"
web="$(git rev-parse HEAD:web HEAD:proto | sha256sum)"
builder="$(git hash-object scripts/release/build-web.sh)"
lock="$(git rev-parse HEAD:web/bun.lock)"
{
  echo "version=r$count.g${revision:0:12}"
  echo "web=${web%% *}-$builder"
  echo "lock=$lock"
} >> "$GITHUB_OUTPUT"
