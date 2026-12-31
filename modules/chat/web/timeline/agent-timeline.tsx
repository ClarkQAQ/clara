import { t } from '../../../../web/src/shared/i18n'
import { Fragment, useLayoutEffect, useRef, useState, type ReactNode } from 'react'
import { Sparkles } from 'lucide-react'
import { LiveStatus, TeamActivity } from '../tasks/team-activity'
import { executionStatus, isActiveTurn, modelPartialReply, modelRetryLabels } from './process/agent-execution'
import { type TurnFile } from './agent-turn-files'
import { useReplyPlayback, type ReplyReveal } from '../messages/reply-playback'
import { useStreamingScroll } from './scroll/chat-scroll'
import { QuestionHistory } from './plan/agent-questions'
import { ClockIcon } from '../../../../web/src/shared/ui/openai-icons'
import { TurnMode, type ChatMessage, type Event, type GetToolCallDetailsResponse, type Turn } from '../../../../web/src/rpc/cloud/v1/conversations_pb'
import { Markdown } from '../messages/content/markdown-view'
import { processItems, type ProcessItem, type ReasoningItem } from './process/process-items'
import { TurnTime } from './scroll/timeline-controls'
import { ExecutionSection } from './process/execution-section'
import { ExecutionStep } from './process/execution-step'
import { ToolGroup } from './process/tool-group'
import { PlanChecklist } from './plan/plan-checklist'

export type Report = (error: unknown) => void
function ModelPartialReply({turn, events, files, report}: {turn: Turn; events: Event[]; files?: TurnFile[]; report: Report}) {
  const text = turn.state === 'failed' ? modelPartialReply(events) : undefined
  return text && <div className="turn-progress turn-partial" role="group" aria-label={t('chat.timeline.incomplete')}><Markdown text={text} files={files} report={report} reply="partial" /></div>
}

