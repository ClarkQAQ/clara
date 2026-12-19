import { type ChatMessage, type ContextOperation, type Event, type GetTimelineResponse, MessageFeedback } from '../../../rpc/cloud/v1/conversations_pb'
import type { ClaraMessageReactionState } from '../../../rpc/cloud/v1/resident_pb'

export type TimelineTitle = Pick<GetTimelineResponse, 'title' | 'titlePending'>

export type FeedbackState = Pick<ChatMessage, 'feedback' | 'feedbackRevision'>
export type ClaraReactionState = Pick<ClaraMessageReactionState, 'messageId' | 'userEmoji' | 'claraEmoji' | 'version'>

export type Timeline = Pick<GetTimelineResponse, 'messages' | 'turns' | 'hasOlder' | 'queue' | 'contextOperations' | 'turnFiles' | 'timelineRevision' | 'retryTurnId' | 'retryMessageId' | 'editableInput' | 'plan' | 'pendingPlan'> & {
  events: Event[]; pendingQuestions: Event[]; planMode?: boolean; playbackEpoch: number; liveTurns: Set<string>; liveMessages: Set<string>
  connectionEpoch: number; branchAfterMessageSequence?: bigint; oldestPagedSequence?: bigint
  feedbackUpdates: ReadonlyMap<string, FeedbackState>
  recoveryPending: boolean
  heartbeatRunning: boolean
}
export type ExecutionSnapshot = Pick<GetTimelineResponse, 'turns' | 'contextOperations'>
export type TimelineRefresh = {resolve: (snapshot?: ExecutionSnapshot) => void}

export function mergeMessageFeedback(message: ChatMessage, update?: FeedbackState): ChatMessage {
  if (!update || update.feedbackRevision <= message.feedbackRevision) return message
  return {...message, feedback: update.feedback, feedbackRevision: update.feedbackRevision, disliked: update.feedback === MessageFeedback.NEGATIVE}
}

export function mergeTurnFiles(first: Timeline['turnFiles'], second: Timeline['turnFiles']) {
  const byGroup = new Map(first.map(group => [group.groupId, group]))
  for (const group of second) {
    const prior = byGroup.get(group.groupId)
    byGroup.set(group.groupId, prior?.messageIds.length && group.messageIds.length
      ? {...group, messageIds: [...new Set([...prior.messageIds, ...group.messageIds])]}
      : group)
  }
  return [...byGroup.values()]
}

export function mergeEvents(first: Event[], second: Event[]) {
  const bySequence = new Map([...first, ...second].map(event => [event.sequence, event]))
  return [...bySequence.values()].sort((a, b) => a.sequence < b.sequence ? -1 : 1)
}

export function mergeContextOperations(first: ContextOperation[], second: ContextOperation[]) {
  const byId = new Map([...first, ...second].map(operation => [operation.id, operation]))
  return [...byId.values()].sort((a, b) => {
    if (a.afterMessageSequence !== b.afterMessageSequence) return a.afterMessageSequence < b.afterMessageSequence ? -1 : 1
    return a.sequence < b.sequence ? -1 : a.sequence > b.sequence ? 1 : 0
  })
}

export function isDraftEvent(event: Event) {
  return event.kind === 'text.delta' || event.kind === 'reasoning.preview'
}
