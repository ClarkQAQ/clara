import { useEffect, useRef, useState } from 'react'
import { DisplayError } from './errors'
import { apiURL, authorizedRequest, authorizedUploadRequest, downloadResource } from './api'
import { useErrorReporter } from './error-provider'
import { checkLibraryResponse, isPackKind, packLabel } from './library-api'
import { LibraryPackDetails } from './library-assets'
import { ArrowLeftIcon, DownloadIcon, EditIcon, FileIcon, FolderIcon, UploadIcon, UsersIcon } from './openai-icons'
import { PanelStatus, usePanel } from './panels'
import type { StorageShare } from './rpc/cloud/v1/account_storage_pb'
import { roleLabel, storageKindIcon } from './storage-members'
import { refreshSharedFiles, storageApi, useStorageWatch } from './storage-sharing-data'
import { TooltipButton } from './tooltip'
import { useStartUpload, useUploadBusy } from './upload-tasks'

function downloadShared(entryId: string, path: string, name: string) {
  return downloadResource({kind:'shared',entryId,path,name})
}

function shareDetails(entry: StorageShare) {
  return [isPackKind(entry.kind) && packLabel[entry.kind],entry.ownerName,roleLabel[entry.role]].filter(Boolean).join(' · ')
}

function sharedFileURL(entryId: string, path: string) {
  const url = apiURL('/storage/shared/' + encodeURIComponent(entryId))
  url.searchParams.set('path',path)
  return url
}

function ReplaceSharedFile({entryId, path, name}: {entryId: string; path: string; name: string}) {
  const input = useRef<HTMLInputElement>(null)
  const uploadKey = `shared:${entryId}:${path}`
  const startUpload = useStartUpload()
  const working = useUploadBusy(uploadKey)

  function replace(file: File) {
    const url = sharedFileURL(entryId, path)
    let revision: string | null = null
    startUpload({file, key:uploadKey,
      run: async ({file, signal, onProgress}) => {
        if (!revision) {
          const current = await authorizedRequest(url, {method:'HEAD', signal})
          revision = checkLibraryResponse(current).headers.get('ETag')
          if (!revision) throw new DisplayError('无法读取文件版本')
        }
        const response = await authorizedUploadRequest(url, {method:'PUT', headers:{'If-Match':revision}, body:file, signal}, onProgress)
        if (response.status === 412) throw new DisplayError('文件已发生变化，请重新选择文件后替换')
        checkLibraryResponse(response, '无法替换共享文件')
      },
      onSuccess: () => refreshSharedFiles(entryId),
    })
  }

  return <>
    <TooltipButton type="button" className="icon" label={'替换 ' + name} disabled={working} onClick={() => input.current?.click()}><EditIcon /></TooltipButton>
    <input ref={input} type="file" hidden onChange={event => {
      const file = event.target.files?.[0]
      event.target.value = ''
      if (file) replace(file)
    }} />
  </>
}

function SharedFolderContents({entry, path, open}: {entry: StorageShare; path: string; open: (path: string) => void}) {
  const report = useErrorReporter()
  const files = usePanel(signal => storageApi.listSharedStorageChildren({entryId:entry.entryId,path},{signal}))
  useStorageWatch(entry.entryId,files.refresh)
  const input = useRef<HTMLInputElement>(null)
  const uploadKey = `shared-folder:${entry.entryId}:${path}`
  const startUpload = useStartUpload()
  const working = useUploadBusy(uploadKey)
  const writable = entry.role === 'editor'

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
    <div className="library-toolbar">
      {path !== '/' && <TooltipButton type="button" className="icon" label="上一级文件夹"
        onClick={() => open(path.slice(0,path.lastIndexOf('/')) || '/')}><ArrowLeftIcon /></TooltipButton>}
      <code>{path}</code><div className="toolbar-spacer" />
      {writable && <button type="button" className="chip" disabled={working} onClick={() => input.current?.click()}><UploadIcon />上传文件</button>}
      {writable && <input ref={input} hidden type="file" aria-label="上传共享文件" onChange={event => {
        const file = event.target.files?.[0]
        event.target.value = ''
        if (file) upload(file)
      }} />}
    </div>
    <PanelStatus {...files} refresh={() => void files.refresh()} />
    {!files.busy && !files.error && !files.data?.entries.length && <p className="subtle">此文件夹为空</p>}
    {!files.error && <ul className="library-managed-list" aria-label="共享文件夹内容">{files.data?.entries.map(file => <li className="library-managed-row" key={file.path}>
      <button type="button" className="library-open" onClick={() => {
        if (file.directory) open(file.path)
        else void downloadShared(entry.entryId,file.path,file.name).catch(report)
      }}><span className="library-file-icon">{file.directory ? <FolderIcon /> : <FileIcon />}</span>{file.name}</button>
      {writable && !file.directory && <div className="library-row-actions">
        <ReplaceSharedFile entryId={entry.entryId} path={file.path} name={file.name} />
      </div>}
    </li>)}</ul>}
  </>
}

