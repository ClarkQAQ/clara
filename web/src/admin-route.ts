import { adminPages, canonicalPagePath } from './app-routes'
import { ApiKeysIcon, ArchiveIcon, FeedbackIcon, HistoryIcon, NotebookCheckIcon, RobotIcon, SettingsIcon, TerminalIcon, UsersIcon } from './openai-icons'

export const adminNav=[
  ['accounts','账号管理',UsersIcon],['channels','模型渠道',ApiKeysIcon],['models','模型',RobotIcon],
  ['requests','请求日志',HistoryIcon],['feedback','回复评价',FeedbackIcon],
  ['audit','审计记录',NotebookCheckIcon],['settings','运行设置',SettingsIcon],
  ['backup','备份与恢复',ArchiveIcon],['diagnostics','部署诊断',TerminalIcon],
] as const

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

export const pendingAdminLogin = 'clara.admin.login'
