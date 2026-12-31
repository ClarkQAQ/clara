import { t } from '../../../web/src/shared/i18n'
export const sessionPlatforms: Record<string, string> = {
  android: 'Android', chromeos: 'ChromeOS', ios: 'iOS', ipados: 'iPadOS',
  linux: 'Linux', darwin: 'macOS', macos: 'macOS', windows: 'Windows',
}

export function revokeCodeDescription(name: string) {
  const device = name ? t('common.quotedName', { name }) : t('connections.thisDevice')
  return t('connections.revokeWarning', { device })
}

export const connectionActionLabels: Record<string, string> = {
  get 'account.ssh.put'() { return t('connections.save') },
  get 'account.ssh.status'() { return t('connections.toggleSsh') },
  get 'account.ssh.delete'() { return t('connections.deleteSsh') },
  get 'account.ssh.probe'() { return t('connections.testSsh') },
  get 'account.ssh_key.create'() { return t('connections.createKey') },
  get 'account.ssh_key.delete'() { return t('connections.deleteSshKey') },
  get 'account.desktop.rename'() { return t('connections.renameLocal') },
  get 'account.desktop.status'() { return t('connections.toggleLocal') },
  get 'account.session.revoke'() { return t('connections.signOut') },
}
