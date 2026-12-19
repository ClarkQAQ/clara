import { nameOf } from './asset-format'
import { useLibraryZip, ZipConflictDialog } from './pack-import'
import { Empty, Loading } from './asset-list-state'
import { libraryJSON, openLibraryFile, type LibraryNode } from '../library-nodes'
import { useEffect, useRef, useState } from 'react'
import { Image } from 'lucide-react'
import { DisplayError, errorMessage } from '../../../shared/errors/errors'
import { downloadResource, uploadResource } from '../../../shared/api/transfers'
import { ConfirmAction, Dialog, type ConfirmActionOptions } from '../../../shared/ui/dialog'
import { useErrorReporter } from '../../../shared/errors/error-provider'
import { imageUploadAccept, prepareImageUpload } from '../uploads/image-upload'
import {
  canEditPack, checkLibraryResponse, listStickers, packRequest, type ResourcePack, type StickerFile,
} from '../library-api'
import {
  ArrowLeftIcon, DownloadIcon, EditIcon, FileIcon, FolderIcon, PlusIcon, TrashIcon, UploadIcon,
} from '../../../shared/ui/openai-icons'
import { EditDialog } from '../../../shared/ui/forms/edit-dialog'
import { field } from '../../../shared/ui/forms/form-data'
import { TooltipButton } from '../../../shared/ui/tooltip'
import { formatBytes } from '../../../shared/lib/format-bytes'

const supportedStickerTypes = ['image/png', 'image/jpeg', 'image/gif', 'image/webp']

type StickerBatch = {controller: AbortController; directory: string; uploaded: number; replaced: number; skipped: number; failed: number}
type StickerConflict = {batch: StickerBatch; file: File; path: string; remaining: File[]; revision?: string}
function StickerPreview({file, entryId, close}: {file: StickerFile; entryId: string; close: () => void}) {
  const report = useErrorReporter()
  const done=useRef(close)
  done.current=close
  useEffect(()=>{
    const controller=new AbortController()
    void libraryJSON<LibraryNode>('entry',{packId:entryId,relativePath:file.path},{signal:controller.signal}).then(n=>{
      if(!controller.signal.aborted){done.current();openLibraryFile(n.id)}
    }).catch(e=>{if(!controller.signal.aborted){done.current();report(e)}})
    return ()=>controller.abort()
  },[entryId,file.path,report])
  return null
}

async function downloadSticker(path: string, entryId: string) {
  await downloadResource({kind:'pack_sticker', entryId, path, name:nameOf(path)})
}

