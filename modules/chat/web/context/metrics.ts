import { locale, t } from '../../../../web/src/shared/i18n'
import { formatAccountTime } from '../../../../web/src/shared/lib/account-time'
import { defaultEffortLabel, runtimeLabel } from '../composer/models/reasoning'
import type { GetConversationContextResponse } from '../../../../web/src/rpc/cloud/v1/conversations_pb'
import { formatBytes } from '../../../../web/src/shared/lib/format-bytes'

const dateTime: Intl.DateTimeFormatOptions = { dateStyle: 'medium', timeStyle: 'medium' }
export const number = (value?: bigint) => value === undefined ? '—' : value.toLocaleString(locale())
const pair = (a?: bigint, b?: bigint) => `${number(a)} / ${number(b)}`
export const roles: Record<string, string> = {
  get user() { return t('chat.role.user') },
  get assistant() { return t('chat.role.assistant') },
  get tool() { return t('chat.role.tool') },
  get system() { return t('chat.role.system') },
  get developer() { return t('chat.role.developer') },
}
const runStates: Record<string, string> = {
  get completed() { return t('common.state.completed') },
  get failed() { return t('common.state.failed') },
  get interrupted() { return t('common.state.interrupted') },
  get stopped() { return t('common.state.stopped') },
  get canceled() { return t('chat.state.canceled') },
}
export const toolStates: Record<string, string> = {
  get ok() { return t('chat.state.success') },
  get completed() { return t('chat.state.success') },
  get failed() { return t('common.state.failed') },
  get error() { return t('common.state.failed') },
  get running() { return t('common.state.running') },
  get unknown() { return t('chat.state.unknown') },
}
export const operations: Record<string, string> = {
  get add() { return t('chat.change.add') },
  get replace() { return t('chat.change.replace') },
  get remove() { return t('chat.change.remove') },
}

export type Metric = { label: string; value: string; note?: string }
export function runtimeMetrics(snapshot: GetConversationContextResponse, timezone: string): Metric[] {
  const run = snapshot.runtime
  if (!run) return []
  const thresholds = [
    run.compactionThresholdTokens === undefined ? '' : t('chat.context.tokens', { count: number(run.compactionThresholdTokens) }),
    run.compactionThresholdBytes === undefined ? '' : formatBytes(run.compactionThresholdBytes),
  ].filter(Boolean)
  const mode = run.mode === 'plan' ? t('chat.composer.plan') : ['execute', 'execution'].includes(run.mode) ? t('chat.context.execution') : run.mode
  const effort = defaultEffortLabel(run.reasoningEffort) || t('chat.context.default')
  const selected = runtimeLabel(run.runtimeMode)
  const label = selected || effort
  const detail = selected ? run.reasoningEffort || effort : run.reasoningEffort
  return [
    {label: t('chat.context.model'), value: run.model || '—'},
    {label: t('chat.model.effort'), value: detail && label !== detail ? t('chat.context.detail', {label, detail}) : label},
    {label: t('chat.context.chatMode'), value: mode || '—', note: run.running ? t('chat.context.currentSettings') : undefined},
    {label: t('chat.context.limits'), value: pair(run.contextLimit, run.outputLimit)},
    {label: t('chat.context.threshold'), value: thresholds.join(' / ') || '—', note: run.overCompactionThreshold ? t('chat.context.thresholdReached') : undefined},
    {label: t('chat.context.nextInput'), value: run.estimatedInputTokens === undefined ? '—' : t('chat.context.tokenEstimate', { count: number(run.estimatedInputTokens) })},
    {label: t('chat.context.breakdown'), value: [run.estimatedPromptTokens, run.estimatedToolTokens, run.estimatedMessageTokens].map(number).join(' / ')},
    {label: t('chat.context.contextMessages'), value: t('chat.context.messages', { count: number(snapshot.messageCount) }), note: snapshot.hasHandoff ? t('chat.context.includesSummary') : undefined},
    {label: t('chat.context.snapshot'), value: formatAccountTime(snapshot.capturedAt, timezone, dateTime)},
  ]
}

