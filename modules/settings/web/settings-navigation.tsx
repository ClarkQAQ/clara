import { t } from '../../../web/src/shared/i18n'
import { useState, type Ref } from 'react'
import { CreditCard, Gauge, UserRound } from 'lucide-react'
import { ArchiveIcon, ArrowLeftIcon, DesktopIcon, PaletteIcon, SettingsIcon, SettingsSliderIcon, ShieldLockIcon, StorageIcon } from '../../../web/src/shared/ui/openai-icons'
import { NavList, NavSearch, type NavigationIcon } from '../../../web/src/shared/ui/forms/navigation'
import { isSecuritySubpage, securityPageTitles, settingsPageSection, type SettingsSection } from './settings-route'
import './settings-navigation.css'

export const settingsNavGroups = () => [
  {title: t('settings.app'), items: [
    ['general', t('settings.general'), SettingsIcon, t('common.language'), t('settings.timezone')],
    ['appearance', t('settings.appearance'), PaletteIcon],
    ['personalization', t('app.personalization'), SettingsSliderIcon],
    ['devices', t('settings.devices'), DesktopIcon, t('settings.connections'), t('connections.ssh'),
      t('connections.sshKeys'), t('connections.local'), t('container.title')],
  ]},
  {title: t('settings.account'), items: [
    ['account', t('settings.account'), UserRound],
    ['security', t('settings.security'), ShieldLockIcon],
    ['usage', t('settings.usage'), Gauge],
    ['subscription', t('settings.billing'), CreditCard],
  ]},
  {title: t('settings.privacy'), items: [
    ['archive', t('settings.archived'), ArchiveIcon],
    ['storage', t('settings.storage'), StorageIcon],
  ]},
] as const

export function settingsTitle(section: SettingsSection) {
  if (isSecuritySubpage(section)) return securityPageTitles[section]
  const page = settingsPageSection(section)
  for (const group of settingsNavGroups()) {
    const entry = group.items.find(([key]) => key === page)
    if (entry) return entry[1]
  }
  return t('app.settings')
}

export function ManagementNavigation<Key extends string>({label, searchLabel, groups, selected, choose, leave, returnRef}: {
  label: string
  searchLabel: string
  groups: readonly {title: string; items: readonly (readonly [Key, string, NavigationIcon, ...string[]])[]}[]
  selected: Key
  choose: (section: Key) => void
  leave: () => void
  returnRef: Ref<HTMLButtonElement>
}) {
  const [term, setTerm] = useState('')
  return <>
    <div className="sidebar-heading management-heading">
      <button type="button" className="management-return" ref={returnRef} onClick={leave}>
        <ArrowLeftIcon aria-hidden="true" />{t('app.backToApp')}
      </button>
    </div>
    <div className="nav-content management-navigation" aria-label={label}>
      <NavSearch label={searchLabel} value={term} change={setTerm} />
      {groups.map(group => <NavList key={group.title} label={group.title} showHeading items={group.items}
        term={term} selected={selected} choose={choose} />)}
    </div>
  </>
}
