import { useEffect, useRef, useState, type ComponentType } from 'react'
import { Code, ConnectError } from '@connectrpc/connect'
import { Image, RotateCcw, Sparkles } from 'lucide-react'
import { DisplayError, errorMessage } from './errors'
import { api, downloadResource, libraryRequest, uploadResource } from './api'
import { formatAccountTime, shortDateTime } from './account-time'
import { ConfirmAction, Dialog, type ConfirmActionOptions } from './dialog'
import { useErrorReporter } from './error-provider'
import { knowledgeApi } from './knowledge-api'
import { refreshKnowledgeDirectory, useKnowledgeCursor } from './knowledge-data'
import { checkLibraryResponse, downloadSkills, listManagedSkills, listStickers, uploadSkillZip, type ManagedSkill, type SkillConflict, type StickerFile } from './library-api'
import { ArrowLeftIcon, DownloadIcon, EditIcon, FileIcon, FolderIcon, SearchIcon, StackIcon, TrashIcon, UploadIcon, UsersIcon } from './openai-icons'
import { usePreferences } from './preferences'
import { StorageShareDialog } from './storage-sharing'
import { TooltipButton } from './tooltip'
import { formatBytes } from './workspace'
import './library-assets.css'

const nameOf = (path: string) => path.split('/').at(-1) || path
const dateTime = (value: bigint | number) => value ? new Date(Number(value)).toISOString() : undefined
const supportedStickerTypes = ['image/png', 'image/jpeg', 'image/gif', 'image/webp']

type StickerBatch = {controller: AbortController; directory: string; uploaded: number; replaced: number; skipped: number; failed: number}
type StickerConflict = {batch: StickerBatch; file: File; path: string; remaining: File[]}

export function Empty({ icon: Icon, title }: {icon: ComponentType; title: string}) {
  return <div className="library-empty"><Icon /><h2>{title}</h2></div>
}

export function Loading({ failed, retry }: {failed: boolean; retry: () => void}) {
  return failed ? <button type="button" className="chip library-load" onClick={retry}>重新加载</button> :
    <p className="subtle library-load" role="status">正在加载…</p>
}

