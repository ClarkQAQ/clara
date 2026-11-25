import { describe, expect, test } from 'bun:test'
import { create, type MessageInitShape } from '@bufbuild/protobuf'
import {
  calendarDate, calendarDays, calendarEntriesByDay, calendarLocalInput, calendarMonthTiles, calendarMonthWeeks,
  calendarParseLocal, calendarRange, calendarShift, calendarTimedTiles,
} from './src/calendar-date'
import { CalendarEntryKind, CalendarEntrySchema, CalendarTimingSchema } from './src/rpc/clara/v1/calendar_pb'

function entry(id: string, value: MessageInitShape<typeof CalendarTimingSchema>['value'], kind = CalendarEntryKind.EVENT) {
  return create(CalendarEntrySchema, { id, data: { title: id, kind, timing: { value } } })
}

function instant(iso: string) {
  return BigInt(Date.parse(iso))
}

function timed(id: string, from: string, until: string) {
  return entry(id, { case: 'timedEvent', value: { startAt: instant(from), endAt: instant(until) } })
}

describe('calendar civil dates', () => {
  test('shows complete Monday-first weeks and handles leap dates', () => {
    const date = calendarDate('2028-02-29')
    const month = calendarMonthWeeks(date)
    expect(month).toHaveLength(5)
    expect(month[0][0].toString()).toBe('2028-01-31')
    expect(month.at(-1)?.at(-1)?.toString()).toBe('2028-03-05')
    expect(calendarShift(date, 'year', 1).toString()).toBe('2029-02-28')
    expect(calendarRange(calendarDate('2026-01-01'), 'week').from.toString()).toBe('2025-12-29')
  })

  test('uses date-only items unchanged across zones and treats every end as exclusive', () => {
    const days = calendarDays(calendarDate('2026-11-24'), 3)
    const entries = [
      entry('all-day', { case: 'allDayEvent', value: { startDate: '2026-11-24', endDate: '2026-11-26' } }),
      entry('closure', { case: 'allDayEvent', value: { startDate: '2026-11-25', endDate: '2026-11-26' } }),
      timed('overnight', '2026-11-24T15:00:00Z', '2026-11-25T16:00:00Z'),
    ]
    const shanghai = calendarEntriesByDay(entries, days, 'Asia/Shanghai')
    const honolulu = calendarEntriesByDay(entries, days, 'Pacific/Honolulu')
    expect(shanghai.get('2026-11-24')?.map(item => item.id)).toEqual(['all-day', 'overnight'])
    expect(shanghai.get('2026-11-25')?.map(item => item.id)).toEqual(['all-day', 'closure', 'overnight'])
    expect(honolulu.get('2026-11-25')?.map(item => item.id)).toEqual(['all-day', 'closure', 'overnight'])
    expect(shanghai.get('2026-11-26')).toEqual([])
  })

  test('includes a short visit to the next date across a historical midnight rollback', () => {
    const days = calendarDays(calendarDate('2009-10-31'), 2)
    const event = timed('historic event', '2009-11-01T02:29:00Z', '2009-11-01T02:32:00Z')
    const zone = 'America/St_Johns'
    const daysWithEvent = calendarEntriesByDay([event], days, zone)
    expect(daysWithEvent.get('2009-10-31')).toEqual([event])
    expect(daysWithEvent.get('2009-11-01')).toEqual([event])
    expect(calendarTimedTiles(days[0], [event], zone)).toHaveLength(2)
    expect(calendarTimedTiles(days[1], [event], zone)).toHaveLength(1)
  })

  test('rejects a skipped wall-clock time and preserves the existing repeated instant', () => {
    const zone = 'America/New_York'
    expect(() => calendarParseLocal('2026-03-08T02:30', zone)).toThrow('\u590F\u4EE4\u65F6')
    const first = instant('2026-11-01T05:30:00Z')
    const second = instant('2026-11-01T06:30:17Z')
    expect(calendarLocalInput(second, zone)).toBe('2026-11-01T01:30')
    expect(calendarParseLocal('2026-11-01T01:30', zone, second)).toBe(second)
    expect(calendarParseLocal('2026-11-01T01:30', zone)).toBe(first)
  })
})

describe('calendar grid layout', () => {
  test('omits both date-only and timed reminders from event grids', () => {
    const day = calendarDate('2026-11-25')
    const reminders = [
      entry('dated reminder', { case: 'dueDate', value: day.toString() }, CalendarEntryKind.TASK),
      entry('timed reminder', { case: 'dueAt', value: instant('2026-11-25T09:00:00Z') }, CalendarEntryKind.TASK),
    ]
    expect(calendarEntriesByDay(reminders, [day], 'UTC').get(day.toString())).toEqual([])
    expect(calendarTimedTiles(day, reminders, 'UTC')).toEqual([])
  })

  test('spans consecutive days and counts overflow for each covered date', () => {
    const days = calendarDays(calendarDate('2026-11-23'), 7)
    const entries = [
      entry('all-day', { case: 'allDayEvent', value: { startDate: '2026-11-24', endDate: '2026-11-27' } }),
      timed('covered event', '2026-11-24T01:00:00Z', '2026-11-24T03:00:00Z'),
    ]
    const byDay = calendarEntriesByDay(entries, days, 'Asia/Shanghai')
    const { tiles, overflow } = calendarMonthTiles(days, byDay, 1)
    expect(tiles.map(({ left, right, entry }) => [left, right, entry.id])).toEqual([[1, 4, 'all-day']])
    expect(overflow).toEqual([0, 1, 0, 0, 0, 0, 0])
  })

  test('assigns overlapping events separate columns within each time cluster', () => {
    const day = calendarDate('2026-11-24')
    const tiles = calendarTimedTiles(day, [
      timed('first event', '2026-11-24T09:00:00Z', '2026-11-24T11:00:00Z'),
      timed('overlapping event', '2026-11-24T10:00:00Z', '2026-11-24T12:00:00Z'),
      timed('last event', '2026-11-24T12:00:00Z', '2026-11-24T13:00:00Z'),
    ], 'UTC')
    expect(tiles.map(({ column, columns }) => [column, columns])).toEqual([[0, 2], [1, 2], [0, 1]])
  })
})
