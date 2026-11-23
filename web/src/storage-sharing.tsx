import { useEffect, useRef, useState, type ComponentType } from 'react'
import { Code, ConnectError, createClient } from '@connectrpc/connect'
import { LockKeyhole, Sparkles } from 'lucide-react'
import { DisplayError } from './errors'
import { apiURL, authorizedRequest, downloadResource, rpcTransport } from './api'
import { ConfirmAction, Dialog, type ConfirmActionOptions } from './dialog'
import { useErrorReporter } from './error-provider'
import { checkLibraryResponse } from './library-api'
import { ArrowLeftIcon, DownloadIcon, EditIcon, FileIcon, FolderIcon, LinkIcon, TrashIcon, UploadIcon, UsersIcon } from './openai-icons'
import { PanelStatus, usePanel } from './panels'
import { AccountStorageService, type StorageShare } from './rpc/clara/v1/account_storage_pb'
import { TooltipButton } from './tooltip'

const storageApi = createClient(AccountStorageService, rpcTransport)
export const roleLabel: Record<string, string> = {owner:'所有者',editor:'可编辑',viewer:'可查看'}

type Member = {accountId: string; name: string; email: string; role: string; invited: boolean}

export function ResourceMembersDialog({name, label, icon: Icon, owner, viewerOnly, close, copyLink, changed, list, invite, update, remove}: {
  name: string; label: string; icon: ComponentType; owner: boolean; close: () => void
  viewerOnly?: boolean; copyLink?: () => Promise<void>; changed?: () => void
  list: (signal: AbortSignal) => Promise<{members: Member[]}>
  invite: (email: string, role: string) => Promise<unknown>
  update: (accountId: string, role: string) => Promise<unknown>
  remove: (accountId: string) => Promise<unknown>
}) {
  const report = useErrorReporter()
  const {data, busy, error, refresh} = usePanel(list)
  const [email, setEmail] = useState('')
  const [role, setRole] = useState('viewer')
  const [acting, setActing] = useState(false)
  const [confirm, setConfirm] = useState<ConfirmActionOptions>()
  const [copied, setCopied] = useState(false)
  async function act(change: () => Promise<unknown>) {
    setActing(true)
    try {
      await change()
      await refresh(true)
      changed?.()
    } finally {setActing(false)}
  }
  const isSpace = label === '资料空间'
  return <Dialog title={'共享' + label} close={close} closeDisabled={acting} className="wiki-members-dialog">
    <p className="wiki-members-target"><Icon />{name}</p>
    {owner && <form className="work-form wiki-invite-form" onSubmit={event => {
      event.preventDefault()
      if (!email.trim() || acting) return
      void act(async () => {await invite(email.trim(),role);setEmail('')}).catch(report)
    }}>
      <label className="wiki-invite-email">账号邮箱<input type="email" required placeholder="添加成员的邮箱" value={email}
        onChange={event => setEmail(event.target.value)} disabled={acting} /></label>
      {viewerOnly ? <span className="subtle">可查看</span> : <label>邀请权限<select value={role} onChange={event => setRole(event.target.value)} disabled={acting}>
        <option value="viewer">可查看</option><option value="editor">可编辑</option>
      </select></label>}
      <button className="primary" disabled={acting || !email.trim()}>发送邀请</button>
    </form>}
    {copyLink && <section className="wiki-members-access" aria-label="链接访问权限">
      <h3>链接访问权限</h3>
      <div className="wiki-members-access-row"><span className="wiki-member-avatar"><LockKeyhole /></span><span>仅限空间成员</span></div>
    </section>}
    <section className="wiki-members-section" aria-label={isSpace ? '空间成员' : '成员'}>
      <h3>谁有访问权限</h3>
      <ul className="wiki-member-list">{data?.members.map(member => {
        const name = member.name || member.email
        const details = [member.name && member.email, member.invited && '等待接受'].filter(Boolean).join(' · ')
        const initial = (Array.from(name.trim())[0] ?? '?').toLocaleUpperCase()
        return <li key={member.accountId}>
          <span className="wiki-member-avatar" aria-hidden="true">{initial}</span>
          <div><strong>{name}</strong>{details && <small>{details}</small>}</div>
          {owner && member.role !== 'owner' ? <>
            {viewerOnly ? <span className="wiki-role">{roleLabel[member.role]}</span> : <select aria-label={member.email + ' 的权限'} value={member.role} disabled={acting} onChange={event => {
              const role = event.target.value
              void act(() => update(member.accountId,role)).catch(report)
            }}><option value="viewer">可查看</option><option value="editor">可编辑</option></select>}
            <button className="icon" title="移除成员" aria-label={'移除成员 ' + member.email} type="button" disabled={acting}
              onClick={() => setConfirm({
                title:'移除成员', description:`移除 ${member.email} 对此${isSpace ? '空间' : label}的访问权限？`, danger:true, label:'移除成员',
                run:() => act(() => remove(member.accountId)),
              })}><TrashIcon /></button>
          </> : <span className="wiki-role">{roleLabel[member.role]}</span>}
        </li>
      })}</ul>
      <PanelStatus busy={busy} error={error} refresh={() => void refresh()} />
    </section>
    <div className="dialog-actions wiki-members-footer">
      {copyLink && <button className="chip wiki-icon-button" type="button" onClick={async () => {
        try {await copyLink();setCopied(true)} catch (reason) {report(reason)}
      }}><LinkIcon />{copied ? '链接已复制' : '复制空间链接'}</button>}
      <button className="primary" type="button" onClick={close} disabled={acting}>完成</button>
    </div>
    {confirm && <ConfirmAction action={confirm} close={() => setConfirm(undefined)} />}
  </Dialog>
}

