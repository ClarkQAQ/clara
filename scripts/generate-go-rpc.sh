#!/bin/sh
set -eu

CDPATH= cd "$(dirname "$0")/.."

if ! command -v protoc >/dev/null 2>&1; then
    echo 'Install the Protocol Buffers compiler (protoc) and add it to PATH.' >&2
    exit 1
fi

plugin_dir=$(mktemp -d "${TMPDIR:-/tmp}/clara-protoc-plugins.XXXXXX")
trap 'rm -rf "$plugin_dir"' EXIT

go build -o "$plugin_dir/" \
    google.golang.org/protobuf/cmd/protoc-gen-go \
    connectrpc.com/connect/cmd/protoc-gen-connect-go \
    github.com/pseudomuto/protoc-gen-doc/cmd/protoc-gen-doc \
    protoc-gen-openapi

mkdir -p internal/rpc docs internal/swagger/docs

protoc --proto_path=proto --fatal_warnings \
    --plugin="protoc-gen-go=$plugin_dir/protoc-gen-go" \
    --go_out=internal/rpc \
    --go_opt=paths=source_relative \
    --plugin="protoc-gen-connect-go=$plugin_dir/protoc-gen-connect-go" \
    --connect-go_out=internal/rpc \
    --connect-go_opt=paths=source_relative \
    --plugin="protoc-gen-doc=$plugin_dir/protoc-gen-doc" \
    --doc_out=docs \
    --doc_opt=docs/connectrpc.http.tmpl,api.http \
    proto/cloud/v1/*.proto

protoc --proto_path=proto --fatal_warnings \
    --plugin="protoc-gen-openapi=$plugin_dir/protoc-gen-openapi" \
    --openapi_out=internal/swagger/docs \
    --openapi_opt=generate_unbound_methods=true \
    --openapi_opt=json_names_for_fields=true \
    --openapi_opt=allow_merge=true \
    --openapi_opt=merge_file_name=api \
    --openapi_opt=openapi_configuration=docs/swagger.yaml \
    --openapi_opt=disable_default_errors=true \
    --openapi_opt=enable_rpc_deprecation=true \
    --openapi_opt=enable_field_deprecation=true \
    --openapi_opt=use_allof_for_refs=true \
    proto/cloud/v1/cloud.proto proto/cloud/v1/knowledge_spaces.proto proto/cloud/v1/account_storage.proto proto/cloud/v1/calendar.proto proto/cloud/v1/sharing.proto
