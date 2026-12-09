import { lazy, Suspense, useEffect, useId, useLayoutEffect, useRef, useState, type ReactNode, type RefObject } from 'react'
import { ArrowRight, Brain, FaceSlightlySmilingPlus, ListEnd, Wrench } from 'lucide-react'
import { DisplayError } from './errors'
import { api } from './api'
import { accountInstant } from './account-time'
import { isActiveContextOperation, isActiveTurn, modelPartialReply, modelRetryLabels } from './agent-execution'
import type { TurnFile } from './agent-turn-files'
import { TooltipButton } from './tooltip'
import { useReplyPlayback, type ReplyReveal } from './reply-playback'
import { usePreferences } from './preferences'
import { ToolOutput } from './diff-code'
import { DownloadFileButton } from './file-preview'
import { ClaraReactionPicker, type ClaraReactionProps } from './clara-reactions'
import { MessageSpeechButton, type MessageSpeechAction } from './message-speech-button'
import { QuestionHistory } from './agent-questions'
import { isQuestionEvent, readQuestionResolution } from './question-events'
import {
  BookOpenIcon, BranchIcon, CheckIcon, ChevronRightIcon, ClockIcon, CopyIcon, DotsIcon, EditIcon,
  GlobeIcon, RegenerateIcon, ReplyIcon, SearchIcon, TerminalIcon, ThumbDownFilledIcon,
  ThumbDownIcon, ThumbUpFilledIcon, ThumbUpIcon,
} from './openai-icons'
import { MessageFeedback, TurnMode, type ChatMessage, type ContextOperation, type Event, type GetToolCallDetailsResponse, type Turn } from './rpc/cloud/v1/conversations_pb'

type Report = (error: unknown) => void

const MarkdownView = lazy(() => import('./markdown'))
export function Markdown({ text, ...props }: React.ComponentProps<typeof MarkdownView>) {
  return <Suspense fallback={<p>{text}</p>}><MarkdownView text={text} {...props} /></Suspense>
}

const toolCategories = {
  read: {icon: BookOpenIcon, label: '读取了文件', item: '已读取'},
  search: {icon: SearchIcon, label: '搜索了内容', item: '已搜索'},
  web: {icon: GlobeIcon, label: '搜索了网页', item: '已访问网页'},
  shell: {icon: TerminalIcon, label: '运行了命令', item: '已运行'},
  tool: {icon: Wrench, label: '调用了工具', item: '已调用'},
} as const
type Category = keyof typeof toolCategories

function toolCategory(event: Event): Category {
  const name = event.tool?.category
  return name && Object.hasOwn(toolCategories, name) ? name as Category : 'tool'
}

type ReasoningItem = {kind: 'reasoning'; step: bigint; text: string; streaming: boolean; revision?: number}

type ProcessItem =
  | {kind: 'tools'; events: Event[]}
  | {kind: 'question'; event: Event; resolution?: ReturnType<typeof readQuestionResolution>}
  | {kind: 'activity'; event: Event}
  | ReasoningItem

