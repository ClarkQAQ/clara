import { adminSection } from './admin-route'
import { appPages, canonicalPagePath, isAppPage, settingsPages } from './app-routes'

export type SettingsSection = keyof typeof settingsPages
const sections = Object.keys(settingsPages) as SettingsSection[]

export const subscriptionTabs = [
  {id: 'subscription', label: '我的订阅'},
  {id: 'usage', label: '使用情况'},
  {id: 'balance', label: '余额'},
  {id: 'orders', label: '订单'},
  {id: 'redemptions', label: '兑换记录'},
] as const satisfies readonly {id: SettingsSection; label: string}[]

export type SubscriptionTab = typeof subscriptionTabs[number]['id']

export function isSubscriptionTab(section: SettingsSection): section is SubscriptionTab {
  return subscriptionTabs.some(tab => tab.id === section)
}

export const securityPageTitles = {
  securityPasskeys: '通行密钥',
  securitySessions: '活动会话',
  securityHistory: '安全历史记录',
} satisfies Partial<Record<SettingsSection, string>>

export type SecuritySubpage = keyof typeof securityPageTitles

export function isSecuritySubpage(section: SettingsSection): section is SecuritySubpage {
  return Object.hasOwn(securityPageTitles, section)
}

export function settingsPath(section: SettingsSection) {
  return settingsPages[section]
}

export function settingsPageSection(section: SettingsSection) {
  return isSubscriptionTab(section) ? 'subscription' : section
}

export function settingsSection(path: string): SettingsSection | undefined {
  const pathname = canonicalPagePath(path)
  if (pathname === appPages.settings) return 'general'
  if (pathname === appPages.legacySecurityApiKey) return 'security'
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
