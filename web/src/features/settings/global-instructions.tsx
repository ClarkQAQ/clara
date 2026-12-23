import { useEffect, useId, useRef, useState } from 'react'
import { readResource, uploadResource } from '../../shared/api/transfers'
import { checkLibraryResponse } from '../library/library-api'
import { useErrorReporter } from '../../shared/errors/error-provider'
import { RoundedTextarea } from '../../shared/ui/form-controls'
import { Dialog } from '../../shared/ui/dialog'
import { usePersonalAgentName } from '../personal-agent/personal-agent-name'
import { usePwaUpdateGuard } from '../../app/pwa/pwa-context'
import { SettingRow, SettingsGroup } from '../../shared/ui/forms/settings-components'
import '../library/assets/library-assets.css'

type MarkdownSettingsEditorProps = {
  resource: 'instructions' | 'resident_instructions' | 'project-instructions' | 'memory'
  project?: string
  title: string
  placeholder: string
  saveLabel?: string
  disabled?: boolean
  dialog?: boolean
  label?: string
  actionLabel?: string
}

export function MarkdownSettingsEditor({ resource, project, title, placeholder, saveLabel = '保存', disabled, dialog = false, label = title, actionLabel = '管理' }: MarkdownSettingsEditorProps) {
  const report = useErrorReporter()
  const id = useId()
  const textarea = useRef<HTMLTextAreaElement>(null)
  const [saved, setSaved] = useState<Awaited<ReturnType<typeof readResource>>>()
  const [draft, setDraft] = useState('')
  const [busy, setBusy] = useState(false)
  const [status, setStatus] = useState('')
  const [stale, setStale] = useState(false)
  const [loadFailed, setLoadFailed] = useState(false)
  const [loadAttempt, setLoadAttempt] = useState(0)
  const [open, setOpen] = useState(false)
  usePwaUpdateGuard({dirty: !!saved && draft !== saved.text, busy})

  const kind = resource === 'project-instructions' ? 'project_instructions' : resource
  const defaultText = saved?.defaultText

  useEffect(() => {
    const controller = new AbortController()
    const {signal} = controller
    void readResource({kind, project}, signal).then(value => {
        if (!signal.aborted) {
          setSaved(value)
          edit(value.text)
          setStale(false)
        }
      }).catch(reason => {
        if (!signal.aborted) {
          setLoadFailed(true)
          report(reason)
        }
      })
    return () => controller.abort()
  }, [kind, loadAttempt, project, report])

  function edit(text: string) {
    setDraft(text)
    setStatus('')
  }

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
    {saved === undefined ? loadFailed ? <button type="button" className="chip" onClick={reload}>重新加载</button> :
      <p className="subtle" role="status">正在读取 {title}…</p> :
      <form className="work-form" onSubmit={event => { event.preventDefault(); void save() }}>
        <RoundedTextarea ref={textarea} aria-label={title} spellCheck={false}
          placeholder={placeholder} value={draft} readOnly={busy || disabled}
          onChange={event => edit(event.target.value)} />
        <div className="library-editor-actions">
          <span className="subtle" role="status">{stale ? '此文件已有新版本。可先复制草稿，再载入最新版本。' : status}</span>
          {stale ? <button type="button" className="chip" onClick={reload}>载入最新版本</button> :
            <div className="dialog-actions">
              {defaultText !== undefined && <button type="button" className="chip" disabled={busy || disabled || draft === defaultText}
                onClick={() => {
                  edit(defaultText)
                  textarea.current?.scrollTo(0, 0)
                }}>恢复默认</button>}
              <button type="submit" className="primary" disabled={busy || disabled || draft === saved.text}>{busy ? '保存中…' : saveLabel}</button>
            </div>}
        </div>
      </form>}
  </>

  if (dialog) return <>
    <SettingRow label={label}>
      <button type="button" className="chip" aria-label={`${actionLabel} ${label}`} aria-haspopup="dialog"
        onClick={() => setOpen(true)}>{actionLabel}</button>
    </SettingRow>
    {open && <Dialog title={title} className="personalization-editor library-markdown-settings"
      close={() => {if (!busy) setOpen(false)}} closeDisabled={busy}>
      {editor}
    </Dialog>}
  </>

  return <section className="library-markdown-settings" aria-labelledby={id + '-title'}>
    <h2 id={id + '-title'}>{title}</h2>
    {editor}
  </section>
}

export function GlobalInstructions() {
  const personalAgentName = usePersonalAgentName()
  return <SettingsGroup title="自定义指令">
    <MarkdownSettingsEditor resource="resident_instructions" title={`${personalAgentName} 的 AGENTS.md`} label={personalAgentName} actionLabel="编辑" dialog
      placeholder={`写下你希望 ${personalAgentName} 遵循的指令`} />
    <MarkdownSettingsEditor resource="instructions" title="对话的 AGENTS.md" label="对话" actionLabel="编辑" dialog
      placeholder="写下你希望对话遵循的指令" />
  </SettingsGroup>
}

export function ImportantMemory() {
  return <SettingsGroup title="记忆">
    <MarkdownSettingsEditor resource="memory" title="重要记忆（MEMORY.md）" label="重要记忆" dialog
      placeholder="写下角色设定、称呼、偏好等重要记忆" saveLabel="保存重要记忆" />
  </SettingsGroup>
}
