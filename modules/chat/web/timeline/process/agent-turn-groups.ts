import type { ChatMessage, Event } from '../../../../../web/src/rpc/cloud/v1/conversations_pb'

export function messageDisplayText(message?: ChatMessage) {
  if (message?.role === 'user' && message.attachment && message.text) return message.text
  return message?.attachment?.name ?? message?.proposal?.markdown ?? message?.text ?? ''
}

export type AgentTurnGroup = {
  id: string
  targetMessageId: string
  inputMessageId?: string
  prompt: string
  reply: string
}

type TurnMessages = [ChatMessage, ...ChatMessage[]]

function isInput(message: ChatMessage) {
  return message.role === 'user' || message.role === 'channel' || message.role === 'clara'
}

export function buildAgentTurnGroups(messages: ChatMessage[], knownGroups: ReadonlyMap<string, string>, events: readonly Event[] = []) {
  const linkedTurns = new Map<string, TurnMessages>()
  const byMessage = new Map<string, string>()
  const steering = new Map<string, Map<string, ChatMessage[]>>()
  for (const event of events) {
    if (event.kind !== 'steer' || !event.text) continue
    const sends = steering.get(event.turnId) ?? new Map<string, ChatMessage[]>()
    sends.set(event.text, [])
    steering.set(event.turnId, sends)
  }

  for (const message of messages) {
    const input = isInput(message)
    const assistant = message.role === 'assistant' && !message.attachment
    if (!input && !assistant && !message.attachment) continue

    const id = message.turnId || knownGroups.get(message.id) || message.sendKey || message.id
    byMessage.set(message.id, id)
    const batch = input && message.turnId && steering.get(message.turnId)?.get(message.sendKey)
    if (batch) {
      batch.push(message)
      continue
    }
    const group = linkedTurns.get(id)
    if (group) group.push(message)
    else linkedTurns.set(id, [message])
  }

  const entries: AgentTurnGroup[] = Array.from(linkedTurns, ([id, group]) => {
    const [first] = group
    const input = group.find(message => message.role === 'user') ?? group.find(isInput)
    const assistant = group.find(message => message.role === 'assistant' && !message.attachment)
    const attachment = group.find(message => message.role === 'assistant' && message.attachment)
    return {
      id,
      targetMessageId: (input ?? assistant ?? first).id,
      inputMessageId: input?.id,
      prompt: messageDisplayText(input).trim(),
      reply: messageDisplayText(assistant ?? attachment).trim(),
    }
  })
  return { entries, byMessage, steering }
}
