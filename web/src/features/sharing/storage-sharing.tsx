import { sharedFileURL, ReplaceSharedFile, SharedFileActions } from './shared-file-actions'
import { libraryJSON, openLibraryFile, unknownLibraryOwner, type LibraryNode } from '../library/library-nodes'
import { useEffect, useRef, useState, type ReactNode } from 'react'
import { Unlink2 } from 'lucide-react'
import { authorizedUploadRequest } from '../../shared/api/requests'
import { useErrorReporter } from '../../shared/errors/error-provider'
import { checkLibraryResponse, isPackKind, packLabel } from '../library/library-api'
import { LibraryPackDetails } from '../library/assets/library-assets'
import { RemoveLibraryShareDialog } from '../library/library-share'
import { FileIcon, FolderIcon, UploadIcon, UsersIcon } from '../../shared/ui/openai-icons'
import { PanelStatus, usePanel } from '../../shared/ui/forms/panels'
import type { StorageShare } from '../../rpc/cloud/v1/account_storage_pb'
import { roleLabel, storageKindIcon } from './share-target'
import { refreshSharedFiles, storageApi, useStorageWatch } from './storage-sharing-data'
import { TooltipButton } from '../../shared/ui/tooltip'
import { useStartUpload, useUploadBusy } from '../library/uploads/upload-tasks'
import { WorkspaceBreadcrumbs, WorkspacePageHeader } from '../../shared/ui/workspace-page'

function shareDetails(entry: StorageShare) {
  const ownerName = entry.ownerName || (isPackKind(entry.kind) ? '' : unknownLibraryOwner)
  return [isPackKind(entry.kind) && packLabel[entry.kind],ownerName,roleLabel[entry.role]].filter(Boolean).join(' · ')
}

type SharedCrumb = {id:string; label:string; open?:() => void}
type SharedNavigation = {returnToLibrary:() => void; returnToShared:() => void}

function SharedBreadcrumbs({returnToLibrary, returnToShared, trail = []}: SharedNavigation & {trail?:SharedCrumb[]}) {
  return <WorkspaceBreadcrumbs items={[
    {id:'library', label:'资料空间', open:returnToLibrary},
    {id:'shared', label:'与我共享', open:returnToShared},
    ...trail,
  ].map(({id, label, open}) => ({
    id, label, renderLink:open ? (text:ReactNode) => <button type="button" onClick={open}>{text}</button> : undefined,
  }))} />
}

function SharedFolderContents({entry, path, open, returnToLibrary, returnToShared}: SharedNavigation & {
  entry: StorageShare; path: string; open: (path: string) => void
}) {
  const report = useErrorReporter()
  const files = usePanel(signal => storageApi.listSharedStorageChildren({entryId:entry.entryId,path},{signal}))
  useStorageWatch(entry.entryId,files.refresh)
  const input = useRef<HTMLInputElement>(null)
  const uploadKey = `shared-folder:${entry.entryId}:${path}`
  const startUpload = useStartUpload()
  const working = useUploadBusy(uploadKey)
  const writable = entry.role === 'editor'
  const directories = path.split('/').filter(Boolean)
  const title = directories.at(-1) || entry.name

  function upload(file: File) {
    const name = file.name.replaceAll('\\','_')
    const url = sharedFileURL(entry.entryId, path.replace(/\/$/,'') + '/' + name)
    startUpload({file, key:uploadKey,
      run: async ({file, signal, onProgress}) => {
        const response = await authorizedUploadRequest(url, {method:'PUT', body:file, signal}, onProgress)
        checkLibraryResponse(response, '无法上传共享文件')
      },
      onSuccess: () => refreshSharedFiles(entry.entryId),
    })
  }

  return <>
    <SharedBreadcrumbs returnToLibrary={returnToLibrary} returnToShared={returnToShared} trail={[
      {id:entry.entryId, label:entry.name, open:() => open('/')},
      ...directories.map((label, index) => {
        const id = '/' + directories.slice(0, index + 1).join('/')
        return {id, label, open:() => open(id)}
      }),
    ]} />
    <WorkspacePageHeader heading={<h1>{title}</h1>} actions={writable ? <>
      <button type="button" className="chip" disabled={working} onClick={() => input.current?.click()}><UploadIcon />上传文件</button>
      <input ref={input} hidden type="file" aria-label="上传共享文件" onChange={event => {
        const file = event.target.files?.[0]
        event.target.value = ''
        if (file) upload(file)
      }} />
    </> : undefined} />
    <p className="subtle library-shared-description">{shareDetails(entry)}</p>
    <PanelStatus {...files} refresh={() => void files.refresh()} />
    {!files.busy && !files.error && !files.data?.entries.length && <p className="subtle">此文件夹为空</p>}
    {!files.error && <ul className="library-managed-list" aria-label="共享文件夹内容">{files.data?.entries.map(file => <li className="library-managed-row" key={file.path}>
      <button type="button" className="library-open" onClick={() => {
        if (file.directory) open(file.path)
        else void libraryJSON<LibraryNode>('entry',{shareId:entry.entryId,relativePath:file.path}).then(n=>openLibraryFile(n.id)).catch(report)
      }}><span className="library-file-icon">{file.directory ? <FolderIcon /> : <FileIcon />}</span>{file.name}</button>
      {writable && !file.directory && <div className="library-row-actions">
        <ReplaceSharedFile entryId={entry.entryId} path={file.path} name={file.name} />
      </div>}
    </li>)}</ul>}
  </>
}

