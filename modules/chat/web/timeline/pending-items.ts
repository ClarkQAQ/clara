import type { ConversationActivity } from '../../../../web/src/rpc/cloud/v1/conversations_pb'
import { t } from '../../../../web/src/shared/i18n'

const labels = {
  plan: 'chat.pending.plan', question: 'chat.pending.question',
  delivery: 'chat.pending.delivery', device: 'chat.pending.device',
} as const

export type PendingItem = { id: string; kind: keyof typeof labels; key: string }

export function pendingItems(activity: ConversationActivity): PendingItem[] {
  const {id, pendingPlanId, blockingQuestions, interruptedDeliveries, uncertainDeviceTurns} = activity
  const items: PendingItem[] = []
  for (const sequence of blockingQuestions) items.push({id, kind: 'question', key: String(sequence)})
  if (pendingPlanId) items.push({id, kind: 'plan', key: pendingPlanId})
  for (const key of interruptedDeliveries) items.push({id, kind: 'delivery', key})
  for (const key of uncertainDeviceTurns) items.push({id, kind: 'device', key})
  return items
}

export function pendingLabel(item: PendingItem) {
  return t(labels[item.kind])
}

export function matchesItem(a: PendingItem, b: PendingItem) {
  return a.id === b.id && a.kind === b.kind && a.key === b.key
}
