import type { SecurityEvent } from '../../../rpc/cloud/v1/accounts_pb'
import { api } from '../../../shared/api/api'
import { accountDate, clockTime, formatAccountTime } from '../../../shared/lib/account-time'
import { usePreferences } from '../../../shared/preferences/preferences-context'
import { ListContinuation, ListStatus, mergeListRows, usePagedList } from '../../../shared/ui/forms/paged-list'
import { SettingRow, SettingsGroup } from '../../../shared/ui/forms/settings-components'
import { connectionActionLabels } from '../../connections/device-labels'
import { deviceDetails, DeviceIcon, deviceLabel } from './session-device'

const historyLabels: Record<string, string> = {
  ...connectionActionLabels,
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
  const history = usePagedList({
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
    {history.data && grouped.size === 0 && <p className="subtle">暂无安全历史记录</p>}
    {Array.from(grouped, ([date, items]) => <SettingsGroup key={date} title={formatAccountTime(items[0].occurredAt, timezone, dateStyle)}>
      {items.map(item => <SettingRow key={String(item.id)} label={<span className="account-session-label">
        <DeviceIcon platform={item.platform} />{historyLabels[item.action] ?? '安全活动'}
      </span>} description={[
        item.clientType || item.browser ? deviceLabel(item) : '',
        ...deviceDetails(item), formatAccountTime(item.occurredAt, timezone, clockTime),
      ].filter(Boolean).join(' · ')} />)}
    </SettingsGroup>)}
    <ListContinuation {...history} />
  </div>
}
