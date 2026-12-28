import { locale, t } from '../../../shared/i18n'
import { createContext, useCallback, useContext, useState } from 'react'
import { ChevronRight, Infinity as InfinityIcon, MessageCircle } from 'lucide-react'
import type { ExecutionStatus } from '../timeline/process/agent-execution'
import type { TaskEntry as Entry } from './task-transcript'
import './team-activity.css'

type Activity = {kind: string; text: string}
type OpenTaskHandler = (item: Entry, index: number, button: HTMLButtonElement) => void
export const OpenTask = createContext<OpenTaskHandler>(()=>{})

const phases: Record<string,string> = {
  get running() { return t('chat.team.continued') },
  get needs_work() { return t('chat.team.revising') },
  get waiting() { return t('chat.team.waiting') },
  get blocked() { return t('chat.team.blocked') },
  get passed() { return t('chat.team.passed') },
}
const labels: Record<string,string> = {
  get started() { return t('chat.team.started') },
  get message() { return t('chat.send') },
  get reply() { return t('chat.team.reply') },
  get followup() { return t('chat.team.followUp') },
  get completed() { return t('common.state.completed') },
  get failed() { return t('common.state.failed') },
  get cancelled() { return t('common.state.interrupted') },
  get tool() { return t('chat.team.tool') },
  get result() { return t('chat.context.result') },
  get error() { return t('chat.team.error') },
}
const controls = new Set(['spawn_agent','subagent_task','wait_agent','send_message','followup_task','list_agents','interrupt_agent','close_agent'])
export function teamControl(name?:string) {return !!name && controls.has(name)}

function decode<T>(text:string): T | undefined {
  try {return JSON.parse(text)} catch {return undefined}
}

export function Mark({index}:{index:number}) {
  return <svg aria-hidden="true" viewBox="0 0 16 16" className="agent-mark" data-tone={index%5}>
    {Array.from({length:4},(_,i)=><path key={i} transform={'rotate('+i*90+' 8 8)'} fill="currentColor" opacity={1-i*.12}
      d={['M8 0 12 3 10 7 6 7 4 3Z','M8 0 13 5 8 8 4 4Z','M8 0 11 3.5 8 7 5 3.5Z'][index%3]} />)}
    <circle cx="8" cy="8" r="1.7" fill="currentColor"/>
  </svg>
}

function message(entry:Entry) {
  if (entry.kind==='message') return t('chat.team.sent', { name: entry.name })
  if (entry.kind==='followup') return t('chat.team.assigned', { name: entry.name })
  return entry.name+' '+(labels[entry.kind] ?? entry.kind)
}

function RuntimeRow({text,live}:{text:string; live?:string}) {
  const state=decode<{phase:string;detail?:string;wake_at?:number}>(text)
  if (!state || !phases[state.phase]) return null
  const heading=<><InfinityIcon />{live ? <span className="thinking-status" role="status">{live}</span> : phases[state.phase]}
    {state.wake_at && state.phase==='waiting' ? ' · '+new Date(state.wake_at).toLocaleTimeString(locale()) : ''}</>
  if (!state.detail) return <div className="turn-activity runtime-state">{heading}</div>
  return <details className="runtime-state"><summary>{heading}<ChevronRight /></summary><p>{state.detail}</p></details>
}

export function LiveStatus({status}: {status?: ExecutionStatus}) {
  if (!status) return null
  if (status.wait) return <RuntimeRow text={status.wait.text} live={status.label} />
  return <p className="thinking-status" role="status">{status.label}</p>
}

