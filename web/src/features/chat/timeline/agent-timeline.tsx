import { t } from '../../../shared/i18n'
import { Fragment, useLayoutEffect, useRef, useState, type ReactNode } from 'react'
import { Brain } from 'lucide-react'
import { LiveStatus, TeamActivity } from '../tasks/team-activity'
import { executionStatus, isActiveTurn, modelPartialReply, modelRetryLabels } from './process/agent-execution'
import { type TurnFile } from './agent-turn-files'
import { useReplyPlayback, type ReplyReveal } from '../messages/reply-playback'
import { useStreamingScroll } from './scroll/chat-scroll'
import { QuestionHistory } from './plan/agent-questions'
import { ChevronRightIcon, ClockIcon } from '../../../shared/ui/openai-icons'
import { TurnMode, type ChatMessage, type Event, type GetToolCallDetailsResponse, type Turn } from '../../../rpc/cloud/v1/conversations_pb'
import { Markdown } from '../messages/content/markdown-view'
import { processItems, type ProcessItem, type ReasoningItem } from './process/process-items'
import { TurnTime } from './scroll/timeline-controls'
import { FoldContent, useFoldContent } from './fold-content'
import { ToolGroup } from './process/tool-group'
import { PlanChecklist } from './plan/plan-checklist'

export type Report = (error: unknown) => void
export function ModelPartialReply({turn, events, files, report}: {turn: Turn; events: Event[]; files?: TurnFile[]; report: Report}) {
  const text = turn.state === 'failed' ? modelPartialReply(events) : undefined
  return text && <div className="turn-progress turn-partial" role="group" aria-label={t('chat.timeline.incomplete')}><Markdown text={text} files={files} report={report} reply="partial" /></div>
}

export function TaskRetryStatus({events, fallback}: {events: Event[]; fallback?: ReactNode}) {
  const retries = modelRetryLabels(events, 'task')
  if (!retries.size) return fallback
  return [...retries].map(([task, label]) =>
    <p key={task} className="turn-retry-status" role="status">{task} · {label}</p>)
}

