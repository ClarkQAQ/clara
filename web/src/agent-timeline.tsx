import { lazy, Suspense, useEffect, useRef, useState, type ReactNode } from 'react'
import { ArrowRight, BookOpen, ChevronRight, Clock, Copy, GitBranch, Globe, HelpCircle, MoreHorizontal, Pencil, Reply, Search, Terminal, ThumbsDown, Volume2, Wrench, X } from 'lucide-react'
import { api } from './api'
import { TurnMode, type ChatMessage, type Event, type GetToolCallDetailsResponse, type Turn } from './rpc/clara/v1/conversations_pb'

type Report = (error: unknown) => void

const MarkdownView = lazy(() => import('./markdown'))
export function Markdown({ text }: {text: string}) {
  return <Suspense fallback={<p>{text}</p>}><MarkdownView text={text} /></Suspense>
}

export function isActiveTurn(turn: Turn) {
  return turn.state === 'queued' || turn.state === 'running'
}

const toolCategories = {
  read: {icon: BookOpen, label: '读取了文件', item: '已读取'},
  search: {icon: Search, label: '搜索了内容', item: '已搜索'},
  web: {icon: Globe, label: '搜索了网页', item: '已访问网页'},
  shell: {icon: Terminal, label: '运行了命令', item: '已运行'},
  tool: {icon: Wrench, label: '调用了工具', item: '已调用'},
} as const
type Category = keyof typeof toolCategories

function toolCategory(event: Event): Category {
  const name = event.tool?.category
  return name && Object.hasOwn(toolCategories, name) ? name as Category : 'tool'
}

type ProcessItem =
  | {kind: 'tools'; events: Event[]}
  | {kind: 'question'; event: Event; answer?: Event}
  | {kind: 'activity'; event: Event}

function processItems(events: Event[], finalText?: string) {
  const ordered: Event[] = []
  const results = new Map<bigint, Event>()
  let stepStart = 0
  let liveText = ''
  for (const event of events) {
    switch (event.kind) {
      case 'text.delta':
        liveText += event.text
        break
      case 'step':
        liveText = ''
        stepStart = ordered.length
        break
      case 'step.text':
        // Older turns recorded progress at the end of the step.
        ordered.splice(stepStart, 0, event)
        liveText = ''
        break
      case 'progress':
      case 'resume':
        liveText = ''
        ordered.push(event)
        break
      case 'tool.result':
        if (event.tool) results.set(event.tool.callSequence, event)
        break
      case 'tool':
      case 'tool.call':
      case 'question':
      case 'question.answered':
      case 'task':
      case 'plan':
        ordered.push(event)
        break
    }
  }
  const items: ProcessItem[] = []
  let question: Extract<ProcessItem, {kind: 'question'}> | undefined
  const repeatedFinal = finalText ? ordered.findLast(event => (event.kind === 'step.text' || event.kind === 'progress') && event.text === finalText) : undefined
  for (const event of ordered) {
    if (event === repeatedFinal) continue
    if (event.kind === 'question') {
      question = {kind: 'question', event}
      items.push(question)
    } else if (event.kind === 'question.answered') {
      if (question) question.answer = event
      question = undefined
    } else if (event.kind === 'tool' || event.kind === 'tool.call') {
      const last = items.at(-1)
      if (last?.kind === 'tools') last.events.push(event)
      else items.push({kind: 'tools', events: [event]})
    } else {
      items.push({kind: 'activity', event})
    }
  }
  return {items, question, results, liveText}
}

function elapsedTime(milliseconds: number) {
  const seconds = Math.max(0, Math.floor(milliseconds / 1000))
  const hours = Math.floor(seconds / 3600)
  const minutes = Math.floor(seconds / 60) % 60
  return [hours ? `${hours} 小时` : '', minutes ? `${minutes} 分钟` : '', `${seconds % 60} 秒`].filter(Boolean).join(' ')
}