export function usageMetrics(usage: NonNullable<GetConversationContextResponse['recentUsage']>): Metric[] {
  if (!usage.calls) return []
  const complete = usage.reportedCalls === usage.calls && usage.cacheReportedCalls === usage.calls
  const cacheRate = complete && usage.inputTokens
    ? new Intl.NumberFormat(locale(), { style: 'percent', maximumFractionDigits: 1 }).format(Number(usage.cacheReadTokens) / Number(usage.inputTokens)) : '—'
  const reported = usage.reportedCalls > 0n
  return [
    {label: t('chat.context.calls'), value: number(usage.calls)},
    {label: t('chat.context.total'), value: reported ? t('chat.context.tokens', { count: number(usage.totalTokens) }) : '—'},
    {label: t('chat.context.inOut'), value: reported ? pair(usage.inputTokens, usage.outputTokens) : '—'},
    {label: t('chat.context.uncached'), value: complete ? pair(usage.inputTokens - usage.cacheReadTokens, usage.cacheReadTokens) : '—'},
    {label: t('chat.context.hitRate'), value: cacheRate},
  ]
}

export function usageNotes(usage: GetConversationContextResponse['recentUsage'], timezone: string) {
  if (!usage) return [t('chat.context.noTurns')]
  const state = runStates[usage.state] || usage.state
  const notes = [[state, usage.finishedAt ? formatAccountTime(usage.finishedAt, timezone, dateTime) : ''].filter(Boolean).join(' · ')].filter(Boolean)
  if (!usage.calls) notes.push(t('chat.context.noUsage'))
  else if (!usage.reportedCalls) notes.push(t('chat.context.notReported'))
  else if (usage.reportedCalls < usage.calls) notes.push(t('chat.context.partial', { reported: number(usage.reportedCalls), total: number(usage.calls) }))
  if (usage.reportedCalls && usage.cacheReportedCalls < usage.calls) notes.push(t('chat.context.incomplete'))
  return notes
}

export function prefixMetrics(prefix: NonNullable<GetConversationContextResponse['lastPrefix']>): Metric[] {
  const reasons: Record<string, string> = {
    initial: t('chat.context.first'), append: t('chat.context.appendOnly'), context: t('chat.context.promptChanged'), message: t('chat.context.messagesChanged'), tools: t('chat.context.toolsChanged'),
    route: t('chat.context.modelChanged'), truncated: t('chat.context.shorter'),
  }
  return [
    {label: t('chat.context.comparison'), value: reasons[prefix.reason] ?? prefix.reason},
    {label: t('chat.context.previous'), value: pair(prefix.matchingMessages, prefix.previousMessages)},
    {label: t('chat.context.following'), value: t('chat.context.tokens', { count: pair(prefix.matchingTokens, prefix.additionalTokens) })},
    {label: t('chat.context.changes'), value: t('chat.context.fragments', { amount: number(prefix.changedFragments), tokens: number(prefix.changedTokens) })},
  ]
}

export function diagnosticSummary(snapshot: GetConversationContextResponse, timezone: string) {
  const summarize = (metrics: Metric[]) => metrics.map(({label, value, note}) =>
    t('chat.context.metric', { label, value: note ? t('chat.context.detail', { label: value, detail: note }) : value }))
  return [
    t('chat.context.diagnostics'),
    ...summarize(runtimeMetrics(snapshot, timezone)),
    t('chat.context.systemPrompts', { amount: snapshot.prompts.length }),
    t('chat.context.availableTools', { amount: snapshot.tools.length }),
    ...(snapshot.truncated ? [t('chat.context.truncated')] : []),
    '',
    t('chat.usage.previous'),
    ...usageNotes(snapshot.recentUsage, timezone),
    ...(snapshot.recentUsage ? summarize(usageMetrics(snapshot.recentUsage)) : []),
    ...(snapshot.lastPrefix ? ['', t('chat.context.estimate'), ...summarize(prefixMetrics(snapshot.lastPrefix))] : []),
  ].join('\n')
}
