#!/usr/bin/env bash

# Both publishers require the complete matrix and verify it after transfer.
cd "$1" || exit 1
assets=(clara-code-{linux,darwin}-{amd64,arm64}.tar.gz clara-code-windows-{amd64,arm64}.zip)
for asset in "${assets[@]}"; do
  test -s "$asset"
  cat "$asset.sha256"
done > SHA256SUMS
sha256sum "${assets[@]}" | cmp - SHA256SUMS
assets+=(SHA256SUMS)
