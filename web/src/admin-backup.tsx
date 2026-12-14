import { useEffect, useId, useRef, useState, type ReactNode } from 'react'
import type { AdminHeading } from './admin-components'
import { backupFilename, backupImportForm, backupSectionLabels, readBackupReport, type BackupReport, type BackupSection } from './admin-backup-request'
import { apiURL, authorizedRequest } from './api'
import { Checkbox } from './checkbox'
import { ConfirmAction } from './dialog'
import { checkHttpResponse, errorMessage, reasonMessage } from './errors'
import { Switch } from './form-controls'
import { DownloadIcon, UploadIcon } from './openai-icons'
import { DataTable } from './panels'
import { usePwaUpdateGuard } from './pwa'
import { SettingRow, SettingsGroup, SettingsTabs } from './settings-components'
import './admin-backup.css'

const tabs = [{id: 'export', label: '导出'}, {id: 'import', label: '导入'}]
const allSections = Object.keys(backupSectionLabels) as BackupSection[]
const exportDescriptions: Partial<Record<BackupSection, string>> = {
  accounts: '明文备份包含密码哈希和账号凭据。',
  model_channels: '明文备份包含渠道密钥和请求头值。',
  tool_channels: '明文备份包含工具渠道密钥。',
}

export function AdminBackup({heading}: {heading: AdminHeading}) {
  const tabId = useId()
  const [tab, setTab] = useState('export')
  return <>
    {heading()}
    <SettingsTabs label="备份操作" items={tabs} value={tab} onChange={setTab} id={tabId} />
    {tabs.map(({id}) => <div key={id} role="tabpanel" hidden={id !== tab}
      id={`${tabId}-${id}-panel`} aria-labelledby={`${tabId}-${id}-tab`}>
      {id === 'export' ? <ExportBackup /> : <ImportBackup />}
    </div>)}
  </>
}

function BackupChoices({available, selected, change, disabled, descriptions}: {
  available: BackupSection[]; selected: BackupSection[]; change: (sections: BackupSection[]) => void;
  disabled: boolean; descriptions?: Partial<Record<BackupSection, string>>
}) {
  const id = useId()
  return available.map(section => {
    const field = `${id}-${section}`
    const description = descriptions?.[section]
    return <SettingRow key={section} label={backupSectionLabels[section]} controlId={field}
      description={description && <span id={field + '-description'}>{description}</span>}>
      <Checkbox id={field} className="admin-backup-checkbox" checked={selected.includes(section)} disabled={disabled}
        aria-describedby={description ? field + '-description' : undefined}
        onChange={event => change(event.target.checked ? [...selected, section] : selected.filter(item => item !== section))} />
    </SettingRow>
  })
}

function ExportBackup() {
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

function ImportBackup() {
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
      setFeedback({text: errorMessage(reason), error: true})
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
        setFeedback({text: '目标数据已变化，请核对新预览后重新确认。'})
      } else {
        setPreview(undefined)
        setResult(report)
      }
    } finally {
      setBusy(undefined)
    }
  }

  return <>
    <SettingsGroup title="导入内容">
      <SettingRow label="备份文件" description={file?.name}>
        <input ref={input} type="file" accept=".json,application/json" aria-label="备份文件" hidden disabled={!!busy}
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
          <UploadIcon aria-hidden="true" />{file ? '更换文件' : '选择文件'}
        </button>
      </SettingRow>
      {available && <>
        <BackupChoices available={available} selected={selected} disabled={!!busy} change={sections => {
          setSelected(sections)
          clearReport()
        }} />
        {available.some(section => section === 'accounts' || section === 'model_channels' || section === 'tool_channels' || section === 'models') &&
          <SettingRow label="覆盖已有记录" description="账号、渠道和模型按标识匹配。">
            <Switch label="覆盖已有记录" visuallyHiddenLabel checked={overwrite} disabled={!!busy} onChange={event => {
              setOverwrite(event.target.checked)
              clearReport()
            }} />
          </SettingRow>}
      </>}
      {file && !preview && !result && <div className="panel-actions admin-backup-actions">
        <button type="button" className="primary" disabled={!!busy || !canPreview}
          onClick={() => void inspect(file, available ? selected : undefined, overwrite)}>{busy === 'preview' ? '正在预览…' : '预览导入'}</button>
      </div>}
      {feedback && <p className={(feedback.error ? 'error ' : 'subtle ') + 'admin-backup-feedback'}
        role={feedback.error ? 'alert' : 'status'}>{feedback.text}</p>}
    </SettingsGroup>
    {preview && <BackupSummary report={preview} title="导入预览" actions={<button type="button" className="primary"
      disabled={!canImport || !!busy} onClick={() => setConfirm(true)}>导入备份</button>} />}
    {result && <BackupSummary report={result} title="导入结果">
      <p ref={completion} tabIndex={-1} className="admin-backup-feedback" role="status">
        {result.reauthentication_required ? '导入完成，请重新登录。' : '导入完成。'}
      </p>
    </BackupSummary>}
    {confirm && file && preview && <ConfirmAction close={() => setConfirm(false)} action={{
      title: '导入备份', label: '确认导入', danger: selected.includes('log_retention'),
      description: <>
        <p>将导入 {selected.map(section => backupSectionLabels[section]).join('、')}。</p>
        {overwrite && selected.includes('accounts') && <p>更新账号登录凭据会撤销该账号的现有会话。</p>}
        {selected.filter(section => section === 'runtime_settings' || section === 'billing_catalog').map(section =>
          <p key={section}>{backupSectionLabels[section]}将替换目标实例的当前配置。</p>)}
        {selected.includes('log_retention') && <p>日志保留策略将被替换，超出保留范围的日志会立即清除。</p>}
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
    <DataTable variant="workspace" label={title} columns={['类别', '总数', '新增', '更新', '跳过']}
      rows={(report.sections ?? []).map(({section, total, created, updated, skipped}) => ({
        id: section, cells: [backupSectionLabels[section], total, created, updated, skipped],
      }))} />
    {issues.length > 0 && <ul className="admin-backup-issues" aria-label="导入明细">
      {issues.map((issue, index) => <li key={`${issue.section}-${issue.id ?? ''}-${issue.reason}-${index}`}>
        <strong>{backupSectionLabels[issue.section]}{issue.id ? ' · ' + issue.id : ''}</strong>
        <span className={issue.blocking ? 'error' : 'subtle'}>{issue.blocking ? '无法导入 · ' : ''}
          {reasonMessage(issue.reason, issue.params) ?? '此记录无法应用，请检查备份及目标实例的配置。'}</span>
      </li>)}
    </ul>}
  </SettingsGroup>
}
