import { useDeferredValue, useEffect, useState, type MouseEvent, type ReactNode } from 'react'
import {
  ArrowLeft, ArrowRight, BookOpen, ChevronRight, FileText, FolderOpen, Layers, Link2, Plus,
  Search, Settings, Trash2, Users,
} from 'lucide-react'
import { ConfirmAction, Dialog, type ConfirmActionOptions } from './dialog'
import { useErrorReporter } from './error-provider'
import { knowledgeApi } from './knowledge-api'
import { useKnowledgeCursor, useKnowledgeSearch, useKnowledgeSpaces } from './knowledge-data'
import { KnowledgePageView, PageForm } from './knowledge-page'
import { knowledgePath, type KnowledgeRoute } from './knowledge-route'
import { usePanel } from './panels'
import type { KnowledgeSpace } from './rpc/clara/v1/knowledge_spaces_pb'
import './knowledge-spaces.css'

type Navigate = (route: KnowledgeRoute) => void
const changed = 'clara:knowledge-directory'
const roleLabel: Record<string, string> = {owner: '所有者', editor: '可编辑', viewer: '可查看'}
const dateFormat = new Intl.DateTimeFormat('zh-CN', {dateStyle:'medium'})

export function knowledgeDate(value: bigint) {
  return value ? dateFormat.format(Number(value)) : ''
}

export function KnowledgeLink({route, navigate, children, className, current}: {
  route: KnowledgeRoute; navigate: Navigate; children: ReactNode; className?: string; current?: boolean
}) {
  function follow(event: MouseEvent<HTMLAnchorElement>) {
    if (event.button !== 0 || event.ctrlKey || event.metaKey || event.altKey || event.shiftKey || event.defaultPrevented) return
    event.preventDefault()
    navigate(route)
  }
  return <a className={className} href={knowledgePath(route)} onClick={follow} aria-current={current ? 'page' : undefined}>{children}</a>
}

function DirectoryState({state}: {
  state: {busy: boolean; error: string; cursor?: string; refresh: () => void; more?: () => void}
}) {
  if (state.error) return <div className="wiki-state" role="status"><span>{state.error}</span><button className="chip" onClick={() => state.refresh()}>重试</button></div>
  if (state.busy) return <p className="subtle wiki-state" role="status">正在读取…</p>
  if (state.cursor && state.more) return <button className="chip wiki-more" onClick={state.more}>加载更多</button>
  return null
}

function useSpaceDirectory() {
  const result = useKnowledgeSpaces()
  const refresh = result.refresh
  useEffect(() => {
    const listener = () => void refresh()
    window.addEventListener(changed, listener)
    return () => window.removeEventListener(changed, listener)
  }, [refresh])
  return result
}

function refreshDirectory() {
  window.dispatchEvent(new Event(changed))
}

function SpaceForm({space, close, saved, remove}: {
  space?: KnowledgeSpace; close: () => void; saved: (space: KnowledgeSpace) => void; remove?: () => void
}) {
  const report = useErrorReporter()
  const [name, setName] = useState(space?.name ?? '')
  const [description, setDescription] = useState(space?.description ?? '')
  const [busy, setBusy] = useState(false)
  return <Dialog title={space ? '空间设置' : '创建资料空间'} close={close} closeDisabled={busy}>
    <form className="work-form" onSubmit={async event => {
      event.preventDefault()
      if (busy || !name.trim()) return
      setBusy(true)
      try {
        const values = {name:name.trim(),description:description.trim()}
        const response = space ? await knowledgeApi.updateSpace({spaceId: space.id, ...values}) : await knowledgeApi.createSpace(values)
        refreshDirectory()
        saved(response)
      } catch (reason) {
        report(reason)
      } finally {
        setBusy(false)
      }
    }}>
      <label>空间名称<input required maxLength={100} value={name} onChange={event => setName(event.target.value)} autoFocus disabled={busy} /></label>
      <label>空间说明<textarea rows={3} maxLength={1000} value={description} onChange={event => setDescription(event.target.value)} disabled={busy} /></label>
      <div className="dialog-actions">
        {remove && <button className="chip danger" type="button" onClick={remove} disabled={busy}>移到回收站</button>}
        <button className="chip" type="button" onClick={close} disabled={busy}>取消</button>
        <button className="primary" disabled={busy || !name.trim()}>{busy ? '正在保存…' : space ? '保存设置' : '创建空间'}</button>
      </div>
    </form>
  </Dialog>
}

