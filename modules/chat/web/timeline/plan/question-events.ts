import type { Event } from '../../../../../web/src/rpc/cloud/v1/conversations_pb'

type Resolution = {sequence?: bigint; answers: Record<string, string>; canceled: boolean}

export function isQuestionEvent(event: Event) {
  return event.kind === 'question' || event.kind === 'question.async'
}

export function readQuestionResolution(event: Event): Resolution | undefined {
  const canceled = event.kind === 'question.canceled'
  if (event.kind !== 'question.answered' && !canceled) return
  try {
    const value = JSON.parse(event.text)
    if (value && value.answers && typeof value.answers === 'object' && /^\d+$/.test(String(value.question_sequence))) {
      return {sequence: BigInt(value.question_sequence), answers: value.answers ?? {}, canceled}
    }
    if (!canceled) return {answers: value ?? {}, canceled}
  } catch {
    if (!canceled) return {answers: {}, canceled}
  }
}

export function updatePendingQuestions(pending: Event[], event: Event) {
  if (isQuestionEvent(event)) return pending.some(question => question.sequence === event.sequence) ? pending : [...pending, event]
  const resolution = readQuestionResolution(event)
  if (!resolution) return pending
  const sequence = resolution.sequence ?? pending.findLast(question => question.turnId === event.turnId && question.kind === 'question')?.sequence
  return pending.filter(question => question.sequence !== sequence)
}
