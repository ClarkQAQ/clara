import { Pencil } from 'lucide-react'
import { useRef, useState } from 'react'
import type { DesktopDevice } from '../../rpc/cloud/v1/workspace_pb'
import { errorMessage, reasonMessage } from '../../shared/errors/errors'
import { formatAccountTime, shortDateTime } from '../../shared/lib/account-time'
import { usePreferences } from '../../shared/preferences/preferences-context'
import { Dialog } from '../../shared/ui/dialog'
import { Switch } from '../../shared/ui/form-controls'
import { SettingRow, StatusLabel } from '../../shared/ui/forms/settings-components'
import { DesktopIcon } from '../../shared/ui/openai-icons'
import { TooltipButton } from '../../shared/ui/tooltip'
import { sessionPlatforms } from './device-labels'

export type DesktopAction = 'rename-desktop' | 'revoke-desktop'

export function ConnectionNameForm({ desktopName, busy, close, save }: {
  desktopName?: string; busy: boolean; close: () => void; save: (name: string) => Promise<void>
}) {
  const field = useRef<HTMLInputElement>(null)
  const [name, setName] = useState(desktopName ?? '')
  const [issue, setIssue] = useState('')
  const rename = desktopName !== undefined
  const value = rename ? name.replace(/[\p{Cc}\p{White_Space}]+/gu, ' ').trim() : name.trim()
  const tooLong = rename && Array.from(value).length > 80
  const disabled = busy || !value || tooLong || value === desktopName
  const error = tooLong ? reasonMessage('desktop_name_invalid') : issue
  return <Dialog title={rename ? '重命名设备' : '创建 SSH 密钥'} className="connection-dialog"
    close={close} closeDisabled={busy} initialFocus={field}>
    <form className="work-form connection-form" onSubmit={event => {
      event.preventDefault()
      if (disabled) return
      setIssue('')
      void save(value).then(close).catch(reason => setIssue(errorMessage(reason)))
    }}>
      <label>{rename ? '设备名称' : '密钥名称'}<input ref={field} value={name}
        onChange={event => { setName(event.target.value); setIssue('') }}
        maxLength={rename ? undefined : 240} placeholder={rename ? undefined : '例如家用设备'}
        aria-invalid={tooLong || undefined} required disabled={busy} /></label>
      {error && <p className="connection-error" role="alert">{error}</p>}
      <div className="dialog-actions">
        <button type="button" className="chip" disabled={busy} onClick={close}>取消</button>
        <button className="primary" disabled={disabled}>{rename ? '保存' : '创建'}{busy && '中…'}</button>
      </div>
    </form>
  </Dialog>
}

export function DesktopDeviceRow({device, blocked, toggle, open}: {
  device: DesktopDevice; blocked: boolean; toggle: (enabled: boolean) => void
  open: (kind: DesktopAction, button: HTMLButtonElement) => void
}) {
  const {timezone} = usePreferences()
  const details = [
    sessionPlatforms[device.platform] ?? device.platform,
    device.lastSeenAt ? (device.online ? '连接于 ' : '上次在线 ') + formatAccountTime(device.lastSeenAt, timezone, shortDateTime) : '',
  ].filter(Boolean).join(' · ')
  return <SettingRow className="connection-row" label={
    <span className="connection-desktop" id={'desktop-' + device.id} tabIndex={-1}>
      <span className="connection-icon" aria-hidden="true"><DesktopIcon /></span>
      <span className="connection-name">
        <span className="connection-desktop-title">{device.name}
          <TooltipButton className="icon" label={`重命名 ${device.name}`} tooltip="重命名" side="above" disabled={blocked}
            onClick={event => open('rename-desktop', event.currentTarget)}><Pencil /></TooltipButton>
        </span>
        {details && <small>{details}</small>}
      </span>
    </span>
  }>
    <StatusLabel tone={device.online ? 'success' : 'neutral'}>{device.online ? '在线' : '离线'}</StatusLabel>
    <Switch label="设备访问" aria-label={`允许访问 ${device.name}`} checked={device.enabled} disabled={blocked}
      onChange={event => toggle(event.target.checked)} />
    <button type="button" className="chip danger" disabled={blocked} aria-label={`撤销授权 ${device.name}`}
      onClick={event => open('revoke-desktop', event.currentTarget)}>撤销授权</button>
  </SettingRow>
}
