import { DevicePreview } from './device-preview'
import { useErrorMessage } from '../../../web/src/shared/errors/use-error-message'
import { t } from '../../../web/src/shared/i18n'
import { Pencil } from 'lucide-react'
import { useRef, useState } from 'react'
import type { DesktopDevice } from '../../../web/src/rpc/cloud/v1/workspace_pb'
import { reasonMessage } from '../../../web/src/shared/errors/errors'
import { formatAccountTime, shortDateTime } from '../../../web/src/shared/lib/account-time'
import { usePreferences } from '../../../web/src/shared/preferences/preferences-context'
import { Dialog } from '../../../web/src/shared/ui/dialog'
import { Switch } from '../../../web/src/shared/ui/form-controls'
import { SettingRow, StatusLabel } from '../../../web/src/shared/ui/forms/settings-components'
import { DesktopIcon } from '../../../web/src/shared/ui/openai-icons'
import { TooltipButton } from '../../../web/src/shared/ui/tooltip'
import { sessionPlatforms } from './device-labels'

export type DesktopAction = 'rename-desktop' | 'revoke-desktop'

export function ConnectionNameForm({ desktopName, busy, close, save }: {
  desktopName?: string; busy: boolean; close: () => void; save: (name: string) => Promise<void>
}) {
  const field = useRef<HTMLInputElement>(null)
  const [name, setName] = useState(desktopName ?? '')
  const [issue, setIssue] = useErrorMessage()
  const rename = desktopName !== undefined
  const value = rename ? name.replace(/[\p{Cc}\p{White_Space}]+/gu, ' ').trim() : name.trim()
  const tooLong = rename && Array.from(value).length > 80
  const disabled = busy || !value || tooLong || value === desktopName
  const error = tooLong ? reasonMessage('desktop_name_invalid') : issue
  return <Dialog title={rename ? t('connections.renameDevice') : t('connections.createKey')} className="connection-dialog"
    close={close} closeDisabled={busy} initialFocus={field}>
    <form className="work-form connection-form" onSubmit={event => {
      event.preventDefault()
      if (disabled) return
      setIssue(undefined)
      void save(value).then(close).catch(reason => setIssue(reason))
    }}>
      <label>{rename ? t('connections.deviceName') : t('connections.keyName')}<input ref={field} value={name}
        onChange={event => { setName(event.target.value); setIssue(undefined) }}
        maxLength={rename ? undefined : 240} placeholder={rename ? undefined : t('connections.deviceExample')}
        aria-invalid={tooLong || undefined} required disabled={busy} /></label>
      {error && <p className="connection-error" role="alert">{error}</p>}
      <div className="dialog-actions">
        <button type="button" className="chip" disabled={busy} onClick={close}>{t('common.cancel')}</button>
        <button className="primary" disabled={disabled}>{rename ? t('common.save') : t('common.create')}{busy && t('connections.inProgress')}</button>
      </div>
    </form>
  </Dialog>
}

export function DesktopDeviceRow({device, accountId, blocked, toggle, open}: {
  device: DesktopDevice; accountId?: string; blocked: boolean; toggle: (enabled: boolean) => void
  open: (kind: DesktopAction, button: HTMLButtonElement) => void
}) {
  const {timezone} = usePreferences()
  const details = [
    sessionPlatforms[device.platform] ?? device.platform,
    device.lastSeenAt ? (device.online ? t('connections.connected') : t('connections.lastOnline')) + formatAccountTime(device.lastSeenAt, timezone, shortDateTime) : '',
  ].filter(Boolean).join(' · ')
  return <SettingRow className="connection-row" label={
    <span className="connection-desktop" id={'desktop-' + device.id} tabIndex={-1}>
      <span className="connection-icon" aria-hidden="true"><DesktopIcon /></span>
      <span className="connection-name">
        <DevicePreview className="connection-desktop-title" kind="desktop" accountId={accountId} id={device.id} name={device.name}>
          <TooltipButton className="icon" label={t('connections.renameLabel', { name: device.name })} tooltip={t('common.rename')} side="above" disabled={blocked}
            onClick={event => open('rename-desktop', event.currentTarget)}><Pencil /></TooltipButton>
        </DevicePreview>
        {details && <small>{details}</small>}
      </span>
    </span>
  }>
    <StatusLabel tone={device.online ? 'success' : 'neutral'}>{device.online ? t('connections.online') : t('connections.offline')}</StatusLabel>
    <Switch label={t('connections.access')} aria-label={t('connections.allow', { name: device.name })} checked={device.enabled} disabled={blocked}
      onChange={event => toggle(event.target.checked)} />
    <button type="button" className="chip danger" disabled={blocked} aria-label={t('connections.revokeLabel', { name: device.name })}
      onClick={event => open('revoke-desktop', event.currentTarget)}>{t('connections.revoke')}</button>
  </SettingRow>
}