export function KnowledgeSidebar({route, navigate}: {route?: KnowledgeRoute; navigate: Navigate}) {
  const directory = useSpaceDirectory()
  const [create, setCreate] = useState(false)
  return <div className="nav-content wiki-sidebar">
    <button className="nav-row wiki-sidebar-create" onClick={() => setCreate(true)}><Plus />创建空间</button>
    <KnowledgeLink route={{}} navigate={navigate} className={'nav-row ' + (!route?.spaceId ? 'selected' : '')} current={!route?.spaceId}>
      <Layers />全部空间
    </KnowledgeLink>
    <div className="nav-caption">空间</div>
    {directory.items.filter(item => !item.deletedAt && !item.invited).map(item => <KnowledgeLink key={item.id} route={{spaceId:item.id}}
      navigate={navigate} className={'nav-row ' + (item.id === route?.spaceId ? 'selected' : '')} current={item.id === route?.spaceId}>
      <BookOpen /><span>{item.name}</span>
    </KnowledgeLink>)}
    <DirectoryState state={directory} />
    {create && <SpaceForm close={() => setCreate(false)} saved={space => {
      setCreate(false)
      navigate({spaceId:space.id})
    }} />}
  </div>
}

function SearchField({value, change, label}: {value: string; change: (value: string) => void; label: string}) {
  return <label className="library-search wiki-search"><Search aria-hidden="true" /><input aria-label={label}
    placeholder={label} value={value} onChange={event => change(event.target.value)} /></label>
}

function SearchResults({query, spaceIds, navigate}: {query: string; spaceIds: string[]; navigate: Navigate}) {
  const search = useKnowledgeSearch(useDeferredValue(query), spaceIds)
  return <section aria-label="页面搜索结果">
    <ul className="wiki-page-list">{search.items.map(hit => hit.page && <li key={hit.page.id}>
      <KnowledgeLink route={{spaceId:hit.page.spaceId,pageId:hit.page.id}} navigate={navigate} className="wiki-document-link">
        <FileText /><span><strong>{hit.page.title}</strong><small>{hit.snippet || hit.page.description || hit.spaceName}</small></span>
        {hit.spaceName && <small className="wiki-row-meta">{hit.spaceName}</small>}<ChevronRight />
      </KnowledgeLink>
    </li>)}</ul>
    {!search.busy && !search.error && !search.items.length && <p className="wiki-empty">没有匹配的页面</p>}
    <DirectoryState state={search} />
  </section>
}

