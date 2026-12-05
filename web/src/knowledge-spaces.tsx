import { lazy, Suspense, useDeferredValue, useEffect, useRef, useState, type MouseEvent, type ReactNode } from 'react'
import { Brain, Mail, MessageCircle, Sparkles, Sticker } from 'lucide-react'
import { formatAccountTime } from './account-time'
import { ConfirmAction, Dialog, type ConfirmActionOptions } from './dialog'
import { cloudPageURL } from './desktop-api'
import { useErrorReporter } from './error-provider'
import { knowledgeApi } from './knowledge-api'
import { useKnowledgeChatTarget } from './knowledge-chat-context'
import { KnowledgeCreateMenu, type KnowledgeCreateAction } from './knowledge-create-menu'
import { knowledgeDirectoryChanged, refreshKnowledgeDirectory, useKnowledgeCursor, useKnowledgeSearch, useKnowledgeSpaces } from './knowledge-data'
import type { WikiSyncStatus } from './knowledge-editor'
import { KnowledgePageView, PageForm } from './knowledge-page'
import { knowledgePath, knowledgeRoute, setPendingKnowledgeEdits, type KnowledgeRoute, type LibrarySection } from './knowledge-route'
import KnowledgeSpaceTitle, { type KnowledgeSpaceTitleStatus } from './knowledge-space-title'
import { KnowledgeTopbar } from './knowledge-topbar'
import {
  ArrowLeftIcon, ChevronDownIcon, ChevronRightIcon, DotsIcon, EditIcon,
  FileIcon, FolderOpenIcon, LinkIcon, PlusIcon, SearchIcon, StackIcon, TrashIcon, UsersIcon,
} from './openai-icons'
import { usePanel } from './panels'
import { usePreferences } from './preferences'
import { pwaUpdateConfirmedUnload, usePwaUpdateGuard } from './pwa'
import type { KnowledgeInvitation, KnowledgeSpace } from './rpc/cloud/v1/knowledge_spaces_pb'
import { ResourceMembersDialog, roleLabel } from './storage-sharing'
import { SidebarMenu, type SidebarMenuItem } from './sidebar-menu'
import './knowledge-spaces.css'

const KnowledgeEditor = lazy(() => import('./knowledge-editor'))
type Navigate = (route: KnowledgeRoute) => void
const librarySections = [
  ['files','文件',FileIcon], ['conversations','对话',MessageCircle], ['skills','技能',Sparkles], ['stickers','贴纸',Sticker], ['memory','记忆',Brain],
  ['shared','与我共享',UsersIcon],
] as const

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
    window.addEventListener(knowledgeDirectoryChanged, listener)
    window.addEventListener('focus', listener)
    return () => {
      window.removeEventListener(knowledgeDirectoryChanged, listener)
      window.removeEventListener('focus', listener)
    }
  }, [refresh])
  return result
}

export function SpaceForm({space, close, saved}: {
  space?: KnowledgeSpace; close: () => void; saved: (space: KnowledgeSpace) => void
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
        const response = space ? await knowledgeApi.updateSpace({spaceId: space.id, ...values, baseMetadataRevision: space.metadataRevision}) : await knowledgeApi.createSpace(values)
        refreshKnowledgeDirectory()
        saved(response)
      } catch (reason) {
        report(reason)
      } finally {
        setBusy(false)
      }
    }}>
      <label>空间名称<input required maxLength={100} value={name} onChange={event => setName(event.target.value)}
        autoFocus disabled={busy} /></label>
      <label>空间说明<textarea rows={3} maxLength={1000} value={description} onChange={event => setDescription(event.target.value)}
        disabled={busy} /></label>
      <div className="dialog-actions">
        <button className="chip" type="button" onClick={close} disabled={busy}>取消</button>
        <button className="primary" disabled={busy || !name.trim()}>{busy ? '正在保存…' : space ? '保存设置' : '创建空间'}</button>
      </div>
    </form>
  </Dialog>
}

type SpaceAction = 'share' | 'settings' | 'remove'
type SpaceDialog = {space: KnowledgeSpace; action: SpaceAction}

