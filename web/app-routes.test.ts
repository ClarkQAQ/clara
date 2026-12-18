import { describe, expect, test } from 'bun:test'
import { adminNavGroups, adminPath, adminSection } from './src/admin-route'
import { appPages, isAppPage } from './src/app-routes'
import { calendarPath, calendarSectionAt } from './src/calendar-route'
import { knowledgePath, knowledgeRoute } from './src/knowledge-route'
import { libraryFilePathID } from './src/library-id'
import {
  billingSections, deviceSettingsPath, deviceSettingsTarget, isManagementPath, isSecuritySubpage, managementLoginReturnPath,
  passwordSettingsAction, securityPageTitles, settingsPageSection, settingsPath, settingsSection, workspaceReturnPath,
} from './src/settings-route'
import { shareInvitePath, shareInviteToken, shareLoginReturnToken, sharedStoragePath, sharedStorageRoute } from './src/share-route'

const fileID = 'libfile_01h2xcejqtf2nbrexx3vqjhp41'
const folderID = 'libfile_6r4gzcb060hjssvs1vyak7f3q5'

describe('direct page routes', () => {
  test('device links distinguish connection types and preserve installation IDs', () => {
    for (const kind of ['ssh', 'desktop']) {
      const id = 'dev/a+b&x'
      const url = new URL(deviceSettingsPath({kind, id, name: '设备'}), 'https://clara.test')
      expect(settingsSection(url.pathname)).toBe('devices')
      expect(deviceSettingsTarget(url.search)).toEqual({kind, id})
    }
    expect(deviceSettingsTarget('?keys=test')).toBeUndefined()
  })

  test('usage has its own settings page and transaction links belong to billing', () => {
    expect(billingSections.map(tab => tab.id)).toEqual(['subscription', 'usage', 'balance', 'orders', 'redemptions'])
    for (const {id: tab} of billingSections) {
      const path = '/settings/' + tab
      expect(settingsPath(tab)).toBe(path)
      expect(isAppPage(path)).toBe(true)
      expect(settingsSection(path + '/')).toBe(tab)
      expect(settingsPageSection(tab)).toBe(tab === 'usage' ? 'usage' : 'subscription')
    }
    expect(settingsPageSection('devices')).toBe('devices')
  })

  test('model feedback and logs share a section, audit belongs to system', () => {
    expect(adminNavGroups.map(group => group.items.map(([key]) => key))).toEqual([
      ['accounts'], ['channels', 'models', 'toolChannels', 'requests', 'feedback'],
      ['subscriptions', 'balances', 'redemptionCodes', 'orders'], ['settings', 'blobs', 'backup', 'diagnostics', 'audit'],
    ])
    expect(adminNavGroups[1].items.map(([, label]) => label)).toEqual(['渠道管理', '模型管理', '工具管理', '请求日志', '回复评价'])
    expect(adminNavGroups[3].items.find(([key]) => key === 'blobs')?.[1]).toBe('文件管理')
  })

  test('billing administration pages have independent destinations', () => {
    for (const section of ['subscriptions', 'balances', 'redemptionCodes', 'orders'] as const) {
      const path = adminPath(section)
      expect(adminSection(path + '/')).toBe(section)
      expect(isAppPage(path)).toBe(true)
      expect(isManagementPath(path)).toBe(true)
    }
  })

  test('home, calendar, admin, and knowledge spaces share route definitions', () => {
    const route = {spaceId: 'team_01', pageId: 'notes.2'}
    const page = knowledgePath(route)
    expect(knowledgeRoute(page + '/')).toEqual(route)
    expect(knowledgeRoute(knowledgePath({view: 'trash'}))).toEqual({view: 'trash'})
    expect(adminSection(adminPath('diagnostics') + '/')).toBe('diagnostics')
    expect(adminSection(adminPath('backup') + '/')).toBe('backup')
    expect(adminSection('/admin/blobs')).toBe('blobs')
    expect(isManagementPath('/admin/blobs')).toBe(true)

    for (const path of ['/', '/reminders/calendar', '/reminders/calendar/', '/admin', '/admin/diagnostics', '/admin/backup', '/spaces', page]) {
      expect(isAppPage(path)).toBe(true)
    }
    expect(appPages.calendar).toBe('/reminders/calendar')
  })

  test('resolves separate calendar and reminder destinations from the shared manifest', () => {
    expect(calendarSectionAt(calendarPath('calendar'))).toBe('calendar')
    expect(calendarPath('reminders')).toBe('/reminders')
    expect(calendarSectionAt('/reminders/')).toBe('reminders')
    expect(isAppPage('/reminders')).toBe(true)
    expect(isAppPage('/reminders/')).toBe(true)
  })

  test('serves the desktop browser authorization page separately from its API', () => {
    expect(appPages.desktopAuthorize).toBe('/desktop/authorize')
    expect(isAppPage('/desktop/authorize')).toBe(true)
    expect(isAppPage('/api/desktop/authorize')).toBe(false)
  })

  test('serves settings pages and restores workspace links from management', () => {
    expect(settingsSection('/settings')).toBe('general')
    expect(settingsSection('/settings/account/')).toBe('account')
    expect(settingsPath('security')).toBe('/settings/security')
    for (const path of ['/settings', settingsPath('account'), settingsPath('security'), settingsPath('archive')]) {
      expect(isAppPage(path)).toBe(true)
      expect(isManagementPath(path)).toBe(true)
    }
    const origin = 'https://clara.example'
    for (const path of ['/#chat=chat_01', `/spaces?folder=${folderID}&file=${fileID}`, `/spaces/team/pages/notes.2?file=${fileID}`, '/reminders/calendar']) {
      expect(workspaceReturnPath(path, origin)).toBe(path)
    }
    for (const path of ['/admin/accounts', '/settings/security', '/share#invite=a', '/desktop/authorize', '//example.org', '/not-a-page']) {
      expect(workspaceReturnPath(path, origin)).toBeUndefined()
    }
  })

  test('the password link shares the security page and discovery bypasses the app shell', () => {
    const path = settingsPath('securityPassword')
    expect(path).toBe('/settings/security/password')
    expect(isAppPage(path)).toBe(true)
    expect(isManagementPath(path)).toBe(true)
    expect(settingsSection(path)).toBe('securityPassword')
    expect(settingsSection(path + '/')).toBe('securityPassword')
    expect(settingsPageSection('securityPassword')).toBe('security')
    expect(isAppPage('/.well-known/change-password')).toBe(false)
    expect(isAppPage('/.well-known/resource-that-should-not-exist-whose-status-code-should-not-be-200')).toBe(false)
  })

  test('the password link survives both OIDC sign-in and a failed attempt followed by a retry', () => {
    const path = settingsPath('securityPassword')
    expect(managementLoginReturnPath(path, false)).toBe(path)
    expect(managementLoginReturnPath(path, true)).toBe(path)
    expect(managementLoginReturnPath('/admin/accounts', false)).toBe('/admin/accounts')
    expect(managementLoginReturnPath('/admin/accounts', true)).toBeUndefined()
    expect(managementLoginReturnPath('/unknown', false)).toBeUndefined()
    expect(managementLoginReturnPath(null, true)).toBeUndefined()
  })

  test('the password link and button offer the same action for each sign-in state', () => {
    const email = 'user@example.test'
    expect(passwordSettingsAction(email)).toBeUndefined()
    expect(passwordSettingsAction(email, {allowChanges: true, hasPassword: true})).toBe('change')
    expect(passwordSettingsAction(email, {allowChanges: true, hasPassword: false})).toBe('add')
    expect(passwordSettingsAction('', {allowChanges: true, hasPassword: false})).toBeUndefined()
    expect(passwordSettingsAction(email, {allowChanges: false, hasPassword: true})).toBeUndefined()
    expect(passwordSettingsAction(email, {allowChanges: false, hasPassword: false})).toBeUndefined()
  })

  test('serves each account security subpage as a settings destination', () => {
    for (const [section, path] of [
      ['securityPasskeys', '/settings/security/passkeys'],
      ['securitySessions', '/settings/security/sessions'],
      ['securityHistory', '/settings/security/history'],
    ] as const) {
      expect(settingsSection(path + '/')).toBe(section)
      expect(settingsPath(section)).toBe(path)
      expect(isAppPage(path)).toBe(true)
      expect(isManagementPath(path)).toBe(true)
      expect(isSecuritySubpage(section)).toBe(true)
      expect(securityPageTitles[section]).toBeTruthy()
    }
    expect(isSecuritySubpage('security')).toBe(false)
    expect(settingsSection('/settings/security/api-key/')).toBe('security')
    expect(isAppPage('/settings/security/api-key')).toBe(true)
  })

  test('serves the invitation and its shared storage destinations as app pages', () => {
    const token = 'A'.repeat(43)
    const invite = new URL(shareInvitePath(token), 'https://clara.example')
    expect(isAppPage(invite.pathname)).toBe(true)
    expect(shareInviteToken(invite.pathname + '/', invite.hash)).toBe(token)
    expect(shareInviteToken('/', invite.hash)).toBeUndefined()
    expect(shareInviteToken('/share', '#invite=short')).toBeUndefined()
    expect(sharedStorageRoute(sharedStoragePath())).toEqual({})
    expect(isAppPage(sharedStoragePath(fileID) + '/')).toBe(true)
    expect(sharedStorageRoute(sharedStoragePath(fileID) + '/')).toEqual({entryId: fileID})
    expect(sharedStorageRoute('/spaces/shared/%2F')).toBeUndefined()
  })

  test('uses libfile IDs in links to files and folders and rejects numeric IDs', () => {
    expect(isAppPage('/spaces', `?file=${fileID}&folder=${folderID}`)).toBe(true)
    expect(isAppPage('/spaces', '?file=102')).toBe(false)
    expect(isAppPage('/spaces', `?file=${fileID}&folder=29`)).toBe(false)
    expect(workspaceReturnPath('/spaces?file=102', 'https://clara.example')).toBeUndefined()
    expect(isAppPage('/spaces/shared/102')).toBe(false)
    expect(sharedStorageRoute('/spaces/shared/102')).toBeUndefined()
    expect(libraryFilePathID(`/mnt/files/${fileID}/report.txt`)).toBe(fileID)
    expect(libraryFilePathID(`/mnt/files/${folderID}/reports/2026.txt`)).toBe(folderID)
    expect(libraryFilePathID('/mnt/files/102/report.txt')).toBeUndefined()
    expect(libraryFilePathID(`/mnt/files/${fileID}0/report.txt`)).toBeUndefined()
  })

  test('restores an invitation only after a valid OIDC callback on the home page', () => {
    const token = 'A'.repeat(43)
    const auth = '#auth=' + '0'.repeat(64)
    const mfa = '#mfa=mfa_' + '0'.repeat(64)
    expect(shareLoginReturnToken('/', auth, token)).toBe(token)
    expect(shareLoginReturnToken('/', '#auth-error=oidc_sign_in_failed', token)).toBe(token)
    expect(shareLoginReturnToken('/', mfa, token)).toBe(token)
    expect(shareLoginReturnToken('/', '#mfa=invalid', token)).toBeUndefined()
    expect(shareLoginReturnToken('/desktop/authorize', auth, token)).toBeUndefined()
    expect(shareLoginReturnToken('/', '#auth=invalid', token)).toBeUndefined()
    expect(shareLoginReturnToken('/', auth, 'https://other.example')).toBeUndefined()
  })

  test('unknown paths, API requests, and assets bypass the app entry', () => {
    expect(calendarSectionAt('/reminders/extra')).toBeUndefined()
    for (const path of ['/calendar', '/calendar/reminders', '/reminders/calendar/extra', '/reminders/extra', '/admin/unknown', '/settings/unknown', '/spaces/team/notes', '/api/calendar', '/assets/missing.js']) {
      expect(isAppPage(path)).toBe(false)
    }
  })
})
