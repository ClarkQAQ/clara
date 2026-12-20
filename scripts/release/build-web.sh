#!/usr/bin/env bash
set -euo pipefail

: "${PROTOC_URL:?}" "${PROTOC_SHA256:?}"
cache="$HOME/.cache/clara-protoc"
mkdir -p "$cache"
archive="$cache/$PROTOC_SHA256.zip"
if [[ ! -f "$archive" ]]; then
  curl --fail --silent --show-error --location --retry 3 --output "$archive" "$PROTOC_URL"
fi
printf '%s  %s\n' "$PROTOC_SHA256" "$archive" | sha256sum --check --strict
compiler="$(mktemp -d)"
trap 'rm -r -- "$compiler"' EXIT
unzip -q "$archive" 'bin/*' 'include/*' -d "$compiler"
export PATH="$compiler/bin:$PATH"
protoc --proto_path=proto --fatal_warnings --descriptor_set_out=/dev/null proto/cloud/v1/*.proto
cd web
bun install --frozen-lockfile
bun run build