export type InlineTools = Map<bigint, Pick<GetToolCallDetailsResponse, 'input' | 'output' | 'inputTruncated' | 'outputTruncated' | 'status'>>
export function TurnProcess({ turn, events, inlineTools, inlineMessages, steeringMessages, finalText, renderFinal, renderQuestion, structured, conversation, notices, report, epoch, animateInitial, onReveal, contextOperationRunning, pendingQuestions, files, outputs, action, away }: {
  turn: Turn; events: Event[]; inlineTools?: InlineTools; inlineMessages?: Map<bigint, ReactNode>; steeringMessages?: ReadonlyMap<string, ReactNode>
  finalText?: string; renderFinal?: (draft?: string, reveals?: ReplyReveal[], live?: boolean) => ReactNode; structured?: boolean
  renderQuestion?: (message: ChatMessage, content: ReactNode) => ReactNode
  conversation: string; notices?: ReactNode; report: Report; epoch: number; animateInitial: boolean; onReveal: () => void; contextOperationRunning?: boolean
  pendingQuestions: Set<bigint>; files?: TurnFile[]; outputs?: ReactNode; action?: ReactNode; away?: boolean
}) {
  const active = isActiveTurn(turn)
  const [startedActive] = useState(active)
  const planning = turn.mode === TurnMode.PLAN
  const [override, setOverride] = useState<{active?: boolean; open: boolean}>()
  if (override?.active !== undefined && override.active !== active) setOverride(undefined)
  const userStopped = (turn.state === 'stopping' || turn.state === 'stopped' || turn.state === 'interrupted') &&
    events.some(event => event.kind === 'turn.user_stop')
  const open = userStopped || (override && (override.active === undefined || override.active === active) ? override.open : active)
  const retry = turn.state === 'running' ? modelRetryLabels(events, 'main').get('') : undefined
  const running = turn.state === 'running' && !retry && !contextOperationRunning
  const {sections, inlineFinal, results, liveText, streamingReasoning, pendingTools, modelStep, latestPlan} =
    processItems(events, running, finalText, steeringMessages, userStopped)
  // Keep the last visible checklist in place while the reader is scrolled up.
  const [lastFollowedPlan, setLastFollowedPlan] = useState(latestPlan)
  if (!away && lastFollowedPlan !== latestPlan) setLastFollowedPlan(latestPlan)
  const lastResume = events.findLast(event => event.kind === 'resume')?.sequence ?? 0n
  const hasDetails = sections.some(({details}) => details.some(item => item.kind !== 'activity' || item.event.kind !== 'task.message')) || (active && !!liveText)
  const waitingForQuestion = turn.state === 'running' && sections.some(({question}) =>
    question?.event.kind === 'question' && pendingQuestions.has(question.event.sequence))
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

  function renderMessage(event: Event) {
    if (event.kind === 'steer') return steeringMessages?.get(event.text)
    if (event === inlineFinal) return renderFinal?.()
    return <div className="turn-progress" key={String(event.sequence)}><Markdown text={event.text} files={files} report={report} /></div>
  }

  function renderDetail(item: ProcessItem) {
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
    if (item.kind === 'question') {
      const content = <QuestionHistory key={key} event={item.event} resolution={item.resolution} pending={pendingQuestions.has(item.event.sequence)} />
      return item.event.questionMessage && renderQuestion ? renderQuestion(item.event.questionMessage, content) : content
    }
    if (item.event.kind === 'task.message') return open && inlineMessages?.get(item.event.sequence)
    if (item.event.kind === 'progress' || item.event.kind === 'step.text') return renderMessage(item.event)
    return <div className="turn-activity" key={key}><ClockIcon />{item.event.kind === 'plan' ? t('chat.timeline.update') : item.event.kind === 'resume' ? t('chat.timeline.resumed') : item.event.text}</div>
  }

  return <><section className="agent-turn" aria-label={planning ? t('chat.timeline.plan') : t('chat.timeline.execution')}>
    {(!contextOperationRunning || hasDetails) && <TurnTime turn={turn} expanded={open} userStopped={userStopped} waitingForQuestion={waitingForQuestion}
      toggle={hasDetails && !userStopped ? () => setOverride({active, open: !open}) : undefined} />}
    {sections.map(({key, message, question, details}, index) => {
      const showDraft = index === sections.length - 1 && active && liveText && shown
      return <Fragment key={key}>
        {message && <div className="turn-process">{renderMessage(message)}</div>}
        {question && renderDetail(question)}
        {(details.length > 0 || showDraft) && <FoldContent open={open}><div className="turn-process">
          {details.map(renderDetail)}
          {showDraft && <div className="turn-progress" data-streaming-reply data-timeline-turn={turn.id}><Markdown text={shown} reveals={reveals} files={files} report={report} reply="streaming" /></div>}
        </div></FoldContent>}
      </Fragment>
    })}
    {!open && inlineMessages && [...inlineMessages.values()]}
    {retry && <p className="turn-retry-status" role="status">{retry}</p>}
    {turn.state === 'running' && <TaskRetryStatus events={events} fallback={<LiveStatus status={status} />} />}
    <ModelPartialReply turn={turn} events={events} files={files} report={report} />
    {notices}
  </section>
    {outputs}
    {!inlineFinal && renderFinal?.(showingFinalDraft ? shown : undefined, reveals, startedActive || animateInitial)}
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
      {item.streaming ? <span className="thinking-status" role="status">{t('chat.face.thinking')}</span> : <span>{t('chat.context.reasoning')}</span>}
      <ChevronRightIcon className="disclosure-chevron" />
    </summary>
    <div className="timeline-fold-clip" inert={!open}>
      {show && <div ref={scroll} className="tool-rows turn-progress" tabIndex={0} aria-label={t('chat.timeline.reasoning')}>
        <div><Markdown text={shown} reveals={reveals} /></div>
      </div>}
    </div>
  </details>
}
