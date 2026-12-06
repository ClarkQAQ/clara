import { describe, expect, test } from 'bun:test'
import { adminPath, adminSection } from './src/admin-route'
import { appPages, isAppPage } from './src/app-routes'
import { calendarPath, calendarSectionAt } from './src/calendar-route'
import { knowledgePath, knowledgeRoute } from './src/knowledge-route'

describe('direct page routes', () => {
  test('home, calendar, admin, and knowledge spaces share route definitions', () => {
    const route = {spaceId: 'team_01', pageId: 'notes.2'}
    const page = knowledgePath(route)
    expect(knowledgeRoute(page + '/')).toEqual(route)
    expect(knowledgeRoute(knowledgePath({view: 'trash'}))).toEqual({view: 'trash'})
    expect(adminSection(adminPath('diagnostics') + '/')).toBe('diagnostics')
    expect(adminSection(adminPath('backup') + '/')).toBe('backup')

    for (const path of ['/', '/calendar', '/calendar/', '/admin', '/admin/diagnostics', '/admin/backup', '/spaces', page]) {
      expect(isAppPage(path)).toBe(true)
    }
    expect(appPages.calendar).toBe('/calendar')
  })

  test('resolves separate calendar and reminder destinations from the shared manifest', () => {
    expect(calendarSectionAt(calendarPath('calendar'))).toBe('calendar')
    expect(calendarPath('reminders')).toBe('/calendar/reminders')
    expect(calendarSectionAt('/calendar/reminders/')).toBe('reminders')
    expect(isAppPage('/calendar/reminders')).toBe(true)
    expect(isAppPage('/calendar/reminders/')).toBe(true)
  })

  test('serves the desktop browser authorization page separately from its API', () => {
    expect(appPages.desktopAuthorize).toBe('/desktop/authorize')
    expect(isAppPage('/desktop/authorize')).toBe(true)
    expect(isAppPage('/api/desktop/authorize')).toBe(false)
  })

  test('unknown paths, API requests, and assets bypass the app entry', () => {
    expect(calendarSectionAt('/calendar/reminders/extra')).toBeUndefined()
    for (const path of ['/calendar/extra', '/calendar/reminders/extra', '/admin/unknown', '/spaces/team/notes', '/api/calendar', '/assets/missing.js']) {
      expect(isAppPage(path)).toBe(false)
    }
  })
})
