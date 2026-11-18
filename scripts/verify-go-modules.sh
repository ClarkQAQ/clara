#!/bin/sh
set -eu

CDPATH= cd "$(dirname "$0")/.."
export GOWORK=off

verify_dir=$(mktemp -d "${TMPDIR:-/tmp}/clara-verify-modules.XXXXXX")
trap 'rm -rf "$verify_dir"' EXIT
verify_mod="$verify_dir/go.mod"
cp go.mod "$verify_mod"
cp go.sum "$verify_dir/go.sum"

go mod download -modfile="$verify_mod"
replaced_modules=$(go list -m -modfile="$verify_mod" -f '{{if .Replace}}{{if .Replace.Version}}{{.Path}}{{end}}{{end}}' all)
for path in $replaced_modules; do
    go mod download -modfile="$verify_mod" "$path"
    replacement=$(go list -m -modfile="$verify_mod" -f '{{.Replace.Path}}@{{.Replace.Version}}' "$path")
    source_dir=$(go list -m -modfile="$verify_mod" -f '{{.Dir}}' "$path")

    # Use the cache identity as the requirement. A local replacement lets Go
    # load the original go.mod even when it declares a different module name.
    go mod edit "-droprequire=$path" "-dropreplace=$path" "-require=$replacement" "-replace=$replacement=$source_dir" "$verify_mod"
done

go mod verify -modfile="$verify_mod"
