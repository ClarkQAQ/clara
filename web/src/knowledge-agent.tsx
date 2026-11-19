import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { ArrowUp, SlidersHorizontal, Sparkles, Square } from 'lucide-react'
import { Code, ConnectError } from '@connectrpc/connect'
import { api } from './api'
import { isActiveTurn } from './agent-timeline'
import { useErrorReporter } from './error-provider'
import { knowledgeApi, type PageKey } from './knowledge-api'
import Markdown from './markdown'
import { SidebarMenu } from './sidebar-menu'
import type { ChatMessage, Turn } from './rpc/clara/v1/conversations_pb'

export function PageAgent({page,writable,dirty,onRevoked,active,expanded,onActivate,onActivity,threadId}: {
  page: PageKey; writable: boolean; dirty: boolean; onRevoked: () => void
  active: boolean; expanded: boolean; onActivate: () => void; onActivity: () => void; threadId?: string
}) {
  const [conversation,setConversation] = useState('')
  const [messages,setMessages] = useState<ChatMessage[]>([])
  const [turn,setTurn] = useState<Turn>()
  const [draft,setDraft] = useState('')
  const [text,setText] = useState('')
  const [mutate,setMutate] = useState(false)
  const [loading,setLoading] = useState(true)
  const [failure,setFailure] = useState(false)
  const [sending,setSending] = useState(false)
  const [attempt,setAttempt] = useState(0)
  const [settings,setSettings] = useState<HTMLButtonElement>()
  const request = useRef('')
  const thread = useRef<HTMLDivElement>(null)
  const seenTurns = useRef<Set<string> | undefined>(undefined)
  const acceptedMessages = useRef(new Set<string>())
  const latestMessages = useRef<ChatMessage[]>([])
  const pendingActivity = useRef<Set<string> | undefined>(undefined)
  const report = useErrorReporter()
  const revoked = useRef(onRevoked)
  const activity = useRef(onActivity)
  revoked.current = onRevoked
  activity.current = onActivity
  useEffect(() => {
    if (!active) return
    const controller = new AbortController()
    const {signal} = controller
    function denied(reason: unknown) {
      if (![Code.NotFound,Code.Unauthenticated,Code.PermissionDenied].includes(ConnectError.from(reason).code)) return false
      if (!signal.aborted) revoked.current()
      return true
    }
    async function run() {
      let id: string
      try {
        const opened = await knowledgeApi.openPageChat(page,{signal})
        id = opened.conversationId
        if (!id) throw new Error('无法打开页面聊天')
        if (signal.aborted) return
        setConversation(id)
      } catch (reason) {
        if (!signal.aborted && !denied(reason)) {setFailure(true);setLoading(false)}
        return
      }
      while (!signal.aborted) {
        async function snapshot() {
          const result = await api.getTimeline({id},{signal})
          if (!signal.aborted) {
            const activeTurn = result.turns.findLast(isActiveTurn)
            const nextMessages = result.messages.filter(message => (message.role === 'assistant' || message.role === 'user') && message.text)
            latestMessages.current = nextMessages
            const known = seenTurns.current
            if (known) {
              for (const message of nextMessages) {
                if (message.turnId && acceptedMessages.current.delete(message.id)) known.add(message.turnId)
              }
              for (const turn of result.turns) {
                if (known.has(turn.id)) continue
                known.add(turn.id)
                if (pendingActivity.current) pendingActivity.current.add(turn.id)
                else activity.current()
              }
            } else seenTurns.current = new Set(result.turns.map(turn => turn.id))
            setMessages(nextMessages)
            setTurn(activeTurn)
            setDraft(result.process.filter(event => isActiveTurnFor(result.turns, event.turnId) && event.kind === 'text.delta')
              .map(event => event.text).join(''))
            setLoading(false)
            setFailure(false)
          }
          return result.cursor
        }
        try {
          let cursor = await snapshot()
          for await (const {event} of api.watchConversation({id,after:cursor},{signal})) {
            if (signal.aborted || !event || event.sequence <= cursor) continue
            cursor = event.sequence
            if (event.kind === 'text.delta') setDraft(value => value + event.text)
            else if (event.kind === 'model.start') setDraft('')
            else if (event.kind === 'state' || event.kind === 'message') {
              const newest = await snapshot()
              if (newest > cursor) cursor = newest
            }
          }
        } catch(reason) {
          if (signal.aborted || denied(reason)) return
          setFailure(true)
          setLoading(false)
        }
        if (!signal.aborted) await new Promise<void>(resolve => setTimeout(resolve,700))
      }
    }
    setLoading(true)
    setFailure(false)
    void run()
    return () => controller.abort()
  }, [active,page.spaceId,page.pageId,attempt])

  const latestMessage = messages.at(-1)?.id
  useLayoutEffect(() => {
    if (expanded && thread.current) thread.current.scrollTop = thread.current.scrollHeight
  },[expanded,latestMessage,draft])

  return <section className="wiki-agent" aria-label="页面 Agent">
    <div id={threadId} ref={thread} className="wiki-agent-thread" hidden={!expanded} aria-live={expanded ? 'polite' : 'off'}>
      {loading && <p className="subtle" role="status">正在打开页面聊天…</p>}
      {failure && <p className="subtle">页面聊天连接已断开 <button type="button" className="chip" onClick={() => setAttempt(value => value + 1)}>重连</button></p>}
      {!loading && !failure && !messages.length && <p className="subtle">可以请 Clara 总结、查阅或整理当前页面。</p>}
      {messages.map(message => <article key={message.id} data-role={message.role}>
        {message.role === 'assistant' ? <Markdown text={message.text} /> : <p>{message.text}</p>}
      </article>)}
      {draft && <article data-role="assistant"><Markdown text={draft} /></article>}
      {turn && !draft && <p className="subtle" role="status"><Sparkles />Clara 正在处理…</p>}
    </div>
    <form className="wiki-agent-form" onSubmit={async event => {
      event.preventDefault()
      if (!conversation || loading || sending || pendingActivity.current || turn || !text.trim() || dirty) return
      setSending(true)
      const observed = new Set<string>()
      pendingActivity.current = observed
      activity.current()
      let acceptedTurn = ''
      request.current ||= crypto.randomUUID()
      try {
        const result = await api.sendMessage({id:conversation,text:text.trim(),requestId:request.current,knowledgeEdit:writable && mutate,
          knowledgeReferences:[page]})
        acceptedTurn = result.turnId || latestMessages.current.find(message => message.id === result.messageId)?.turnId || ''
        if (acceptedTurn) seenTurns.current?.add(acceptedTurn)
        else if (result.messageId) acceptedMessages.current.add(result.messageId)
        request.current = ''
        setText('')
        setMutate(false)
      } catch(reason) {report(reason)} finally {
        pendingActivity.current = undefined
        for (const id of observed) if (id !== acceptedTurn) activity.current()
        setSending(false)
      }
    }}>
      <div className="wiki-agent-input-row">
        <textarea rows={1} aria-label="给页面 Agent 发消息" placeholder="处理此页面…" value={text}
          disabled={sending} onFocus={() => {if (!active) onActivate()}} onChange={event => {setText(event.target.value);request.current=''}}
          onKeyDown={event => {
            if (event.key === 'Enter' && !event.shiftKey && !event.nativeEvent.isComposing) {
              event.preventDefault()
              event.currentTarget.form?.requestSubmit()
            }
          }} />
        {writable && <button type="button" className="icon wiki-agent-settings" aria-label="页面 Agent 设置" title="页面 Agent 设置"
          aria-haspopup="menu" aria-expanded={!!settings} onClick={event => setSettings(settings ? undefined : event.currentTarget)}><SlidersHorizontal /></button>}
        {turn ? <button className="chip" aria-label="停止回复" type="button" onClick={() => {
          void api.stopTurn({id:conversation,turnId:turn.id}).catch(report)
        }}><Square /></button> : <button className="primary" aria-label="发送页面消息" disabled={!conversation || loading || sending || !text.trim() || dirty}><ArrowUp /></button>}
      </div>
      {writable && mutate && <small className="wiki-agent-permission" role="status">本次允许 Clara 更新此页</small>}
      {dirty && <small className="subtle">正在同步页面内容</small>}
      {!expanded && failure && <small className="subtle" role="status">页面聊天连接已断开 <button type="button" className="chip" onClick={() => setAttempt(value => value + 1)}>重连</button></small>}
    </form>
    {settings && <SidebarMenu anchor={settings} label="页面 Agent 设置" close={() => setSettings(undefined)} items={[
      {id:'edit',label:'允许 Clara 更新此页',checked:mutate,checkbox:true,disabled:sending || !!turn || !writable,action:() => {
        setMutate(!mutate)
        request.current=''
        setSettings(undefined)
        settings.focus({preventScroll:true})
      }},
    ]} />}
  </section>
}

function isActiveTurnFor(turns: Turn[], id: string) {
  return turns.some(turn => turn.id === id && isActiveTurn(turn))
}