function TaskRetryStatus({events, fallback}: {events: Event[]; fallback?: ReactNode}) {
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
  const userStopped = (turn.state === 'stopping' || turn.state === 'stopped' || turn.state === 'interrupted') &&
    events.some(event => event.kind === 'turn.user_stop')
  const retry = turn.state === 'running' ? modelRetryLabels(events, 'main').get('') : undefined
  const running = turn.state === 'running' && !retry && !contextOperationRunning
  const {sections, inlineFinal, results, nested, streams, liveText, streamingReasoning, pendingTools, modelStep, latestPlan} =
    processItems(events, running, finalText, steeringMessages, userStopped)
  // Keep the last visible checklist in place while the reader is scrolled up.
  const [lastFollowedPlan, setLastFollowedPlan] = useState(latestPlan)
  if (!away && lastFollowedPlan !== latestPlan) setLastFollowedPlan(latestPlan)
  const lastResume = events.findLast(event => event.kind === 'resume')?.sequence ?? 0n
  const hasDetails = sections.some(({details}) => details.some(item => item.kind !== 'activity' || item.event.kind !== 'task.message')) || (active && !!liveText)
  const waitingForQuestion = turn.state === 'running' && sections.some(({lead}) =>
    lead?.kind === 'question' && lead.event.kind === 'question' && pendingQuestions.has(lead.event.sequence))
  const target = active ? liveText : finalText ?? ''
  const playbackEnabled = active || (turn.state === 'completed' && !!renderFinal && !structured)
  const {text: shown, reveals} = useReplyPlayback(target, modelStep, epoch, playbackEnabled, animateInitial, !active)
  const showingFinalDraft = !active && playbackEnabled && shown !== target
  const streaming = streamingReasoning || !!(liveText && shown)
  const status = running && !waitingForQuestion ? executionStatus(events, pendingTools.values(), streaming) : undefined
  const liveSection = running && !waitingForQuestion && !liveText.trim() && sections.at(-1)?.details.some(
    item => item.kind === 'tools' || item.kind === 'reasoning')
  const wasPlaying = useRef(false)
  useLayoutEffect(() => {
    if (active || showingFinalDraft || wasPlaying.current) onReveal()
    wasPlaying.current = showingFinalDraft
  }, [shown, active, showingFinalDraft, onReveal])

  function renderMessage(event: Event) {
    if (event.kind === 'task.message') return inlineMessages?.get(event.sequence)
    if (event.kind === 'steer') return steeringMessages?.get(event.text)
    if (event === inlineFinal) return renderFinal?.()
    return <div className="turn-progress" key={String(event.sequence)}><Markdown text={event.text} files={files} report={report} /></div>
  }

  function renderDetail(item: ProcessItem) {
    if (item.kind === 'team') return <TeamActivity key={String(item.events[0].sequence)} events={item.events} liveWait={status?.wait}
      active={active && item.events[0].sequence>lastResume} />
    if (item.kind === 'tools') {
      return <ToolGroup key={item.events[0].tool?.scriptId || String(item.events[0].sequence)} events={item.events} results={results} nested={nested} streams={streams} inlineTools={inlineTools} conversation={conversation}
        pendingTools={pendingTools} report={report} />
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
    if (item.event.kind === 'progress' || item.event.kind === 'step.text') return renderMessage(item.event)
    return <div className="turn-activity" key={key}><ClockIcon />{item.event.kind === 'plan' ? t('chat.timeline.update') : item.event.kind === 'resume' ? t('chat.timeline.resumed') : item.event.text}</div>
  }

  return <><section className="agent-turn" aria-label={planning ? t('chat.timeline.plan') : t('chat.timeline.execution')}>
    {!hasDetails && !contextOperationRunning && !liveText && (userStopped || turn.state === 'queued' || turn.state === 'stopping') &&
      <TurnTime turn={turn} userStopped={userStopped} waitingForQuestion={waitingForQuestion} />}
    {sections.map(({key, message, lead, details}, index) => {
      const showDraft = index === sections.length - 1 && active && liveText && shown
      return <Fragment key={key}>
        {message && <div className="turn-process">{renderMessage(message)}</div>}
        {lead && <div className="turn-process">{renderDetail(lead)}</div>}
        {details.length > 0 && <ExecutionSection items={details} results={results} pendingTools={pendingTools}
          live={!!liveSection && index === sections.length - 1}>
          {details.map(renderDetail)}
        </ExecutionSection>}
        {showDraft && <div className="turn-progress" data-streaming-reply data-timeline-turn={turn.id}><Markdown text={shown} reveals={reveals} files={files} report={report} reply="streaming" /></div>}
      </Fragment>
    })}
    {retry && <p className="turn-retry-status" role="status">{retry}</p>}
    {turn.state === 'running' && <TaskRetryStatus events={events} fallback={!pendingTools.size && (!liveSection || status?.label !== t('chat.face.thinking')) && <LiveStatus status={status} />} />}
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
  const [override, setOverride] = useState<boolean>()
  const open = override ?? item.streaming
  const {text: shown, reveals} = useReplyPlayback(item.text, item.step, epoch, item.streaming, animateInitial, !item.streaming, item.revision)
  const scroll = useStreamingScroll(open, item.streaming)
  const preview = item.text.trimStart().split('\n', 1)[0].trimEnd()
    .replace(/^#{1,6}\s+/, '').replace(/(\*\*|`)(.+?)\1/g, '$2')
  return <ExecutionStep icon={<Sparkles />} running={item.streaming} open={open} onToggle={() => setOverride(!open)}
    title={t(item.streaming ? 'chat.face.thinking' : 'chat.tool.thought')} preview={preview}>
    <div ref={scroll} className="reasoning-summary turn-progress" tabIndex={0} aria-label={t('chat.timeline.reasoning')}>
      <Markdown text={shown} reveals={reveals} />
    </div>
  </ExecutionStep>
}
