import { createContext, useContext } from 'react'
import { ChevronRight, Infinity as InfinityIcon, MessageCircle } from 'lucide-react'
import type { ExecutionStatus } from '../timeline/process/agent-execution'
import type { TaskEntry as Entry } from './task-transcript'
import './team-activity.css'

type Activity = {kind: string; text: string}
type OpenTaskHandler = (item: Entry, index: number, button: HTMLButtonElement) => void
export const OpenTask = createContext<OpenTaskHandler>(()=>{})

const phases: Record<string,string> = {
  running:'已继续执行', needs_work:'复验后继续处理', waiting:'等待中', blocked:'遇到阻碍', passed:'复验通过',
}
const labels: Record<string,string> = {
  started:'已启动', message:'发送消息', reply:'已发来消息', followup:'已追加任务', completed:'已完成', failed:'失败',
  cancelled:'已中断', tool:'调用工具', result:'工具结果', error:'工具出错',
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
  if (entry.kind==='message') return '已向 '+entry.name+' 发送消息'
  if (entry.kind==='followup') return '已向 '+entry.name+' 追加任务'
  return entry.name+' '+(labels[entry.kind] ?? entry.kind)
}

function RuntimeRow({text,live}:{text:string; live?:string}) {
  const state=decode<{phase:string;detail?:string;wake_at?:number}>(text)
  if (!state || !phases[state.phase]) return null
  const heading=<><InfinityIcon />{live ? <span className="thinking-status" role="status">{live}</span> : phases[state.phase]}
    {state.wake_at && state.phase==='waiting' ? ' · '+new Date(state.wake_at).toLocaleTimeString('zh-CN') : ''}</>
  if (!state.detail) return <div className="turn-activity runtime-state">{heading}</div>
  return <details className="runtime-state"><summary>{heading}<ChevronRight /></summary><p>{state.detail}</p></details>
}

export function LiveStatus({status}: {status?: ExecutionStatus}) {
  if (!status) return null
  if (status.wait) return <RuntimeRow text={status.wait.text} live={status.label} />
  return <p className="thinking-status" role="status">{status.label}</p>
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
  const status=working && active ? '协作中' : done ? '已完成' : all.some(item=>item.kind==='failed') ? '有任务失败' : '已中断'
  const rows=items.filter(item=>['message','followup','reply','completed','failed','cancelled'].includes(item.kind))
  for (const agent of all) {
    if (agent.kind==='started' && !rows.some(row=>row.id===agent.id)) rows.push(agent)
  }
  return <div className="team-activity">
    <details>
      <summary>
        <span className="team-marks">{all.slice(0,5).map((item,i)=><Mark key={item.id} index={i} />)}</span>
        <span className="team-names">{all.map((agent,index)=><span key={agent.id}>
          {index>0 && (index===all.length-1?'和':'、')}<button type="button" onClick={event=>{
            event.preventDefault()
            openTask(agent,index,event.currentTarget)
          }}>{agent.name}</button>
        </span>)}</span><span>{status}</span><ChevronRight />
      </summary>
      <div className="team-log">
        {rows.map((item,i)=><button key={i} type="button" onClick={event=>openTask(item,all.findIndex(agent=>agent.id===item.id),event.currentTarget)}>
          {['message','followup','reply'].includes(item.kind) ? <MessageCircle /> : <Mark index={all.findIndex(agent=>agent.id===item.id)} />}
          <span>{item.kind==='started' && !active ? item.name+' 已中断' : message(item)}</span>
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
