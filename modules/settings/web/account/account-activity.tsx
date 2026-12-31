import { t } from '../../../../web/src/shared/i18n'
import type { SecurityEvent } from '../../../../web/src/rpc/cloud/v1/accounts_pb'
import { api } from '../../../../web/src/shared/api/api'
import { accountDate, clockTime, formatAccountTime } from '../../../../web/src/shared/lib/account-time'
import { usePreferences } from '../../../../web/src/shared/preferences/preferences-context'
import { ListContinuation, ListStatus, mergeListRows, usePagedList } from '../../../../web/src/shared/ui/forms/paged-list'
import { SettingRow, SettingsGroup } from '../../../../web/src/shared/ui/forms/settings-components'
import { connectionActionLabels } from '@clara/connections/web/device-labels'
import { deviceDetails, DeviceIcon, deviceLabel } from './session-device'

const historyLabels: Record<string, string> = {
  get 'account.login'() { return t('settings.activity.signIn') },
  get 'account.logout'() { return t('app.signOut') },
  get 'account.password.change'() { return t('settings.activity.password') },
  get 'account.email.change'() { return t('settings.activity.email') },
  get 'account.update'() { return t('settings.activity.admin') },
  get 'account.passkey.add'() { return t('settings.activity.passkeyAdd') },
  get 'account.passkey.rename'() { return t('settings.activity.passkeyRename') },
  get 'account.passkey.remove'() { return t('settings.activity.passkeyRemove') },
  get 'account.passkey.counter_anomaly'() { return t('settings.activity.passkeyWarning') },
  get 'account.mfa.enable'() { return t('settings.activity.authenticatorEnable') },
  get 'account.mfa.disable'() { return t('settings.activity.authenticatorDisable') },
  get 'account.mfa.recovery_regenerate'() { return t('settings.activity.codes') },
  get 'account.session.revoke_all'() { return t('settings.activity.signOut') },
  get 'account.device.trust'() { return t('settings.activity.trust') },
  get 'account.device.untrust'() { return t('settings.activity.untrust') },
  get 'account.login_link.redeem'() { return t('settings.activity.impersonation') },
  get 'account.api_key.rotate'() { return t('settings.activity.rotate') },
  get 'account.oidc.link'() { return t('settings.activity.link') },
  get 'account.oidc.unlink'() { return t('settings.activity.unlink') },
  get 'account.nostr.link'() { return t('settings.activity.nostrLink') },
  get 'account.nostr.unlink'() { return t('settings.activity.nostrUnlink') },
}

const dateStyle: Intl.DateTimeFormatOptions = {dateStyle: 'long'}

export function AccountSecurityHistory() {
  const {timezone} = usePreferences()
  const history = usePagedList({
    changes: 'security-history',
    key: '', first: '',
    load: (cursor, signal) => api.listSecurityHistory({cursor, limit: 40}, {signal}),
    next: page => page.nextCursor,
    merge: (current, page, mode) => ({...page, events: mergeListRows(current.events, page.events, mode, event => event.id)}),
  })
  const grouped = new Map<string, SecurityEvent[]>()
  for (const item of history.data?.events ?? []) {
    const date = accountDate(item.occurredAt, timezone).toString()
    const group = grouped.get(date)
    if (group) group.push(item)
    else grouped.set(date, [item])
  }
  return <div className="account-settings">
    <ListStatus {...history} />
    {history.data && grouped.size === 0 && <p className="subtle">{t('settings.activity.empty')}</p>}
    {Array.from(grouped, ([date, items]) => <SettingsGroup key={date} title={formatAccountTime(items[0].occurredAt, timezone, dateStyle)}>
      {items.map(item => <SettingRow key={String(item.id)} label={<span className="account-session-label">
        <DeviceIcon platform={item.platform} />{historyLabels[item.action] ?? connectionActionLabels[item.action] ?? t('settings.activity.title')}
      </span>} description={[
        item.clientType || item.browser ? deviceLabel(item) : '',
        ...deviceDetails(item), formatAccountTime(item.occurredAt, timezone, clockTime),
      ].filter(Boolean).join(' · ')} />)}
    </SettingsGroup>)}
    <ListContinuation {...history} />
  </div>
}
