import { Code, ConnectError } from '@connectrpc/connect'
import { ErrorDetailSchema, type ErrorDetail } from '../../rpc/cloud/v1/errors_pb'

const requestFailed = '请求失败，请重试'
const serviceFailure = '服务暂时异常，请稍后重试'
const networkFailure = '网络连接失败，请检查网络后重试'
const invalidCredentials = '登录信息无效'

const connectMessages: Partial<Record<Code, string>> = {
  [Code.InvalidArgument]: '输入有误，请检查后重试',
  [Code.DeadlineExceeded]: '请求超时，请重试',
  [Code.NotFound]: '未找到资源',
  [Code.AlreadyExists]: '同名资源已存在',
  [Code.PermissionDenied]: '没有权限执行此操作',
  [Code.ResourceExhausted]: '已达到用量或容量限制',
  [Code.FailedPrecondition]: '当前状态无法执行此操作',
  [Code.Aborted]: '内容已更新，请刷新后重试',
  [Code.OutOfRange]: '输入超出允许范围',
  [Code.Unimplemented]: '此操作暂不可用',
  [Code.Internal]: serviceFailure,
  [Code.Unavailable]: '暂时无法连接服务，请检查网络后重试',
  [Code.DataLoss]: serviceFailure,
  [Code.Unauthenticated]: invalidCredentials,
}

const httpMessages: Partial<Record<number, string>> = {
  400: connectMessages[Code.InvalidArgument],
  401: connectMessages[Code.Unauthenticated],
  403: connectMessages[Code.PermissionDenied],
  404: connectMessages[Code.NotFound],
  405: connectMessages[Code.Unimplemented],
  408: connectMessages[Code.DeadlineExceeded],
  409: '内容有冲突，请刷新后重试',
  410: '资源已失效',
  412: '内容已更新，请重新加载后重试',
  413: '文件或请求超过大小限制',
  415: '不支持此文件格式',
  428: '请重新加载后再保存',
  429: '操作过于频繁，请稍后重试',
  503: connectMessages[Code.Unavailable],
  504: connectMessages[Code.DeadlineExceeded],
  507: '账户容量不足',
}

