import { t } from '../../../../web/src/shared/i18n'
import { create } from '@bufbuild/protobuf'
import type { InlineTools } from '../timeline/agent-timeline'
import { actionName, isTerminalTool } from '../timeline/process/tool-format'
import { EventSchema, TurnSchema, type Event } from '../../../../web/src/rpc/cloud/v1/conversations_pb'

export type TaskChange = {
  path: string; old_path?: string; kind: string; added: number; removed: number; diff?: string; truncated?: boolean
}
type ShellOutput = {bytes: number; exit_code: number; timed_out?: boolean; incomplete?: boolean; cancelled?: boolean}
export type TaskEntry = {
  id: string; name: string; path: string; role: string; from: string; kind: string
  text?: string; at?: number; round?: number; step?: number; model?: string; reasoning_effort?: string
  call_id?: string; parent_call_id?: string; tool_script_id?: string; offset?: number
  shell_output?: ShellOutput
  bash_output?: ShellOutput
  tool?: string; change?: TaskChange; queued?: boolean; truncated?: boolean
}
export type TaskRow = {sequence: bigint; text: string}

export function readTask(text: string): TaskEntry | undefined {
  try {
    const item = JSON.parse(text)
    if (item?.id && item.name && item.kind) return item
  } catch { /* Older display logs may end in a truncated record. */ }
}

export function mergeTaskRows(previous: TaskRow[], next: TaskRow[]) {
  if (!next.length) return previous
  const rows = new Map(previous.map(row => [row.sequence, row]))
  for (const row of next) rows.set(row.sequence, row)
  return [...rows.values()].sort((a,b) => a.sequence < b.sequence ? -1 : a.sequence > b.sequence ? 1 : 0)
}

function toolInfo(entry: TaskEntry) {
  const name = entry.tool || t('chat.role.tool')
  const terminal = isTerminalTool(name)
  const category = name === 'codemode' ? 'script' : terminal || ['bash','exec_command','write_stdin','shell'].includes(name) ? 'shell'
    : name === 'clara__document__ocr' ? 'document'
    : name === 'clara__speech__recognize' ? 'asr'
    : name === 'clara__speech__generate' ? 'speech'
    : ['read','clara__library__list','clara__library__stat','view','clara__context__read'].includes(name) ? 'read'
    : ['clara__library__search','clara__context__list','clara__session__list'].includes(name) ? 'search'
    : name.startsWith('clara__web__') ? 'web' : 'tool'
  const named = !!actionName(name)
  let label = named ? '' : name
  try {
    const args = JSON.parse(entry.text || '{}')
    const value = terminal ? args.command || [name.split('__').at(-1), args.name || args.window].join(' ').trim()
      : args.code?.trim().split('\n')[0] || args.command || args.cmd || args.path || args.query || args.input?.split('\n')[0]
    if (typeof value === 'string') label = (category === 'tool' && !named ? name+' ' : '') + value.slice(0,160)
  } catch { /* Truncated input is still available in the details. */ }
  return {name, category, label, callId: entry.call_id, parentCallId: entry.parent_call_id, scriptId: entry.tool_script_id}
}

function verificationText(text: string) {
  try {
    const result = JSON.parse(text)
    if (typeof result?.evidence === 'string') return result.evidence
  } catch { /* Keep plain-text reports. */ }
  return text
}

const finalKinds = ['completed','failed','cancelled']
type RecordEntry = TaskEntry & {sequence: bigint}

