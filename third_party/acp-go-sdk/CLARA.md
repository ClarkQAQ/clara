# Clara ACP SDK patch

Runtime Go files, go.mod and LICENSE from
[github.com/coder/acp-go-sdk v0.13.5](https://github.com/coder/acp-go-sdk/tree/v0.13.5).
The root go.mod selects this local copy. No generation tools, fixtures,
examples or upstream tests are needed for the runtime package.

In connection.go, Connection.receive uses math.MaxInt for scanner.Buffer
instead of a fixed 10 MiB allocation ceiling. The scanner grows on demand.
The upstream API has no per-connection scanner option. This change applies
to requests and responses, including tool events and extensions. Queue
drain after disconnection and cancellation ordering are unchanged.

On upgrade, use an upstream option when available. Otherwise copy the
non-test Go files from the new tagged module, keep the license, and reapply
this one change. Run `go test ./pkg/core -run TestACP` and
`sh scripts/verify-go-modules.sh` from the repository root.
