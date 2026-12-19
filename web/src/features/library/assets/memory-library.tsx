import { useEffect, useRef, useState } from 'react'
import { Brain } from 'lucide-react'
import { DisplayError } from '../../../shared/errors/errors'
import { libraryRequest, readResource, uploadResource } from '../../../shared/api/transfers'
import { ConfirmAction, Dialog, type ConfirmActionOptions } from '../../../shared/ui/dialog'
import { useErrorReporter } from '../../../shared/errors/error-provider'
import { RoundedTextarea } from '../../../shared/ui/form-controls'
import { checkLibraryResponse } from '../library-api'
import { Empty, Loading } from './asset-list-state'
import { EditIcon, FileIcon, PlusIcon, SearchIcon, TrashIcon } from '../../../shared/ui/openai-icons'
import { TooltipButton } from '../../../shared/ui/tooltip'

type MemoryEntry = {
  path: string
  name?: string
  description?: string
  tags?: string[]
  snippet?: string
  revision?: string
}
type MemoryPageResult = {files: MemoryEntry[]; nextCursor?: string}

const fileName = (path: string) => path.slice(1)

function documentPath(value: string) {
  const name = value.trim()
  if (!name || name === '.' || name === '..' || /^\.md$/i.test(name) || /[\\/\p{Cc}]/u.test(name)) return
  return '/' + (/\.md$/i.test(name) ? name : name + '.md')
}

async function listMemory(term: string, signal: AbortSignal, cursor?: string): Promise<MemoryPageResult> {
  const query = {...(term && {term}), ...(cursor && {cursor})}
  const response = await checkLibraryResponse(await libraryRequest('index', query, {signal}))
  return response.json()
}

type EditorProps = {entry?: MemoryEntry; close: () => void; saved: () => void}

function MemoryEditor({ entry, close, saved }: EditorProps) {
  const report = useErrorReporter()
  const nameField = useRef<HTMLInputElement>(null)
  const [name, setName] = useState('')
  const [draft, setDraft] = useState(entry ? '' : '---\ntype: Memory\n---\n\n')
  const [original, setOriginal] = useState(entry ? undefined : '')
  const [etag, setETag] = useState<string>()
  const [attempt, setAttempt] = useState(0)
  const [failed, setFailed] = useState(false)
  const [busy, setBusy] = useState(false)
  const [stale, setStale] = useState(false)

  useEffect(() => {
    if (!entry) return
    const controller = new AbortController()
    const {signal} = controller
    void readResource({kind:'index', path:entry.path}, signal)
      .then(({text, revision}) => {
        if (signal.aborted) return
        setDraft(text)
        setOriginal(text)
        setETag(revision ?? (entry.revision ? '"' + entry.revision + '"' : undefined))
        setStale(false)
      }).catch(reason => {
        if (signal.aborted) return
        setFailed(true)
        report(reason)
      })
    return () => controller.abort()
  }, [attempt, entry, report])

  function reload() {
    setOriginal(undefined)
    setFailed(false)
    setAttempt(value => value + 1)
  }

  async function save() {
    if (busy || stale || original === undefined || (entry && draft === original)) return
    const path = entry?.path ?? documentPath(name)
    if (!path) {
      report(new DisplayError('请输入有效的文件名'))
      return
    }
    setBusy(true)
    try {
      const response = await uploadResource({kind:'index', path}, draft, {overwrite:!!entry, revision:etag})
      if (response.status === 412) {
        setStale(true)
        return
      }
      await checkLibraryResponse(response)
      saved()
    } catch (reason) {
      report(reason)
    } finally {
      setBusy(false)
    }
  }

  return <Dialog title={entry ? '编辑记忆文档' : '新建记忆文档'} className="memory-editor-dialog"
    initialFocus={entry ? undefined : nameField} close={close} closeDisabled={busy}>
    {entry && <code className="memory-editor-path">{fileName(entry.path)}</code>}
    {original === undefined ? <Loading failed={failed} retry={reload} /> :
      <form className="work-form library-markdown-form" onSubmit={event => {event.preventDefault(); void save()}}>
        {!entry && <label>文件名<input ref={nameField} value={name} onChange={event => setName(event.target.value)} readOnly={busy}
          placeholder="偏好.md" required /></label>}
        <label>Markdown 正文<RoundedTextarea spellCheck={false} value={draft} readOnly={busy}
          onChange={event => setDraft(event.target.value)} /></label>
        <div className="library-editor-actions">
          <span className="subtle" role="status">{stale ? '此文档已有新版本。可先复制草稿，再载入最新版本。' : ''}</span>
          {stale ? <button type="button" className="chip" onClick={reload}>载入最新版本</button> :
            <button type="submit" className="primary" disabled={busy || (entry ? draft === original : !name.trim())}>
              {busy ? '保存中…' : '保存文档'}
            </button>}
        </div>
      </form>}
  </Dialog>
}

type RenameProps = {entry: MemoryEntry; close: () => void; saved: () => void}