function TeamNames({agents, openTask}: {agents: Entry[]; openTask: OpenTaskHandler}) {
  const [prefix, setPrefix] = useState<{count: number; width: number}>()
  const measure = useCallback((list: HTMLSpanElement | null) => {
    const slot = list?.parentElement
    const total = list?.nextElementSibling
    if (!list || !slot || !total) return
    const observer = new ResizeObserver(() => {
      const available = slot.getBoundingClientRect().width
      const bounds = list.getBoundingClientRect()
      if (bounds.width <= available) {
        setPrefix(undefined)
        return
      }
      const limit = available - total.getBoundingClientRect().width
      let count = 0
      let width = 0
      for (const name of list.children) {
        const end = name.getBoundingClientRect().right - bounds.left
        if (end > limit) break
        count++
        width = end
      }
      setPrefix(previous => previous?.count === count && previous.width === width ? previous : {count, width})
    })
    observer.observe(slot)
    observer.observe(list)
    observer.observe(total)
    return () => observer.disconnect()
  }, [])

  const total = t('chat.team.count', {count: agents.length})
  return <span className="team-names">
    <span ref={measure} className="team-name-list">
      {agents.map((agent, index) => <span key={agent.id} aria-hidden={prefix && index >= prefix.count}>
        {index > 0 && (index === agents.length - 1 ? t('chat.team.and') : locale() === 'en' ? ', ' : '、')}
        <button type="button" onClick={event => {
          event.preventDefault()
          openTask(agent, index, event.currentTarget)
        }}>{agent.name}</button>
      </span>)}
    </span>
    <span className="team-name-total" aria-hidden={!prefix?.count} style={{marginInlineStart: prefix?.width}}>… {total}</span>
    {prefix?.count === 0 && <span>{total}</span>}
  </span>
}

function Team({items,active,openTask}:{items:Entry[];active:boolean;openTask:OpenTaskHandler}) {
  const agents = new Map<string,Entry>()
  for (const item of items) {
    if (!agents.has(item.id) || ['started','followup','failed','cancelled','completed'].includes(item.kind)) agents.set(item.id,item)
  }
  const all=[...agents.values()]
  if (!all.length) return null
  const done=all.every(item=>item.kind==='completed')
  const working=all.some(item=>item.kind==='started'||item.kind==='followup')
  const status=working && active ? t('chat.activity.team') : done ? t('common.state.completed') : all.some(item=>item.kind==='failed') ? t('chat.team.failed') : t('common.state.interrupted')
  const rows=items.filter(item=>['message','followup','reply','completed','failed','cancelled'].includes(item.kind))
  for (const agent of all) {
    if (agent.kind==='started' && !rows.some(row=>row.id===agent.id)) rows.push(agent)
  }
  return <div className="team-activity">
    <details>
      <summary>
        <span className="team-marks">{all.slice(0,5).map((item,i)=><Mark key={item.id} index={i} />)}</span>
        <TeamNames agents={all} openTask={openTask} />
        <span>{status}</span><ChevronRight />
      </summary>
      <div className="team-log">
        {rows.map((item,i)=><button key={i} type="button" onClick={event=>openTask(item,all.findIndex(agent=>agent.id===item.id),event.currentTarget)}>
          {['message','followup','reply'].includes(item.kind) ? <MessageCircle /> : <Mark index={all.findIndex(agent=>agent.id===item.id)} />}
          <span>{item.kind==='started' && !active ? t('chat.team.interrupted', { name: item.name }) : message(item)}</span>
        </button>)}
      </div>
    </details>
  </div>
}

export function TeamActivity({events,active,onInspect,liveWait}:{events:Activity[];active:boolean;onInspect?:()=>void;liveWait?:Activity}) {
  const open = useContext(OpenTask)
  function inspect(item:Entry,index:number,button:HTMLButtonElement) {
    onInspect?.()
    open(item,index,button)
  }
  const groups: (Entry[] | string)[] = []
  for (const event of events) {
    if (event.kind==='runtime') {
      if (event === liveWait) continue
      const state=decode<{phase:string}>(event.text)
      if (!state || !phases[state.phase]) continue
      groups.push(event.text)
      continue
    }
    if (event.kind!=='team') continue
    const item=decode<Entry>(event.text)
    if (!item?.id || !item.name) continue
    const previous=groups.at(-1)
    if (Array.isArray(previous)) previous.push(item)
    else groups.push([item])
  }
  return groups.map((group,i)=>typeof group==='string'
    ? <RuntimeRow key={i} text={group} />
    : <Team key={group[0].id} items={group} active={active} openTask={inspect} />)
}
