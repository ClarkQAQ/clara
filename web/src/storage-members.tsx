import { useState, type ComponentType } from 'react'
import { LockKeyhole, Sparkles, Sticker } from 'lucide-react'
import { ConfirmAction, Dialog, type ConfirmActionOptions } from './dialog'
import { useErrorReporter } from './error-provider'
import { isPackKind, packLabel } from './library-api'
import { FileIcon, FolderIcon, LinkIcon, TrashIcon } from './openai-icons'
import { PanelStatus, usePanel } from './panels'
import { storageApi } from './storage-sharing-data'

export const roleLabel: Record<string, string> = {owner:'所有者',editor:'可编辑',viewer:'可查看'}

type Member = {accountId: string; name: string; email: string; role: string; invited: boolean}

export function ResourceMembersDialog({name, label, icon: Icon, owner, close, copyLink, changed, list, invite, update, remove}: {
  name: string; label: string; icon: ComponentType; owner: boolean; close: () => void
  copyLink?: () => Promise<void>; changed?: () => void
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
      <label>邀请权限<select value={role} onChange={event => setRole(event.target.value)} disabled={acting}>
        <option value="viewer">可查看</option><option value="editor">可编辑</option>
      </select></label>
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
            <select aria-label={member.email + ' 的权限'} value={member.role} disabled={acting} onChange={event => {
              const role = event.target.value
              void act(() => update(member.accountId,role)).catch(report)
            }}><option value="viewer">可查看</option><option value="editor">可编辑</option></select>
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
  if (isPackKind(kind)) return packLabel[kind]
  if (kind === 'folder') return '文件夹'
  return '文件'
}

export function storageKindIcon(kind: string) {
  if (kind === 'skill_pack') return Sparkles
  if (kind === 'sticker_pack') return Sticker
  if (kind === 'folder') return FolderIcon
  return FileIcon
}

export function StorageShareDialog({target, close}: {target: ShareTarget; close: () => void}) {
  const key = {entryId:target.entryId}
  return <ResourceMembersDialog name={target.name} label={titleFor(target.kind)} icon={storageKindIcon(target.kind)} owner close={close}
    list={signal => storageApi.listStorageMembers(key,{signal})}
    invite={(email,role) => storageApi.inviteStorageMember({...key,email,role})}
    update={(accountId,role) => storageApi.updateStorageMember({...key,accountId,role})}
    remove={accountId => storageApi.removeStorageMember({...key,accountId})} />
}

