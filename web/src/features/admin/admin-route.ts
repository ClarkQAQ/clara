import { BadgeCheck, CreditCard, HardDrive, ReceiptText, Ticket, Wallet, Wrench } from 'lucide-react'
import { adminPages, canonicalPagePath } from '../../app/routing/app-routes'
import { ApiKeysIcon, ArchiveIcon, FeedbackIcon, HistoryIcon, NotebookCheckIcon, RobotIcon, SettingsIcon, SettingsSliderIcon, TerminalIcon, UsersIcon } from '../../shared/ui/openai-icons'

export const adminNavGroups=[
  {title:'账号', items:[
    ['accounts','账号管理',UsersIcon],
  ]},
  {title:'模型', items:[
    ['channels','渠道管理',ApiKeysIcon],['models','模型管理',RobotIcon],['toolChannels','工具管理',Wrench],['requests','请求日志',HistoryIcon],['feedback','回复评价',FeedbackIcon],
  ]},
  {title:'计费', items:[
    ['subscriptions','订阅管理',BadgeCheck],['balances','余额管理',Wallet],['redemptionCodes','兑换码',Ticket],['orders','订单管理',ReceiptText],
    ['paymentProviders','支付提供商',CreditCard],
  ]},
  {title:'系统', items:[
    ['settings','运行设置',SettingsIcon],['limits','处理限制',SettingsSliderIcon],['blobs','文件管理',HardDrive],
    ['backup','备份与恢复',ArchiveIcon],['diagnostics','部署诊断',TerminalIcon],['audit','审计记录',NotebookCheckIcon],
  ]},
] as const
type AdminNavItem = typeof adminNavGroups[number]['items'][number]
export const adminNav = adminNavGroups.flatMap<AdminNavItem>(group => group.items)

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
