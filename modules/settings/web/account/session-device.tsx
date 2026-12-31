import { t } from '../../../../web/src/shared/i18n'
import { Smartphone, Tablet } from 'lucide-react'
import { SessionClientType, type Session } from '../../../../web/src/rpc/cloud/v1/accounts_pb'
import { DesktopIcon } from '../../../../web/src/shared/ui/openai-icons'
import { sessionPlatforms } from '@clara/connections/web/device-labels'

type ClientInfo = Pick<Session, 'browser' | 'platform' | 'deviceName' | 'clientType'>

export function deviceLabel(item: ClientInfo) {
  switch (item.clientType) {
    case SessionClientType.BROWSER: return item.browser || t('settings.browser')
    case SessionClientType.DESKTOP: return 'Clara Code'
    case SessionClientType.DELEGATED: return t('app.impersonation')
    default: return t('settings.sessions')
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
