import { t } from '../../shared/i18n'
import type { ListDevicesResponse } from '../../rpc/cloud/v1/workspace_pb'
import { DesktopIcon } from '../../shared/ui/openai-icons'
import { deviceTestLabel } from './device-status'
import { useConnections } from './use-connections'

export function AgentConnections() {
  const {snapshot, issue, read} = useConnections()
  if (issue) return <div className="connections-feedback" role="alert">
    <p>{issue}</p><button type="button" className="chip" onClick={() => void read()}>{t('connections.reload')}</button>
  </div>
  if (!snapshot) return <p className="connections-feedback" role="status">{t('connections.loading')}</p>
  return <AgentConnectionList snapshot={snapshot} />
}

function AgentConnectionList({snapshot}: {snapshot: ListDevicesResponse}) {
  return <>
    <section><h3>{t('connections.local')}</h3>
      {!snapshot.desktopDevices.length && <p className="subtle">{t('connections.empty')}</p>}
      {snapshot.desktopDevices.map(item => <div key={item.id} className="profile-device">
        <span data-connected={item.online && item.enabled}><DesktopIcon /></span>
        <div>{item.name}<small>{!item.enabled && t('connections.disabled')}{item.online ? t('connections.online') : t('connections.offline')}</small></div>
      </div>)}
    </section>
    {snapshot.sshEnabled && <section><h3>{t('connections.ssh')}</h3>
      {!snapshot.devices.length && <p className="subtle">{t('connections.noSsh')}</p>}
      {snapshot.devices.map(device => <div key={device.alias} className="profile-device">
        <span data-connected={!!device.keyId && device.connected && device.enabled}><DesktopIcon /></span>
        <div>{device.alias}<small>{!device.enabled && t('connections.disabled')}{deviceTestLabel(device)}</small></div>
      </div>)}
    </section>}
  </>
}