function SpacesHome({navigate}: {navigate: Navigate}) {
  const directory = useSpaceDirectory()
  const invitations = useKnowledgeCursor('invitations', async (cursor, signal) => {
    const result = await knowledgeApi.listInvitations({cursor}, {signal})
    return {items:result.invitations, cursor:result.nextCursor}
  })
  const [filter, setFilter] = useState<'all' | 'own' | 'shared' | 'trash'>('all')
  const trash = useKnowledgeCursor(filter === 'trash' ? 'trash' : '', async (cursor,signal) => {
    if (filter !== 'trash') return {items:[],cursor:''}
    const result = await knowledgeApi.listSpaces({trash:true,cursor},{signal})
    return {items:result.spaces,cursor:result.nextCursor}
  })
  const [search, setSearch] = useState('')
  const [create, setCreate] = useState(false)
  const [acting, setActing] = useState('')
  const report = useErrorReporter()
  const displayed = filter === 'trash' ? trash : directory
  const visible = displayed.items.filter(space => filter === 'trash' ? !!space.deletedAt : !space.deletedAt && !space.invited &&
    (filter === 'all' || (filter === 'own' ? space.role === 'owner' : space.role !== 'owner')))
  const tabs = [['all','全部空间'],['own','我创建的'],['shared','与我共享'],['trash','回收站']] as const
  return <section className="knowledge-screen wiki-home" aria-label="资料空间">
    <div className="wiki-hero">
      <div><div className="wiki-hero-icon"><Layers /></div><h1>资料空间</h1>
        <p>与团队维护 Wiki，也可以在聊天中把页面或空间交给 Clara 查阅。</p></div>
      <button className="primary wiki-icon-button" onClick={() => setCreate(true)}><Plus />创建空间</button>
    </div>
    <div className="wiki-filters">
      <div className="wiki-tabs" role="group" aria-label="筛选空间">{tabs.map(([key, label]) =>
        <button type="button" key={key} aria-pressed={filter === key && !search.trim()} onClick={() => {setFilter(key);setSearch('')}}>{label}</button>)}</div>
      <SearchField value={search} change={setSearch} label="搜索 Wiki 页面" />
    </div>
    {search.trim() ? <SearchResults query={search} spaceIds={[]} navigate={navigate} /> : <>
      {filter !== 'trash' && invitations.items.length > 0 && <section className="wiki-invitations" aria-label="空间邀请">
        <h2>空间邀请</h2>
        {invitations.items.map(({space, member}) => space && <div className="wiki-invitation" key={space.id}>
          <Users /><div><strong>{space.name}</strong><small>受邀角色 · {roleLabel[member?.role || 'viewer']}</small></div>
          {[true, false].map(accept => <button key={String(accept)} className={accept ? 'primary' : 'chip'} disabled={!!acting}
            onClick={async () => {
              setActing(space.id)
              try {
                await knowledgeApi.respondToInvite({spaceId:space.id,accept})
                void invitations.refresh()
                refreshDirectory()
              } catch (reason) {report(reason)} finally {setActing('')}
            }}>{accept ? '接受邀请' : '拒绝'}</button>)}
        </div>)}
        <DirectoryState state={invitations} />
      </section>}
      <div className="wiki-space-grid">
        {visible.map(space => space.deletedAt ? <div key={space.id} className="wiki-space-card">
          <div className="wiki-card-icon"><Trash2 /></div>
          <strong>{space.name}</strong><p>{space.description}</p>
          <button className="chip" disabled={!!acting} onClick={async () => {
            setActing(space.id)
            try {await knowledgeApi.restoreSpace({spaceId:space.id});refreshDirectory();void trash.refresh()}
            catch (reason) {report(reason)} finally {setActing('')}
          }}>恢复空间</button>
        </div> : <KnowledgeLink key={space.id} route={{spaceId:space.id}} navigate={navigate} className="wiki-space-card">
          <div className="wiki-card-top"><span className="wiki-card-icon"><BookOpen /></span><span className="wiki-role">{roleLabel[space.role]}</span></div>
          <strong>{space.name}</strong><p>{space.description || '查看页面目录'}</p><ArrowRight className="wiki-card-arrow" />
        </KnowledgeLink>)}
      </div>
      {!displayed.busy && !displayed.error && !visible.length && <p className="wiki-empty">{filter === 'trash' ? '没有已删除的空间' : '没有符合条件的资料空间'}</p>}
      <DirectoryState state={displayed} />
    </>}
    {create && <SpaceForm close={() => setCreate(false)} saved={space => {
      setCreate(false);navigate({spaceId:space.id})
    }} />}
  </section>
}

