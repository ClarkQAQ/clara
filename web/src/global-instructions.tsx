import { useEffect, useState } from 'react'
import { Download } from 'lucide-react'
import { downloadResponse, libraryRequest } from './api'
import { checkLibraryResponse } from './library-api'
import { useErrorReporter } from './error-provider'
import './library-assets.css'

export function GlobalInstructions() {
  const report = useErrorReporter()
  const [saved, setSaved] = useState<string>()
  const [draft, setDraft] = useState('')
  const [backup, setBackup] = useState(false)
  const [busy, setBusy] = useState(false)
  const [status, setStatus] = useState('')
  const [loadFailed, setLoadFailed] = useState(false)
  const [loadAttempt, setLoadAttempt] = useState(0)

  useEffect(() => {
    const controller = new AbortController()
    const {signal} = controller
    void libraryRequest('instructions', undefined, {signal})
      .then(checkLibraryResponse).then(response => response.text()).then(text => {
        if (!signal.aborted) {
          setSaved(text)
          setDraft(text)
        }
      }).catch(reason => {
        if (!signal.aborted) {
          setLoadFailed(true)
          report(reason)
        }
      })
    void libraryRequest('instructions', {backup:'1'}, {method:'HEAD', signal}).then(response => {
      if (!signal.aborted) setBackup(response.ok)
    }).catch(() => {})
    return () => controller.abort()
  }, [loadAttempt, report])

  async function save() {
    setBusy(true)
    setStatus('')
    try {
      await checkLibraryResponse(await libraryRequest('instructions', undefined, {method:'PUT', body:draft}))
      setSaved(draft)
      setStatus('已保存')
    } catch (reason) {
      report(reason)
    } finally {
      setBusy(false)
    }
  }

  async function downloadBackup() {
    const response = await checkLibraryResponse(await libraryRequest('instructions', {backup:'1'}))
    await downloadResponse(response, 'AGENTS.legacy.md')
  }

  return <section className="global-instructions">
    <h2>全局 AGENTS.md</h2>
    <p className="subtle" id="global-instructions-hint">为 Clara 和普通 Agent 设置账户级指令。留空可停用全局指令。</p>
    {saved === undefined ? loadFailed ? <button type="button" className="chip" onClick={() => {
      setLoadFailed(false)
      setLoadAttempt(value => value + 1)
    }}>重新加载</button> : <p className="subtle" role="status">正在读取全局指令…</p> :
      <form className="work-form" onSubmit={event => { event.preventDefault(); void save() }}>
        <textarea aria-label="全局 AGENTS.md" aria-describedby="global-instructions-hint" spellCheck={false}
          placeholder="写下你希望 Agent 在每次对话中遵循的指令" value={draft} readOnly={busy}
          onChange={event => { setDraft(event.target.value); setStatus('') }} />
        <div className="library-editor-actions">
          <span className="subtle" role="status">{status}</span>
          <button type="submit" className="primary" disabled={busy || draft === saved}>{busy ? '保存中…' : '保存'}</button>
        </div>
      </form>}
    {backup && <button type="button" className="chip" onClick={() => void downloadBackup().catch(report)}><Download />下载迁移备份</button>}
  </section>
}
