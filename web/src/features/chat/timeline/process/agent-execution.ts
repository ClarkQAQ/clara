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
  if (last?.kind === 'context.compact') return {label: '正在压缩上下文'}
  if (last?.kind === 'task.wait') return {label: '正在等待子代理'}
  if (phase === 'verifying') return {label: '正在复验'}
  if (phase === 'waiting') return {label: '等待中', wait: last}
  if (phase === 'passed' || phase === 'blocked') return
  let executing = false
  let activity: string | undefined
  for (const tool of tools) {
    if (tool.status !== 'running' && tool.status !== 'in_progress' && tool.status !== 'pending') continue
    if (tool.name === 'wait_agent' || tool.name === 'subagent_task') return {label: '正在等待子代理'}
    if (tool.name === 'mcp_search') activity = '正在查找 MCP 工具'
    if (tool.name.startsWith('mcp__')) activity = '正在调用 MCP 工具'
    if (tool.name === 'document_ocr') activity = '正在识别文档'
    if (tool.name === 'pdf_read') activity = '正在读取 PDF'
    if (tool.name === 'speech_recognize') activity = '正在识别语音'
    if (tool.name === 'speech_generate') activity = '正在合成语音'
    executing = true
  }
  if (executing) return {label: activity ?? '正在执行'}
  if (!streaming) return {label: '正在思考'}
}

const retryReasons: Record<string, string> = {
  upstream_stream_interrupted: '响应中断',
  upstream_connection_error: '连接中断',
  upstream_rate_limit: '模型限流',
  upstream_timeout: '模型响应超时',
  upstream_error: '模型服务暂时不可用',
  invalid_upstream_response: '模型响应异常',
  catalog_error: '模型路由暂时不可用',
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
        ? ` · 等待 ${delay_ms >= 1000 ? `${Math.ceil(delay_ms / 1000)} 秒` : `${delay_ms} 毫秒`}`
        : ''
      pending.set(key, (label ? `${label} · ` : '') + `正在重试（${attempt}/${limit}）` + wait)
    } catch { /* Ignore malformed retry events. */ }
  }
  return pending
}

export function modelPartialReply(events: ModelEvent[]) {
  const event = events.findLast(event => event.kind === 'model.partial' || event.kind === 'resume' || event.kind === 'model.start')
  return event?.kind === 'model.partial' ? event.text : undefined
}
