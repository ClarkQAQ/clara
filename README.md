# Clara

Clara 在一个 Go 服务中运行对话 Agent 和账号唯一的个人 Agent。个人 Agent 能创建、跟进和管理同账号的对话。业务数据统一使用 Ent，默认存到本地 SQLite；账号工作空间使用 SHA-256 寻址的 Blob 存储。

## 本地启动

需要 Go 1.27、Bun 和 PATH 中的 Protocol Buffers 编译器 `protoc`。`go.mod` 从 Forgejo 拉取固定版本的 Clara Code 和 Gluglog，go-bash 源码随本仓库维护在 `pkg/go-bash/`。

```sh
sh scripts/verify-go-modules.sh
(cd web && bun install --frozen-lockfile)
go generate ./...
cp .env.example .env
go run . keygen
```

校验脚本下载依赖，并用临时模块清单调用原生 `go mod verify`，按实际下载名称校验替换模块的缓存。单独运行 `go mod verify` 会触发 Go 对短模块名的[已知校验问题](https://github.com/golang/go/issues/49118)。需要联调同级的 Clara Code checkout 时，可用 `go work init . ../clara-code` 创建本地 workspace。

把 `keygen` 输出的两项密钥写入本地 `.env`。启动服务必须提供有效的 `SECRETS_CONFIG_KEY`，缺失或格式错误时服务会在打开数据库前退出。配置 `MODEL_ENDPOINT`、`MODEL_API_KEY`、`MODEL` 和 `MODEL_PROTOCOL`，或设置 `MODEL_DEMO=true` 使用确定性验证模型。

```sh
go run . server
```

默认监听 `http://127.0.0.1:8080`。全新数据库默认开放密码注册。首位成功开户的账号（含已配置的 OIDC）自动成为管理员，可在「管理后台 → 运行设置」关闭密码注册。用 `go run . admin admin@example.test` 提升已注册账号，重复执行安全，邮箱不存在时报错。生产运行可用 `go build -o clara-cloud .` 生成带 Web 资源的二进制，数据目录应持久化。一个数据目录由一个服务进程持有。

`DATABASE_URL` 留空时，服务使用 `DATA_ROOT/clara-ent.sqlite3` 并启用 WAL。填写 PostgreSQL 连接 URL 可切换到独占数据库，连接账号需具备初始化表的权限；一个数据库只运行一个服务进程。服务启动时由 Ent 建表并应用兼容性增量变更，`admin` 只连接已经初始化的库。不再支持旧分库或自动搬迁旧数据；切换后端不会搬迁任何数据或 Blob。

### 开发库的独立附件消息迁移

部署新版前可用 `go run . migrate-message-attachments --dry-run` 检查现有消息。停止开发服务并备份数据库后，使用同一份 `.env` 运行 `go run . migrate-message-attachments --apply`。迁移保留原消息引用和文件路径，重新分配时间线序号。服务启动后刷新打开的页面。

## 运行设置

在「管理后台 → 运行设置」调整账号注册、登录有效期、Agent 并发、订阅档位、文件和存储配额、回收站保留期，以及 Breeze 音色和生成参数。设置保存在数据库中，修改记录可在审计记录中查看。登录有效期用于新签发的会话。调短回收站保留期会让超过新期限的 Wiki 页面和资料空间提前过期，普通文件仍按删除时记录的期限恢复。Breeze 地址、数据库连接和启动密钥由环境变量配置。

## API 文档

服务启动后访问 [RapiDoc](http://127.0.0.1:8080/api/rpc/swagger/)，可浏览 [Swagger JSON](http://127.0.0.1:8080/api/rpc/swagger/api.json) 并试调一元 Connect RPC。先调用 `Login` 获取会话令牌，在文档的鉴权框填入完整的 `Bearer <会话令牌>`。管理员接口需要管理员会话。模型中继使用账号设置里生成的独立 API 密钥。

在支持 HTTP 请求文件的编辑器中打开 [docs/api.http](docs/api.http)。填写本地测试账号的邮箱与密码，运行 `Login`，再把响应中的 `token` 填入 `@token`。可以用 `GetAuthMethods` 验证匿名访问，用 `GetAccount` 验证登录状态。调用流式方法时请使用 Connect 客户端，游标及响应事件见各接口的说明。

RPC 契约和接口说明维护在 `proto/clara/v1/`。`go generate .` 使用 `go.mod` 锁定的插件生成 Go Protobuf、Connect、Swagger JSON 和 `docs/api.http`。`(cd web && bun run generate:rpc)` 使用前端锁定的插件生成 TypeScript，前端的 `dev` 和 `build` 也会先执行此步骤。`go generate ./...` 会调用前端构建，生成供 Go 二进制嵌入的 Web 资源。

### 升级到统一 API 前缀

后端接口统一使用 `/api` 前缀，旧接口地址返回 404。升级时将前端与 Go 服务一起更新，并同步修改外部调用方的配置。

- Connect 客户端的 Base URL 使用 `https://clara.example.com/api/rpc`。
- OpenAI 兼容客户端的 Base URL 使用 `https://clara.example.com/api/v1`，包括 WebSocket 客户端使用的 Responses 路径。
- 在 OIDC 提供方登记 `https://clara.example.com/api/oidc/<名称>/callback`，并从 `/api/oidc/<名称>/start` 发起登录。
- 更新自动化发送端的 Webhook 地址为 `/api/automations/<规则ID>/inbox`。可以在规则详情重新复制地址。
- 升级前签发的上传中继地址、文件下载票据和日志导出票据可重新申请。

开发时，Vite 将 `/api` 请求转发到 `CLARA_DEV_BACKEND`，默认目标为 `http://127.0.0.1:8080`。部署使用反向代理时，将 `/api` 路径和浏览器发送的 `Host`（含端口）原样交给 Go 服务，并为模型中继启用 WebSocket 升级。若代理负责终止 HTTPS，由代理将 `X-Forwarded-Proto` 覆写为外部请求的协议，并让 Go 服务只接受代理的转发流量。

聊天朗读使用 Connect RPC 服务端流。反向代理应逐块转发 `/api/rpc/clara.v1.CloudService/StreamMessageSpeech` 的响应并传递客户端断开。NGINX 可对该接口关闭响应缓冲（`proxy_buffering off`）。

## 执行与存储

对话 Agent 与个人 Agent 使用独立调度器，共享模型、文件能力以及账号额度。两类执行都存入 `runs`，按运行类型区分；`resident_agents` 和 `resident_events` 保存个人 Agent 的身份和收件事件。个人 Agent 没有待处理输入时不调用模型，预留内部 tick 事件入口，尚未启动周期 tick。

个人 Agent 通过 `manage_conversations` 管理当前账号的普通对话，包括查看归档记录、创建、代发、停止、改名、置顶、归档/恢复、删除、配置模型、计划模式、答疑、批准计划及队列操作。`send` 默认 `mode=queue`，显式 `mode=steer` 可补充当前执行；返回 `dispatch_id`、`message_id`、状态和已分配的 `turn_id`。代发气泡及队列显示个人 Agent 的当前名称，用户发送接口不能指定该身份。

`delegations` 持久化委派与执行关联。成功、失败、停止、未知中断和取消都会生成去重的内部回调，目标对话删除后仍保留结果快照。个人 Agent 自动读取回调并决定下一步，暂停、额度不足或等待确认时延后处理。对话 Agent 提问会通知个人 Agent，等待答复期间释放计算槽位。个人 Agent 可回答问题和批准计划，未知操作结果仍须用户核对确认。用户需要了解结果或进展时，个人 Agent 通过 `message_send` 发送普通消息。停止会取消绑定该执行但尚未读取的委派，其他排队消息保留暂停状态。撤销、清空、归档或删除会取消对应的排队委派并回调。

`messages` 是永久收发记录，`agent_contexts` 是独立的工作上下文。压缩、折叠、重启和重置只影响上下文；明确删除对话或账号仍删除相应数据。`compress_context` 保存摘要，`fold_context` 保留检索提示和当前交流，`message_search` 支持正文检索、原文分段续读和邻近消息分页，不返回思考或工具调用。普通对话保留分支检查点；个人 Agent 完成运行后释放恢复检查点，下一次运行直接读取持久上下文。

已保存的普通对话支持回复评价。首次手动评价会在管理后台保存截至被评回复的对话快照，包含已记录的工具输入和输出。改评、撤回、重新生成回复和删除原对话后，管理员仍可查看这份快照。每轮执行失败也会自动记录一条「执行错误」评价，内容为结构化错误详情及会话和轮次标识。删除账号时清除该账号的评价和快照。

两套 Agent 共用 Clara Code 的提示词组装框架，并各自读取账户级 `AGENTS.md`。对话 Agent 使用 Coding 基底，支持计划审批和持续目标。个人 Agent 使用独立的秘书、陪伴和管理角色提示词，可用 `get_plan` 和 `update_plan` 管理自己的工作清单。工作区规则、重要记忆和当前任务状态通过独立的提示词窗口装入模型请求，窗口与工作上下文一起校验和保存。

提示词和工具引导集中在 `internal/agent/prompts` 的 Markdown 模板中，随 Go 二进制嵌入。可用工具、运行模式和工作区参数由 Go 提供。内置 Agent 的 Responses 请求把基础提示词、角色和能力策略合并到 `input` 的首条 `developer` 消息，让上游可以复用稳定的提示词前缀。

个人 Agent 的默认名称为 Clara。定制弹窗可改名、选择预设头像或上传图片。个人 Agent 的系统提示词在每个模型步骤读取当前名称。收到改名产生的 `profile.name_changed` 内部事件时，个人 Agent 可以在网页聊天里简短回应。

个人 Agent 默认使用独立绘制的 SVG 动态头像。头像保持固定的圆形边界，空闲时朝正面，不跟随鼠标。开心时睁眼微笑，好奇时轻轻侧探，拒绝时左右摆头，动作结束后回正。点击或键盘激活可轻互动。空闲时会自然眨眼、低频自主看向侧边，当前输入框打字时呈现认真听的反应；工作或需要处理的状态不会被输入回应覆盖。减少动态时显示静态表情，导航头像保持静态。

个人 Agent 可用 `face_expression` 表达 `gentle`、`happy`、`shy`、`surprised`、`wink`、`concerned`、`love`、`affirm`、`curious` 或 `refuse`，持续四秒，仅在个人 Agent 的 Web 头像上展示。肯定和拒绝只表达态度，不表示任务成功或执行失败；刷新、切换会话或重连不补播旧表情。

个人 Agent 的 Web 与外部聊天渠道共享上下文，通过 `channel_list` 发现目标，再用 `message_send(channel, text, attachments?, reply_to?)` 显式发送。个人 Agent 默认直接回复，需要指明上下文时可通过 `reply_to` 选择同一渠道的消息。每次调用发一句简短纯文本，代码或格式化内容通过附件交付。模型普通文本不会自动成为 个人 Agent 回复。每次工具发信独立持久化、去重和投递，结果未知时需核对后重试。Web 汇总所有渠道消息，显示来源／目标和投递状态。普通对话保持流式回复。

个人 Agent 的提示词提供 Web 发信示例，要求问题、进度和结果都通过工具发送。针对已消费的用户／渠道输入，如果模型以非空文本结束却没有对应的发信记录，运行时会持久化一次内部提醒，让模型纠正；仍只输出文本时将运行标为失败。主动空文本结束和内部事件允许静默，内部正文不会自动转为聊天消息。纠正状态随检查点恢复，已有发信记录不会因纠正而重复发送。

无法确认来源的旧消息显示“历史渠道未知”。个人 Agent 专用 RPC 包括 `GetClara`、`SendClaraMessage`、`GetClaraTimeline`、`WatchClara`、`StopClaraRun`、`ControlClara` 与 `RewriteClaraContext`，原有 RPC 入口继续兼容。

- Agent 默认在 `local:///mnt/space` 工作。文件工具和本地 go-bash 共享资料树。go-bash 无网络，可用 `which` 查询沙箱命令。创建项目时，从「资料库 → 文件」选择一个工作文件夹。对话 Agent 把项目文件夹挂载为 `/mnt/space`，通过只读的 `/mnt/account` 查阅账号资料库。项目规则保存在 `/mnt/project/AGENTS.md`。旧版中可访问整个资料库的项目需要先在项目设置中选择文件夹。
- Agent 可以通过 `/mnt/conversation` 查找本账号已发布的历史附件，也可以用 `message_search` 查到附件路径。临时会话产生的附件仅在该会话可见。支持视觉的模型可以用 `image_view` 打开图片。
- 在「设置 → 个性化 → 自定义指令」分别编辑 个人 Agent 和对话 Agent 的规则。各自工作区的 `/mnt/AGENTS.md` 指向对应文件，保存后从下一次模型请求生效，留空可停用。升级后原账户全局规则用于对话 Agent，个人 Agent 的配置初始为空。
- 技能和贴纸在资料库的独立页面管理，对应 `/mnt/skills` 和 `/mnt/stickers`。指令、技能和贴纸的挂载点不可删除或改名，内容计入账户容量。技能支持一个 ZIP 导入多个技能和批量导出，上传同名包时先确认再整包替换。
- 重要记忆在「设置 → 个性化」编辑，对应 `/mnt/MEMORY.md`，保存角色设定、稳定偏好和重要事实。Agent 在首轮载入，每批新输入到达时按内容摘要检测更新。长期记忆在「资料空间 → 记忆」管理，所有 `.md` 文档平铺在 `/mnt/index` 根目录，例如 `/mnt/index/偏好.md`。新记忆可使用 OKF frontmatter。Agent 用 `list` 每页浏览最多 50 篇，用 `search` 每页搜索最多 12 篇，并通过游标继续。用 `stat` 查看元信息、用 `read` 阅读正文。临时聊天保存为普通聊天后，从下一轮开始使用账户记忆。
- 「资料库 → 对话」集中显示已保存对话的收发文件和语音，保留原文件名并标注来源对话。从「文件」发送的附件保存独立副本。删除聊天时可以一并移除其附件，账号会记住上次确认的选择。
- 普通文件、文件夹和对话文件可以多选移入回收站，直到永久删除或到期才释放账户容量。默认保留 7 天，可在「管理后台 → 运行设置」调整；技能和贴纸的删除及替换直接生效。
- 在「设置 → 连接」管理账号的 SSH 密钥和设备。每个账号可以生成多把密钥。为连接选择账户密钥，把公钥安装到主机的登录账号，再填写连接别名和主机端口。主机指纹可手动填写，也可留空，由首次 SSH 握手记录。之后的连接会核对已保存的指纹。启用连接后，该账号的 个人 Agent 和对话 Agent 可用 `ssh://<别名>/路径` 执行命令、用 `sftp://<别名>/路径` 读写文件。计划模式可读取目标和所有上游均已保存主机指纹的 SFTP 路径。
- 在 SSH 连接中可以选择同账号的另一条连接作为跳板，组成多跳路径。每一跳使用自己的登录用户、账户密钥和可信主机指纹，并需启用连接。中转主机需允许 SSH 转发到下一跳。停用任一上游连接会暂停依赖它的路径。
- 从部署级 SSH 密钥升级时，已有连接会显示待配置密钥。逐台安装账号公钥，编辑连接选择对应密钥，然后测试连接。迁移完成后可从目标的授权列表移除旧部署公钥，并清理环境中的 `SECRETS_SSH_PRIVATE_KEY`。
- `BLOB_BACKEND=localfs` 将对象存放在 `DATA_ROOT/blobs`。Blob 后端独立于数据库选择。切换 Blob 后端前需迁移已有对象。

  使用 `BLOB_BACKEND=s3fs` 时，设置 `S3_BUCKET`、`S3_ACCESS_KEY_ID` 和 `S3_SECRET_ACCESS_KEY`。每个部署使用独占的 `S3_PREFIX`。`S3_REGION` 默认是 `us-east-1`，可按提供商要求设置签名区域。`S3_ENDPOINT` 留空时使用 Amazon S3 区域端点，填写时使用自定义端点的路径式寻址。AWS S3 的凭据需要桶上的 `s3:ListBucket` 权限，以及对象前缀上的 `s3:GetObject`、`s3:PutObject` 和 `s3:DeleteObject` 权限。

  `S3_UPLOAD_MODE` 和 `S3_DOWNLOAD_MODE` 默认均为 `relay`，由服务端中继文件。设置 `S3_UPLOAD_MODE=presigned` 后，浏览器可用预签名 PUT 将文件上传到私有桶的暂存前缀，服务端校验后再发布。为工作台的 Web 来源在 S3 配置 CORS，允许 `PUT`、`Content-Type` 和 `If-None-Match`。浏览器会自动发送签名所需的 `Content-Length`。`S3_PUBLIC_ENDPOINT` 可指定浏览器可达的路径式 S3 API 端点，留空时沿用 `S3_ENDPOINT`。`S3_PRESIGN_TTL` 默认 `5m`。

  设置 `S3_DOWNLOAD_MODE=redirect` 后，服务端验证下载凭据再返回 302。省略 `S3_CDN_URL` 时使用浏览器 S3 API 端点。设置 CDN 地址时，它的基路径后会附加对象键。`S3_CDN_SIGNED=true` 使用 S3 预签名 GET，CDN 应原样转发路径和签名查询参数，并遵守私有响应的缓存规则。若回源时使用另一 Host，设置 `S3_CDN_SIGNING_HOST` 为实际回源 Host。为工作台的 Web 来源允许跨域 GET，以支持编辑器读取文本。使用 Cloudflare R2 时，普通自定义域名本身无法验证 R2 的 S3 预签名。

  `S3_CDN_SIGNED=false` 时，需设置独立的 `S3_CDN_PUBLIC_BUCKET`，并让 CDN 的基地址映射到该桶。交付桶与私有桶使用同一 S3 API 和签名区域，服务端凭据需要交付桶的写入和清理权限。公开下载使用交付桶中的副本，取得公开地址的人可以直接访问它，CDN 缓存期限由部署配置决定。

  匿名交付适用于普通文件和贴纸。记忆、指令、索引和技能 ZIP 继续走私有地址。可为私有桶内 `S3_PREFIX` 下的 `.transfers/` 和交付桶内的 `downloads/` 配置生命周期规则，保留时间应长于签名有效期。

  新对象以 SHA-512 内容摘要命名，并校验 CRC32 IEEE。旧 SHA-256 对象可以按原键读取和去重，升级时无需迁移对象。

  从旧版升级时，将 `AWS_ACCESS_KEY_ID`、`AWS_SECRET_ACCESS_KEY` 和临时凭据的 `AWS_SESSION_TOKEN` 分别迁到 `S3_ACCESS_KEY_ID`、`S3_SECRET_ACCESS_KEY` 和 `S3_SESSION_TOKEN`。原本依赖 AWS 配置文件、SSO 或 IAM 角色的部署，由部署系统获取凭据并提供同一组变量。轮换临时凭据后重启服务。沿用原桶、前缀和端点即可访问现有对象。
- 设置 `OIDC_PROVIDERS` 启用 OIDC，在提供方登记每个 Web 访问地址对应的完整回调 URL，例如 `https://clara.example.com/api/oidc/<名称>/callback`。本地开发可使用 `localhost` 或 `127.0.0.1` 的 HTTP 地址。用户在「账号与安全」显式关联第三方身份。用 OIDC 复核敏感操作时，提供方须支持 `max_age=0` 并返回 `auth_time`。
- 设置 `ACCOUNT_PASSKEYS=true` 启用通行密钥，密钥绑定到当前 Web 域名。生产环境使用稳定的 HTTPS 域名，本地可用 `http://localhost:8080`。更换域名前，先确认用户还可通过密码或已关联的 OIDC 身份登录，以便在新域名添加通行密钥。
- 邮箱换绑使用 SMTP。设置 `SMTP_ADDR` 和 `SMTP_FROM`，需要认证时同时设置 `SMTP_USERNAME` 和 `SMTP_PASSWORD`。默认使用 `SMTP_TLS_MODE=starttls`，直连 TLS 时使用 `tls`。用户复核身份后验证新邮箱，换绑成功后旧邮箱会收到通知，其他登录会话将被撤销。
- 管理后台位于设置侧栏。先创建模型渠道，配置 Responses、Chat Completions 或两者，再创建对外模型并为它排序候选。每个候选可指定一个密钥或全部启用的密钥。自动模式在有序候选间切换，手动模式只在所选候选的密钥范围内尝试。相同协议直通，其他组合使用 `clara-code/pkg/model/relay` 转换。网关支持 Responses 压缩和 WebSocket。客户端使用在账号设置中生成的独立 API 密钥。上下文续接缓存按账号隔离，缓存丢失时客户端需重发上下文。
- 渠道密钥、自定义 Header 和 JSON 参数使用 `SECRETS_CONFIG_KEY` 加密。自定义 Header 覆盖默认鉴权，也用于从上游 `/v1/models` 拉取模型。模型可选配固定推理档位和显示名称。Agent 使用固定档位请求上游，留空的显示名称使用默认名称。请求中提供的推理设置优先于渠道的自定义参数。
- 启动服务需要配置 `BILLING_CURRENCY`，示例配置使用 `CNY`。账务币种随数据库初始化保存。模型单价以每百万 Token 计，默认价格和每个计价时段都有名称。管理端请求日志保留请求开始时的价格快照和最终请求金额。
- 运行设置中的订阅档位可配置多个自动重置的额度窗口或设为无限制。管理员在账号管理中开通、续期、更换或结束订阅，并调整余额。收费请求优先使用套餐，套餐不可用时使用余额。用户在「设置 → 使用情况」查看额度进度、余额和自己的模型请求记录。
- 在管理后台编辑模型时，可按模型时区为指定星期的全天或时段设置周期单价。例如周一、三、五全天使用一套单价，周二、四、六 17:00–22:00 使用另一套。区间包含开始时间，结束时刻起使用下一段适用的单价。结束时间早于开始时间时，区间延续到次日。各规则不能重叠，其余时段使用基础单价。请求日志记录请求开始时选定的单价。
- 请求日志默认保留 30 天和 10 万条已结束记录，审计默认保留 90 天。保留策略、按时间段查看及 JSONL 导出都在管理后台。管理员可手动清除指定时间段的已结束请求。
- 请求日志默认记录输入和输出原文，管理员可在保留策略中关闭。同一保留策略也可调整输入和输出各自的正文上限，默认各为 2 MiB。超限时舍弃该侧正文。JSONL 默认导出元数据，勾选后可包含已保存的正文。
- 使用 `SPEECH_HTTP_URL` 连接 Breeze TTS，在「管理后台 → 运行设置 → 语音」管理音色和生成参数。`SPEECH_WS_URL` 接受 `ws://`、`wss://` 及对应的 `http://`、`https://` 写法。留空时从 Breeze 的健康接口发现 WebSocket 端口。
- 运行日志输出到 stderr，交互终端按级别着色。`STD_LOG_LEVEL` 默认是 `info`，`DEBUG=true` 开启本地 Debug 日志。可通过 `LOG_FILE` 额外写入 JSON 日志，文件轮转由部署系统负责。
- 设置 `GLUGLOG_ENDPOINT` 可将运行日志批量上传到 Gluglog。`GLUGLOG_TENANT_ID` 默认是 `default`，`GLUGLOG_LEVEL` 独立控制上传级别，默认是 `info`。

### 聊天渠道

在服务端 `.env` 中配置 `TELEGRAM_BOT_TOKEN` 启用 Telegram。配置 `WECOM_BOT_ID` 和 `WECOM_SECRET` 启用企业微信 AI 机器人长连接。每个平台在同一个部署中使用一个共享机器人，修改配置后重启服务。Telegram 使用 `getUpdates` 长轮询，Bot 的 Webhook 需要关闭。

打开个人 Agent 的聊天，点击右上角的详情按钮，选择平台打开「随时联系」面板。Telegram 和企业微信使用配对码，配对码 30 分钟内有效且只能使用一次。向目标私聊直接发送配对码。Telegram 群聊请发送 `/pair@机器人用户名 配对码`，企业微信群聊请 `@机器人` 后发送配对码。Bot 确认后网页会刷新绑定。群成员可以在群内触发 个人 Agent，回复也在群内可见。微信使用 iLink 扫码。升级后，旧的手工绑定需要重新配对，已有聊天记录仍可读。

渠道支持文字收发。Telegram 与微信支持普通附件和图片，微信支持语音转写输入。企业微信出站将附件名称附在消息中。桌面设备接入预留在设备边界。

### 团队资料空间

个人文件、技能、贴纸和长期记忆列在「资料空间」侧栏上方。你可以从文件、文件夹和技能的操作菜单邀请已注册的账号。文件和文件夹支持查看或编辑，技能共享为只读。接收者在「与我共享」接受邀请，并确认允许 Agent 使用哪个版本的共享技能。你创建的和别人共享给你的资料空间列在侧栏下方。统一的「创建」菜单可新建页面、文件夹和资料空间，也可上传文件。底部的回收站集中管理已删除的个人文件、Wiki 页面和资料空间。

在「资料空间」创建团队 Wiki，并按邮箱邀请已注册的账号。编辑者可以实时协作修改页面，查看者可以阅读。页面目录中的 `page.md` 使用 OKF 格式保存 YAML 元信息和 Markdown 正文。页面可添加子页和附件，正文与附件占用创建账号的容量。从个人资料库加入页面的文件作为空间内的独立副本管理。

所有执行 Agent 默认可以查阅和管理账号有权限的资料空间，包括 个人 Agent、普通聊天、自动化、临时聊天和隔离项目。空间角色仍决定可执行的操作：查看者只读，编辑者可维护页面，所有者可管理空间。计划模式和研究子 Agent 只使用读取工具。`@` 引用和项目知识库用于指定优先来源；资料空间权限与项目的文件沙箱、资料库和记忆隔离分别管理。临时聊天中提交的资料修改同样会持久保存。

空间和页面底部的聊天窗口是普通聊天的快捷视图，与完整聊天共用会话、历史和消息队列。窗口默认恢复该空间最近的聊天，也可以新建或切换聊天。会话的通用 `meta.context` 记录关联空间，页面发送的消息额外记录当时的页面上下文；切换视图或修改默认上下文不会改变已经提交的消息目标。

Agent 在 `/mnt/wiki` 使用通用文件工具创建、修改和移动空间内的页面，并管理回收站。正文编辑和元信息修改分别检查版本，工具写入与幂等回执在同一事务提交。升级时迁移每页当前正文和共享关系，清理旧评论与历史正文快照。实时协作保留近期同步步骤，较旧的连接重新读取当前正文。

页面正文上限为 256 KiB，附件沿用后台运行设置中的单文件大小上限。协作编解码随 Web 构建嵌入 Go 二进制。修改编辑器后可在 `web` 中运行 `bun run generate:wiki`，再运行后端测试。用 `CLARA_WIKI_SCALE_TEST=1 go test ./internal/knowledge -run TestWikiCatalogScale -v` 运行万篇目录和检索验收，配置 `TEST_POSTGRES_DSN` 时一并验证 PostgreSQL。

### 自动化

在侧栏创建规则，输入 个人 Agent 收到事件后应执行的任务。Cron 使用五段表达式，默认 UTC，也支持表达式内指定时区。Cron 规则可「立即运行」一次，包括已暂停的规则。IMAP 通过 TLS 连接公网邮箱，使用账号和应用密码。首次连通后开始收取新邮件，恢复时从上次位置继续收取。

HTTP 和 IMAP 消息都显示在规则详情的收件箱。个人 Agent 将消息读入执行上下文后，状态更新为已读。已启用的规则支持手动添加消息并触发 个人 Agent。删除时会取消尚未交给 个人 Agent 的投递。

从 HTTP 收件箱规则详情复制地址和令牌。令牌加密保存，可在详情中显示或复制。升级后，旧令牌继续接收消息。在详情点击「重置令牌」可生成可查看的新令牌，随后将发送端更新为新值。外部系统可发送任意 JSON（最多 64 KiB），并用可选字符串字段 `subject`、`topic` 和 `body` 提供标题、主题和正文。

```sh
curl 'https://clara.example.com/api/automations/<规则ID>/inbox' \
  -H 'Authorization: Bearer <收件令牌>' \
  -H 'Content-Type: application/json' \
  -H 'Idempotency-Key: incident-123' \
  -d '{"topic":"payments","subject":"服务告警","body":"请检查支付队列"}'
```

`202` 确认消息已接收，响应含事件 `id`。重试时复用相同的 `Idempotency-Key` 和原始正文，可获得原回执，即使消息已删除。相同键用于不同正文或暂停期间提交新消息时返回 `409`。

## 验证

```sh
go generate ./...
go build ./...
go test ./...
go test -race ./...
go vet ./...
protoc --proto_path=proto --fatal_warnings --descriptor_set_out=/dev/null proto/clara/v1/*.proto
(cd web && bun run build && bun test)
```

Go 测试使用本地 SSH/SFTP、S3 兼容 HTTP、企微 WebSocket 和模型中继桩，无需使用生产凭据。

新增或修改前端功能时，在浏览器中验证受影响的流程，按改动选择浏览器和视口。可使用临时数据目录启动本地服务，并设置 `MODEL_DEMO=true` 验证模型交互。交互检查见 [DESIGN.md](DESIGN.md#narrow-screens-and-interaction-checks)。

Face 状态单测可用 `(cd web && bun test ./face-state.test.ts)` 单独运行。运行 `(cd web && bun run dev)` 后打开 `/face-preview.html`，可交互检查十种情绪、运行状态、输入回应、实际尺寸和减少动态。该预览仅用于开发。

### Ent 持久层验证

Ent Schema 位于 `ent/schema/`。通过 `go generate ./ent` 调用固定版本的 `go tool ent` 生成，不需要脚本、Atlas CLI 或托管服务。Go 依赖缓存就绪后可离线生成。

`go test -v ./internal/db/entstore` 默认使用临时 SQLite。要运行 PostgreSQL 用例，将 `TEST_POSTGRES_DSN` 设为本机专用测试库的连接 URL；测试会创建并删除独立的临时 schema，连接用户需有建 schema 权限。不配置时会明确跳过 PostgreSQL 用例。可通过 `CLARA_MIGRATED_SNAPSHOT` 指定已停机并完成检查点的 Ent 数据目录，再运行 `go test ./internal/db/entstore -run TestMigratedSnapshot`；测试只改副本，不启动后台任务。