function copySpaceLink(spaceId: string) {
  return navigator.clipboard.writeText(cloudPageURL(knowledgePath({spaceId})))
}

function useSpaceLinkCopy() {
  const report = useErrorReporter()
  const [copied, setCopied] = useState(false)
  const timer = useRef<number>(undefined)
  useEffect(() => () => window.clearTimeout(timer.current), [])
  async function copy(space: KnowledgeSpace) {
    try {
      await copySpaceLink(space.id)
      setCopied(true)
      window.clearTimeout(timer.current)
      timer.current = window.setTimeout(() => setCopied(false), 2500)
    } catch (reason) {
      report(reason)
    }
  }
  return {copy,copied}
}

function SpaceActionsMenu({anchor, space, label, close, select, copy, viewTrash}: {
  anchor: HTMLButtonElement; space: KnowledgeSpace; label: string; close: () => void
  select: (action: SpaceAction) => void; copy: () => void; viewTrash?: () => void
}) {
  function pick(run: () => void) {
    close()
    anchor.focus({preventScroll:true})
    run()
  }
  const items: SidebarMenuItem[] = [
    {id:'share', label:'共享空间', icon:<UsersIcon />, action:() => pick(() => select('share'))},
    {id:'copy', label:'复制空间链接', icon:<LinkIcon />, action:() => pick(copy)},
  ]
  if (space.role === 'owner') {
    items.push({id:'settings', label:'空间设置', icon:<EditIcon />, action:() => pick(() => select('settings'))})
  }
  if (viewTrash && space.role !== 'viewer') {
    items.push({id:'trash', label:'空间回收站', icon:<TrashIcon />, separated:true, action:() => pick(viewTrash)})
  }
  if (space.role === 'owner') {
    items.push({id:'remove', label:'移到回收站', icon:<TrashIcon />, danger:true, separated:true, action:() => pick(() => select('remove'))})
  }
  return <SidebarMenu anchor={anchor} close={close} label={label} items={items} />
}

function SpaceActionDialog({dialog, close, onRemove}: {
  dialog: SpaceDialog; close: () => void; onRemove: (spaceId: string) => void
}) {
  const {space,action} = dialog
  if (action === 'share') return <MembersDialog space={space} close={close} />
  if (action === 'remove') return <ConfirmAction close={close} action={{
    title:'将空间移到回收站', description:`「${space.name}」移到回收站后，成员将暂时无法访问。`, label:'移到回收站', danger:true,
    run:async () => {
      await knowledgeApi.deleteSpace({spaceId:space.id})
      refreshKnowledgeDirectory()
      onRemove(space.id)
    },
  }} />
  return <SpaceForm space={space} close={close} saved={close} />
}

