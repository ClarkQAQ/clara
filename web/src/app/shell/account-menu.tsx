import { t } from '../../shared/i18n'
import type React from 'react'
import { LogOut, ShieldCheck } from 'lucide-react'
import { tokenKey } from '../../shared/api/browser-session'
import type { Account } from '../../rpc/cloud/v1/accounts_pb'
import { accountInitials, accountName } from '../../shared/lib/account-identity'
import { UsagePopover, type useSidebarBilling } from '../../features/settings/account/account-usage'
import { effectivePlan, planLabel } from '../../features/billing/billing-display'
import type { SettingsSection } from '../../features/settings/settings-route'
import { rememberedAdminSection, type AdminSection } from '../../features/admin/admin-route'
import { TooltipButton } from '../../shared/ui/tooltip'
import { SettingsIcon, SettingsSliderIcon } from '../../shared/ui/openai-icons'
import type { useNavigationDrawer } from './use-navigation-drawer'

export function AccountMenu({account, billing, navigation, openSetting, openManagement, logout}: {
  account: Account
  billing: ReturnType<typeof useSidebarBilling>
  navigation: ReturnType<typeof useNavigationDrawer>
  openSetting: (section: SettingsSection) => void
  openManagement: (section: AdminSection) => void
  logout: () => Promise<void>
}) {
  const {profile, profileButton, profileMenu, usageOpen, usageButton, usageMenu, toggleRailMenu} = navigation
  const name = accountName(account)
  const plan = effectivePlan(billing.overview)
  const planName = planLabel(billing.overview)
  const balanceOnly = !!billing.overview && !billing.error && (!plan || plan.balanceOnly)
  const windows = plan?.windows.map(w=>w.remainingPercent).filter(Number.isFinite) || []
  const remaining = windows.length && !plan?.unlimited ? Math.max(0,Math.min(100,Math.min(...windows))) : undefined
  const quotaLabel = billing.error ? t('app.quota.failed') : !billing.overview ? t('app.quota.loading') :
    remaining !== undefined ? t('app.quota.remaining', { percent: Math.round(remaining) }) : plan?.unlimited ? t('app.quota.unlimited') : t('app.balance')

  return <div className="workspace-account"><button ref={profileButton} className="account-trigger" aria-label={t('app.accountMenu')} aria-controls={profile ? "account-menu" : undefined} aria-expanded={profile} onClick={()=>toggleRailMenu('profile')}>
    <span className="avatar">{accountInitials(name, 2)}</span>
    <span>{name}{planName && <small>{planName}</small>}</span>
  </button>
    {profile && <div ref={profileMenu} id="account-menu" className="profile-menu" role="group" aria-label={t('app.accountMenu')}>
      <strong>{name}</strong>
      {sessionStorage.getItem(tokenKey) && <small className="subtle">{t('app.impersonation')}</small>}
      <button type="button" className="nav-row" onClick={() => openSetting('personalization')}><SettingsSliderIcon />{t('app.personalization')}</button>
      <button type="button" className="nav-row" onClick={() => openSetting('general')}><SettingsIcon />{t('app.settings')}</button>
      {account.admin && <button type="button" className="nav-row"
        onClick={() => openManagement(rememberedAdminSection())}><ShieldCheck />{t('app.manage')}</button>}
      <hr />
      <button type="button" className="nav-row" onClick={() => void logout()}><LogOut />{t('app.signOut')}</button>
    </div>}
    <div className="rail-usage"><TooltipButton ref={usageButton} className="icon" label={quotaLabel} aria-controls="usage-menu" aria-expanded={usageOpen} onClick={()=>toggleRailMenu('usage')}>
      <span className="quota-ring" data-balance={balanceOnly || undefined} style={{'--quota':(remaining??0)+'%'} as React.CSSProperties}>
        {billing.error ? '!' : plan?.unlimited ? '∞' : !balanceOnly && remaining === undefined ? '·' : ''}
      </span></TooltipButton>
      <UsagePopover ref={usageMenu} open={usageOpen} manage={() => openSetting('usage')} billing={billing}/></div></div>
}
