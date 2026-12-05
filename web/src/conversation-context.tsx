import { useEffect, useRef, useState, type ReactNode } from 'react'
import { Code, ConnectError } from '@connectrpc/connect'
import { ChevronRight, File, RefreshCw } from 'lucide-react'
import { CopyAction } from './agent-timeline'
import { api } from './api'
import { formatAccountTime } from './account-time'
import { Dialog } from './dialog'
import { useErrorReporter } from './error-provider'
import { PanelStatus, usePanel } from './panels'
import { usePreferences } from './preferences'
import { defaultEffortLabel, type ModelChoice } from './reasoning'
import type {
  ConversationContextMessage, ConversationContextPart, ConversationContextPrompt, GetConversationContextResponse,
} from './rpc/cloud/v1/conversations_pb'
import { TooltipButton } from './tooltip'
import { formatBytes } from './workspace'
import './conversation-context.css'

const count = new Intl.NumberFormat('zh-CN')
const percent = new Intl.NumberFormat('zh-CN', { style: 'percent', maximumFractionDigits: 1 })
const dateTime: Intl.DateTimeFormatOptions = { dateStyle: 'medium', timeStyle: 'medium' }
const number = (value?: bigint) => value === undefined ? '—' : count.format(value)
const pair = (a?: bigint, b?: bigint) => `${number(a)} / ${number(b)}`
const roles: Record<string, string> = { user: '用户', assistant: '助手', tool: '工具', system: '系统', developer: '开发者' }
const runStates: Record<string, string> = { completed: '已完成', failed: '失败', interrupted: '已中断', stopped: '已停止', canceled: '已取消' }
const toolStates: Record<string, string> = { ok: '成功', completed: '成功', failed: '失败', error: '失败', running: '运行中', unknown: '未知' }
const promptLabels: Record<string, string> = {
  base: '基础提示词', permissions_instructions: '权限说明', agent_role: '助手角色', context_instructions: '上下文使用规则',
  collaboration_mode: '协作模式', tool_workflow: '工具使用流程', message_history: '消息历史规则',
  communication_style: '沟通风格', face_expression: '表情规则', account_memory: '记忆使用规则',
  account_memory_file: '记忆', workspace_instructions: '工作区说明', workspace_rules: '工作区规则', workspace_state: '工作区状态',
  display_name: '名称', search: '搜索规则', coding: '编程规则', hashline: '文本编辑规则', commands: '命令运行规则',
  checklist: '执行清单规则', plan: '计划', plan_questions: '计划提问规则', goal: '持续目标', tasks: '子任务', review: '审查规则',
}
const environmentLabels: Record<string, string> = {
  cwd: '工作目录', shell: '命令行环境', current_date: '当前日期', timezone: '时区', filesystem: '文件系统权限',
}

type Metric = { label: string; value: string; note?: string }
type Page = { source: GetConversationContextResponse; older: ConversationContextMessage[]; nextBefore?: bigint }

function runtimeMetrics(snapshot: GetConversationContextResponse, timezone: string): Metric[] {
  const run = snapshot.runtime
  if (!run) return []
  const thresholds = [
    run.compactionThresholdTokens === undefined ? '' : number(run.compactionThresholdTokens) + ' Token',
    run.compactionThresholdBytes === undefined ? '' : formatBytes(run.compactionThresholdBytes),
  ].filter(Boolean)
  const mode = run.mode === 'plan' ? '计划' : ['execute', 'execution'].includes(run.mode) ? '执行' : run.mode
  const effort = defaultEffortLabel(run.reasoningEffort)
  return [
    {label: '模型', value: run.model || '—'},
    {label: '推理强度', value: !effort ? '默认' : effort === run.reasoningEffort ? effort : `${effort}（${run.reasoningEffort}）`},
    {label: '运行模式', value: mode || '—', note: run.running ? '使用当前回合设置' : undefined},
    {label: '上下文上限 / 输出上限', value: pair(run.contextLimit, run.outputLimit)},
    {label: '压缩阈值', value: thresholds.join(' / ') || '—', note: run.overCompactionThreshold ? '已达到压缩阈值' : undefined},
    {label: '下一轮输入估算', value: run.estimatedInputTokens === undefined ? '—' : '约 ' + number(run.estimatedInputTokens) + ' Token'},
    {label: '提示词 / 工具 / 消息估算', value: [run.estimatedPromptTokens, run.estimatedToolTokens, run.estimatedMessageTokens].map(number).join(' / ')},
    {label: '上下文消息', value: number(snapshot.messageCount) + ' 条', note: snapshot.hasHandoff ? '包含历史摘要' : undefined},
    {label: '快照时间', value: formatAccountTime(snapshot.capturedAt, timezone, dateTime)},
  ]
}