const reasonMessages: Record<string, string> = {
  settings_limit_invalid: '参数值超出可用范围',
  settings_limit_unknown: '设置项已更新，请重新加载',
  file_conflict: '文件已发生变化，请刷新后重试',
  knowledge_unavailable: '资料空间暂时不可用',
  conversation_reference_unavailable: '引用的聊天不可用，请移除引用或重新选择。',
  payload_too_large: '请求超过大小限制',
  invalid_image: '请上传有效的 PNG、JPEG、GIF 或 WebP 图像',
  document_revision_required: '请重新加载文档后保存',
  document_conflict: '文档已更新，请重新加载后再保存',
  file_too_large_or_incomplete: '文件超过限制或未完整上传',
  download_signing_unavailable: '目前无法下载文件，请稍后重试',
  login_required: '请先登录',
  resource_not_found: '未找到资源',
  resource_exists: '同名资源已存在',
  directory_not_empty: '文件夹不为空',
  operation_forbidden: '不允许此操作',
  resource_invalid: '资源路径或内容无效',
  resource_too_large: '资源超过大小或条目数量限制',
  zip_size_limit: '压缩包超过大小限制',
  storage_quota_exceeded: '账户容量不足',
  knowledge_request_failed: '无法处理资料空间请求，请稍后重试',
  method_not_allowed: '不支持此操作',
  web_build_missing: '界面暂时无法加载',
  file_path_invalid: '文件路径无效',
  file_read_failed: '无法读取文件',
  file_save_failed: '无法保存文件，请检查文件名、同名文件和账号配额',
  file_delete_failed: '无法删除文件',
  oidc_sign_in_failed: '第三方登录失败，请重试',
  nostr_admission_denied: '此 Nostr 公钥未满足站点准入要求',
  nostr_admission_unavailable: '暂时无法连接 Nostr 准入网关，请稍后重试',
  nostr_disabled: '此站点未启用 Nostr 登录',
  nostr_proof_invalid: 'Nostr 签名无效或已过期，请重新签名',
  nostr_event_replayed: '此 Nostr 签名已使用，请重新签名',
  nostr_challenge_invalid: 'Nostr 验证请求无效或已过期，请重试',
  nostr_pubkey_in_use: '此 Nostr 公钥已关联其他账号',
  nostr_already_linked: '此账号已关联 Nostr 公钥',
  nostr_request_invalid: 'Nostr 登录或验证请求无效，请重试',
  audio_model_required: '请填写音频模型 ID',
  audio_format_invalid: '请同时设置采样率和声道数',
  mcp_discovery_failed: '无法连接 MCP 服务或获取工具，请检查连接方式、服务地址和请求头',
  audio_discovery_failed: '无法拉取音频模型，请检查服务地址',
  audio_voices_failed: '无法拉取音色，请检查服务地址和模型 ID',
  audio_builtin_failed: '无法拉取模型内置音色',
  audio_presets_failed: '无法拉取服务端预设',
  asr_audio_invalid: '请使用 16 位 PCM WAV 或 Ogg Opus 音频',
  asr_audio_too_large: '录音超过本次语音识别的大小限制',
  asr_audio_too_long: '录音超过本次语音识别的时长限制',
  asr_busy: '语音识别服务繁忙，请稍后重试',
  asr_timeout: '语音识别超时，请重试',
  asr_unavailable: '语音识别暂不可用，请稍后重试',
  speech_message_not_found: '未找到要朗读的消息',
  speech_message_invalid: '无法朗读此消息',
  speech_not_configured: '当前账户未启用语音合成',
  speech_voice_unavailable: '此音色暂不可用，请选择其他音色',
  speech_busy: '语音服务繁忙，请稍后重试',
  speech_timeout: '等待语音响应超时，请重试',
  speech_unavailable: '语音服务暂不可用，请稍后重试',
  timeline_cursor_invalid: '时间线游标无效，请重新加载',
  timeline_cursor_expired: '时间线已更新，请重新加载',
  calendar_unavailable: '日历暂时不可用',
  runtime_settings_conflict: '运行设置已被更新，请重新加载后再保存',
  runtime_settings_unavailable: '运行设置暂不可用',
  admin_required: '需要管理员权限',
  backup_invalid_file: '备份文件格式无效或数据不完整',
  backup_version_unsupported: '此实例不支持该备份文件版本',
  backup_invalid_selection: '请选择备份中可用的类别',
  backup_too_large: '备份文件超过 32 MiB',
  backup_changed: '目标数据已变化，请重新预览',
  backup_blocked: '请先解决预览中的导入问题',
  backup_unavailable: '暂时无法处理备份，请稍后重试',
  backup_runtime_currency_mismatch: '计费币种与目标实例账本不一致',
  backup_log_retention_invalid: '日志保留策略无效',
  backup_duplicate_id: '备份包含重复的标识',
  backup_channel_encryption_unavailable: '目标实例未配置恢复渠道凭据所需的加密密钥',
  backup_model_channel_missing: '模型路由所需的渠道不存在',
  backup_model_upstream_missing: '模型路由所需的上游模型不存在',
  backup_model_key_missing: '模型路由所需的渠道密钥不存在',
  backup_model_channel_in_use: '模型仍在使用将被移除的渠道配置',
  account_backup_invalid: '账号数据无效或在备份中重复',
  account_backup_exists: '已跳过同一标识的现有账号',
  account_backup_email_conflict: '已跳过，邮箱已被其他账号使用',
  account_backup_oidc_conflict: '已跳过，第三方身份已关联其他账号',
  account_backup_nostr_conflict: '已跳过，Nostr 公钥已关联其他账号',
  account_backup_passkey_conflict: '已跳过，通行密钥已关联其他账号',
  account_backup_api_key_conflict: '已跳过，API 密钥已关联其他账号',
  account_backup_admin_protected: '此操作会移除当前管理员的权限或可用登录方式',
  account_backup_passkey_key_required: '目标实例未配置恢复通行密钥所需的加密密钥',
  account_backup_oidc_unavailable: '目标实例未启用此第三方登录方式',
  account_backup_rp_id_mismatch: '通行密钥绑定的域名与目标实例不匹配',
  account_backup_login_unavailable: '此账号在目标实例没有可用的登录方式',
  preferences_conflict: '偏好设置已被更新，请重新加载后再保存',
  preferences_invalid: '偏好设置无效',
  runtime_settings_empty_patch: '请选择要修改的运行设置',
  runtime_settings_concurrency_range: '并发数超出允许范围',
  runtime_settings_seed_range: '随机种子超出允许范围',
  duration_invalid: '时长超出允许范围',
  credentials_invalid: invalidCredentials,
  registration_disabled: '此站点未开放注册',
  email_in_use: '此邮箱已被使用',
  oidc_account_in_use: '此第三方账号已关联其他账号',
  oidc_already_linked: '此登录方式已关联',
  account_protected: '无法修改此受保护账号',
  account_inactive: '账号已停用',
  display_name_invalid: '显示名称无效',
  account_busy: '账号正在更新，请稍后重试',
  oidc_provider_unavailable: '此第三方登录方式不可用',
  oidc_connection_unavailable: '暂时无法连接第三方登录服务',
  oidc_request_limit: '第三方登录操作过于频繁，请稍后重试',
  oidc_origin_invalid: '当前访问地址不支持第三方登录',
  passkeys_unavailable: '当前无法使用通行密钥',
  passkey_name_invalid: '通行密钥名称无效',
  passkey_challenge_expired: '通行密钥验证已过期，请重试',
  passkey_response_invalid: '通行密钥验证失败，请重试',
  passkey_limit: '已达到通行密钥数量上限',
  passkey_busy: '通行密钥操作过于频繁，请稍后重试',
  passkey_exists: '此通行密钥已添加',
  security_verification_required: '请重新验证身份',
  security_password_invalid: '当前密码不正确',
  password_email_required: '请先在「账号」中添加电子邮箱',
  mfa_code_invalid: '验证码或恢复码不正确',
  mfa_challenge_invalid: '验证已过期，请重新开始',
  mfa_attempts_exceeded: '验证次数过多，请稍后重试',
  mfa_reauth_required: '请先完成两步验证',
  authenticator_already_enabled: '身份验证器 App 已启用',
  authenticator_not_enabled: '身份验证器 App 尚未启用',
  trusted_device_unavailable: '当前会话无法信任此设备',
  delegated_session_forbidden: '当前会话无权执行此操作',
  device_offline: '此设备当前离线',
  desktop_name_invalid: '设备名称须为 1 至 80 个字符',
  desktop_unavailable: '暂时无法访问此设备',
  last_login_method: '账号至少要保留一种登录方式',
  email_change_unavailable: '站点尚未配置邮箱换绑',
  email_change_cooldown: '请等 60 秒再发送验证码',
  email_change_code_invalid: '验证码无效、已过期或已达到尝试上限',
  email_change_address_invalid: '请输入与当前邮箱不同的有效邮箱',
  email_change_delivery_failed: '邮件暂时无法发送，请稍后重试',
  personal_agent_unavailable: '当前套餐不含个人 Agent 和自动化',
  operation_confirmation_required: '请先核对上次中断的操作，并确认继续',
  conversation_locked: '聊天已锁定，请先解锁',
  plan_stale: '此计划已无法实施，请确认当前会话中的最新计划',
  reasoning_model_required: '请选择模型后再设置推理强度',
  queue_changed: '待发送队列已更新，请重新确认',
  queue_paused: '待发送队列已暂停，请保留或清空队列后再发送',
  queue_personal_agent_draft_invalid: '个人 Agent 的排队消息只能取消或用于指导当前运行',
  delegation_arguments_changed: '委派参数已更改，请发起新的委派',
  retry_stale: '只能重新生成最新的回复',
  continue_stale: '本轮已无法继续，请查看最新的运行状态',
  temporary_chat_unsaved: '请先将临时聊天保存到历史记录',
  context_changed: '对话上下文已更新，请刷新后查看',
  context_fold_empty: '没有可折叠的完整对话',
  context_fold_pending_tools: '请等待工具调用完成后再折叠上下文',
  conversation_metadata_invalid: '会话元数据必须是 JSON 对象',
  conversation_context_invalid: '会话上下文无效',
  conversation_knowledge_context_invalid: '资料空间上下文无效',
  question_requires_chat_reply: '请在聊天中回答此问题',
  sidebar_changed: '侧栏设置已在另一台设备上更新，请刷新后重试',
  project_folder_required: '请先在项目设置中选择工作文件夹',
  project_folder_in_use: '此文件夹仍在项目聊天中使用，请等待运行结束后重试',
  knowledge_page_changed: '页面已更新，请刷新后重试',
  knowledge_trash_owner_required: '只有空间所有者可以永久删除回收站中的项目',
  channel_bot_not_configured: '此渠道尚未配置机器人',
  ssh_disabled: 'SSH 连接已关闭',
  device_alias_exists: '已有同名连接',
  device_address_invalid: '请输入有效的主机、端口和 SSH 用户名',
  device_fingerprint_invalid: '服务器主机指纹必须采用 SHA256 格式',
  device_key_in_use: '密钥仍在使用，请先为相关 SSH 连接更换密钥',
  device_key_required: '请选择可用的账户 SSH 密钥',
  device_jump_in_use: '此连接仍用作跳板机，请先更改相关连接的上游设置',
  device_jump_unavailable: '上游 SSH 连接不可用，请检查连接设置',
  device_jump_cycle: 'SSH 跳转连接存在循环，请检查连接设置',
  automation_run_requires_cron: '只有定时任务可以立即运行',
  automation_trigger_immutable: '自动化任务创建后无法更改触发方式',
  automation_cron_invalid: '请输入有效的五段 Cron 表达式',
  automation_cron_no_next_run: '此 Cron 表达式没有下一次运行时间',
  automation_inbox_unauthorized: '自动化收件箱凭据无效',
  automation_inbox_token_unreadable: '请重置收件箱令牌后再查看',
  automation_paused: '自动化收件箱已暂停',
  automation_inbox_conflict: '该请求标识已用于另一条收件箱消息',
  imap_configuration_invalid: 'IMAP 连接设置无效',
  imap_password_required: '请输入 IMAP 密码',
  imap_password_required_for_change: '修改 IMAP 服务器、端口或用户名时，请重新输入密码',
  billing_catalog_changed: '档位配置已更新，请刷新后重试',
  billing_tool_channel_invalid: '请选择对应功能的有效渠道',
  tool_channel_unavailable: '当前账号无法使用此功能',
  tool_channel_invalid: '请检查提供商、服务地址和计费单价',
  tool_channel_key_required: '请填写 DeepSeek API 密钥',
  tool_channel_voice_required: '请至少添加一个音色',
  tool_channel_changed: '工具渠道已更新，请刷新后重试',
  tool_channel_in_use: '请先解除订阅档位对该渠道的引用',
  billing_model_invalid: '请选择有效且不重复的模型',
  billing_offer_invalid: '请检查售卖期限、名称和价格',
  billing_offer_unavailable: '该售卖方案已不可用',
  billing_topup_invalid: '请检查充值价格和到账金额',
  billing_quote_changed: '订单信息已变化，请重新结算',
  payment_unavailable: '支付方式暂不可用',
  payment_application_changed: '收款应用已变更，请刷新后重试',
  payment_credentials_invalid: '请检查应用私钥和支付宝公钥的 RSA2 格式',
  payment_currency_invalid: '仅支持人民币结算',
  payment_amount_invalid: '须精确到分，金额为 0.01 元至 1 亿元',
  payment_status_unknown: '支付结果待确认，请在原订单刷新状态',
  billing_payments_pending: '仍有支付或退款待确认，账号已保留。请在交易结清后重新删除。',
  redemption_invalid: '兑换码无效或已停用',
  redemption_exists: '兑换码已存在',
  redemption_expired: '兑换码已过期',
  redemption_limit: '兑换次数已用完',
  billing_invalid: '计费设置或操作无效',
  billing_operation_conflict: '该计费操作标识已被使用',
  subscription_changed: '订阅已更新，请刷新后重试',
  subscription_tier_unchanged: '请选择其他订阅档位',
  subscription_tier_not_found: '订阅档位不存在',
  subscription_no_expiration: '永久订阅无需续期',
  billing_currency_mismatch: '计费币种为空或与账本不一致',
  billing_default_tier_not_found: '默认档位不存在',
  billing_plan_invalid: '套餐名称或期限无效',
  billing_tier_label_invalid: '请填写不重复的档位名称',
  billing_benefit_invalid: '请检查权益图标和内容',
  billing_note_invalid: '请检查底注和链接',
  billing_tier_invalid: '订阅档位的标识、名称或时长无效',
  billing_tier_quota_conflict: '订阅档位的额度周期与不限额设置冲突',
  billing_tier_window_invalid: '订阅档位的额度周期无效',
  billing_charge_amount_invalid: '扣费金额无效',
  billing_adjustment_invalid: '余额调整金额无效',
  settings_changed: '设置已更新，请刷新后重试',
  settings_invalid: '设置无效，请检查后重试',
  settings_nostr_admission_invalid: 'Nostr 准入条件无效',
  settings_nostr_authzen_unconfigured: '请先配置 AuthZEN 网关',
  settings_site_concurrency_invalid: '站点并发轮次上限至少为 1',
  settings_account_concurrency_invalid: '账号并发轮次上限不能为负数',
  settings_tick_interval_invalid: '心跳间隔至少为 1 毫秒',
  settings_max_file_size_invalid: '文件大小上限至少为 1 字节',
  settings_storage_quota_invalid: '账号存储额度不能为负数',
  settings_trash_retention_invalid: '回收站保留时长至少为 1 毫秒',
  settings_speech_guidance_invalid: '语音引导强度须为非负有限数值',
  settings_speech_timeout_invalid: '语音请求超时时长须大于零',
  settings_max_audio_size_invalid: '语音音频大小上限不能为负数',
  settings_voice_invalid: '音色的别名或标识无效',
  settings_voice_duplicate: '音色别名重复',
  settings_default_voice_invalid: '请从已配置的音色中选择默认音色',
  calendar_invalid: '日历参数无效',
  calendar_changed: '日历内容已更新，请刷新后重试',
  calendar_entry_not_found: '未找到日历条目',
  calendar_timezone_invalid: '请选择有效的日历时区',
  calendar_date_invalid: '请输入有效日期',
  calendar_entry_id_invalid: '日历条目标识无效',
  calendar_title_invalid: '请输入标题，最多 200 个字符',
  calendar_entry_text_invalid: '备注过长，或包含无效字符',
  calendar_kind_invalid: '提醒事项类型无效',
  calendar_due_invalid: '请输入有效的截止日期或时间',
  calendar_operation_id_invalid: '日历操作标识无效',
  calendar_entry_revision_invalid: '日历条目标识或版本无效，请刷新后重试',
  calendar_query_invalid: '日历查询条件无效',
  calendar_search_required: '请输入搜索词',
  calendar_query_range_invalid: '请选择有效的日历查询范围',
  calendar_query_range_too_large: '日历查询范围最多为 380 天',
  calendar_filter_invalid: '日历条目类型或提醒事项状态无效',
  calendar_cursor_expired: '日历结果已更新，请重新加载',
  model_pricing_timezone_invalid: '请为计价时段选择有效的 IANA 时区',
  model_pricing_window_invalid: '计价时段名称无效',
  model_pricing_rule_price_invalid: '计价规则的单价无效',
  model_pricing_times_invalid: '请输入有效的计价开始和结束时间，两者须不同',
  model_pricing_days_required: '请为每个计价时段选择星期',
  model_pricing_weekday_invalid: '计价时段包含无效的星期',
  model_pricing_overlap: '计价时段有重叠，请调整后重试',
  model_discovery_failed: '无法获取上游模型列表，请重试',
  model_discovery_key_required: '请输入新上游地址的密钥',
  model_discovery_header_required: '请输入新上游地址的请求头值',
  model_discovery_response_invalid: '上游未返回有效的模型列表',
  model_catalog_expired: '模型列表已失效，请重新获取',
  model_route_invalid: '模型路由配置无效',
  model_price_invalid: '模型价格配置无效',
  model_unavailable: '请选择可用的模型和推理强度',
  model_upstream_unavailable: '上游渠道或密钥暂不可用',
  model_revision_changed: '模型配置已更新，请刷新后重试',
  model_gateway_header_managed: '此请求头由网关设置，无法手动修改',
  model_base_price_invalid: '模型基础单价格式无效',
  model_default_price_name_invalid: '默认价格名称无效',
  upstream_rate_limit: '模型上游限流，请稍后重试。',
  upstream_access_denied: '模型上游拒绝访问，请检查渠道的凭据和权限。',
  upstream_timeout: '等待模型上游响应超时。',
  insufficient_credit: '可用额度和余额不足。',
  billing_unavailable: '暂时无法确认计费，请稍后重试。',
  context_length_exceeded: '当前对话超出了模型的上下文长度限制。',
  upstream_connection_error: '无法连接模型上游。',
  upstream_stream_interrupted: '模型的流式响应在发送完成前中断。',
  invalid_upstream_response: '模型上游返回了无法解析的响应。',
  model_not_found: '当前模型不可用，请重新选择模型。',
  catalog_error: '服务暂时无法读取模型路由。',
  upstream_unavailable: '当前模型没有可用的上游渠道。',
  previous_response_not_found: '模型上游无法续接本轮的上下文。',
  content_policy_violation: '模型上游因内容限制拒绝了本次请求。',
  upstream_request_rejected: '模型上游拒绝了本次请求。',
  upstream_error: '模型上游处理请求失败。',
  run_failed: '运行未完成。请检查模型或服务状态后重试。',
  agent_context_limit: '本轮的执行上下文超出了服务的存储上限。',
  checkpoint_write_failed: '保存本轮执行进度失败。',
  model_not_configured: '尚未配置模型。',
  model_setup_failed: '服务无法初始化当前模型。',
  execution_interrupted: '有操作结果未知，请核对设备或渠道状态后继续。',
  operation_outcome_unknown: '有操作结果未知，请核对状态后继续。',
  resident_reply_not_sent: '回复未通过 message_send 发出，请重试或检查模型是否支持工具调用。',
  channel_delivery_unknown: '渠道发送结果未知，请核对后再重新发送。',
  imap_credentials_unavailable: '无法读取 IMAP 登录凭据',
  imap_timeout: 'IMAP 检查超时，稍后将重试',
  imap_connect_failed: '无法连接 IMAP 服务器，请检查主机、端口和 TLS 证书',
  imap_login_failed: 'IMAP 登录失败，请检查用户名和应用密码',
  imap_mailbox_failed: '无法读取 IMAP 邮箱，请检查文件夹设置',
  imap_read_failed: '无法读取 IMAP 新邮件，稍后将重试',
  delegation_target_archived: '目标对话已归档',
  delegation_target_deleted: '目标对话已删除',
  delegation_input_unread: '执行已结束，委派指令尚未读取',
  delegation_queue_cleared: '目标对话的待发送队列已清空',
  delegation_queue_cancelled: '委派指令已从目标对话的待发送队列移除',
}

