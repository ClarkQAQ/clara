import { SettingRow, SettingsGroup } from '../../shared/ui/forms/settings-components'
import { useStorageUsage } from '../library/storage-usage'

export function Storage({openFiles, report}: {openFiles: () => void; report: (reason: unknown) => void}) {
  const usage = useStorageUsage(0, report)
  return <div className="storage-content">
    <SettingsGroup title="存储用量">
      <SettingRow label="已使用">
        <span className="storage-amount">{usage?.used ?? '—'}</span>
      </SettingRow>
      <SettingRow label="存储配额">
        <span className="storage-amount">{usage?.quota ?? '—'}</span>
      </SettingRow>
      {!!usage?.storageQuota && !usage.storageDisabled && <progress aria-label="存储使用率"
        value={Number(usage.storageBytes > usage.storageQuota ? usage.storageQuota : usage.storageBytes)} max={Number(usage.storageQuota)} />}
      <SettingRow label="文件">
        <button type="button" className="chip" aria-label="打开文件" onClick={openFiles}>打开</button>
      </SettingRow>
    </SettingsGroup>
  </div>
}
