import { ClipboardList, Database, List, MessageCircleHeart, Network, Server, ShieldCheck } from 'lucide-react'

export const adminNav=[
  ['accounts','账号管理',ShieldCheck],['channels','模型渠道',Server],['models','模型',Network],
  ['requests','请求日志',List],['feedback','回复评价',MessageCircleHeart],
  ['audit','审计记录',ClipboardList],['diagnostics','部署诊断',Database],
] as const

export const adminSections = adminNav.map(([section]) => section)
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
