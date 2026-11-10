import { ClipboardList, Database, List, Network, Server, ShieldCheck } from 'lucide-react'

export const adminNav=[
  ['accounts','账号管理',ShieldCheck],['channels','模型渠道',Server],['models','模型',Network],
  ['requests','请求日志',List],['audit','审计记录',ClipboardList],['diagnostics','部署诊断',Database],
] as const

export const adminSections = ['accounts', 'channels', 'models', 'requests', 'audit', 'diagnostics'] as const
export type AdminSection = typeof adminSections[number]

export function adminPath(section: AdminSection) {
  return '/admin/' + section
}

export function adminSection(path: string) {
  return adminSections.find(section => adminPath(section) === path)
}

export function rememberedAdminSection(): AdminSection {
  const saved = localStorage.getItem('clara.admin.last')
  return adminSections.find(section => section === saved) ?? 'accounts'
}

export const pendingAdminLogin = 'clara.admin.login'
