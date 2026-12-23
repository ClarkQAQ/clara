import { useState } from 'react'
import { SessionClientType, type Session } from '../../../rpc/cloud/v1/accounts_pb'
import { api } from '../../../shared/api/api'
import { formatAccountTime, shortDateTime } from '../../../shared/lib/account-time'
import { usePreferences } from '../../../shared/preferences/preferences-context'
import { ConfirmAction } from '../../../shared/ui/dialog'
import { PanelStatus, usePanel } from '../../../shared/ui/forms/panels'
import { SettingRow, SettingsGroup, StatusLabel } from '../../../shared/ui/forms/settings-components'
import { AuthenticatorCodeDialog } from '../../auth/account-mfa'
import { revokeCodeDescription } from '../../connections/device-labels'
import { deviceDetails, DeviceIcon, deviceLabel } from './session-device'

type SessionAction = {kind: 'revoke'; session: Session} | {kind: 'all'} | {kind: 'remove-trust'; id: string}

export function AccountSessions({accountId, revokeCurrent}: {
  accountId: string; revokeCurrent: (revoked?: boolean) => Promise<void>
}) {
  const {timezone} = usePreferences()
  const result = usePanel(signal => api.listSessions({}, {signal}), accountId)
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
      {result.data && sessions.length === 0 && <p className="subtle account-list-status">暂无活动会话</p>}
      {sessions.map(item => <SettingRow key={item.id} className="account-session-row" label={<span className="account-session-label">
        <DeviceIcon platform={item.platform} /><span>{deviceLabel(item)}</span>
        {item.current && <span className="account-session-current">当前会话</span>}
        {item.trustedDeviceId && <StatusLabel tone="success">受信任设备</StatusLabel>}
      </span>} description={[
        ...deviceDetails(item),
        item.signedInAt ? `登录于 ${formatAccountTime(item.signedInAt, timezone, shortDateTime)}` : '',
      ].filter(Boolean).join(' · ') || undefined}>
        {item.canTrust && <button type="button" className="chip" onClick={() => setTrust(true)}>信任此设备</button>}
        {item.trustedDeviceId && <button type="button" className="chip" onClick={() => removeTrust(item.trustedDeviceId)}>移除信任</button>}
        <button type="button" className="chip danger" disabled={item.current} onClick={() => setAction({kind: 'revoke', session: item})}>
          {item.clientType === SessionClientType.DESKTOP ? '撤销授权' : '退出登录'}
        </button>
      </SettingRow>)}
    </SettingsGroup>
    {trusted.length > 0 && <SettingsGroup title="其他受信任设备">
      {trusted.map(item => <SettingRow key={item.id} className="account-session-row" label={<span className="account-session-label">
        <DeviceIcon platform={item.platform} />{deviceLabel(item)}
      </span>} description={[...deviceDetails(item), `信任于 ${formatAccountTime(item.trustedAt, timezone, shortDateTime)}`].join(' · ')}>
        <button type="button" className="chip" onClick={() => removeTrust(item.id)}>移除信任</button>
      </SettingRow>)}
    </SettingsGroup>}
    {sessions.length > 0 && <div className="account-session-footer">
      <button type="button" className="chip danger" onClick={() => setAction({kind: 'all'})}>全部退出登录</button>
    </div>}
    {trust && <AuthenticatorCodeDialog title="信任此设备" primary="信任设备" allowRecovery={false} close={() => setTrust(false)} submit={async code => {
      await api.trustCurrentDevice({code})
      setTrust(false)
      await result.refresh(true)
    }} />}
    {action && <ConfirmAction close={() => setAction(undefined)} action={action.kind === 'all' ? {
      title: '全部退出登录', description: '所有设备都需要重新登录，包括当前设备。', label: '全部退出', danger: true,
      run: async () => { await api.revokeAllSessions({}); await revokeCurrent(true) },
    } : action.kind === 'remove-trust' ? {
      title: '移除设备信任', description: '此设备将从受信任设备列表中移除。', label: '移除信任', danger: true,
      run: async () => { await api.removeTrustedDevice({id: action.id}); await result.refresh(true) },
    } : {
      title: code ? '撤销 Clara Code 授权' : '退出此设备',
      description: code ? revokeCodeDescription(action.session.deviceName) + (action.session.trustedDeviceId ? '同时移除设备信任。' : '')
        : action.session.trustedDeviceId ? '此设备会退出登录并移除信任。' : '此设备需要重新登录。',
      label: code ? '撤销授权' : '退出登录', danger: true,
      run: async () => {
        await api.revokeSession({id: action.session.id})
        await result.refresh(true)
      },
    }} />}
  </div>
}
