import { useEffect, useImperativeHandle, useLayoutEffect, useRef, useState, type ReactNode, type Ref } from 'react'
import { MessageCircle, X } from 'lucide-react'
import { DisplayError, checkHttpResponse } from './errors'
import { api, completeResourceUpload, download, downloadResource, uploadResource } from './api'
import { formatAccountTime } from './account-time'
import { ConfirmAction, Dialog, type ConfirmActionOptions } from './dialog'
import { useErrorReporter } from './error-provider'
import { FilePreviewDialog } from './file-preview'
import { fileTypeLabel, type PreviewFile } from './file-preview-types'
import { KnowledgeCreateMenu, type KnowledgeCreateAction } from './knowledge-create-menu'
import { useKnowledgeCursor } from './knowledge-data'
import {
  ArrowLeftIcon, BookOpenIcon, CopyIcon, DotsIcon, DownloadIcon, EditIcon, FileIcon, FolderIcon, SearchIcon, TrashIcon, UsersIcon,
} from './openai-icons'
import type { File as WorkspaceFile } from './rpc/cloud/v1/workspace_pb'
import { usePreferences } from './preferences'
import { SidebarMenu } from './sidebar-menu'
import { StorageShareDialog } from './storage-sharing'
import { TooltipButton } from './tooltip'
import { useStartUpload } from './upload-tasks'
import { formatBytes } from './workspace'

export type FileCreateActions = { folder: () => void; upload: () => void }
const workspaceFileUploaded = 'clara:workspace-file-uploaded'

type DeleteTarget = {
  id: string
  path: string
  recursive: boolean
  conversationFile?: boolean
}

type ListRow = {
  id: string
  name: string
  detail?: string
  source?: { title: string; deleted: boolean; open?: () => void }
  directory?: boolean
  fileType?: string
  size: bigint
  date: bigint
  open: () => void
  actions: ReactNode
}

function nameOf(path: string) {
  return path.split('/').at(-1) || path
}

function useFileDeletion(files: DeleteTarget[], refresh: () => Promise<void>) {
  const [ids, setIds] = useState(() => new Set<string>())
  const [busy, setBusy] = useState(false)
  const [action, setAction] = useState<ConfirmActionOptions>()
  const [status, setStatus] = useState('')
  const pending = useRef(false)
  const focusCheckbox = useRef<HTMLInputElement>(null)
  const selected = files.filter(file => ids.has(file.id))

  function toggle(id: string, checked: boolean) {
    setStatus('')
    setIds(current => {
      const next = new Set(current)
      if (checked) next.add(id)
      else next.delete(id)
      return next
    })
  }

  function clear() {
    setIds(new Set())
    setStatus('')
  }

  async function remove(targets: DeleteTarget[]) {
    if (pending.current || targets.length === 0) return
    pending.current = true
    setBusy(true)
    setStatus('')
    try {
      await api.deleteFiles({files: targets})
      setIds(current => {
        const next = new Set(current)
        for (const file of targets) next.delete(file.id)
        return next
      })
      setStatus('已移到回收站')
      await refresh()
    } finally {
      pending.current = false
      setBusy(false)
    }
  }

  function confirm(targets: DeleteTarget[]) {
    const includesFolders = targets.some(file => file.recursive)
    setAction({
      title: '移到回收站',
      description: includesFolders
        ? `将所选 ${targets.length} 项移到回收站？所选文件夹中的内容也会被移入回收站。`
        : `将所选 ${targets.length} 个文件移到回收站？`,
      label: '移到回收站',
      danger: true,
      run: () => remove(targets),
    })
  }

  return {ids, selected, total: files.length, busy, action, status, clear, toggle, remove, confirm, focusCheckbox,
    selectAll: () => {
      setStatus('')
      setIds(new Set(files.map(file => file.id)))
    },
    close: () => setAction(undefined)}
}

type FileDeletion = ReturnType<typeof useFileDeletion>