export function KnowledgeSidebar({route, navigate, create, librarySection, openLibrary}: {
  route?: KnowledgeRoute; navigate: Navigate; create: (action: KnowledgeCreateAction) => void
  librarySection: LibrarySection; openLibrary: (section: LibrarySection) => void
}) {
  const directory = useSpaceDirectory()
  const invitations = useKnowledgeCursor('invitations', async (cursor, signal) => {
    const result = await knowledgeApi.listInvitations({cursor}, {signal})
    return {items:result.invitations, cursor:result.nextCursor}
  })
  const [invitation, setInvitation] = useState<KnowledgeInvitation>()
  const [menu, setMenu] = useState<{space: KnowledgeSpace; anchor: HTMLButtonElement}>()
  const [dialog, setDialog] = useState<SpaceDialog>()
  const {copy,copied} = useSpaceLinkCopy()
  const refreshInvitations = invitations.refresh
  useEffect(() => {
    const listener = () => void refreshInvitations()
    window.addEventListener('focus', listener)
    return () => window.removeEventListener('focus', listener)
  }, [refreshInvitations])
  const invitedSpace = invitation?.space
  const all = !!route && !route.spaceId && !route.view
  return <>
    <div className="nav-shortcuts wiki-sidebar">
      <KnowledgeCreateMenu create={create} />
      <nav aria-label="全部">
        <div className="nav-caption">全部</div>
        {librarySections.map(([section,label,Icon]) => {
          const current = all && section === librarySection
          return <button key={section} type="button" className={'nav-row ' + (current ? 'selected' : '')}
            aria-current={current ? 'page' : undefined} onClick={() => openLibrary(section)}>
            <Icon />{label}
          </button>
        })}
      </nav>
    </div>
    <div className="nav-content wiki-sidebar">
      <div className="nav-caption">资料空间</div>
      {directory.items.filter(item => !item.deletedAt && !item.invited).map(item => {
        const selected = item.id === route?.spaceId
        const open = menu?.space.id === item.id
        return <div key={item.id} className="wiki-sidebar-space-row" data-selected={selected} data-open={open}>
          <KnowledgeLink route={{spaceId:item.id}} navigate={navigate} className="nav-row wiki-sidebar-space-link" current={selected}>
            <StackIcon /><span className="wiki-space-name">{item.name}</span>
            {(item.shared || item.role !== 'owner') && <span className="wiki-sidebar-badge">共享</span>}
          </KnowledgeLink>
          <button type="button" className="icon wiki-sidebar-space-menu" aria-label={'空间操作 ' + item.name}
            aria-haspopup="menu" aria-expanded={open} onClick={event => setMenu(open ? undefined : {space:item,anchor:event.currentTarget})}>
            <DotsIcon />
          </button>
        </div>
      })}
      <DirectoryState state={directory} />
      {invitations.items.map(item => item.space && <button key={item.space.id} type="button" className="nav-row" onClick={() => setInvitation(item)}>
        <Mail /><span className="wiki-space-name">{item.space.name}</span><span className="wiki-sidebar-badge">邀请</span>
      </button>)}
      {(invitations.cursor || invitations.error) && <DirectoryState state={invitations} />}
      {copied && <p className="wiki-space-copy-feedback" role="status">链接已复制</p>}
    </div>
    {menu && <SpaceActionsMenu anchor={menu.anchor} space={menu.space} label={'空间操作 ' + menu.space.name}
      close={() => setMenu(undefined)} select={action => setDialog({space:menu.space,action})} copy={() => void copy(menu.space)} />}
    {dialog && <SpaceActionDialog dialog={dialog} close={() => setDialog(undefined)} onRemove={spaceId => {
      if (route?.spaceId === spaceId) navigate({})
    }} />}
    <div className="library-sidebar-footer wiki-sidebar">
      <button type="button" className={'nav-row ' + (route?.view === 'trash' ? 'selected' : '')}
        aria-current={route?.view === 'trash' ? 'page' : undefined} onClick={() => navigate({view:'trash'})}>
        <TrashIcon />回收站
      </button>
    </div>
    {invitedSpace && <SpaceInvitationDialog space={invitedSpace} role={invitation?.member?.role} close={() => setInvitation(undefined)} answered={accept => {
      setInvitation(undefined)
      void invitations.refresh()
      refreshKnowledgeDirectory()
      if (accept) navigate({spaceId:invitedSpace.id})
    }} />}
  </>
}

function SpaceInvitationDialog({space, role, close, answered}: {
  space: KnowledgeSpace; role?: string; close: () => void; answered: (accept: boolean) => void
}) {
  const report = useErrorReporter()
  const [busy, setBusy] = useState(false)
  async function answer(accept: boolean) {
    setBusy(true)
    try {
      await knowledgeApi.respondToInvite({spaceId:space.id,accept})
      answered(accept)
    } catch (reason) { report(reason) } finally { setBusy(false) }
  }
  return <Dialog title="空间邀请" close={close} closeDisabled={busy}>
    <p>加入「{space.name}」</p>
    <p className="subtle">{roleLabel[role ?? 'viewer']}</p>
    <div className="dialog-actions">
      <button type="button" className="chip" disabled={busy} onClick={() => void answer(false)}>拒绝邀请</button>
      <button type="button" className="primary" disabled={busy} onClick={() => void answer(true)}>接受邀请</button>
    </div>
  </Dialog>
}

export function KnowledgeCreateDialog({action, spaceId, navigate, close}: {
  action: 'space' | 'page'; spaceId?: string; navigate: Navigate; close: () => void
}) {
  if (action === 'space') return <SpaceForm close={close} saved={space => {
    close()
    navigate({spaceId:space.id})
  }} />
  return <CreatePageInSpace spaceId={spaceId} close={close} saved={route => {
    close()
    navigate(route)
  }} />
}