type ShareTarget = {entryId: string; name: string; kind: string}

function titleFor(kind: string) {
  if (kind === 'skill') return '技能'
  if (kind === 'folder') return '文件夹'
  return '文件'
}

function iconFor(kind: string) {
  if (kind === 'skill') return Sparkles
  if (kind === 'folder') return FolderIcon
  return FileIcon
}

export function StorageShareDialog({target, close}: {target: ShareTarget; close: () => void}) {
  const key = {entryId:target.entryId}
  return <ResourceMembersDialog name={target.name} label={titleFor(target.kind)} icon={iconFor(target.kind)} owner viewerOnly={target.kind === 'skill'} close={close}
    list={signal => storageApi.listStorageMembers(key,{signal})}
    invite={(email,role) => storageApi.inviteStorageMember({...key,email,role})}
    update={(accountId,role) => storageApi.updateStorageMember({...key,accountId,role})}
    remove={accountId => storageApi.removeStorageMember({...key,accountId})} />
}

function downloadShared(entryId: string, path: string, name: string) {
  return downloadResource({kind:'shared',entryId,path,name})
}

function shareDetails(entry: StorageShare) {
  return [entry.ownerName,roleLabel[entry.role]].filter(Boolean).join(' · ')
}

function sharedFileRequest(entryId: string, path: string, options: RequestInit) {
  const url = apiURL('/storage/shared/' + encodeURIComponent(entryId))
  url.searchParams.set('path',path)
  return authorizedRequest(url,options)
}

function useStorageWatch(entryId: string | undefined, refresh: (quiet: boolean) => Promise<void>) {
  useEffect(() => {
    const controller = new AbortController()
    const {signal} = controller
    async function watch() {
      let after = 0n
      while (!signal.aborted) {
        try {
          const events = entryId ? storageApi.watchStorageEntry({entryId,after},{signal}) : storageApi.watchStorageShares({after},{signal})
          for await (const event of events) {
            if (event.sequence === after && !('reset' in event && event.reset)) continue
            after = event.sequence
            void refresh(true)
          }
        } catch (reason) {
          const code = ConnectError.from(reason).code
          if (signal.aborted || code === Code.Unauthenticated) return
          if (code === Code.NotFound || code === Code.PermissionDenied) {
            void refresh(true)
            return
          }
        }
        if (!signal.aborted) await new Promise(resolve => window.setTimeout(resolve,1000))
      }
    }
    void watch()
    return () => controller.abort()
  },[entryId,refresh])
}

function ReplaceSharedFile({entryId, path, name, changed}: {entryId: string; path: string; name: string; changed: () => void}) {
  const report = useErrorReporter()
  const input = useRef<HTMLInputElement>(null)
  const [working, setWorking] = useState(false)
  const [saved, setSaved] = useState(false)

  async function replace(file: File) {
    setWorking(true)
    setSaved(false)
    try {
      const current = await checkLibraryResponse(await sharedFileRequest(entryId,path,{method:'HEAD'}))
      const revision = current.headers.get('ETag')
      if (!revision) throw new DisplayError('无法读取文件版本')
      await checkLibraryResponse(await sharedFileRequest(entryId,path,{method:'PUT',headers:{'If-Match':revision},body:file}))
      setSaved(true)
      changed()
    } catch (reason) {report(reason)} finally {setWorking(false)}
  }

  return <>
    <TooltipButton type="button" className="icon" label={'替换 ' + name} disabled={working} onClick={() => input.current?.click()}><EditIcon /></TooltipButton>
    <input ref={input} type="file" hidden onChange={event => {
      const file = event.target.files?.[0]
      event.target.value = ''
      if (file) void replace(file)
    }} />
    {saved && <small role="status">已替换</small>}
  </>
}

function SharedFolderContents({entry, path, open}: {entry: StorageShare; path: string; open: (path: string) => void}) {
  const report = useErrorReporter()
  const files = usePanel(signal => storageApi.listSharedStorageChildren({entryId:entry.entryId,path},{signal}))
  useStorageWatch(entry.entryId,files.refresh)
  const input = useRef<HTMLInputElement>(null)
  const [working, setWorking] = useState(false)
  const writable = entry.role === 'editor' && entry.kind !== 'skill'

  async function upload(file: File) {
    const name = file.name.replaceAll('\\','_')
    setWorking(true)
    try {
      await checkLibraryResponse(await sharedFileRequest(entry.entryId,path.replace(/\/$/,'') + '/' + name,{method:'PUT',body:file}))
      await files.refresh(true)
    } catch (reason) {report(reason)} finally {setWorking(false)}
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
        if (file) void upload(file)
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
        <ReplaceSharedFile entryId={entry.entryId} path={file.path} name={file.name} changed={() => void files.refresh(true)} />
      </div>}
    </li>)}</ul>}
  </>
}