const durationFields: Record<string, string> = {
  tick_interval: '心跳间隔',
  trash_retention: '回收站保留时长',
  speech_timeout: '语音超时时长',
  subscription_duration: '订阅时长',
  quota_reset_period: '额度重置周期',
}

const legacyReasons = new Map([
  ['有操作已开始，但结果尚未确认。请核对设备或渠道状态，再发送新消息继续。', 'operation_outcome_unknown'],
  ['有操作结果未知。请核对状态，再发送新消息继续。', 'operation_outcome_unknown'],
  ['有操作结果未知。请核对状态后确认继续。', 'operation_outcome_unknown'],
  ['回答未通过 message_send 发出。请重试或检查模型的工具调用支持。', 'resident_reply_not_sent'],
  ['排队消息已清空', 'delegation_queue_cleared'],
  ['排队消息已取消', 'delegation_queue_cancelled'],
])

export class DisplayError extends Error {}

class HttpResponseError extends Error {
  readonly status: number
  readonly reason: string

  constructor(response: Response, readonly fallback?: string) {
    super(`HTTP ${response.status}`)
    this.status = response.status
    this.reason = response.headers.get('Clara-Error-Code') ?? ''
  }
}

export function checkHttpResponse(response: Response, fallback?: string) {
  if (response.status === 413 && response.headers.get('Clara-Error-Code') === 'file_size_limit') {
    const kinds: Record<string, string> = {pdf: 'PDF', image: '图片', office: 'Office 文档', text: '文本', audio: '音频', video: '视频'}
    const kind = kinds[response.headers.get('Clara-File-Kind') ?? ''] ?? '文件'
    const size = Number(response.headers.get('Clara-File-Limit'))
    const amount = size % 1048576 === 0 ? String(size / 1048576) + ' MiB' : String(size) + ' 字节'
    throw new DisplayError(kind + '超过单文件上限 ' + amount)
  }
  if (!response.ok) throw new HttpResponseError(response, fallback)
  return response
}