export function StickerItems({pack, version}: {pack: ResourcePack; version: number}) {
  const report = useErrorReporter()
  const entryId = pack.entryId
  const writable = canEditPack(pack)
  const [directory, setDirectory] = useState('/')
  const [files, setFiles] = useState<StickerFile[]>()
  const [loadFailed, setLoadFailed] = useState(false)
  const [attempt, setAttempt] = useState(0)
  const [busy, setBusy] = useState(false)
  const [rename, setRename] = useState<StickerFile>()
  const [newFolder, setNewFolder] = useState(false)
  const [preview, setPreview] = useState<StickerFile>()
  const [action, setAction] = useState<ConfirmActionOptions>()
  const [status, setStatus] = useState('')
  const [uploading, setUploading] = useState(false)
  const [conflict, setConflict] = useState<StickerConflict>()
  const uploadInput = useRef<HTMLInputElement>(null)
  const zipInput = useRef<HTMLInputElement>(null)
  const currentBatch = useRef<StickerBatch>(undefined)
  const zip = useLibraryZip(entryId, () => {
    setStatus('已导入 ZIP')
    refresh()
  })

  useEffect(() => () => currentBatch.current?.controller.abort(), [])

  function refresh() {
    setLoadFailed(false)
    setAttempt(value => value + 1)
  }

  useEffect(() => {
    const controller = new AbortController()
    const {signal} = controller
    void listStickers(entryId, directory, signal).then(items => {
      if (signal.aborted) return
      setFiles(items)
      setLoadFailed(false)
    }).catch(reason => {
      if (!signal.aborted) {
        setLoadFailed(true)
        report(reason)
      }
    })
    return () => controller.abort()
  }, [directory, attempt, entryId, report, version])

  function navigate(path: string) {
    setFiles(undefined)
    setLoadFailed(false)
    setStatus('')
    setDirectory(path)
  }

  async function uploadFiles(batch: StickerBatch, files: File[]) {
    const {signal} = batch.controller
    for (const [index, original] of files.entries()) {
      if (signal.aborted) return
      try {
        const file = await prepareImageUpload(original, 'sticker', signal, true)
        signal.throwIfAborted()
        const path = batch.directory.replace(/\/$/, '') + '/' + file.name.replaceAll('\\', '_')
        const response = await uploadResource({kind:'pack_sticker', entryId, path}, file, {signal})
        if (signal.aborted) return
        if (response.status === 409) {
          if (batch.uploaded || batch.replaced) refresh()
          const revision = await stickerRevision(entryId, path, signal)
          if (!signal.aborted) setConflict({batch, file, path, remaining:files.slice(index + 1), revision})
          return
        }
        await checkLibraryResponse(response)
        batch.uploaded++
      } catch (reason) {
        if (signal.aborted) return
        batch.failed++
        report(new DisplayError(`无法上传「${original.name}」：${errorMessage(reason) || '请重试'}`))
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
    if (!writable || !files.length || currentBatch.current) return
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
      const {signal} = batch.controller
      setBusy(true)
      try {
        const response = await uploadResource({kind:'pack_sticker', entryId, path}, file, {overwrite:true, revision:value.revision, signal})
        if (response.status === 409 || response.status === 412) {
          const revision = await stickerRevision(entryId, path, signal)
          setConflict({...value, revision})
          report(new DisplayError('贴纸已更新，请确认后重试'))
          return
        }
        checkLibraryResponse(response)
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

  async function editFolder(name: string, file?: StickerFile) {
    if (!name || name.includes('/') || name.includes('\\') || name === '.' || name === '..') {
      throw new DisplayError('请输入有效的名称')
    }
    if (file && name === nameOf(file.path)) return
    if (file) {
      const query = {path:file.path, to:file.path.slice(0, file.path.lastIndexOf('/') + 1) + name}
      checkLibraryResponse(await packRequest(entryId, 'items', query, {method:'POST'}))
    } else {
      const path = directory.replace(/\/$/, '') + '/' + name
      checkLibraryResponse(await packRequest(entryId, 'items', {path}, {method:'POST'}))
    }
    setStatus(file ? '名称已更新' : '文件夹已创建')
    refresh()
  }

  function remove(file: StickerFile) {
    const name = nameOf(file.path)
    const target = file.directory ? `文件夹「${name}」及其中的贴纸` : `贴纸「${name}」`
    setAction({title:'永久删除贴纸', description:`永久删除${target}？此操作无法撤销。`, label:'永久删除', danger:true, run:async () => {
      const query = {path:file.path, recursive:file.directory ? '1' : '0'}
      checkLibraryResponse(await packRequest(entryId, 'items', query, {method:'DELETE'}))
      setFiles(items => items?.filter(item => item.path !== file.path))
      setStatus('已删除 ' + name)
      refresh()
    }})
  }

  const writing = busy || uploading || zip.working
  return <>
    {writable && <div className="library-managed-toolbar library-pack-actions">
      <button type="button" className="primary inline" disabled={writing} onClick={() => uploadInput.current?.click()}><UploadIcon />上传贴纸</button>
      <button type="button" className="chip" disabled={writing} onClick={() => zipInput.current?.click()}><UploadIcon />导入 ZIP</button>
      <button type="button" className="chip" disabled={writing} onClick={() => setNewFolder(true)}><PlusIcon />新建文件夹</button>
    </div>}
    {writable && <input type="file" hidden multiple ref={uploadInput} aria-label="贴纸文件" accept={imageUploadAccept} onChange={event => {
      const files = Array.from(event.target.files ?? [])
      event.target.value = ''
      startUpload(files)
    }} />}
    {writable && <input type="file" hidden ref={zipInput} aria-label="贴纸 ZIP" accept=".zip,application/zip" onChange={event => {
      const file = event.target.files?.[0]
      event.target.value = ''
      if (file) void zip.upload(file)
    }} />}
    {(directory !== '/' || status) && <div className="library-managed-toolbar">
      {directory !== '/' && <div className="inline">
        <TooltipButton className="icon" label="上一级" disabled={uploading} onClick={() => navigate(directory.slice(0, directory.lastIndexOf('/')) || '/')}><ArrowLeftIcon /></TooltipButton>
        <code>{directory}</code>
      </div>}
      {status && <span className="subtle" role="status">{status}</span>}
    </div>}
    {!files || loadFailed ? <Loading failed={loadFailed} retry={refresh} /> : !files.length ?
      <Empty icon={Image} title="暂无贴纸" /> :
      <ul className="library-managed-list" aria-label="贴纸列表">
        {files.map(file => {
          const name = nameOf(file.path)
          const canPreview = supportedStickerTypes.includes(file.mime)
          return <li key={file.path} className="library-managed-row">
            <button type="button" className="library-open" disabled={uploading && file.directory} onClick={event => {
              if (file.directory) {
                navigate(file.path)
                return
              }
              event.currentTarget.focus({preventScroll: true})
              setPreview(file)
            }}>
              <span className="library-file-icon">{file.directory ? <FolderIcon /> : canPreview ? <Image /> : <FileIcon />}</span>
              <span><strong>{name}</strong>{!file.directory && <small>{formatBytes(BigInt(file.size || 0))}</small>}</span>
            </button>
            <div className="library-row-actions">
              {!file.directory && <TooltipButton type="button" className="icon" label={'下载贴纸 ' + name} onClick={() => void downloadSticker(file.path, entryId).catch(report)}><DownloadIcon /></TooltipButton>}
              {writable && <>
                <TooltipButton type="button" className="icon" label={'重命名 ' + name} disabled={writing} onClick={() => setRename(file)}><EditIcon /></TooltipButton>
                <TooltipButton type="button" className="icon" label={'删除贴纸 ' + name} disabled={writing} onClick={() => remove(file)}><TrashIcon /></TooltipButton>
              </>}
            </div>
          </li>
        })}
      </ul>}
    {preview && <StickerPreview file={preview} entryId={entryId} close={() => setPreview(undefined)} />}
    {writable && conflict && <Dialog title="覆盖同名贴纸" closeDisabled={busy} close={() => void resolveConflict(conflict, false)}>
      <div className="dialog-confirmation-content">
        <p>贴纸「{conflict.file.name}」已存在。覆盖后将使用上传的文件，旧版本无法恢复。</p>
        <div className="dialog-actions">
          <button type="button" className="chip" disabled={busy} onClick={() => void resolveConflict(conflict, false)}>跳过此贴纸</button>
          <button type="button" className="primary" disabled={busy} onClick={() => void resolveConflict(conflict, true)}>{busy ? '正在覆盖…' : '覆盖贴纸'}</button>
        </div>
      </div>
    </Dialog>}
    {writable && <ZipConflictDialog kind="sticker_pack" zip={zip} />}
    {writable && (rename || newFolder) && <EditDialog title={rename ? '重命名' : '新建文件夹'} submit={rename ? '保存' : '创建'}
      close={() => {setRename(undefined);setNewFolder(false)}} save={data => editFolder(field(data, 'name'), rename)}>
      <label>名称<input name="name" defaultValue={rename && nameOf(rename.path)} required autoFocus /></label>
    </EditDialog>}
    {writable && action && <ConfirmAction action={action} close={() => setAction(undefined)} />}
  </>
}

async function stickerRevision(entryId: string, path: string, signal: AbortSignal) {
  const response = checkLibraryResponse(await packRequest(entryId, 'file', {path}, {method:'HEAD', signal}))
  const revision = response.headers.get('ETag')
  if (!revision) throw new DisplayError('无法读取贴纸版本')
  return revision
}