function CreatePageInSpace({spaceId, close, saved}: {spaceId?: string; close: () => void; saved: Navigate}) {
  const directory = useSpaceDirectory()
  const active = usePanel(signal => spaceId ? knowledgeApi.getSpace({spaceId}, {signal}) : Promise.resolve(undefined))
  const [chosen, setChosen] = useState('')
  const [creatingSpace, setCreatingSpace] = useState(false)
  const writable = (space: KnowledgeSpace) => space.role === 'owner' || space.role === 'editor'
  const destination = chosen || (active.data && writable(active.data) ? active.data.id : '')
  if (destination) return <PageForm spaceId={destination} close={close}
    saved={page => saved({spaceId:destination,pageId:page.id})} />
  if (creatingSpace) return <SpaceForm close={close} saved={space => setChosen(space.id)} />
  const spaces = directory.items.filter(writable)
  return <Dialog title="选择页面所在的资料空间" close={close}>
    {(spaceId && active.busy) || directory.busy ? <p className="subtle" role="status">正在读取空间…</p> : <>
      {spaces.map(space => <button key={space.id} type="button" className="nav-row" onClick={() => setChosen(space.id)}>
        <StackIcon />{space.name}
      </button>)}
      <DirectoryState state={directory} />
      {!directory.error && !spaces.length && !directory.cursor && <div className="dialog-actions">
        <button className="primary" type="button" onClick={() => setCreatingSpace(true)}>先创建资料空间</button>
      </div>}
    </>}
  </Dialog>
}

function SearchField({value, change, label, placeholder = label}: {
  value: string; change: (value: string) => void; label: string; placeholder?: string
}) {
  return <label className="library-search wiki-search"><SearchIcon aria-hidden="true" /><input aria-label={label}
    placeholder={placeholder} value={value} onChange={event => change(event.target.value)} /></label>
}

function SearchResults({query, spaceIds, navigate}: {query: string; spaceIds: string[]; navigate: Navigate}) {
  const search = useKnowledgeSearch(useDeferredValue(query), spaceIds)
  return <section aria-label="页面搜索结果">
    <ul className="wiki-page-list">{search.items.map(hit => hit.page && <li key={hit.page.id}>
      <KnowledgeLink route={{spaceId:hit.page.spaceId,pageId:hit.page.id}} navigate={navigate} className="wiki-document-link">
        <FileIcon /><span><strong>{hit.page.title}</strong><small>{hit.snippet || hit.page.description || hit.spaceName}</small></span>
        {hit.spaceName && <small className="wiki-row-meta">{hit.spaceName}</small>}<ChevronRightIcon />
      </KnowledgeLink>
    </li>)}</ul>
    {!search.busy && !search.error && !search.items.length && <p className="wiki-empty">没有匹配的页面</p>}
    <DirectoryState state={search} />
  </section>
}

function SpaceSearch({navigate}: {navigate: Navigate}) {
  const [search, setSearch] = useState('')
  return <section className="knowledge-screen wiki-search-screen" aria-label="搜索空间页面">
    <header className="wiki-space-heading">
      <h1>搜索空间页面</h1>
      <SearchField value={search} change={setSearch} label="搜索 Wiki 页面" />
    </header>
    {search.trim() && <SearchResults query={search} spaceIds={[]} navigate={navigate} />}
  </section>
}

export function MembersDialog({space, close}: {space: KnowledgeSpace; close: () => void}) {
  const key = {spaceId:space.id}
  return <ResourceMembersDialog name={space.name} label="资料空间" icon={StackIcon} owner={space.role === 'owner'}
    close={close} copyLink={() => copySpaceLink(space.id)} changed={refreshKnowledgeDirectory}
    list={signal => knowledgeApi.listMembers(key,{signal})}
    invite={(email,role) => knowledgeApi.inviteMember({...key,email,role})}
    update={(accountId,role) => knowledgeApi.updateMember({...key,accountId,role})}
    remove={accountId => knowledgeApi.removeMember({...key,accountId})} />
}

