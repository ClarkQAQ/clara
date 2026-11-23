import { describe, expect, test } from 'bun:test'
import { adminPath, adminSection } from './src/admin-route'
import { appPages, isAppPage } from './src/app-routes'
import { knowledgePath, knowledgeRoute } from './src/knowledge-route'

describe('direct page routes', () => {
  test('home, calendar, admin, and knowledge spaces share route definitions', () => {
    const route = {spaceId: 'team_01', pageId: 'notes.2'}
    const page = knowledgePath(route)
    expect(knowledgeRoute(page + '/')).toEqual(route)
    expect(knowledgeRoute(knowledgePath({view: 'trash'}))).toEqual({view: 'trash'})
    expect(adminSection(adminPath('diagnostics') + '/')).toBe('diagnostics')

    for (const path of ['/', '/calendar', '/calendar/', '/admin', '/admin/diagnostics', '/spaces', page]) {
      expect(isAppPage(path)).toBe(true)
    }
    expect(appPages.calendar).toBe('/calendar')
  })

  test('unknown paths, API requests, and assets bypass the app entry', () => {
    for (const path of ['/calendar/extra', '/admin/unknown', '/spaces/team/notes', '/api/calendar', '/assets/missing.js']) {
      expect(isAppPage(path)).toBe(false)
    }
  })
})
