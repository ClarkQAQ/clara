import { watchPage } from '../../../../web/src/shared/api/page-events'
import { type Event } from '../../../../web/src/rpc/cloud/v1/conversations_pb'

export type TimelineSubscriber = (id: string, after: bigint, signal: AbortSignal) => AsyncIterable<Event | bigint>

export const subscribeTimeline: TimelineSubscriber = (id, after, signal) => watchPage('timeline', {id, after}, signal)
