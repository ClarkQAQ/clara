#!/usr/bin/env bash
set -euo pipefail

: "${PROTOC_URL:?}" "${PROTOC_SHA256:?}"
cache="$HOME/.cache/clara-protoc"
mkdir -p "$cache"
archive="$cache/$PROTOC_SHA256.zip"
compiler="$(mktemp -d)"
trap 'rm -r -- "$compiler"' EXIT

verify_protoc() {
  printf '%s  %s\n' "$PROTOC_SHA256" "$1" | sha256sum --check --strict
}

if ! verify_protoc "$archive" >/dev/null 2>&1; then
  curl --fail --silent --show-error --location --retry 3 --proto '=https' --proto-redir '=https' \
    --output "$compiler/protoc.zip" "$PROTOC_URL"
  verify_protoc "$compiler/protoc.zip"
  mv "$compiler/protoc.zip" "$archive"
fi
unzip -q "$archive" 'bin/*' 'include/*' -d "$compiler"
export PATH="$compiler/bin:$PATH"
protoc --proto_path=proto --fatal_warnings --descriptor_set_out=/dev/null proto/cloud/v1/*.proto
cd web
bun install --frozen-lockfile
bun run build
