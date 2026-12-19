import { appPages, canonicalPagePath } from '../../app/routing/app-routes'

const calendarPaths = { calendar: appPages.calendar, reminders: appPages.reminders } as const

export type CalendarSection = keyof typeof calendarPaths

export function calendarPath(section: CalendarSection) {
  return calendarPaths[section]
}

export function calendarSectionAt(pathname: string): CalendarSection | undefined {
  const path = canonicalPagePath(pathname)
  if (path === calendarPaths.calendar) return 'calendar'
  if (path === calendarPaths.reminders) return 'reminders'
  return undefined
}
