import { usePageChange } from '../../../web/src/shared/api/page-events'
import { useEffect, useState } from 'react'
import { Code, ConnectError } from '@connectrpc/connect'
import type { Preferences } from '../../../web/src/rpc/cloud/v1/preferences_pb'
import { api } from '../../../web/src/shared/api/api'
import { t } from '../../../web/src/shared/i18n'
import { SettingRow, SettingsGroup } from '../../../web/src/shared/ui/forms/settings-components'
import { ChevronRightIcon, FolderIcon } from '../../../web/src/shared/ui/openai-icons'
import { LibraryDestination } from '@clara/storage/web/browser/library-destination'
import { useStorageUsage } from '@clara/storage/web/storage-usage'

export function Storage({openFiles, report}: {openFiles: () => void; report: (reason: unknown) => void}) {
  const usage = useStorageUsage(0, report)
  return <div className="storage-content">
    <SettingsGroup title={t('library.storage')}>
      <SettingRow label={t('settings.used')}>
        <span className="storage-amount">{usage?.used ?? '—'}</span>
      </SettingRow>
      <SettingRow label={t('settings.storageLimit')}>
        <span className="storage-amount">{usage?.quota ?? '—'}</span>
      </SettingRow>
      {!!usage?.storageQuota && !usage.storageDisabled && <progress aria-label={t('settings.storageUsage')}
        value={Number(usage.storageBytes > usage.storageQuota ? usage.storageQuota : usage.storageBytes)} max={Number(usage.storageQuota)} />}
      <SettingRow label={t('settings.files')}>
        <button type="button" className="chip" aria-label={t('settings.openFiles')} onClick={openFiles}>{t('common.open')}</button>
      </SettingRow>
      <ChatFolderSetting report={report} />
    </SettingsGroup>
  </div>
}

function ChatFolderSetting({report}: {report: (reason: unknown) => void}) {
  const [settings, setSettings] = useState<Preferences>()
  const [open, setOpen] = useState(false)
  const [failed, setFailed] = useState(false)
  const [retry, setRetry] = useState(0)
  const label = t('settings.chatFolder')
  function receive(value?: Preferences) {
    if (!value) return
    setFailed(false)
    setSettings(old => !old || value.chatFolderVersion >= old.chatFolderVersion ? value : old)
  }
  usePageChange('preferences', changes => receive(changes?.preferences))
  usePageChange('library', () => setRetry(v => v + 1))

  useEffect(() => {
    const controller = new AbortController()
    const {signal} = controller
    setFailed(false)
    void api.getPreferences({}, {signal}).then(({preferences}) => {
      if (!signal.aborted) receive(preferences)
    }).catch(reason => {
      if (signal.aborted) return
      setFailed(true)
      report(reason)
    })
    return () => controller.abort()
  }, [report, retry])

  async function select(folderId: string) {
    if (!settings) return
    try {
      const {preferences} = await api.updateChatFolder({folderId, version: settings.chatFolderVersion})
      receive(preferences)
    } catch (reason) {
      if (ConnectError.from(reason).code === Code.Aborted) setRetry(value => value + 1)
      throw reason
    }
  }

  const close = () => setOpen(false)
  return <SettingRow label={label} className="chat-folder-setting">
    {failed ? <button type="button" className="chip" onClick={() => setRetry(value => value + 1)}>{t('common.retry')}</button> :
      <button type="button" className="chip chat-folder-path" aria-haspopup="dialog" title={settings?.chatFolderPath}
        aria-label={[label, settings?.chatFolderPath].join(' ')} disabled={!settings} onClick={() => setOpen(true)}>
        <FolderIcon aria-hidden="true" />
        <span>{settings?.chatFolderPath ?? '—'}</span>
        <ChevronRightIcon aria-hidden="true" />
      </button>}
    {open && settings && <LibraryDestination action={{mode: 'choose', title: label, current: settings.chatFolderId, select}}
      close={close} saved={close} />}
  </SettingRow>
}
