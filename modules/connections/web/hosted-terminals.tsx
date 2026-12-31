import { useState } from 'react'
import type { HostedTerminal, ListDevicesResponse } from '../../../web/src/rpc/cloud/v1/workspace_pb'
import { useErrorReporter } from '../../../web/src/shared/errors/error-provider'
import { t } from '../../../web/src/shared/i18n'
import { ConfirmAction } from '../../../web/src/shared/ui/dialog'
import { SettingRow, SettingsGroup, StatusLabel } from '../../../web/src/shared/ui/forms/settings-components'
import { DevicePreview } from './device-preview'
import type { useConnections } from './use-connections'

function windowStatus(window: HostedTerminal, snapshot?: ListDevicesResponse) {
  if (window.status === 'closing') return 'closing'
  if (window.locked) return 'locked'
  if (window.status === 'running' || window.status === 'opening') {
    if (window.scheme === 'device') {
      const device = snapshot?.desktopDevices.find(item => item.id === window.alias)
      if (!device?.online) return 'offline'
      if (!device.enabled) return 'paused'
    }
    if (window.scheme === 'ssh') {
      const host = snapshot?.devices.find(item => item.alias === window.alias)
      if (!snapshot?.sshEnabled || !host?.enabled || host.status?.enabled === false) return 'paused'
      if (host.status?.state === 'offline') return 'offline'
    }
  }
  return window.status
}

function statusLabel(status: string) {
  switch (status) {
    case 'locked': return t('connections.terminalLocked')
    case 'offline': return t('connections.offline')
    case 'paused': return t('common.state.paused')
    case 'opening': return t('connections.terminalOpening')
    case 'running': return t('common.state.running')
    case 'interrupted': return t('chat.terminal.interrupted')
    case 'closing': return t('connections.terminalClosing')
    case 'exited': return t('connections.terminalExited')
    default: return t('chat.terminal.reconnecting')
  }
}

function windowName(window: HostedTerminal) {
  const name = window.name || t('chat.terminal.defaultName', {number: window.number})
  return window.conversationTitle ? name : name + ' · ' + window.id.slice(-8)
}

export function HostedTerminals({connections, blocked}: {
  connections: ReturnType<typeof useConnections>
  blocked: boolean
}) {
  const report = useErrorReporter()
  const [target, setTarget] = useState<{window: HostedTerminal; remove?: boolean}>()
  const {snapshot, client, change, accountId} = connections
  if (!snapshot?.terminals.length && !target) return null
  const desktops = new Map(snapshot?.desktopDevices.map(device => [device.id, device.name]))
  const close = (id: string) => change('close-terminal', () => client.closeHostedTerminal({id}))
  const unavailable = target && ['offline', 'paused', 'reconnecting'].includes(windowStatus(target.window, snapshot))
  return <SettingsGroup title={t('connections.terminals')}>
    {snapshot?.terminals.map(window => {
      const device = window.scheme === 'local' ? t('connections.terminalCloud')
        : window.scheme === 'ssh' ? 'SSH · ' + window.alias : desktops.get(window.alias) ?? window.alias
      const kind = window.scheme === 'device' ? 'desktop' : window.scheme === 'ssh' ? 'ssh' : undefined
      const name = windowName(window)
      const status = windowStatus(window, snapshot)
      return <SettingRow key={window.id} className="connection-row" label={name} description={<>
        {kind ? <DevicePreview accountId={accountId} kind={kind} id={window.alias} name={device} /> : device}
        {window.conversationTitle && ' · ' + window.conversationTitle}
      </>}>
        <StatusLabel tone={status === 'running' ? 'success' : status === 'closing' ? 'warning' : 'neutral'}>{statusLabel(status)}</StatusLabel>
        {status === 'closing' ? <>
          <button type="button" className="chip" disabled={blocked} onClick={() => void close(window.id).catch(report)}>{t('common.retry')}</button>
          <button type="button" className="chip danger" disabled={blocked} onClick={() => setTarget({window, remove: true})}>
            {t('connections.removeRecord')}
          </button>
        </> : <button type="button" className="chip danger" disabled={blocked || window.locked}
          aria-label={t('connections.terminalClose', {name})} onClick={() => setTarget({window})}>{t('common.close')}</button>}
      </SettingRow>
    })}
    {target && <ConfirmAction close={() => setTarget(undefined)} action={target.remove ? {
      title: t('connections.removeTitle', {name: windowName(target.window)}), description: t('connections.removeWarning'),
      label: t('connections.removeRecord'), danger: true,
      run: () => change('remove-terminal', () => client.removePendingTerminalClose({id: target.window.id})),
    } : {
      title: t('connections.terminalClose', {name: windowName(target.window)}),
      description: unavailable ? t('connections.offlineClose') : t('chat.terminal.confirm'),
      label: t('chat.terminal.end'), danger: true, run: () => close(target.window.id),
    }} />}
  </SettingsGroup>
}