export function SkillsPage() {
  const {timezone} = usePreferences()
  const report = useErrorReporter()
  const [skills, setSkills] = useState<ManagedSkill[]>()
  const [selected, setSelected] = useState<string[]>([])
  const [term, setTerm] = useState('')
  const [loadFailed, setLoadFailed] = useState(false)
  const [attempt, setAttempt] = useState(0)
  const [busy, setBusy] = useState(false)
  const [exporting, setExporting] = useState(false)
  const [action, setAction] = useState<ConfirmActionOptions>()
  const [sharing, setSharing] = useState<ManagedSkill>()
  const [conflict, setConflict] = useState<{file: File; value: SkillConflict}>()
  const [status, setStatus] = useState('')
  const uploadInput = useRef<HTMLInputElement>(null)

  function refresh() {
    setLoadFailed(false)
    setAttempt(value => value + 1)
  }

  useEffect(() => {
    const controller = new AbortController()
    const {signal} = controller
    void listManagedSkills(signal).then(items => {
      if (signal.aborted) return
      setSkills(items)
      setSelected(ids => ids.filter(id => items.some(item => item.id === id)))
    }).catch(reason => {
      if (!signal.aborted) {
        setLoadFailed(true)
        report(reason)
      }
    })
    return () => controller.abort()
  }, [attempt, report])

  async function upload(file: File, revision?: string) {
    setBusy(true)
    setStatus('')
    try {
      const value = await uploadSkillZip(file, revision)
      if (value) {
        setConflict({file, value})
        return
      }
      setConflict(undefined)
      setStatus(revision ? '技能已覆盖' : '技能已上传')
      refresh()
    } catch (reason) {
      report(reason)
    } finally {
      setBusy(false)
    }
  }

  async function exportSkills(ids: string[]) {
    setExporting(true)
    try { await downloadSkills(ids) }
    catch (reason) { report(reason) }
    finally { setExporting(false) }
  }

  function remove(skill: ManagedSkill) {
    setAction({title:'永久删除技能', description:`永久删除技能「${skill.name || skill.id}」？此操作无法撤销。`, label:'永久删除', danger:true, run:async () => {
      await checkLibraryResponse(await libraryRequest('skills', {id:skill.id}, {method:'DELETE'}))
      setSkills(items => items?.filter(item => item.id !== skill.id))
      setSelected(items => items.filter(id => id !== skill.id))
      setStatus('技能已删除')
      refresh()
    }})
  }

  const query = term.trim().toLocaleLowerCase()
  const shown = skills?.filter(skill => [skill.id, skill.name, skill.description].some(value => value?.toLocaleLowerCase().includes(query)))
  return <section className="library-page library-managed">
    <header className="library-heading">
      <h1>技能</h1>
      <div className="library-actions library-managed-actions">
        <label className="library-search"><SearchIcon /><input aria-label="搜索技能" placeholder="搜索" value={term} onChange={event => setTerm(event.target.value)} /></label>
        <button type="button" className="primary inline" disabled={busy} onClick={() => uploadInput.current?.click()}><UploadIcon />上传 ZIP</button>
      </div>
    </header>
    <p className="subtle library-summary">ZIP 须包含 <code>SKILL.md</code>。</p>
    <input type="file" hidden ref={uploadInput} aria-label="技能 ZIP" accept=".zip,application/zip" onChange={event => {
      const file = event.target.files?.[0]
      event.target.value = ''
      if (file) void upload(file)
    }} />
    <div className="library-managed-toolbar">
      <span className="subtle" role="status">{status || (selected.length ? `已选择 ${selected.length} 项` : '')}</span>
      <button type="button" className="chip" disabled={!selected.length || exporting} onClick={() => void exportSkills(selected)}><DownloadIcon />下载所选 ZIP</button>
    </div>
    {!skills ? <Loading failed={loadFailed} retry={refresh} /> : !shown?.length ?
      <Empty icon={Sparkles} title={query ? '没有匹配的技能' : '暂无技能'} /> :
      <ul className="library-managed-list" aria-label="已安装的技能">
        {shown.map(skill => <li className="library-managed-row" key={skill.id}>
          <input type="checkbox" aria-label={'选择技能 ' + skill.id} checked={selected.includes(skill.id)} onChange={event => {
            const checked = event.target.checked
            setSelected(ids => checked ? [...ids, skill.id] : ids.filter(id => id !== skill.id))
            setStatus('')
          }} />
          <span className="library-file-icon"><Sparkles /></span>
          <div className="library-managed-name">
            <strong>{skill.name || skill.id}</strong>
            {skill.id !== skill.name && <small>{skill.id}</small>}
            {skill.description && <small>{skill.description}</small>}
            {!skill.valid && <small>缺少有效的 SKILL.md</small>}
            <small><time dateTime={dateTime(skill.modifiedAt)}>{formatAccountTime(skill.modifiedAt, timezone, shortDateTime)}</time></small>
          </div>
          <div className="library-row-actions">
            {skill.valid && skill.entryId && <TooltipButton type="button" className="icon" label={'共享技能 ' + skill.id}
              onClick={() => setSharing(skill)}><UsersIcon /></TooltipButton>}
            <TooltipButton type="button" className="icon" label={'下载技能 ' + skill.id} disabled={exporting} onClick={() => void exportSkills([skill.id])}><DownloadIcon /></TooltipButton>
            <TooltipButton type="button" className="icon" label={'删除技能 ' + skill.id} onClick={() => remove(skill)}><TrashIcon /></TooltipButton>
          </div>
        </li>)}
      </ul>}
    {conflict && <Dialog title={conflict.value.conflicts.length ? '覆盖同名技能' : '技能列表已更新'} close={() => {if (!busy) setConflict(undefined)}}>
      <div className="dialog-confirmation-content">
        {conflict.value.conflicts.length ? <>
          <p>以下技能已存在。覆盖后将使用 ZIP 中的版本，旧版本无法恢复：</p>
          <ul className="library-conflicts">{conflict.value.conflicts.map(id => <li key={id}>{id}</li>)}</ul>
        </> : <p>技能已在其他位置更新。确认后将继续上传。</p>}
        <div className="dialog-actions">
          <button type="button" className="chip" disabled={busy} onClick={() => setConflict(undefined)}>取消</button>
          <button type="button" className="primary" disabled={busy} onClick={() => void upload(conflict.file, conflict.value.revision)}>{busy ? '处理中…' : conflict.value.conflicts.length ? '覆盖技能' : '继续上传'}</button>
        </div>
      </div>
    </Dialog>}
    {action && <ConfirmAction action={action} close={() => setAction(undefined)} />}
    {sharing && <StorageShareDialog target={{entryId:sharing.entryId,name:sharing.name || sharing.id,kind:'skill'}} close={() => setSharing(undefined)} />}
  </section>
}

