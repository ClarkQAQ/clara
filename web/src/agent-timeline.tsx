import { Fragment, lazy, memo, Suspense, useEffect, useId, useLayoutEffect, useMemo, useRef, useState, type ReactNode, type RefObject } from 'react'
import { ArrowRight, Brain, Circle, CircleCheck, FaceSlightlySmilingPlus, Infinity as InfinityIcon, Lightbulb, ListChecks, ListEnd, Mic, ScanText, Volume2, Wrench } from 'lucide-react'
import { LiveStatus, TeamActivity, teamControl } from './team-activity'
import { CopyAction } from './message-action'
import { api } from './api'
import { formatAccountDateTime } from './account-time'
import { executionStatus, isActiveContextOperation, isActiveTurn, modelPartialReply, modelRetryLabels, type TurnActivity } from './agent-execution'
import { attachmentCanvasId, type TurnFile } from './agent-turn-files'
import { TooltipButton } from './tooltip'
import { useReplyPlayback, type ReplyReveal } from './reply-playback'
import { useStreamingScroll } from './chat-scroll'
import { usePreferences } from './preferences'
import { ToolOutput } from './diff-code'
import { DownloadFileButton } from './file-preview'
import { ClaraReactionPicker, type ClaraReactionProps } from './clara-reactions'
import { MessageSpeechButton, type MessageSpeechAction } from './message-speech-button'
import { QuestionHistory } from './agent-questions'
import { isQuestionEvent, readQuestionResolution } from './question-events'
import {
  ArrowDownIcon, BookOpenIcon, BranchIcon, CheckIcon, ChevronRightIcon, ClockIcon, DotsIcon, EditIcon,
  GlobeIcon, RegenerateIcon, ReplyIcon, SearchIcon, TerminalIcon, ThumbDownFilledIcon,
  ThumbDownIcon, ThumbUpFilledIcon, ThumbUpIcon,
} from './openai-icons'
import { MessageFeedback, TurnMode, type ChatMessage, type ContextOperation, type Event, type GetTimelineResponse, type GetToolCallDetailsResponse, type Turn } from './rpc/cloud/v1/conversations_pb'

export { Action, CopyAction } from './message-action'

type Report = (error: unknown) => void

const MarkdownView = lazy(() => import('./markdown'))
export function Markdown({ text, ...props }: React.ComponentProps<typeof MarkdownView>) {
  return <Suspense fallback={<p>{text}</p>}><MarkdownView text={text} {...props} /></Suspense>
}

const toolCategories = {
  read: {icon: BookOpenIcon, label: '读取了文件', item: '已读取'},
  search: {icon: SearchIcon, label: '搜索了内容', item: '已搜索'},
  web: {icon: GlobeIcon, label: '搜索了网页', item: '已访问网页'},
  document: {icon: ScanText, label: '识别了文档', item: '已识别'},
  pdf: {icon: BookOpenIcon, label: '使用了内置 PDF 备用工具', item: '已读取 PDF'},
  asr: {icon: Mic, label: '识别了语音', item: '已识别语音'},
  speech: {icon: Volume2, label: '合成了语音', item: '已合成语音'},
  shell: {icon: TerminalIcon, label: '运行了命令', item: '已运行'},
  tool: {icon: Wrench, label: '调用了工具', item: '已调用'},
} as const
type Category = keyof typeof toolCategories

function toolCategory(event: Event): Category {
  const name = event.tool?.category
  return name && Object.hasOwn(toolCategories, name) ? name as Category : 'tool'
}

type ReasoningItem = {kind: 'reasoning'; step: bigint; text: string; streaming: boolean; revision?: number}

const stepLabels = {pending: '待处理', in_progress: '进行中', completed: '已完成'}
type PlanStep = {step: string; status: keyof typeof stepLabels}
const planSnapshots = new WeakMap<Event, PlanStep[]>()

function readPlanSteps(event: Event): PlanStep[] | undefined {
  const cached = planSnapshots.get(event)
  if (cached) return cached
  try {
    const steps = JSON.parse(event.text)?.plan
    if (!Array.isArray(steps) || !steps.length || !steps.every(item =>
      typeof item?.step === 'string' && item.step.trim() && typeof item.status === 'string' && Object.hasOwn(stepLabels, item.status))) return
    planSnapshots.set(event, steps)
    return steps
  } catch { /* Older plan events may have no usable snapshot. */ }
}

