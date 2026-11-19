import { useEffect, useRef, useState } from 'react'
import { ArrowUp, Sparkles, Square } from 'lucide-react'
import { Code, ConnectError } from '@connectrpc/connect'
import { api } from './api'
import { isActiveTurn } from './agent-timeline'
import { useErrorReporter } from './error-provider'
import { knowledgeApi, type PageKey } from './knowledge-api'
import Markdown from './markdown'
import type { ChatMessage, Turn } from './rpc/clara/v1/conversations_pb'

export function PageAgent({page,writable,dirty,onRevoked}: {page:PageKey; writable:boolean; dirty:boolean; onRevoked:() => void}) {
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
  const request = useRef('')
  const end = useRef<HTMLDivElement>(null)
  const report = useErrorReporter()
  const revoked = useRef(onRevoked)
  revoked.current = onRevoked
  useEffect(() => {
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
            setMessages(result.messages.filter(message => (message.role === 'assistant' || message.role === 'user') && message.text))
            setTurn(result.turns.findLast(isActiveTurn))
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
  }, [page.spaceId,page.pageId,attempt])

  useEffect(() => {end.current?.scrollIntoView({block:'nearest'})},[messages.length,draft])

  return <section className="wiki-agent" aria-label="页面 Agent">
    <div className="wiki-agent-thread" aria-live="polite">
      {loading && <p className="subtle" role="status">正在打开页面聊天…</p>}
      {failure && <p className="subtle">页面聊天连接已断开 <button type="button" className="chip" onClick={() => setAttempt(value => value + 1)}>重连</button></p>}
      {!loading && !failure && !messages.length && <p className="subtle">可以请 Clara 总结、查阅或整理当前页面。</p>}
      {messages.map(message => <article key={message.id} data-role={message.role}>
        {message.role === 'assistant' ? <Markdown text={message.text} /> : <p>{message.text}</p>}
      </article>)}
      {draft && <article data-role="assistant"><Markdown text={draft} /></article>}
      {turn && !draft && <p className="subtle" role="status"><Sparkles />Clara 正在处理…</p>}
      <div ref={end} />
    </div>
    <form className="wiki-agent-form" onSubmit={async event => {
      event.preventDefault()
      if (!conversation || loading || sending || turn || !text.trim() || dirty) return
      setSending(true)
      request.current ||= crypto.randomUUID()
      try {
        await api.sendMessage({id:conversation,text:text.trim(),requestId:request.current,knowledgeEdit:writable && mutate,
          knowledgeReferences:[page]})
        request.current = ''
        setText('')
        setMutate(false)
      } catch(reason) {report(reason)} finally {setSending(false)}
    }}>
      <textarea rows={3} aria-label="给页面 Agent 发消息" placeholder="询问 Clara 或描述要处理的内容…" value={text}
        disabled={sending} onChange={event => {setText(event.target.value);request.current=''}} />
      <div>
        {writable && <label><input type="checkbox" checked={mutate} disabled={sending || !!turn}
          onChange={event => {setMutate(event.target.checked);request.current=''}} />允许 Clara 更新此页</label>}
        {turn ? <button className="chip" aria-label="停止回复" type="button" onClick={() => {
          void api.stopTurn({id:conversation,turnId:turn.id}).catch(report)
        }}><Square /></button> : <button className="primary" aria-label="发送页面消息" disabled={!conversation || loading || sending || !text.trim() || dirty}><ArrowUp /></button>}
      </div>
      {dirty && <small className="subtle">正在同步页面内容</small>}
    </form>
  </section>
}

function isActiveTurnFor(turns: Turn[], id: string) {
  return turns.some(turn => turn.id === id && isActiveTurn(turn))
}
