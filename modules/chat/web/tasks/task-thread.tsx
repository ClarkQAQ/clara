import { usePageChange } from '../../../../web/src/shared/api/page-events'
import { t } from '../../../../web/src/shared/i18n'
import { useEffect, useLayoutEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { ChevronRight, Files } from 'lucide-react'
import { api } from '../../../../web/src/shared/api/api'
import { formatAccountTime } from '../../../../web/src/shared/lib/account-time'
import { CopyAction } from '../messages/message-action'
import { Markdown } from '../messages/content/markdown-view'
import { TimelineControls } from '../timeline/scroll/timeline-controls'
import { TurnProcess } from '../timeline/agent-timeline'
import { useChatScroll } from '../timeline/scroll/chat-scroll'
import { Dialog } from '../../../../web/src/shared/ui/dialog'
import { DiffLines } from '../messages/content/diff-code'
import { errorMessage } from '../../../../web/src/shared/errors/errors'
import { usePreferences } from '../../../../web/src/shared/preferences/preferences-context'
import { defaultEffortLabel } from '../composer/models/reasoning'
import { Mark, OpenTask } from './team-activity'
import { mergeTaskRows, readTask, taskRounds, type TaskChange, type TaskEntry, type TaskRow } from './task-transcript'
import './task-thread.css'

type Report = (error: unknown) => void
type Selection = {owner: string; id: string; index: number; name: string; recorded: boolean}
type Activity = {kind: string; text: string}
type Source = {session: string; active: boolean; report: Report}

function savedSelection(owner: string): Selection | undefined {
  const value = history.state?.claraTask
  return value?.owner===owner ? value : undefined
}

export function TaskThreadHost({session, active, report, events, children}: Source & {
  events: Activity[]; children: ReactNode
}) {
  const [selected,select] = useState(()=>savedSelection(session))
  const origin = useRef<{button: HTMLButtonElement; scroll: HTMLElement; position: number; top: number} | undefined>(undefined)
  useEffect(()=>{
    const pop = ()=>select(savedSelection(session))
    window.addEventListener('popstate',pop)
    return ()=>window.removeEventListener('popstate',pop)
  },[session])
  function open(item: TaskEntry, index: number, button: HTMLButtonElement) {
    const scroll = button.closest<HTMLElement>('.timeline')
    if (scroll) origin.current={button,scroll,position:scroll.scrollTop,top:button.getBoundingClientRect().top}
    const next = {owner:session,id:item.id,index,name:item.name,recorded:!!item.at}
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
    {selected && <TaskThread key={selected.id} selected={selected} session={session} report={report}
      active={running} fallback={records} close={()=>savedSelection(session) ? history.back() : select(undefined)} />}
  </OpenTask.Provider>
}

const noQuestions = new Set<bigint>()

function TaskThread({session,selected,active,fallback,report,close}: Source & {
  selected: Selection; fallback: TaskRow[]; close: ()=>void
}) {
  const {timezone}=usePreferences()
  const [rows,setRows]=useState<TaskRow[]>([])
  const [more,setMore]=useState(false)
  const [paging,setPaging]=useState(false)
  const [failure, setFailure] = useState<{ reason: unknown }>()
  const error = failure ? errorMessage(failure.reason) : ''
  const [retry,setRetry]=useState(0)
  const [loaded,setLoaded]=useState(false)
  const latest=useRef(0n)
  const older=useRef<AbortController | undefined>(undefined)
  const data=selected.recorded ? rows : fallback
  const rounds=useMemo(()=>taskRounds(data,selected.id,active),[data,selected.id,active])
  const {scroll,onScroll,followReveal,awayFromLatest,jumpToLatest,preservePagePosition}=useChatScroll(true,false,[rounds],undefined,!!data.length)
  const lastRecord = data.at(-1) ?? fallback.at(-1)
  const meta = lastRecord && readTask(lastRecord.text)
  const effort = meta?.reasoning_effort && defaultEffortLabel(meta.reasoning_effort)

  useEffect(()=>()=>older.current?.abort(),[])

  function getPage(before: bigint, after: bigint, signal: AbortSignal) {
    return api.getTaskHistory({id:session,taskId:selected.id,before,after},{signal})
  }

  const refresh = useRef<() => void>(undefined)
  usePageChange(`tasks:${selected.id}`, () => refresh.current?.(), selected.recorded)
  useEffect(() => {
    if (!selected.recorded) return
    const controller = new AbortController()
    let reading = false
    let pending = false
    async function load() {
      pending = true
      if (reading) return
      reading = true
      try {
        while (pending && !controller.signal.aborted) {
          pending = false
          const after = latest.current
          const page = await getPage(0n, after, controller.signal)
          if (controller.signal.aborted) return
          setLoaded(true)
          if (!after) setMore(page.more)
          latest.current = page.events.at(-1)?.sequence ?? after
          setRows(previous => mergeTaskRows(previous, page.events))
          setFailure(undefined)
          if (after && page.more) pending = true
        }
      } catch (reason) {
        if (!controller.signal.aborted) setFailure({ reason })
      } finally {
        reading = false
      }
    }
    refresh.current = load
    void load()
    return () => controller.abort()
  }, [session, selected.id, selected.recorded, retry])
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
  return <Dialog title={t('chat.task.thread', { name })} className="task-thread" hideTitle close={close} headerActions={<>
    <Mark index={selected.index} /><h2>{name}</h2>
    <small>{[meta?.model, effort].filter(Boolean).join(' · ')}</small>
  </>}>
    <div className="timeline-region">
      <div className="timeline" ref={scroll} onScroll={onScroll}>
        <div className="chat-content">
          {more && <div className="timeline-history-status"><button className="chip" disabled={paging} onClick={()=>void loadOlder()}>{paging?t('chat.composer.loading'):t('chat.context.earlier')}</button></div>}
          <div className="timeline-body">
            {error && <p className="error">{error} <button className="chip" onClick={()=>setRetry(v=>v+1)}>{t('common.retry')}</button></p>}
            {!error && !data.length && <p role="status" className="subtle centered">{loaded || !selected.recorded ? t('chat.task.noHistory') : t('chat.composer.loading')}</p>}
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
                        label={message.kind==='reply'?t('chat.task.sendMain'):message.kind==='sent'?t('chat.task.send', { name: message.from }):message.from==='/root'?t('chat.task.main'):message.from} />
                    ]))}
                    report={report} epoch={0} animateInitial={false} onReveal={followReveal} pendingQuestions={noQuestions}
                    renderFinal={(draft,reveals)=><>
                      {error && <p className="error">{error}</p>}
                      {final && <article className="message ordinary-message">
                        <div className="bubble"><Markdown text={draft ?? final} reveals={reveals} report={report} /></div>
                        {truncated && <small className="subtle">{t('chat.task.truncated')}</small>}
                        <div className="message-footer"><CopyAction text={final} label={t('chat.message.copyReply')} report={report} /></div>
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
    {truncated && <small className="subtle">{t('chat.task.truncated')}</small>}
    <div className="message-footer"><CopyAction text={text} label={t('chat.message.copy')} report={report} /></div>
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
    <header><Files /><div>{t('chat.task.edited', { count: grouped.size })}<Counts files={files} /></div>
      <button className="chip" aria-expanded={all} onClick={()=>setOpen(new Set(all?[]:grouped.keys()))}>{all?t('chat.task.collapse'):t('chat.task.view')}</button>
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
          {file.kind==='created' && <small>{t('chat.change.add')}</small>}{file.kind==='deleted' && <small>{t('common.delete')}</small>}
          <Counts files={changes} />
        </button>
        {expanded && changes.map((item,i)=><div key={i}>
          {item.diff && <pre><code className="diff-code"><DiffLines text={item.diff}/></code></pre>}
          {item.truncated && <p className="subtle">{t('chat.task.partial')}</p>}
          {!item.diff && !item.truncated && <p className="subtle">{item.kind==='renamed'?t('chat.task.renamed'):t('chat.task.empty')}</p>}
        </div>)}
      </div>
    })}
  </section>
}