type ProcessItem =
  | {kind: 'team'; events: Event[]}
  | {kind: 'tools'; events: Event[]}
  | {kind: 'plan'; event: Event; steps: PlanStep[]}
  | {kind: 'question'; event: Event; resolution?: ReturnType<typeof readQuestionResolution>}
  | {kind: 'activity'; event: Event}
  | ReasoningItem

function processItems(events: Event[], active: boolean, finalText?: string, steeringMessages?: ReadonlyMap<string, ReactNode>) {
  const ordered: Event[] = []
  const results = new Map<bigint, Event>()
  const pendingTools = new Map<bigint, NonNullable<Event['tool']>>()
  const reasoningSteps = new Map<bigint, bigint>()
  let preview: ReasoningItem | undefined
  let stepStart = 0
  let modelStep = 0n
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
        pendingTools.clear()
        break
      case 'model.end':
        preview = undefined
        break
      case 'step':
        if (event.text !== 'final') liveText = ''
        pendingTools.clear()
        stepStart = ordered.length
        break
      case 'step.text':
        // Older turns recorded progress at the end of the step.
        ordered.splice(stepStart, 0, event)
        liveText = ''
        break
      case 'steer':
        if (!steeringMessages?.has(event.text)) break
        // Keep leading inputs ahead of late step.text without moving progress past tools.
        if (ordered.length === stepStart) stepStart++
        ordered.push(event)
        break
      case 'progress':
      case 'resume':
        preview = undefined
        liveText = ''
        if (event.kind === 'resume') pendingTools.clear()
        ordered.push(event)
        break
      case 'tool.call':
        if (active && event.tool) pendingTools.set(event.sequence, event.tool)
        ordered.push(event)
        break
      case 'tool.result':
        if (event.tool) {
          results.set(event.tool.callSequence, event)
          pendingTools.delete(event.tool.callSequence)
        }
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
        ordered.push(event)
        break
      case 'tool':
      case 'question':
      case 'question.async':
      case 'question.answered':
      case 'question.canceled':
      case 'team':
      case 'task.message':
      case 'runtime':
      case 'task':
      case 'plan':
        ordered.push(event)
        break
    }
  }
  const items: ProcessItem[] = []
  const questions = new Map<bigint, Extract<ProcessItem, {kind: 'question'}>>()
  let legacyQuestion: Extract<ProcessItem, {kind: 'question'}> | undefined
  const repeatedFinal = finalText ? ordered.findLast(event => (event.kind === 'step.text' || event.kind === 'progress') && event.text === finalText) : undefined
  const hasTeam = ordered.some(event=>event.kind==='team')
  let team: Extract<ProcessItem,{kind:'team'}> | undefined
  let latestPlan: bigint | undefined
  for (const event of ordered) {
    if (hasTeam && (event.kind==='task' || teamControl(event.tool?.name) && results.get(event.sequence)?.tool?.status!=='failed')) continue
    if (event.kind==='team' || event.kind==='runtime') {
      if (!team) {
        team={kind:'team',events:[]}
        items.push(team)
      }
      team.events.push(event)
      continue
    }
    if (event.kind==='resume') team=undefined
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
    } else if (event.kind === 'plan') {
      const steps = readPlanSteps(event)
      if (steps) {
        latestPlan = event.sequence
        items.push({kind: 'plan', event, steps})
      } else items.push({kind: 'activity', event})
    } else if (event.kind === 'reasoning.summary' || event.kind === 'reasoning.text') {
      items.push({kind: 'reasoning', step: reasoningSteps.get(event.sequence) ?? event.sequence, text: event.text, streaming: false})
    } else {
      items.push({kind: 'activity', event})
    }
  }
  const streamingReasoning = !!preview?.streaming && !liveText
  if (preview) items.push({...preview, streaming: streamingReasoning})
  return {items, results, liveText, streamingReasoning, pendingTools, modelStep, latestPlan}
}

function elapsedTime(milliseconds: number) {
  const seconds = Math.max(0, Math.floor(milliseconds / 1000))
  const hours = Math.floor(seconds / 3600)
  const minutes = Math.floor(seconds / 60) % 60
  return [hours ? `${hours} 小时` : '', minutes ? `${minutes} 分钟` : '', `${seconds % 60} 秒`].filter(Boolean).join(' ')
}

