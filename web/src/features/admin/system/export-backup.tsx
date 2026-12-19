import { useState } from 'react'
import { usePwaUpdateGuard } from '../../../app/pwa/pwa-context'
import { apiURL, authorizedRequest } from '../../../shared/api/requests'
import { checkHttpResponse, errorMessage } from '../../../shared/errors/errors'
import { SettingsGroup } from '../../../shared/ui/forms/settings-components'
import { DownloadIcon } from '../../../shared/ui/openai-icons'
import { backupFilename, type BackupSection } from './admin-backup-request'
import { allSections, BackupChoices } from './backup-choices'

const exportDescriptions: Partial<Record<BackupSection, string>> = {
  accounts: '明文备份包含密码哈希和账号凭据。',
  model_channels: '明文备份包含渠道密钥和请求头值。',
  tool_channels: '明文备份包含工具渠道密钥。',
}

export function ExportBackup() {
  const [selected, setSelected] = useState(allSections)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  usePwaUpdateGuard({busy})

  async function download() {
    setBusy(true)
    setError('')
    try {
      const response = await authorizedRequest(apiURL('/admin/backup/export'), {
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
      setError(errorMessage(reason))
    } finally {
      setBusy(false)
    }
  }

  return <SettingsGroup title="导出内容" actions={<button type="button" className="primary" disabled={busy || !selected.length}
    onClick={() => void download()}><DownloadIcon aria-hidden="true" />{busy ? '正在导出…' : '下载 JSON'}</button>}>
    <BackupChoices available={allSections} selected={selected} change={setSelected} disabled={busy} descriptions={exportDescriptions} />
    {error && <p className="error admin-backup-feedback" role="alert">{error}</p>}
  </SettingsGroup>
}
