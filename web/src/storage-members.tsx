import { useId, useState, type ComponentType, type FormEvent } from 'react'
import { Sparkles, Sticker } from 'lucide-react'
import { accountLocalInput, formatAccountTime, parseAccountLocalTime, shortDateTime } from './account-time'
import { DateTimePicker } from './date-time-picker'
import { ConfirmAction, Dialog, type ConfirmActionOptions } from './dialog'
import { useErrorReporter } from './error-provider'
import { DisplayError } from './errors'
import { isPackKind, packLabel } from './library-api'
import { EditIcon, FileIcon, FolderIcon, LinkIcon, TrashIcon } from './openai-icons'
import { PanelStatus, usePanel } from './panels'
import { usePreferences } from './preferences'
import type { ShareLink, ShareLinkOptions } from './rpc/cloud/v1/sharing_pb'
import { SettingsTabs, StatusLabel } from './settings-components'
import { shareInviteURL, sharingApi } from './sharing-api'
import { storageApi } from './storage-sharing-data'
import { TooltipButton } from './tooltip'
import './storage-members.css'

export const roleLabel: Record<string, string> = {owner: '所有者', editor: '可编辑', viewer: '可查看'}

const shareRoles = ['viewer', 'editor']
const shareTabs = [{id: 'members', label: '管理权限'}, {id: 'links', label: '分享链接'}]
const linkStatusLabel: Record<string, string> = {active: '有效', expired: '已到期', revoked: '已撤销', exhausted: '名额已满'}

type Member = {accountId: string; name: string; email: string; role: string; invited?: boolean}
type ShareTarget = {entryId: string} | {spaceId: string}
type LinkOptions = Pick<ShareLinkOptions, 'role' | 'maxAccounts' | 'expiresAt'>

export function ResourceMembersDialog({target, name, label, icon: Icon, owner, close, changed, list, update, remove}: {
  target: ShareTarget; name: string; label: string; icon: ComponentType; owner: boolean; close: () => void
  changed?: () => void
  list: (signal: AbortSignal) => Promise<{members: Member[]}>
  update: (accountId: string, role: string) => Promise<unknown>
  remove: (accountId: string) => Promise<unknown>
}) {
  const report = useErrorReporter()
  const {data, busy, error, refresh} = usePanel(list)
  const [tab, setTab] = useState('members')
  const [acting, setActing] = useState(false)
  const [confirm, setConfirm] = useState<ConfirmActionOptions>()
  const tabsId = useId()

  async function act(change: () => Promise<unknown>) {
    setActing(true)
    try {
      await change()
      await refresh(true)
      changed?.()
    } finally {
      setActing(false)
    }
  }

  const members = <section aria-label="有访问权限的成员">
    <ul className="sharing-list">{data?.members.filter(member => !member.invited).map(member => {
      const memberName = member.name || member.email
      const initial = (Array.from(memberName.trim())[0] ?? '?').toLocaleUpperCase()
      return <li className="sharing-member" key={member.accountId}>
        <span className="sharing-member-avatar" aria-hidden="true">{initial}</span>
        <div className="sharing-member-name"><strong>{memberName}</strong>{member.name && <small>{member.email}</small>}</div>
        {owner && member.role !== 'owner' ? <>
          <select aria-label={memberName + ' 的权限'} value={member.role} disabled={acting} onChange={event => {
            const role = event.target.value
            void act(() => update(member.accountId, role)).catch(report)
          }}>{shareRoles.map(role => <option value={role} key={role}>{roleLabel[role]}</option>)}</select>
          <TooltipButton type="button" className="icon" label={'移除成员 ' + memberName} disabled={acting}
            onClick={() => setConfirm({
              title: '移除成员', description: `移除「${memberName}」对「${name}」的访问权限？对方需要新的邀请链接才能重新加入。`, danger: true,
              label: '移除成员', run: () => act(() => remove(member.accountId)),
            })}><TrashIcon /></TooltipButton>
        </> : <span>{roleLabel[member.role]}</span>}
      </li>
    })}</ul>
    <PanelStatus busy={busy} error={error} refresh={() => void refresh()} />
  </section>

  return <Dialog title={owner ? '分享' + label : '空间成员'} close={close} closeDisabled={acting} className="resource-sharing-dialog">
    <p className="sharing-target"><Icon />{name}</p>
    {owner ? <>
      <SettingsTabs id={tabsId} label="分享设置" items={shareTabs} value={tab} onChange={setTab} />
      <div role="tabpanel" id={tabsId + '-members-panel'} aria-labelledby={tabsId + '-members-tab'} hidden={tab !== 'members'} tabIndex={0}>
        {members}
      </div>
      <div role="tabpanel" id={tabsId + '-links-panel'} aria-labelledby={tabsId + '-links-tab'} hidden={tab !== 'links'} tabIndex={0}>
        {tab === 'links' && <ShareLinksPanel target={target} />}
      </div>
    </> : members}
    {confirm && <ConfirmAction action={confirm} close={() => setConfirm(undefined)} />}
  </Dialog>
}

