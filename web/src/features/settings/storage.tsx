import { t } from '../../shared/i18n'
import { SettingRow, SettingsGroup } from '../../shared/ui/forms/settings-components'
import { useStorageUsage } from '../library/storage-usage'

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
    </SettingsGroup>
  </div>
}
