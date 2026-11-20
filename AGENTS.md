# Repository Guidelines

## 项目结构

- `main.go` 是 Go 服务入口。`internal/server/` 处理 HTTP 和 Connect RPC，`internal/agent/` 管理会话，`internal/db/entstore/` 管理 Ent 数据库和事务。
- `pkg/go-bash/` 维护本地 shell 沙箱的 go-bash 实现。
- `proto/clara/v1/` 定义 RPC 契约，生成代码位于 `internal/rpc/` 和 `web/src/rpc/`。`ent/schema/` 定义实体，生成代码位于 `ent/`。
- React 与 TypeScript 源码及样式位于 `web/src/`，静态资源放在 `web/public/`。Go 二进制嵌入 Vite 生成的 `web/dist/`。

## 构建与本地开发

使用 Go 1.27、Bun 和 `protoc`。运行 `sh scripts/verify-go-modules.sh` 下载依赖并校验模块缓存，Clara Code 和 Gluglog 使用 `go.mod` 中固定的 Forgejo 版本。

- `(cd web && bun install --frozen-lockfile)` 按锁文件安装前端依赖。
- `go generate .` 生成 Go Protobuf、Connect 和 API 文档。`(cd web && bun run generate:rpc)` 单独生成 TypeScript，前端的 `dev` 和 `build` 会自动执行此步骤。
- `go generate ./...` 生成 Go RPC 和 Ent 代码，并构建 Web 资源。单独生成 Ent 可运行 `go generate ./ent`。
- 首次启动按 `README.md` 从 `.env.example` 创建本地配置。用 `go run . keygen` 生成密钥，可设 `MODEL_DEMO=true` 使用确定性模型。`go run . server` 启动服务，默认监听 `127.0.0.1:8080`。
- `(cd web && bun run dev)` 启动 Vite 开发服务器，默认代理到本地 Go 服务。`go build -o clara-cloud .` 构建含 Web 资源的二进制。

## 代码风格

Before adding or changing the web UI, read [DESIGN.md](DESIGN.md) and follow its layout, component, motion, and interaction testing guidance.

Go 使用 `gofmt` 和制表符缩进。前端使用两个空格缩进，组件名用 `PascalCase`，文件名沿用 `form-controls.tsx` 一类的小写连字符格式。修改 RPC 或 Ent 实体时，编辑对应的 `.proto` 或 Ent Schema，再重新生成。业务查询需同时兼容 SQLite 和 PostgreSQL。用 `go vet ./...` 检查 Go，RPC 生成会用 `protoc --fatal_warnings` 检查 Protobuf。

## 测试

Go 测试使用标准库 `testing`，与实现放在同一目录，采用 `*_test.go` 和 `TestXxx` 命名。运行 `go test ./...`，涉及并发时加跑 `go test -race ./...`。当前没有配置覆盖率门槛，行为变更应覆盖关键路径和回归场景。

新增或修改前端功能时，运行 `(cd web && bun run build && bun test)`，并按 [DESIGN.md](DESIGN.md) 在浏览器中验证受影响的关键流程和回归场景。按改动选择浏览器和视口。需要启动后端时使用独立的临时数据目录，需要模型回复时可设置 `MODEL_DEMO=true`。

## 提交与 Pull Request

提交标题简短并以动作开头，例如 `修复会话恢复时的状态更新`。PR 说明改动原因和验证结果，有关联 issue 时附链接，界面改动附截图。提交前排除 `.env`、`data/` 和 `test-results/` 等本地产物。