function MembersDialog({space, close}: {space: KnowledgeSpace; close: () => void}) {
  const report = useErrorReporter()
  const {data, busy, error, refresh} = usePanel(signal => knowledgeApi.listMembers({spaceId:space.id}, {signal}))
  const [email, setEmail] = useState('')
  const [role, setRole] = useState('viewer')
  const [acting, setActing] = useState(false)
  const [confirm, setConfirm] = useState<ConfirmActionOptions>()
  const [copied, setCopied] = useState(false)
  const owner = space.role === 'owner'
  async function act(change: () => Promise<unknown>) {
    setActing(true)
    try {await change();await refresh(true)}
    finally {setActing(false)}
  }
  return <Dialog title="共享资料空间" close={close} closeDisabled={acting} className="wiki-members-dialog">
    <p className="subtle">邀请已注册的 Clara 账号。成员权限适用于空间内的页面和附件。</p>
    {owner && <form className="work-form wiki-invite-form" onSubmit={event => {
      event.preventDefault()
      if (!email.trim() || acting) return
      void act(async () => {await knowledgeApi.inviteMember({spaceId:space.id,email:email.trim(),role});setEmail('')}).catch(report)
    }}>
      <label>账号邮箱<input type="email" required value={email} onChange={event => setEmail(event.target.value)} disabled={acting} /></label>
      <label>邀请权限<select value={role} onChange={event => setRole(event.target.value)} disabled={acting}>
        <option value="viewer">可查看</option><option value="editor">可编辑</option>
      </select></label>
      <button className="primary" disabled={acting || !email.trim()}>发送邀请</button>
    </form>}
    <ul className="wiki-member-list">{data?.members.map(member => <li key={member.accountId}>
      <div><strong>{member.name || member.email}</strong><small>{[member.name && member.email, member.invited && '等待接受'].filter(Boolean).join(' · ')}</small></div>
      {owner && member.role !== 'owner' ? <>
        <select aria-label={member.email + ' 的权限'} value={member.role} disabled={acting} onChange={event => {
          const role = event.target.value
          void act(() => knowledgeApi.updateMember({spaceId:space.id,accountId:member.accountId,role})).catch(report)
        }}><option value="viewer">可查看</option><option value="editor">可编辑</option></select>
        <button className="icon" title="移除成员" aria-label={'移除成员 ' + member.email} type="button" disabled={acting}
          onClick={() => setConfirm({
            title:'移除成员', description:`移除 ${member.email} 对此空间的访问权限？`, danger:true, label:'移除成员',
            run:() => act(() => knowledgeApi.removeMember({spaceId:space.id,accountId:member.accountId})),
          })}><Trash2 /></button>
      </> : <span className="wiki-role">{roleLabel[member.role]}</span>}
    </li>)}</ul>
    <DirectoryState state={{busy,error,refresh}} />
    <div className="dialog-actions"><button className="chip wiki-icon-button" onClick={() => {
      void navigator.clipboard.writeText(new URL(knowledgePath({spaceId:space.id}), location.origin).href).then(() => setCopied(true), report)
    }}><Link2 />{copied ? '链接已复制' : '复制空间链接'}</button></div>
    {confirm && <ConfirmAction action={confirm} close={() => setConfirm(undefined)} />}
  </Dialog>
}

