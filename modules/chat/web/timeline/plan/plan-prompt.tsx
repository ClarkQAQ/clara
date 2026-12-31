import { t } from '../../../../../web/src/shared/i18n'
import { ArrowRight } from 'lucide-react'
import { EditIcon } from '../../../../../web/src/shared/ui/openai-icons'
import { TurnMode, type GetTimelineResponse } from '../../../../../web/src/rpc/cloud/v1/conversations_pb'
import { Markdown } from '../../messages/content/markdown-view'
import { elapsedTime } from '../scroll/timeline-controls'

export function planCandidateId({messages, turns, planMode, pendingPlan}: Pick<GetTimelineResponse, 'messages' | 'turns' | 'planMode' | 'pendingPlan'>) {
  const turn = turns[0]
  if (!planMode || pendingPlan || turn?.state !== 'completed' || turn.mode !== TurnMode.PLAN) return
  const message = messages.at(-1)
  if (message?.role !== 'assistant' || message.turnId !== turn.id || message.attachment || message.proposal || !message.text.trim()) return
  return message.id
}

export function PlanCompletion({durationMs}: {durationMs?: bigint}) {
  const duration = durationMs === undefined ? undefined : durationMs < 1000n
    ? t('chat.time.milliseconds', {amount: Number(durationMs)}) : elapsedTime(Number(durationMs))
  return <div className="plan-completion">{t('chat.plan.done')}{duration && ` (${duration})`}</div>
}

const planStatusLabels = {pending: 'chat.plan.implement', paused: 'chat.plan.paused', blocked: 'chat.plan.blocked'} as const
export function PlanPrompt({approved, pendingId, enabled, busy, disabled, approve, resume, revise, discard}: {
  approved?: {id: string; state: string; summary?: string}; pendingId?: string; enabled: boolean; busy?: boolean; disabled?: boolean
  approve: (id: string) => void; resume: (id: string) => void; revise: () => void; discard: (id: string) => void
}) {
  const pending = !!pendingId
  const state = pending ? 'pending' : approved?.state
  if (state !== 'pending' && state !== 'paused' && state !== 'blocked') return null
  const title = t(planStatusLabels[state])
  const id = pendingId || approved?.id
  const summary = !pending && approved?.summary
  return <section className="plan-prompt" aria-label={title} aria-busy={busy || undefined}>
    <header><strong>{title}</strong></header>
    {summary && <div className="plan-prompt-summary"><Markdown text={summary} /></div>}
    {id && <button type="button" className="plan-approve" onClick={() => (pending ? approve : resume)(id)} disabled={busy || disabled || (pending && !enabled)}>
      <span aria-hidden="true">●</span>{pending ? t('chat.plan.approve') : t('chat.plan.resume')}<ArrowRight />
    </button>}
    {id && <div className="plan-prompt-actions">
      {pending && <button type="button" className="plan-revise" onClick={revise} disabled={busy || disabled || !enabled}><EditIcon />{t('chat.plan.revise')}</button>}
      <button type="button" className="chip plan-discard" onClick={() => discard(id)} disabled={busy || disabled}>{pending ? t('chat.question.skip') : t('chat.plan.abandon')}</button>
    </div>}
  </section>
}