function useElapsedTime(startedAt: bigint | number, finishedAt: bigint, running: boolean) {
  const [now, setNow] = useState(Date.now)
  const ticking = running && !!startedAt
  useEffect(() => {
    if (!ticking) return
    let timer: number
    function tick() {
      const time = Date.now()
      setNow(time)
      timer = window.setTimeout(tick, 1000 - (time - Number(startedAt)) % 1000)
    }
    tick()
    return () => window.clearTimeout(timer)
  }, [ticking, startedAt])
  return startedAt && (finishedAt || ticking)
    ? elapsedTime(Number(finishedAt || now) - Number(startedAt))
    : ''
}

const activityLabels: Record<TurnActivity, string> = {working: '运行中', sleeping: '休眠中', question: '等待回答'}

function TimelineTimer({startedAt, activity, persistent, planRunning, leaving}: {
  startedAt: number; activity: TurnActivity; persistent: boolean; planRunning: boolean; leaving: boolean
}) {
  const elapsed = useElapsedTime(startedAt, 0n, true)
  return <div className="timeline-timer" role="timer" data-activity={activity} aria-hidden={leaving || undefined}>
    <span className="timeline-timer-symbol" aria-hidden="true">
      {persistent ? <><InfinityIcon /><InfinityIcon /></> : <Lightbulb />}
    </span>
    {planRunning && activity === 'working' ? '正在实施计划' : activityLabels[activity]}
    {elapsed && <span>{elapsed}</span>}
  </div>
}

