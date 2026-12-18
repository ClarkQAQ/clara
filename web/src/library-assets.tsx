import { libraryJSON, nodeLabels, openLibraryFile, type LibraryNode } from './library-nodes'
import { useCallback, useEffect, useLayoutEffect, useRef, useState, type ComponentType } from 'react'
import { Code, ConnectError } from '@connectrpc/connect'
import { Grid2X2, Image, List, ListFilter, RotateCcw, Sparkles } from 'lucide-react'
import { DisplayError, errorMessage } from './errors'
import { api, downloadResource, uploadResource } from './api'
import { formatAccountTime, relativeAccountTime, shortDateTime } from './account-time'
import { Checkbox } from './checkbox'
import { ConfirmAction, Dialog, type ConfirmActionOptions } from './dialog'
import { useErrorReporter } from './error-provider'
import { imageUploadAccept, prepareImageUpload } from './image-upload'
import { knowledgeApi } from './knowledge-api'
import { refreshKnowledgeDirectory, useKnowledgeCursor } from './knowledge-data'
import {
  canEditPack, checkLibraryResponse, downloadPack, listManagedSkills, listStickers, packLabel,
  packRequest, uploadLibraryZip, type ManagedSkill, type PackKind, type ResourcePack, type SkillConflict, type StickerFile,
} from './library-api'
import { LibraryPacks, PackHistory, PackNameDialog } from './library-packs'
import { NodeIcon } from './library-node-icon'
import { LibrarySearch } from './library-search'
import { mergeTrashPages } from './library-trash-pages'
import { ArrowLeftIcon, DownloadIcon, EditIcon, FileIcon, FolderIcon, HistoryIcon, PlusIcon, StackIcon, TrashIcon, UploadIcon, UsersIcon } from './openai-icons'
import { EditDialog, field, PanelStatus, RowActions, usePanel } from './panels'
import { usePreferences } from './preferences'
import { SidebarMenu } from './sidebar-menu'
import { roleLabel, StorageShareDialog } from './storage-members'
import { useStorageWatch } from './storage-sharing-data'
import { TooltipButton } from './tooltip'
import { useScrollContinuation } from './use-scroll-continuation'
import { formatBytes } from './workspace'
import { WorkspaceBreadcrumbs, WorkspacePageHeader, WorkspacePageSearch } from './workspace-page'
import './library-assets.css'

const nameOf = (path: string) => path.split('/').at(-1) || path
const dateTime = (value: bigint | number) => value ? new Date(Number(value)).toISOString() : undefined
const supportedStickerTypes = ['image/png', 'image/jpeg', 'image/gif', 'image/webp']

type StickerBatch = {controller: AbortController; directory: string; uploaded: number; replaced: number; skipped: number; failed: number}
type StickerConflict = {batch: StickerBatch; file: File; path: string; remaining: File[]; revision?: string}
type PackItemsProps = {pack: ResourcePack; version: number}

export function Empty({ icon: Icon, title }: {icon: ComponentType; title: string}) {
  return <div className="library-empty"><Icon /><h2>{title}</h2></div>
}

export function Loading({ failed, retry }: {failed: boolean; retry: () => void}) {
  return failed ? <button type="button" className="chip library-load" onClick={retry}>重新加载</button> :
    <p className="subtle library-load" role="status">正在加载…</p>
}

function useLibraryZip(entryId: string, done: (replaced: boolean) => void) {
  const report = useErrorReporter()
  const [working, setWorking] = useState(false)
  const [conflict, setConflict] = useState<{file: File; value: SkillConflict}>()
  const active = useRef<AbortController>(undefined)
  useEffect(() => () => active.current?.abort(), [])

  async function upload(file: File, revision?: string) {
    if (active.current) return
    const controller = new AbortController()
    active.current = controller
    setWorking(true)
    try {
      const value = await uploadLibraryZip(entryId, file, revision, controller.signal)
      if (controller.signal.aborted) return
      if (value) setConflict({file, value})
      else {
        setConflict(undefined)
        done(!!revision)
      }
    } catch (reason) {
      if (!controller.signal.aborted) report(reason)
    } finally {
      active.current = undefined
      if (!controller.signal.aborted) setWorking(false)
    }
  }

  return {working, conflict, upload, dismiss:() => setConflict(undefined)}
}

