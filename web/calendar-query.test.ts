import { describe, expect, test } from 'bun:test'
import { calendarDate } from './src/calendar-date'
import { calendarEventQuery, reminderFilters, reminderListQuery, type ReminderFilter } from './src/calendar-query'
import { CalendarEntryKind, CalendarListScope, CalendarTaskState } from './src/rpc/cloud/v1/calendar_pb'

const today = calendarDate('2026-12-31')

describe('calendar and reminder queries', () => {
  test('limits calendar ranges and calendar searches to events', () => {
    expect(calendarEventQuery(today, 'day', '')).toEqual({
      scope: CalendarListScope.RANGE, kind: CalendarEntryKind.EVENT, fromDate: '2026-12-31', untilDate: '2027-01-01',
    })
    expect(calendarEventQuery(today, 'month', 'meeting')).toEqual({
      scope: CalendarListScope.SEARCH, kind: CalendarEntryKind.EVENT, query: 'meeting',
    })
  })

  test('applies the same reminder filters with and without search', () => {
    const cases = [
      ['all', {}],
      ['today', { fromDate: '2026-12-31', untilDate: '2027-01-01' }],
      ['open', { taskState: CalendarTaskState.OPEN }],
      ['completed', { taskState: CalendarTaskState.COMPLETED }],
      ['overdue', { taskState: CalendarTaskState.OVERDUE }],
    ] as const satisfies ReadonlyArray<readonly [ReminderFilter, object]>
    expect(Object.keys(reminderFilters)).toEqual(cases.map(([filter]) => filter))
    for (const [filter, conditions] of cases) {
      for (const query of ['', 'meeting']) {
        expect(reminderListQuery(filter, today, query)).toEqual({
          scope: CalendarListScope.TASKS, kind: CalendarEntryKind.TASK, query, ...conditions,
        })
      }
    }
  })
})