export function TimelineControls({away, activity, runtimeMode, planRunning = false, startedAt, personal, onJump}: {
  away: boolean; activity?: TurnActivity; runtimeMode?: string; planRunning?: boolean; startedAt?: number | bigint; personal?: boolean
  onJump: React.MouseEventHandler<HTMLButtonElement>
}) {
  const {reducedMotion} = usePreferences()
  const persistent = runtimeMode === 'persistent'
  const current = useMemo(() => activity && !personal && (persistent || planRunning)
    ? {activity, persistent, planRunning, startedAt: Number(startedAt ?? 0)} : undefined, [activity, personal, persistent, planRunning, startedAt])
  const [previous, setPrevious] = useState(current)
  useEffect(() => {
    if (current || reducedMotion) {
      setPrevious(current)
      return
    }
    if (!previous) return
    const timer = window.setTimeout(() => setPrevious(undefined), 120)
    return () => window.clearTimeout(timer)
  }, [current, previous, reducedMotion])
  const timer = current ?? (reducedMotion ? undefined : previous)
  if (!away && !timer) return null
  return <div className="timeline-controls">
    {away && <TooltipButton className="icon jump-latest" label={personal ? '回到底部' : '返回最新消息'}
      side="above" data-working={activity === 'working'} onClick={onJump}>
      <ArrowDownIcon />
      <span className="jump-dots" aria-hidden="true"><i /><i /><i /></span>
    </TooltipButton>}
    {timer && <TimelineTimer key={timer.startedAt} {...timer} leaving={!current} />}
  </div>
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
      <span className={operation.state === 'running' && !retry ? 'thinking-status' : undefined}>
        {operation.state === 'running' && retry ? `${action}上下文 · ${retry}` : status}
      </span></div></div>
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

const PlanChecklist = memo(function PlanChecklist({steps, current, live}: {steps: PlanStep[]; current: boolean; live: boolean}) {
  const [expanded, setExpanded] = useState(false)
  return <div className="plan-update">
    {!current && <button type="button" className="turn-activity" aria-expanded={expanded} onClick={() => setExpanded(!expanded)}>
      <ListChecks aria-hidden="true" />执行清单
      <span>{steps.filter(item => item.status === 'completed').length}/{steps.length}</span>
      <ChevronRightIcon className="disclosure-chevron" />
    </button>}
    <FoldContent open={current || expanded}>
      <ol className="plan-checklist" aria-label="执行清单" data-live={live || undefined}>
        {steps.map(({step, status}, index) => <li key={index} data-status={status}>
          <span role="img" aria-label={stepLabels[status]}>
            {status === 'completed' ? <CircleCheck /> : status === 'pending' ? <Circle /> :
              <span className="plan-dots"><i /><i /><i /><i /></span>}
          </span>
          <span>{step}</span>
        </li>)}
      </ol>
    </FoldContent>
  </div>
})

export function ModelPartialReply({turn, events, files, report}: {turn: Turn; events: Event[]; files?: TurnFile[]; report: Report}) {
  const text = turn.state === 'failed' ? modelPartialReply(events) : undefined
  return text && <div className="turn-progress turn-partial" role="group" aria-label="未完成的回复"><Markdown text={text} files={files} report={report} reply="partial" /></div>
}

export function TaskRetryStatus({events, fallback}: {events: Event[]; fallback?: ReactNode}) {
  const retries = modelRetryLabels(events, 'task')
  if (!retries.size) return fallback
  return [...retries].map(([task, label]) =>
    <p key={task} className="turn-retry-status" role="status">{task} · {label}</p>)
}

export type InlineTools = Map<bigint, Pick<GetToolCallDetailsResponse, 'input' | 'output' | 'inputTruncated' | 'outputTruncated' | 'status'>>

export function TurnProcess({ turn, events, inlineTools, inlineMessages, steeringMessages, finalText, renderFinal, structured, conversation, notices, report, epoch, animateInitial, onReveal, contextOperationRunning, pendingQuestions, files, outputs, action, away }: {
  turn: Turn; events: Event[]; inlineTools?: InlineTools; inlineMessages?: Map<bigint, ReactNode>; steeringMessages?: ReadonlyMap<string, ReactNode>
  finalText?: string; renderFinal?: (draft?: string, reveals?: ReplyReveal[], live?: boolean) => ReactNode; structured?: boolean
  conversation: string; notices?: ReactNode; report: Report; epoch: number; animateInitial: boolean; onReveal: () => void; contextOperationRunning?: boolean
  pendingQuestions: Set<bigint>; files?: TurnFile[]; outputs?: ReactNode; action?: ReactNode; away?: boolean
}) {
  const active = isActiveTurn(turn)
  const [startedActive] = useState(active)
  const planning = turn.mode === TurnMode.PLAN
  const [override, setOverride] = useState<{active?: boolean; open: boolean}>()
  if (override?.active !== undefined && override.active !== active) setOverride(undefined)
  const open = override && (override.active === undefined || override.active === active) ? override.open : active
  const retry = turn.state === 'running' ? modelRetryLabels(events, 'main').get('') : undefined
  const running = turn.state === 'running' && !retry && !contextOperationRunning
  const {items, results, liveText, streamingReasoning, pendingTools, modelStep, latestPlan} = processItems(events, running, finalText, steeringMessages)
  // Keep the last visible checklist in place while the reader is scrolled up.
  const [lastFollowedPlan, setLastFollowedPlan] = useState(latestPlan)
  if (!away && lastFollowedPlan !== latestPlan) setLastFollowedPlan(latestPlan)
  const lastResume = events.findLast(event => event.kind === 'resume')?.sequence ?? 0n
  const hasDetails = items.some(item=>item.kind !== 'activity' || item.event.kind !== 'task.message') || (active && !!liveText)
  const waitingForQuestion = turn.state === 'running' && items.some(item => item.kind === 'question' && item.event.kind === 'question' && pendingQuestions.has(item.event.sequence))
  const target = active ? liveText : finalText ?? ''
  const playbackEnabled = active || (turn.state === 'completed' && !!renderFinal && !structured)
  const {text: shown, reveals} = useReplyPlayback(target, modelStep, epoch, playbackEnabled, animateInitial, !active)
  const showingFinalDraft = !active && playbackEnabled && shown !== target
  const streaming = open && (streamingReasoning || !!(liveText && shown))
  const status = running && !waitingForQuestion ? executionStatus(events, pendingTools.values(), streaming) : undefined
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
        if (item.kind === 'team') return <TeamActivity key={String(item.events[0].sequence)} events={item.events} liveWait={status?.wait}
          active={active && item.events[0].sequence>lastResume} onInspect={()=>setOverride({open:true})} />
        if (item.kind === 'tools') {
          return <ToolGroup key={String(item.events[0].sequence)} events={item.events} results={results} inlineTools={inlineTools} conversation={conversation}
            active={active && item.events[0].sequence > lastResume} report={report} />
        }
        if (item.kind === 'reasoning') {
          const reasoning = item.streaming && (status || waitingForQuestion) ? {...item, streaming: false} : item
          return <Reasoning key={'reasoning:' + item.step} item={reasoning} epoch={epoch} animateInitial={animateInitial} />
        }
        const key = String(item.event.sequence)
        if (item.kind === 'plan') {
          const latest = item.event.sequence === latestPlan
          return <PlanChecklist key={key} steps={item.steps} current={latest || item.event.sequence === lastFollowedPlan}
            live={latest && running && !waitingForQuestion && item.event.sequence > lastResume} />
        }
        if (item.kind === 'question') return <QuestionHistory key={key} event={item.event} resolution={item.resolution} pending={pendingQuestions.has(item.event.sequence)} />
        if (item.event.kind === 'steer') return <Fragment key={key}>{steeringMessages?.get(item.event.text)}</Fragment>
        if (item.event.kind === 'task.message') return open && inlineMessages?.get(item.event.sequence)
        if (item.event.kind === 'progress' || item.event.kind === 'step.text') {
          return <div className="turn-progress" key={key}><Markdown text={item.event.text} files={files} report={report} /></div>
        }
        return <div className="turn-activity" key={key}><ClockIcon />{item.event.kind === 'plan' ? '更新执行清单' : item.event.kind === 'resume' ? '已从检查点接续' : item.event.text}</div>
      })}
      {active && liveText && shown && <div className="turn-progress" data-streaming-reply data-timeline-turn={turn.id}><Markdown text={shown} reveals={reveals} files={files} report={report} reply="streaming" /></div>}
    </div></FoldContent>
    {!open && inlineMessages && [...inlineMessages.values()]}
    {retry && <p className="turn-retry-status" role="status">{retry}</p>}
    {turn.state === 'running' && <TaskRetryStatus events={events} fallback={<LiveStatus status={status} />} />}
    <ModelPartialReply turn={turn} events={events} files={files} report={report} />
    {notices}
  </section>
    {outputs}
    {renderFinal?.(showingFinalDraft ? shown : undefined, reveals, startedActive || animateInitial)}
    {action}
  </>
}

