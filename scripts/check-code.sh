#!/bin/sh
set -eu

CDPATH= cd "$(dirname "$0")/.."

set -- ./cmd/clara-code ./ent/code/... ./internal/cli/... ./internal/coding/... ./internal/deviceagent/... \
    ./internal/store/code/... ./internal/setting/... ./internal/terminal/... \
    ./pkg/... ./examples/...

go test "$@"
go test -race "$@"
go vet "$@"
go tool golangci-lint run "$@"
go build ./cmd/clara-code ./examples/...
