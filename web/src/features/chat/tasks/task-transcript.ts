import { t } from '../../../shared/i18n'
import { create } from '@bufbuild/protobuf'
import type { InlineTools } from '../timeline/agent-timeline'
import { EventSchema, TurnSchema, type Event } from '../../../rpc/cloud/v1/conversations_pb'

export type TaskChange = {
  path: string; old_path?: string; kind: string; added: number; removed: number; diff?: string; truncated?: boolean
}
export type TaskEntry = {
  id: string; name: string; path: string; role: string; from: string; kind: string
  text?: string; at?: number; round?: number; step?: number; model?: string; reasoning_effort?: string
  call_id?: string; parent_call_id?: string; tool_script_id?: string; offset?: number
  bash_output?: {bytes: number; exit_code: number; timed_out?: boolean; incomplete?: boolean; cancelled?: boolean}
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
  const category = ['exec_command','write_stdin','shell'].includes(name) ? 'shell'
    : name === 'document_ocr' ? 'document'
    : name === 'pdf_read' ? 'pdf'
    : name === 'speech_recognize' ? 'asr'
    : name === 'speech_generate' ? 'speech'
    : ['read','list','stat','image_view','pdf_info','pdf_page'].includes(name) ? 'read'
    : ['grep','glob','search'].includes(name) ? 'search'
    : name.startsWith('web_') ? 'web' : 'tool'
  let label = name
  try {
    const args = JSON.parse(entry.text || '{}')
    const value = args.cmd || args.path || args.query || args.input?.split('\n')[0]
    if (typeof value === 'string') label = (category === 'tool' ? name+' ' : '') + value.slice(0,160)
  } catch { /* Truncated input is still available in the details. */ }
  return {name, category, label}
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
  const files: TaskChange[] = []
  const messages: RecordEntry[] = []
  const streams = new Map<number, {sequence: bigint; text: string}>()
  const text = (kind: string, sequence: bigint, value: string) => events.push(create(EventSchema,{kind,sequence,text:value}))
  // The runtime confirms the model text after the step’s tools have returned.
  const firstTool = new Map<number,number>()
  function modelText(kind: string, e: RecordEntry) {
    if (!e.text) return
    const item = create(EventSchema,{kind,sequence:e.sequence,text:e.text})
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
        events.push(create(EventSchema,{kind:'tool.call',sequence:e.sequence,tool:{...toolInfo(e),callSequence:e.sequence,status:'running'}}))
        tools.set(e.sequence,{input:content,output:'',inputTruncated:!!e.truncated,outputTruncated:false,status:'running'})
        break
      case 'result': case 'error': {
        const status = e.kind==='error' ? 'failed' : 'completed'
        const callSequence = calls.get(key)?.shift()
        const result = {status,output:content,outputTruncated:!!e.truncated}
        if (callSequence === undefined) {
          // The input can still be on an earlier page.
          const info = toolInfo({...e,text:''})
          events.push(create(EventSchema,{kind:'tool.call',sequence:e.sequence,tool:{...info,callSequence:e.sequence,status}}))
          tools.set(e.sequence,{input:'',inputTruncated:false,...result})
        } else {
          Object.assign(tools.get(callSequence)!,result)
          events.push(create(EventSchema,{kind:'tool.result',sequence:e.sequence,tool:{callSequence,status}}))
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