function SpacePageList({spaceId, trash, navigate}: {spaceId: string; trash: boolean; navigate: Navigate}) {
  const {timezone} = usePreferences()
  const date = (value: bigint) => value ? formatAccountTime(value, timezone, { dateStyle: 'medium' }) : ''
  const [restoring, setRestoring] = useState('')
  const report = useErrorReporter()
  const pages = useKnowledgeCursor(spaceId + ':' + trash, async (cursor, signal) => {
    const result = await knowledgeApi.listPages({spaceId, cursor, trash}, {signal})
    return {items:result.pages, cursor:result.nextCursor}
  })
  return <section className="wiki-space-contents" aria-label={trash ? '空间回收站' : '页面目录'}>
    {!!pages.items.length && !trash && <div className="wiki-space-list-heading" aria-hidden="true">
      <span>名称</span><span>更新时间</span>
    </div>}
    <ul className="wiki-page-list">{pages.items.map(page => <li key={page.id}>
      {trash ? <div className="wiki-document-link"><FileIcon /><span><strong>{page.title}</strong><small>{date(page.deletedAt)}</small></span>
        <button className="chip" disabled={!!restoring} onClick={async () => {
          setRestoring(page.id)
          try {await knowledgeApi.restorePage({spaceId,pageId:page.id});void pages.refresh()}
          catch (reason) {report(reason)} finally {setRestoring('')}
        }}>恢复页面</button></div> : <KnowledgeLink route={{spaceId,pageId:page.id}} navigate={navigate} className="wiki-document-link">
        <FileIcon /><span><strong>{page.title}</strong>{page.description && <small>{page.description}</small>}</span>
        <small className="wiki-row-meta">{date(page.updatedAt)}</small><ChevronRightIcon />
      </KnowledgeLink>}
    </li>)}</ul>
    {!pages.busy && !pages.error && !pages.items.length && <p className="wiki-empty"><FolderOpenIcon />{trash ? '没有已删除的页面' : '这个空间还没有页面'}</p>}
    <DirectoryState state={pages} />
  </section>
}

type SpaceView = 'overview' | 'contents' | 'trash'
type SpaceMenu = {kind: 'navigation' | 'actions' | 'create'; anchor: HTMLButtonElement}
const directoryViews = [{id:'overview',label:'概览'},{id:'contents',label:'内容'}] as const

