import { DevicePreview } from './device-preview'
import { t } from '../../../web/src/shared/i18n'
import type { ListDevicesResponse } from '../../../web/src/rpc/cloud/v1/workspace_pb'
import { DesktopIcon } from '../../../web/src/shared/ui/openai-icons'
import { sshStatus } from './device-status'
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
        <div><DevicePreview kind="desktop" id={item.id} name={item.name} /><small>{!item.enabled && t('connections.disabled')}{item.online ? t('connections.online') : t('connections.offline')}</small></div>
      </div>)}
    </section>
    {snapshot.sshEnabled && <section><h3>{t('connections.ssh')}</h3>
      {!snapshot.devices.length && <p className="subtle">{t('connections.noSsh')}</p>}
      {snapshot.devices.map(device => {
        const {state, label, checked} = sshStatus(device)
        return <div key={device.alias} className="profile-device">
          <span data-connected={state === 'online'}><DesktopIcon /></span>
          <div><DevicePreview kind="ssh" id={device.alias} name={device.alias} />
            <small>{label}{checked && ' · ' + checked}</small></div>
        </div>
      })}
    </section>}
  </>
}
