import { useEffect, useId, useState, type ReactNode } from 'react'
import { Download } from 'lucide-react'
import { downloadResponse, libraryRequest } from './api'
import { checkLibraryResponse } from './library-api'
import { useErrorReporter } from './error-provider'
import { RoundedTextarea } from './form-controls'
import './library-assets.css'

type MarkdownSettingsEditorProps = {
  resource: string
  project?: string
  title: string
  hint: string
  placeholder: string
  saveLabel?: string
  disabled?: boolean
  children?: ReactNode
}

export function MarkdownSettingsEditor({ resource, project, title, hint, placeholder, saveLabel = '保存', disabled, children }: MarkdownSettingsEditorProps) {
  const report = useErrorReporter()
  const id = useId()
  const [saved, setSaved] = useState<{text: string; revision: string | null}>()
  const [draft, setDraft] = useState('')
  const [busy, setBusy] = useState(false)
  const [status, setStatus] = useState('')
  const [stale, setStale] = useState(false)
  const [loadFailed, setLoadFailed] = useState(false)
  const [loadAttempt, setLoadAttempt] = useState(0)

  useEffect(() => {
    const controller = new AbortController()
    const {signal} = controller
    void libraryRequest(resource, project ? {project} : undefined, {signal})
      .then(checkLibraryResponse).then(async response => ({text:await response.text(), revision:response.headers.get('ETag')})).then(value => {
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
  }, [loadAttempt, project, report, resource])

  async function save() {
    if (busy || disabled || stale || !saved || draft === saved.text) return
    setBusy(true)
    setStatus('')
    try {
      const response = await libraryRequest(resource, project ? {project} : undefined, {
        method:'PUT', body:draft, headers:saved.revision ? {'If-Match':saved.revision} : undefined,
      })
      if (response.status === 412) {
        setStale(true)
        return
      }
      await checkLibraryResponse(response)
      setSaved({text:draft, revision:response.headers.get('ETag')})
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

  return <section className="library-markdown-settings" aria-labelledby={id + '-title'}>
    <h2 id={id + '-title'}>{title}</h2>
    <p className="subtle" id={id + '-hint'}>{hint}</p>
    {saved === undefined ? loadFailed ? <button type="button" className="chip" onClick={reload}>重新加载</button> :
      <p className="subtle" role="status">正在读取 {title}…</p> :
      <form className="work-form" onSubmit={event => { event.preventDefault(); void save() }}>
        <RoundedTextarea aria-labelledby={id + '-title'} aria-describedby={id + '-hint'} spellCheck={false}
          placeholder={placeholder} value={draft} readOnly={busy || disabled}
          onChange={event => { setDraft(event.target.value); setStatus('') }} />
        <div className="library-editor-actions">
          <span className="subtle" role="status">{stale ? '此文件已有新版本。可先复制草稿，再载入最新版本。' : status}</span>
          {stale ? <button type="button" className="chip" onClick={reload}>载入最新版本</button> :
            <button type="submit" className="primary" disabled={busy || disabled || draft === saved.text}>{busy ? '保存中…' : saveLabel}</button>}
        </div>
      </form>}
    {children}
  </section>
}

export function GlobalInstructions() {
  const report = useErrorReporter()
  const [backup, setBackup] = useState(false)

  useEffect(() => {
    const controller = new AbortController()
    const {signal} = controller
    void libraryRequest('instructions', {backup:'1'}, {method:'HEAD', signal}).then(response => {
      if (!signal.aborted) setBackup(response.ok)
    }).catch(() => {})
    return () => controller.abort()
  }, [])

  async function downloadBackup() {
    const response = await checkLibraryResponse(await libraryRequest('instructions', {backup:'1'}))
    await downloadResponse(response, 'AGENTS.legacy.md')
  }

  return <MarkdownSettingsEditor resource="instructions" title="全局 AGENTS.md"
    hint="为 Clara 和普通 Agent 设置账户级指令。留空可停用全局指令。"
    placeholder="写下你希望 Agent 在每次对话中遵循的指令">
    {backup && <button type="button" className="chip" onClick={() => void downloadBackup().catch(report)}><Download />下载迁移备份</button>}
  </MarkdownSettingsEditor>
}

export function ImportantMemory() {
  return <MarkdownSettingsEditor resource="memory" title="重要记忆（MEMORY.md）"
    hint="记录角色设定、长期偏好和希望 Agent 始终记住的要点。新对话会读取此文件，保存的变更会在下一轮输入时生效。"
    placeholder="写下角色设定、称呼、偏好等重要记忆" saveLabel="保存重要记忆" />
}