function FileSearch({label, value, change}: {label: string; value: string; change: (term: string) => void}) {
  return <label className="library-search"><SearchIcon aria-hidden="true" />
    <input aria-label={label} placeholder="搜索" value={value} onChange={event => change(event.target.value)} />
  </label>
}

function FileList({rows, selection}: {rows: ListRow[]; selection: FileDeletion}) {
  const {timezone} = usePreferences()
  const focusId = selection.selected[0]?.id ?? rows[0]?.id
  return <div className="library-items">
    {rows.map(row => {
      const checked = selection.ids.has(row.id)
      const date = row.date > 0n ? new Date(Number(row.date)) : undefined
      return <div className="library-entry" key={row.id} data-selected={checked || undefined}>
        <label className="library-file-checkbox">
          <input type="checkbox" aria-label={'选择 ' + row.name + (row.source ? '，来自 ' + row.source.title : '')}
            ref={row.id === focusId ? selection.focusCheckbox : undefined}
            checked={checked} disabled={selection.busy} onChange={event => selection.toggle(row.id, event.target.checked)} />
        </label>
        <div className="library-file-row">
          <div className="library-file-name">
            <button type="button" className="library-open" onClick={event => {
              if (!row.directory) event.currentTarget.focus({preventScroll: true})
              row.open()
            }}>
              <span className="library-file-icon" aria-hidden="true">{row.directory ? <FolderIcon /> : <FileIcon />}</span>
              <span>{row.name}</span>
            </button>
            {(row.source || date || !row.directory) && <small className="library-file-meta">
              {row.source && <span className="library-file-source">
                <MessageCircle aria-hidden="true" />
                {row.source.open ? <button type="button" onClick={row.source.open}>{row.source.title}</button> :
                  <span>{row.source.title}{row.source.deleted ? '（已删除）' : ''}</span>}
              </span>}
              {(date || !row.directory) && <span className="library-file-facts">
                {row.source && <span aria-hidden="true">·</span>}
                {date && <time dateTime={date.toISOString()}>{formatAccountTime(date, timezone, { year: 'numeric', month: 'numeric', day: 'numeric' })}</time>}
                {date && !row.directory && <span aria-hidden="true">·</span>}
                {row.fileType && <><span>{row.fileType}</span><span aria-hidden="true">·</span></>}
                {!row.directory && <span>{formatBytes(row.size)}</span>}
              </span>}
            </small>}
            {row.detail && <small className="library-file-path">{row.detail}</small>}
          </div>
          {row.actions}
        </div>
      </div>
    })}
  </div>
}

function FileSelectionActions({selection}: {selection: FileDeletion}) {
  const {action, busy, selected, status, total} = selection
  const selectAll = useRef<HTMLInputElement>(null)
  useLayoutEffect(() => {
    if (selectAll.current) selectAll.current.indeterminate = selected.length < total
  }, [selected.length, total])

  function clearSelection() {
    selection.clear()
    selection.focusCheckbox.current?.focus({preventScroll: true})
  }

  return <>
    <div className="library-file-selection-region">
      {selected.length ? <div className="library-file-selection" role="group" aria-label="所选项目">
        <span role="status">已选择 {selected.length} 项</span>
        <label className="library-file-checkbox library-file-select-all">
          <input type="checkbox" ref={selectAll} aria-label="选择当前列表的全部项目" checked={selected.length === total}
            disabled={busy} onChange={event => event.target.checked ? selection.selectAll() : clearSelection()} />
          全选
        </label>
        <button type="button" className="chip danger" disabled={busy} onClick={() => selection.confirm(selected)}>
          <TrashIcon aria-hidden="true" />移到回收站
        </button>
        <TooltipButton className="icon" label="清除选择" disabled={busy} onClick={clearSelection}>
          <X aria-hidden="true" />
        </TooltipButton>
      </div> : status && <span className="library-file-deletion-status" role="status">{status}</span>}
    </div>
    {action && <ConfirmAction action={action} close={selection.close} />}
  </>
}

