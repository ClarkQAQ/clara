import { KeyRound } from 'lucide-react'
import { useState } from 'react'
import type { GetAccountSecurityResponse } from '../../../rpc/cloud/v1/account_security_pb'
import { nostrIdentity } from '../../../shared/lib/account-identity'
import { formatAccountTime, shortDateTime } from '../../../shared/lib/account-time'
import { usePreferences } from '../../../shared/preferences/preferences-context'
import { SettingRow, SettingsGroup, StatusLabel } from '../../../shared/ui/forms/settings-components'
import { DotsIcon, GlobeIcon, PlusIcon } from '../../../shared/ui/openai-icons'
import { SidebarMenu } from '../../../shared/ui/sidebar-menu'
import { supportsPasskeys, type SecurityTask } from '../../auth/account-security-auth'

type OpenSecurityTask = (task: SecurityTask, trigger: HTMLButtonElement) => void

export function NostrSettings({methods, choose}: {methods: GetAccountSecurityResponse; choose: OpenSecurityTask}) {
  const {nostrEnabled, nostrPubkey, allowChanges} = methods
  if (!nostrEnabled && !nostrPubkey) return null
  return <SettingsGroup title="Nostr">
    <SettingRow label="公钥" description={nostrPubkey ? <span className="account-nostr-pubkey">{nostrIdentity(nostrPubkey)}</span> : undefined}>
      {allowChanges && (nostrPubkey
        ? <button type="button" className="chip danger" onClick={event => choose({kind: 'nostr-unlink'}, event.currentTarget)}>解除关联</button>
        : <button type="button" className="chip" onClick={event => choose({kind: 'nostr-link'}, event.currentTarget)}>关联</button>)}
    </SettingRow>
  </SettingsGroup>
}

export function PasskeySettings({methods, choose}: {methods: GetAccountSecurityResponse; choose: OpenSecurityTask}) {
  const {timezone} = usePreferences()
  const [menu, setMenu] = useState<{id: string; name: string; anchor: HTMLButtonElement}>()
  const supported = methods.passkeysEnabled && supportsPasskeys(methods.passkeyOrigin)
  return <SettingsGroup className="account-passkeys" actions={supported && methods.allowChanges &&
    <button type="button" className="chip" onClick={event => choose({kind: 'passkey-add'}, event.currentTarget)}>
      <PlusIcon aria-hidden="true" />添加通行密钥
    </button>}>
    {!methods.passkeysEnabled && <p className="subtle account-list-status">此站点尚未启用通行密钥。</p>}
    {methods.passkeysEnabled && !supported && <p className="subtle account-list-status">当前浏览器或站点地址无法使用通行密钥。</p>}
    {supported && methods.passkeys.length === 0 && <p className="subtle account-list-status">尚未添加通行密钥。</p>}
    {methods.passkeys.map(item => <SettingRow key={item.id} label={<span className="account-session-label"><KeyRound aria-hidden="true" />{item.name}</span>}
      description={`创建于 ${formatAccountTime(item.createdAt, timezone, shortDateTime)}${item.lastUsedAt > 0n ? ` · 最近使用 ${formatAccountTime(item.lastUsedAt, timezone, shortDateTime)}` : ''}`}>
      {methods.allowChanges && <button type="button" className="icon" aria-label={`管理通行密钥 ${item.name}`}
        aria-haspopup="menu" aria-expanded={menu?.id === item.id} onClick={event => {
          setMenu(menu?.id === item.id ? undefined : {id: item.id, name: item.name, anchor: event.currentTarget})
        }}><DotsIcon aria-hidden="true" /></button>}
    </SettingRow>)}
    {menu && <SidebarMenu label={`管理通行密钥 ${menu.name}`} anchor={menu.anchor} align="end" close={() => setMenu(undefined)} items={[
      {id: 'rename', label: '重命名', action: () => { setMenu(undefined); choose({kind: 'passkey-rename', id: menu.id}, menu.anchor) }},
      {id: 'remove', label: '移除', danger: true, action: () => { setMenu(undefined); choose({kind: 'passkey-remove', id: menu.id}, menu.anchor) }},
    ]} />}
  </SettingsGroup>
}

export function OIDCSettings({methods, choose}: {methods: GetAccountSecurityResponse; choose: OpenSecurityTask}) {
  const issuers = new Set(methods.oidcIdentities.map(item => item.issuer))
  const providers = methods.oidcProviders.filter(item => !issuers.has(item.issuer))
  if (!methods.oidcIdentities.length && !providers.length) return null
  return <SettingsGroup title="第三方登录">
    {methods.oidcIdentities.map(item => <SettingRow key={item.id} label={<><GlobeIcon aria-hidden="true" />{item.provider || item.issuer}</>}>
      <StatusLabel tone={item.available ? 'success' : 'warning'}>{item.available ? '已关联' : '提供方当前不可用'}</StatusLabel>
      {methods.allowChanges && <button type="button" className="chip danger" aria-label={`解除 ${item.provider || item.issuer} 关联`}
        onClick={event => choose({kind: 'oidc-remove', id: item.id}, event.currentTarget)}>解除关联</button>}
    </SettingRow>)}
    {providers.map(item => <SettingRow key={item.name} label={<><GlobeIcon aria-hidden="true" />{item.name}</>}>
      {methods.allowChanges ? <button type="button" className="chip" aria-label={`关联 ${item.name}`}
        onClick={event => choose({kind: 'oidc-link', provider: item.name}, event.currentTarget)}>关联</button>
        : <StatusLabel>可关联</StatusLabel>}
    </SettingRow>)}
  </SettingsGroup>
}
