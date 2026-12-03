#!/bin/sh
set -eu

CDPATH= cd "$(dirname "$0")/.."

set -- ./cmd/clara-code ./internal/cli/... ./internal/clipboard/... ./internal/coding/... ./internal/filelock/... \
    ./internal/session/... ./internal/setting/... ./internal/terminal/... \
    ./pkg/appwire/... ./pkg/core/... ./pkg/model/... ./pkg/tool/... ./pkg/util/... ./examples/...

go test "$@"
go test -race "$@"
go vet "$@"
go tool golangci-lint run "$@"
go build ./cmd/clara-code ./examples/...