function MemoryRenameDialog({ entry, close, saved }: RenameProps) {
  const report = useErrorReporter()
  const nameField = useRef<HTMLInputElement>(null)
  const [busy, setBusy] = useState(false)
  const [name, setName] = useState(fileName(entry.path))
  const to = documentPath(name)

  async function submit() {
    if (busy || to === entry.path) return
    if (!to) {
      report(new DisplayError('请输入有效的文件名'))
      return
    }
    setBusy(true)
    try {
      await checkLibraryResponse(await libraryRequest('index/file', {path:entry.path, to}, {method:'POST'}))
      saved()
    } catch (reason) {
      report(reason)
    } finally {
      setBusy(false)
    }
  }

  return <Dialog title="重命名记忆文档" initialFocus={nameField} close={close} closeDisabled={busy}>
    <form className="work-form" onSubmit={event => {event.preventDefault(); void submit()}}>
      <label>文件名<input ref={nameField} value={name} onChange={event => setName(event.target.value)} readOnly={busy} required /></label>
      <button type="submit" className="primary" disabled={busy || !name.trim() || to === entry.path}>
        {busy ? '保存中…' : '保存'}
      </button>
    </form>
  </Dialog>
}

export function MemoryPage() {
  const report = useErrorReporter()
  const [input, setInput] = useState('')
  const term = input.trim()
  const [result, setResult] = useState<MemoryPageResult>()
  const [attempt, setAttempt] = useState(0)
  const [failed, setFailed] = useState(false)
  const [loadingMore, setLoadingMore] = useState(false)
  const [editor, setEditor] = useState<{entry?: MemoryEntry}>()
  const [renameEntry, setRenameEntry] = useState<MemoryEntry>()
  const [action, setAction] = useState<ConfirmActionOptions>()
  const listAbort = useRef<AbortController>(null)

  useEffect(() => {
    const controller = new AbortController()
    listAbort.current = controller
    const {signal} = controller
    setResult(undefined)
    setFailed(false)
    setLoadingMore(false)
    const timeout = window.setTimeout(() => {
      void listMemory(term, signal).then(value => {
        if (!signal.aborted) setResult(value)
      }).catch(reason => {
        if (signal.aborted) return
        setFailed(true)
        report(reason)
      })
    }, term ? 180 : 0)
    return () => {
      window.clearTimeout(timeout)
      controller.abort()
    }
  }, [term, attempt, report])

  async function nextPage() {
    const signal = listAbort.current?.signal
    if (!result?.nextCursor || !signal || loadingMore) return
    setLoadingMore(true)
    try {
      const next = await listMemory(term, signal, result.nextCursor)
      if (!signal.aborted) setResult({files:[...result.files, ...next.files], nextCursor:next.nextCursor})
    } catch (reason) {
      if (!signal.aborted) report(reason)
    } finally {
      if (!signal.aborted) setLoadingMore(false)
    }
  }

  function refresh() {
    setAttempt(value => value + 1)
  }

  function remove(entry: MemoryEntry) {
    const name = fileName(entry.path)
    setAction({
      title:'永久删除记忆', label:'永久删除', danger:true,
      description:'永久删除记忆「' + name + '」？',
      run:async () => {
        await checkLibraryResponse(await libraryRequest('index/file', {path:entry.path}, {method:'DELETE'}))
        refresh()
      },
    })
  }

  return <section className="library-page library-managed memory-library">
    <header className="library-heading"><h1>记忆</h1>
      <div className="library-actions library-managed-actions">
        <label className="library-search"><SearchIcon /><input aria-label="搜索记忆" placeholder="搜索记忆"
          value={input} onChange={event => setInput(event.target.value)} /></label>
        <button type="button" className="primary inline" onClick={() => setEditor({})}><PlusIcon />新建文档</button>
      </div>
    </header>
    {!result ? <Loading failed={failed} retry={refresh} /> : !result.files.length ?
      <Empty icon={Brain} title={term ? '没有匹配的记忆' : '暂无记忆文档'} /> :
      <ul className="library-managed-list" aria-label={term ? '记忆搜索结果' : '记忆列表'}>
        {result.files.map(entry => {
          const name = fileName(entry.path)
          const title = entry.name || name
          return <li className="library-managed-row" key={entry.path}>
            <button type="button" className="library-open" aria-label={'编辑记忆 ' + name} onClick={() => setEditor({entry})}>
              <span className="library-file-icon"><FileIcon /></span>
              <span className="library-managed-name">
                <strong>{title}</strong>
                {title !== name && <small>{name}</small>}
                {(entry.snippet || entry.description) && <small>{entry.snippet || entry.description}</small>}
                {!!entry.tags?.length && <small>{entry.tags.join(' · ')}</small>}
              </span>
            </button>
            <div className="library-row-actions">
              <TooltipButton className="icon" label={'重命名 ' + name} onClick={() => setRenameEntry(entry)}><EditIcon /></TooltipButton>
              <TooltipButton className="icon" label={'删除记忆 ' + name} onClick={() => remove(entry)}><TrashIcon /></TooltipButton>
            </div>
          </li>
        })}
      </ul>}
    {result?.nextCursor && <button type="button" className="chip library-load" disabled={loadingMore}
      onClick={() => void nextPage()}>{loadingMore ? '正在加载…' : '加载更多'}</button>}
    {editor && <MemoryEditor entry={editor.entry} close={() => setEditor(undefined)}
      saved={() => {setEditor(undefined); refresh()}} />}
    {renameEntry && <MemoryRenameDialog entry={renameEntry} close={() => setRenameEntry(undefined)}
      saved={() => {setRenameEntry(undefined); refresh()}} />}
    {action && <ConfirmAction action={action} close={() => setAction(undefined)} />}
  </section>
}