function connectDetail(error: unknown) {
  return error instanceof ConnectError ? error.findDetails(ErrorDetailSchema).find(detail => detail.reason) : undefined
}

export function errorReason(error: unknown) {
  return error instanceof HttpResponseError ? error.reason : connectDetail(error)?.reason ?? ''
}

export function isCanceled(error: unknown) {
  return (error instanceof DOMException && error.name === 'AbortError') ||
    (error instanceof ConnectError && error.code === Code.Canceled)
}

export function isNetworkError(error: unknown) {
  return error instanceof TypeError && /fetch|network|load failed/i.test(error.message)
}

export function reasonMessage(reason: string, params?: Record<string, string>) {
  if (reason === 'message_too_long' || reason === 'answer_too_long' || reason === 'search_too_long') {
    const label = reason === 'message_too_long' ? '消息' : reason === 'answer_too_long' ? '回答' : '搜索词'
    return label + '超过 ' + params?.limit + ' 字节'
  }
  if (reason === 'device_reference_unavailable') {
    const device = params?.name ? '设备「' + params.name + '」' : '引用的设备'
    return device + '不可用，请恢复连接或移除引用。'
  }
  const field = params?.field
  if (reason === 'duration_invalid' && field && Object.hasOwn(durationFields, field)) {
    return `${durationFields[field]}须为带单位的正数`
  }
  if (reason === 'backup_model_channel_missing' || reason === 'backup_model_upstream_missing' ||
      reason === 'backup_model_key_missing' || reason === 'backup_model_channel_in_use') {
    return [reasonMessages[reason], params?.model_id, params?.channel_id, params?.upstream_model, params?.key_id].filter(Boolean).join(' · ')
  }
  return Object.hasOwn(reasonMessages, reason) ? reasonMessages[reason] : undefined
}

