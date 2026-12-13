import { adminSection } from './admin-route'
import { appPages, canonicalPagePath, isAppPage, settingsPages } from './app-routes'

export type SettingsSection = keyof typeof settingsPages
const sections = Object.keys(settingsPages) as SettingsSection[]

export const securityPageTitles = {
  securityPasskeys: '通行密钥',
  securitySessions: '活动会话',
  securityHistory: '安全历史记录',
  securityApiKey: 'API 密钥',
} satisfies Partial<Record<SettingsSection, string>>

export type SecuritySubpage = keyof typeof securityPageTitles

export function isSecuritySubpage(section: SettingsSection): section is SecuritySubpage {
  return Object.hasOwn(securityPageTitles, section)
}

export function settingsPath(section: SettingsSection) {
  return settingsPages[section]
}

export function settingsPageSection(section: SettingsSection) {
  return section === 'usage' ? 'subscription' : section
}

export function settingsSection(path: string): SettingsSection | undefined {
  const pathname = canonicalPagePath(path)
  if (pathname === appPages.settings) return 'general'
  return sections.find(section => settingsPath(section) === pathname)
}

export function isManagementPath(path: string) {
  return Boolean(settingsSection(path) || adminSection(path) || canonicalPagePath(path) === appPages.admin)
}

export function workspaceReturnPath(value: unknown, origin: string) {
  if (typeof value !== 'string' || !value.startsWith('/')) return undefined
  try {
    const url = new URL(value, origin)
    const pathname = canonicalPagePath(url.pathname)
    if (url.origin !== origin || !isAppPage(pathname, url.search) || isManagementPath(pathname) ||
      pathname === appPages.desktopAuthorize || pathname === appPages.shareInvite) return undefined
    return url.pathname + url.search + url.hash
  } catch {
    return undefined
  }
}