function processItems(events: Event[], active: boolean, finalText?: string) {
  const ordered: Event[] = []
  const results = new Map<bigint, Event>()
  const reasoningSteps = new Map<bigint, bigint>()
  let preview: ReasoningItem | undefined
  let stepStart = 0
  let modelStep = 0n
  let waiting = true
  let liveText = ''
  for (const event of events) {
    switch (event.kind) {
      case 'text.delta':
        liveText += event.text
        break
      case 'model.start':
        modelStep = event.sequence
        preview = undefined
        stepStart = ordered.length
        liveText = ''
        waiting = true
        break
      case 'model.end':
        preview = undefined
        waiting = false
        break
      case 'step':
        if (event.text !== 'final') liveText = ''
        waiting = false
        stepStart = ordered.length
        break
      case 'step.text':
        // Older turns recorded progress at the end of the step.
        ordered.splice(stepStart, 0, event)
        liveText = ''
        break
      case 'progress':
      case 'resume':
        preview = undefined
        liveText = ''
        waiting = event.kind === 'resume'
        ordered.push(event)
        break
      case 'tool.result':
        if (event.tool) results.set(event.tool.callSequence, event)
        break
      case 'reasoning.preview':
        if (active) {
          try {
            const value = JSON.parse(event.text)
            if (typeof value?.text === 'string' && value.text) {
              preview = {kind: 'reasoning', step: modelStep || event.sequence, text: value.text, streaming: value.active === true, revision: Number.isSafeInteger(value.revision) ? value.revision : 0}
            }
          } catch { /* Ignore incomplete previews. */ }
        }
        break
      case 'reasoning.text':
      case 'reasoning.summary':
        preview = undefined
        reasoningSteps.set(event.sequence, modelStep || event.sequence)
        waiting = false
        ordered.push(event)
        break
      case 'tool':
      case 'tool.call':
      case 'question':
      case 'question.async':
      case 'question.answered':
      case 'question.canceled':
      case 'task':
      case 'plan':
        waiting = false
        ordered.push(event)
        break
    }
  }
  const items: ProcessItem[] = []
  const questions = new Map<bigint, Extract<ProcessItem, {kind: 'question'}>>()
  let legacyQuestion: Extract<ProcessItem, {kind: 'question'}> | undefined
  const repeatedFinal = finalText ? ordered.findLast(event => (event.kind === 'step.text' || event.kind === 'progress') && event.text === finalText) : undefined
  for (const event of ordered) {
    if (event === repeatedFinal) continue
    if (isQuestionEvent(event)) {
      const item = {kind: 'question', event} as const
      questions.set(event.sequence, item)
      if (event.kind === 'question') legacyQuestion = item
      items.push(item)
      continue
    }
    const resolution = readQuestionResolution(event)
    if (resolution) {
      const item = resolution.sequence === undefined ? legacyQuestion : questions.get(resolution.sequence)
      if (item) item.resolution = resolution
      if (item === legacyQuestion) legacyQuestion = undefined
      continue
    }
    if (event.kind === 'tool' || event.kind === 'tool.call') {
      const last = items.at(-1)
      if (last?.kind === 'tools') last.events.push(event)
      else items.push({kind: 'tools', events: [event]})
    } else if (event.kind === 'reasoning.summary' || event.kind === 'reasoning.text') {
      items.push({kind: 'reasoning', step: reasoningSteps.get(event.sequence) ?? event.sequence, text: event.text, streaming: false})
    } else {
      items.push({kind: 'activity', event})
    }
  }
  if (preview) items.push({...preview, streaming: preview.streaming && !liveText})
  return {items, results, liveText, waiting, modelStep}
}

function elapsedTime(milliseconds: number) {
  const seconds = Math.max(0, Math.floor(milliseconds / 1000))
  const hours = Math.floor(seconds / 3600)
  const minutes = Math.floor(seconds / 60) % 60
  return [hours ? `${hours} 小时` : '', minutes ? `${minutes} 分钟` : '', `${seconds % 60} 秒`].filter(Boolean).join(' ')
}

function useElapsedTime(startedAt: bigint, finishedAt: bigint, running: boolean) {
  const [now, setNow] = useState(Date.now)
  const ticking = running && !!startedAt
  useEffect(() => {
    if (!ticking) return
    setNow(Date.now())
    const timer = window.setInterval(() => setNow(Date.now()), 1000)
    return () => window.clearInterval(timer)
  }, [ticking])
  return startedAt && (finishedAt || ticking)
    ? elapsedTime(Number(finishedAt || now) - Number(startedAt))
    : ''
}

function TurnTime({ turn, expanded, toggle, waitingForQuestion }: {turn: Turn; expanded?: boolean; toggle?: () => void; waitingForQuestion?: boolean}) {
  const elapsed = useElapsedTime(turn.startedAt, turn.finishedAt, (turn.state === 'running' && !waitingForQuestion) || turn.state === 'stopping')
  const duration = elapsed && '用时 ' + elapsed
  const status = turn.state === 'queued' ? '已加入队列'
    : turn.state === 'running' ? waitingForQuestion ? '等待回答' : '正在处理'
    : turn.state === 'stopping' ? '正在停止'
    : turn.state === 'stopped' ? '已停止'
    : turn.state === 'failed' ? turn.continueSequence ? '执行中断' : '执行失败'
    : turn.state === 'interrupted' ? '执行中断' : ''
  const label = duration ? (status && turn.state !== 'running' ? duration + ' · ' + status : duration) : status
  if (!label && !toggle) return null
  return <div className="turn-time">
    {toggle ? <button type="button" onClick={toggle} aria-expanded={expanded}>
      {label || '执行详情'}<ChevronRightIcon className="disclosure-chevron" />
    </button> : <span>{label}</span>}
  </div>
}