function TurnTime({ turn, expanded, toggle }: {turn: Turn; expanded?: boolean; toggle?: () => void}) {
  const [now, setNow] = useState(Date.now)
  const ticking = turn.state === 'running' && !!turn.startedAt
  useEffect(() => {
    if (!ticking) return
    setNow(Date.now())
    const timer = window.setInterval(() => setNow(Date.now()), 1000)
    return () => window.clearInterval(timer)
  }, [ticking])
  const duration = turn.startedAt && (turn.finishedAt || ticking)
    ? '用时 ' + elapsedTime(Number(turn.finishedAt || now) - Number(turn.startedAt))
    : ''
  const status = turn.state === 'queued' ? '已加入队列'
    : turn.state === 'running' ? '正在处理'
    : turn.state === 'stopped' ? '已停止'
    : turn.state === 'failed' ? '执行失败'
    : turn.state === 'interrupted' ? '执行中断' : ''
  const label = duration ? (status && !ticking ? duration + ' · ' + status : duration) : status
  if (!label && !toggle) return null
  return <div className="turn-time">
    {toggle ? <button type="button" onClick={toggle} aria-expanded={expanded}>
      {label || '执行详情'}<ChevronRight className="disclosure-chevron" />
    </button> : <span>{label}</span>}
  </div>
}

export function TurnProcess({ turn, events, finalText, conversation, notices, report }: {
  turn: Turn; events: Event[]; finalText?: string; conversation: string; notices?: ReactNode; report: Report
}) {
  const active = isActiveTurn(turn)
  const planning = turn.mode === TurnMode.PLAN
  const [override, setOverride] = useState<{active: boolean; open: boolean}>()
  const open = planning || (override?.active === active ? override.open : active)
  const {items, question, results, liveText} = processItems(events, finalText)
  const pending = active ? question : undefined
  const hasDetails = items.some(item => item !== pending) || (active && !!liveText)
  const pendingCard = pending && <QuestionCard key={String(pending.event.sequence)} event={pending.event} conversation={conversation} report={report} />
  return <section className="agent-turn" aria-label={planning ? '计划过程' : '执行过程'}>
    {(!planning || active) && <TurnTime turn={turn} expanded={open}
      toggle={!planning && hasDetails ? () => setOverride({active, open: !open}) : undefined} />}
    {open && <div className="turn-process">
      {items.map(item => {
        if (item.kind === 'tools') {
          return <ToolGroup key={String(item.events[0].sequence)} events={item.events} results={results} conversation={conversation} active={active} report={report} />
        }
        const key = String(item.event.sequence)
        if (item.kind === 'question') return item === pending ? pendingCard : <AnsweredQuestion key={key} event={item.event} answer={item.answer} />
        if (item.event.kind === 'progress' || item.event.kind === 'step.text') {
          return <div className="turn-progress" key={key}><Markdown text={item.event.text} /></div>
        }
        return <div className="turn-activity" key={key}><Clock />{item.event.kind === 'plan' ? '更新执行清单' : item.event.text}</div>
      })}
      {active && liveText && <div className="turn-progress"><Markdown text={liveText} /></div>}
    </div>}
    {!open && pendingCard}
    {notices}
    {planning && !active && <TurnTime turn={turn} />}
  </section>
}

function ToolGroup({ events, results, conversation, active, report }: {
  events: Event[]; results: Map<bigint, Event>; conversation: string; active: boolean; report: Report
}) {
  const categories = [...new Set(events.map(toolCategory))]
  const Icon = toolCategories[categories[0]].icon
  return <details className="tool-group">
    <summary><Icon /><span>{categories.map(category => toolCategories[category].label).join('、')}</span><ChevronRight className="disclosure-chevron" /></summary>
    <div className="tool-rows" tabIndex={0} aria-label="工具调用列表">
      {events.map(event => <ToolRow key={String(event.sequence)} event={event} result={results.get(event.sequence)} conversation={conversation} active={active} report={report} />)}
    </div>
  </details>
}

