CODE_PACKAGES := ./cmd/clara-code ./internal/cli/... ./internal/clipboard/... ./internal/coding/... ./internal/filelock/... \
	./internal/session/... ./internal/setting/... ./internal/terminal/... \
	./pkg/appwire/... ./pkg/core/... ./pkg/model/... ./pkg/tool/... ./pkg/util/... ./examples/...

.PHONY: build-cloud build-code check-code

build-cloud:
	go build -o clara-cloud ./cmd/clara-cloud

build-code:
	go build -o clara-code ./cmd/clara-code

check-code:
	go test $(CODE_PACKAGES)
	go test -race $(CODE_PACKAGES)
	go vet $(CODE_PACKAGES)
	go tool golangci-lint run $(CODE_PACKAGES)
	go build ./cmd/clara-code ./examples/...