function StickerPreview({ file, close }: {file: StickerFile; close: () => void}) {
  const [preview, setPreview] = useState('')
  const [failed, setFailed] = useState(false)
  const report = useErrorReporter()
  useEffect(() => {
    const controller = new AbortController()
    const {signal} = controller
    let url = ''
    void libraryRequest('stickers/file', {path:file.path, preview:'1'}, {signal})
      .then(async response => {
        if (signal.aborted) return
        if (response.status === 415) {setFailed(true); return}
        await checkLibraryResponse(response)
        const blob = await response.blob()
        if (signal.aborted) return
        if (!supportedStickerTypes.includes(blob.type)) {setFailed(true); return}
        url = URL.createObjectURL(blob)
        setPreview(url)
      }).catch(reason => {
        if (!signal.aborted) {
          setFailed(true)
          report(reason)
        }
      })
    return () => {
      controller.abort()
      if (url) URL.revokeObjectURL(url)
    }
  }, [file.path, report])
  return <Dialog title={nameOf(file.path)} close={close}>
    <div className="sticker-preview">
      {failed ? <p className="subtle">无法预览此文件。你仍可以下载。</p> : preview ?
        <img src={preview} alt={nameOf(file.path)} onError={() => setFailed(true)} /> : <p className="subtle" role="status">正在读取贴纸…</p>}
    </div>
    <div className="dialog-actions"><button type="button" className="chip inline" onClick={() => void downloadSticker(file.path).catch(report)}><DownloadIcon />下载贴纸</button></div>
  </Dialog>
}

async function downloadSticker(path: string) {
  await downloadResource({kind:'sticker', path, name:nameOf(path)})
}