function buildRound(entries: RecordEntry[], index: number, running: boolean, nextAt?: number) {
  const first = entries[0]
  const start = entries.find(e=>e.kind==='started' || e.kind==='round' || e.kind==='followup' && !e.queued)
  const end = entries.findLast(e=>finalKinds.includes(e.kind))
  const answer = entries.findLast(e=>e.kind==='answer')
  const state = end ? (end.kind==='cancelled' ? 'stopped' : end.kind)
    : nextAt || answer && !running ? 'completed' : running ? 'running' : 'interrupted'
  const turn = create(TurnSchema, {
    id: first.id+'-'+index, state, startedAt: BigInt(start?.at || 0),
    finishedAt: BigInt(end?.at || (state==='completed' ? answer?.at || nextAt : 0) || 0),
  })
  const events: Event[] = []
  const tools: InlineTools = new Map()
  const calls = new Map<string, bigint[]>()
  const commands = new Map<bigint, {text: string; next: number; gap: boolean}>()
  const encoder = new TextEncoder()
  const files: TaskChange[] = []
  const messages: RecordEntry[] = []
  const streams = new Map<number, {sequence: bigint; text: string}>()
  const text = (kind: string, sequence: bigint, value: string) => events.push(create(EventSchema,{kind,sequence,text:value}))
  // The runtime confirms the model text after the step’s tools have returned.
  const firstTool = new Map<number,number>()
  function modelText(kind: string, e: RecordEntry) {
    if (!e.text) return
    const item = create(EventSchema,{kind,sequence:e.sequence,text:e.text,createdAt:BigInt(e.at || 0)})
    const step = e.step ?? 0
    const index = firstTool.get(step)
    if (index === undefined) events.push(item)
    else {
      events.splice(index,0,item)
      firstTool.set(step,index+1)
    }
  }
  for (const e of entries) {
    const content = e.text || ''
    const step = e.step ?? 0
    const key = step+':'+(e.call_id || e.tool)
    const createdAt = BigInt(e.at || 0)
    switch (e.kind) {
      case 'context.compact':
      case 'context.compact_end':
      case 'task.wait':
      case 'task.wait_end':
      case 'model.retry':
      case 'model.retry_end':
        text(e.kind, e.sequence, content)
        break
      case 'delta': {
        const stream = streams.get(step) ?? {sequence:e.sequence, text:''}
        stream.text += content
        streams.set(step,stream)
        break
      }
      case 'reset':
      case 'answer':
      case 'progress':
        streams.delete(step)
        if (e.kind==='progress' || e!==answer) modelText('progress',e)
        break
      case 'reasoning':
        modelText('reasoning.summary',e)
        break
      case 'message': case 'reply': case 'sent':
        messages.push(e)
        text('task.message',e.sequence,content)
        break
      case 'tool':
        if (step && !firstTool.has(step)) firstTool.set(step,events.length)
        calls.set(key,[...calls.get(key) ?? [], e.sequence])
        events.push(create(EventSchema,{kind:'tool.call',sequence:e.sequence,createdAt,tool:{...toolInfo(e),callSequence:e.sequence,status:'running'}}))
        tools.set(e.sequence,{input:content,output:'',inputTruncated:!!e.truncated,outputTruncated:false,status:'running'})
        break
      case 'tool.output': {
        let callSequence = calls.get(key)?.[0]
        if (callSequence === undefined) {
          // A page may start in the middle of a command. Rebuild with the real call when it arrives.
          callSequence = e.sequence
          calls.set(key, [callSequence])
          events.push(create(EventSchema,{kind:'tool.call',sequence:e.sequence,createdAt,
            tool:{...toolInfo({...e,text:''}),callSequence,status:'running'}}))
          tools.set(callSequence,{input:'',output:'',inputTruncated:true,outputTruncated:false,status:'running'})
        }
        const offset = e.offset ?? 0
        const command = commands.get(callSequence) ?? {text:'',next:0,gap:false}
        if (offset < command.next) break
        command.gap ||= command.next !== offset
        command.text += content
        command.next = offset + encoder.encode(content).length
        commands.set(callSequence,command)
        events.push(create(EventSchema,{kind:'tool.output',sequence:e.sequence,createdAt,
          tool:{callSequence,callId:e.call_id,offset:BigInt(offset),delta:content}}))
        break
      }
      case 'result': case 'error': {
        const shell = e.shell_output ?? e.bash_output
        const exitCode = shell?.cancelled || shell?.timed_out ? undefined : shell?.exit_code
        const status = shell?.cancelled ? 'cancelled' : e.kind==='error' || exitCode || shell?.timed_out ? 'failed' : 'completed'
        const callSequence = calls.get(key)?.shift()
        const command = callSequence !== undefined ? commands.get(callSequence) : undefined
        const incomplete = !!(shell?.incomplete || shell?.timed_out || shell?.cancelled || command?.gap ||
          shell && (command?.next ?? 0) !== shell.bytes)
        const output = command?.text ?? (shell?.bytes === 0 ? '' : content)
        const preview = status === 'failed' ? output.trim().split('\n', 1)[0] : undefined
        const result = {status,output,outputTruncated:!!e.truncated || incomplete}
        if (callSequence === undefined) {
          // The input can still be on an earlier page.
          const info = toolInfo({...e,text:''})
          events.push(create(EventSchema,{kind:'tool.call',sequence:e.sequence,createdAt,tool:{...info,callSequence:e.sequence,status,incomplete,exitCode,preview}}))
          tools.set(e.sequence,{input:'',inputTruncated:false,...result})
        } else {
          Object.assign(tools.get(callSequence)!,result)
          events.push(create(EventSchema,{kind:'tool.result',sequence:e.sequence,createdAt,tool:{callSequence,callId:e.call_id,status,incomplete,exitCode,preview}}))
        }
        break
      }
      case 'file':
        if (e.change) files.push(e.change)
        break
    }
  }
  const live = [...streams.values()].at(-1)
  if (live?.text && state!=='completed') {
    const kind = state==='running' ? 'text.delta' : state==='failed' ? 'model.partial' : 'progress'
    text(kind,live.sequence,live.text)
  }
  if (state==='running' && answer?.text) text('text.delta',answer.sequence,answer.text)
  const delivery = answer?.text || (end?.kind==='completed' ? end.text : '') || ''
  const final = first.role==='verifier' ? verificationText(delivery) : delivery
  return {turn, start, messages, events, tools, files, final:state==='running'?'':final,
    error:end && end.kind!=='completed' ? end.text : undefined, truncated:answer?.truncated ?? end?.truncated}
}

export function taskRounds(rows: TaskRow[], task: string, active: boolean) {
  const groups = new Map<number,RecordEntry[]>()
  let current = 0
  for (const row of rows) {
    const entry = readTask(row.text)
    if (entry?.id!==task) continue
    if (entry.round) current = entry.round
    else if (!current || entry.kind==='started' || entry.kind==='followup') current++
    const entries = groups.get(current) ?? []
    entries.push({...entry,sequence:row.sequence})
    groups.set(current,entries)
  }
  const ordered = [...groups.entries()].sort(([a],[b])=>a-b)
  return ordered.map(([key,entries],i)=>buildRound(entries,key,active && i===ordered.length-1,ordered[i+1]?.[1][0].at))
}
