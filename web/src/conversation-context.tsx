import { useEffect, useRef, useState, type ReactNode } from 'react'
import { Code, ConnectError } from '@connectrpc/connect'
import { ChevronRight, File, RefreshCw } from 'lucide-react'
import { CopyAction } from './agent-timeline'
import { api } from './api'
import { formatAccountTime } from './account-time'
import { promptGroups, promptLabel, promptTimeline } from './context-prompts'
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
const operations: Record<string, string> = {add: '新增', replace: '替换', remove: '移除'}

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
    ...(run.runtimeMode ? [{label: '运行模式', value: run.runtimeMode === 'ultra' ? 'Ultra' : '持续 ∞'}] : []),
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

function prefixMetrics(prefix: NonNullable<GetConversationContextResponse['lastPrefix']>): Metric[] {
  const reasons: Record<string, string> = {
    initial: '首次请求', append: '仅追加', context: '提示词变化', message: '消息变化', tools: '工具变化',
    route: '模型或协议变化', truncated: '请求缩短',
  }
  return [
    {label: '比较结果', value: reasons[prefix.reason] ?? prefix.reason},
    {label: '匹配消息 / 前次消息', value: pair(prefix.matchingMessages, prefix.previousMessages)},
    {label: '匹配 / 后续消息', value: pair(prefix.matchingTokens, prefix.additionalTokens) + ' Token'},
    {label: '提示词变更', value: number(prefix.changedFragments) + ' 项 · ' + number(prefix.changedTokens) + ' Token'},
  ]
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
    ...(snapshot.lastPrefix ? ['', '上次请求的本地前缀估算', ...summarize(prefixMetrics(snapshot.lastPrefix))] : []),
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
  const timeline = data ? promptTimeline([...(page?.older ?? []), ...data.messages], data.injections, data.messageCount) : []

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
          {data.lastPrefix && <div className="context-group">
            <Disclosure label="上次请求的本地前缀估算" meta={number(data.lastPrefix.matchingTokens) + ' Token'}>
              <Metrics rows={prefixMetrics(data.lastPrefix)} />
            </Disclosure>
          </div>}
        </ContextSection>
        <PromptSections prompts={data.prompts} total={data.messageCount} />
        <ContextSection title="消息时序" meta={number(data.messageCount) + ' 条'}>
          {data.truncated && <p className="context-note">部分内容已截断。</p>}
          {!timeline.length && <p className="context-note">暂无上下文消息。</p>}
          {pageError === 'expired' ? <div className="context-page" role="status">
            <span>上下文已更新，请刷新后查看更早的消息。</span>
            <button type="button" className="chip" onClick={refreshSnapshot}>刷新</button>
          </div> : !!before && <div className="context-page">
            {pageError && <span role="status">读取消息失败，请重试。</span>}
            <button type="button" className="chip" disabled={busy || pageBusy || !!error}
              onClick={() => void loadOlder()}>{pageBusy ? '正在加载…' : '加载更早的消息'}</button>
          </div>}
          {timeline.length > 0 && <ol className="context-timeline" role="list" aria-busy={pageBusy}>
            {timeline.map(row => 'message' in row ? <ContextMessage key={String(row.message.index)} message={row.message} />
              : <PromptInjection key={'prompt-' + row.before} changes={row.changes} tail={row.before > data.messageCount} />)}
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

function PromptSections({prompts, total}: {prompts: ConversationContextPrompt[]; total: bigint}) {
  const groups = promptGroups(prompts)
  const [expanded, setExpanded] = useState<Set<string>>(new Set())
  const allOpen = expanded.size === groups.size
  return <ContextSection title="当前生效的提示词" actions={groups.size > 1 && <button type="button" className="chip" onClick={() => {
    setExpanded(allOpen ? new Set() : new Set(groups.keys()))
  }}>{allOpen ? '全部折叠' : '全部展开'}</button>}>
    {groups.size ? <div className="context-group">
      {Array.from(groups, ([label, sections]) => <Disclosure key={label} label={label}
        meta={sections.length + ' 项 · ' + number(sections.reduce((sum, s) => sum + s.characters, 0n)) + ' 字'}
        open={expanded.has(label)} onToggle={open => setExpanded(previous => {
          const next = new Set(previous)
          if (open) next.add(label)
          else next.delete(label)
          return next
        })}>
        {sections.map((section, index) => <div className="context-prompt" key={index}>
          <div className="context-prompt-label">{promptLabel(section)}
            {section.before !== undefined && <small>{section.before > total ? '下次请求' : '消息 #' + section.before + ' 前'}</small>}
          </div>
          <PromptBody section={section} />
        </div>)}
      </Disclosure>)}
    </div> : <p className="context-note">没有提示词。</p>}
  </ContextSection>
}

function PromptBody({section}: {section: ConversationContextPrompt}) {
  return <>
    <p className="context-note">{[roles[section.role] ?? section.role, section.source, section.scope].filter(Boolean).join(' · ')}</p>
    <DetailBody text={section.text} truncated={section.truncated} />
  </>
}

function PromptInjection({changes, tail}: {changes: ConversationContextPrompt[]; tail: boolean}) {
  const first = changes[0]
  const label = changes.length === 1 ? (operations[first.operation] ?? '') + promptLabel(first) : '提示词注入'
  return <li className="context-injection">
    <Disclosure label={label} meta={[tail ? '下次请求' : '', changes.length > 1 ? changes.length + ' 项' : ''].filter(Boolean).join(' · ')}>
      {changes.length === 1 ? <PromptBody section={first} /> : <div className="context-group">
        {changes.map((section, index) => <Disclosure key={index}
          label={promptLabel(section)} meta={operations[section.operation] ?? section.operation}>
          <PromptBody section={section} />
        </Disclosure>)}
      </div>}
    </Disclosure>
  </li>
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