export function StickersPage() {
  const report = useErrorReporter()
  const [directory, setDirectory] = useState('/')
  const [files, setFiles] = useState<StickerFile[]>()
  const [loadFailed, setLoadFailed] = useState(false)
  const [attempt, setAttempt] = useState(0)
  const [busy, setBusy] = useState(false)
  const [rename, setRename] = useState<StickerFile>()
  const [preview, setPreview] = useState<StickerFile>()
  const [action, setAction] = useState<ConfirmActionOptions>()
  const [status, setStatus] = useState('')
  const [uploading, setUploading] = useState(false)
  const [conflict, setConflict] = useState<StickerConflict>()
  const uploadInput = useRef<HTMLInputElement>(null)
  const currentBatch = useRef<StickerBatch>(undefined)

  useEffect(() => () => currentBatch.current?.controller.abort(), [])

  function refresh() {
    setLoadFailed(false)
    setAttempt(value => value + 1)
  }

  useEffect(() => {
    const controller = new AbortController()
    const {signal} = controller
    void listStickers(directory, signal).then(items => {
      if (!signal.aborted) setFiles(items)
    }).catch(reason => {
      if (!signal.aborted) {
        setLoadFailed(true)
        report(reason)
      }
    })
    return () => controller.abort()
  }, [directory, attempt, report])

  function navigate(path: string) {
    setFiles(undefined)
    setLoadFailed(false)
    setStatus('')
    setDirectory(path)
  }

  async function uploadFiles(batch: StickerBatch, files: File[]) {
    const {signal} = batch.controller
    for (const [index, file] of files.entries()) {
      if (signal.aborted) return
      const path = batch.directory.replace(/\/$/, '') + '/' + file.name.replaceAll('\\', '_')
      try {
        const response = await uploadResource({kind:'sticker', path}, file, {signal})
        if (signal.aborted) return
        if (response.status === 409) {
          if (batch.uploaded || batch.replaced) refresh()
          setConflict({batch, file, path, remaining:files.slice(index + 1)})
          return
        }
        await checkLibraryResponse(response)
        batch.uploaded++
      } catch (reason) {
        if (signal.aborted) return
        batch.failed++
        report(new DisplayError(`无法上传「${file.name}」：${errorMessage(reason) || '请重试'}`))
      }
    }
    if (signal.aborted) return
    currentBatch.current = undefined
    setUploading(false)
    const summary = [[batch.uploaded, '已上传'], [batch.replaced, '已覆盖'], [batch.skipped, '已跳过'], [batch.failed, '失败']]
      .filter(([count]) => count).map(([count, label]) => `${label} ${count} 张`).join('，')
    setStatus(summary)
    if (batch.uploaded || batch.replaced) refresh()
  }

  function startUpload(files: File[]) {
    if (!files.length || currentBatch.current) return
    const batch = {controller:new AbortController(), directory, uploaded:0, replaced:0, skipped:0, failed:0}
    currentBatch.current = batch
    setUploading(true)
    setStatus('正在上传贴纸…')
    void uploadFiles(batch, files)
  }

  async function resolveConflict(value: StickerConflict, replace: boolean) {
    const {batch, file, path, remaining} = value
    if (busy) return
    if (replace) {
      setBusy(true)
      try {
        await checkLibraryResponse(await uploadResource({kind:'sticker', path}, file, {overwrite:true, signal:batch.controller.signal}))
        batch.replaced++
      } catch (reason) {
        if (!batch.controller.signal.aborted) report(reason)
        return
      } finally {
        setBusy(false)
      }
    } else batch.skipped++
    setConflict(undefined)
    await uploadFiles(batch, remaining)
  }

  async function renameFile(file: StickerFile, name: string) {
    if (!name || name.includes('/') || name.includes('\\') || name === '.' || name === '..') {
      report(new DisplayError('请输入有效的名称'))
      return
    }
    if (name === nameOf(file.path)) { setRename(undefined); return }
    setBusy(true)
    try {
      const to = file.path.slice(0, file.path.lastIndexOf('/') + 1) + name
      await checkLibraryResponse(await libraryRequest('stickers/file', {path:file.path, to}, {method:'POST'}))
      setRename(undefined)
      setStatus('名称已更新')
      refresh()
    } catch (reason) {
      report(reason)
    } finally {
      setBusy(false)
    }
  }

  function remove(file: StickerFile) {
    const name = nameOf(file.path)
    const target = file.directory ? `文件夹「${name}」及其中的贴纸` : `贴纸「${name}」`
    setAction({title:'永久删除贴纸', description:`永久删除${target}？此操作无法撤销。`, label:'永久删除', danger:true, run:async () => {
      await checkLibraryResponse(await libraryRequest('stickers/file', {path:file.path, recursive:file.directory ? '1' : '0'}, {method:'DELETE'}))
      setFiles(items => items?.filter(item => item.path !== file.path))
      setStatus('已删除 ' + name)
      refresh()
    }})
  }

  return <section className="library-page library-managed">
    <header className="library-heading"><h1>贴纸</h1>
      <button type="button" className="primary inline" disabled={busy || uploading} onClick={() => uploadInput.current?.click()}><UploadIcon />上传贴纸</button>
    </header>
    <p className="subtle library-summary">支持 PNG、JPEG、GIF 和 WebP。</p>
    <input type="file" hidden multiple ref={uploadInput} aria-label="贴纸文件" accept={supportedStickerTypes.join(',')} onChange={event => {
      const files = Array.from(event.target.files ?? [])
      event.target.value = ''
      startUpload(files)
    }} />
    <div className="library-managed-toolbar">
      {directory !== '/' && <div className="inline">
        <TooltipButton className="icon" label="上一级" disabled={uploading} onClick={() => navigate(directory.slice(0, directory.lastIndexOf('/')) || '/')}><ArrowLeftIcon /></TooltipButton>
        <code>{directory}</code>
      </div>}
      <span className="subtle" role="status">{status}</span>
    </div>
    {!files ? <Loading failed={loadFailed} retry={refresh} /> : !files.length ?
      <Empty icon={Image} title="暂无贴纸" /> :
      <ul className="library-managed-list" aria-label="贴纸列表">
        {files.map(file => {
          const name = nameOf(file.path)
          const canPreview = supportedStickerTypes.includes(file.mime)
          return <li key={file.path} className="library-managed-row">
            <button type="button" className="library-open" disabled={uploading && file.directory} onClick={() => {
              if (file.directory) navigate(file.path)
              else setPreview(file)
            }}>
              <span className="library-file-icon">{file.directory ? <FolderIcon /> : canPreview ? <Image /> : <FileIcon />}</span>
              <span><strong>{name}</strong>{!file.directory && <small>{formatBytes(BigInt(file.size || 0))}</small>}</span>
            </button>
            <div className="library-row-actions">
              {!file.directory && <TooltipButton type="button" className="icon" label={'下载贴纸 ' + name} onClick={() => void downloadSticker(file.path).catch(report)}><DownloadIcon /></TooltipButton>}
              <TooltipButton type="button" className="icon" label={'重命名 ' + name} disabled={uploading} onClick={() => setRename(file)}><EditIcon /></TooltipButton>
              <TooltipButton type="button" className="icon" label={'删除贴纸 ' + name} disabled={uploading} onClick={() => remove(file)}><TrashIcon /></TooltipButton>
            </div>
          </li>
        })}
      </ul>}
    {preview && <StickerPreview file={preview} close={() => setPreview(undefined)} />}
    {conflict && <Dialog title="覆盖同名贴纸" close={() => void resolveConflict(conflict, false)}>
      <div className="dialog-confirmation-content">
        <p>贴纸「{conflict.file.name}」已存在。覆盖后将使用上传的文件，旧版本无法恢复。</p>
        <div className="dialog-actions">
          <button type="button" className="chip" disabled={busy} onClick={() => void resolveConflict(conflict, false)}>跳过此贴纸</button>
          <button type="button" className="primary" disabled={busy} onClick={() => void resolveConflict(conflict, true)}>{busy ? '正在覆盖…' : '覆盖贴纸'}</button>
        </div>
      </div>
    </Dialog>}
    {rename && <Dialog title="重命名贴纸" close={() => {if (!busy) setRename(undefined)}}>
      <form className="work-form" onSubmit={event => {
        event.preventDefault()
        void renameFile(rename, String(new FormData(event.currentTarget).get('name')).trim())
      }}>
        <label>名称<input name="name" defaultValue={nameOf(rename.path)} required autoFocus /></label>
        <button type="submit" className="primary" disabled={busy}>{busy ? '保存中…' : '保存'}</button>
      </form>
    </Dialog>}
    {action && <ConfirmAction action={action} close={() => setAction(undefined)} />}
  </section>
}

