import { useEffect, useRef, useState } from 'react'
import { ArrowLeft, Brain, FileText, Folder, FolderPlus, Plus, Search, SquarePen, Trash2 } from 'lucide-react'
import { libraryRequest } from './api'
import { ConfirmAction, Dialog, type ConfirmActionOptions } from './dialog'
import { useErrorReporter } from './error-provider'
import { RoundedTextarea } from './form-controls'
import { checkLibraryResponse } from './library-api'
import { Empty, Loading } from './library-assets'
import { TooltipButton } from './tooltip'

type MemoryEntry = {
  path: string
  directory: boolean
  name?: string
  description?: string
  tags?: string[]
  snippet?: string
  revision?: string
}
type MemoryPageResult = {files: MemoryEntry[]; nextCursor?: string}

const fileName = (path: string) => path.slice(path.lastIndexOf('/') + 1)
const parentPath = (path: string) => path.slice(0, path.lastIndexOf('/')) || '/'
const childPath = (directory: string, name: string) => directory === '/' ? '/' + name : directory + '/' + name
const documentName = (name: string) => /\.md$/i.test(name) ? name : name + '.md'
const validName = (name: string) => !!name && name !== '.' && name !== '..' && !/[\\/]/.test(name)

async function listMemory(path: string, term: string, signal: AbortSignal, cursor?: string): Promise<MemoryPageResult> {
  const query = {path, ...(term && {term}), ...(cursor && {cursor})}
  const response = await checkLibraryResponse(await libraryRequest('index', query, {signal}))
  return response.json()
}

type EditorProps = {entry?: MemoryEntry; directory: string; close: () => void; saved: () => void}

