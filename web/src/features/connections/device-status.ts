import type { Device } from '../../rpc/cloud/v1/workspace_pb'

export type DeviceInput = Pick<Device, 'alias' | 'address' | 'username' | 'fingerprint' | 'enabled' | 'keyId' | 'jumpAlias'>
export type ConnectionIndex = ReadonlyMap<string, Device>

export function deviceTestLabel(device: Device) {
  if (!device.keyId) return '需分配密钥'
  if (!device.checkedAt) return '未测试'
  return device.connected ? '测试通过' : '测试失败'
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
  if (route.cycle) return `上游连接「${route.cycle}」存在循环引用。`
  for (const alias of route.aliases) {
    const hop = devices.get(alias)
    if (!hop) return `上游连接「${alias}」已不存在。`
    if (!hop.keyId) return `上游连接「${alias}」需分配密钥。`
    if (!hop.enabled) return `上游连接「${alias}」未启用。`
  }
  return ''
}

export function describeProbeFailure(device: Device) {
  const upstream = device.probeFailureAlias || device.jumpAlias
  const upstreamName = upstream ? `上游连接「${upstream}」` : '上游连接'
  const targetName = `「${device.probeFailureAlias || device.alias}」`
  switch (device.probeFailure) {
    case 'jump-auth': return `${upstreamName}的 SSH 登录失败，请检查公钥授权、用户名和主机指纹。`
    case 'forward': return `${upstreamName}无法建立到下一跳的 SSH 转发。`
    case 'target-auth': return `目标${targetName}的 SSH 登录失败，请检查公钥授权、用户名和主机指纹。`
    case 'sftp': return `目标${targetName}已通过 SSH 验证，SFTP 测试失败。`
    case 'configuration': return `连接${targetName}的配置不可用，请检查密钥和启用状态。`
    default: return ''
  }
}

export function addressParts(address: string) {
  const separator = address.lastIndexOf(':')
  if (separator < 0) return { host: address, port: '22' }
  return { host: address.slice(0, separator).replace(/^\[|\]$/g, ''), port: address.slice(separator + 1) }
}