function usageMetrics(usage: NonNullable<GetConversationContextResponse['recentUsage']>): Metric[] {
  if (!usage.calls) return []
  const complete = usage.reportedCalls === usage.calls && usage.cacheReportedCalls === usage.calls
  const cacheRate = complete && usage.inputTokens
    ? percent.format(Number(usage.cacheReadTokens) / Number(usage.inputTokens)) : '—'
  const reported = usage.reportedCalls > 0n
  return [
    {label: '调用次数', value: number(usage.calls)},
    {label: '总用量', value: reported ? number(usage.totalTokens) + ' Token' : '—'},
    {label: '输入 / 输出', value: reported ? pair(usage.inputTokens, usage.outputTokens) : '—'},
    {label: '未缓存输入 / 缓存读取', value: complete ? pair(usage.inputTokens - usage.cacheReadTokens, usage.cacheReadTokens) : '—'},
    {label: '缓存命中率', value: cacheRate},
  ]
}

function usageNotes(usage: GetConversationContextResponse['recentUsage'], timezone: string) {
  if (!usage) return ['还没有已结束的回合。']
  const state = runStates[usage.state] || usage.state
  const notes = [[state, usage.finishedAt ? formatAccountTime(usage.finishedAt, timezone, dateTime) : ''].filter(Boolean).join(' · ')].filter(Boolean)
  if (!usage.calls) notes.push('这一轮没有已记录的模型调用用量。')
  else if (!usage.reportedCalls) notes.push('上游没有报告这轮调用的用量。')
  else if (usage.reportedCalls < usage.calls) notes.push(`用量合计来自 ${number(usage.reportedCalls)} / ${number(usage.calls)} 次已报告的调用。`)
  if (usage.reportedCalls && usage.cacheReportedCalls < usage.calls) notes.push('缓存用量上报不完整。')
  return notes
}

function diagnosticSummary(snapshot: GetConversationContextResponse, timezone: string) {
  const summarize = (metrics: Metric[]) => metrics.map(({label, value, note}) => `${label}：${value}${note ? '（' + note + '）' : ''}`)
  return [
    '上下文诊断摘要',
    ...summarize(runtimeMetrics(snapshot, timezone)),
    `系统提示词：${snapshot.prompts.length} 项`,
    `可用工具：${snapshot.tools.length} 项`,
    ...(snapshot.truncated ? ['部分内容已截断。'] : []),
    '',
    '最近一轮用量',
    ...usageNotes(snapshot.recentUsage, timezone),
    ...(snapshot.recentUsage ? summarize(usageMetrics(snapshot.recentUsage)) : []),
  ].join('\n')
}