export function errorMessage(error: unknown): string {
  if (isCanceled(error)) return ''
  if (error instanceof DisplayError) return error.message || requestFailed
  if (error instanceof ConnectError) {
    if (error.code === Code.Unknown && isNetworkError(error.cause)) return networkFailure
    const detail = connectDetail(error)
    return reasonMessage(detail?.reason ?? '', detail?.params) ?? connectMessages[error.code] ?? requestFailed
  }
  if (error instanceof HttpResponseError) {
    return reasonMessage(error.reason) ?? httpMessages[error.status] ??
      (error.status >= 500 ? serviceFailure : error.fallback ?? requestFailed)
  }
  if (isNetworkError(error)) return networkFailure
  return requestFailed
}

export function isFormError(error: unknown) {
  if (error instanceof HttpResponseError) return error.status >= 400 && error.status < 500
  if (error instanceof ConnectError) {
    return [Code.InvalidArgument, Code.AlreadyExists, Code.FailedPrecondition, Code.OutOfRange].includes(error.code)
  }
  return error instanceof DisplayError
}

export function storedErrorMessage(detail: ErrorDetail | undefined, legacy: string, fallback: string, runID?: string) {
  if (!detail?.reason && !legacy) return ''
  const legacyCode = /(?:^|\n)(?:错误代码：|Error code: )([a-z_][a-z0-9_]*)(?: · HTTP (\d{3}))?(?:\n|$)/i.exec(legacy)
  const reason = detail?.reason || legacyCode?.[1] || legacyReasons.get(legacy) || ''
  const legacyMessage = Object.values(reasonMessages).find(message => message === legacy)
  const message = reasonMessage(reason, detail?.params) ?? legacyMessage ?? fallback
  if (!runID || !/^[a-z_][a-z0-9_]*$/.test(reason)) return message
  const status = detail?.upstreamHttpStatus || Number(legacyCode?.[2])
  const upstream = status >= 400 && status < 600 ? ` · HTTP ${status}` : ''
  return `${message}\n错误代码：${reason}${upstream}\n运行 ID：${runID}`
}
