import type React from 'react'
import { LogOut, ShieldCheck } from 'lucide-react'
import { tokenKey } from '../../shared/api/browser-session'
import type { Account } from '../../rpc/cloud/v1/accounts_pb'
import { accountIdentity, accountInitials } from '../../shared/lib/account-identity'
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
  const plan = effectivePlan(billing.overview)
  const planName = planLabel(billing.overview)
  const balanceOnly = !!billing.overview && !billing.error && (!plan || plan.balanceOnly)
  const windows = plan?.windows.map(w=>w.remainingPercent).filter(Number.isFinite) || []
  const remaining = windows.length && !plan?.unlimited ? Math.max(0,Math.min(100,Math.min(...windows))) : undefined
  const quotaLabel = billing.error ? '额度读取失败' : !billing.overview ? '正在读取额度' :
    remaining !== undefined ? '剩余额度 '+Math.round(remaining)+'%' : plan?.unlimited ? '不限额度' : '账户余额'

  return <div className="workspace-account"><button ref={profileButton} className="account-trigger" aria-label="账号菜单" aria-controls={profile ? "account-menu" : undefined} aria-expanded={profile} onClick={()=>toggleRailMenu('profile')}>
    <span className="avatar">{accountInitials(account)}</span>
    <span>{accountIdentity(account)}{planName && <small>{planName}</small>}</span>
  </button>
    {profile && <div ref={profileMenu} id="account-menu" className="profile-menu" role="group" aria-label="账号菜单">
      <strong>{accountIdentity(account)}</strong>
      {sessionStorage.getItem(tokenKey) && <small className="subtle">代登录会话</small>}
      <button type="button" className="nav-row" onClick={() => openSetting('personalization')}><SettingsSliderIcon />个性化</button>
      <button type="button" className="nav-row" onClick={() => openSetting('general')}><SettingsIcon />设置</button>
      {account.admin && <button type="button" className="nav-row"
        onClick={() => openManagement(rememberedAdminSection())}><ShieldCheck />管理</button>}
      <hr />
      <button type="button" className="nav-row" onClick={() => void logout()}><LogOut />退出登录</button>
    </div>}
    <div className="rail-usage"><TooltipButton ref={usageButton} className="icon" label={quotaLabel} aria-controls="usage-menu" aria-expanded={usageOpen} onClick={()=>toggleRailMenu('usage')}>
      <span className="quota-ring" data-balance={balanceOnly || undefined} style={{'--quota':(remaining??0)+'%'} as React.CSSProperties}>
        {billing.error ? '!' : plan?.unlimited ? '∞' : !balanceOnly && remaining === undefined ? '·' : ''}
      </span></TooltipButton>
      <UsagePopover ref={usageMenu} open={usageOpen} manage={() => openSetting('usage')} billing={billing}/></div></div>
}