function ZipConflictDialog({kind, zip}: {kind: PackKind; zip: ReturnType<typeof useLibraryZip>}) {
  if (!zip.conflict) return null
  const {file, value} = zip.conflict
  const label = kind === 'skill_pack' ? '技能' : '贴纸'
  const conflicts = value.conflicts.length > 0
  return <Dialog title={conflicts ? '覆盖同名' + label : '列表已更新'} close={zip.dismiss} closeDisabled={zip.working}>
    <div className="dialog-confirmation-content">
      {conflicts ? <>
        <p>以下内容已存在。覆盖后将使用 ZIP 中的版本，旧版本无法恢复。</p>
        <ul className="library-conflicts">{value.conflicts.map(id => <li key={id}>{id}</li>)}</ul>
      </> : <p>内容已在其他位置更新。确认后将继续导入。</p>}
      <div className="dialog-actions">
        <button type="button" className="chip" disabled={zip.working} onClick={zip.dismiss}>取消</button>
        <button type="button" className="primary" disabled={zip.working} onClick={() => void zip.upload(file, value.revision)}>
          {zip.working ? '处理中…' : conflicts ? '覆盖' + label : '继续导入'}
        </button>
      </div>
    </div>
  </Dialog>
}

function SkillsItems({pack, version}: PackItemsProps) {
  const {timezone} = usePreferences()
  const report = useErrorReporter()
  const [skills, setSkills] = useState<ManagedSkill[]>()
  const [selected, setSelected] = useState<string[]>([])
  const [term, setTerm] = useState('')
  const [loadFailed, setLoadFailed] = useState(false)
  const [attempt, setAttempt] = useState(0)
  const [exporting, setExporting] = useState(false)
  const [action, setAction] = useState<ConfirmActionOptions>()
  const [status, setStatus] = useState('')
  const uploadInput = useRef<HTMLInputElement>(null)
  const entryId = pack.entryId
  const writable = canEditPack(pack)
  const zip = useLibraryZip(entryId, replaced => {
    setStatus(replaced ? '技能已覆盖' : '技能已上传')
    refresh()
  })

  function refresh() {
    setLoadFailed(false)
    setAttempt(value => value + 1)
  }

  useEffect(() => {
    const controller = new AbortController()
    const {signal} = controller
    void listManagedSkills(entryId, signal).then(items => {
      if (signal.aborted) return
      setSkills(items)
      setLoadFailed(false)
      setSelected(ids => ids.filter(id => items.some(item => item.id === id)))
    }).catch(reason => {
      if (!signal.aborted) {
        setLoadFailed(true)
        report(reason)
      }
    })
    return () => controller.abort()
  }, [attempt, entryId, report, version])

  async function exportSkills(ids: string[]) {
    setExporting(true)
    try { await downloadPack(pack, ids) }
    catch (reason) { report(reason) }
    finally { setExporting(false) }
  }

  function remove(skill: ManagedSkill) {
    setAction({title:'永久删除技能', description:`永久删除技能「${skill.name || skill.id}」？此操作无法撤销。`, label:'永久删除', danger:true, run:async () => {
      checkLibraryResponse(await packRequest(entryId, 'items', {path:'/' + skill.id, recursive:'1'}, {method:'DELETE'}))
      setSkills(items => items?.filter(item => item.id !== skill.id))
      setSelected(items => items.filter(id => id !== skill.id))
      setStatus('技能已删除')
      refresh()
    }})
  }

  const query = term.trim().toLocaleLowerCase()
  const shown = query ? skills?.filter(skill => [skill.id, skill.name, skill.title, skill.description, ...(skill.tags ?? [])]
    .some(value => value?.toLocaleLowerCase().includes(query))) : skills
  return <>
    <div className="library-managed-toolbar">
      <div className="library-actions library-managed-actions">
        <LibrarySearch label="搜索技能" value={term} change={setTerm} />
        {writable && <button type="button" className="primary inline" disabled={zip.working} onClick={() => uploadInput.current?.click()}><UploadIcon />导入 ZIP</button>}
      </div>
    </div>
    {writable && <p className="subtle library-summary">ZIP 须包含 <code>SKILL.md</code>。</p>}
    {writable && <input type="file" hidden ref={uploadInput} aria-label="技能 ZIP" accept=".zip,application/zip" onChange={event => {
      const file = event.target.files?.[0]
      event.target.value = ''
      if (file) {
        setStatus('')
        void zip.upload(file)
      }
    }} />}
    <div className="library-managed-toolbar">
      <span className="subtle" role="status">{status || (selected.length ? `已选择 ${selected.length} 项` : '')}</span>
      <div className="library-actions">
        <button type="button" className="chip" disabled={!selected.length || exporting} onClick={() => void exportSkills(selected)}><DownloadIcon />下载所选 ZIP</button>
      </div>
    </div>
    {!skills || loadFailed ? <Loading failed={loadFailed} retry={refresh} /> : !shown?.length ?
      <Empty icon={Sparkles} title={query ? '没有匹配的技能' : '暂无技能'} /> :
      <ul className="library-managed-list" aria-label="包内技能">
        {shown.map(skill => <li className="library-managed-row" key={skill.id}>
          <Checkbox aria-label={'选择技能 ' + skill.id} checked={selected.includes(skill.id)} onChange={event => {
            const checked = event.target.checked
            setSelected(ids => checked ? [...ids, skill.id] : ids.filter(id => id !== skill.id))
            setStatus('')
          }} />
          <span className="library-file-icon"><Sparkles /></span>
          <div className="library-managed-name">
            <button className="plain" onClick={()=>void libraryJSON<LibraryNode>('entry',{packId:pack.entryId,relativePath:skill.id}).then(n=>openLibraryFile(n.id)).catch(report)}>{skill.name || skill.id}</button>
            {skill.id !== skill.name && <small>{skill.id}</small>}
            {skill.description && <small>{skill.description}</small>}
            {!skill.valid && <small>缺少有效的 SKILL.md</small>}
            <small><time dateTime={dateTime(skill.modifiedAt)}>{formatAccountTime(skill.modifiedAt, timezone, shortDateTime)}</time></small>
          </div>
          <div className="library-row-actions">
            <TooltipButton type="button" className="icon" label={'下载技能 ' + skill.id} disabled={exporting} onClick={() => void exportSkills([skill.id])}><DownloadIcon /></TooltipButton>
            {writable && <TooltipButton type="button" className="icon" label={'删除技能 ' + skill.id} onClick={() => remove(skill)}><TrashIcon /></TooltipButton>}
          </div>
        </li>)}
      </ul>}
    {writable && <ZipConflictDialog kind="skill_pack" zip={zip} />}
    {writable && action && <ConfirmAction action={action} close={() => setAction(undefined)} />}
  </>
}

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

