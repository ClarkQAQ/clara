import type { ChatMessage } from './rpc/cloud/v1/conversations_pb'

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

export function buildAgentTurnGroups(messages: ChatMessage[], branchAfterMessageSequence: bigint, knownGroups: ReadonlyMap<string, string>) {
  const groups: {messages: TurnMessages; id?: string}[] = []
  const linkedTurns = new Map<string, TurnMessages>()
  let legacy: { messages: TurnMessages; hasReply: boolean } | undefined

  for (const message of messages) {
    const input = isInput(message)
    const assistant = message.role === 'assistant' && !message.attachment
    if (!input && !assistant && !message.attachment) continue

    const groupId = message.turnId || knownGroups.get(message.id)
    if (groupId) {
      legacy = undefined
      const group = linkedTurns.get(groupId)
      if (group) {
        group.push(message)
      } else {
        const first: TurnMessages = [message]
        linkedTurns.set(groupId, first)
        groups.push({messages: first, id: groupId})
      }
      continue
    }

    const crossesBranch = legacy && legacy.messages[0].sequence <= branchAfterMessageSequence &&
      message.sequence > branchAfterMessageSequence
    const sameSend = message.sendKey && legacy?.messages.at(-1)?.sendKey === message.sendKey
    if (!legacy || crossesBranch || (legacy.hasReply && !sameSend && (input || assistant))) {
      const group: TurnMessages = [message]
      legacy = { messages: group, hasReply: assistant }
      groups.push({messages: group})
    } else {
      legacy.messages.push(message)
      legacy.hasReply ||= assistant
    }
  }

  const byMessage = new Map<string, string>()
  const entries: AgentTurnGroup[] = groups.map(({messages: group, id: groupId}) => {
    const [first] = group
    const input = group.find(message => message.role === 'user') ?? group.find(isInput)
    const assistant = group.find(message => message.role === 'assistant' && !message.attachment)
    const attachment = group.find(message => message.role === 'assistant' && message.attachment)
    const id = groupId ?? 'legacy:' + (assistant ?? group.at(-1) ?? first).id
    for (const message of group) byMessage.set(message.id, id)
    return {
      id,
      targetMessageId: (input ?? assistant ?? first).id,
      inputMessageId: input?.id,
      prompt: messageDisplayText(input).trim(),
      reply: messageDisplayText(assistant ?? attachment).trim(),
    }
  })
  return { entries, byMessage }
}