function SpaceHome({space: loaded, navigate, refresh}: {space: KnowledgeSpace; navigate: Navigate; refresh: () => void}) {
  const [view, setView] = useState<SpaceView>('overview')
  const [updated, setUpdated] = useState<KnowledgeSpace>()
  const [query, setQuery] = useState('')
  const [create, setCreate] = useState(false)
  const [dialog, setDialog] = useState<SpaceDialog>()
  const [menu, setMenu] = useState<SpaceMenu>()
  const [toolbar, setToolbar] = useState<HTMLDivElement | null>(null)
  const [sync, setSync] = useState<WikiSyncStatus>()
  const [titleStatus, setTitleStatus] = useState<KnowledgeSpaceTitleStatus>()
  const [writeRevoked, setWriteRevoked] = useState(false)
  const editorRoot = useRef<HTMLDivElement>(null)
  const {copy,copied} = useSpaceLinkCopy()
  const latest = updated && updated.metadataRevision > loaded.metadataRevision ? updated : loaded
  const owner = loaded.role === 'owner' && !writeRevoked
  const space = latest.role === loaded.role && !writeRevoked ? latest : {...latest, role:writeRevoked ? 'viewer' : loaded.role}
  const canCreatePage = owner || loaded.role === 'editor'
  const shareLabel = owner ? '共享空间' : '空间成员'
  const selectedView = view === 'trash' && !canCreatePage ? 'overview' : view
  const dirty = !!(sync?.dirty || titleStatus?.dirty || titleStatus?.busy)
  useKnowledgeChatTarget(selectedView === 'trash' ? undefined : {spaceId:space.id, dirty, editorRoot})
  usePwaUpdateGuard({dirty, busy: titleStatus?.busy, autoBlocked: !!menu})

  useEffect(() => {
    setPendingKnowledgeEdits(dirty)
    if (!dirty) return
    const beforeUnload = (event: BeforeUnloadEvent) => {
      if (pwaUpdateConfirmedUnload()) return
      event.preventDefault()
      event.returnValue = ''
    }
    window.addEventListener('beforeunload',beforeUnload)
    return () => {
      setPendingKnowledgeEdits(false)
      window.removeEventListener('beforeunload',beforeUnload)
    }
  }, [dirty])

  function updateSpace(next: KnowledgeSpace) {
    setUpdated(previous => !previous || next.metadataRevision >= previous.metadataRevision ? next : previous)
  }

  function switchView(next: SpaceView) {
    if (next !== 'contents') setQuery('')
    setView(next)
  }

  function toggleMenu(kind: SpaceMenu['kind'], anchor: HTMLButtonElement) {
    setMenu(menu?.kind === kind ? undefined : {kind,anchor})
  }

  function pick(run: () => void) {
    menu?.anchor.focus({preventScroll:true})
    setMenu(undefined)
    run()
  }

  const overviewVisible = selectedView === 'overview'
  const syncMessage = sync?.error || (sync?.conflict ? '空间正文有同步冲突' :
    sync?.connection === 'offline' ? '等待网络连接…' :
    titleStatus?.busy || sync?.dirty ? '正在保存…' : owner ? '已保存' : '只读')
  return <section className="knowledge-screen wiki-space-screen" aria-label={space.name}>
    <KnowledgeTopbar>
      <div className="wiki-topbar-leading">
        <button type="button" className="wiki-title-menu" aria-label="空间导航" aria-haspopup="menu"
          aria-expanded={menu?.kind === 'navigation'} onClick={event => toggleMenu('navigation',event.currentTarget)}>
          <StackIcon /><span>{space.name}</span><ChevronDownIcon />
        </button>
      </div>
      <div className="wiki-topbar-actions">
        {(overviewVisible && sync || titleStatus?.busy) && <span className="wiki-sync-state" role="status" title={syncMessage}
          data-status={sync?.error || sync?.conflict || sync?.connection === 'offline' ? 'error' : dirty ? 'pending' : 'ready'}>
          <span className="wiki-sync-dot" /><span className="wiki-sync-copy">{syncMessage}</span>
        </span>}
        <button type="button" className="icon wiki-topbar-menu" aria-label="空间操作" aria-haspopup="menu"
          aria-expanded={menu?.kind === 'actions'} onClick={event => toggleMenu('actions',event.currentTarget)}><DotsIcon /></button>
        <button type="button" className="chip wiki-share-button" aria-label={shareLabel} onClick={() => setDialog({space,action:'share'})}>
          <span className="wiki-member-avatar"><UsersIcon /></span><span className="wiki-share-label">{shareLabel}</span>
        </button>
      </div>
    </KnowledgeTopbar>
    <header className="wiki-space-heading">
      <KnowledgeSpaceTitle space={space} onStatus={setTitleStatus} onChange={updateSpace} />
      {selectedView !== 'trash' && <div className="wiki-space-heading-actions">
        <SearchField value={query} change={value => {
          setQuery(value)
          if (value.trim()) setView('contents')
        }} label="搜索此空间" placeholder="搜索" />
        {canCreatePage && <button type="button" className="primary wiki-space-create-button" aria-haspopup="menu"
          aria-expanded={menu?.kind === 'create'} onClick={event => toggleMenu('create',event.currentTarget)}>
          新建 <ChevronDownIcon />
        </button>}
      </div>}
    </header>
    {copied && <p className="wiki-space-copy-feedback" role="status">链接已复制</p>}
    <div className="wiki-content-toolbar wiki-space-view-bar">
      <div className="wiki-tabs" role="group" aria-label="空间内容">
        {directoryViews.map(({id,label}) => <button type="button" key={id} aria-pressed={selectedView === id}
          onClick={() => switchView(id)}>{label}</button>)}
      </div>
      {overviewVisible && <div className="wiki-editor-toolbar-slot" ref={setToolbar} />}
    </div>
    <section className="wiki-space-overview" aria-label="空间概览" hidden={!overviewVisible}>
      <h2>关于 {space.name}</h2>
      <div ref={editorRoot} className="wiki-space-editor">
        {space.description && <p className="wiki-space-description">{space.description}</p>}
        {(sync?.error || sync?.connection === 'offline') && <p className="wiki-sync-alert" role="status">{syncMessage}</p>}
        <Suspense fallback={<p role="status" className="wiki-state">正在加载编辑器…</p>}>
          <KnowledgeEditor space={space} editable={owner} toolbar={toolbar} onStatus={setSync} onSpaceChanged={updateSpace}
            onRevoked={() => {setWriteRevoked(true);refresh()}} onLink={href => {
              const route = knowledgeRoute(href)
              if (!route) return false
              navigate(route)
              return true
            }} />
        </Suspense>
      </div>
    </section>
    {selectedView === 'contents' && (query.trim() ?
      <SearchResults query={query} spaceIds={[space.id]} navigate={navigate} /> :
      <SpacePageList spaceId={space.id} trash={false} navigate={navigate} />)}
    {selectedView === 'trash' && <>
      <h2 className="wiki-space-trash-heading">空间回收站</h2>
      <SpacePageList spaceId={space.id} trash navigate={navigate} />
    </>}
    {menu?.kind === 'navigation' && <SidebarMenu anchor={menu.anchor} close={() => setMenu(undefined)} label="空间导航" items={[
      {id:'all', label:'全部资料', icon:<ArrowLeftIcon />, action:() => pick(() => navigate({}))},
      ...directoryViews.map(({id,label}) => ({id,label,checked:selectedView === id,action:() => pick(() => switchView(id))})),
    ]} />}
    {menu?.kind === 'actions' && <SpaceActionsMenu anchor={menu.anchor} space={space} label="空间操作"
      close={() => setMenu(undefined)} select={action => setDialog({space,action})} copy={() => void copy(space)}
      viewTrash={() => switchView('trash')} />}
    {menu?.kind === 'create' && <SidebarMenu anchor={menu.anchor} close={() => setMenu(undefined)} label="新建空间内容" items={[
      {id:'page', label:'页面', icon:<PlusIcon />, action:() => pick(() => setCreate(true))},
    ]} />}
    {dialog && <SpaceActionDialog dialog={dialog} close={() => setDialog(undefined)} onRemove={() => navigate({})} />}
    {create && <PageForm spaceId={space.id} close={() => setCreate(false)} saved={page => {
      setCreate(false)
      navigate({spaceId:space.id,pageId:page.id})
    }} />}
  </section>
}