function StickersItems({pack, version}: PackItemsProps) {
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

export function LibraryPackDetails({pack, close, standalone = false}: {pack: ResourcePack; close: (deleted?: boolean) => void; standalone?: boolean}) {
  const report = useErrorReporter()
  const entryId = pack.entryId
  const [version, setVersion] = useState(0)
  const [modal, setModal] = useState<'rename' | 'share' | 'history' | 'delete'>()
  const [exporting, setExporting] = useState(false)
  const back = useRef<HTMLButtonElement>(null)
  const heading = useRef<HTMLHeadingElement>(null)
  useLayoutEffect(() => (standalone ? heading.current : back.current)?.focus(), [standalone])
  const metadata = usePanel(async signal => {
    const response = checkLibraryResponse(await packRequest(entryId, '', undefined, {signal}))
    return await response.json() as ResourcePack
  }, entryId)
  const refresh = metadata.refresh
  const changed = useCallback(async (quiet: boolean) => {
    setVersion(value => value + 1)
    await refresh(quiet)
  }, [refresh])
  useStorageWatch(entryId, changed)
  const current = metadata.data ?? pack
  const owner = current.role === 'owner'
  const label = packLabel[current.kind]
  const Items = current.kind === 'skill_pack' ? SkillsItems : StickersItems
  const access = !owner && [current.ownerName, roleLabel[current.role]].filter(Boolean).join(' · ')

  async function exportPack() {
    setExporting(true)
    try { await downloadPack(current) }
    catch (reason) { report(reason) }
    finally { setExporting(false) }
  }

  const actions = metadata.data && !metadata.error && <div className="library-actions library-pack-actions">
    <TooltipButton type="button" className="icon" label="下载包 ZIP" disabled={exporting} onClick={() => void exportPack()}><DownloadIcon /></TooltipButton>
    <TooltipButton type="button" className="icon" label="变更历史" onClick={() => setModal('history')}><HistoryIcon /></TooltipButton>
    {owner && <>
      <TooltipButton type="button" className="icon" label={'分享' + label} onClick={() => setModal('share')}><UsersIcon /></TooltipButton>
      <RowActions label={label + '操作'} items={[
        {id:'rename', label:'重命名', icon:<EditIcon />, action:() => setModal('rename')},
        {id:'delete', label:'永久删除', icon:<TrashIcon />, danger:true, action:() => setModal('delete')},
      ]} />
    </>}
  </div>
  return <>
    {standalone ? <>
      <WorkspacePageHeader heading={<h1 ref={heading} tabIndex={-1}>{current.name}</h1>} actions={actions} />
      {access && <p className="subtle library-shared-description">{access}</p>}
    </> : <div className="library-managed-toolbar library-pack-toolbar">
      <TooltipButton ref={back} type="button" className="icon" label={'返回' + label + '列表'} onClick={() => close()}><ArrowLeftIcon /></TooltipButton>
      <div className="library-managed-name"><strong>{current.name}</strong>{access && <small>{access}</small>}</div>
      {actions}
    </div>}
    {metadata.data && !metadata.error ? <Items key={entryId + ':' + current.role} pack={current} version={version} /> :
      <PanelStatus {...metadata} refresh={() => void changed(false)} />}
    {!metadata.error && modal === 'history' && <PackHistory entryId={entryId} version={version} close={() => setModal(undefined)} />}
    {!metadata.error && owner && modal === 'share' && <StorageShareDialog target={current} close={() => setModal(undefined)} />}
    {!metadata.error && owner && modal === 'rename' && <PackNameDialog kind={current.kind} pack={current} close={() => setModal(undefined)} saved={() => void changed(true)} />}
    {!metadata.error && owner && modal === 'delete' && <ConfirmAction close={() => setModal(undefined)} action={{
      title:'永久删除' + label, label:'永久删除', danger:true,
      description:`永久删除「${current.name}」及包内所有内容？共享成员将失去访问权限。`,
      run:async () => {
        checkLibraryResponse(await packRequest(entryId, '', undefined, {method:'DELETE'}))
        close(true)
      },
    }} />}
  </>
}

function ResourceLibrary({kind}: {kind: PackKind}) {
  return <LibraryPacks kind={kind} detail={(pack, close) =>
    <LibraryPackDetails key={pack.entryId + ':' + pack.role} pack={pack} close={close} />} />
}

export function SkillsPage() { return <ResourceLibrary kind="skill_pack" /> }

export function StickersPage() { return <ResourceLibrary kind="sticker_pack" /> }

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
  kind: string
  detail: string
  deletedAt: bigint
  expiresAt?: bigint
  restore: () => Promise<unknown>
  purge?: () => Promise<unknown>
}

