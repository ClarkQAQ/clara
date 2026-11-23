# go-bash

Clara Cloud embeds this Go shell library as `clara-cloud/pkg/go-bash`.

- The library is based on [mark3labs/go-bash at commit a055aa7](https://github.com/mark3labs/go-bash/tree/a055aa76586428571a43bfa9786134a3511e883c), which documents the upstream implementation and threat model.
- The Clara Cloud root module builds the library and runs its Go tests with their fixtures. See the [license](LICENSE).
- Run `go test ./pkg/go-bash/...` from the repository root to verify the sandbox library on its own.