function SharedFolder({entry, ...navigation}: SharedNavigation & {entry: StorageShare}) {
  const [path, setPath] = useState('/')
  return <SharedFolderContents key={path} entry={entry} path={path} open={setPath} {...navigation} />
}

export function SharedStoragePage({accountId, entryId, openEntry, returnToLibrary}: {
  accountId: string; entryId?: string; openEntry: (entryId?: string) => void; returnToLibrary: () => void
}) {
  const shares = usePanel(signal => storageApi.listSharedStorage({}, {signal}))
  const [leavingShare, setLeavingShare] = useState<StorageShare>()
  const refresh = shares.refresh
  useStorageWatch(undefined,refresh)
  useEffect(() => {
    const onFocus = () => void refresh(true)
    window.addEventListener('focus',onFocus)
    return () => window.removeEventListener('focus',onFocus)
  },[refresh])

  const entries = shares.data?.entries.filter(entry => entry.kind !== 'space') ?? []
  const selected = entries.find(entry => entry.entryId === entryId)
  const returnToShared = () => openEntry()
  const navigation = {returnToLibrary, returnToShared}
  const shared = shares.error ? undefined : selected
  const breadcrumbs = <SharedBreadcrumbs {...navigation} trail={entryId ? [{id:entryId, label:shared?.name || '共享条目'}] : undefined} />
  return <section className="library-page library-managed workspace-page">
    {shared && isPackKind(shared.kind) ? <>
      {breadcrumbs}
      <LibraryPackDetails key={shared.entryId + ':' + shared.role} pack={{...shared,kind:shared.kind}} standalone close={returnToShared} />
    </> : shared?.directory ?
      <SharedFolder key={shared.entryId} entry={shared} {...navigation} /> : <>
      {breadcrumbs}
      <WorkspacePageHeader heading={<h1>{shared?.name || '与我共享'}</h1>} actions={shared && <SharedFileActions entry={shared} />} />
      {shared && <p className="subtle library-shared-description">{shareDetails(shared)}</p>}
    </>}
    <PanelStatus {...shares} refresh={() => void refresh()} />
    {entryId && !shares.busy && !shares.error && !selected && <p role="status">此共享条目已移除，或你的访问权限已变更。</p>}
    {!entryId && !shares.error && entries.length > 0 && <ul className="library-managed-list" aria-label="共享条目">{entries.map(entry => {
      const Icon = storageKindIcon(entry.kind)
      return <li className="library-managed-row" key={entry.entryId}>
        <button type="button" className="library-open" onClick={() => openEntry(entry.entryId)}>
          <span className="library-file-icon"><Icon /></span>
          <span className="library-managed-name"><strong>{entry.name}</strong><small>{shareDetails(entry)}</small></span>
        </button>
        {!entry.directory && !isPackKind(entry.kind) && <SharedFileActions entry={entry} />}
        {(entry.kind === 'file' || entry.kind === 'folder') && <TooltipButton type="button" className="icon" label={'移除共享 ' + entry.name}
          tooltip="移除共享" onClick={event => {
            event.currentTarget.focus({preventScroll: true})
            setLeavingShare(entry)
          }}><Unlink2 aria-hidden="true" /></TooltipButton>}
      </li>
    })}</ul>}
    {!entryId && !shares.busy && !shares.error && !entries.length && <div className="library-empty"><UsersIcon /><h2>暂无共享条目</h2></div>}
    {leavingShare && <RemoveLibraryShareDialog accountId={accountId} entryId={leavingShare.entryId} name={leavingShare.name}
      close={() => setLeavingShare(undefined)} removed={() => void refresh(true)} />}
  </section>
}
