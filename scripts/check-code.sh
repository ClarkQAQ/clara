#!/bin/sh
set -eu

CDPATH= cd "$(dirname "$0")/.."

code_packages=$(go tool clara-modules packages code)
set -- ./cmd/clara-code ./ent/code/... $code_packages ./pkg/... ./examples/...

go test "$@"
go test -race "$@"
go vet "$@"
go tool golangci-lint run "$@"
go build ./cmd/clara-code ./examples/...
