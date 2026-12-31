import { t } from '../../../../web/src/shared/i18n'
import { useEffect, useRef, useState, type ReactNode } from 'react'
import { usePwaUpdateGuard } from '../../../../web/src/app/pwa/pwa-context'
import { apiURL, authorizedRequest } from '../../../../web/src/shared/api/requests'
import { errorMessage, reasonMessage } from '../../../../web/src/shared/errors/errors'
import { ConfirmAction } from '../../../../web/src/shared/ui/dialog'
import { Switch } from '../../../../web/src/shared/ui/form-controls'
import { DataTable } from '../../../../web/src/shared/ui/forms/table'
import { SettingRow, SettingsGroup } from '../../../../web/src/shared/ui/forms/settings-components'
import { UploadIcon } from '../../../../web/src/shared/ui/openai-icons'
import {
  backupImportForm, backupSectionLabels, readBackupReport, type BackupReport, type BackupSection,
} from './admin-backup-request'
import { BackupChoices } from './backup-choices'

export function ImportBackup() {
  const input = useRef<HTMLInputElement>(null)
  const completion = useRef<HTMLParagraphElement>(null)
  const [file, setFile] = useState<File>()
  const [available, setAvailable] = useState<BackupSection[]>()
  const [selected, setSelected] = useState<BackupSection[]>([])
  const [overwrite, setOverwrite] = useState(false)
  const [preview, setPreview] = useState<BackupReport>()
  const [result, setResult] = useState<BackupReport>()
  const [busy, setBusy] = useState<'preview' | 'import'>()
  const [feedback, setFeedback] = useState<{text: string; error?: boolean}>()
  const [confirm, setConfirm] = useState(false)
  const canPreview = !!file && (available === undefined || selected.length > 0)
  const canImport = selected.length > 0 && !!preview?.fingerprint && !preview.issues?.some(issue => issue.blocking)
  usePwaUpdateGuard({busy: !!busy})
  useEffect(() => {if (result) completion.current?.focus()}, [result])

  function clearReport() {
    setFeedback(undefined)
    setPreview(undefined)
    setResult(undefined)
  }

  async function inspect(target: File, sections: BackupSection[] | undefined, replace: boolean) {
    clearReport()
    setBusy('preview')
    try {
      const {report} = await readBackupReport(await authorizedRequest(apiURL('/admin/backup/preview'), {
        method: 'POST', body: backupImportForm(target, sections, replace),
      }))
      const present = report.available ?? []
      setAvailable(present)
      if (sections === undefined) setSelected(present)
      setPreview(report)
    } catch (reason) {
      setFeedback({get text() { return errorMessage(reason) }, error: true})
    } finally {
      setBusy(undefined)
    }
  }

  async function restore(target: File, plan: BackupReport) {
    setFeedback(undefined)
    setBusy('import')
    try {
      const {changed, report} = await readBackupReport(await authorizedRequest(apiURL('/admin/backup/import'), {
        method: 'POST', body: backupImportForm(target, selected, overwrite, plan.fingerprint),
      }))
      if (changed) {
        setPreview(report)
        setFeedback({get text() { return t('admin.backup.changed') }})
      } else {
        setPreview(undefined)
        setResult(report)
      }
    } finally {
      setBusy(undefined)
    }
  }

  return <>
    <SettingsGroup title={t('admin.backup.importSections')}>
      <SettingRow label={t('admin.backup.file')} description={file?.name}>
        <input ref={input} type="file" accept=".json,application/json" aria-label={t('admin.backup.file')} hidden disabled={!!busy}
          onChange={event => {
            const target = event.currentTarget.files?.[0]
            event.currentTarget.value = ''
            if (!target) return
            setFile(target)
            setAvailable(undefined)
            setSelected([])
            setOverwrite(false)
            void inspect(target, undefined, false)
          }} />
        <button type="button" className="chip inline" disabled={!!busy} onClick={() => input.current?.click()}>
          <UploadIcon aria-hidden="true" />{file ? t('admin.backup.change') : t('admin.backup.choose')}
        </button>
      </SettingRow>
      {available && <>
        <BackupChoices available={available} selected={selected} disabled={!!busy} change={sections => {
          setSelected(sections)
          clearReport()
        }} />
        {available.some(section => section === 'accounts' || section === 'model_channels' || section === 'tool_channels' || section === 'models') &&
          <SettingRow label={t('admin.backup.overwrite')} description={t('admin.backup.matching')}>
            <Switch label={t('admin.backup.overwrite')} visuallyHiddenLabel checked={overwrite} disabled={!!busy} onChange={event => {
              setOverwrite(event.target.checked)
              clearReport()
            }} />
          </SettingRow>}
      </>}
      {file && !preview && !result && <div className="panel-actions admin-backup-actions">
        <button type="button" className="primary" disabled={!!busy || !canPreview}
          onClick={() => void inspect(file, available ? selected : undefined, overwrite)}>{busy === 'preview' ? t('admin.backup.previewing') : t('admin.backup.preview')}</button>
      </div>}
      {feedback && <p className={(feedback.error ? 'error ' : 'subtle ') + 'admin-backup-feedback'}
        role={feedback.error ? 'alert' : 'status'}>{feedback.text}</p>}
    </SettingsGroup>
    {preview && <BackupSummary report={preview} title={t('admin.backup.previewTitle')} actions={<button type="button" className="primary"
      disabled={!canImport || !!busy} onClick={() => setConfirm(true)}>{t('admin.backup.restore')}</button>} />}
    {result && <BackupSummary report={result} title={t('admin.backup.result')}>
      <p ref={completion} tabIndex={-1} className="admin-backup-feedback" role="status">
        {result.reauthentication_required ? t('admin.backup.signIn') : t('admin.backup.completed')}
      </p>
    </BackupSummary>}
    {confirm && file && preview && <ConfirmAction close={() => setConfirm(false)} action={{
      title: t('admin.backup.restore'), label: t('admin.backup.confirm'), danger: selected.includes('log_retention'),
      description: <>
        <p>{t('admin.backup.includes', {sections: selected.map(section => backupSectionLabels[section]).join(t('shared.listSeparator'))})}</p>
        {overwrite && selected.includes('accounts') && <p>{t('admin.backup.revoke')}</p>}
        {selected.filter(section => section === 'runtime_settings' || section === 'billing_catalog').map(section =>
          <p key={section}>{t('admin.backup.replace', {section: backupSectionLabels[section]})}</p>)}
        {selected.includes('log_retention') && <p>{t('admin.backup.replaceLogs')}</p>}
      </>,
      run: () => restore(file, preview),
    }} />}
  </>
}

function BackupSummary({report, title, actions, children}: {
  report: BackupReport; title: string; actions?: ReactNode; children?: ReactNode
}) {
  const issues = report.issues ?? []
  return <SettingsGroup title={title} actions={actions}>
    {children}
    <DataTable variant="workspace" label={title} columns={['column.type', 'column.total', 'column.added', 'column.updated', 'column.skipped']}
      rows={(report.sections ?? []).map(({section, total, created, updated, skipped}) => ({
        id: section, cells: [backupSectionLabels[section], total, created, updated, skipped],
      }))} />
    {issues.length > 0 && <ul className="admin-backup-issues" aria-label={t('admin.backup.details')}>
      {issues.map((issue, index) => {
        const message = reasonMessage(issue.reason, issue.params) ?? t('admin.backup.issue')
        return <li key={`${issue.section}-${issue.id ?? ''}-${issue.reason}-${index}`}>
          <strong>{backupSectionLabels[issue.section]}{issue.id ? ' · ' + issue.id : ''}</strong>
          <span className={issue.blocking ? 'error' : 'subtle'}>{issue.blocking ? t('admin.backup.cannotImport', {message}) : message}</span>
        </li>
      })}
    </ul>}
  </SettingsGroup>
}
