# Clara Cloud

Clara Cloud 在一个 Go 服务中运行普通 Agent 会话和账号唯一的常驻 Clara。常驻 Clara 能创建、跟进和管理同账号的普通会话。账号、会话、文件索引、设备、模型路由、请求日志与审计分别使用 SQLite，账号工作空间使用 SHA-256 寻址的 Blob 存储。

## 本地启动

需要 Go 1.27、Bun，以及位于当前目录旁边的 `clara-code` 和 `go-bash` checkout。构建按 `go.mod` 的相对 `replace` 解析依赖。

```sh
(cd web && bun install --frozen-lockfile)
go generate ./...
cp .env.example .env
go run . keygen
```

把 `keygen` 输出的三项密钥写入本地 `.env`。配置 `MODEL_ENDPOINT`、`MODEL_API_KEY`、`MODEL` 和 `MODEL_PROTOCOL`，或设置 `MODEL_DEMO=true` 使用确定性验证模型。

```sh
go run . server
```

默认监听 `http://127.0.0.1:8080`。密码注册仅在 `ACCOUNT_REGISTRATION=true` 时开放。全新数据库的首位成功开户账号（含已配置的 OIDC）自动成为管理员。用 `go run . admin admin@example.test` 提升已注册账号，重复执行安全，邮箱不存在时报错。生产运行可用 `go build -o clara-cloud .` 生成带 Web 资源的二进制，数据目录应持久化。一个数据目录由一个服务进程持有。

## 执行与存储

- `local:///` 是账号共享工作空间。Agent 文件工具和 go-bash 操作同一棵树。技能放在 `/.agents/skills/<name>/SKILL.md`，贴纸放在 `/.agents/stickers`。Clara 的持久记忆从 `/.agents/MEMORY.md` 加载。
- Clara 可使用已授权设备。将部署的 SSH 公钥安装到目标账号，并在设置中填写设备别名、主机端口和独立核对过的主机指纹。命令用 `ssh://<别名>/路径`，文件用 `sftp://<别名>/路径`。
- `BLOB_BACKEND=localfs` 将对象存放在 `DATA_ROOT/blobs`。`s3fs` 使用 AWS SDK 的凭据链，配置 `S3_BUCKET`、`S3_REGION` 和 `S3_PREFIX`，S3 兼容服务可用 `S3_ENDPOINT`。SQLite 仍留在数据目录。每个部署使用独占的桶前缀。切换后端前需迁移已有对象。
- OIDC 配置 `WEB_PUBLIC_URL` 和 `OIDC_PROVIDERS`，回调地址为 `/oidc/<名称>/callback`。已存在的密码账号不会仅凭同名邮箱自动绑定第三方身份。
- 渠道配置需要 `SECRETS_CONFIG_KEY`。微信使用 iLink 扫码，企微使用 AI Bot WebSocket，Telegram 使用 Bot API token 和 Chat ID。自动化用五段 Cron，默认 UTC，也接受 Cron 解析器支持的显式时区。
- 管理后台位于设置侧栏。先创建模型渠道，配置 Responses、Chat Completions 或两者，再创建对外模型并为它排序候选。每个候选可指定一个密钥或全部启用的密钥。自动模式在有序候选间切换，手动模式只在所选候选的密钥范围内尝试。相同协议直通，其他组合使用 `clara-code/pkg/model/relay` 转换。网关支持 Responses 压缩和 WebSocket。客户端使用在账号设置中生成的独立 API 密钥。上下文续接缓存按账号隔离，缓存丢失时客户端需重发上下文。
- 渠道密钥、自定义 Header 和 JSON 参数使用 `SECRETS_CONFIG_KEY` 加密。自定义 Header 覆盖默认鉴权，也用于从上游 `/v1/models` 拉取模型。模型可选配固定推理档位和显示名称。Agent 使用固定档位请求上游，留空的显示名称使用默认名称。请求中提供的推理设置优先于渠道的自定义参数。模型价格随请求保留版本和用量。可通过 `BILLING_CURRENCY` 为全站单价指定统一币种，默认留空。修改该设置不会换算金额或改写历史日志。
- 请求日志默认保留 30 天和 10 万条已结束记录，审计默认保留 90 天。保留策略、按时间段查看及 JSONL 导出都在管理后台。管理员可手动清除指定时间段的已结束请求。
- 请求日志默认记录输入和输出原文，管理员可在保留策略中关闭。两侧分别受 `REQUEST_LOG_BODY_LIMIT_BYTES` 限制，默认各为 2 MiB。超限时舍弃该侧正文。JSONL 默认导出元数据，勾选后可包含已保存的正文。
- 语音配置沿用 Breeze TTS 的环境变量。
- 日志可用 `LOG_FILE` 额外收集 JSON 记录。终端按级别高亮，重定向输出为 JSON。部署系统负责轮转该文件。

分库版本从空目录初始化。若已有 `clara.sqlite3`，请将 `DATA_ROOT` 改为新的数据目录。渠道支持文字收发。Telegram 与微信支持普通附件和图片，微信支持语音转写输入。企微出站将附件名称附在消息中。桌面设备接入预留在设备边界。

## 验证

```sh
go generate ./...
go build ./...
go test ./...
go test -race ./...
go vet ./...
go tool buf lint
(cd web && bun run build && bunx playwright install chromium firefox && node verify.mjs)
```

浏览器验收使用独立的临时数据库和确定性模型。Go 测试使用本地 SSH/SFTP、S3 兼容 HTTP、企微 WebSocket 和模型中继桩，无需使用生产凭据。
