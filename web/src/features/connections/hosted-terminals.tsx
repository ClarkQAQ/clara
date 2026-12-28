import { useState } from 'react'
import type { HostedTerminal } from '../../rpc/cloud/v1/workspace_pb'
import { t } from '../../shared/i18n'
import { ConfirmAction } from '../../shared/ui/dialog'
import { SettingRow, SettingsGroup, StatusLabel } from '../../shared/ui/forms/settings-components'
import type { useConnections } from './use-connections'

function windowStatus(window: HostedTerminal) {
  if (window.locked) return t('connections.terminalLocked')
  switch (window.status) {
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
  const [target, setTarget] = useState<HostedTerminal>()
  const {snapshot, client, change} = connections
  if (!snapshot?.terminals.length && !target) return null
  const desktops = new Map(snapshot?.desktopDevices.map(device => [device.id, device.name]))
  return <SettingsGroup title={t('connections.terminals')}>
    {snapshot?.terminals.map(window => {
      const device = window.scheme === 'local' ? t('connections.terminalCloud')
        : window.scheme === 'ssh' ? 'SSH · ' + window.alias : desktops.get(window.alias) ?? window.alias
      const name = windowName(window)
      return <SettingRow key={window.id} className="connection-row" label={name}
        description={[device, window.conversationTitle].filter(Boolean).join(' · ')}>
        <StatusLabel tone={!window.locked && window.status === 'running' ? 'success' : 'neutral'}>{windowStatus(window)}</StatusLabel>
        <button type="button" className="chip danger" disabled={blocked || window.locked}
          aria-label={t('connections.terminalClose', {name})} onClick={() => setTarget(window)}>
          {window.status === 'closing' ? t('common.retry') : t('common.close')}
        </button>
      </SettingRow>
    })}
    {target && <ConfirmAction close={() => setTarget(undefined)} action={{
      title: t('connections.terminalClose', {name: windowName(target)}), description: t('chat.terminal.confirm'),
      label: t('chat.terminal.end'), danger: true,
      run: () => change('close-terminal', () => client.closeHostedTerminal({id: target.id})),
    }} />}
  </SettingsGroup>
}
