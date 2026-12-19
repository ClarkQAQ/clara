import { api } from '../../../shared/api/api'
import { PanelStatus, usePanel } from '../../../shared/ui/forms/panels'
import { SettingRow, SettingsGroup } from '../../../shared/ui/forms/settings-components'
import { formatBytes } from '../../../shared/lib/format-bytes'
import { AdminRefreshButton, type AdminHeading } from '../admin-components'

export function Diagnostics({heading}: {heading: AdminHeading}) {
  const panel=usePanel(signal=>api.getDiagnostics({}, {signal}))
  return <>
    {heading(<AdminRefreshButton refresh={() => void panel.refresh()} />)}
    <PanelStatus {...panel} />
    {panel.data && <SettingsGroup>
      <SettingRow label="SQLite 账号数"><strong>{String(panel.data.accounts)}</strong></SettingRow>
      <SettingRow label="排队任务"><strong>{String(panel.data.queued)}</strong></SettingRow>
      <SettingRow label="运行中任务"><strong>{String(panel.data.running)}</strong></SettingRow>
      <SettingRow label="Blob 对象"><strong>{String(panel.data.blobs)}</strong></SettingRow>
      <SettingRow label="Blob 存储"><strong>{formatBytes(panel.data.blobBytes)}</strong></SettingRow>
    </SettingsGroup>}
  </>
}