function Reasoning({ item, epoch, animateInitial }: {
  item: ReasoningItem; epoch: number; animateInitial: boolean
}) {
  const [override, setOverride] = useState<{streaming: boolean; open: boolean}>()
  const open = override?.streaming === item.streaming ? override.open : item.streaming
  const {text: shown, reveals} = useReplyPlayback(item.text, item.step, epoch, item.streaming, animateInitial, !item.streaming, item.revision)
  const show = useFoldContent(open)
  const scroll = useStreamingScroll(open, item.streaming)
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
      {show && <div ref={scroll} className="tool-rows turn-progress" tabIndex={0} aria-label="思考内容">
        <div><Markdown text={shown} reveals={reveals} /></div>
      </div>}
    </div>
  </details>
}

function ToolGroup({ events, results, inlineTools, conversation, active, report }: {
  events: Event[]; results: Map<bigint, Event>; inlineTools?: InlineTools; conversation: string; active: boolean; report: Report
}) {
  const categories = [...new Set(events.map(toolCategory))]
  const Icon = toolCategories[categories[0]].icon
  return <details className="tool-group">
    <summary><Icon /><span>{categories.map(category => toolCategories[category].label).join('、')}</span><ChevronRightIcon className="disclosure-chevron" /></summary>
    <div className="timeline-fold-clip"><div className="tool-rows" tabIndex={0} aria-label="工具调用列表">
      {events.map(event => <ToolRow key={String(event.sequence)} event={event} result={results.get(event.sequence)} inlineTools={inlineTools} conversation={conversation} active={active} report={report} />)}
    </div></div>
  </details>
}

