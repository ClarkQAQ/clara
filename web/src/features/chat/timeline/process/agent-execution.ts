import { t } from '../../../../shared/i18n'
import type { ContextOperation, Event, Turn } from '../../../../rpc/cloud/v1/conversations_pb'

export function isActiveTurn(turn: Pick<Turn, 'state'>) {
  return turn.state === 'queued' || turn.state === 'running' || turn.state === 'stopping'
}

export function isActiveContextOperation(operation: Pick<ContextOperation, 'state'>) {
  return operation.state === 'running' || operation.state === 'stopping'
}

type ModelEvent = Pick<Event, 'kind' | 'text'>
type RetryScope = 'main' | 'task' | 'compaction'

type ExecutionTool = {name: string; status: string}
export type ExecutionStatus = {label: string; wait?: ModelEvent}
export type TurnActivity = 'working' | 'sleeping' | 'question'

function latestExecution(events: ModelEvent[]) {
  const last = events.findLast(event => event.kind === 'runtime' || event.kind === 'resume' || event.kind === 'model.start'
    || event.kind === 'context.compact' || event.kind === 'context.compact_end'
    || event.kind === 'task.wait' || event.kind === 'task.wait_end')
  let phase: string | undefined
  if (last?.kind === 'runtime') {
    try { phase = JSON.parse(last.text)?.phase } catch { /* Ignore incomplete runtime events. */ }
  }
  return {last, phase}
}

export function turnActivity(events: ModelEvent[], waitingForAnswer: boolean): TurnActivity {
  if (waitingForAnswer) return 'question'
  return latestExecution(events).phase === 'waiting' ? 'sleeping' : 'working'
}

export function executionStatus(events: ModelEvent[], tools: Iterable<ExecutionTool>, streaming: boolean): ExecutionStatus | undefined {
  const {last, phase} = latestExecution(events)
  if (last?.kind === 'context.compact') return {label: t('chat.action.compacting')}
  if (last?.kind === 'task.wait') return {label: t('chat.action.waiting')}
  if (phase === 'verifying') return {label: t('chat.action.reviewing')}
  if (phase === 'waiting') return {label: t('chat.team.waiting'), wait: last}
  if (phase === 'passed' || phase === 'blocked') return
  let executing = false
  let activity: string | undefined
  for (const tool of tools) {
    if (tool.status !== 'running' && tool.status !== 'in_progress' && tool.status !== 'pending') continue
    if (tool.name === 'wait_agent' || tool.name === 'subagent_task') return {label: t('chat.action.waiting')}
    if (tool.name === 'mcp_search') activity = t('chat.action.findMcp')
    if (tool.name.startsWith('mcp__')) activity = t('chat.action.runMcp')
    if (tool.name === 'document_ocr') activity = t('chat.action.readDocument')
    if (tool.name === 'pdf_read') activity = t('chat.action.readPdf')
    if (tool.name === 'speech_recognize') activity = t('chat.dictation.recognizing')
    if (tool.name === 'speech_generate') activity = t('chat.action.speech')
    executing = true
  }
  if (executing) return {label: activity ?? t('chat.action.running')}
  if (!streaming) return {label: t('chat.face.thinking')}
}

const retryReasons: Record<string, string> = {
  get upstream_stream_interrupted() { return t('chat.retry.response') },
  get upstream_connection_error() { return t('chat.retry.connection') },
  get upstream_rate_limit() { return t('chat.retry.limited') },
  get upstream_timeout() { return t('chat.retry.timeout') },
  get upstream_error() { return t('chat.retry.unavailable') },
  get invalid_upstream_response() { return t('chat.retry.invalid') },
  get missing_reasoning() { return t('chat.retry.missingReasoning') },
  get catalog_error() { return t('chat.retry.route') },
}

export function modelRetryLabels(events: ModelEvent[], scope: RetryScope) {
  const pending = new Map<string, string>()
  for (const event of events) {
    if ((event.kind === 'resume' && scope !== 'compaction') || (scope === 'main' &&
      (event.kind === 'model.start' || event.kind === 'model.end' || event.kind === 'model.partial'))) {
      pending.clear()
    }
    if (event.kind !== 'model.retry' && event.kind !== 'model.retry_end') continue
    try {
      const {scope: eventScope = 'main', scope_id, attempt, limit, reason, delay_ms} = JSON.parse(event.text || '{}')
      if (eventScope !== scope) continue
      const key = scope === 'main' ? '' : scope_id
      if (typeof key !== 'string' || (scope !== 'main' && !key)) continue
      if (event.kind === 'model.retry_end') {
        pending.delete(key)
        continue
      }
      if (!Number.isSafeInteger(attempt) || !Number.isSafeInteger(limit) || attempt < 1 || attempt > limit) continue
      const label = typeof reason === 'string' && Object.hasOwn(retryReasons, reason) ? retryReasons[reason] : ''
      const wait = Number.isSafeInteger(delay_ms) && delay_ms > 0
        ? t('chat.retry.wait', { delay: delay_ms >= 1000 ? t('chat.time.seconds', { amount: Math.ceil(delay_ms / 1000) }) : t('chat.time.milliseconds', { amount: delay_ms }) })
        : ''
      pending.set(key, t('chat.retry.progress', { reason: (label ? `${label} · ` : ''), attempt, limit, wait }))
    } catch { /* Ignore malformed retry events. */ }
  }
  return pending
}

export function modelPartialReply(events: ModelEvent[]) {
  const event = events.findLast(event => event.kind === 'model.partial' || event.kind === 'resume' || event.kind === 'model.start')
  return event?.kind === 'model.partial' ? event.text : undefined
}