function FileListState({busy, error, retry}: {busy: boolean; error: string; retry: () => void}) {
  if (error) return <div className="library-trash-error" role="status">
    {error}<button type="button" className="chip" onClick={retry}>重试</button>
  </div>
  return busy ? <p className="subtle library-summary" role="status">正在读取文件…</p> : null
}

export function FilesPage({ref, create}: {ref: Ref<FileCreateActions>; create: (action: KnowledgeCreateAction) => void}) {
  const report = useErrorReporter()
  const [directory, setDirectory] = useState('/')
  const [term, setTerm] = useState('')
  const query = term.trim()
  const files = useKnowledgeCursor(JSON.stringify([directory, query]), async (_cursor, signal) => {
    const result = await api.listFiles({path: directory, term: query}, {signal})
    return {items: result.files, cursor: ''}
  }, query ? 180 : 0)
  const targets = files.items.map(file => ({id: file.id, path: file.path, recursive: file.directory}))
  const selection = useFileDeletion(targets, files.refresh)
  const [menu, setMenu] = useState<{file: WorkspaceFile; anchor: HTMLButtonElement}>()
  const [folder, setFolder] = useState(false)
  const [relocate, setRelocate] = useState<{file: WorkspaceFile; copy: boolean}>()
  const [sharing, setSharing] = useState<WorkspaceFile>()
  const [preview, setPreview] = useState<PreviewFile>()
  const [saving, setSaving] = useState(false)
  const startUpload = useStartUpload()
  const uploader = useRef<HTMLInputElement>(null)
  const refresh = useRef(files.refresh)
  const refreshFiles = files.refresh
  refresh.current = refreshFiles
  useImperativeHandle(ref, () => ({folder: () => setFolder(true), upload: () => uploader.current?.click()}), [])

  useEffect(() => {
    const uploaded = (event: Event) => {
      const destination = (event as CustomEvent<string>).detail
      if (destination === directory || query && destination.startsWith(directory.replace(/\/$/, '') + '/')) {
        void refreshFiles('', {keepItems: true})
      }
    }
    window.addEventListener(workspaceFileUploaded, uploaded)
    return () => window.removeEventListener(workspaceFileUploaded, uploaded)
  }, [directory, query, refreshFiles])

  function changeDirectory(path: string) {
    selection.clear()
    setMenu(undefined)
    setDirectory(path)
    setTerm('')
  }

  async function save(run: () => Promise<void>) {
    setSaving(true)
    try { await run() }
    catch (reason) { report(reason) }
    finally { setSaving(false) }
  }

  function upload(file: File) {
    const path = directory.replace(/\/$/, '') + '/' + file.name.replaceAll('\\', '_')
    let directUpload: string | undefined
    startUpload({file, key: `file:${path}`,
      run: async ({file, signal, onProgress}) => {
        if (directUpload) {
          onProgress('processing')
          const response = await completeResourceUpload(directUpload, undefined, signal)
          if (response.status !== 404) {
            checkHttpResponse(response, '无法上传文件')
            return
          }
          directUpload = undefined
          onProgress(undefined)
        }
        const response = await uploadResource({kind: 'file', path}, file, {
          signal, onProgress, onDirectUpload: id => {directUpload = id},
        })
        checkHttpResponse(response, '无法上传文件')
      },
      onSuccess: () => {
        window.dispatchEvent(new CustomEvent(workspaceFileUploaded, {detail:directory}))
      },
    })
  }

  function closeMenu(restore = false) {
    if (restore) menu?.anchor.focus({preventScroll: true})
    setMenu(undefined)
  }

  const rows = files.items.map((file): ListRow => ({
    id: file.id,
    name: nameOf(file.path),
    detail: query ? file.path : undefined,
    directory: file.directory,
    fileType: file.directory ? undefined : fileTypeLabel(nameOf(file.path)),
    size: file.size,
    date: file.modifiedAt,
    open: () => {
      if (file.directory) changeDirectory(file.path)
      else setPreview({path: file.path, name: nameOf(file.path), size: file.size})
    },
    actions: <TooltipButton className="icon" label={'文件选项 ' + nameOf(file.path)} aria-haspopup="menu"
      disabled={selection.busy} aria-expanded={menu?.file.id === file.id} onClick={event => {
        setMenu(menu?.file.id === file.id ? undefined : {file, anchor: event.currentTarget})
      }}><DotsIcon /></TooltipButton>,
  }))

  return <>
    <section className="library-page" aria-label="文件">
      <header className="library-heading">
        <h1>文件</h1>
        <div className="library-actions">
          <FileSearch label="搜索资料库" value={term} change={value => {selection.clear(); setMenu(undefined); setTerm(value)}} />
          <KnowledgeCreateMenu create={create} primary />
        </div>
      </header>
      {directory !== '/' && <div className="library-toolbar">
        <TooltipButton className="icon" label="上一级" onClick={() => changeDirectory(directory.slice(0, directory.lastIndexOf('/')) || '/')}>
          <ArrowLeftIcon />
        </TooltipButton>
        <code>{directory}</code>
      </div>}
      <input hidden type="file" ref={uploader} onChange={event => {
        const file = event.target.files?.[0]
        event.target.value = ''
        if (file) upload(file)
      }} />
      {rows.length > 0 ? <FileList rows={rows} selection={selection} /> : !files.busy && !files.error &&
        <div className="library-empty"><BookOpenIcon /><h2>{query ? '没有匹配的文件' : '暂无文件'}</h2>
          {!query && <button type="button" className="chip" onClick={() => uploader.current?.click()}>上传文件</button>}
        </div>}
      <FileListState busy={files.busy && !files.cursor} error={files.error} retry={() => void files.refresh()} />
    </section>
    <FileSelectionActions selection={selection} />
    {menu && <SidebarMenu anchor={menu.anchor} close={closeMenu} label={'文件选项 ' + nameOf(menu.file.path)} items={[
      ...(!menu.file.directory ? [{id: 'download', label: '下载', icon: <DownloadIcon />,
        action: () => {closeMenu(true); void downloadResource({kind: 'file', path: menu.file.path}).catch(report)}}] : []),
      ...(menu.file.entryId ? [{id: 'share', label: '共享', icon: <UsersIcon />, action: () => {closeMenu(true); setSharing(menu.file)}}] : []),
      {id: 'move', label: '移动或重命名', icon: <EditIcon />, action: () => {closeMenu(true); setRelocate({file: menu.file, copy: false})}},
      {id: 'copy', label: '复制', icon: <CopyIcon />, action: () => {closeMenu(true); setRelocate({file: menu.file, copy: true})}},
      {id: 'delete', label: '移到回收站', icon: <TrashIcon />, danger: true, separated: true, action: () => {
        closeMenu(true)
        const target = {id: menu.file.id, path: menu.file.path, recursive: menu.file.directory}
        if (target.recursive) selection.confirm([target])
        else void selection.remove([target]).catch(report)
      }},
    ]} />}
    {folder && <Dialog title="新建文件夹" close={() => setFolder(false)} closeDisabled={saving}>
      <form className="work-form" onSubmit={event => {
        event.preventDefault()
        const name = String(new FormData(event.currentTarget).get('name')).trim()
        if (!name || name.includes('/') || name.includes('\\') || name === '.' || name === '..') {
          report(new DisplayError('请输入有效的文件夹名称'))
          return
        }
        void save(async () => {
          await api.makeDirectory({path: directory.replace(/\/$/, '') + '/' + name})
          await files.refresh()
          setFolder(false)
        })
      }}>
        <input aria-label="文件夹名称" name="name" required autoFocus disabled={saving} />
        <div className="dialog-actions">
          <button type="button" className="chip" disabled={saving} onClick={() => setFolder(false)}>取消</button>
          <button className="primary" disabled={saving}>创建</button>
        </div>
      </form>
    </Dialog>}
    {relocate && <Dialog title={relocate.copy ? '复制文件' : '移动或重命名'} close={() => setRelocate(undefined)} closeDisabled={saving}>
      <form className="work-form" onSubmit={event => {
        event.preventDefault()
        const to = String(new FormData(event.currentTarget).get('to')).trim()
        const from = relocate.file.path
        void save(async () => {
          if (relocate.copy) await api.copyFile({from, to})
          else await api.moveFile({from, to})
          await files.refresh()
          setRelocate(undefined)
        })
      }}>
        <label>目标路径<input name="to" defaultValue={relocate.file.path} required disabled={saving} /></label>
        <button className="primary" disabled={saving}>保存</button>
      </form>
    </Dialog>}
    {sharing && <StorageShareDialog target={{entryId: sharing.entryId, name: nameOf(sharing.path),
      kind: sharing.directory ? 'folder' : 'file'}} close={() => setSharing(undefined)} />}
    {preview && <FilePreviewDialog file={preview} close={() => setPreview(undefined)} report={report}
      onSaved={() => void refresh.current('', {keepItems: true}).catch(report)} />}
  </>
}

