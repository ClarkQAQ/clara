import { useEffect, useLayoutEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { ChevronRight, Files } from 'lucide-react'
import { api } from './api'
import { formatAccountTime } from './account-time'
import { CopyAction, Markdown, TimelineControls, TurnProcess } from './agent-timeline'
import { useChatScroll } from './chat-scroll'
import { desktopCall } from './desktop-api'
import { Dialog } from './dialog'
import { DiffLines } from './diff-code'
import { errorMessage } from './errors'
import { usePreferences } from './preferences'
import { Mark, OpenTask } from './team-activity'
import { mergeTaskRows, readTask, taskRounds, type TaskChange, type TaskEntry, type TaskPage, type TaskRow } from './task-transcript'
import './task-thread.css'

type Report = (error: unknown) => void
type Selection = {owner: string; id: string; index: number; name: string; recorded: boolean}
type Activity = {kind: string; text: string}
type Source = {session: string; device?: string; active: boolean; report: Report}

function savedSelection(owner: string): Selection | undefined {
  const value = history.state?.claraTask
  return value?.owner===owner ? value : undefined
}

export function TaskThreadHost({session, device, active, report, events, children}: Source & {
  events: Activity[]; children: ReactNode
}) {
  const owner = JSON.stringify([device,session])
  const [selected,select] = useState(()=>savedSelection(owner))
  const origin = useRef<{button: HTMLButtonElement; scroll: HTMLElement; position: number; top: number} | undefined>(undefined)
  useEffect(()=>{
    const pop = ()=>select(savedSelection(owner))
    window.addEventListener('popstate',pop)
    return ()=>window.removeEventListener('popstate',pop)
  },[owner])
  function open(item: TaskEntry, index: number, button: HTMLButtonElement) {
    const scroll = button.closest<HTMLElement>('.timeline')
    if (scroll) origin.current={button,scroll,position:scroll.scrollTop,top:button.getBoundingClientRect().top}
    const next = {owner,id:item.id,index,name:item.name,recorded:!!item.at}
    history.pushState({...history.state,claraTask:next},'',location.href)
    select(next)
  }
  useLayoutEffect(()=>{
    if (selected || !origin.current) return
    const {button,scroll,position,top} = origin.current
    origin.current=undefined
    if (button.isConnected) {
      scroll.scrollTop+=button.getBoundingClientRect().top-top
      button.focus({preventScroll:true})
    } else scroll.scrollTop=position
  },[selected])
  const records=useMemo(()=>selected ? events.flatMap((event,i)=>{
    if (event.kind!=='team') return []
    const entry=readTask(event.text)
    return entry?.id===selected.id ? [{entry,sequence:BigInt(i+1),text:event.text}] : []
  }) : [],[events,selected])
  const status=records.findLast(({entry})=>['started','followup','completed','cancelled','failed'].includes(entry.kind))?.entry.kind
  const running=active && (status==='started' || status==='followup')
  return <OpenTask.Provider value={open}>
    {children}
    {selected && <TaskThread key={selected.id} selected={selected} session={session} device={device} report={report}
      active={running} fallback={records} close={()=>savedSelection(owner) ? history.back() : select(undefined)} />}
  </OpenTask.Provider>
}

const noQuestions = new Set<bigint>()

function TaskThread({session,device,selected,active,fallback,report,close}: Source & {
  selected: Selection; fallback: TaskRow[]; close: ()=>void
}) {
  const {timezone}=usePreferences()
  const [rows,setRows]=useState<TaskRow[]>([])
  const [more,setMore]=useState(false)
  const [paging,setPaging]=useState(false)
  const [error,setError]=useState('')
  const [retry,setRetry]=useState(0)
  const [loaded,setLoaded]=useState(false)
  const latest=useRef(0n)
  const older=useRef<AbortController | undefined>(undefined)
  const data=selected.recorded ? rows : fallback
  const rounds=useMemo(()=>taskRounds(data,selected.id,active),[data,selected.id,active])
  const {scroll,onScroll,followReveal,awayFromLatest,jumpToLatest,preservePagePosition}=useChatScroll(true,false,[rounds],undefined,!!data.length)
  const lastRecord = data.at(-1) ?? fallback.at(-1)
  const meta = lastRecord && readTask(lastRecord.text)
  const mode=meta?.runtime_mode==='ultra' ? 'Ultra' : meta?.runtime_mode==='persistent' ? '持续 ∞' : ''

  useEffect(()=>()=>older.current?.abort(),[])

  async function getPage(before: bigint, after: bigint, signal: AbortSignal): Promise<TaskPage> {
    if (!device) return api.getTaskHistory({id:session,taskId:selected.id,before,after},{signal})
    const result=await desktopCall(device,'task_history',{session_id:session,task_id:selected.id,
      task_before:String(before),task_after:String(after)},signal)
    return {events:result.events.map(row=>({...row,sequence:BigInt(row.sequence)})),more:result.more}
  }
  // A fast follow-up can start and finish between two updates of the parent timeline.
  useEffect(()=>{
    if (!selected.recorded) return
    const controller=new AbortController()
    let timer: ReturnType<typeof setTimeout>
    async function load() {
      const after=latest.current
      try {
        const page=await getPage(0n,after,controller.signal)
        if (controller.signal.aborted) return
        setLoaded(true)
        if (!after) setMore(page.more)
        latest.current=page.events.at(-1)?.sequence ?? after
        setRows(previous=>mergeTaskRows(previous,page.events))
        setError('')
        if (after && page.more) {timer=setTimeout(load,0);return}
      } catch (reason) {
        if (controller.signal.aborted) return
        setError(errorMessage(reason))
      }
      if (active) timer=setTimeout(load,400)
    }
    void load()
    return ()=>{controller.abort();clearTimeout(timer)}
  },[session,device,selected.id,selected.recorded,active,retry,fallback.length])
  async function loadOlder() {
    if (!rows.length || paging) return
    const controller=new AbortController()
    older.current=controller
    setPaging(true)
    try {
      const page=await getPage(rows[0].sequence,0n,controller.signal)
      if (controller.signal.aborted) return
      preservePagePosition(()=>{
        setRows(previous=>mergeTaskRows(previous,page.events))
        setMore(page.more)
      })
    } catch(reason) {if (!controller.signal.aborted) report(reason)}
    finally {if (!controller.signal.aborted) setPaging(false)}
  }
  const name=meta?.name || selected.name
  return <Dialog title={name+' 的对话'} className="task-thread" hideTitle close={close} headerActions={<>
    <Mark index={selected.index} /><h2>{name}</h2>
    <small>{[meta?.model,mode].filter(Boolean).join(' · ')}</small>
  </>}>
    <div className="timeline-region">
      <div className="timeline" ref={scroll} onScroll={onScroll}>
        <div className="chat-content">
          {more && <div className="timeline-history-status"><button className="chip" disabled={paging} onClick={()=>void loadOlder()}>{paging?'正在加载…':'加载更早的消息'}</button></div>}
          <div className="timeline-body">
            {error && <p className="error">{error} <button className="chip" onClick={()=>setRetry(v=>v+1)}>重试</button></p>}
            {!error && !data.length && <p role="status" className="subtle centered">{loaded || !selected.recorded ? '暂无历史消息' : '正在加载…'}</p>}
            {rounds.map(({turn,start,messages,events,tools,files,final,error,truncated},i)=>
              <div key={turn.id}>
                {i>0 && !!turn.startedAt && <div className="task-timestamp">{formatAccountTime(turn.startedAt,timezone,{month:'long',day:'numeric',weekday:'short',hour:'numeric',minute:'2-digit'})}</div>}
                {start?.text && <div data-timeline-message={turn.id+'-start'}>
                  <TaskMessage text={start.text} incoming truncated={start.truncated} report={report} />
                </div>}
                <div data-timeline-message={turn.id}>
                  <TurnProcess turn={turn} events={events} inlineTools={tools} conversation={session} finalText={final}
                    inlineMessages={new Map(messages.map(message=>[message.sequence,
                      <TaskMessage key={String(message.sequence)} text={message.text || ''} report={report}
                        incoming={message.kind==='message'} truncated={message.truncated}
                        label={message.kind==='reply'?'发给主代理':message.kind==='sent'?'发给 '+message.from:message.from==='/root'?'主代理':message.from} />
                    ]))}
                    report={report} epoch={0} animateInitial={false} onReveal={followReveal} pendingQuestions={noQuestions}
                    renderFinal={(draft,reveals)=><>
                      {error && <p className="error">{error}</p>}
                      {final && <article className="message ordinary-message">
                        <div className="bubble"><Markdown text={draft ?? final} reveals={reveals} report={report} /></div>
                        {truncated && <small className="subtle">内容已截断</small>}
                        <div className="message-footer"><CopyAction text={final} label="复制回复" report={report} /></div>
                      </article>}
                      {files.length>0 && <Changes files={files} />}
                    </>} />
                </div>
              </div>)}
          </div>
        </div>
      </div>
      <TimelineControls away={awayFromLatest} activity={rounds.at(-1)?.turn.state === 'running' ? 'working' : undefined} onJump={jumpToLatest} />
    </div>
  </Dialog>
}

function TaskMessage({text,label,incoming,truncated,report}: {
  text:string; label?:string; incoming:boolean; truncated?:boolean; report:Report
}) {
  return <article className={'message ordinary-message'+(incoming?' mine':'')}>
    {label && <small className="subtle">{label}</small>}
    <div className="message-content"><div className="bubble"><Markdown text={text} report={report} /></div></div>
    {truncated && <small className="subtle">内容已截断</small>}
    <div className="message-footer"><CopyAction text={text} label="复制消息" report={report} /></div>
  </article>
}

function Counts({files}:{files:TaskChange[]}) {
  const added=files.reduce((n,f)=>n+f.added,0)
  const removed=files.reduce((n,f)=>n+f.removed,0)
  return <span className="task-counts"><span>+{added}</span> <span>−{removed}</span></span>
}

function Changes({files}:{files:TaskChange[]}) {
  const grouped=new Map<string,TaskChange[]>()
  for (const file of files) grouped.set(file.path,[...grouped.get(file.path) ?? [],file])
  const [open,setOpen]=useState(new Set<string>())
  const all=grouped.size===open.size
  return <section className="task-changes">
    <header><Files /><div>已编辑 {grouped.size} 个文件<Counts files={files} /></div>
      <button className="chip" aria-expanded={all} onClick={()=>setOpen(new Set(all?[]:grouped.keys()))}>{all?'收起更改':'查看更改'}</button>
    </header>
    {[...grouped].map(([path,changes])=>{
      const file=changes[0]
      const expanded=open.has(path)
      return <div key={path}>
        <button className="task-file" aria-expanded={expanded} onClick={()=>{
          const next=new Set(open)
          if (expanded) next.delete(path)
          else next.add(path)
          setOpen(next)
        }}>
          <ChevronRight /><span>{file.old_path ? file.old_path+' → ' : ''}{path}</span>
          {file.kind==='created' && <small>新增</small>}{file.kind==='deleted' && <small>删除</small>}
          <Counts files={changes} />
        </button>
        {expanded && changes.map((item,i)=><div key={i}>
          {item.diff && <pre><code className="diff-code"><DiffLines text={item.diff}/></code></pre>}
          {item.truncated && <p className="subtle">部分差异未显示</p>}
          {!item.diff && !item.truncated && <p className="subtle">{item.kind==='renamed'?'文件已重命名':'空文件'}</p>}
        </div>)}
      </div>
    })}
  </section>
}
