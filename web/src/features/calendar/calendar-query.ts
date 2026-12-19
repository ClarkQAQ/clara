import type { CalendarListQuery } from './calendar-api'
import type { CalendarDate } from '../../shared/lib/calendar-date'
import { calendarRange, type CalendarView } from './calendar-date'
import { CalendarEntryKind, CalendarListScope, CalendarTaskState } from '../../rpc/cloud/v1/calendar_pb'

export const reminderFilters = {
  all: '全部',
  today: '今天',
  open: '未完成',
  completed: '已完成',
  overdue: '已过期',
} as const

export type ReminderFilter = keyof typeof reminderFilters

export function reminderCalendarQuery(date: CalendarDate, view: CalendarView, query: string): CalendarListQuery {
  const kind = CalendarEntryKind.TASK
  if (query) return { scope: CalendarListScope.TASKS, kind, query }
  const { from, until } = calendarRange(date, view)
  return { scope: CalendarListScope.TASKS, kind, fromDate: from.toString(), untilDate: until.toString() }
}

export function reminderListQuery(filter: ReminderFilter, today: CalendarDate, query: string): CalendarListQuery {
  const conditions = { scope: CalendarListScope.TASKS, kind: CalendarEntryKind.TASK, query }
  switch (filter) {
    case 'all': return conditions
    case 'today': return { ...conditions, fromDate: today.toString(), untilDate: today.add({ days: 1 }).toString() }
    case 'open': return { ...conditions, taskState: CalendarTaskState.OPEN }
    case 'completed': return { ...conditions, taskState: CalendarTaskState.COMPLETED }
    case 'overdue': return { ...conditions, taskState: CalendarTaskState.OVERDUE }
  }
}