function retentionText(ms: bigint) {
  const day = 86_400_000n
  const hour = 3_600_000n
  const minute = 60_000n
  if (ms % day === 0n) return `${ms / day} 天`
  if (ms % hour === 0n) return `${ms / hour} 小时`
  if (ms % minute === 0n) return `${ms / minute} 分钟`
  return `${Number(ms) / 1000} 秒`
}

type RecycledEntry = {
  key: string
  name: string
  detail: string
  deletedAt: bigint
  expiresAt?: bigint
  icon: ComponentType
  restore: () => Promise<unknown>
  purge?: () => Promise<unknown>
}

export function TrashPage() {
  const {timezone} = usePreferences()
  const report = useErrorReporter()
  const [retention, setRetention] = useState<bigint>()
  const [action, setAction] = useState<ConfirmActionOptions>()
  const [restoring, setRestoring] = useState('')
  const [status, setStatus] = useState('')
  const files = useKnowledgeCursor('recycled-files', async (pageToken, signal) => {
    const result = await api.listTrash({pageToken}, {signal})
    if (!signal.aborted) setRetention(result.retentionMillis)
    return {items:result.items, cursor:result.nextPageToken}
  })
  const knowledge = useKnowledgeCursor('recycled-knowledge', async (cursor, signal) => {
    const result = await knowledgeApi.listKnowledgeTrash({cursor}, {signal})
    return {items:result.items, cursor:result.nextCursor}
  })
  const entries: RecycledEntry[] = files.items.map(item => ({
    key:'file:' + item.id, name:nameOf(item.path),
    detail:(item.conversationFile ? '/对话/' + nameOf(item.path) : item.path) + ' · ' + formatBytes(item.size),
    deletedAt:item.deletedAt, expiresAt:item.expiresAt, icon:item.directory ? FolderIcon : FileIcon,
    restore:() => api.restoreTrash({id:item.id}), purge:() => api.purgeTrash({id:item.id}),
  }))
  for (const item of knowledge.items) {
    const key = {spaceId:item.spaceId, pageId:item.pageId}
    entries.push({
      key:'wiki:' + item.spaceId + '/' + item.pageId, name:item.name,
      detail:item.pageId ? ['页面', item.spaceName].filter(Boolean).join(' · ') : '资料空间',
      deletedAt:item.deletedAt, expiresAt:retention === undefined ? undefined : item.deletedAt + retention,
      icon:item.pageId ? FileIcon : StackIcon,
      restore:() => item.pageId ? knowledgeApi.restorePage(key) : knowledgeApi.restoreSpace(key),
      purge:item.canPurge ? () => knowledgeApi.purgeKnowledgeTrash(key) : undefined,
    })
  }
  entries.sort((a, b) => a.deletedAt === b.deletedAt ? a.key.localeCompare(b.key) : a.deletedAt > b.deletedAt ? -1 : 1)
  const busy = files.busy || knowledge.busy || !!restoring
  const hasMore = !!files.cursor || !!knowledge.cursor
  const canClear = entries.some(item => item.purge) || hasMore

  async function refresh() {
    await Promise.all([files.refresh(), knowledge.refresh()])
    refreshKnowledgeDirectory()
  }

  async function restore(item: RecycledEntry) {
    setRestoring(item.key)
    setStatus('')
    try {
      await item.restore()
      await refresh()
      setStatus('已恢复 ' + item.name)
    } catch (reason) {
      if (ConnectError.from(reason).code === Code.AlreadyExists) report(new DisplayError('原位置已有同名项目。请先移动或重命名现有项目。'))
      else report(reason)
    } finally {
      setRestoring('')
    }
  }

  function purge(item: RecycledEntry) {
    if (!item.purge) return
    const remove = item.purge
    setAction({title:'永久删除', description:`永久删除「${item.name}」？此操作无法撤销。`, label:'永久删除', danger:true, run:async () => {
      await remove()
      await refresh()
      setStatus('已永久删除 ' + item.name)
    }})
  }

  function clear() {
    setAction({title:'清空回收站', description:'永久删除个人回收站中的文件，以及你有权永久删除的页面和资料空间？此操作无法撤销。',
      label:'清空回收站', danger:true, run:async () => {
        const results = await Promise.allSettled([api.clearTrash({}), knowledgeApi.clearKnowledgeTrash({})])
        await refresh()
        const failed = results.find(result => result.status === 'rejected')
        if (failed?.status === 'rejected') throw failed.reason
        setStatus('已清空可永久删除的项目')
      }})
  }

  return <section className="library-page library-managed" aria-label="回收站">
    <header className="library-heading"><h1>回收站</h1></header>
    <div className="library-trash-banner">
      {retention !== undefined && <p className="subtle">已删除项目保留 {retentionText(retention)}，到期后自动永久删除。</p>}
      <button type="button" className="chip danger inline" disabled={!canClear || busy} onClick={clear}><TrashIcon />清空回收站</button>
    </div>
    {status && <p className="subtle library-managed-toolbar" role="status">{status}</p>}
    {files.error && <div className="library-trash-error" role="status">个人文件读取失败<button type="button" className="chip" onClick={() => void files.refresh()}>重试</button></div>}
    {knowledge.error && <div className="library-trash-error" role="status">空间和页面读取失败<button type="button" className="chip" onClick={() => void knowledge.refresh()}>重试</button></div>}
    {entries.length ? <ul className="library-managed-list" aria-label="回收站项目">
      {entries.map(item => <li key={item.key} className="library-managed-row">
        <span className="library-file-icon"><item.icon /></span>
        <div className="library-managed-name">
          <strong>{item.name}</strong><small>{item.detail}</small>
          <small>删除于 <time dateTime={dateTime(item.deletedAt)}>{formatAccountTime(item.deletedAt, timezone, shortDateTime)}</time>
            {item.expiresAt !== undefined && <> · 到期于 <time dateTime={dateTime(item.expiresAt)}>{formatAccountTime(item.expiresAt, timezone, shortDateTime)}</time></>}
          </small>
        </div>
        <div className="library-row-actions">
          <TooltipButton type="button" className="icon" label={'恢复 ' + item.name} disabled={busy} onClick={() => void restore(item)}><RotateCcw /></TooltipButton>
          {item.purge && <TooltipButton type="button" className="icon" label={'永久删除 ' + item.name} disabled={busy} onClick={() => purge(item)}><TrashIcon /></TooltipButton>}
        </div>
      </li>)}
    </ul> : files.busy || knowledge.busy ? <Loading failed={false} retry={refresh} /> :
      !files.error && !knowledge.error && <Empty icon={TrashIcon} title="回收站为空" />}
    {hasMore && <button type="button" className="chip library-load" disabled={busy} onClick={() => {
      if (files.cursor) files.more()
      if (knowledge.cursor) knowledge.more()
    }}>{files.busy || knowledge.busy ? '正在加载…' : '加载更多'}</button>}
    {action && <ConfirmAction action={action} close={() => setAction(undefined)} />}
  </section>
}