function ToolRow({ event, result, conversation, active, report }: {
  event: Event; result?: Event; conversation: string; active: boolean; report: Report
}) {
  const [open, setOpen] = useState(false)
  const [details, setDetails] = useState<GetToolCallDetailsResponse>()
  const [failed, setFailed] = useState(false)
  const [retry, setRetry] = useState(0)
  const {icon: Icon, item} = toolCategories[toolCategory(event)]
  const sequence = event.tool?.callSequence
  const status = result?.tool?.status || event.tool?.status
  const label = event.tool?.label || event.tool?.name || event.text
  useEffect(() => {
    if (!open || !sequence) return
    const controller = new AbortController()
    setFailed(false)
    void api.getToolCallDetails({id: conversation, callSequence: sequence}, {signal: controller.signal})
      .then(value => {if (!controller.signal.aborted) setDetails(value)})
      .catch(reason => {
        if (!controller.signal.aborted) {
          setFailed(true)
          report(reason)
        }
      })
    return () => controller.abort()
  }, [open, sequence, result?.sequence, conversation, retry])
  if (!sequence) return <div className="tool-row"><Icon /><span title={label}>{label}</span></div>
  return <div>
    <button type="button" className="tool-row" aria-expanded={open} onClick={() => setOpen(!open)}>
      <Icon /><span title={label}>{item} {label}</span>
      {status === 'failed' && <small>失败</small>}
      {status === 'running' && <small>{active ? '进行中' : '结果未记录'}</small>}
      <ChevronRight className="disclosure-chevron" />
    </button>
    {open && <div className="tool-detail">
      <strong>{event.tool?.category === 'shell' ? 'Shell' : event.tool?.name}</strong>
      {failed ? <button type="button" className="chip" onClick={() => setRetry(retry + 1)}>重新加载详情</button> :
        details ? <>
          {details.input && <pre aria-label="工具参数">{prettyInput(details.input, event.tool?.category === 'shell')}{details.inputTruncated && '\n… 参数已截断'}</pre>}
          {details.output && <pre aria-label="工具输出">{details.output}{details.outputTruncated && '\n… 输出已截断'}</pre>}
          {!details.output && <small>{details.status === 'running' && active ? '正在等待输出…' : '暂无输出'}</small>}
        </> : <small role="status">正在加载详情…</small>}
    </div>}
  </div>
}

function prettyInput(input: string, shell: boolean) {
  try {
    const value = JSON.parse(input)
    if (shell && typeof value?.cmd === 'string') {
      const workdir = value.workdir ? '工作目录 ' + value.workdir + '\n' : ''
      return workdir + '$ ' + value.cmd
    }
    return JSON.stringify(value, null, 2)
  } catch {
    return input
  }
}

type Question = {id: string; text: string; options?: string[]}

function readQuestions(event: Event): Question[] {
  try {
    const questions = JSON.parse(event.text)
    return Array.isArray(questions) ? questions : []
  } catch {
    return []
  }
}

export function QuestionCard({ event, conversation, report }: {event: Event; conversation: string; report: Report}) {
  const [submitted, setSubmitted] = useState(false)
  const questions = readQuestions(event)
  if (!questions.length) return null
  return <form className="question" onSubmit={submission => {
    submission.preventDefault()
    const data = new FormData(submission.currentTarget)
    const answers = Object.fromEntries(questions.map(question => [question.id, String(data.get(question.id) ?? '')]))
    setSubmitted(true)
    void api.answerQuestion({id: conversation, turnId: event.turnId, questionSequence: event.sequence, answers})
      .catch(reason => {report(reason); setSubmitted(false)})
  }}><strong>需要你的回答</strong>
    {questions.map(question => <label key={question.id}>{question.text}
      {question.options?.length ? <select name={question.id} required>{question.options.map(option => <option key={option}>{option}</option>)}</select> :
        <input name={question.id} required maxLength={4096} />}
    </label>)}
    <button className="chip" disabled={submitted}>提交回答</button>
  </form>
}

function AnsweredQuestion({ event, answer }: {event: Event; answer?: Event}) {
  const questions = readQuestions(event)
  let answers: Record<string, string> = {}
  if (answer) {
    try { answers = JSON.parse(answer.text) ?? {} } catch { /* Keep the question visible. */ }
  }
  return <details className="tool-group answered-question">
    <summary><HelpCircle /><span>已询问 {questions.length} 个问题</span><ChevronRight className="disclosure-chevron" /></summary>
    <dl>{questions.map(question => <div key={question.id}>
      <dt>{question.text}</dt><dd>{answers[question.id] || '未回答'}</dd>
    </div>)}</dl>
  </details>
}

export function Action({ label, children, ...props }: React.ButtonHTMLAttributes<HTMLButtonElement> & {label: string}) {
  return <button type="button" className="icon" aria-label={label} title={label} {...props}>{children}</button>
}