function SharedFolder({entry}: {entry: StorageShare}) {
  const [path, setPath] = useState('/')
  return <SharedFolderContents key={path} entry={entry} path={path} open={setPath} />
}

function SharedFileActions({entry}: {entry: StorageShare}) {
  const report = useErrorReporter()
  return <div className="library-row-actions">
    {entry.role === 'editor' && <ReplaceSharedFile entryId={entry.entryId} path="/" name={entry.name} />}
    <TooltipButton type="button" className="icon" label={'下载 ' + entry.name}
      onClick={() => void downloadShared(entry.entryId,'/',entry.name).catch(report)}><DownloadIcon /></TooltipButton>
  </div>
}

export function SharedStoragePage({entryId, openEntry}: {entryId?: string; openEntry: (entryId?: string) => void}) {
  const shares = usePanel(signal => storageApi.listSharedStorage({}, {signal}))
  const refresh = shares.refresh
  useStorageWatch(undefined,refresh)
  useEffect(() => {
    const onFocus = () => void refresh(true)
    window.addEventListener('focus',onFocus)
    return () => window.removeEventListener('focus',onFocus)
  },[refresh])

  const entries = shares.data?.entries.filter(entry => entry.kind !== 'space') ?? []
  const selected = entries.find(entry => entry.entryId === entryId)
  if (!shares.error && selected && isPackKind(selected.kind)) return <section className="library-page library-managed">
    <header className="library-heading"><h1>与我共享</h1></header>
    <LibraryPackDetails key={selected.entryId + ':' + selected.role} pack={{...selected,kind:selected.kind}}
      backLabel="返回共享列表" close={() => openEntry()} />
  </section>
  return <section className="library-page library-managed">
    <header className="library-heading"><h1>与我共享</h1></header>
    {entryId && <div className="library-toolbar">
      <TooltipButton type="button" className="icon" label="返回共享列表" onClick={() => openEntry()}><ArrowLeftIcon /></TooltipButton>
      {selected && <h2>{selected.name}</h2>}
      <div className="toolbar-spacer" />
      {selected && !selected.directory && <SharedFileActions entry={selected} />}
    </div>}
    <PanelStatus {...shares} refresh={() => void refresh()} />
    {!shares.error && selected && <p className="subtle">{shareDetails(selected)}</p>}
    {!shares.error && selected?.directory && <SharedFolder key={selected.entryId} entry={selected} />}
    {entryId && !shares.busy && !shares.error && !selected && <p role="status">此共享条目已移除，或你的访问权限已变更。</p>}
    {!entryId && !shares.error && entries.length > 0 && <ul className="library-managed-list" aria-label="共享条目">{entries.map(entry => {
      const Icon = storageKindIcon(entry.kind)
      return <li className="library-managed-row" key={entry.entryId}>
        <button type="button" className="library-open" onClick={() => openEntry(entry.entryId)}>
          <span className="library-file-icon"><Icon /></span>
          <span className="library-managed-name"><strong>{entry.name}</strong><small>{shareDetails(entry)}</small></span>
        </button>
        {!entry.directory && !isPackKind(entry.kind) && <SharedFileActions entry={entry} />}
      </li>
    })}</ul>}
    {!entryId && !shares.busy && !shares.error && !entries.length && <div className="library-empty"><UsersIcon /><h2>暂无共享条目</h2></div>}
  </section>
}
