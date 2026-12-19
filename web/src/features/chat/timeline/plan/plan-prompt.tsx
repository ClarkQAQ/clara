import { ArrowRight, CircleCheck } from 'lucide-react'
import { EditIcon } from '../../../../shared/ui/openai-icons'
import { TurnMode, type GetTimelineResponse } from '../../../../rpc/cloud/v1/conversations_pb'
import { Markdown } from '../../messages/content/markdown-view'

export function planCandidateId({messages, turns, planMode, pendingPlan}: Pick<GetTimelineResponse, 'messages' | 'turns' | 'planMode' | 'pendingPlan'>) {
  const turn = turns[0]
  if (!planMode || pendingPlan || turn?.state !== 'completed' || turn.mode !== TurnMode.PLAN) return
  const message = messages.at(-1)
  if (message?.role !== 'assistant' || message.turnId !== turn.id || message.attachment || message.proposal || !message.text.trim()) return
  return message.id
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