export function ContextOperationStatus({operation, retry}: {operation: Pick<ContextOperation, 'action' | 'state' | 'startedAt' | 'finishedAt'>; retry?: string}) {
  const active = isActiveContextOperation(operation)
  const folding = operation.action === 'fold'
  const action = folding ? '折叠' : '压缩'
  const elapsed = useElapsedTime(operation.startedAt, operation.finishedAt, active)
  const status = operation.state === 'running' ? '正在' + action + '上下文' + (folding ? '' : ' · 可能需要几分钟')
    : operation.state === 'stopping' ? '正在停止' + action + '上下文'
    : operation.state === 'completed' ? '上下文已' + action
    : operation.state === 'stopped' ? '已停止' + action + '上下文'
    : operation.state === 'interrupted' ? action + '上下文已中断'
    : action + '上下文失败'
  return <section className="agent-turn context-operation" data-action={operation.action} data-state={operation.state} aria-label={action + '上下文'}>
    {active && elapsed && <div className="turn-time">已处理 {elapsed}</div>}
    <div className="turn-process"><div className="turn-activity" role="status"><ListEnd aria-hidden="true" />
      {operation.state === 'running' && retry ? `${action}上下文 · ${retry}` : status}</div></div>
  </section>
}

function useFoldContent(open: boolean) {
  const {reducedMotion} = usePreferences()
  const [retained, setRetained] = useState(open)
  useLayoutEffect(() => {
    if (open || reducedMotion) {
      setRetained(open)
      return
    }
    if (!retained) return
    const timer = window.setTimeout(() => setRetained(false), 190)
    return () => window.clearTimeout(timer)
  }, [open, reducedMotion, retained])
  return open || (retained && !reducedMotion)
}

function FoldContent({open, children}: {open: boolean; children: ReactNode}) {
  const show = useFoldContent(open)
  return <div className="timeline-fold" data-open={open} inert={!open}>
    <div className="timeline-fold-clip">{show && children}</div>
  </div>
}

export function ModelPartialReply({turn, events, files, report}: {turn: Turn; events: Event[]; files?: TurnFile[]; report: Report}) {
  const text = turn.state === 'failed' ? modelPartialReply(events) : undefined
  return text && <div className="turn-progress turn-partial" role="group" aria-label="未完成的回复"><Markdown text={text} files={files} report={report} /></div>
}

export function TaskRetryStatus({events}: {events: Event[]}) {
  return [...modelRetryLabels(events, 'task')].map(([task, label]) =>
    <p key={task} className="turn-retry-status" role="status">{task} · {label}</p>)
}

