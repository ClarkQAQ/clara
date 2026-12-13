import { BadgeCheck, ReceiptText, Ticket, Wallet } from 'lucide-react'
import { adminPages, canonicalPagePath } from './app-routes'
import { ApiKeysIcon, ArchiveIcon, FeedbackIcon, HistoryIcon, NotebookCheckIcon, RobotIcon, SettingsIcon, TerminalIcon, UsersIcon } from './openai-icons'

export const adminNavGroups=[
  {title:'账号与模型', items:[
    ['accounts','账号管理',UsersIcon],['channels','模型渠道',ApiKeysIcon],['models','模型',RobotIcon],
  ]},
  {title:'计费', items:[
    ['subscriptions','订阅管理',BadgeCheck],['balances','余额管理',Wallet],['redemptionCodes','兑换码',Ticket],['orders','订单管理',ReceiptText],
  ]},
  {title:'日志与反馈', items:[
    ['requests','请求日志',HistoryIcon],['feedback','回复评价',FeedbackIcon],['audit','审计记录',NotebookCheckIcon],
  ]},
  {title:'系统', items:[
    ['settings','运行设置',SettingsIcon],['backup','备份与恢复',ArchiveIcon],['diagnostics','部署诊断',TerminalIcon],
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
