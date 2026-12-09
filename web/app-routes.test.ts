import { describe, expect, test } from 'bun:test'
import { adminPath, adminSection } from './src/admin-route'
import { appPages, isAppPage } from './src/app-routes'
import { calendarPath, calendarSectionAt } from './src/calendar-route'
import { knowledgePath, knowledgeRoute } from './src/knowledge-route'
import { shareInvitePath, shareInviteToken, shareLoginReturnToken, sharedStoragePath, sharedStorageRoute } from './src/share-route'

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

  test('serves the invitation and its shared storage destinations as app pages', () => {
    const token = 'A'.repeat(43)
    const invite = new URL(shareInvitePath(token), 'https://clara.example')
    expect(isAppPage(invite.pathname)).toBe(true)
    expect(shareInviteToken(invite.pathname + '/', invite.hash)).toBe(token)
    expect(shareInviteToken('/', invite.hash)).toBeUndefined()
    expect(shareInviteToken('/share', '#invite=short')).toBeUndefined()
    expect(sharedStorageRoute(sharedStoragePath())).toEqual({})
    expect(isAppPage(sharedStoragePath('102') + '/')).toBe(true)
    expect(sharedStorageRoute(sharedStoragePath('102') + '/')).toEqual({entryId: '102'})
    expect(sharedStorageRoute('/spaces/shared/%2F')).toBeUndefined()
  })

  test('restores an invitation only after a valid OIDC callback on the home page', () => {
    const token = 'A'.repeat(43)
    const auth = '#auth=' + '0'.repeat(64)
    expect(shareLoginReturnToken('/', auth, token)).toBe(token)
    expect(shareLoginReturnToken('/', '#auth-error=oidc_sign_in_failed', token)).toBe(token)
    expect(shareLoginReturnToken('/desktop/authorize', auth, token)).toBeUndefined()
    expect(shareLoginReturnToken('/', '#auth=invalid', token)).toBeUndefined()
    expect(shareLoginReturnToken('/', auth, 'https://other.example')).toBeUndefined()
  })

  test('unknown paths, API requests, and assets bypass the app entry', () => {
    expect(calendarSectionAt('/calendar/reminders/extra')).toBeUndefined()
    for (const path of ['/calendar/extra', '/calendar/reminders/extra', '/admin/unknown', '/spaces/team/notes', '/api/calendar', '/assets/missing.js']) {
      expect(isAppPage(path)).toBe(false)
    }
  })
})