export function TurnProcess({ turn, events, finalText, renderFinal, structured, conversation, notices, report, epoch, animateInitial, onReveal, contextOperationRunning, pendingQuestions, files, outputs, action }: {
  turn: Turn; events: Event[]; finalText?: string; renderFinal?: (draft?: string, reveals?: ReplyReveal[]) => ReactNode; structured?: boolean
  conversation: string; notices?: ReactNode; report: Report; epoch: number; animateInitial: boolean; onReveal: () => void; contextOperationRunning?: boolean
  pendingQuestions: Set<bigint>; files?: TurnFile[]; outputs?: ReactNode; action?: ReactNode
}) {
  const active = isActiveTurn(turn)
  const planning = turn.mode === TurnMode.PLAN
  const [override, setOverride] = useState<{active: boolean; open: boolean}>()
  if (override && override.active !== active) setOverride(undefined)
  const open = override?.active === active ? override.open : active
  const {items, results, liveText, waiting, modelStep} = processItems(events, active, finalText)
  const lastResume = events.findLast(event => event.kind === 'resume')?.sequence ?? 0n
  const hasDetails = items.length > 0 || (active && !!liveText)
  const waitingForQuestion = turn.state === 'running' && items.some(item => item.kind === 'question' && item.event.kind === 'question' && pendingQuestions.has(item.event.sequence))
  const target = active ? liveText : finalText ?? ''
  const playbackEnabled = active || (turn.state === 'completed' && !!renderFinal && !structured)
  const {text: shown, reveals} = useReplyPlayback(target, modelStep, epoch, playbackEnabled, animateInitial, !active)
  const showingFinalDraft = !active && playbackEnabled && shown !== target
  const hasReasoning = items.some(item => item.kind === 'reasoning' && item.step === modelStep)
  const retry = turn.state === 'running' ? modelRetryLabels(events, 'main').get('') : undefined
  const thinking = turn.state === 'running' && !retry && !contextOperationRunning && !waitingForQuestion && !hasReasoning && !shown && (waiting || !!liveText)
  const wasPlaying = useRef(false)
  useLayoutEffect(() => {
    if (active || showingFinalDraft || wasPlaying.current) onReveal()
    wasPlaying.current = showingFinalDraft
  }, [shown, active, showingFinalDraft, onReveal])
  return <><section className="agent-turn" aria-label={planning ? '计划过程' : '执行过程'}>
    {(!contextOperationRunning || hasDetails) && <TurnTime turn={turn} expanded={open} waitingForQuestion={waitingForQuestion}
      toggle={hasDetails ? () => setOverride({active, open: !open}) : undefined} />}
    <FoldContent open={open}><div className="turn-process">
      {items.map(item => {
        if (item.kind === 'tools') {
          return <ToolGroup key={String(item.events[0].sequence)} events={item.events} results={results} conversation={conversation}
            active={active && item.events[0].sequence > lastResume} report={report} />
        }
        if (item.kind === 'reasoning') {
          return <Reasoning key={'reasoning:' + item.step} item={item} epoch={epoch} animateInitial={animateInitial} onReveal={onReveal} />
        }
        const key = String(item.event.sequence)
        if (item.kind === 'question') return <QuestionHistory key={key} event={item.event} resolution={item.resolution} pending={pendingQuestions.has(item.event.sequence)} />
        if (item.event.kind === 'progress' || item.event.kind === 'step.text') {
          return <div className="turn-progress" key={key}><Markdown text={item.event.text} files={files} report={report} /></div>
        }
        return <div className="turn-activity" key={key}><ClockIcon />{item.event.kind === 'plan' ? '更新执行清单' : item.event.kind === 'resume' ? '已从检查点接续' : item.event.text}</div>
      })}
      {active && liveText && shown && <div className="turn-progress" data-streaming-reply data-timeline-turn={turn.id}><Markdown text={shown} reveals={reveals} files={files} report={report} /></div>}
    </div></FoldContent>
    {thinking && <p className="thinking-status" role="status">正在思考</p>}
    {retry && <p className="turn-retry-status" role="status">{retry}</p>}
    {turn.state === 'running' && <TaskRetryStatus events={events} />}
    <ModelPartialReply turn={turn} events={events} files={files} report={report} />
    {notices}
    {!outputs && action}
  </section>{outputs}{outputs && action}{renderFinal?.(showingFinalDraft ? shown : undefined, reveals)}</>
}

function Reasoning({ item, epoch, animateInitial, onReveal }: {
  item: ReasoningItem; epoch: number; animateInitial: boolean; onReveal: () => void
}) {
  const [override, setOverride] = useState<{streaming: boolean; open: boolean}>()
  const open = override?.streaming === item.streaming ? override.open : item.streaming
  const {text: shown, reveals} = useReplyPlayback(item.text, item.step, epoch, item.streaming, animateInitial, !item.streaming, item.revision)
  const show = useFoldContent(open)
  useLayoutEffect(() => {
    if (open && item.streaming) onReveal()
  }, [open, shown, item.streaming, onReveal])
  return <details className="tool-group reasoning-summary" open={open}>
    <summary onClick={event => {
      event.preventDefault()
      setOverride({streaming: item.streaming, open: !open})
    }}>
      <Brain />
      {item.streaming ? <span className="thinking-status" role="status">正在思考</span> : <span>思考</span>}
      <ChevronRightIcon className="disclosure-chevron" />
    </summary>
    <div className="timeline-fold-clip" inert={!open}>
      {show && <div className="tool-rows turn-progress" tabIndex={0} aria-label="思考内容"><Markdown text={shown} reveals={reveals} /></div>}
    </div>
  </details>
}

