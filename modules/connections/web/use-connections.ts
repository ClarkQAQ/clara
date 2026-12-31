import { usePageChange } from '../../../web/src/shared/api/page-events'
import { useErrorMessage } from '../../../web/src/shared/errors/use-error-message'
import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import type { DesktopDevice, Device, ListDevicesResponse } from '../../../web/src/rpc/cloud/v1/workspace_pb'
import { api } from '../../../web/src/shared/api/api'

type ConnectionClient = Pick<typeof api, 'listDevices' | 'closeHostedTerminal' | 'removePendingTerminalClose' | 'putDevice' | 'setDeviceEnabled' | 'deleteDevice'
  | 'probeDevice' | 'createSSHKey' | 'deleteSSHKey' | 'renameDesktopDevice' | 'setDesktopDeviceEnabled' | 'revokeSession'>

function connectionClient(accountId?: string): ConnectionClient {
  if (accountId === undefined) return api
  return {
    listDevices: (_, options) => api.adminListDevices({accountId}, options),
    removePendingTerminalClose: ({id}) => api.adminRemovePendingTerminalClose({accountId, id}),
    closeHostedTerminal: ({id}) => api.adminCloseHostedTerminal({accountId, id}),
    putDevice: ({device, createOnly}) => api.adminPutDevice({accountId, device, createOnly}),
    setDeviceEnabled: ({alias, enabled}) => api.adminSetDeviceEnabled({accountId, alias, enabled}),
    deleteDevice: ({alias}) => api.adminDeleteDevice({accountId, alias}),
    probeDevice: ({alias}) => api.adminProbeDevice({accountId, alias}),
    createSSHKey: ({name}) => api.adminCreateSSHKey({accountId, name}),
    deleteSSHKey: ({id}) => api.adminDeleteSSHKey({accountId, id}),
    renameDesktopDevice: ({id, name}) => api.adminRenameDesktopDevice({accountId, id, name}),
    setDesktopDeviceEnabled: ({id, enabled}) => api.adminSetDesktopDeviceEnabled({accountId, id, enabled}),
    revokeSession: ({id}) => api.adminRevokeDesktopDevice({accountId, sessionId: id}),
  }
}

export function useConnections(accountId?: string, live = true) {
  const client = useMemo(() => connectionClient(accountId), [accountId])
  const request = useRef<AbortController>(undefined)
  const changing = useRef(false)
  const [snapshot, setSnapshot] = useState<ListDevicesResponse>()
  const [issue, setIssue] = useErrorMessage()
  const [loading, setLoading] = useState(true)
  const [operation, setOperation] = useState('')

  const read = useCallback(async (quiet = false) => {
    request.current?.abort()
    const controller = new AbortController()
    request.current = controller
    if (!quiet) {
      setLoading(true)
      setIssue(undefined)
    }
    try {
      const list = await client.listDevices({}, { signal: controller.signal })
      if (controller.signal.aborted || (quiet && changing.current)) return
      setSnapshot(list)
      setIssue(undefined)
    } catch (reason) {
      if (!controller.signal.aborted) setIssue(reason)
    } finally {
      if (!controller.signal.aborted) setLoading(false)
    }
  }, [client])

  const paused = !live && !!snapshot
  function refresh() {
    if (!changing.current) void read(true)
  }
  usePageChange(accountId ? ['devices', 'terminals', 'admin-devices'] : ['devices', 'terminals'], refresh, !paused)
  useEffect(() => {
    if (paused) return
    void read(true)
    return () => request.current?.abort()
  }, [read, paused])

  async function change(label: string, mutate: () => Promise<unknown>) {
    if (changing.current) return
    changing.current = true
    setOperation(label)
    try {
      await mutate()
      if (!request.current?.signal.aborted) await read()
    } finally {
      changing.current = false
      setOperation('')
    }
  }

  async function toggle(item: Device | DesktopDevice, enabled: boolean) {
    if (changing.current || !snapshot) return
    try {
      if ('alias' in item) {
        setSnapshot({ ...snapshot, devices: snapshot.devices.map(device => device.alias === item.alias ? { ...device, enabled } : device) })
        await change('access', () => client.setDeviceEnabled({ alias: item.alias, enabled }))
      } else {
        setSnapshot({ ...snapshot, desktopDevices: snapshot.desktopDevices.map(device => device.id === item.id ? { ...device, enabled } : device) })
        await change('access', () => client.setDesktopDeviceEnabled({ id: item.id, enabled }))
      }
    } catch (reason) {
      setSnapshot(snapshot)
      throw reason
    }
  }

  return {accountId, client, snapshot, issue, loading, operation, read, change, toggle}
}
