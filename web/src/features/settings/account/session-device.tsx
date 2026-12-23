import { Smartphone, Tablet } from 'lucide-react'
import { SessionClientType, type Session } from '../../../rpc/cloud/v1/accounts_pb'
import { DesktopIcon } from '../../../shared/ui/openai-icons'
import { sessionPlatforms } from '../../connections/device-labels'

type ClientInfo = Pick<Session, 'browser' | 'platform' | 'deviceName' | 'clientType'>

export function deviceLabel(item: ClientInfo) {
  switch (item.clientType) {
    case SessionClientType.BROWSER: return item.browser || '浏览器'
    case SessionClientType.DESKTOP: return 'Clara Code'
    case SessionClientType.DELEGATED: return '代登录会话'
    default: return '登录会话'
  }
}

export function deviceDetails(item: ClientInfo) {
  const title = deviceLabel(item)
  return [item.deviceName !== title ? item.deviceName : '', sessionPlatforms[item.platform]].filter(Boolean)
}

export function DeviceIcon({platform}: {platform: string}) {
  const Icon = platform === 'ipados' ? Tablet : platform === 'ios' || platform === 'android' ? Smartphone : DesktopIcon
  return <Icon aria-hidden="true" />
}
