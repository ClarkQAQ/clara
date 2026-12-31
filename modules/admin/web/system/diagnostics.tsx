import { t } from '../../../../web/src/shared/i18n'
import { api } from '../../../../web/src/shared/api/api'
import { PanelStatus, usePanel } from '../../../../web/src/shared/ui/forms/panels'
import { SettingRow, SettingsGroup } from '../../../../web/src/shared/ui/forms/settings-components'
import { formatBytes } from '../../../../web/src/shared/lib/format-bytes'
import { AdminRefreshButton, type AdminHeading } from '../admin-components'

export function Diagnostics({heading}: {heading: AdminHeading}) {
  const panel=usePanel(signal=>api.getDiagnostics({}, {signal}))
  return <>
    {heading(<AdminRefreshButton refresh={() => void panel.refresh()} />)}
    <PanelStatus {...panel} />
    {panel.data && <SettingsGroup>
      <SettingRow label={t('admin.diagnostics.accounts')}><strong>{String(panel.data.accounts)}</strong></SettingRow>
      <SettingRow label={t('admin.diagnostics.queued')}><strong>{String(panel.data.queued)}</strong></SettingRow>
      <SettingRow label={t('admin.diagnostics.running')}><strong>{String(panel.data.running)}</strong></SettingRow>
      <SettingRow label={t('admin.diagnostics.objects')}><strong>{String(panel.data.blobs)}</strong></SettingRow>
      <SettingRow label={t('admin.diagnostics.storage')}><strong>{formatBytes(panel.data.blobBytes)}</strong></SettingRow>
    </SettingsGroup>}
  </>
}
