#!/usr/bin/env bash
set -euo pipefail

cd web
bun install --frozen-lockfile
bun run build
