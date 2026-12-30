#!/usr/bin/env bash
set -euo pipefail

: "${VERSION:?}"
mkdir -p "$1"
cp cmd/clara-container/Dockerfile "$1/"
GOWORK=off GOPRIVATE=forgejo.gulugulu.moe CGO_ENABLED=0 GOOS=linux GOARCH=amd64 \
  go build -mod=readonly -trimpath -buildvcs=false -ldflags "-s -w -buildid= -X main.version=$VERSION" \
  -o "$1/clara-container-linux-amd64" ./cmd/clara-container
