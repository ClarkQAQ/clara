import { t } from '../../../../web/src/shared/i18n'
import { checkHttpResponse } from '../../../../web/src/shared/errors/errors'

export const backupSectionLabels = {
  get accounts() { return t('admin.account') },
  get model_channels() { return t('admin.backup.channels') },
  get models() { return t('admin.model') },
  get tool_channels() { return t('admin.tool.channel') },
  get runtime_settings() { return t('admin.nav.runtime') },
  get billing_catalog() { return t('admin.backup.plans') },
  get log_retention() { return t('admin.backup.retention') },
}

export type BackupSection = keyof typeof backupSectionLabels

export type BackupReport = {
  sections: {section: BackupSection; total: number; created: number; updated: number; skipped: number}[]
  available: BackupSection[]
  issues: {section: BackupSection; reason: string; id?: string; blocking?: boolean; params?: Record<string, string>}[]
  fingerprint: string
  reauthentication_required?: boolean
}

export function backupImportForm(file: File, sections: BackupSection[] | undefined, overwrite: boolean, fingerprint?: string) {
  const body = new FormData()
  body.set('file', file)
  if (sections !== undefined) body.set('sections', JSON.stringify(sections))
  body.set('overwrite', String(overwrite))
  if (fingerprint !== undefined) body.set('fingerprint', fingerprint)
  return body
}

export async function readBackupReport(response: Response) {
  const changed = response.status === 409 && response.headers.get('Clara-Error-Code') === 'backup_changed'
  if (!changed) checkHttpResponse(response)
  return {changed, report: await response.json() as BackupReport}
}

export function backupFilename(disposition: string | null) {
  return disposition?.match(/\bfilename="?(clara-cloud-backup-\d{8}-\d{6}\.json)"?(?:;|$)/i)?.[1] ?? 'clara-cloud-backup.json'
}