function ShareLinksPanel({target}: {target: ShareTarget}) {
  const {timezone} = usePreferences()
  const {data, busy, error, refresh} = usePanel(signal => sharingApi.listShareLinks(target, {signal}))
  const [editing, setEditing] = useState<ShareLink | 'new'>()
  const [revoking, setRevoking] = useState<ShareLink>()
  const links = data?.links ?? []

  async function save(options: LinkOptions) {
    const link = editing && editing !== 'new'
      ? await sharingApi.updateShareLink({target, linkId: editing.id, options})
      : await sharingApi.createShareLink({target, options})
    void refresh(true)
    return link
  }

  return <>
    <div className="sharing-panel-actions">
      <button type="button" className="primary" onClick={() => setEditing('new')}>创建分享链接</button>
    </div>
    <PanelStatus busy={busy} error={error} refresh={() => void refresh()} />
    {!busy && !error && !links.length && <p className="subtle">暂无分享链接</p>}
    {!error && <ul className="sharing-list">
      {links.map(link => {
        const url = link.status === 'active' && link.token ? shareInviteURL(link.token) : undefined
        const immutable = link.status === 'revoked'
        return <li className="sharing-link" key={link.id}>
          <div className="sharing-link-info">
            <div className="sharing-link-title">
              <strong>{roleLabel[link.role]}</strong>
              <StatusLabel tone={link.status === 'active' ? 'success' : 'neutral'}>{linkStatusLabel[link.status]}</StatusLabel>
            </div>
            <small>{[
              link.token && '…' + link.token.slice(-8),
              link.expiresAt ? formatAccountTime(link.expiresAt, timezone, shortDateTime) + ' 到期' : link.status === 'active' && '长期有效',
              link.maxAccounts ? `已接受 ${link.usedAccounts}/${link.maxAccounts} 个账号` : `已接受 ${link.usedAccounts} 个账号`,
            ].filter(Boolean).join(' · ')}</small>
          </div>
          {!immutable && <div className="sharing-link-actions">
            {url && <CopyShareLinkButton url={url} />}
            <TooltipButton type="button" className="icon" label="编辑链接" onClick={() => setEditing(link)}><EditIcon /></TooltipButton>
            <TooltipButton type="button" className="icon" label="撤销链接" onClick={() => setRevoking(link)}><TrashIcon /></TooltipButton>
          </div>}
        </li>
      })}
    </ul>}
    {editing && <ShareLinkEditor link={editing === 'new' ? undefined : editing} save={save} close={() => setEditing(undefined)} />}
    {revoking && <ConfirmAction close={() => setRevoking(undefined)} action={{
      title: '撤销分享链接', label: '撤销链接', danger: true,
      description: '撤销后，链接将无法接受。已获得权限的成员可以继续访问。',
      run: async () => {
        await sharingApi.revokeShareLink({target, linkId: revoking.id})
        await refresh(true)
      },
    }} />}
  </>
}

function CopyShareLinkButton({url}: {url: string}) {
  const [copied, setCopied] = useState(false)
  const [manualCopy, setManualCopy] = useState(false)
  async function copy() {
    try {
      await navigator.clipboard.writeText(url)
      setCopied(true)
    } catch {
      setManualCopy(true)
    }
  }

  return <>
    <button type="button" className="chip sharing-copy-button" onClick={() => void copy()}>
      <LinkIcon /><span aria-live="polite">{copied ? '已复制' : '复制链接'}</span>
    </button>
    {manualCopy && <Dialog title="复制分享链接" close={() => setManualCopy(false)}>
      <div className="work-form"><ShareLinkAddress url={url} /></div>
    </Dialog>}
  </>
}

