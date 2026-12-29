# Clara WebSocket patch

The runtime sources, go.mod and LICENSE.txt are from
[github.com/coder/websocket v1.8.15](https://github.com/coder/websocket/tree/v1.8.15).
The module is pinned by the root go.mod and selected by a local replace.
Tests, examples and upstream test helpers are omitted.

The upstream public API does not expose the five-second control frame budget.
In read.go (handleControl) and write.go (writeControl), remove the nested
context.WithTimeout and unused time imports. Ping payloads and Pong writes
follow the caller's context, including cancellation. The separate close
handshake, teardown and diagnostic response handling run after closure or
failure and keep upstream cleanup behavior.

On upgrade, prefer an equivalent public option if available. Otherwise refresh
the runtime files from the pinned module, reapply these changes, then run
`go test ./pkg/util/httputil -run TestWebSocketControlDeadline` and
`sh scripts/verify-go-modules.sh` from the repository root.
