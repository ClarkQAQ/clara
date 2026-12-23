export const sessionPlatforms: Record<string, string> = {
  android: 'Android', chromeos: 'ChromeOS', ios: 'iOS', ipados: 'iPadOS',
  linux: 'Linux', macos: 'macOS', windows: 'Windows',
}

export function revokeCodeDescription(name: string) {
  const device = name ? `「${name}」` : '这台设备'
  return `${device}上的 Clara Code 将无法调用 Cloud 模型，Cloud Agent 也将无法访问这台设备。`
}

export const connectionActionLabels: Record<string, string> = {
  'account.ssh.put': '保存 SSH 连接',
  'account.ssh.status': '更改 SSH 连接启用状态',
  'account.ssh.delete': '删除 SSH 连接',
  'account.ssh.probe': '测试 SSH 连接',
  'account.ssh_key.create': '创建 SSH 密钥',
  'account.ssh_key.delete': '删除 SSH 密钥',
  'account.desktop.rename': '重命名本地设备',
  'account.desktop.status': '更改本地设备启用状态',
  'account.session.revoke': '退出设备',
}
