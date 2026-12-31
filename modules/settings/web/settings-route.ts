import { t } from '../../../web/src/shared/i18n'
import { adminSection } from '@clara/admin/web/admin-route'
import { appPages, canonicalPagePath, isAppPage, settingsPages } from '../../../web/src/app/routing/app-routes'
import type { DeviceReference } from '@clara/chat/web/composer/editor/composer-content'
import type { GetAccountSecurityResponse } from '../../../web/src/rpc/cloud/v1/account_security_pb'

export type SettingsSection = keyof typeof settingsPages
const sections = Object.keys(settingsPages) as SettingsSection[]

export const billingSections = [
  {id: 'subscription', get label() { return t('settings.billing') }},
  {id: 'usage', get label() { return t('settings.usage') }},
  {id: 'balance', get label() { return t('settings.balanceHistory') }},
  {id: 'orders', get label() { return t('settings.orders') }},
  {id: 'redemptions', get label() { return t('settings.redemptions') }},
] as const satisfies readonly {id: SettingsSection; label: string}[]

export type BillingSection = typeof billingSections[number]['id']

export function isBillingSection(section: SettingsSection): section is BillingSection {
  return billingSections.some(tab => tab.id === section)
}

export const securityPageTitles = {
  get securityPasskeys() { return t('settings.passkey') },
  get securitySessions() { return t('settings.active') },
  get securityHistory() { return t('settings.history') },
} satisfies Partial<Record<SettingsSection, string>>

export type SecuritySubpage = keyof typeof securityPageTitles

export function isSecuritySubpage(section: SettingsSection): section is SecuritySubpage {
  return Object.hasOwn(securityPageTitles, section)
}

export function settingsPath(section: SettingsSection) {
  return settingsPages[section]
}

export function deviceSettingsPath({kind, id}: DeviceReference) {
  return settingsPath(kind === 'container' ? 'containers' : 'devices') + '?' + new URLSearchParams({[kind]: id})
}

export function deviceSettingsTarget(search: string) {
  const query = new URLSearchParams(search)
  for (const kind of ['ssh', 'desktop'] as const) {
    const id = query.get(kind)
    if (id) return {kind, id}
  }
}

export function passwordSettingsAction(email: string, methods?: Pick<GetAccountSecurityResponse, 'allowChanges' | 'hasPassword'>) {
  if (!methods?.allowChanges) return
  if (methods.hasPassword) return 'change'
  if (email) return 'add'
}

export function settingsPageSection(section: SettingsSection) {
  if (section === 'securityPassword') return 'security'
  if (section === 'containers') return 'devices'
  return section !== 'usage' && isBillingSection(section) ? 'subscription' : section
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

export function managementLoginReturnPath(pending: string | null, failed: boolean) {
  if (!pending) return
  if (failed) return settingsSection(pending) === 'securityPassword' ? pending : undefined
  return isManagementPath(pending) ? pending : undefined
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
