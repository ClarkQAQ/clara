import { useEffect, useId, useState } from 'react'
import { downloadResource, readResource, uploadResource } from './api'
import { checkLibraryResponse } from './library-api'
import { useErrorReporter } from './error-provider'
import { RoundedTextarea } from './form-controls'
import { Dialog } from './dialog'
import { DownloadIcon } from './openai-icons'
import './library-assets.css'

type MarkdownSettingsEditorProps = {
  resource: 'instructions' | 'project-instructions' | 'memory'
  project?: string
  title: string
  hint: string
  placeholder: string
  saveLabel?: string
  disabled?: boolean
  dialog?: boolean
  label?: string
}

export function MarkdownSettingsEditor({ resource, project, title, hint, placeholder, saveLabel = '保存', disabled, dialog = false, label = title }: MarkdownSettingsEditorProps) {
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
    <button type="button" className="chip" aria-label={'管理' + label} aria-haspopup="dialog" onClick={() => setOpen(true)}>管理</button>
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
  return <MarkdownSettingsEditor resource="instructions" title="全局 AGENTS.md" label="自定义指令" dialog
    hint="为 Clara 和普通 Agent 设置账户级指令。留空可停用全局指令。"
    placeholder="写下你希望 Agent 在每次对话中遵循的指令" />
}

export function ImportantMemory() {
  return <MarkdownSettingsEditor resource="memory" title="重要记忆（MEMORY.md）" label="重要记忆" dialog
    hint="记录角色设定、长期偏好和重要事实。保存后在下一轮输入时生效。"
    placeholder="写下角色设定、称呼、偏好等重要记忆" saveLabel="保存重要记忆" />
}