export function CopyAction({ text, label, report }: {text: string; label: string; report: Report}) {
  const [copied, setCopied] = useState(false)
  useEffect(() => {
    if (!copied) return
    const timer = window.setTimeout(() => setCopied(false), 1400)
    return () => window.clearTimeout(timer)
  }, [copied])
  return <Action label={copied ? '已复制' : label} onClick={() => {
    if (!navigator.clipboard) {
      report(new Error('当前页面无法访问剪贴板'))
      return
    }
    void navigator.clipboard.writeText(text).then(() => setCopied(true)).catch(report)
  }}><Copy /></Action>
}

export function DislikeAction({ disliked, disabled, toggle }: {disliked: boolean; disabled: boolean; toggle: () => void}) {
  return <Action label={disliked ? '撤销点踩' : '点踩'} aria-pressed={disliked} disabled={disabled} onClick={toggle}><ThumbsDown /></Action>
}

export function MessageActions({ message, report, reply, branch, speak, speaking, disliked, feedbackBusy, toggleFeedback }: {
  message: ChatMessage; report: Report; reply: () => void; branch?: () => void; speak?: () => void; speaking: boolean;
  disliked: boolean; feedbackBusy: boolean; toggleFeedback: () => void
}) {
  const [menu, setMenu] = useState(false)
  const anchor = useRef<HTMLDivElement>(null)
  const trigger = useRef<HTMLButtonElement>(null)
  useEffect(() => {
    if (!menu) return
    const outside = (event: PointerEvent) => {
      if (!anchor.current?.contains(event.target as Node)) setMenu(false)
    }
    const escape = (event: KeyboardEvent) => {
      if (event.key === 'Escape') {
        setMenu(false)
        trigger.current?.focus()
      }
    }
    document.addEventListener('pointerdown', outside)
    document.addEventListener('keydown', escape)
    return () => {
      document.removeEventListener('pointerdown', outside)
      document.removeEventListener('keydown', escape)
    }
  }, [menu])
  const sent = new Date(Number(message.createdAt))
  const time = <time dateTime={sent.toISOString()}>{sent.toLocaleTimeString('zh-CN', {hour: '2-digit', minute: '2-digit', hour12: false})}</time>
  const mine = message.role === 'user'
  const assistant = message.role === 'assistant'
  const text = message.proposal ? [message.proposal.before, message.proposal.markdown, message.proposal.after].filter(Boolean).join('\n\n') : message.text
  return <div className="message-footer">
    {mine && time}
    {text && message.role !== 'attachment' && <CopyAction text={text} label="复制消息" report={report} />}
    {assistant && !message.proposal && <DislikeAction disliked={disliked} disabled={feedbackBusy} toggle={toggleFeedback} />}
    {assistant && speak && <Action label="朗读" disabled={speaking} onClick={speak}><Volume2 /></Action>}
    <div ref={anchor} className="message-menu-anchor" onBlur={event => {
      if (!event.currentTarget.contains(event.relatedTarget as Node | null)) setMenu(false)
    }}>
      <button ref={trigger} type="button" className="icon" aria-label="消息更多操作" title="更多" aria-expanded={menu} onClick={() => setMenu(!menu)}><MoreHorizontal /></button>
      {menu && <div className="message-menu">
        <button type="button" className="nav-row" onClick={() => {setMenu(false); reply()}}><Reply />引用回复</button>
        {branch && <button type="button" className="nav-row" onClick={() => {setMenu(false); branch()}}><GitBranch />分支到新聊天</button>}
      </div>}
    </div>
    {!mine && time}
  </div>
}

export function PlanPrompt({ busy, approve, revise, dismiss }: {busy: boolean; approve: () => void; revise: () => void; dismiss: () => void}) {
  return <section className="plan-prompt" aria-label="实施此计划？">
    <header><strong>实施此计划？</strong><Action label="关闭计划提示" disabled={busy} onClick={dismiss}><X /></Action></header>
    <button type="button" className="plan-approve" onClick={approve} disabled={busy}><span aria-hidden="true">●</span>{busy ? '正在确认…' : '是，实施此计划'}<ArrowRight /></button>
    <div className="plan-prompt-actions">
      <button type="button" onClick={revise} disabled={busy}><Pencil />告诉我怎么改</button>
      <button type="button" className="chip" onClick={dismiss} disabled={busy}>跳过</button>
    </div>
  </section>
}
