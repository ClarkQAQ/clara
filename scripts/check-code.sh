#!/bin/sh
set -eu

CDPATH= cd "$(dirname "$0")/.."

set -- ./cmd/clara-code ./ent/code/... ./internal/cli/... ./internal/clipboard/... ./internal/coding/... ./internal/deviceagent/... ./internal/filelock/... \
    ./internal/store/code/... ./internal/setting/... ./internal/terminal/... \
    ./pkg/appwire/... ./pkg/core/... ./pkg/codemode/... ./pkg/model/... ./pkg/tool/... ./pkg/util/... ./examples/...

go test "$@"
go test -race "$@"
go vet "$@"
go tool golangci-lint run "$@"
go build ./cmd/clara-code ./examples/...
