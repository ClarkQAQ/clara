import { t } from '../../../web/src/shared/i18n'
import { relativeAccountTime } from '../../../web/src/shared/lib/account-time'
import type { Device, DeviceConnection } from '../../../web/src/rpc/cloud/v1/workspace_pb'

export type DeviceInput = Pick<Device, 'alias' | 'address' | 'username' | 'fingerprint' | 'enabled' | 'keyId' | 'jumpAlias'>
export type ConnectionIndex = ReadonlyMap<string, Device>

export function connectionState(connection?: DeviceConnection) {
  if (!connection) return 'unknown'
  if (!connection.enabled) return 'paused'
  if (connection.state === 'unknown' && !connection.checkedAt) return 'pending'
  return connection.state
}

export function stateLabel(state: string) {
  switch (state) {
    case 'online': return t('connections.online')
    case 'offline': return t('connections.offline')
    case 'paused': return t('common.state.paused')
    case 'pending': return t('connections.pending')
    case 'key': return t('connections.keyRequired')
    default: return t('chat.state.unknown')
  }
}

export function sshStatus(device: Device) {
  const state = !device.keyId ? 'key' : !device.enabled ? 'paused' : connectionState(device.status)
  const checkedAt = device.status?.checkedAt
  const checked = checkedAt && state !== 'paused' && state !== 'key'
    ? t('connections.checkedAgo', {time: relativeAccountTime(Number(checkedAt)).toLowerCase()}) : ''
  return {state, label: stateLabel(state), checked}
}

export function deviceTestLabel(device: Device) {
  if (!device.keyId) return t('connections.keyRequired')
  if (!device.checkedAt) return t('connections.untested')
  return device.connected ? t('connections.passed') : t('connections.failed')
}

export function canEnable(device: Device) {
  return device.enabled || !!device.keyId
}

export function upstreamRoute(devices: ConnectionIndex, upstream?: string, target?: string) {
  const visited = new Set(target ? [target] : [])
  const aliases: string[] = []
  let alias = upstream
  while (alias && !visited.has(alias)) {
    visited.add(alias)
    aliases.push(alias)
    alias = devices.get(alias)?.jumpAlias
  }
  aliases.reverse()
  return { aliases, cycle: alias }
}

export function unavailableUpstream(devices: ConnectionIndex, route: ReturnType<typeof upstreamRoute>) {
  if (route.cycle) return t('connections.cycle', { alias: route.cycle })
  for (const alias of route.aliases) {
    const hop = devices.get(alias)
    if (!hop) return t('connections.missing', { alias })
    if (!hop.keyId) return t('connections.required', { alias })
    if (!hop.enabled) return t('connections.inactive', { alias })
  }
  return ''
}

export function describeProbeFailure(device: Device) {
  const upstream = device.probeFailureAlias || device.jumpAlias
  const upstreamName = upstream ? t('connections.upstream', { alias: upstream }) : t('connections.upstreamLabel')
  const targetName = t('common.quotedName', { name: device.probeFailureAlias || device.alias })
  switch (device.probeFailure) {
    case 'jump-auth': return t('connections.jumpLogin', { host: upstreamName })
    case 'forward': return t('connections.jumpForward', { host: upstreamName })
    case 'target-auth': return t('connections.targetLogin', { host: targetName })
    case 'sftp': return t('connections.sftp', { host: targetName })
    case 'configuration': return t('connections.invalid', { host: targetName })
    default: return ''
  }
}

export function addressParts(address: string) {
  const separator = address.lastIndexOf(':')
  if (separator < 0) return { host: address, port: '22' }
  return { host: address.slice(0, separator).replace(/^\[|\]$/g, ''), port: address.slice(separator + 1) }
}
