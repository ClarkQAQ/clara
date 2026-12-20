#!/usr/bin/env bash
set -euo pipefail

for asset in index.html service-worker.js wiki-codec.js; do
  test -s "web/dist/$asset"
done
mkdir -p "$1"
cp Dockerfile "$1/"
GOWORK=off GOPRIVATE=forgejo.gulugulu.moe CGO_ENABLED=0 GOOS=linux GOARCH=amd64 \
  go build -mod=readonly -trimpath -buildvcs=false -ldflags='-s -w -buildid=' \
  -o "$1/clara-cloud-linux-amd64" ./cmd/clara-cloud