function PageDirectory({space, navigate}: {space: KnowledgeSpace; navigate: Navigate}) {
  const [query, setQuery] = useState('')
  const [trash, setTrash] = useState(false)
  const [create, setCreate] = useState(false)
  const [members, setMembers] = useState(false)
  const [settings, setSettings] = useState(false)
  const [confirm, setConfirm] = useState<ConfirmActionOptions>()
  const [restoring, setRestoring] = useState('')
  const [shown, setShown] = useState(space)
  const report = useErrorReporter()
  const writable = space.role !== 'viewer'
  const pages = useKnowledgeCursor(space.id + ':' + trash, async (cursor, signal) => {
    const result = await knowledgeApi.listPages({spaceId:space.id, cursor, trash}, {signal})
    return {items:result.pages, cursor:result.nextCursor}
  })
  return <section className="knowledge-screen" aria-label={shown.name}>
    <div className="wiki-crumb"><KnowledgeLink route={{}} navigate={navigate}><ArrowLeft />资料空间</KnowledgeLink></div>
    <div className="wiki-hero wiki-space-hero">
      <div><div className="wiki-hero-icon"><BookOpen /></div><h1>{shown.name}</h1>{shown.description && <p>{shown.description}</p>}</div>
      <div className="wiki-hero-actions">
        <button className="chip wiki-icon-button" onClick={() => setMembers(true)}><Users />{space.role === 'owner' ? '共享空间' : '空间成员'}</button>
        {space.role === 'owner' && <button className="icon" aria-label="空间设置" title="空间设置" onClick={() => setSettings(true)}><Settings /></button>}
        {writable && <button className="primary wiki-icon-button" onClick={() => setCreate(true)}><Plus />新建页面</button>}
      </div>
    </div>
    <div className="wiki-filters">
      <div className="wiki-tabs" role="group" aria-label="空间内容">
        <button aria-pressed={!trash} onClick={() => setTrash(false)}>页面目录</button>
        {writable && <button aria-pressed={trash} onClick={() => {setTrash(true);setQuery('')}}>回收站</button>}
      </div>
      {!trash && <SearchField value={query} change={setQuery} label="搜索此空间" />}
    </div>
    {!trash && query.trim() ? <SearchResults query={query} spaceIds={[space.id]} navigate={navigate} /> :
      <section aria-label={trash ? '空间回收站' : '页面目录'}>
        <ul className="wiki-page-list">{pages.items.map(page => <li key={page.id}>
          {trash ? <div className="wiki-document-link"><FileText /><span><strong>{page.title}</strong><small>{knowledgeDate(page.deletedAt)}</small></span>
            <button className="chip" disabled={!!restoring} onClick={async () => {
              setRestoring(page.id)
              try {await knowledgeApi.restorePage({spaceId:space.id,pageId:page.id});void pages.refresh()}
              catch (reason) {report(reason)} finally {setRestoring('')}
            }}>恢复页面</button></div> : <KnowledgeLink route={{spaceId:space.id,pageId:page.id}} navigate={navigate} className="wiki-document-link">
            <FileText /><span><strong>{page.title}</strong>{page.description && <small>{page.description}</small>}</span>
            <small className="wiki-row-meta">{knowledgeDate(page.updatedAt)}</small><ChevronRight />
          </KnowledgeLink>}
        </li>)}</ul>
        {!pages.busy && !pages.error && !pages.items.length && <div className="wiki-empty"><FolderOpen />{trash ? '没有已删除的页面' : '这个空间还没有页面'}</div>}
        <DirectoryState state={pages} />
      </section>}
    {settings && <SpaceForm space={shown} close={() => setSettings(false)} saved={updated => {setShown(updated);setSettings(false)}} remove={() => {
      setSettings(false)
      setConfirm({title:'将空间移到回收站',description:`「${shown.name}」移到回收站后，成员将暂时无法访问。`,label:'移到回收站',danger:true,
        run:async () => {await knowledgeApi.deleteSpace({spaceId:space.id});refreshDirectory();navigate({})}})
    }} />}
    {members && <MembersDialog space={shown} close={() => setMembers(false)} />}
    {create && <PageForm spaceId={space.id} close={() => setCreate(false)} saved={page => navigate({spaceId:space.id,pageId:page.id})} />}
    {confirm && <ConfirmAction action={confirm} close={() => setConfirm(undefined)} />}
  </section>
}

function SpaceContents({spaceId, pageId, navigate, accountId}: {
  spaceId: string; pageId?: string; navigate: Navigate; accountId: string
}) {
  const {data:space,busy,error,refresh} = usePanel(signal => knowledgeApi.getSpace({spaceId}, {signal}))
  if (!space) return <section className="knowledge-screen">
    <div className="wiki-crumb"><KnowledgeLink route={{}} navigate={navigate}><ArrowLeft />资料空间</KnowledgeLink></div>
    {error && <h1>无法打开资料空间</h1>}
    <DirectoryState state={{busy,error,refresh}} />
  </section>
  return pageId ? <KnowledgePageView key={pageId} space={space} pageId={pageId} navigate={navigate} accountId={accountId} />
    : <PageDirectory space={space} navigate={navigate} />
}

export function KnowledgeSpaceView({route, navigate, accountId}: {
  route: KnowledgeRoute; navigate: Navigate; accountId: string
}) {
  return route.spaceId ? <SpaceContents key={route.spaceId} spaceId={route.spaceId} pageId={route.pageId}
    navigate={navigate} accountId={accountId} /> : <SpacesHome navigate={navigate} />
}