export function ConversationContext({ id, choice, close }: { id: string; choice: ModelChoice; close: () => void }) {
  const {timezone} = usePreferences()
  const report = useErrorReporter()
  const {data, busy, error, refresh} = usePanel(signal => api.getConversationContext({id, modelSelection: choice}, {signal}), id)
  const [pages, setPages] = useState<Page>()
  const [pageBusy, setPageBusy] = useState(false)
  const [pageError, setPageError] = useState<'expired' | 'unavailable'>()
  const request = useRef<AbortController>(null)
  useEffect(() => () => request.current?.abort(), [])

  const page = pages?.source === data ? pages : undefined
  const before = page ? page.nextBefore : data?.nextBefore
  const messages = data ? [...(page?.older ?? []), ...data.messages] : []

  function refreshSnapshot() {
    request.current?.abort()
    request.current = null
    setPages(undefined)
    setPageBusy(false)
    setPageError(undefined)
    void refresh()
  }

  async function loadOlder() {
    if (!data || !before || request.current || busy || error || pageError === 'expired') return
    const controller = new AbortController()
    request.current = controller
    setPageBusy(true)
    setPageError(undefined)
    try {
      const result = await api.getConversationContext({id, modelSelection: choice, before, version: data.version}, {signal: controller.signal})
      if (controller.signal.aborted) return
      setPages({source: data, older: [...result.messages, ...(page?.older ?? [])], nextBefore: result.nextBefore})
    } catch (reason) {
      if (!controller.signal.aborted) setPageError(ConnectError.from(reason).code === Code.FailedPrecondition ? 'expired' : 'unavailable')
    } finally {
      if (!controller.signal.aborted) {
        request.current = null
        setPageBusy(false)
      }
    }
  }

  return <Dialog title="上下文" className="conversation-context" close={close} headerActions={<>
      <TooltipButton label="刷新上下文" className="icon" disabled={busy} onClick={refreshSnapshot}><RefreshCw aria-hidden="true" /></TooltipButton>
      {data && <CopyAction label="复制诊断摘要" text={diagnosticSummary(data, timezone)} report={report} />}
    </>}>
    <div className="context-content" tabIndex={0} role="region" aria-label="上下文详情">
      <PanelStatus busy={busy} error={error} refresh={refreshSnapshot} />
      {data && <div className="context-sections" key={String(data.capturedAt)}>
        <ContextSection title="运行参数"><Metrics rows={runtimeMetrics(data, timezone)} /></ContextSection>
        <ContextSection title="最近一轮用量">
          {data.recentUsage && <Metrics rows={usageMetrics(data.recentUsage)} />}
          {usageNotes(data.recentUsage, timezone).map(note => <p className="context-note" key={note}>{note}</p>)}
        </ContextSection>
        <PromptSections prompts={data.prompts} />
        <ContextSection title="消息时序" meta={number(data.messageCount) + ' 条'}>
          {data.truncated && <p className="context-note">部分内容已截断。</p>}
          {!messages.length && <p className="context-note">暂无上下文消息。</p>}
          {pageError === 'expired' ? <div className="context-page" role="status">
            <span>上下文已更新，请刷新后查看更早的消息。</span>
            <button type="button" className="chip" onClick={refreshSnapshot}>刷新</button>
          </div> : !!before && <div className="context-page">
            {pageError && <span role="status">读取消息失败，请重试。</span>}
            <button type="button" className="chip" disabled={busy || pageBusy || !!error}
              onClick={() => void loadOlder()}>{pageBusy ? '正在加载…' : '加载更早的消息'}</button>
          </div>}
          {messages.length > 0 && <ol className="context-timeline" role="list" aria-busy={pageBusy}>
            {messages.map(message => <ContextMessage key={String(message.index)} message={message} />)}
          </ol>}
        </ContextSection>
        <ContextSection title="工具">
          {data.tools.length ? <div className="context-group">
            <Disclosure label="工具清单" meta={number(BigInt(data.tools.length)) + ' 个'}>
              <div className="context-group">
                {data.tools.map(tool => <Disclosure key={tool.name} label={<code>{tool.name}</code>}>
                  {tool.description && <p className="context-text">{tool.description}</p>}
                  <DetailBody text={tool.inputSchema} truncated={tool.truncated} />
                </Disclosure>)}
              </div>
            </Disclosure>
          </div> : <p className="context-note">没有可用的工具。</p>}
        </ContextSection>
      </div>}
    </div>
  </Dialog>
}

function ContextSection({title, meta, actions, children}: {title: string; meta?: string; actions?: ReactNode; children: ReactNode}) {
  return <section className="context-section" aria-label={title}>
    <div className="context-section-heading">
      <h3>{title}</h3>
      {meta && <span>{meta}</span>}
      {actions}
    </div>
    {children}
  </section>
}

function Metrics({ rows }: { rows: Metric[] }) {
  if (!rows.length) return null
  return <dl className="context-group context-metrics">
    {rows.map(({label, value, note}) => <div className="context-metric" key={label}>
      <dt>{label}{note && <small>{note}</small>}</dt>
      <dd>{value}</dd>
    </div>)}
  </dl>
}

function promptLabel(prompt: ConversationContextPrompt) {
  switch (prompt.kind) {
    case 'environment': return environmentLabels[prompt.source] ?? '运行环境'
    case 'skills': return prompt.source === 'prompt' ? '技能使用规则' : '技能清单'
    case 'plan': return prompt.source === 'prompt' ? '计划模式规则' : '当前计划'
    case 'goal': return prompt.source === 'prompt' ? '持续目标规则' : '当前持续目标'
    case 'tasks': return prompt.source === 'prompt' ? '子任务规则' : '当前子任务'
    default: return promptLabels[prompt.kind] ?? (prompt.source || prompt.kind || '提示词')
  }
}