function ToolGroup({ events, results, conversation, active, report }: {
  events: Event[]; results: Map<bigint, Event>; conversation: string; active: boolean; report: Report
}) {
  const categories = [...new Set(events.map(toolCategory))]
  const Icon = toolCategories[categories[0]].icon
  return <details className="tool-group">
    <summary><Icon /><span>{categories.map(category => toolCategories[category].label).join('、')}</span><ChevronRightIcon className="disclosure-chevron" /></summary>
    <div className="timeline-fold-clip"><div className="tool-rows" tabIndex={0} aria-label="工具调用列表">
      {events.map(event => <ToolRow key={String(event.sequence)} event={event} result={results.get(event.sequence)} conversation={conversation} active={active} report={report} />)}
    </div></div>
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
      <ChevronRightIcon className="disclosure-chevron" />
    </button>
    <FoldContent open={open}><div className="tool-detail">
      <strong>{event.tool?.category === 'shell' ? 'Shell' : event.tool?.name}</strong>
      {failed ? <button type="button" className="chip" onClick={() => setRetry(retry + 1)}>重新加载详情</button> :
        details ? <>
          {details.input && <pre aria-label="工具参数">{prettyInput(details.input, event.tool?.category === 'shell')}{details.inputTruncated && '\n… 参数已截断'}</pre>}
          {details.output && <ToolOutput text={details.output} truncated={details.outputTruncated} />}
          {!details.output && <small>{details.status === 'running' && active ? '正在等待输出…' : '暂无输出'}</small>}
        </> : <small role="status">正在加载详情…</small>}
    </div></FoldContent>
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

export function Action({ label, children, ...props }: React.ButtonHTMLAttributes<HTMLButtonElement> & {label: string}) {
  return <TooltipButton className="icon" label={label} side="above" {...props}>{children}</TooltipButton>
}

export function CopyAction({ text, label, tooltip, report }: {text: string; label: string; tooltip?: string; report: Report}) {
  const [copied, setCopied] = useState(false)
  useEffect(() => {
    if (!copied) return
    const timer = window.setTimeout(() => setCopied(false), 1400)
    return () => window.clearTimeout(timer)
  }, [copied])
  return <TooltipButton className="icon" side="above" label={copied ? '已复制' : label} tooltip={copied ? undefined : tooltip} onClick={() => {
    if (!navigator.clipboard) {
      report(new DisplayError('当前页面无法访问剪贴板'))
      return
    }
    void navigator.clipboard.writeText(text).then(() => setCopied(true)).catch(report)
  }}><CopyIcon /></TooltipButton>
}

function MessageActionMenu({ label, tooltip, menuLabel, icon, alignEnd, pressed, busy, focusFirst, triggerRef, onOpen, className, children }: {
  label: string; tooltip?: string; menuLabel: string; icon: ReactNode; alignEnd?: boolean
  pressed?: boolean; busy?: boolean; focusFirst?: boolean; className?: string
  triggerRef?: RefObject<HTMLButtonElement | null>; onOpen?: () => void
  children: (close: (restoreFocus?: boolean) => void) => ReactNode
}) {
  const [menu, setMenu] = useState(false)
  const id = useId()
  const anchor = useRef<HTMLDivElement>(null)
  const defaultTrigger = useRef<HTMLButtonElement>(null)
  const trigger = triggerRef ?? defaultTrigger
  const popup = useRef<HTMLDivElement>(null)
  function close(restoreFocus = false) {
    setMenu(false)
    if (restoreFocus) trigger.current?.focus({preventScroll: true})
  }
  useLayoutEffect(() => {
    const panel = popup.current
    const button = trigger.current
    if (!menu || !panel || !button) return
    panel.showPopover()
    const viewport = window.visualViewport
    const position = () => {
      const left = (viewport?.offsetLeft ?? 0) + 8
      const top = (viewport?.offsetTop ?? 0) + 8
      const right = left + (viewport?.width ?? window.innerWidth) - 16
      const bottom = top + (viewport?.height ?? window.innerHeight) - 16
      const box = button.getBoundingClientRect()
      const height = panel.offsetHeight
      const above = box.top - height - 5
      const below = box.bottom + 5
      panel.style.left = Math.max(left, Math.min(alignEnd ? box.right - panel.offsetWidth : box.left, right - panel.offsetWidth)) + 'px'
      panel.style.top = Math.max(top, Math.min(above >= top ? above : below, bottom - height)) + 'px'
    }
    const outside = (event: PointerEvent) => {
      if (!anchor.current?.contains(event.target as Node)) setMenu(false)
    }
    const escape = (event: KeyboardEvent) => {
      if (event.key === 'Escape') {
        setMenu(false)
        button.focus({preventScroll: true})
      }
    }
    position()
    if (focusFirst) panel.querySelector<HTMLButtonElement>('button:not(:disabled)')?.focus({preventScroll: true})
    const observer = new IntersectionObserver(([entry]) => { if (!entry.isIntersecting) setMenu(false) })
    observer.observe(button)
    document.addEventListener('pointerdown', outside)
    document.addEventListener('keydown', escape)
    window.addEventListener('scroll', position, true)
    window.addEventListener('resize', position)
    viewport?.addEventListener('resize', position)
    viewport?.addEventListener('scroll', position)
    return () => {
      panel.hidePopover()
      observer.disconnect()
      document.removeEventListener('pointerdown', outside)
      document.removeEventListener('keydown', escape)
      window.removeEventListener('scroll', position, true)
      window.removeEventListener('resize', position)
      viewport?.removeEventListener('resize', position)
      viewport?.removeEventListener('scroll', position)
    }
  }, [menu, alignEnd, focusFirst, trigger])
  return <div ref={anchor} data-menu-open={menu || undefined} onBlur={event => {
    if (!event.currentTarget.contains(event.relatedTarget as Node | null)) close()
  }}>
    <TooltipButton ref={trigger} className="icon" label={label} tooltip={tooltip} side="above" aria-expanded={menu}
      aria-controls={menu ? id : undefined} aria-pressed={pressed} aria-disabled={busy || undefined}
      onClick={() => {
        if (busy) return
        if (!menu) onOpen?.()
        setMenu(!menu)
      }}>{icon}</TooltipButton>
    {menu && <div id={id} className={className ? `message-menu ${className}` : 'message-menu'} ref={popup} popover="manual" role="group" aria-label={menuLabel}>
      <div className="message-menu-scroll">{children(close)}</div>
    </div>}
  </div>
}

export type FeedbackActionProps = {value: MessageFeedback; busy: boolean; select: (value: MessageFeedback) => void}

const feedbackOptions = [
  {value: MessageFeedback.POSITIVE, label: '回复优秀', icon: ThumbUpIcon, selectedIcon: ThumbUpFilledIcon},
  {value: MessageFeedback.NEGATIVE, label: '回复不佳', icon: ThumbDownIcon, selectedIcon: ThumbDownFilledIcon},
]

function FeedbackOptions({value, busy, select, close}: FeedbackActionProps & {close: () => void}) {
  return feedbackOptions.map(({value: option, label, icon: Icon}) => {
    const selected = value === option
    return <button key={option} type="button" className="nav-row feedback-option" aria-pressed={selected} disabled={busy} onClick={() => {
      close()
      select(selected ? MessageFeedback.UNSPECIFIED : option)
    }}><Icon />{label}{selected && <CheckIcon className="feedback-menu-check" />}</button>
  })
}

export function FeedbackAction({ value, busy, select }: FeedbackActionProps) {
  const SelectedIcon = feedbackOptions.find(option => option.value === value)?.selectedIcon
  const icon = SelectedIcon ? <SelectedIcon /> : <span className="feedback-action-icons" aria-hidden="true"><ThumbUpIcon /><ThumbDownIcon /></span>
  return <MessageActionMenu label="评价回复" menuLabel="回复评价" className="feedback-menu" icon={icon} pressed={!!SelectedIcon} busy={busy} focusFirst>
    {close => <FeedbackOptions value={value} busy={busy} select={select} close={() => close(true)} />}
  </MessageActionMenu>
}

export function MessageActions({ message, report, reply, branch, speech, reaction, feedback, regenerate, edit, editTrigger, retrying, placement }: {
  message: ChatMessage; report: Report; reply?: () => void; branch?: () => void; speech?: MessageSpeechAction
  reaction?: ClaraReactionProps; feedback?: FeedbackActionProps; regenerate?: () => void; retrying?: boolean; placement: 'below' | 'side'
  edit?: () => void; editTrigger?: RefObject<HTMLButtonElement | null>
}) {
  const {timezone} = usePreferences()
  const sent = new Date(Number(message.createdAt))
  const mine = message.role === 'user' || message.role === 'channel' || message.role === 'clara'
  const assistant = message.role === 'assistant'
  const attachment = message.attachment
  const side = placement === 'side'
  const moreFirst = side && mine
  const moreTrigger = useRef<HTMLButtonElement>(null)
  const text = message.proposal ? [message.proposal.before, message.proposal.markdown, message.proposal.after].filter(Boolean).join('\n\n') : message.text
  const more = <MessageActionMenu label="消息更多操作" tooltip="更多" menuLabel="消息操作" icon={<DotsIcon />} alignEnd={mine}
    triggerRef={moreTrigger} onOpen={() => {if (reaction?.open) reaction.onOpenChange(false)}} focusFirst={side || !!attachment}>
    {close => <>
      <time dateTime={sent.toISOString()}>{accountInstant(sent, timezone).toPlainDateTime().toString({ smallestUnit: 'second' }).replace('T', ' ')}</time>
      {!attachment && regenerate && <button type="button" className="nav-row" disabled={retrying} onClick={() => {close(); regenerate()}}><RegenerateIcon />重新生成回复</button>}
      {reply && <button type="button" className="nav-row" onClick={() => {close(side || !!attachment); reply()}}><ReplyIcon />引用回复</button>}
      {side && speech && !attachment && <MessageSpeechButton inMenu phase={speech.phase} onClick={() => {close(true); speech.onClick()}} />}
      {side && reaction && <button type="button" className="nav-row" aria-haspopup="dialog" disabled={reaction.disabled} onClick={() => {
        close()
        reaction.onOpenChange(true)
      }}><FaceSlightlySmilingPlus aria-hidden="true" />添加表情</button>}
      {side && feedback && <FeedbackOptions {...feedback} close={() => close(true)} />}
      {!attachment && branch && <button type="button" className="nav-row" onClick={() => {close(); branch()}}><BranchIcon />分支到新聊天</button>}
    </>}
  </MessageActionMenu>

  return <div className="message-footer" data-placement={placement}
    data-reaction-open={reaction?.open || undefined}
    data-speech-active={side && !!speech && speech.phase !== 'idle' || undefined}>
    {moreFirst && more}
    {edit && <TooltipButton ref={editTrigger} className="icon" side="above" label="编辑消息" onClick={edit}><EditIcon /></TooltipButton>}
    {attachment && <DownloadFileButton file={attachment} report={report} />}
    {text && (!attachment || (!side && message.role === 'user')) && <CopyAction text={text} label="复制消息" tooltip={assistant ? '复制回复' : undefined} report={report} />}
    {!side && !attachment && assistant && !message.proposal && feedback && <FeedbackAction {...feedback} />}
    {!side && !attachment && speech && <MessageSpeechButton {...speech} />}
    {!moreFirst && more}
    {side && reaction?.open && <ClaraReactionPicker messageId={message.id} anchor={moreTrigger} {...reaction} />}
  </div>
}

const planStatusLabels = {
  pending: '实施此计划？', running: '正在实施计划', paused: '计划已暂停', blocked: '计划受阻', completed: '计划已完成',
}

export function PlanPrompt({approved, pendingId, enabled, busy, disabled, approve, resume, revise, discard}: {
  approved?: {id: string; state: string; summary?: string}; pendingId?: string; enabled: boolean; busy?: boolean; disabled?: boolean
  approve: (id: string) => void; resume: (id: string) => void; revise: () => void; discard: (id: string) => void
}) {
  const pending = !!pendingId
  const state = pending ? 'pending' : approved?.state
  if (state !== 'pending' && state !== 'running' && state !== 'paused' && state !== 'blocked' && state !== 'completed') return null
  const title = planStatusLabels[state]
  const id = pendingId || approved?.id
  const resumable = state === 'paused' || state === 'blocked'
  const summary = (resumable || state === 'completed') && approved?.summary
  return <section className="plan-prompt" aria-label={title} aria-busy={busy || undefined}>
    <header><strong>{title}</strong></header>
    {summary && <div className="plan-prompt-summary"><Markdown text={summary} /></div>}
    {id && (pending || resumable) && <button type="button" className="plan-approve" onClick={() => (pending ? approve : resume)(id)} disabled={busy || disabled || !enabled}>
      <span aria-hidden="true">●</span>{pending ? '是，实施此计划' : '继续实施'}<ArrowRight />
    </button>}
    {id && (pending || resumable) && <div className="plan-prompt-actions">
      {pending && <button type="button" className="plan-revise" onClick={revise} disabled={busy || disabled || !enabled}><EditIcon />修改方案</button>}
      <button type="button" className="chip plan-discard" onClick={() => discard(id)} disabled={busy || disabled}>{pending ? '跳过' : '放弃计划'}</button>
    </div>}
  </section>
}