function SharedFolder({entry, close}: {entry: StorageShare; close: () => void}) {
  const [path, setPath] = useState('/')
  return <Dialog title={entry.name} close={close}>
    <SharedFolderContents key={path} entry={entry} path={path} open={setPath} />
  </Dialog>
}

export function SharedStoragePage() {
  const report = useErrorReporter()
  const shares = usePanel(async signal => {
    const [joined,invitations] = await Promise.all([
      storageApi.listSharedStorage({}, {signal}), storageApi.listStorageInvitations({}, {signal}),
    ])
    return {entries:joined.entries,invitations:invitations.invitations}
  })
  const refresh = shares.refresh
  useStorageWatch(undefined,refresh)
  const [folderId, setFolderId] = useState('')
  const [working, setWorking] = useState('')
  const [confirmation, setConfirmation] = useState<ConfirmActionOptions>()
  useEffect(() => {
    const onFocus = () => void refresh(true)
    window.addEventListener('focus',onFocus)
    return () => window.removeEventListener('focus',onFocus)
  },[refresh])

  async function answer(entryId: string, accept: boolean) {
    setWorking(entryId)
    try {
      await storageApi.respondToStorageInvite({entryId,accept})
      await refresh(true)
    } catch (reason) {report(reason)} finally {setWorking('')}
  }

  function enable(entry: StorageShare) {
    const action = entry.skillEnabled ? '更新' : '启用'
    setConfirmation({title:action + '共享技能',label:action,description:`允许 Agent 使用「${entry.name}」的当前版本？`,
      run:async () => {
        try {await storageApi.enableSharedSkill({entryId:entry.entryId,version:entry.skillVersion})}
        finally {await refresh(true)}
      }})
  }

  const invitations = shares.data?.invitations.filter(entry => entry.kind !== 'space') ?? []
  const entries = shares.data?.entries.filter(entry => entry.kind !== 'space') ?? []
  const folder = entries.find(entry => entry.entryId === folderId && entry.directory)
  return <section className="library-page library-managed">
    <header className="library-heading"><h1>与我共享</h1></header>
    <PanelStatus {...shares} refresh={() => void refresh()} />
    {!shares.error && invitations.length > 0 && <section className="wiki-invitations" aria-label="共享邀请">
      <h2>邀请</h2>
      <ul className="library-managed-list">{invitations.map(entry => {
        const Icon = iconFor(entry.kind)
        return <li className="library-managed-row" key={entry.entryId}>
          <span className="library-file-icon"><Icon /></span>
          <div className="library-managed-name"><strong>{entry.name}</strong><small>{shareDetails(entry)}</small></div>
          <div className="library-row-actions">
            <button type="button" className="chip" disabled={!!working} onClick={() => void answer(entry.entryId,false)}>拒绝邀请</button>
            <button type="button" className="primary" disabled={!!working} onClick={() => void answer(entry.entryId,true)}>接受邀请</button>
          </div>
        </li>
      })}</ul>
    </section>}
    {!shares.error && entries.length > 0 && <ul className="library-managed-list" aria-label="共享条目">{entries.map(entry => {
      const Icon = iconFor(entry.kind)
      return <li className="library-managed-row" key={entry.entryId}>
        <button type="button" className="library-open" onClick={() => {
          if (entry.directory) setFolderId(entry.entryId)
          else void downloadShared(entry.entryId,'/',entry.name).catch(report)
        }}><span className="library-file-icon"><Icon /></span>
          <span className="library-managed-name"><strong>{entry.name}</strong><small>{shareDetails(entry)}</small></span>
        </button>
        <div className="library-row-actions">
          {entry.kind === 'skill' && entry.skillEnabled && <small>已启用</small>}
          {entry.kind === 'skill' && entry.skillVersion && (!entry.skillEnabled || entry.skillUpdateAvailable) &&
            <button type="button" className="chip" onClick={() => enable(entry)}>{entry.skillEnabled ? '更新技能' : '启用技能'}</button>}
          {!entry.directory && entry.role === 'editor' && <ReplaceSharedFile entryId={entry.entryId} path="/" name={entry.name} changed={() => void refresh(true)} />}
          {!entry.directory && <TooltipButton type="button" className="icon" label={'下载 ' + entry.name}
            onClick={() => void downloadShared(entry.entryId,'/',entry.name).catch(report)}><DownloadIcon /></TooltipButton>}
        </div>
      </li>
    })}</ul>}
    {!shares.busy && !shares.error && !invitations.length && !entries.length && <div className="library-empty"><UsersIcon /><h2>暂无共享条目</h2></div>}
    {folder && <SharedFolder key={folder.entryId} entry={folder} close={() => setFolderId('')} />}
    {confirmation && <ConfirmAction action={confirmation} close={() => setConfirmation(undefined)} />}
  </section>
}