function ShareLinkAddress({url}: {url: string}) {
  return <label>分享链接<input value={url} readOnly onFocus={event => event.currentTarget.select()} /></label>
}

function ShareLinkEditor({link, save, close}: {
  link?: ShareLink; save: (options: LinkOptions) => Promise<ShareLink>; close: () => void
}) {
  const {timezone} = usePreferences()
  const report = useErrorReporter()
  const [busy, setBusy] = useState(false)
  const [createdURL, setCreatedURL] = useState('')
  const [initialExpiry] = useState(() => {
    const expiresAt = link ? link.expiresAt : Date.now() + 7 * 24 * 60 * 60 * 1000
    return expiresAt ? accountLocalInput(expiresAt, timezone) : ''
  })
  const initialLimit = link ? link.maxAccounts : 1n

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (busy) return
    setBusy(true)
    try {
      const fields = new FormData(event.currentTarget)
      const role = String(fields.get('role'))
      const limit = String(fields.get('maxAccounts'))
      const expires = String(fields.get('expiresAt'))
      if (limit && (!/^\d+$/.test(limit) || BigInt(limit) > 9_223_372_036_854_775_807n)) {
        throw new DisplayError('请输入有效的人数上限')
      }
      const maxAccounts = limit ? BigInt(limit) : 0n
      const expiresAt = expires ? parseAccountLocalTime(expires, timezone, link?.expiresAt || undefined) : 0n
      const result = await save({role, maxAccounts, expiresAt})
      if (link) close()
      else setCreatedURL(shareInviteURL(result.token))
    } catch (reason) {
      report(reason)
    } finally {
      setBusy(false)
    }
  }

  return <Dialog title={createdURL ? '分享链接已创建' : link ? '编辑分享链接' : '创建分享链接'}
    close={close} closeDisabled={busy}>
    {createdURL ? <div className="work-form">
      <ShareLinkAddress url={createdURL} />
      <div className="dialog-actions"><CopyShareLinkButton url={createdURL} /><button type="button" className="primary" onClick={close}>完成</button></div>
    </div> : <form className="work-form" onSubmit={event => void submit(event)}>
      <label>权限<select name="role" disabled={busy} defaultValue={link?.role ?? 'viewer'}>
        {shareRoles.map(role => <option value={role} key={role}>{roleLabel[role]}</option>)}
      </select></label>
      <label>人数上限<input name="maxAccounts" type="number" min="1" step="1" placeholder="不限人数"
        defaultValue={initialLimit ? String(initialLimit) : ''} disabled={busy} /></label>
      <DateTimePicker mode="date-time" label="到期时间（可选）" name="expiresAt" timezone={timezone}
        defaultValue={initialExpiry} disabled={busy} />
      <div className="dialog-actions">
        <button type="button" className="chip" onClick={close} disabled={busy}>取消</button>
        <button className="primary" disabled={busy}>{busy ? '正在保存…' : link ? '保存' : '创建链接'}</button>
      </div>
    </form>}
  </Dialog>
}

type StorageShareTarget = {entryId: string; name: string; kind: string}

function storageKindLabel(kind: string) {
  if (isPackKind(kind)) return packLabel[kind]
  return kind === 'folder' ? '文件夹' : '文件'
}

export function storageKindIcon(kind: string) {
  if (kind === 'skill_pack') return Sparkles
  if (kind === 'sticker_pack') return Sticker
  if (kind === 'folder') return FolderIcon
  return FileIcon
}

export function StorageShareDialog({target, close}: {target: StorageShareTarget; close: () => void}) {
  const key = {entryId: target.entryId}
  return <ResourceMembersDialog target={key} name={target.name} label={storageKindLabel(target.kind)}
    icon={storageKindIcon(target.kind)} owner close={close}
    list={signal => storageApi.listStorageMembers(key, {signal})}
    update={(accountId, role) => storageApi.updateStorageMember({...key, accountId, role})}
    remove={accountId => storageApi.removeStorageMember({...key, accountId})} />
}