const trashFilters = {all: '全部', files: '文件', knowledge: '页面和资料空间'} as const
type TrashFilter = keyof typeof trashFilters

export function TrashPage({returnToLibrary}: {returnToLibrary: () => void}) {
  const {timezone} = usePreferences()
  const report = useErrorReporter()
  const viewport = useRef<HTMLElement>(null)
  const [retention, setRetention] = useState<bigint>()
  const [action, setAction] = useState<ConfirmActionOptions>()
  const [restoring, setRestoring] = useState('')
  const [status, setStatus] = useState('')
  const [search, setSearch] = useState('')
  const [filter, setFilter] = useState<TrashFilter>('all')
  const [filterAnchor, setFilterAnchor] = useState<HTMLButtonElement>()
  const [layout, setLayout] = useState<'list' | 'grid'>('list')
  const query = search.trim()
  const files = useKnowledgeCursor<RecycledEntry>(query, async (pageToken, signal) => {
    const result = await api.listTrash({pageToken, query}, {signal})
    if (!signal.aborted) setRetention(result.retentionMillis)
    return {
      items: result.items.map(item => ({
        key: 'file:' + item.id,
        name: nameOf(item.path),
        kind: item.libraryKind || (item.directory ? 'folder' : 'file'),
        detail: (item.conversationFile ? '/对话/' + nameOf(item.path) : item.path) + ' · ' + formatBytes(item.size),
        deletedAt: item.deletedAt,
        expiresAt: item.expiresAt,
        restore: () => api.restoreTrash({id: item.id}),
        purge: () => api.purgeTrash({id: item.id}),
      })),
      cursor: result.nextPageToken,
    }
  }, query ? 200 : 0)
  const knowledge = useKnowledgeCursor<RecycledEntry>(query, async (cursor, signal) => {
    const result = await knowledgeApi.listKnowledgeTrash({cursor, query}, {signal})
    return {
      items: result.items.map(item => {
        const key = {spaceId: item.spaceId, pageId: item.pageId}
        return {
          key: 'wiki:' + item.spaceId + '/' + item.pageId,
          name: item.name,
          kind: item.pageId ? 'page' : 'space',
          detail: item.spaceName,
          deletedAt: item.deletedAt,
          restore: () => item.pageId ? knowledgeApi.restorePage(key) : knowledgeApi.restoreSpace(key),
          purge: item.canPurge ? () => knowledgeApi.purgeKnowledgeTrash(key) : undefined,
        }
      }),
      cursor: result.nextCursor,
    }
  }, query ? 200 : 0)

  const showFiles = filter !== 'knowledge'
  const showKnowledge = filter !== 'files'
  const moreToRead = (source: typeof files) => !!(source.cursor || !source.items.length && (source.busy || source.error))
  const {items: entries, next} = mergeTrashPages(
    showFiles ? {items: files.items, hasMore: moreToRead(files)} : undefined,
    showKnowledge ? {items: knowledge.items, hasMore: moreToRead(knowledge)} : undefined,
  )
  const nextSource = next === 'files' ? files : next === 'knowledge' ? knowledge : undefined
  const hasError = (showFiles && !!files.error) || (showKnowledge && !!knowledge.error)
  const loading = (showFiles && files.busy) || (showKnowledge && knowledge.busy)
  const canLoadMore = !!(nextSource?.cursor && !nextSource.busy && !nextSource.error && !restoring)
  const continuation = useScrollContinuation(canLoadMore, () => nextSource?.more())
  const canClear = !!(query || files.items.length || knowledge.items.some(item => item.purge) || knowledge.cursor)

  useLayoutEffect(() => {
    if (viewport.current) viewport.current.scrollTop = 0
  }, [query, filter])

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
        setStatus('')
        const [fileResult, knowledgeResult] = await Promise.allSettled([api.clearTrash({}), knowledgeApi.clearKnowledgeTrash({})])
        await refresh()
        if (fileResult.status === 'rejected') {
          if (knowledgeResult.status === 'fulfilled') throw new DisplayError('已清空可永久删除的页面和资料空间。个人文件清空失败。' + errorMessage(fileResult.reason))
          throw fileResult.reason
        }
        if (knowledgeResult.status === 'rejected') {
          throw new DisplayError('已清空个人文件。页面和资料空间清空失败。' + errorMessage(knowledgeResult.reason))
        }
        setStatus('已清空可永久删除的项目')
      }})
  }

  return <section className="library-page library-managed library-trash workspace-page" aria-label="回收站" ref={viewport}>
    <WorkspaceBreadcrumbs items={[
      {id:'root', label:'资料空间', renderLink:label => <button type="button" onClick={returnToLibrary}>{label}</button>},
      {id:'trash', label:'回收站'},
    ]} />
    <WorkspacePageHeader heading={<h1>回收站</h1>} actions={<>
      <WorkspacePageSearch aria-label="搜索回收站" value={search} disabled={!!restoring} onChange={event => setSearch(event.target.value)} />
      <button type="button" className="chip danger library-trash-clear" disabled={!canClear || !!restoring} onClick={clear}>清空回收站</button>
    </>} />
    <div className="node-controls library-trash-toolbar">
      {retention !== undefined && <p>已删除项目保留 {retentionText(retention)}，到期后永久删除。</p>}
      <div className="node-view-tools">
        <TooltipButton className="icon" label="筛选回收站" aria-haspopup="menu" aria-expanded={!!filterAnchor}
          data-filtered={filter !== 'all' || undefined} onClick={event => setFilterAnchor(filterAnchor ? undefined : event.currentTarget)}><ListFilter /></TooltipButton>
        <div className="node-layout-switch" role="group" aria-label="显示方式">
          <TooltipButton className="icon" label="网格视图" aria-pressed={layout === 'grid'} onClick={() => setLayout('grid')}><Grid2X2 /></TooltipButton>
          <TooltipButton className="icon" label="列表视图" aria-pressed={layout === 'list'} onClick={() => setLayout('list')}><List /></TooltipButton>
        </div>
      </div>
    </div>
    {filterAnchor && <SidebarMenu label="筛选回收站" anchor={filterAnchor} align="end" close={() => setFilterAnchor(undefined)}
      items={(Object.keys(trashFilters) as TrashFilter[]).map(id => ({id, label: trashFilters[id], checked: id === filter,
        action: () => { setFilter(id); setFilterAnchor(undefined) }}))} />}
    {status && <p className="subtle library-managed-toolbar" role="status">{status}</p>}
    {(showFiles || retention === undefined) && files.error && !files.cursor && <div className="library-trash-error" role="status">
      {showFiles ? '个人文件读取失败' : '保留期限读取失败'}
      <button type="button" className="chip" onClick={() => void files.refresh()}>重试</button></div>}
    {showKnowledge && knowledge.error && !knowledge.cursor && <div className="library-trash-error" role="status">空间和页面读取失败
      <button type="button" className="chip" onClick={() => void knowledge.refresh()}>重试</button></div>}
    {entries.length > 0 && <ul className="library-managed-list library-trash-entries" data-layout={layout} aria-label="回收站项目">
      {entries.map(item => {
        const expiry = item.expiresAt ?? (retention === undefined ? undefined : item.deletedAt + retention)
        const deletedAt = formatAccountTime(item.deletedAt, timezone, shortDateTime)
        return <li key={item.key} className="library-managed-row" data-kind={item.kind}>
          <span className="node-thumbnail"><NodeIcon kind={item.kind} /></span>
          <div className="library-managed-name">
            <span title={item.detail || undefined}>{item.name}</span>
            <small>{item.kind === 'space' ? '资料空间' : nodeLabels[item.kind] || '文件'} · <time dateTime={dateTime(item.deletedAt)}
              title={expiry === undefined ? deletedAt : `${deletedAt} · 到期于 ${formatAccountTime(expiry, timezone, shortDateTime)}`}>{relativeAccountTime(Number(item.deletedAt))}删除</time></small>
          </div>
          <div className="library-row-actions">
            <TooltipButton type="button" className="icon" label={'恢复 ' + item.name} disabled={!!restoring} onClick={() => void restore(item)}><RotateCcw /></TooltipButton>
            {item.purge && <TooltipButton type="button" className="icon danger" label={'永久删除 ' + item.name} disabled={!!restoring} onClick={() => purge(item)}><TrashIcon /></TooltipButton>}
          </div>
        </li>
      })}
    </ul>}
    {!entries.length && loading && <div role="status" aria-label="正在读取回收站" className="library-trash-placeholder" data-layout={layout}>
      {[0, 1, 2, 3].map(row => <div key={row} aria-hidden="true"><span /><span /></div>)}
    </div>}
    {!entries.length && !loading && !hasError && <Empty icon={TrashIcon} title={query || filter !== 'all' ? '没有匹配的项目' : '回收站为空'} />}
    {nextSource?.cursor && <div className="library-trash-continuation" ref={continuation}>
      {nextSource.error ? <div className="library-trash-error" role="status">
        {next === 'files' ? '个人文件读取失败' : '空间和页面读取失败'}
        <button type="button" className="chip" onClick={() => nextSource.more()}>重试</button>
      </div> : nextSource.busy ? <p className="subtle" role="status">正在加载…</p> :
        <button type="button" className="chip" disabled={!canLoadMore} onClick={() => nextSource.more()}>加载更多</button>}
    </div>}
    {action && <ConfirmAction action={action} close={() => setAction(undefined)} />}
  </section>
}
