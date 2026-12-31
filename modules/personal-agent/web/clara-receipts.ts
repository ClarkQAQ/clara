import { useCallback, useLayoutEffect, useRef, useState } from 'react'
import { isActiveTurn } from '@clara/chat/web/timeline/process/agent-execution'
import type { ChatMessage, MessageQueue, Turn } from '../../../web/src/rpc/cloud/v1/conversations_pb'

export type ReceiptText = 'delivered' | 'read'
type Receipt = { text?: ReceiptText; until: number; missingUntil?: number; earlierReply?: bigint }
type ReceiptSession = { pending: Map<string, Receipt>; timer?: number }
type Timeline = { messages: ChatMessage[]; turns: Turn[]; queue?: MessageQueue }

const receiptDuration = 1500

export function findClaraReply(message: ChatMessage, messages: readonly ChatMessage[]) {
  const targets = new Set(messages.filter(item => item.sendKey === message.id).map(item => item.id))
  targets.add(message.id)
  return messages.findLast(item => item.role === 'assistant' && item.channelId === 'web' && item.sendKey === item.id &&
    item.sequence > message.sequence && (item.replyTo ? targets.has(item.replyTo) : item.turnId === message.turnId))
}

function hasReply(message: ChatMessage, messages: ChatMessage[], receipt: Receipt) {
  const reply = findClaraReply(message, messages)
  if (!reply) return false
  if (reply.replyTo) return true
  if (message.deliveryState === 'read') return receipt.earlierReply === undefined || reply.sequence > receipt.earlierReply
  receipt.earlierReply = reply.sequence
  return false
}

export function useClaraReceipts(active: boolean, connectionEpoch: number, messages: ChatMessage[], turns: Turn[], queue?: MessageQueue) {
  const session = useRef<ReceiptSession>(undefined)
  const timeline = useRef<Timeline>({ messages, turns, queue })
  const [receipts, setReceipts] = useState<ReadonlyMap<string, ReceiptText>>(() => new Map())
  const subscription = Math.max(1, connectionEpoch)

  const update = useCallback(function update() {
    const current = session.current
    const shown = new Map<string, ReceiptText>()
    if (current) {
      window.clearTimeout(current.timer)
      const { messages, turns, queue } = timeline.current
      const now = performance.now()
      let deadline = Infinity
      const queued = new Set(queue?.messages.filter(item => item.role === 'user').map(item => item.id))
      for (const id of queued) {
        if (!current.pending.has(id)) current.pending.set(id, {until: 0})
      }
      for (const [id, receipt] of current.pending) {
        if (queued.has(id)) {
          receipt.missingUntil = undefined
          continue
        }
        const message = messages.find(item => item.id === id)
        if (!message) {
          // A queue action can remove its item before the timeline reports the promoted message.
          receipt.missingUntil ??= now + receiptDuration
          if (receipt.missingUntil <= now) current.pending.delete(id)
          else deadline = Math.min(deadline, receipt.missingUntil)
          continue
        }
        receipt.missingUntil = undefined
        const turn = turns.find(turn => turn.id === message.turnId)
        if ((turn && !isActiveTurn(turn)) || hasReply(message, messages, receipt)) {
          current.pending.delete(id)
          continue
        }
        if (!receipt.text || (message.deliveryState === 'read' && receipt.text !== 'read')) {
          receipt.text = message.deliveryState === 'read' ? 'read' : 'delivered'
          receipt.until = now + receiptDuration
        }
        if (receipt.until <= now) {
          if (receipt.text === 'read') current.pending.delete(id)
          continue
        }
        shown.set(id, receipt.text)
        deadline = Math.min(deadline, receipt.until)
      }
      if (Number.isFinite(deadline)) current.timer = window.setTimeout(update, deadline - now)
    }
    setReceipts(previous => previous.size === shown.size && [...shown].every(([id, value]) =>
      previous.get(id) === value) ? previous : shown)
  }, [])

  useLayoutEffect(() => {
    if (!active) return
    const current: ReceiptSession = { pending: new Map() }
    session.current = current
    return () => {
      window.clearTimeout(current.timer)
      session.current = undefined
    }
  }, [active, subscription])

  useLayoutEffect(() => {
    timeline.current = { messages, turns, queue }
    update()
  }, [active, subscription, messages, turns, queue, update])

  function startSend() {
    const current = session.current
    return (id: string) => {
      if (!id || !current || current !== session.current || current.pending.has(id)) return
      current.pending.set(id, {until: 0})
      update()
    }
  }

  return { receipts, startSend }
}
