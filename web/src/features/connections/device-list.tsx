import { KeyRound, Terminal } from 'lucide-react'
import type { DesktopDevice } from '../../rpc/cloud/v1/workspace_pb'
import type { ErrorHandler } from '../../shared/errors/error-handler'
import { Switch } from '../../shared/ui/form-controls'
import { SettingRow, SettingsGroup, StatusLabel } from '../../shared/ui/forms/settings-components'
import { DesktopDeviceRow, type DesktopAction } from './desktop-device'
import { canEnable, deviceTestLabel } from './device-status'
import { CopyPublicKey } from './public-key'
import type { useConnections } from './use-connections'

export const views = [
  { id: 'ssh', label: 'SSH 连接', add: '添加 SSH 连接' },
  { id: 'keys', label: 'SSH 密钥', add: '创建 SSH 密钥' },
  { id: 'desktop', label: '本地设备' },
] as const

export type View = typeof views[number]['id']
export type Overlay =
  | { kind: 'device' | 'remove-device'; alias: string }
  | { kind: 'device-form'; alias?: string }
  | { kind: 'key' | 'remove-key'; id: string }
  | { kind: 'key-form' }
  | { kind: DesktopAction; device: DesktopDevice }

export function DeviceList({view, showSSH, connections, blocked, open, report}: {
  view: View
  showSSH: boolean
  connections: ReturnType<typeof useConnections>
  blocked: boolean
  open: (target: Overlay, button: HTMLButtonElement) => void
  report: ErrorHandler
}) {
  const {snapshot, issue, loading, read, toggle} = connections
  const devices = snapshot?.devices ?? []
  const keys = snapshot?.sshKeys ?? []
  return <SettingsGroup title={snapshot && !showSSH ? '本地设备' : undefined}>
    {issue && <div className="connections-feedback" role="alert">
      <p>{issue}</p><button type="button" className="chip" onClick={() => void read()}>重新读取</button>
    </div>}
    {!snapshot && loading && <p className="connections-feedback" role="status">正在读取连接…</p>}
    {snapshot && view === 'desktop' && <>
      {!snapshot.desktopDevices.length && <p className="connection-empty">暂无本地设备</p>}
      {snapshot.desktopDevices.map(item => <DesktopDeviceRow key={item.id} device={item} blocked={blocked}
        toggle={enabled => void toggle(item, enabled).catch(report)}
        open={(kind, button) => open({kind, device: item}, button)} />)}
    </>}
    {snapshot && view === 'keys' && <>
      {!keys.length && <p className="connection-empty">暂无 SSH 密钥</p>}
      {keys.map(item => <SettingRow key={item.id} className="connection-row" label={
        <button type="button" className="connection-row-button" onClick={event => open({ kind: 'key', id: item.id }, event.currentTarget)}>
          <span className="connection-icon" aria-hidden="true"><KeyRound /></span>
          <span className="connection-name">{item.name}<small>{item.fingerprint}</small></span>
        </button>
      }>
        <CopyPublicKey value={item} report={report} iconOnly />
        <button type="button" className="chip danger" disabled={blocked} aria-label={`删除 SSH 密钥 ${item.name}`}
          onClick={event => open({kind: 'remove-key', id: item.id}, event.currentTarget)}>删除</button>
      </SettingRow>)}
    </>}
    {snapshot && view === 'ssh' && <>
      {!devices.length && <p className="connection-empty">暂无 SSH 连接</p>}
      {devices.map(item => <SettingRow key={item.alias} className="connection-row" label={
        <button type="button" className="connection-row-button" id={'ssh-' + item.alias} onClick={event => open({ kind: 'device', alias: item.alias }, event.currentTarget)}>
          <span className="connection-icon" aria-hidden="true"><Terminal /></span>
          <span className="connection-name">{item.alias}<small className="connection-endpoint">
            {item.username}@{item.address}{item.jumpAlias && ` · 经由 ${item.jumpAlias}`}
          </small></span>
        </button>
      }>
        <StatusLabel tone={!item.keyId ? 'warning' : !item.checkedAt ? 'neutral' : item.connected ? 'success' : 'danger'}>
          {deviceTestLabel(item)}
        </StatusLabel>
        <Switch label="启用" aria-label={`启用 ${item.alias}`}
          checked={item.enabled} disabled={blocked || !canEnable(item)} onChange={event => void toggle(item, event.target.checked).catch(report)} />
        <button type="button" className="chip danger" disabled={blocked} aria-label={`删除 SSH 连接 ${item.alias}`}
          onClick={event => open({kind: 'remove-device', alias: item.alias}, event.currentTarget)}>删除</button>
      </SettingRow>)}
    </>}
  </SettingsGroup>
}
