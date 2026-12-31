import { usePageChange } from '../../../../web/src/shared/api/page-events'
import { t } from '../../../../web/src/shared/i18n'
import { useState } from 'react'
import { SessionClientType, type Session } from '../../../../web/src/rpc/cloud/v1/accounts_pb'
import { api } from '../../../../web/src/shared/api/api'
import { formatAccountTime, shortDateTime } from '../../../../web/src/shared/lib/account-time'
import { usePreferences } from '../../../../web/src/shared/preferences/preferences-context'
import { ConfirmAction } from '../../../../web/src/shared/ui/dialog'
import { PanelStatus, usePanel } from '../../../../web/src/shared/ui/forms/panels'
import { SettingRow, SettingsGroup, StatusLabel } from '../../../../web/src/shared/ui/forms/settings-components'
import { AuthenticatorCodeDialog } from '@clara/account/web/account-mfa'
import { revokeCodeDescription } from '@clara/connections/web/device-labels'
import { deviceDetails, DeviceIcon, deviceLabel } from './session-device'

type SessionAction = {kind: 'revoke'; session: Session} | {kind: 'all'} | {kind: 'remove-trust'; id: string}

export function AccountSessions({accountId, revokeCurrent}: {
  accountId: string; revokeCurrent: (revoked?: boolean) => Promise<void>
}) {
  const {timezone} = usePreferences()
  const result = usePanel(signal => api.listSessions({}, {signal}), accountId)
  usePageChange('sessions', () => void result.refresh(true))
  const [action, setAction] = useState<SessionAction>()
  const [trust, setTrust] = useState(false)
  const sessions = (result.data?.sessions ?? []).toSorted((a, b) => Number(b.current) - Number(a.current) || Number(b.signedInAt - a.signedInAt))
  const activeTrusted = new Set(sessions.map(item => item.trustedDeviceId))
  const trusted = (result.data?.trustedDevices ?? []).filter(item => !activeTrusted.has(item.id))
  const code = action?.kind === 'revoke' && action.session.clientType === SessionClientType.DESKTOP

  function removeTrust(id: string) { setAction({kind: 'remove-trust', id}) }

  return <div className="account-settings">
    <SettingsGroup>
      <PanelStatus busy={result.busy} error={result.error} refresh={() => void result.refresh()} />
      {result.data && sessions.length === 0 && <p className="subtle account-list-status">{t('settings.emptySessions')}</p>}
      {sessions.map(item => <SettingRow key={item.id} className="account-session-row" label={<span className="account-session-label">
        <DeviceIcon platform={item.platform} /><span>{deviceLabel(item)}</span>
        {item.current && <span className="account-session-current">{t('settings.currentSession')}</span>}
        {item.trustedDeviceId && <StatusLabel tone="success">{t('settings.trusted')}</StatusLabel>}
      </span>} description={[
        ...deviceDetails(item),
        item.signedInAt ? t('settings.signedInAt', { time: formatAccountTime(item.signedInAt, timezone, shortDateTime) }) : '',
      ].filter(Boolean).join(' · ') || undefined}>
        {item.canTrust && <button type="button" className="chip" onClick={() => setTrust(true)}>{t('settings.trustDevice')}</button>}
        {item.trustedDeviceId && <button type="button" className="chip" onClick={() => removeTrust(item.trustedDeviceId)}>{t('settings.removeTrust')}</button>}
        <button type="button" className="chip danger" disabled={item.current} onClick={() => setAction({kind: 'revoke', session: item})}>
          {item.clientType === SessionClientType.DESKTOP ? t('connections.revoke') : t('app.signOut')}
        </button>
      </SettingRow>)}
    </SettingsGroup>
    {trusted.length > 0 && <SettingsGroup title={t('settings.otherDevices')}>
      {trusted.map(item => <SettingRow key={item.id} className="account-session-row" label={<span className="account-session-label">
        <DeviceIcon platform={item.platform} />{deviceLabel(item)}
      </span>} description={[...deviceDetails(item), t('settings.trustedAt', { time: formatAccountTime(item.trustedAt, timezone, shortDateTime) })].join(' · ')}>
        <button type="button" className="chip" onClick={() => removeTrust(item.id)}>{t('settings.removeTrust')}</button>
      </SettingRow>)}
    </SettingsGroup>}
    {sessions.length > 0 && <div className="account-session-footer">
      <button type="button" className="chip danger" onClick={() => setAction({kind: 'all'})}>{t('settings.activity.signOut')}</button>
    </div>}
    {trust && <AuthenticatorCodeDialog title={t('settings.trustDevice')} primary={t('settings.activity.trust')} allowRecovery={false} close={() => setTrust(false)} submit={async code => {
      await api.trustCurrentDevice({code})
      setTrust(false)
      await result.refresh(true)
    }} />}
    {action && <ConfirmAction close={() => setAction(undefined)} action={action.kind === 'all' ? {
      title: t('settings.activity.signOut'), description: t('settings.signOutWarning'), label: t('settings.signOutAll'), danger: true,
      run: async () => { await api.revokeAllSessions({}); await revokeCurrent(true) },
    } : action.kind === 'remove-trust' ? {
      title: t('settings.activity.untrust'), description: t('settings.removeTrustWarning'), label: t('settings.removeTrust'), danger: true,
      run: async () => { await api.removeTrustedDevice({id: action.id}); await result.refresh(true) },
    } : {
      title: code ? t('connections.revokeCode') : t('settings.signOutDevice'),
      description: code ? revokeCodeDescription(action.session.deviceName) + (action.session.trustedDeviceId ? t('settings.alsoUntrust') : '')
        : action.session.trustedDeviceId ? t('settings.removeDevice') : t('settings.reauthenticate'),
      label: code ? t('connections.revoke') : t('app.signOut'), danger: true,
      run: async () => {
        await api.revokeSession({id: action.session.id})
        await result.refresh(true)
      },
    }} />}
  </div>
}
