import { useState, type Ref } from 'react'
import { UserRound, Wallet, Layers, ReceiptText } from 'lucide-react'
import { ArchiveIcon, ArrowLeftIcon, DesktopIcon, PaletteIcon, SettingsIcon, SettingsSliderIcon, ShieldLockIcon, StorageIcon } from './openai-icons'
import { NavList, NavSearch, type NavigationIcon } from './panels'
import { isSecuritySubpage, securityPageTitles, settingsPageSection, type SettingsSection } from './settings-route'
import './settings-navigation.css'

export const settingsNavGroups = [
  {title: '账号', items: [
    ['account', '账号', UserRound],
    ['security', '安全与登录', ShieldLockIcon],
    ['subscription', '订阅与用量', Layers],
    ['balance', '余额', Wallet],
    ['orders', '订单与兑换', ReceiptText],
  ]},
  {title: '应用', items: [
    ['general', '常规', SettingsIcon],
    ['appearance', '外观', PaletteIcon],
    ['personalization', '个性化', SettingsSliderIcon],
    ['devices', '连接', DesktopIcon],
  ]},
  {title: '数据与隐私', items: [
    ['archive', '已归档的聊天', ArchiveIcon],
    ['storage', '存储', StorageIcon],
  ]},
] as const

export function settingsTitle(section: SettingsSection) {
  if (isSecuritySubpage(section)) return securityPageTitles[section]
  const page = settingsPageSection(section)
  for (const group of settingsNavGroups) {
    const entry = group.items.find(([key]) => key === page)
    if (entry) return entry[1]
  }
  return '设置'
}

export function ManagementNavigation<Key extends string>({label, searchLabel, groups, selected, choose, leave, returnRef}: {
  label: string
  searchLabel: string
  groups: readonly {title: string; items: readonly (readonly [Key, string, NavigationIcon])[]}[]
  selected: Key
  choose: (section: Key) => void
  leave: () => void
  returnRef: Ref<HTMLButtonElement>
}) {
  const [term, setTerm] = useState('')
  return <>
    <div className="sidebar-heading management-heading">
      <button type="button" className="management-return" ref={returnRef} onClick={leave}>
        <ArrowLeftIcon aria-hidden="true" />返回应用
      </button>
    </div>
    <div className="nav-content management-navigation" aria-label={label}>
      <NavSearch label={searchLabel} value={term} change={setTerm} />
      {groups.map(group => <NavList key={group.title} label={group.title} showHeading items={group.items}
        term={term} selected={selected} choose={choose} />)}
    </div>
  </>
}
