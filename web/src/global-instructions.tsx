import { useEffect, useId, useState } from 'react'
import { downloadResource, readResource, uploadResource } from './api'
import { checkLibraryResponse } from './library-api'
import { useErrorReporter } from './error-provider'
import { RoundedTextarea } from './form-controls'
import { Dialog } from './dialog'
import { DownloadIcon } from './openai-icons'
import './library-assets.css'

type MarkdownSettingsEditorProps = {
  resource: 'instructions' | 'resident_instructions' | 'project-instructions' | 'memory'
  project?: string
  title: string
  hint: string
  placeholder: string
  saveLabel?: string
  disabled?: boolean
  dialog?: boolean
  label?: string
  actionLabel?: string
}

export function MarkdownSettingsEditor({ resource, project, title, hint, placeholder, saveLabel = '保存', disabled, dialog = false, label = title, actionLabel = '管理' }: MarkdownSettingsEditorProps) {
  const report = useErrorReporter()
  const id = useId()
  const [saved, setSaved] = useState<Awaited<ReturnType<typeof readResource>>>()
  const [draft, setDraft] = useState('')
  const [busy, setBusy] = useState(false)
  const [status, setStatus] = useState('')
  const [stale, setStale] = useState(false)
  const [loadFailed, setLoadFailed] = useState(false)
  const [loadAttempt, setLoadAttempt] = useState(0)
  const [open, setOpen] = useState(false)

  const kind = resource === 'project-instructions' ? 'project_instructions' : resource

  useEffect(() => {
    const controller = new AbortController()
    const {signal} = controller
    void readResource({kind, project}, signal).then(value => {
        if (!signal.aborted) {
          setSaved(value)
          setDraft(value.text)
          setStale(false)
          setStatus('')
        }
      }).catch(reason => {
        if (!signal.aborted) {
          setLoadFailed(true)
          report(reason)
        }
      })
    return () => controller.abort()
  }, [kind, loadAttempt, project, report])

  async function save() {
    if (busy || disabled || stale || !saved || draft === saved.text) return
    setBusy(true)
    setStatus('')
    try {
      const response = await uploadResource({kind, project}, draft, {revision:saved.revision ?? undefined})
      if (response.status === 412) {
        setStale(true)
        return
      }
      await checkLibraryResponse(response)
      setSaved({...saved, text:draft, revision:response.headers.get('ETag')})
      setStatus('已保存')
    } catch (reason) {
      report(reason)
    } finally {
      setBusy(false)
    }
  }

  function reload() {
    setSaved(undefined)
    setLoadFailed(false)
    setLoadAttempt(value => value + 1)
  }

  const editor = <>
    <p className="subtle" id={id + '-hint'}>{hint}</p>
    {saved === undefined ? loadFailed ? <button type="button" className="chip" onClick={reload}>重新加载</button> :
      <p className="subtle" role="status">正在读取 {title}…</p> :
      <form className="work-form" onSubmit={event => { event.preventDefault(); void save() }}>
        <RoundedTextarea aria-label={title} aria-describedby={id + '-hint'} spellCheck={false}
          placeholder={placeholder} value={draft} readOnly={busy || disabled}
          onChange={event => { setDraft(event.target.value); setStatus('') }} />
        <div className="library-editor-actions">
          <span className="subtle" role="status">{stale ? '此文件已有新版本。可先复制草稿，再载入最新版本。' : status}</span>
          {stale ? <button type="button" className="chip" onClick={reload}>载入最新版本</button> :
            <button type="submit" className="primary" disabled={busy || disabled || draft === saved.text}>{busy ? '保存中…' : saveLabel}</button>}
        </div>
      </form>}
    {resource === 'instructions' && saved?.backupAvailable &&
      <button type="button" className="chip"
        onClick={() => void downloadResource({kind:'instructions_backup', name:'AGENTS.legacy.md'}).catch(report)}>
        <DownloadIcon />下载迁移备份
      </button>}
  </>

  if (dialog) return <section className="setting-row personalization-row" aria-labelledby={id + '-title'}>
    <span><strong id={id + '-title'}>{label}</strong><small>{hint}</small></span>
    <button type="button" className="chip" aria-label={`${actionLabel} ${label}`} aria-haspopup="dialog" onClick={() => setOpen(true)}>{actionLabel}</button>
    {open && <Dialog title={title} className="personalization-editor library-markdown-settings"
      close={() => {if (!busy) setOpen(false)}} closeDisabled={busy}>
      {editor}
    </Dialog>}
  </section>

  return <section className="library-markdown-settings" aria-labelledby={id + '-title'}>
    <h2 id={id + '-title'}>{title}</h2>
    {editor}
  </section>
}

export function GlobalInstructions() {
  const id = useId()
  return <section className="custom-instructions" aria-labelledby={id}>
    <h2 id={id}>自定义指令</h2>
    <div className="setting-group">
      <MarkdownSettingsEditor resource="resident_instructions" title="Clara 的 AGENTS.md" label="Clara" actionLabel="编辑" dialog
        hint="应用于常驻 Clara 后续的回复和任务。留空可停用。"
        placeholder="写下你希望 Clara 遵循的指令" />
      <MarkdownSettingsEditor resource="instructions" title="对话 Agent 的 AGENTS.md" label="对话 Agent" actionLabel="编辑" dialog
        hint="应用于账号下普通对话中的 Agent。留空可停用。"
        placeholder="写下你希望对话 Agent 遵循的指令" />
    </div>
  </section>
}

export function ImportantMemory() {
  return <MarkdownSettingsEditor resource="memory" title="重要记忆（MEMORY.md）" label="重要记忆" dialog
    hint="记录角色设定、长期偏好和重要事实。保存后在下一轮输入时生效。"
    placeholder="写下角色设定、称呼、偏好等重要记忆" saveLabel="保存重要记忆" />
}