function PromptSections({prompts}: {prompts: ConversationContextPrompt[]}) {
  const [expanded, setExpanded] = useState<Set<number>>(new Set())
  const allOpen = expanded.size === prompts.length
  return <ContextSection title="系统提示词" actions={prompts.length > 1 && <button type="button" className="chip" onClick={() => {
    setExpanded(allOpen ? new Set() : new Set(prompts.map((_, index) => index)))
  }}>{allOpen ? '全部折叠' : '全部展开'}</button>}>
    {prompts.length ? <div className="context-group">
      {prompts.map((prompt, index) => <Disclosure key={index} label={promptLabel(prompt)}
        meta={number(prompt.characters) + ' 字'} open={expanded.has(index)} onToggle={open => setExpanded(previous => {
          const next = new Set(previous)
          if (open) next.add(index)
          else next.delete(index)
          return next
        })}>
        <p className="context-note">{[prompt.source, prompt.scope, roles[prompt.role] ?? prompt.role].filter(Boolean).join(' · ')}</p>
        <DetailBody text={prompt.text} truncated={prompt.truncated} />
      </Disclosure>)}
    </div> : <p className="context-note">没有系统提示词。</p>}
  </ContextSection>
}

function ContextMessage({message}: {message: ConversationContextMessage}) {
  return <li className="context-message">
    <div className="context-message-heading">
      <span><code>#{message.index.toString()}</code> {roles[message.role] || message.role || '消息'}{message.kind === 'handoff' && ' · 历史摘要'}</span>
      <small>{message.parts.length} 个片段</small>
    </div>
    {message.parts.map((part, index) => <ContextPart key={index} part={part} />)}
    {message.truncated && <p className="context-note">此消息部分片段已截断。</p>}
  </li>
}

function ContextPart({part}: {part: ConversationContextPart}) {
  if (part.kind === 'file') return <p className="context-file"><File aria-hidden="true" />
    <span>{part.filename || '附件'}{part.mediaType ? ' · ' + part.mediaType : ''}</span>
  </p>
  if (part.kind === 'reasoning' || part.kind === 'tool_call' || part.kind === 'tool_result') {
    const label = part.kind === 'tool_call' ? '工具调用' : part.kind === 'tool_result' ? '工具结果' : '思考'
    const shortId = part.callId.length > 16 ? part.callId.slice(0, 8) + '…' + part.callId.slice(-5) : part.callId
    return <Disclosure kind={part.kind} label={<>
      {label}
      {part.toolName && <code>{part.toolName}</code>}
      {shortId && <small className="context-call-id"><code>{shortId}</code></small>}
    </>}
      meta={toolStates[part.status] || part.status}>
      {part.callId && <p className="context-note">调用 ID <code>{part.callId}</code></p>}
      {part.mediaType && <p className="context-note">媒体类型 <code>{part.mediaType}</code></p>}
      <DetailBody text={part.text} truncated={part.truncated} />
      {!part.text && !part.truncated && !part.mediaType && <p className="context-note">没有已记录的内容。</p>}
    </Disclosure>
  }
  return <>{part.text && <p className="context-text">{part.text}</p>}{part.truncated && <p className="context-note">此片段已截断。</p>}</>
}

function Disclosure({label, meta, kind, children, open, onToggle}: {
  label: ReactNode; meta?: string; kind?: string; children: ReactNode; open?: boolean; onToggle?: (open: boolean) => void
}) {
  const [localOpen, setLocalOpen] = useState(false)
  const expanded = open ?? localOpen
  return <details className="context-disclosure" data-kind={kind} open={expanded} onToggle={event => {
    if (event.currentTarget.open !== expanded) (onToggle ?? setLocalOpen)(event.currentTarget.open)
  }}>
    <summary><ChevronRight aria-hidden="true" /><span>{label}</span>{meta && <small>{meta}</small>}</summary>
    {expanded && <div className="context-detail">{children}</div>}
  </details>
}

function DetailBody({text, truncated}: {text: string; truncated: boolean}) {
  return <>
    {text && <pre>{text}</pre>}
    {truncated && <p className="context-note">内容已截断。</p>}
  </>
}