function MemoryEditor({ entry, directory, close, saved }: EditorProps) {
  const report = useErrorReporter()
  const [name, setName] = useState('')
  const [draft, setDraft] = useState('')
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
    void libraryRequest('index/file', {path:entry.path}, {signal})
      .then(checkLibraryResponse)
      .then(async response => ({text:await response.text(), revision:response.headers.get('ETag')}))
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
    if (!entry && !validName(name.trim())) {
      report(new Error('请输入有效的文件名'))
      return
    }
    const path = entry?.path ?? childPath(directory, documentName(name.trim()))
    setBusy(true)
    try {
      const response = await libraryRequest('index/file', entry ? {path, overwrite:'1'} : {path}, {
        method:'PUT', body:draft, headers:etag ? {'If-Match':etag} : undefined,
      })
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
    close={() => {if (!busy) close()}}>
    {entry && <code className="memory-editor-path">{entry.path}</code>}
    {original === undefined ? <Loading failed={failed} retry={reload} /> :
      <form className="work-form library-markdown-form" onSubmit={event => {event.preventDefault(); void save()}}>
        {!entry && <label>文件名<input value={name} onChange={event => setName(event.target.value)} readOnly={busy}
          placeholder="偏好.md" required autoFocus /></label>}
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

type PathDialogProps = {entry?: MemoryEntry; directory: string; close: () => void; saved: () => void}

function MemoryPathDialog({ entry, directory, close, saved }: PathDialogProps) {
  const report = useErrorReporter()
  const [busy, setBusy] = useState(false)
  const [value, setValue] = useState(entry?.path ?? '')

  async function submit() {
    if (busy) return
    const name = value.trim()
    const relative = name.startsWith('/') ? name.slice(1) : name
    if (entry ? !relative.split('/').every(validName) : !validName(name)) {
      report(new Error(entry ? '请输入有效的目标路径' : '请输入有效的文件夹名称'))
      return
    }
    setBusy(true)
    try {
      if (entry) {
        const target = name.startsWith('/') ? name : childPath(parentPath(entry.path), name)
        const to = entry.directory ? target : documentName(target)
        if (to !== entry.path) {
          await checkLibraryResponse(await libraryRequest('index/file', {path:entry.path, to}, {method:'POST'}))
        }
      } else {
        await checkLibraryResponse(await libraryRequest('index', {path:childPath(directory, name)}, {method:'POST'}))
      }
      saved()
    } catch (reason) {
      report(reason)
    } finally {
      setBusy(false)
    }
  }

  return <Dialog title={entry ? '移动或重命名记忆' : '新建记忆文件夹'} close={() => {if (!busy) close()}}>
    <form className="work-form" onSubmit={event => {event.preventDefault(); void submit()}}>
      <label>{entry ? '目标路径' : '文件夹名称'}<input value={value} onChange={event => setValue(event.target.value)}
        placeholder={entry ? '/项目/会议纪要.md' : undefined} readOnly={busy} required autoFocus /></label>
      <button type="submit" className="primary" disabled={busy || !value.trim()}>{busy ? '保存中…' : '保存'}</button>
    </form>
  </Dialog>
}

export function MemoryPage() {
  const report = useErrorReporter()
  const [directory, setDirectory] = useState('/')
  const [input, setInput] = useState('')
  const term = input.trim()
  const [result, setResult] = useState<MemoryPageResult>()
  const [attempt, setAttempt] = useState(0)
  const [failed, setFailed] = useState(false)
  const [loadingMore, setLoadingMore] = useState(false)
  const [editor, setEditor] = useState<{entry?: MemoryEntry}>()
  const [pathDialog, setPathDialog] = useState<{entry?: MemoryEntry}>()
  const [action, setAction] = useState<ConfirmActionOptions>()
  const listAbort = useRef<AbortController>(null)

  const scope = term ? '/' : directory
  useEffect(() => {
    const controller = new AbortController()
    listAbort.current = controller
    const {signal} = controller
    setResult(undefined)
    setFailed(false)
    setLoadingMore(false)
    const timeout = window.setTimeout(() => {
      void listMemory(scope, term, signal).then(value => {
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
  }, [scope, term, attempt, report])

  async function nextPage() {
    const signal = listAbort.current?.signal
    if (!result?.nextCursor || !signal || loadingMore) return
    setLoadingMore(true)
    try {
      const next = await listMemory(scope, term, signal, result.nextCursor)
      if (!signal.aborted) setResult({files:[...result.files, ...next.files], nextCursor:next.nextCursor})
    } catch (reason) {
      if (!signal.aborted) report(reason)
    } finally {
      if (!signal.aborted) setLoadingMore(false)
    }
  }

  function navigate(path: string) {
    setInput('')
    setDirectory(path)
  }

  function refresh() {
    setAttempt(value => value + 1)
  }

  function remove(entry: MemoryEntry) {
    const name = fileName(entry.path)
    setAction({
      title:'永久删除记忆', label:'永久删除', danger:true,
      description:entry.directory ? '永久删除文件夹「' + name + '」及其中的全部记忆？' : '永久删除记忆「' + name + '」？',
      run:async () => {
        await checkLibraryResponse(await libraryRequest('index/file',
          entry.directory ? {path:entry.path, recursive:'1'} : {path:entry.path}, {method:'DELETE'}))
        refresh()
      },
    })
  }

  return <section className="library-page library-managed memory-library">
    <header className="library-heading"><h1>记忆</h1>
      <div className="library-actions library-managed-actions">
        <label className="library-search"><Search aria-hidden="true" /><input aria-label="搜索记忆" placeholder="搜索记忆"
          value={input} onChange={event => setInput(event.target.value)} /></label>
        <button type="button" className="chip inline" onClick={() => setPathDialog({})}><FolderPlus />新建文件夹</button>
        <button type="button" className="primary inline" onClick={() => setEditor({})}><Plus />新建文档</button>
      </div>
    </header>
    <p className="subtle library-summary">用 Markdown 保存长期资料。Agent 可按需要搜索并读取相关文档。</p>
    <div className="library-managed-toolbar">
      <div className="inline">
        {directory !== '/' && !term && <TooltipButton className="icon" label="上一级" onClick={() => navigate(parentPath(directory))}><ArrowLeft /></TooltipButton>}
        <code>{term ? '/index' : '/index' + (directory === '/' ? '' : directory)}</code>
      </div>
    </div>
    {!result ? <Loading failed={failed} retry={refresh} /> : !result.files.length ?
      <Empty icon={Brain} title={term ? '没有匹配的记忆' : '暂无记忆文档'} /> :
      <ul className="library-managed-list" aria-label={term ? '记忆搜索结果' : '记忆列表'}>
        {result.files.map(entry => {
          const name = fileName(entry.path)
          const title = entry.name || name
          return <li className="library-managed-row" key={entry.path}>
            <button type="button" className="library-open" aria-label={entry.directory ? '打开文件夹 ' + name : '编辑记忆 ' + name}
              onClick={() => {if (entry.directory) navigate(entry.path); else setEditor({entry})}}>
              <span className="library-file-icon">{entry.directory ? <Folder /> : <FileText />}</span>
              <span className="library-managed-name">
                <strong>{title}</strong>
                {(term || title !== name) && <small>{term ? entry.path : name}</small>}
                {(entry.snippet || entry.description) && <small>{entry.snippet || entry.description}</small>}
                {!!entry.tags?.length && <small>{entry.tags.join(' · ')}</small>}
              </span>
            </button>
            <div className="library-row-actions">
              <TooltipButton className="icon" label={'移动或重命名 ' + name} onClick={() => setPathDialog({entry})}><SquarePen /></TooltipButton>
              <TooltipButton className="icon" label={'删除记忆 ' + name} onClick={() => remove(entry)}><Trash2 /></TooltipButton>
            </div>
          </li>
        })}
      </ul>}
    {result?.nextCursor && <button type="button" className="chip library-load" disabled={loadingMore}
      onClick={() => void nextPage()}>{loadingMore ? '正在加载…' : '加载更多'}</button>}
    {editor && <MemoryEditor entry={editor.entry} directory={directory} close={() => setEditor(undefined)}
      saved={() => {setEditor(undefined); refresh()}} />}
    {pathDialog && <MemoryPathDialog entry={pathDialog.entry} directory={directory} close={() => setPathDialog(undefined)}
      saved={() => {setPathDialog(undefined); refresh()}} />}
    {action && <ConfirmAction action={action} close={() => setAction(undefined)} />}
  </section>
}