function ToolRow({ event, result, inlineTools, conversation, active, report }: {
  event: Event; result?: Event; inlineTools?: InlineTools; conversation: string; active: boolean; report: Report
}) {
  const [open, setOpen] = useState(false)
  const [remote, setDetails] = useState<GetToolCallDetailsResponse>()
  const details = inlineTools ? inlineTools.get(event.sequence) : remote
  const [failed, setFailed] = useState(false)
  const [retry, setRetry] = useState(0)
  const {icon: Icon, item} = toolCategories[toolCategory(event)]
  const sequence = event.tool?.callSequence
  const status = result?.tool?.status || event.tool?.status
  const label = event.tool?.label || event.tool?.name || event.text
  useEffect(() => {
    if (!open || !sequence || inlineTools) return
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
  }, [open, sequence, result?.sequence, conversation, retry, inlineTools])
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

export function planCandidateId({messages, turns, planMode, pendingPlan}: Pick<GetTimelineResponse, 'messages' | 'turns' | 'planMode' | 'pendingPlan'>) {
  const turn = turns[0]
  if (!planMode || pendingPlan || turn?.state !== 'completed' || turn.mode !== TurnMode.PLAN) return
  const message = messages.at(-1)
  if (message?.role !== 'assistant' || message.turnId !== turn.id || message.attachment || message.proposal || !message.text.trim()) return
  return message.id
}

export function MessageActions({ message, report, reply, branch, speech, reaction, feedback, regenerate, proposePlan, edit, editTrigger, retrying, placement }: {
  message: ChatMessage; report: Report; reply?: () => void; branch?: () => void; speech?: MessageSpeechAction
  reaction?: ClaraReactionProps; feedback?: FeedbackActionProps; regenerate?: () => void; retrying?: boolean; placement: 'below' | 'side'
  proposePlan?: () => void; edit?: () => void; editTrigger?: RefObject<HTMLButtonElement | null>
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
      <time dateTime={sent.toISOString()}>{formatAccountDateTime(sent, timezone)}</time>
      {!attachment && regenerate && <button type="button" className="nav-row" disabled={retrying} onClick={() => {close(); regenerate()}}><RegenerateIcon />重新生成回复</button>}
      {proposePlan && <button type="button" className="nav-row" onClick={() => {close(true); proposePlan()}}><Lightbulb />转为计划</button>}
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
    {attachment && !attachmentCanvasId(message) && <DownloadFileButton file={attachment} report={report} />}
    {text && (!attachment || (!side && message.role === 'user')) && <CopyAction text={text} label="复制消息" tooltip={assistant ? '复制回复' : undefined} report={report} />}
    {!side && !attachment && assistant && !message.proposal && feedback && <FeedbackAction {...feedback} />}
    {!side && !attachment && speech && <MessageSpeechButton {...speech} />}
    {!moreFirst && more}
    {side && reaction?.open && <ClaraReactionPicker messageId={message.id} anchor={moreTrigger} {...reaction} />}
  </div>
}

export function PlanCompletion() {
  return <div className="plan-completion"><CircleCheck aria-hidden="true" />计划已完成</div>
}

const planStatusLabels = {pending: '实施此计划？', paused: '计划已暂停', blocked: '计划受阻'}

export function PlanPrompt({approved, pendingId, enabled, busy, disabled, approve, resume, revise, discard}: {
  approved?: {id: string; state: string; summary?: string}; pendingId?: string; enabled: boolean; busy?: boolean; disabled?: boolean
  approve: (id: string) => void; resume: (id: string) => void; revise: () => void; discard: (id: string) => void
}) {
  const pending = !!pendingId
  const state = pending ? 'pending' : approved?.state
  if (state !== 'pending' && state !== 'paused' && state !== 'blocked') return null
  const title = planStatusLabels[state]
  const id = pendingId || approved?.id
  const summary = !pending && approved?.summary
  return <section className="plan-prompt" aria-label={title} aria-busy={busy || undefined}>
    <header><strong>{title}</strong></header>
    {summary && <div className="plan-prompt-summary"><Markdown text={summary} /></div>}
    {id && <button type="button" className="plan-approve" onClick={() => (pending ? approve : resume)(id)} disabled={busy || disabled || (pending && !enabled)}>
      <span aria-hidden="true">●</span>{pending ? '是，实施此计划' : '继续实施'}<ArrowRight />
    </button>}
    {id && <div className="plan-prompt-actions">
      {pending && <button type="button" className="plan-revise" onClick={revise} disabled={busy || disabled || !enabled}><EditIcon />修改方案</button>}
      <button type="button" className="chip plan-discard" onClick={() => discard(id)} disabled={busy || disabled}>{pending ? '跳过' : '放弃计划'}</button>
    </div>}
  </section>
}
