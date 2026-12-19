import { formatAccountTime } from '../../../shared/lib/account-time'
import { defaultEffortLabel } from '../composer/models/reasoning'
import type { GetConversationContextResponse } from '../../../rpc/cloud/v1/conversations_pb'
import { formatBytes } from '../../../shared/lib/format-bytes'

const count = new Intl.NumberFormat('zh-CN')
const percent = new Intl.NumberFormat('zh-CN', { style: 'percent', maximumFractionDigits: 1 })
const dateTime: Intl.DateTimeFormatOptions = { dateStyle: 'medium', timeStyle: 'medium' }
export const number = (value?: bigint) => value === undefined ? '—' : count.format(value)
const pair = (a?: bigint, b?: bigint) => `${number(a)} / ${number(b)}`
export const roles: Record<string, string> = { user: '用户', assistant: '助手', tool: '工具', system: '系统', developer: '开发者' }
const runStates: Record<string, string> = { completed: '已完成', failed: '失败', interrupted: '已中断', stopped: '已停止', canceled: '已取消' }
export const toolStates: Record<string, string> = { ok: '成功', completed: '成功', failed: '失败', error: '失败', running: '运行中', unknown: '未知' }
export const operations: Record<string, string> = {add: '新增', replace: '替换', remove: '移除'}
export type Metric = { label: string; value: string; note?: string }
export function runtimeMetrics(snapshot: GetConversationContextResponse, timezone: string): Metric[] {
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

export function usageMetrics(usage: NonNullable<GetConversationContextResponse['recentUsage']>): Metric[] {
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

export function usageNotes(usage: GetConversationContextResponse['recentUsage'], timezone: string) {
  if (!usage) return ['还没有已结束的回合。']
  const state = runStates[usage.state] || usage.state
  const notes = [[state, usage.finishedAt ? formatAccountTime(usage.finishedAt, timezone, dateTime) : ''].filter(Boolean).join(' · ')].filter(Boolean)
  if (!usage.calls) notes.push('这一轮没有已记录的模型调用用量。')
  else if (!usage.reportedCalls) notes.push('上游没有报告这轮调用的用量。')
  else if (usage.reportedCalls < usage.calls) notes.push(`用量合计来自 ${number(usage.reportedCalls)} / ${number(usage.calls)} 次已报告的调用。`)
  if (usage.reportedCalls && usage.cacheReportedCalls < usage.calls) notes.push('缓存用量上报不完整。')
  return notes
}

export function prefixMetrics(prefix: NonNullable<GetConversationContextResponse['lastPrefix']>): Metric[] {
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

export function diagnosticSummary(snapshot: GetConversationContextResponse, timezone: string) {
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
