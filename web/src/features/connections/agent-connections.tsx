import type { ListDevicesResponse } from '../../rpc/cloud/v1/workspace_pb'
import { DesktopIcon } from '../../shared/ui/openai-icons'
import { deviceTestLabel } from './device-status'
import { useConnections } from './use-connections'

export function AgentConnections() {
  const {snapshot, issue, read} = useConnections()
  if (issue) return <div className="connections-feedback" role="alert">
    <p>{issue}</p><button type="button" className="chip" onClick={() => void read()}>重新读取</button>
  </div>
  if (!snapshot) return <p className="connections-feedback" role="status">正在读取连接…</p>
  return <AgentConnectionList snapshot={snapshot} />
}

function AgentConnectionList({snapshot}: {snapshot: ListDevicesResponse}) {
  return <>
    <section><h3>本地设备</h3>
      {!snapshot.desktopDevices.length && <p className="subtle">暂无本地设备</p>}
      {snapshot.desktopDevices.map(item => <div key={item.id} className="profile-device">
        <span data-connected={item.online && item.enabled}><DesktopIcon /></span>
        <div>{item.name}<small>{!item.enabled && '未启用 · '}{item.online ? '在线' : '离线'}</small></div>
      </div>)}
    </section>
    {snapshot.sshEnabled && <section><h3>SSH 连接</h3>
      {!snapshot.devices.length && <p className="subtle">暂无 SSH 连接</p>}
      {snapshot.devices.map(device => <div key={device.alias} className="profile-device">
        <span data-connected={!!device.keyId && device.connected && device.enabled}><DesktopIcon /></span>
        <div>{device.alias}<small>{!device.enabled && '未启用 · '}{deviceTestLabel(device)}</small></div>
      </div>)}
    </section>}
  </>
}
