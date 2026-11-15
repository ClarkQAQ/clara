import type { ChatMessage } from './rpc/clara/v1/conversations_pb'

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

function previewText(message?: ChatMessage) {
  if (!message) return ''
  if (message.role === 'attachment') {
    try {
      const file = JSON.parse(message.text)
      return typeof file?.name === 'string' ? file.name : ''
    } catch {
      return message.text.trim()
    }
  }
  const text = (message.proposal?.markdown ?? message.text).trim()
  return text || message.attachments.map(file => file.name).filter(Boolean).join('、')
}

export function buildAgentTurnGroups(messages: ChatMessage[], branchAfterMessageSequence: bigint, knownGroups: ReadonlyMap<string, string>) {
  const groups: {messages: TurnMessages; id?: string}[] = []
  const linkedTurns = new Map<string, TurnMessages>()
  let legacy: { messages: TurnMessages; hasReply: boolean } | undefined

  for (const message of messages) {
    const input = isInput(message)
    const assistant = message.role === 'assistant'
    if (!input && !assistant && message.role !== 'attachment') continue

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
    if (!legacy || crossesBranch || (legacy.hasReply && (input || assistant))) {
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
    const assistant = group.find(message => message.role === 'assistant')
    const attachment = group.find(message => message.role === 'attachment')
    const id = groupId ?? 'legacy:' + (assistant ?? group.at(-1) ?? first).id
    for (const message of group) byMessage.set(message.id, id)
    return {
      id,
      targetMessageId: (input ?? assistant ?? first).id,
      inputMessageId: input?.id,
      prompt: previewText(input),
      reply: previewText(assistant ?? (input ? undefined : attachment)),
    }
  })
  return { entries, byMessage }
}
