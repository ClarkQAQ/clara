import { t } from '../../../../web/src/shared/i18n'
import { KeyRound } from 'lucide-react'
import { useState } from 'react'
import type { GetAccountSecurityResponse } from '../../../../web/src/rpc/cloud/v1/account_security_pb'
import { nostrIdentity } from '@clara/account/web/account-identity'
import { formatAccountTime, shortDateTime } from '../../../../web/src/shared/lib/account-time'
import { usePreferences } from '../../../../web/src/shared/preferences/preferences-context'
import { SettingRow, SettingsGroup, StatusLabel } from '../../../../web/src/shared/ui/forms/settings-components'
import { DotsIcon, GlobeIcon, PlusIcon } from '../../../../web/src/shared/ui/openai-icons'
import { SidebarMenu } from '../../../../web/src/shared/ui/sidebar-menu'
import { supportsPasskeys, type SecurityTask } from '@clara/account/web/account-security-auth'

type OpenSecurityTask = (task: SecurityTask, trigger: HTMLButtonElement) => void

export function NostrSettings({methods, choose}: {methods: GetAccountSecurityResponse; choose: OpenSecurityTask}) {
  const {nostrEnabled, nostrPubkey, allowChanges} = methods
  if (!nostrEnabled && !nostrPubkey) return null
  return <SettingsGroup title="Nostr">
    <SettingRow label={t('settings.publicKey')} description={nostrPubkey ? <span className="account-nostr-pubkey">{nostrIdentity(nostrPubkey)}</span> : undefined}>
      {allowChanges && (nostrPubkey
        ? <button type="button" className="chip danger" onClick={event => choose({kind: 'nostr-unlink'}, event.currentTarget)}>{t('settings.unlink')}</button>
        : <button type="button" className="chip" onClick={event => choose({kind: 'nostr-link'}, event.currentTarget)}>{t('settings.link')}</button>)}
    </SettingRow>
  </SettingsGroup>
}

export function PasskeySettings({methods, choose}: {methods: GetAccountSecurityResponse; choose: OpenSecurityTask}) {
  const {timezone} = usePreferences()
  const [menu, setMenu] = useState<{id: string; name: string; anchor: HTMLButtonElement}>()
  const supported = methods.passkeysEnabled && supportsPasskeys(methods.passkeyOrigin)
  return <SettingsGroup className="account-passkeys" actions={supported && methods.allowChanges &&
    <button type="button" className="chip" onClick={event => choose({kind: 'passkey-add'}, event.currentTarget)}>
      <PlusIcon aria-hidden="true" />{t('settings.activity.passkeyAdd')}
    </button>}>
    {!methods.passkeysEnabled && <p className="subtle account-list-status">{t('settings.passkeysOff')}</p>}
    {methods.passkeysEnabled && !supported && <p className="subtle account-list-status">{t('settings.passkeysUnavailable')}</p>}
    {supported && methods.passkeys.length === 0 && <p className="subtle account-list-status">{t('settings.noPasskeys')}</p>}
    {methods.passkeys.map(item => <SettingRow key={item.id} label={<span className="account-session-label"><KeyRound aria-hidden="true" />{item.name}</span>}
      description={t('settings.passkeyDates', { created: formatAccountTime(item.createdAt, timezone, shortDateTime), lastUsed: item.lastUsedAt > 0n ? t('settings.lastUsed', { time: formatAccountTime(item.lastUsedAt, timezone, shortDateTime) }) : '' })}>
      {methods.allowChanges && <button type="button" className="icon" aria-label={t('settings.managePasskey', { name: item.name })}
        aria-haspopup="menu" aria-expanded={menu?.id === item.id} onClick={event => {
          setMenu(menu?.id === item.id ? undefined : {id: item.id, name: item.name, anchor: event.currentTarget})
        }}><DotsIcon aria-hidden="true" /></button>}
    </SettingRow>)}
    {menu && <SidebarMenu label={t('settings.managePasskey', { name: menu.name })} anchor={menu.anchor} align="end" close={() => setMenu(undefined)} items={[
      {id: 'rename', label: t('common.rename'), action: () => { setMenu(undefined); choose({kind: 'passkey-rename', id: menu.id}, menu.anchor) }},
      {id: 'remove', label: t('settings.remove'), danger: true, action: () => { setMenu(undefined); choose({kind: 'passkey-remove', id: menu.id}, menu.anchor) }},
    ]} />}
  </SettingsGroup>
}

export function OIDCSettings({methods, choose}: {methods: GetAccountSecurityResponse; choose: OpenSecurityTask}) {
  const issuers = new Set(methods.oidcIdentities.map(item => item.issuer))
  const providers = methods.oidcProviders.filter(item => !issuers.has(item.issuer))
  if (!methods.oidcIdentities.length && !providers.length) return null
  return <SettingsGroup title={t('settings.providers')}>
    {methods.oidcIdentities.map(item => <SettingRow key={item.id} label={<><GlobeIcon aria-hidden="true" />{item.provider || item.issuer}</>}>
      <StatusLabel tone={item.available ? 'success' : 'warning'}>{item.available ? t('settings.linked') : t('settings.providerUnavailable')}</StatusLabel>
      {methods.allowChanges && <button type="button" className="chip danger" aria-label={t('settings.unlinkProvider', { name: item.provider || item.issuer })}
        onClick={event => choose({kind: 'oidc-remove', id: item.id}, event.currentTarget)}>{t('settings.unlink')}</button>}
    </SettingRow>)}
    {providers.map(item => <SettingRow key={item.name} label={<><GlobeIcon aria-hidden="true" />{item.name}</>}>
      {methods.allowChanges ? <button type="button" className="chip" aria-label={t('settings.linkProvider', { provider: item.name })}
        onClick={event => choose({kind: 'oidc-link', provider: item.name}, event.currentTarget)}>{t('settings.link')}</button>
        : <StatusLabel>{t('settings.available')}</StatusLabel>}
    </SettingRow>)}
  </SettingsGroup>
}
