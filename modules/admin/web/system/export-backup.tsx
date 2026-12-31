import { useErrorMessage } from '../../../../web/src/shared/errors/use-error-message'
import { t } from '../../../../web/src/shared/i18n'
import { useState } from 'react'
import { usePwaUpdateGuard } from '../../../../web/src/app/pwa/pwa-context'
import { apiURL, authorizedDownloadRequest } from '../../../../web/src/shared/api/requests'
import { checkHttpResponse } from '../../../../web/src/shared/errors/errors'
import { SettingsGroup } from '../../../../web/src/shared/ui/forms/settings-components'
import { DownloadIcon } from '../../../../web/src/shared/ui/openai-icons'
import { backupFilename, type BackupSection } from './admin-backup-request'
import { allSections, BackupChoices } from './backup-choices'

const exportDescriptions: Partial<Record<BackupSection, string>> = {
  get accounts() { return t('admin.backup.accountSecrets') },
  get model_channels() { return t('admin.backup.modelSecrets') },
  get tool_channels() { return t('admin.backup.toolSecrets') },
}

export function ExportBackup() {
  const [selected, setSelected] = useState(allSections)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useErrorMessage()
  usePwaUpdateGuard({busy})

  async function download() {
    setBusy(true)
    setError(undefined)
    try {
      const response = await authorizedDownloadRequest(apiURL('/admin/backup/export'), {
        method: 'POST', headers: {'Content-Type': 'application/json'}, body: JSON.stringify({sections: selected}),
      })
      checkHttpResponse(response)
      const url = URL.createObjectURL(await response.blob())
      const anchor = document.createElement('a')
      anchor.href = url
      anchor.download = backupFilename(response.headers.get('Content-Disposition'))
      anchor.click()
      setTimeout(() => URL.revokeObjectURL(url), 1000)
    } catch (reason) {
      setError(reason)
    } finally {
      setBusy(false)
    }
  }

  return <SettingsGroup title={t('admin.backup.exportSections')} actions={<button type="button" className="primary" disabled={busy || !selected.length}
    onClick={() => void download()}><DownloadIcon aria-hidden="true" />{busy ? t('admin.audit.exporting') : t('admin.backup.download')}</button>}>
    <BackupChoices available={allSections} selected={selected} change={setSelected} disabled={busy} descriptions={exportDescriptions} />
    {error && <p className="error admin-backup-feedback" role="alert">{error}</p>}
  </SettingsGroup>
}
