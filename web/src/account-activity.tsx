import { useCallback, useEffect, useRef, useState } from 'react'
import { Smartphone, Tablet } from 'lucide-react'
import { api } from './api'
import { AuthenticatorCodeDialog } from './account-mfa'
import { accountDate, clockTime, formatAccountTime, shortDateTime } from './account-time'
import { ConfirmAction } from './dialog'
import { DesktopIcon } from './openai-icons'
import { PanelStatus, usePanel } from './panels'
import { usePreferences } from './preferences'
import { SettingRow, SettingsGroup, StatusLabel } from './settings-components'
import { SessionClientType, type Session, type SecurityEvent } from './rpc/cloud/v1/accounts_pb'

const sessionPlatforms: Record<string, string> = {
  android: 'Android', chromeos: 'ChromeOS', ios: 'iOS', ipados: 'iPadOS',
  linux: 'Linux', macos: 'macOS', windows: 'Windows',
}

type ClientInfo = Pick<Session, 'browser' | 'platform' | 'deviceName' | 'clientType'>

function deviceLabel(item: ClientInfo) {
  switch (item.clientType) {
    case SessionClientType.BROWSER: return item.browser || '浏览器'
    case SessionClientType.DESKTOP: return '设备 Agent'
    case SessionClientType.DELEGATED: return '代登录会话'
    default: return '登录会话'
  }
}

function deviceDetails(item: ClientInfo) {
  const title = deviceLabel(item)
  return [item.deviceName !== title ? item.deviceName : '', sessionPlatforms[item.platform]].filter(Boolean)
}

function DeviceIcon({platform}: {platform: string}) {
  const Icon = platform === 'ipados' ? Tablet : platform === 'ios' || platform === 'android' ? Smartphone : DesktopIcon
  return <Icon aria-hidden="true" />
}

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
        `有效至 ${formatAccountTime(item.expiresAt, timezone, shortDateTime)}`,
      ].filter(Boolean).join(' · ')}>
        {item.canTrust && <button type="button" className="chip" onClick={() => setTrust(true)}>信任此设备</button>}
        {item.trustedDeviceId && <button type="button" className="chip" onClick={() => removeTrust(item.trustedDeviceId)}>移除信任</button>}
        <button type="button" className="chip danger" disabled={item.current} onClick={() => setAction({kind: 'revoke', session: item})}>退出登录</button>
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
      title: '退出此设备',
      description: action.session.trustedDeviceId ? '此设备会退出登录并移除信任。' : '此设备需要重新登录。',
      label: '退出登录', danger: true,
      run: async () => {
        await api.revokeSession({id: action.session.id})
        await result.refresh(true)
      },
    }} />}
  </div>
}

const historyLabels: Record<string, string> = {
  'account.login': '登录成功',
  'account.logout': '退出登录',
  'account.password.change': '更改密码',
  'account.email.change': '更换邮箱',
  'account.update': '管理员更新账号',
  'account.passkey.add': '添加通行密钥',
  'account.passkey.rename': '重命名通行密钥',
  'account.passkey.remove': '移除通行密钥',
  'account.passkey.counter_anomaly': '通行密钥验证异常',
  'account.mfa.enable': '启用身份验证器 App',
  'account.mfa.disable': '关闭身份验证器 App',
  'account.mfa.recovery_regenerate': '重新生成恢复码',
  'account.session.revoke': '退出设备',
  'account.session.revoke_all': '全部退出登录',
  'account.device.trust': '信任设备',
  'account.device.untrust': '移除设备信任',
  'account.login_link.redeem': '代登录',
  'account.api_key.rotate': '轮换 API 密钥',
  'account.oidc.link': '关联第三方登录',
  'account.oidc.unlink': '解除第三方登录关联',
  'account.nostr.link': '关联 Nostr',
  'account.nostr.unlink': '解除 Nostr 关联',
}

const dateStyle: Intl.DateTimeFormatOptions = {dateStyle: 'long'}

export function AccountSecurityHistory() {
  const {timezone} = usePreferences()
  const [events, setEvents] = useState<SecurityEvent[]>([])
  const [cursor, setCursor] = useState('')
  const [error, setError] = useState(false)
  const [busy, setBusy] = useState(true)
  const pending = useRef<AbortController>(null)

  const load = useCallback(async (next: string) => {
    if (pending.current) return
    const controller = new AbortController()
    pending.current = controller
    setBusy(true)
    setError(false)
    try {
      const page = await api.listSecurityHistory({cursor: next, limit: 40}, {signal: controller.signal})
      if (controller.signal.aborted) return
      setEvents(current => next ? [...current, ...page.events] : page.events)
      setCursor(page.nextCursor)
    } catch {
      if (!controller.signal.aborted) setError(true)
    } finally {
      if (pending.current === controller) {
        pending.current = null
        setBusy(false)
      }
    }
  }, [])

  useEffect(() => {
    void load('')
    return () => { pending.current?.abort(); pending.current = null }
  }, [load])

  const grouped = new Map<string, SecurityEvent[]>()
  for (const item of events) {
    const date = accountDate(item.occurredAt, timezone).toString()
    const group = grouped.get(date)
    if (group) group.push(item)
    else grouped.set(date, [item])
  }
  return <div className="account-settings">
    {grouped.size === 0 && <PanelStatus busy={busy} error={error ? '读取失败，请重试' : ''} refresh={() => void load('')} />}
    {!busy && !error && grouped.size === 0 && <p className="subtle">暂无安全历史记录</p>}
    {Array.from(grouped, ([date, items]) => <SettingsGroup key={date} title={formatAccountTime(items[0].occurredAt, timezone, dateStyle)}>
      {items.map(item => <SettingRow key={String(item.id)} label={<span className="account-session-label">
        <DeviceIcon platform={item.platform} />{historyLabels[item.action] ?? '安全活动'}
      </span>} description={[
        item.clientType || item.browser ? deviceLabel(item) : '',
        ...deviceDetails(item), formatAccountTime(item.occurredAt, timezone, clockTime),
      ].filter(Boolean).join(' · ')} />)}
    </SettingsGroup>)}
    {cursor && <div className="account-history-continuation">
      <button type="button" className="chip" disabled={busy} onClick={() => void load(cursor)}>{busy ? '正在读取…' : error ? '重试' : '加载更多'}</button>
    </div>}
  </div>
}
