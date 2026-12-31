import { t } from '../../../web/src/shared/i18n'
import { BadgeCheck, Box, CreditCard, HardDrive, ReceiptText, Ticket, Wallet, Wrench } from 'lucide-react'
import { adminPages, canonicalPagePath } from '../../../web/src/app/routing/app-routes'
import { ApiKeysIcon, ArchiveIcon, FeedbackIcon, HistoryIcon, NotebookCheckIcon, RobotIcon, SettingsIcon, SettingsSliderIcon, TerminalIcon, UsersIcon } from '../../../web/src/shared/ui/openai-icons'

export const adminNavGroups = () => [
  {title:t('admin.account'), items:[
    ['accounts',t('admin.nav.accounts'),UsersIcon],
  ]},
  {title:t('admin.model'), items:[
    ['channels',t('admin.nav.channels'),ApiKeysIcon],['models',t('admin.nav.models'),RobotIcon],['toolChannels',t('admin.nav.tools'),Wrench],['requests',t('admin.nav.requests'),HistoryIcon],['feedback',t('admin.nav.feedback'),FeedbackIcon],
  ]},
  {title:t('admin.nav.billing'), items:[
    ['subscriptions',t('admin.nav.subscriptions'),BadgeCheck],['balances',t('admin.nav.balances'),Wallet],['redemptionCodes',t('admin.nav.codes'),Ticket],['orders',t('admin.nav.orders'),ReceiptText],
    ['paymentProviders',t('admin.nav.payments'),CreditCard],
  ]},
  {title:t('admin.nav.system'), items:[
    ['settings',t('admin.nav.runtime'),SettingsIcon],['limits',t('admin.nav.limits'),SettingsSliderIcon],['blobs',t('admin.nav.files'),HardDrive],
    ['containers',t('container.title'),Box],
    ['backup',t('admin.nav.backup'),ArchiveIcon],['diagnostics',t('admin.nav.diagnostics'),TerminalIcon],['audit',t('admin.nav.audit'),NotebookCheckIcon],
  ]},
] as const
type AdminNavItem = ReturnType<typeof adminNavGroups>[number]['items'][number]
export const adminNav = () => adminNavGroups().flatMap<AdminNavItem>(group => group.items)

export type AdminSection = keyof typeof adminPages
export const adminSections = Object.keys(adminPages) as AdminSection[]

export function adminPath(section: AdminSection) {
  return adminPages[section]
}

export function adminSection(path: string) {
  const pathname = canonicalPagePath(path)
  return adminSections.find(section => adminPath(section) === pathname)
}

export function rememberedAdminSection(): AdminSection {
  const saved = localStorage.getItem('clara.admin.last')
  return adminSections.find(section => section === saved) ?? 'accounts'
}

export const pendingManagementLogin = 'clara.admin.login'