export function ConversationFilesPage({openConversation}: {openConversation: (id: string) => void}) {
  const report = useErrorReporter()
  const [term, setTerm] = useState('')
  const [preview, setPreview] = useState<PreviewFile>()
  const query = term.trim()
  const files = useKnowledgeCursor(query, async (pageToken, signal) => {
    const result = await api.listConversationFiles({term: query, pageToken}, {signal})
    return {items: result.files, cursor: result.nextPageToken}
  }, query ? 180 : 0)
  const targets = files.items.map(file => ({id: file.id, path: file.path, recursive: false, conversationFile: true}))
  const selection = useFileDeletion(targets, files.refresh)
  const rows = files.items.map((file, index): ListRow => ({
    id: file.id,
    name: file.name,
    source: {
      title: file.conversationTitle || '聊天',
      deleted: file.conversationDeleted,
      open: file.conversationId && !file.conversationDeleted ? () => openConversation(file.conversationId) : undefined,
    },
    fileType: fileTypeLabel(file.name),
    size: file.size,
    date: file.createdAt,
    open: () => setPreview(file),
    actions: <div className="library-file-actions">
      <TooltipButton className="icon" label={'下载 ' + file.name} onClick={() => void download(file.path, file.name).catch(report)}>
        <DownloadIcon />
      </TooltipButton>
      <TooltipButton className="icon" label={'将 ' + file.name + ' 移到回收站'} disabled={selection.busy}
        onClick={() => void selection.remove([targets[index]]).catch(report)}><TrashIcon /></TooltipButton>
    </div>,
  }))

  return <>
    <section className="library-page" aria-label="对话文件">
      <header className="library-heading">
        <h1>对话</h1>
        <div className="library-actions">
          <FileSearch label="搜索对话文件" value={term} change={value => {selection.clear(); setTerm(value)}} />
        </div>
      </header>
      {rows.length > 0 ? <FileList rows={rows} selection={selection} /> : !files.busy && !files.error &&
        <div className="library-empty"><MessageCircle /><h2>{query ? '没有匹配的文件' : '暂无对话文件'}</h2></div>}
      <FileListState busy={files.busy} error={files.error} retry={() => void files.refresh()} />
      {files.cursor && !files.error && <button type="button" className="chip library-load" disabled={files.busy} onClick={files.more}>
        {files.busy ? '正在加载…' : '加载更多'}
      </button>}
    </section>
    <FileSelectionActions selection={selection} />
    {preview && <FilePreviewDialog file={preview} copyOnly close={() => setPreview(undefined)} report={report} />}
  </>
}
