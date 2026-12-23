import { useCallback, useLayoutEffect, useRef, useState } from 'react'
import { isActiveTurn } from '../chat/timeline/process/agent-execution'
import type { ChatMessage, MessageQueue, Turn } from '../../rpc/cloud/v1/conversations_pb'

export type ReceiptText = 'delivered' | 'read'
type Receipt = { text?: ReceiptText; until: number; missingUntil?: number; earlierReply?: bigint }
type VisibleReceipt = { text: ReceiptText; queued: boolean }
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
  const [receipts, setReceipts] = useState<ReadonlyMap<string, VisibleReceipt>>(() => new Map())
  const subscription = Math.max(1, connectionEpoch)

  const update = useCallback(function update() {
    const current = session.current
    const shown = new Map<string, VisibleReceipt>()
    if (current) {
      window.clearTimeout(current.timer)
      const { messages, turns, queue } = timeline.current
      const now = performance.now()
      let deadline = Infinity
      for (const [id, receipt] of current.pending) {
        const message = messages.find(item => item.id === id)
        const queued = queue?.messages.some(item => item.id === id) ?? false
        if (!message && !queued) {
          // A queue action can remove its item before the timeline reports the promoted message.
          receipt.missingUntil ??= now + receiptDuration
          if (receipt.missingUntil <= now) current.pending.delete(id)
          else deadline = Math.min(deadline, receipt.missingUntil)
          continue
        }
        receipt.missingUntil = undefined
        if (message && !queued) {
          const turn = turns.find(turn => turn.id === message.turnId)
          if ((turn && !isActiveTurn(turn)) || hasReply(message, messages, receipt)) {
            current.pending.delete(id)
            continue
          }
          if (message.deliveryState === 'read' && receipt.text !== 'read') {
            receipt.text = 'read'
            receipt.until = now + receiptDuration
          }
        }
        if (receipt.until <= now) {
          if (receipt.text === 'read') current.pending.delete(id)
          else receipt.text = undefined
          continue
        }
        if (receipt.text) {
          shown.set(id, { text: receipt.text, queued })
          deadline = Math.min(deadline, receipt.until)
        }
      }
      if (Number.isFinite(deadline)) current.timer = window.setTimeout(update, deadline - now)
    }
    setReceipts(previous => previous.size === shown.size && [...shown].every(([id, value]) =>
      previous.get(id)?.text === value.text && previous.get(id)?.queued === value.queued) ? previous : shown)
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
      current.pending.set(id, { text: 'delivered', until: performance.now() + receiptDuration })
      update()
    }
  }

  return { receipts, startSend }
}
