import { createClient } from '@connectrpc/connect'
import { rpcTransport } from '../../../web/src/shared/api/api'
import { CalendarListScope, CalendarService, type ListCalendarEntriesRequest } from '../../../web/src/rpc/cloud/v1/calendar_pb'

export const calendarApi = createClient(CalendarService, rpcTransport)

export type CalendarListQuery = Pick<ListCalendarEntriesRequest, 'scope'> &
  Partial<Pick<ListCalendarEntriesRequest, 'fromDate' | 'untilDate' | 'kind' | 'taskState' | 'query'>>

export async function loadCalendar(query: CalendarListQuery, signal: AbortSignal, cursor = '') {
  const result = await calendarApi.listCalendarEntries({ ...query, cursor, limit: 100 }, { signal })
  if (query.scope !== CalendarListScope.RANGE) return result
  const entries = new Map(result.entries.map(entry => [entry.id, entry]))
  let nextCursor = result.nextCursor
  while (nextCursor && !signal.aborted) {
    const page = await calendarApi.listCalendarEntries({ ...query, cursor: nextCursor, limit: 100 }, { signal })
    for (const entry of page.entries) entries.set(entry.id, entry)
    nextCursor = page.nextCursor
  }
  return { ...result, entries: [...entries.values()], nextCursor }
}

export type CalendarOperation = { signature: string; id: string }

export function calendarOperation(value: unknown, pending?: CalendarOperation): CalendarOperation {
  const signature = JSON.stringify(value, (_, part) => typeof part === 'bigint' ? part.toString() : part)
  return pending?.signature === signature ? pending : { signature, id: crypto.randomUUID() }
}