function SpaceContents({spaceId, pageId, navigate, accountId}: {
  spaceId: string; pageId?: string; navigate: Navigate; accountId: string
}) {
  const {data:space,busy,error,refresh} = usePanel(signal => knowledgeApi.getSpace({spaceId}, {signal}))
  useEffect(() => {
    const update = () => void refresh(true)
    window.addEventListener(knowledgeDirectoryChanged, update)
    if (!pageId) window.addEventListener('focus', update)
    return () => {
      window.removeEventListener(knowledgeDirectoryChanged, update)
      window.removeEventListener('focus', update)
    }
  }, [pageId,refresh])
  if (!space) return <section className="knowledge-screen">
    <div className="wiki-crumb"><KnowledgeLink route={{}} navigate={navigate}><ArrowLeftIcon />资料空间</KnowledgeLink></div>
    {error && <h1>无法打开资料空间</h1>}
    <DirectoryState state={{busy,error,refresh}} />
  </section>
  return pageId ? <KnowledgePageView key={pageId} space={space} pageId={pageId} navigate={navigate} accountId={accountId} />
    : <SpaceHome space={space} navigate={navigate} refresh={() => void refresh(true)} />
}

export function KnowledgeSpaceView({route, navigate, accountId}: {
  route: KnowledgeRoute; navigate: Navigate; accountId: string
}) {
  return route.spaceId ? <SpaceContents key={route.spaceId} spaceId={route.spaceId} pageId={route.pageId}
    navigate={navigate} accountId={accountId} /> : <SpaceSearch navigate={navigate} />
}
