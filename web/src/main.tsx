import React, { lazy, Suspense, useEffect, useLayoutEffect, useRef, useState } from 'react'
import { createRoot } from 'react-dom/client'
import { createPortal } from 'react-dom'
import {
  Archive, ArrowDown, ArrowLeft, ArrowUp, File, Folder, History, House,
  List, LogOut, Monitor, MoreHorizontal, LayoutGrid, Pin, Palette, Database, Link2, Shield, Image, BookOpen, RotateCcw, Pause, SlidersHorizontal, PanelLeft, Paperclip, Plus, Search,
  Settings, Volume2, Square, SquarePen, Trash2, X, Reply, Clock, ChevronDown, ChevronRight,
} from 'lucide-react'
import { Code, ConnectError } from '@connectrpc/connect'
import { api, download, fileRequest, tokenKey } from './api'
import type { Account } from './rpc/clara/v1/accounts_pb'
import type { Channel } from './rpc/clara/v1/integrations_pb'
import type { ChatMessage, Conversation, Event, GetTimelineResponse, Goal, SearchHit, Turn } from './rpc/clara/v1/conversations_pb'
import type { Device, File as ClaraFile } from './rpc/clara/v1/workspace_pb'
import type { ListModelsResponse } from './rpc/clara/v1/models_pb'
import { AccountSettings, browserToken } from './account'
import { NavGroup, NavSearch } from './panels'
import { Switch } from './form-controls'
import { adminNav, adminPath, adminSection, pendingAdminLogin, rememberedAdminSection, type AdminSection } from './admin-route'
import { Integrations, channelLabel } from './integrations'
import { ClaraAction, TurnMode } from './rpc/clara/v1/conversations_pb'
import { isActiveTurn, Markdown, MessageActions, PlanPrompt, QuestionCard, TurnProcess } from './agent-timeline'
import { Appearance, Dialog, FilePicker, ModelPicker, SchedulePage, Storage, formatBytes, palette, useAutomations } from './workspace'
import { defaultChoice, resolveModelChoice, type ModelChoice } from './reasoning'
import { mobileNavigation, SidebarResize } from './sidebar-resize'
import './style.css'
import './agent-timeline.css'

document.documentElement.dataset.theme=localStorage.getItem('clara.theme') || 'dark'
document.documentElement.dataset.accent=localStorage.getItem('clara.accent') || 'pink'

const viewport=window.visualViewport
if(viewport){
  const updateViewport=()=>{
    if(viewport.scale===1&&viewport.height<window.innerHeight){
      document.documentElement.style.setProperty('--visible-height',viewport.height+'px')
    }else{
      document.documentElement.style.removeProperty('--visible-height')
    }
  }
  viewport.addEventListener('resize',updateViewport)
  updateViewport()
}

const AdminPage=lazy(()=>import('./admin').then(module=>({default:module.AdminPage})))
const ProposalCard = lazy(() => import('./proposal-card'))

type Page = 'chat' | 'settings' | 'files' | 'archive' | 'schedule'
const settingsSections=[
  ['general','常规',Settings],['appearance','外观',Palette],['account','账号与安全',Shield],
  ['archive','已归档的聊天',Archive],['voice','语音',Volume2],['storage','存储',Database],
  ['channels','渠道',Link2],['devices','设备',Monitor],
] as const
type Section = typeof settingsSections[number][0]
const pageNames:Record<Page,string>={chat:'Clara Cloud',settings:'设置',files:'资料空间',archive:'设置',schedule:'定时任务'}
type AgentKind='clara'|'chat'

function modelChoiceKey(account:string,kind:AgentKind) {
  return 'clara.model-choice.'+account+'.'+kind
}

function readModelChoice(account:string,kind:AgentKind):ModelChoice|undefined {
  try {
    const saved=JSON.parse(localStorage.getItem(modelChoiceKey(account,kind))??'null')
    if(typeof saved?.alias==='string' && typeof saved?.effort==='string')return {alias:saved.alias,effort:saved.effort}
  } catch {
    return undefined
  }
}

type ErrorHandler = (error: unknown) => void

function IconButton({ label, children, ...rest }: React.ButtonHTMLAttributes<HTMLButtonElement> & {label: string}) {
  return <button type="button" className="icon" title={label} aria-label={label} {...rest}>{children}</button>
}

function ClaraMark({ size = '', color = 'blue' }: {size?: string;color?:string}) {
  return <span className={'clara-mark ' + size} data-color={color} aria-hidden="true" />
}

function Login({ onLogin, notice }: {onLogin: (account: Account) => void; notice?:string}) {
  const [register, setRegister] = useState(false)
  const [busy, setBusy] = useState(false)
  const [methods, setMethods] = useState({registration:false, oidc:[] as string[]})
  useEffect(() => {void api.getAuthMethods({}).then(setMethods).catch(() => {})}, [])
  const [error, setError] = useState('')
  async function submit(event: React.FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const form = new FormData(event.currentTarget)
    const payload = {email: String(form.get('email')), password: String(form.get('password'))}
    setBusy(true)
    setError('')
    try {
      const result = register ? await api.register(payload) : await api.login(payload)
      if (!result.account) throw new Error('无法读取账号')
      sessionStorage.removeItem(tokenKey)
      localStorage.setItem(tokenKey, result.token)
      onLogin(result.account)
    } catch (reason) { setError(errorMessage(reason)) } finally { setBusy(false) }
  }
  return <main className="login">
    <form onSubmit={submit} className="login-card">
      <ClaraMark size="large" />
      <h1>Clara Cloud</h1>
      <p>{register ? '创建你的 Clara Cloud 账号' : '登录你的工作空间'}</p>
      <label>邮箱<input type="email" name="email" required autoComplete="username" /></label>
      <label>密码<input type="password" name="password" required autoComplete={register ? 'new-password' : 'current-password'} /></label>
      {(error||notice) && <div role="alert" className="error">{error||notice}</div>}
      <button className="primary" disabled={busy}>{register ? '注册' : '登录'}</button>
      {methods.registration && <button type="button" className="plain" onClick={() => {setRegister(!register); setError('')}}>{register ? '已有账号？登录' : '没有账号？注册'}</button>}
      {!register && methods.oidc.map(name => <a className="chip" key={name} href={'/oidc/' + encodeURIComponent(name) + '/start'} onClick={() => {
        const path = location.pathname
        if (path === '/admin' || adminSection(path)) sessionStorage.setItem(pendingAdminLogin, path)
        else sessionStorage.removeItem(pendingAdminLogin)
      }}>通过 {name} 登录</a>)}
    </form>
  </main>
}

function errorMessage(error: unknown) {
  if (error instanceof ConnectError) return error.code === Code.Unauthenticated ? '登录信息无效或已过期' : error.rawMessage
  return error instanceof Error ? error.message : '请求失败'
}

function Shell({ account, setAccount, workspaceHash, updateWorkspace, admin, openAdmin, leaveAdmin }: {
  account: Account
  setAccount: (value: Account | undefined) => void
  workspaceHash: string
  updateWorkspace: (id: string) => void
  admin?:AdminSection
  openAdmin: (section:AdminSection) => void
  leaveAdmin: () => void
}) {
  const [conversations, setConversations] = useState<Conversation[]>([])
  const [active, setActive] = useState(() => new URLSearchParams(workspaceHash.slice(1)).get('chat') ?? '')
  const [workspacePage, setPage] = useState<Page>('chat')
  const page=admin?'settings':workspacePage
  const [section,setSection]=useState<Section>('general')
  const [settingsTerm,setSettingsTerm]=useState('')
  const [images,setImages]=useState(false)
  const [fileAction,setFileAction]=useState(0)
  const [scheduleID,setScheduleID]=useState('')
  const [taskDraft,setTaskDraft]=useState<{title:string;expression:string;prompt:string;id?:string;enabled?:boolean}>()
  const [catalog,setCatalog]=useState<ListModelsResponse>()
  const [modelChoices,setModelChoices]=useState(()=>({
    clara:readModelChoice(account.id,'clara'),
    chat:readModelChoice(account.id,'chat'),
  }))
  const [savingModel,setSavingModel]=useState(false)
  const [rowMenu,setRowMenu]=useState('')
  const [rowAnchor,setRowAnchor]=useState({top:0,left:0})
  const recentMenu=useRef<HTMLDivElement>(null)
  const [renameItem,setRenameItem]=useState<Conversation>()
  const [scheduleTerm,setScheduleTerm]=useState('')

  const [drawer, setDrawer] = useState(false)
  const [sidebar, setSidebar] = useState(true)
  const [profile, setProfile] = useState(false)
  const [search, setSearch] = useState(false)
  const [error, setError] = useState('')
  const [initialSend, setInitialSend] = useState(false)
  const navButton = useRef<HTMLButtonElement>(null)
  const draftId = useRef('')
  const clara = conversations.find(item => item.clara)
  const current = conversations.find(item => item.id === active)
  const kind=current?.clara?'clara':'chat'
  const conversationChoice=current ? {alias:current.modelAlias,effort:current.reasoningEffort} : defaultChoice
  const modelChoice=resolveModelChoice(modelChoices[kind]??conversationChoice,catalog)
  const report: ErrorHandler = reason => setError(errorMessage(reason))
  const schedule=useAutomations(page==='schedule',report)
  const catalogRequest=useRef<AbortController>(null)
  const showingAdmin=!!admin
  const refreshCatalog=()=>{
    catalogRequest.current?.abort()
    const controller=new AbortController()
    catalogRequest.current=controller
    const {signal}=controller
    void api.listModels({}, {signal}).then(value=>{
      if(!signal.aborted)setCatalog(value)
    }).catch(reason=>{if(!signal.aborted)report(reason)})
  }
  useEffect(()=>{
    if(!showingAdmin)refreshCatalog()
    return ()=>catalogRequest.current?.abort()
  },[showingAdmin])

  async function refresh() {
    const result = await api.listConversations({})
    setConversations(result.conversations)
  }

  useEffect(() => { void refresh().catch(report) }, [])
  useEffect(() => {
    const close = (event: KeyboardEvent) => {
      if (event.key === 'Escape') {
        setDrawer(false)
        setProfile(false)
        setSearch(false)
        setRowMenu('')
      }
    }
    const narrow=matchMedia(mobileNavigation)
    const closeDesktopDrawer=(event:MediaQueryListEvent)=>{if(!event.matches)setDrawer(false)}
    window.addEventListener('keydown', close)
    narrow.addEventListener('change',closeDesktopDrawer)
    return ()=>{
      window.removeEventListener('keydown',close)
      narrow.removeEventListener('change',closeDesktopDrawer)
    }
  }, [])
  useEffect(()=>{
    if(!rowMenu)return
    const close=()=>setRowMenu('')
    const outside=(event:PointerEvent)=>{
      const target=event.target as HTMLElement
      if(!recentMenu.current?.contains(target)&&!target.closest('.recent-row .icon'))close()
    }
    document.addEventListener('pointerdown',outside)
    window.addEventListener('resize',close)
    window.addEventListener('scroll',close,true)
    return ()=>{
      document.removeEventListener('pointerdown',outside)
      window.removeEventListener('resize',close)
      window.removeEventListener('scroll',close,true)
    }
  },[rowMenu])

  function choose(next: Page, id = '') {
    setDrawer(false)
    setProfile(false)
    setRowMenu('')
    if (admin) leaveAdmin()
    setPage(next)
    if (next==='chat') {
      setActive(id)
      updateWorkspace(id)
    }
  }

  async function openClara() {
    try {
      if (clara) return choose('chat', clara.id)
      const result = await api.createConversation({clara:true})
      if (!result.conversation) throw new Error('无法创建 Clara')
      setConversations(items => [result.conversation!, ...items.filter(item => !item.clara)])
      choose('chat', result.conversation.id)
    } catch (reason) { report(reason) }
  }

  async function changeModel(value:ModelChoice) {
    if(savingModel)return
    setModelChoices(choices=>({...choices,[kind]:value}))
    try {localStorage.setItem(modelChoiceKey(account.id,kind),JSON.stringify(value))} catch { /* Retain the selection in memory. */ }
    if(current) {
      setSavingModel(true)
      try {
        await api.setConversationPresentation({id:current.id,modelAlias:value.alias,reasoningEffort:value.effort})
        setConversations(items=>items.map(item=>item.id===current.id ? {...item,modelAlias:value.alias,reasoningEffort:value.effort} : item))
      } catch(reason) {
        refreshCatalog()
        report(reason)
        throw reason
      } finally {
        setSavingModel(false)
      }
    }
  }

  async function start(text: string, paths: string[], requestId: string) {
    setInitialSend(true)
    try {
      if (!draftId.current) {
        const result = await api.createConversation({})
        if (!result.conversation) throw new Error('无法创建聊天')
        draftId.current = result.conversation.id
      }
      const id = draftId.current
      await api.sendMessage({id, text, requestId, attachmentPaths:paths, modelSelection:modelChoice})
      draftId.current = ''
      await refresh()
      choose('chat',id)
    } catch (reason) { report(reason); throw reason } finally { setInitialSend(false) }
  }

  async function logout() {
    try { await api.logout({}) } catch (reason) {
      if (ConnectError.from(reason).code !== Code.Unauthenticated) return report(reason)
    }
    if (sessionStorage.getItem(tokenKey)) sessionStorage.removeItem(tokenKey)
    else localStorage.removeItem(tokenKey)
    setAccount(undefined)
  }

  function toggleSidebar() {
    if (matchMedia(mobileNavigation).matches) setDrawer(!drawer)
    else setSidebar(!sidebar)
  }

  function openSetting(value:Section) {
    setSection(value)
    choose(value==='archive'?'archive':'settings')
  }
  async function updateRow(item:Conversation, action:'pin'|'archive'|'delete') {
    try {
      if(action==='delete' && !confirm('永久删除这段聊天？'))return
      if(action==='delete')await api.deleteConversation({id:item.id})
      if(action==='archive')await api.updateConversation({id:item.id,archived:true})
      if(action==='pin')await api.setConversationPresentation({id:item.id,pinned:!item.pinned})
      if(action!=='pin' && item.id===active)choose('chat')
      setRowMenu('')
      await refresh()
    } catch(reason){report(reason)}
  }
  const inSettings=page==='settings'||page==='archive'
  const newTask=()=>{setDrawer(false);setTaskDraft({title:'',expression:'',prompt:''})}

  return <div className={'shell ' + (!sidebar ? 'collapsed ' : '') + (drawer ? 'drawer-open' : '')} data-page={page}>
    {drawer && <button className="veil" aria-label="关闭导航" onClick={() => {setDrawer(false); navButton.current?.focus()}} />}
    <div className="navigation">
      <nav className="rail" aria-label="主导航">
        <IconButton label="主页" aria-current={page==='chat'?'page':undefined} onClick={() => choose('chat',admin?active:'')}><House /></IconButton>
        <IconButton label="资料空间" aria-current={page==='files'?'page':undefined} onClick={() => choose('files')}><BookOpen /></IconButton>
        <IconButton label="定时任务" aria-current={page==='schedule'?'page':undefined} onClick={() => choose('schedule')}><Clock /></IconButton>
        <div className="rail-spacer" />
        <IconButton label="设置" aria-current={inSettings?'page':undefined} onClick={() => openSetting('general')}><Settings /></IconButton>
        <button className="avatar" aria-label="账号菜单" aria-expanded={profile} onClick={() => setProfile(!profile)}>{account.email.slice(0,2).toUpperCase()}</button>
      </nav>
      <aside id="workspace-sidebar" className="sidebar" aria-label={inSettings ? '设置导航' : pageNames[page]+'导航'}>
        <div className="sidebar-heading">
          <strong>{pageNames[page]}</strong>
          {page==='chat' && <IconButton label="搜索聊天" onClick={() => {setSearch(true); setDrawer(false)}}><Search /></IconButton>}
          <IconButton label="收起侧栏" onClick={toggleSidebar}><PanelLeft /></IconButton>
        </div>
        {inSettings ? <div className="nav-content">
          <NavSearch label="搜索设置" value={settingsTerm} change={setSettingsTerm} />
          <NavGroup title="个人" items={settingsSections} term={settingsTerm} selected={admin?undefined:section} choose={key=>openSetting(key as Section)} />
          {account.admin && <NavGroup title="后台管理" items={adminNav} term={settingsTerm} selected={admin} choose={key=>{
            setDrawer(false)
            setSearch(false)
            setProfile(false)
            openAdmin(key as AdminSection)
            requestAnimationFrame(()=>document.querySelector<HTMLElement>('.admin-content h1')?.focus({preventScroll:true}))
          }} />}
        </div> : page==='files' ? <div className="nav-content">
          <button className="nav-row" onClick={()=>{setDrawer(false);setFileAction(value=>value+1)}}><Plus />创建</button>
          <div className="nav-caption">资料空间</div>
          <button className={'nav-row '+(!images?'selected':'')} onClick={()=>{setImages(false);setDrawer(false)}}><BookOpen />全部</button>
          <button className={'nav-row '+(images?'selected':'')} onClick={()=>{setImages(true);setDrawer(false)}}><Image />图像</button>
        </div> : page==='schedule' ? <div className="nav-content">
          <button className="nav-row" onClick={newTask}><Plus />新建任务</button>
          {!!schedule.items.length && <label className="sidebar-search"><Search /><input aria-label="搜索任务" placeholder="搜索任务" value={scheduleTerm} onChange={event=>setScheduleTerm(event.target.value)} /></label>}
          {!schedule.items.length && <p className="nav-caption">没有已安排的任务</p>}
          {schedule.items.filter(item=>item.title.toLowerCase().includes(scheduleTerm.trim().toLowerCase())).map(item=>
            <button className={'nav-row '+(scheduleID===item.id?'selected':'')} key={item.id} onClick={()=>{setScheduleID(item.id);setDrawer(false)}}><Clock />{item.title}</button>)}
        </div> : <>
          <div className="nav-shortcuts">
            <button className="nav-row" onClick={() => choose('chat')}><SquarePen />新聊天</button>
            <button className={'nav-row ' + (current?.clara ? 'selected' : '')} onClick={() => void openClara()}><ClaraMark color={clara?.color} />{clara?.title ?? 'Clara'}</button>
          </div>
          <div className="nav-content">
            <div className="nav-caption recent-heading"><span>最近</span><IconButton label="新聊天" onClick={()=>choose('chat')}><SquarePen /></IconButton></div>
            {conversations.filter(item => !item.clara && !item.archived).map(item =>
              <div key={item.id} className={'recent-row '+(item.id===active?'selected':'')} data-open={rowMenu===item.id}>
                <button className="conversation-link" onClick={() => choose('chat', item.id)}>{item.title}</button>
                {item.pinned && <Pin className="pin-indicator" />}
                <IconButton label={'会话选项 '+item.title} aria-expanded={rowMenu===item.id} onClick={event=>{
                  const anchor=event.currentTarget.getBoundingClientRect()
                  setRowAnchor({top:Math.max(8,Math.min(anchor.bottom,innerHeight-164)),left:Math.min(anchor.left,innerWidth-168)})
                  setRowMenu(rowMenu===item.id?'':item.id)
                }}><MoreHorizontal /></IconButton>
                {rowMenu===item.id && createPortal(<div ref={recentMenu} className="recent-menu" style={rowAnchor}>
                  <button className="nav-row" onClick={()=>{setRowMenu('');setRenameItem(item)}}><SquarePen />重命名</button>
                  <button className="nav-row" onClick={()=>void updateRow(item,'pin')}><Pin />{item.pinned?'取消置顶':'置顶'}</button>
                  <button className="nav-row" onClick={()=>void updateRow(item,'archive')}><Archive />归档</button>
                  <button className="nav-row danger" onClick={()=>void updateRow(item,'delete')}><Trash2 />删除</button>
                </div>,document.body)}
              </div>)}
          </div>
        </>}
      </aside>
      <SidebarResize />
    </div>
    {profile && <div className="profile-menu">
      <strong>{account.email}</strong>
      {sessionStorage.getItem(tokenKey) && <small className="subtle">代登录会话</small>}
      <button className="nav-row" onClick={() => openSetting('general')}><Settings />设置</button>
      <button className="nav-row" onClick={() => void logout()}><LogOut />退出登录</button>
    </div>}
    <main className="main" inert={drawer}>
      <header className="topbar">
        <button type="button" className="icon nav-open" ref={navButton} title="展开导航" aria-label="展开导航" onClick={toggleSidebar}><PanelLeft /></button>
        
        <span className="topbar-title">{page==='chat' ? (current?.clara ? '' : current?.title) : pageNames[page]}</span>
        <div className="topbar-spacer" />
        {!current && page==='chat' && <IconButton label="搜索聊天" onClick={() => setSearch(true)}><Search /></IconButton>}
        <div id="chat-actions" hidden={page!=='chat'} />
      </header>
      {admin && <Suspense fallback={<section className="page-content settings-content" role="status">正在读取后台…</section>}><AdminPage section={admin} currentAccount={account.id} onAccount={setAccount} /></Suspense>}
      {!admin && page === 'settings' && <SettingsPage key={section} section={section} openFiles={()=>choose('files')} clara={clara} refresh={refresh} report={report} />}
      {page === 'files' && <FilesPage report={report} images={images} createAction={fileAction} />}
      {page==='schedule' && <SchedulePage item={schedule.items.find(item=>item.id===scheduleID)} draft={taskDraft} edit={setTaskDraft} close={()=>setTaskDraft(undefined)} pick={setScheduleID} refresh={schedule.refresh} report={report} />}
      {page === 'archive' && <section className="page-content"><h1>已归档的聊天</h1>
        {conversations.filter(item => item.archived).map(item => <div className="setting-row" key={item.id}>
          <button className="plain" onClick={() => choose('chat', item.id)}>{item.title}</button>
          <button className="chip" onClick={() => void api.updateConversation({id:item.id,archived:false}).then(refresh).catch(report)}>恢复</button>
        </div>)}
      </section>}
      <div className="chat-workspace" hidden={page!=='chat'}>{current ?
        <Chat key={current.id} conversation={current} refresh={refresh} goHome={() => choose('chat')} openConversation={id => choose('chat',id)} catalog={catalog} choice={modelChoice} changeModel={changeModel} savingModel={savingModel} refreshCatalog={refreshCatalog} report={report} /> :
        active ? <div className="empty-main"><p>正在读取会话</p><button className="chip" onClick={() => choose('chat')}>返回主页</button></div> :
          <section className="home">
            <h1>我们要做什么？</h1>
            <div className="home-compose"><Composer onSend={start} catalog={catalog} choice={modelChoice} refreshCatalog={refreshCatalog} changeModel={changeModel} report={report} busy={initialSend||savingModel} placeholder="交给 Clara Cloud" onFile={file => uploadAttachment(file).catch(reason => {report(reason);throw reason})} />
              <div className="composer-tray"><button className="plain" onClick={() => choose('files')}><Folder />文件</button><button className="plain" onClick={() => void openClara()}><ClaraMark />常驻 Clara</button></div>
            </div>
          </section>}</div>
    </main>
    {error && <div className="toast" role="alert"><span>{error}</span><IconButton label="关闭错误" onClick={() => setError('')}><X /></IconButton></div>}
    {renameItem && <Dialog title="重命名会话" close={()=>setRenameItem(undefined)}><form className="work-form" onSubmit={event=>{
      event.preventDefault()
      const title=String(new FormData(event.currentTarget).get('title'))
      void api.updateConversation({id:renameItem.id,title}).then(refresh).then(()=>setRenameItem(undefined)).catch(report)
    }}><input aria-label="会话名称" name="title" defaultValue={renameItem.title} required maxLength={120} /><button className="primary">保存</button></form></Dialog>}
    {search && <SearchDialog close={() => setSearch(false)} open={id => {setSearch(false); choose('chat', id)}} />}
  </div>
}

function Composer({ onSend, busy, placeholder, reply, clearReply, stop, onFile, catalog, choice, changeModel, refreshCatalog, report, planPrompt, focusRequest }: {
  onSend: (text: string, paths: string[], requestId: string) => Promise<void>; busy?: boolean; placeholder: string; reply?: ChatMessage;
  clearReply?: () => void; stop?: () => void; onFile?: (file: File) => Promise<string>
  catalog?:ListModelsResponse; choice:ModelChoice; changeModel:(choice:ModelChoice)=>Promise<void>; refreshCatalog:()=>void; report:ErrorHandler
  planPrompt?: React.ReactNode; focusRequest?: number
}) {
  const [value, setValue] = useState('')
  const [sending, setSending] = useState(false)
  const [attachments, setAttachments] = useState<{path:string;name:string}[]>([])
  const requestId = useRef('')
  const [uploading, setUploading] = useState(false)
  const input = useRef<HTMLTextAreaElement>(null)
  const uploader = useRef<HTMLInputElement>(null)
  const [addMenu,setAddMenu]=useState(false)
  const [filePicker,setFilePicker]=useState(false)
  const addAnchor=useRef<HTMLDivElement>(null)
  useLayoutEffect(() => {
    if (focusRequest) input.current?.focus()
  }, [focusRequest])
  useEffect(()=>{
    if(!addMenu)return
    const close=(event:PointerEvent)=>{if(!addAnchor.current?.contains(event.target as Node))setAddMenu(false)}
    const key=(event:KeyboardEvent)=>{if(event.key==='Escape')setAddMenu(false)}
    document.addEventListener('pointerdown',close)
    document.addEventListener('keydown',key)
    return()=>{document.removeEventListener('pointerdown',close);document.removeEventListener('keydown',key)}
  },[addMenu])
  useEffect(() => {
    if (!input.current) return
    input.current.style.height = 'auto'
    input.current.style.height = Math.min(144, input.current.scrollHeight) + 'px'
  }, [value])
  async function send() {
    if ((!value.trim() && !attachments.length) || sending || busy || uploading) return
    requestId.current ||= crypto.randomUUID()
    setSending(true)
    try { await onSend(value, attachments.map(file => file.path), requestId.current); setValue('');setAttachments([]);requestId.current='' } catch { /* The caller displays the error. */ } finally { setSending(false) }
  }
  return <>{planPrompt && <div className="plan-composer">
    {planPrompt}<ModelPicker catalog={catalog} choice={choice} change={changeModel} refresh={refreshCatalog} />
  </div>}
  <form className="composer" hidden={!!planPrompt} onSubmit={event => {event.preventDefault(); void send()}}>
    {reply && <div className="quote-preview"><Reply /><span>{(reply.proposal?.markdown ?? reply.text).slice(0, 120)}</span><IconButton label="取消引用" onClick={clearReply}><X /></IconButton></div>}
    {attachments.length>0 && <div className="composer-attachments">{attachments.map(file => <div className="attachment-chip" key={file.path}><File /><span>{file.name}</span><IconButton label={'移除 ' + file.name} onClick={() => {
      requestId.current=''
      setAttachments(items => items.filter(item => item.path !== file.path))
    }}><X /></IconButton></div>)}</div>}
    <textarea ref={input} value={value} rows={1} placeholder={placeholder} aria-label={placeholder} onChange={event => {requestId.current='';setValue(event.target.value)}}
      onKeyDown={event => {if (event.key === 'Enter' && !event.shiftKey && !event.nativeEvent.isComposing) {event.preventDefault(); void send()}}} />
    <div className="composer-tools">
      {onFile && <><div className="add-anchor" ref={addAnchor}><IconButton label="添加内容" aria-expanded={addMenu} onClick={()=>setAddMenu(!addMenu)} disabled={uploading || attachments.length >= 10}><Plus /></IconButton>
        {addMenu && <div className="add-popover"><button type="button" className="nav-row" onClick={()=>{setAddMenu(false);uploader.current?.click()}}><Paperclip />添加照片和文件 <small>从设备上传</small></button>
          <button type="button" className="nav-row" onClick={()=>{setAddMenu(false);setFilePicker(true)}}><BookOpen />从资料空间添加</button></div>}
        </div>
        <input type="file" hidden ref={uploader} onChange={event => {
          const file = event.target.files?.[0]
          event.target.value = ''
          if (!file) return
          setUploading(true)
          void onFile(file).then(path => {requestId.current='';setAttachments(items => [...items,{path,name:file.name}])}).catch(() => {}).finally(() => setUploading(false))
        }} /></>}
      <span className="composer-spacer" />
      <ModelPicker catalog={catalog} choice={choice} change={changeModel} refresh={refreshCatalog} />
      {stop && <IconButton label="停止回复" onClick={stop}><Square size={16} /></IconButton>}
      <button type="submit" className="send" aria-label="发送消息" disabled={(!value.trim() && !attachments.length) || sending || busy || uploading}><ArrowUp /></button>
    </div>
  </form>{filePicker && <FilePicker close={()=>setFilePicker(false)} report={report} pick={file=>{
    requestId.current=''
    setAttachments(items=>items.some(item=>item.path===file.path)?items:[...items,{path:file.path,name:file.path.split('/').at(-1) || file.path}])
  }} />}</>
}

type Timeline = Pick<GetTimelineResponse, 'messages' | 'turns' | 'hasOlder'> & {events: Event[]; planMode?: boolean}

function mergeEvents(first: Event[], second: Event[]) {
  const bySequence = new Map([...first, ...second].map(event => [event.sequence, event]))
  return [...bySequence.values()].sort((a, b) => a.sequence < b.sequence ? -1 : 1)
}

function useTimeline(id: string) {
  const [timeline, setTimeline] = useState<Timeline>({messages: [], turns: [], events: [], hasOlder: false})
  const [online, setOnline] = useState(true)
  const [paging, setPaging] = useState(false)
  const didPage = useRef(false)
  const loading = useRef(false)

  function setFeedback(message: string, disliked: boolean) {
    setTimeline(previous => ({...previous, messages: previous.messages.map(item => item.id === message ? {...item, disliked} : item)}))
  }

  useEffect(() => {
    const controller = new AbortController()
    const { signal } = controller
    let cursor = 0n
    async function snapshot() {
      const value = await api.getTimeline({id}, {signal})
      setTimeline(previous => {
        const first = value.messages[0]?.sequence
        const gap = first !== undefined && previous.messages.length > 0 && first > previous.messages.at(-1)!.sequence
          && value.hasOlder && value.messages.length === 500
        const older = first !== undefined && !gap ? previous.messages.filter(item => item.sequence < first) : []
        const freshTurns = new Set(value.turns.map(turn => turn.id))
        const olderTurnIDs = new Set(older.map(message => message.turnId))
        const olderTurns = previous.turns.filter(turn => olderTurnIDs.has(turn.id) && !freshTurns.has(turn.id))
        const oldEvents = previous.events.filter(event => olderTurnIDs.has(event.turnId) && !freshTurns.has(event.turnId) && event.kind !== 'text.delta')
        return {messages: [...older, ...value.messages], turns: [...value.turns, ...olderTurns],
          events: mergeEvents(oldEvents, value.process), hasOlder: didPage.current && !gap ? previous.hasOlder : value.hasOlder,
          planMode: value.planMode}
      })
      cursor = value.cursor
    }
    async function watch() {
      while (!signal.aborted) {
        try {
          await snapshot()
          setOnline(true)
          for await (const item of api.watchConversation({id, after:cursor}, {signal})) {
            const event = item.event
            if (!event || event.sequence <= cursor) continue
            if (event.kind === 'state' || event.kind === 'message' || event.kind === 'mode') await snapshot()
            else {
              cursor = event.sequence
              if (event.kind === 'feedback') {
                const feedback: {id: string; disliked: boolean} = JSON.parse(event.text)
                setFeedback(feedback.id, feedback.disliked)
                continue
              }
              setTimeline(previous => {
                const clearsDraft = event.kind === 'step' || event.kind === 'progress' || event.kind === 'resume'
                const events = clearsDraft ? previous.events.filter(item => item.turnId !== event.turnId || item.kind !== 'text.delta') : previous.events
                return {...previous, events: [...events, event]}
              })
            }
          }
        } catch (reason) {
          if (signal.aborted) return
          setOnline(false)
          const code = ConnectError.from(reason).code
          if (code === Code.Unauthenticated || code === Code.NotFound) return
        }
        await new Promise(resolve => setTimeout(resolve, 600))
      }
    }
    void watch()
    return () => controller.abort()
  }, [id])

  async function loadOlder(beforeUpdate: () => void) {
    const before = timeline.messages[0]?.sequence
    if (!before || loading.current) return
    loading.current = true
    setPaging(true)
    try {
      const value = await api.getTimeline({id, before})
      beforeUpdate()
      didPage.current = true
      setTimeline(previous => {
        const first = previous.messages[0]?.sequence ?? before
        const currentTurns = new Set(previous.turns.map(turn => turn.id))
        return {...previous, messages: [...value.messages.filter(item => item.sequence < first), ...previous.messages],
          turns: [...previous.turns, ...value.turns.filter(turn => !currentTurns.has(turn.id))],
          events: mergeEvents(value.process.filter(event => event.kind !== 'text.delta'), previous.events), hasOlder: value.hasOlder}
      })
    } finally {
      loading.current = false
      setPaging(false)
    }
  }
  return {...timeline, online, paging, loadOlder, setFeedback}
}

function Chat({ conversation, refresh, goHome, openConversation, catalog, choice, changeModel, savingModel, refreshCatalog, report }: {
  conversation: Conversation; refresh: () => Promise<void>; goHome: () => void; openConversation: (id:string) => void; catalog?:ListModelsResponse; refreshCatalog:()=>void; report: ErrorHandler
  choice:ModelChoice; changeModel:(choice:ModelChoice)=>Promise<void>; savingModel:boolean
}) {
  const {messages, turns, events, online, hasOlder, paging, loadOlder, planMode: timelineMode, setFeedback} = useTimeline(conversation.id)
  const [showDetails, setShowDetails] = useState<boolean>()
  const [bubble, setBubble] = useState<Record<string, boolean>>({})
  const [panel, setPanel] = useState(false)
  const [reply, setReply] = useState<ChatMessage>()
  const [menu, setMenu] = useState(false)
  const [devices, setDevices] = useState<Device[]>([])
  const [channels, setChannels] = useState<Channel[]>([])
  const [speechEnabled, setSpeechEnabled] = useState(false)
  const [rename, setRename] = useState(false)
  const [customize,setCustomize]=useState(false)
  const [goalOpen, setGoalOpen] = useState(false)
  const [goal, setGoal] = useState<Goal>()
  const [awayFromLatest, setAwayFromLatest] = useState(false)
  const [dismissedPlan, setDismissedPlan] = useState('')
  const [approving, setApproving] = useState(false)
  const [focusRequest, setFocusRequest] = useState(0)
  useEffect(() => {void api.getGoal({id:conversation.id}).then(value => setGoal(value.goal)).catch(() => {})}, [conversation.id, turns])
  const scroll = useRef<HTMLDivElement>(null)
  const pinned = useRef(true)
  const scrollPosition = useRef(0)
  const pageAnchor = useRef<{node: HTMLElement; offset: number}>(null)
  const running = turns.find(isActiveTurn)
  const outputs = messages.filter(message => message.role === 'attachment').slice(-4)
  const planMode = timelineMode ?? conversation.planMode
  const latest = messages.at(-1)
  const proposalTurn = latest?.proposal && turns.find(turn => turn.id === latest.turnId)
  const proposal = !conversation.clara && !conversation.archived && planMode && !running && online
    && latest?.proposal && proposalTurn && proposalTurn.mode === TurnMode.PLAN && proposalTurn.state === 'completed'
    && dismissedPlan !== latest.id && !sessionStorage.getItem('clara.plan.dismissed.' + latest.id) ? latest : undefined

  useLayoutEffect(() => {
    const node = scroll.current
    const anchor = pageAnchor.current
    if (node && anchor?.node.isConnected) {
      node.scrollTop += anchor.node.getBoundingClientRect().top - anchor.offset
    } else if (node && pinned.current) {
      node.scrollTop = node.scrollHeight
      scrollPosition.current = node.scrollTop
    }
    pageAnchor.current = null
  }, [messages, events, turns, proposal?.id])

  useEffect(() => {
    const node = scroll.current
    if (!node || conversation.clara) return
    const resize = new ResizeObserver(() => {
      if (!pinned.current) return
      node.scrollTop = node.scrollHeight
      scrollPosition.current = node.scrollTop
    })
    resize.observe(node)
    return () => resize.disconnect()
  }, [conversation.clara])
  useEffect(() => {
    if (panel) {
      void api.listDevices({}).then(value => setDevices(value.devices)).catch(report)
      void api.listChannels({}).then(value => setChannels(value.channels)).catch(report)
    }
  }, [panel])

  useEffect(() => {void api.getSpeech({}).then(value => setSpeechEnabled(value.voices.length > 0)).catch(() => {})}, [])

  function jumpToLatest() {
    pinned.current = true
    setAwayFromLatest(false)
    if (scroll.current) {
      scroll.current.scrollTop = scroll.current.scrollHeight
      scrollPosition.current = scroll.current.scrollTop
    }
  }

  function readOlder() {
    void loadOlder(() => {
      const top = scroll.current?.getBoundingClientRect().top
      if (top === undefined || conversation.clara) return
      const rows = scroll.current!.querySelectorAll<HTMLElement>('[data-timeline-message]')
      const node = Array.from(rows).find(row => row.getBoundingClientRect().bottom > top)
      if (node) pageAnchor.current = {node, offset: node.getBoundingClientRect().top}
    }).catch(report)
  }

  async function send(text: string, paths: string[], requestId: string) {
    try {
      await api.sendMessage({id:conversation.id, text, replyTo:reply?.id ?? '', requestId, attachmentPaths:paths, modelSelection:choice})
      setReply(undefined)
      jumpToLatest()
      await refresh()
    } catch (reason) {report(reason); throw reason}
  }

  function dismissProposal(message: ChatMessage, revise = false) {
    sessionStorage.setItem('clara.plan.dismissed.' + message.id, '1')
    setDismissedPlan(message.id)
    if (revise) setFocusRequest(value => value + 1)
  }

  async function approvePlan(message: ChatMessage) {
    if (approving || savingModel) return
    setApproving(true)
    try {
      await api.approvePlan({id: conversation.id, messageId: message.id, modelSelection:choice})
      dismissProposal(message)
      setReply(undefined)
      jumpToLatest()
      await refresh()
    } catch (reason) {report(reason)} finally {setApproving(false)}
  }

  async function branch(messageId?: string) {
    try {
      const value = await api.branchConversation({id: conversation.id, messageId})
      await refresh()
      setMenu(false)
      if (value.conversation) openConversation(value.conversation.id)
    } catch (reason) {report(reason)}
  }

  async function archive() {
    try { await api.updateConversation({id:conversation.id, archived:!conversation.archived}); await refresh(); setMenu(false) } catch (reason) {report(reason)}
  }

  async function remove() {
    if (!confirm('永久删除这段聊天？')) return
    try { await api.deleteConversation({id:conversation.id}); goHome(); await refresh() } catch (reason) {report(reason)}
  }

  async function attach(file: File) {
    return uploadAttachment(file).catch(reason => {report(reason);throw reason})
  }

  const processes = new Map<string, Event[]>()
  for (const event of events) {
    const group = processes.get(event.turnId) ?? []
    group.push(event)
    processes.set(event.turnId, group)
  }

  function process(turn: Turn, finalText?: string) {
    const group = processes.get(turn.id) ?? []
    const latestDelivery = group.findLast(item => item.kind === 'channel.interrupted' || item.kind === 'channel.retry')
    const delivery = latestDelivery?.kind === 'channel.interrupted' ? latestDelivery : undefined
    const notices = <>
      {turn.error && <p className="error">{turn.error}</p>}
      {turn.requiresConfirmation && <button className="chip" onClick={() => {
        if (confirm('确认已核对上一次操作的结果？确认后可以发送新消息继续。')) {
          void api.confirmInterruptedTurn({id:conversation.id,turnId:turn.id}).catch(report)
        }
      }}>已核对，允许继续</button>}
      {delivery && <div><p className="error">{delivery.text}</p><button className="chip" onClick={() => {
        if (confirm('确认渠道没有收到这条回复，再重新发送？')) {
          void api.retryChannelDelivery({id:conversation.id,turnId:turn.id}).catch(report)
        }
      }}>重新发送渠道回复</button></div>}
    </>
    if (!conversation.clara) {
      return <TurnProcess key={turn.id} turn={turn} events={group} finalText={finalText} conversation={conversation.id} notices={notices} report={report} />
    }
    const visible = bubble[turn.id] ?? showDetails ?? (!conversation.hideDetails && isActiveTurn(turn))
    const details = group.filter(item => ['tool','resume','task','plan','step.text'].includes(item.kind))
    const lastStep = group.findLast(item => item.kind === 'step')
    const liveText = group.filter(item => item.kind === 'text.delta' && (!lastStep || item.sequence > lastStep.sequence)).map(item => item.text).join('')
    const pending = group.findLast(item => item.kind === 'question')
    const answered = group.findLast(item => item.kind === 'question.answered')
    const activeQuestion = pending && (!answered || answered.sequence < pending.sequence) && turn.id === running?.id
    if (!liveText && !details.length && !turn.error && !turn.requiresConfirmation && turn.id !== running?.id && !activeQuestion && !delivery) return null
    return <div className="process-wrap" key={turn.id}>
      {turn.id === running?.id && <div className="working"><span className="working-dot" />{turn.state === 'queued' ? '已加入队列' : '正在处理'}</div>}
      {(liveText || details.length > 0) && <button className="process-toggle" aria-expanded={visible} onClick={() => setBubble(items => ({...items,[turn.id]:!visible}))}>{visible ? <ChevronDown /> : <ChevronRight />}{visible ? '隐藏过程' : '查看过程'}</button>}
      {visible && <div className="process">
        {details.map(item => item.kind === 'step.text' ?
          <Markdown key={String(item.sequence)} text={item.text} /> :
          <div className="process-line" key={String(item.sequence)}><Clock />{item.kind === 'plan' ? '更新执行清单' : item.text}</div>)}
        {liveText && <Markdown text={liveText} />}
      </div>}
      {notices}
      {activeQuestion && <QuestionCard event={pending} conversation={conversation.id} report={report} />}
    </div>
  }

  async function control(action:ClaraAction) {
    if(action===ClaraAction.RESET && !confirm('重置 Clara 的模型上下文？聊天记录仍可查看。'))return
    try{await api.controlClara({id:conversation.id,action});setMenu(false);await refresh()}catch(reason){report(reason)}
  }

  const byTurn = new Map(turns.map(turn => [turn.id, turn]))
  const byMessage = new Map(messages.map(message => [message.id, message]))
  const finalMessages = new Map<string, string>()
  const lastMessages = new Map<string, string>()
  for (const message of messages) {
    if (!message.turnId) continue
    lastMessages.set(message.turnId, message.id)
    if (message.role === 'assistant' && !finalMessages.has(message.turnId)) finalMessages.set(message.turnId, message.id)
  }
  const timelineRows = messages.flatMap((message, i) => {
    const turn = byTurn.get(message.turnId)
    const final = turn && finalMessages.get(turn.id) === message.id
    const endOfUnfinished = turn && !conversation.clara && !finalMessages.has(turn.id) && lastMessages.get(turn.id) === message.id
    const created = new Date(Number(message.createdAt))
    const previous = new Date(Number(messages[i-1]?.createdAt ?? message.createdAt))
    const groupDate = i === 0 || previous.toDateString() !== created.toDateString() || (conversation.clara && +created - +previous > 30*60_000)
    const rows: React.ReactNode[] = []
    if (groupDate) rows.push(<time className="time" key={'date:' + message.id} dateTime={created.toISOString()}>
      {!conversation.clara && created.toDateString() === new Date().toDateString()
        ? '今天 ' + created.toLocaleTimeString('zh-CN', {hour: '2-digit', minute: '2-digit'})
        : new Intl.DateTimeFormat('zh-CN', {month:'long', day:'numeric', hour:'2-digit', minute:'2-digit'}).format(created)}
    </time>)
    if (final) rows.push(process(turn, message.text))
    rows.push(<Message key={message.id} message={message} quote={byMessage.get(message.replyTo)} onReply={() => {
      setReply(message)
      if (proposal) dismissProposal(proposal)
      if (!conversation.clara) setFocusRequest(value => value + 1)
    }} report={report} speechEnabled={speechEnabled} ordinary={!conversation.clara ? {
      branch: !running && message.role === 'assistant' ? () => void branch(message.id) : undefined,
      feedback: async disliked => {
        await api.setMessageFeedback({id: conversation.id, messageId: message.id, disliked})
        setFeedback(message.id, disliked)
      },
    } : undefined} />)
    if (endOfUnfinished) rows.push(process(turn))
    return rows
  })

  return <div className={'chat-layout ' + (conversation.clara ? 'clara-chat' : 'ordinary-chat') + (panel ? ' with-panel':'')} data-color={conversation.color}>
    <div className="floating-actions">
      {conversation.clara && <IconButton label={showDetails ? '隐藏会话过程' : '显示会话过程'} onClick={() => setShowDetails(showDetails === undefined ? true : !showDetails)}><List /></IconButton>}
      {conversation.clara && <IconButton label="Clara 详情" aria-pressed={panel} onClick={() => setPanel(!panel)}><SlidersHorizontal /></IconButton>}
      <div className="menu-anchor">
        <IconButton label="聊天选项" onClick={() => setMenu(!menu)}><MoreHorizontal /></IconButton>
        {menu && <div className="popup">
          <button className="nav-row" onClick={() => {setMenu(false);if(conversation.clara)setCustomize(true);else setRename(true)}}><SquarePen />重命名</button>
          {conversation.clara && <>
            {conversation.paused ? <button className="nav-row" onClick={()=>void control(ClaraAction.RESTART)}><RotateCcw />重启</button> :
              <button className="nav-row" onClick={()=>void control(ClaraAction.PAUSE)}><Pause />暂停</button>}
            <button className="nav-row" disabled={!!running} onClick={()=>void control(ClaraAction.RESET)}><RotateCcw />重置上下文</button>
          </>}
          {!conversation.clara && <><button className="nav-row" onClick={() => void archive()}><Archive />{conversation.archived ? '恢复' : '归档'}</button>
            <button className="nav-row danger" onClick={() => void remove()}><Trash2 />永久删除</button></>}
          {!conversation.clara && <button className="nav-row" disabled={!!running} onClick={() => void branch()}>创建分支</button>}
          <button className="nav-row" disabled={!!running} onClick={() => void api.compressConversation({id:conversation.id}).then(() => setMenu(false)).catch(report)}>压缩上下文</button>
          <button className="nav-row" disabled={!!running || conversation.archived} onClick={() => void api.setPlanMode({id:conversation.id,enabled:!planMode}).then(refresh).then(() => setMenu(false)).catch(report)}>{planMode ? '退出计划模式' : '进入计划模式'}</button>
          <button className="nav-row" disabled={conversation.archived} onClick={() => {setMenu(false);setGoalOpen(true)}}>持续目标</button>
          {conversation.clara && <button className="nav-row" onClick={() => {setShowDetails(undefined);setBubble({});setMenu(false)}}><List />恢复默认过程显示</button>}
        </div>}
      </div>
    </div>
    <div className="chat-center">
      {conversation.clara && <button type="button" className="clara-identity" onClick={()=>setCustomize(true)} aria-label="定制 Clara">
        <ClaraMark size="large" color={conversation.color} /><h1>{conversation.title}</h1>
      </button>}
      <div className="timeline-region">
        <div className="timeline" ref={scroll} onScroll={event => {
          const node = event.currentTarget
          const gap = node.scrollHeight - node.clientHeight - node.scrollTop
          if (conversation.clara) {
            pinned.current = gap < 80
            return
          }
          if (gap < 60) pinned.current = true
          else if (node.scrollTop < scrollPosition.current - 1) pinned.current = false
          scrollPosition.current = node.scrollTop
          setAwayFromLatest(!pinned.current)
        }}>
          <div className="chat-content">
            {hasOlder && <div className="centered"><button className="chip" disabled={paging} onClick={readOlder}>载入更早的消息</button></div>}
            {!online && <p className="subtle centered">正在重新连接…</p>}
            {conversation.clara && messages.length === 0 && <div className="clara-welcome"><p>我可以和你聊天，也可以创建、跟进和管理普通 Agent 的工作。</p><button className="chip" onClick={()=>setCustomize(true)}>定制 Clara <ChevronRight /></button></div>}
            {timelineRows}
            {[...turns].reverse().filter(turn => !finalMessages.has(turn.id) && (conversation.clara || !lastMessages.has(turn.id))).map(turn => process(turn))}
          </div>
        </div>
        {!conversation.clara && awayFromLatest && <IconButton className="icon jump-latest" label="返回最新消息" onClick={jumpToLatest}><ArrowDown /></IconButton>}
      </div>
      <div className="chat-input">
        {conversation.paused && <span className="chat-badge">Clara 已暂停 · 新消息将排队</span>}
        {planMode && <span className="chat-badge">计划模式</span>}
        {goal && <button className="chat-badge" onClick={() => setGoalOpen(true)}>持续目标 · {goal.state} · {String(goal.turnsUsed)}/{String(goal.turnBudget)}</button>}
        {conversation.archived ? <p className="subtle centered">这段聊天已归档。</p> : <Composer onSend={send} catalog={catalog} choice={choice} changeModel={changeModel} refreshCatalog={refreshCatalog} report={report} busy={savingModel} placeholder="发送消息" reply={reply} clearReply={() => setReply(undefined)} focusRequest={focusRequest}
          planPrompt={proposal && <PlanPrompt busy={approving||savingModel} approve={() => void approvePlan(proposal)} revise={() => dismissProposal(proposal, true)} dismiss={() => dismissProposal(proposal)} />}
          onFile={attach} stop={running ? () => void api.stopTurn({id:conversation.id}).catch(report) : undefined} />}
      </div>
    </div>
    {panel && <aside className="clara-panel">
      <div className="clara-profile"><ClaraMark size="large" color={conversation.color} /><div><strong>{conversation.title}</strong><div className="subtle">{conversation.paused?'已暂停':messages.length?'上次活跃：'+new Intl.DateTimeFormat('zh-CN',{month:'numeric',day:'numeric',hour:'2-digit',minute:'2-digit'}).format(Number(messages.at(-1)!.createdAt)):'常驻 Agent'}</div></div><IconButton label="关闭详情" onClick={() => setPanel(false)}><X /></IconButton></div>
      <button className="chip customize-panel" onClick={()=>setCustomize(true)}><Palette />定制 Clara</button>
      <div className="device-local"><Monitor /><div>账号沙盒<div className="subtle">local:///</div></div></div>
      <h3>设备</h3>
      {devices.length === 0 && <p className="subtle">暂无 SSH 设备</p>}
      {devices.map(device => <p key={device.alias} className="inline"><Monitor size={16} />{device.alias} · {deviceStatus(device)}</p>)}
      <h3>渠道</h3>
      <p className="subtle">{['站内消息',...channels.map(item => channelLabel(item.platform) + (item.enabled ? '' : '（已暂停）'))].join('、')}</p>
      <h3>近期活动</h3>
      <p className="subtle">{running?.state==='queued'?'任务已排队':running?'任务执行中':turns.length?'最近任务已结束':'暂无活动'}</p>
      <h3>输出内容</h3>
      {!outputs.length && <p className="subtle">暂无输出</p>}
      {outputs.map(message => <Message key={message.id} message={message} onReply={() => setReply(message)} report={report} />)}
    </aside>}
    {customize && <ClaraCustomize conversation={conversation} close={()=>setCustomize(false)} refresh={refresh} report={report} />}
    {goalOpen && <div className="modal-veil" onClick={() => setGoalOpen(false)}>
      <form className="modal" onClick={event => event.stopPropagation()} onSubmit={event => {
        event.preventDefault()
        const data = new FormData(event.currentTarget)
        void api.setGoal({id:conversation.id,action:'start',objective:String(data.get('objective')),turnBudget:BigInt(String(data.get('turns') || '5'))}).then(value => {
          setGoal(value.goal);setGoalOpen(false)
        }).catch(report)
      }}><h2>持续目标</h2>
      {goal && <p>{goal.objective}<br /><small>{goal.summary || goal.state}</small></p>}
      {goal && ['active','paused','blocked'].includes(goal.state) ? <div className="inline">
        {(goal.state === 'active' ? ['pause','stop'] : ['resume','stop']).map(action => <button type="button" className="chip" key={action} onClick={() => {
          void api.setGoal({id:conversation.id,action}).then(value => setGoal(value.goal)).catch(report)
        }}>{action === 'pause' ? '暂停' : action === 'resume' ? '继续' : '停止'}</button>)}
      </div> : <><input name="objective" placeholder="目标" required maxLength={8192} /><label>最多轮次 <input name="turns" type="number" defaultValue="5" min="1" max="100" /></label><button className="primary">开始</button></>}
      <button type="button" className="plain" onClick={() => setGoalOpen(false)}>关闭</button>
      </form>
    </div>}
    {rename && <div className="modal-veil" onClick={() => setRename(false)}><form className="modal" onClick={event => event.stopPropagation()} onSubmit={event => {
      event.preventDefault()
      const title = String(new FormData(event.currentTarget).get('title'))
      void api.updateConversation({id:conversation.id,title}).then(refresh).then(() => setRename(false)).catch(report)
    }}><h2>重命名</h2><input name="title" defaultValue={conversation.title} autoFocus maxLength={120} required /><button className="primary">保存</button></form></div>}
  </div>
}

function Message({ message, quote, onReply, report, speechEnabled, ordinary }: {
  message: ChatMessage; quote?: ChatMessage; onReply: () => void; report: ErrorHandler; speechEnabled?: boolean
  ordinary?: {branch?: () => void; feedback: (disliked: boolean) => Promise<void>}
}) {
  const [audio, setAudio] = useState('')
  const [speaking, setSpeaking] = useState(false)
  const [feedbackBusy, setFeedbackBusy] = useState(false)
  useEffect(() => () => {if (audio) URL.revokeObjectURL(audio)}, [audio])
  async function speak() {
    setSpeaking(true)
    try {
      const result = await api.synthesizeSpeech({text:message.proposal?.markdown ?? message.text})
      const file = await fileRequest(result.path)
      if (!file.ok) throw new Error('无法读取合成音频')
      setAudio(URL.createObjectURL(new Blob([await file.arrayBuffer()], {type:'audio/wav'})))
    } catch (reason) {report(reason)} finally {setSpeaking(false)}
  }
  async function toggleFeedback() {
    if (!ordinary || feedbackBusy) return
    setFeedbackBusy(true)
    try {await ordinary.feedback(!message.disliked)} catch (reason) {report(reason)} finally {setFeedbackBusy(false)}
  }
  const mine = message.role === 'user'
  let attachment: {path:string;name:string;mime?:string} | undefined
  if (message.role === 'attachment') {
    try { attachment = JSON.parse(message.text) } catch { /* Fall back to text for incomplete data. */ }
  }
  const userFiles = ordinary && mine && message.attachments.length > 0
  return <article className={'message ' + (mine ? 'mine' : 'theirs') + (ordinary ? ' ordinary-message' : '')} data-timeline-message={message.id}>
    {userFiles && <div className="message-files">{message.attachments.map(file => <Attachment key={file.path} value={{...file, mime: imageMime(file.name)}} report={report} />)}</div>}
    {(!userFiles || quote || message.text) && <div className="bubble">
      {quote && <blockquote>{(quote.proposal?.markdown ?? quote.text).slice(0,140)}</blockquote>}
      {message.role === 'clara' && <div className="message-label">来自常驻 Clara</div>}
      {attachment ? <Attachment value={attachment} report={report} /> :
        mine ? <span>{message.text}</span> :
        ordinary && message.proposal ? <Suspense fallback={<div className="proposal-card"><div className="proposal-preview" /></div>}>
          <ProposalCard proposal={message.proposal} report={report} disliked={message.disliked} feedbackBusy={feedbackBusy} toggleFeedback={() => void toggleFeedback()} />
        </Suspense> :
        <Markdown text={message.text} />}
      {!userFiles && message.attachments.map(file => <Attachment key={file.path} value={file} report={report} />)}
    </div>}
    {ordinary ? <MessageActions message={message} report={report} reply={onReply} branch={ordinary.branch}
      speak={speechEnabled ? () => void speak() : undefined} speaking={speaking} disliked={message.disliked} feedbackBusy={feedbackBusy} toggleFeedback={() => void toggleFeedback()} /> :
    <div className="bubble-actions">
      <IconButton label="引用回复" onClick={onReply}><Reply /></IconButton>
      {speechEnabled && message.role === 'assistant' && <IconButton label="朗读" onClick={() => void speak()} disabled={speaking}><Volume2 /></IconButton>}
    </div>}
    {audio && <audio className="speech-player" autoPlay controls src={audio} />}
  </article>
}

function imageMime(name: string) {
  const extension = name.split('.').at(-1)?.toLowerCase()
  if (extension === 'jpg' || extension === 'jpeg') return 'image/jpeg'
  if (extension === 'png' || extension === 'gif' || extension === 'webp') return 'image/' + extension
}

async function uploadAttachment(file: File) {
  const name = '/uploads/' + crypto.randomUUID() + '/' + file.name.replaceAll('\\', '_')
  const result = await fileRequest(name, {method:'PUT',body:file})
  if (!result.ok) throw new Error(await result.text())
  return name
}

function Attachment({value, report}: {value:{path:string;name:string;mime?:string};report:ErrorHandler}) {
  const [preview,setPreview] = useState('')
  const image = value.mime && ['image/png','image/jpeg','image/gif','image/webp'].includes(value.mime)
  const audio = value.mime === 'audio/wave' || value.mime === 'audio/wav'
  useEffect(() => {
    if (!image && !audio) return
    const request = new AbortController()
    let url = ''
    void fileRequest(value.path,{signal:request.signal}).then(async response => {
      if (!response.ok) return
      const bytes = await response.arrayBuffer()
      if (request.signal.aborted) return
      url = URL.createObjectURL(new Blob([bytes],{type:value.mime}))
      setPreview(url)
    }).catch(() => {})
    return () => {request.abort();if (url) URL.revokeObjectURL(url)}
  }, [value.path, value.mime])
  return <div className="file-attachment">
    {preview && (image ? <img src={preview} alt={value.name} /> : <audio controls src={preview} />)}
    <button className="plain" onClick={() => void download(value.path,value.name).catch(report)}><File />{value.name}</button>
  </div>
}

function deviceStatus(device:Device) {
  if (!device.enabled) return '已撤销'
  if (!device.checkedAt) return '未检查'
  return device.connected ? 'SSH/SFTP 已连接' : '连接失败'
}

function ClaraCustomize({conversation,close,refresh,report}:{conversation:Conversation;close:()=>void;refresh:()=>Promise<void>;report:ErrorHandler}) {
  const [title,setTitle]=useState(conversation.title)
  const [color,setColor]=useState(conversation.color || 'blue')
  const [saving,setSaving]=useState(false)
  return <Dialog title="定制 Clara" close={close} className="clara-customize">
    <form onSubmit={event=>{
      event.preventDefault()
      setSaving(true)
      void api.setConversationPresentation({id:conversation.id,title,color}).then(refresh).then(close).catch(report).finally(()=>setSaving(false))
    }}>
      <div className="custom-options"><h3>颜色</h3><div className="color-options">{palette.map(([key,label])=>
        <button type="button" key={key} aria-label={label} aria-pressed={color===key} onClick={()=>setColor(key)}><ClaraMark size="large" color={key} /></button>)}</div></div>
      <div className="custom-preview"><input aria-label="Clara 名称" maxLength={120} required value={title} onChange={event=>setTitle(event.target.value)} />
        <ClaraMark size="large" color={color} /><button className="primary" disabled={saving || !title.trim()}>保存</button></div>
    </form>
  </Dialog>
}

function SettingsPage({ clara, refresh, report, section, openFiles }: {
  section:Section;openFiles:()=>void;clara?:Conversation;refresh:()=>Promise<void>;report:ErrorHandler
}) {
  const [devices, setDevices] = useState<Device[]>([])
  const [publicKey, setPublicKey] = useState('')
  async function refreshDevices() {
    const value = await api.listDevices({})
    setDevices(value.devices)
    setPublicKey(value.publicKey)
  }
  useEffect(() => {if(section==='devices')void refreshDevices().catch(report)}, [section])
  return <section className="page-content settings-content">
    <h1>{settingsSections.find(item=>item[0]===section)?.[1]}</h1>
    {section==='appearance' && <Appearance />}
    {section==='storage' && <Storage openFiles={openFiles} report={report} />}
    {section==='general' && <><h2>消息显示</h2>
    <div className="setting-group">
      {clara && <div className="setting-row"><span>Clara 默认隐藏过程<small>常驻 Agent 独立使用此设置</small></span>
        <Switch label="Clara 默认隐藏过程" visuallyHiddenLabel checked={clara.hideDetails} onChange={event => void api.updateConversation({id:clara.id,hideDetails:event.target.checked}).then(refresh).catch(report)} />
      </div>}
    </div></>}
    {section==='devices' && <><h2>SSH 设备</h2>
    <div className="setting-group">
      {devices.map(device => <div className="setting-row" key={device.alias}><span>{device.alias}<small>{device.username}@{device.address}</small></span>
        <div className="inline">
          <small>{deviceStatus(device)}</small>
          {device.enabled && <button className="chip" onClick={() => void api.probeDevice({alias:device.alias}).then(refreshDevices).catch(report)}>测试连接</button>}
          <button className="chip" onClick={() => void api.putDevice({device:{...device,enabled:!device.enabled}}).then(refreshDevices).catch(report)}>{device.enabled ? '撤销授权' : '启用'}</button>
        </div>
      </div>)}
      <form className="device-form" onSubmit={event => {
        event.preventDefault()
        const form = event.currentTarget
        const values = new FormData(form)
        const get = (key:string) => String(values.get(key) ?? '').trim()
        void api.putDevice({device:{alias:get('alias'),address:get('address'),username:get('username'),fingerprint:get('fingerprint'),enabled:true}}).then(() => {
          form.reset()
          return refreshDevices()
        }).catch(report)
      }}>
        {publicKey && <details><summary>服务器公钥</summary><pre>{publicKey}</pre></details>}
        {!publicKey && <small>部署尚未配置 SSH 公钥。</small>}
        <div className="field-grid">
          <label>设备别名<input name="alias" pattern="[a-z0-9][a-z0-9\-]{0,62}" placeholder="dev" required /></label>
          <label>主机和端口<input name="address" placeholder="dev.example:22" required /></label>
          <label>SSH 用户<input name="username" required /></label>
          <label>信任的主机指纹<input name="fingerprint" placeholder="SHA256:…" required /></label>
        </div>
        <button className="chip">添加设备</button>
      </form>
    </div>
    </>}
    {(section==='channels'||section==='voice') && <Integrations section={section} report={report} />}
    {section==='account' && <AccountSettings report={report} />}
  </section>
}

function FilesPage({ report,images,createAction }: {report:ErrorHandler;images:boolean;createAction:number}) {
  const [directory,setDirectory]=useState('/')
  const [files,setFiles]=useState<ClaraFile[]>([])
  const [fileMenu,setFileMenu]=useState('')
  const [term,setTerm]=useState('')
  const [grid,setGrid]=useState(false)
  const [createOpen,setCreateOpen]=useState(false)
  const [folder,setFolder]=useState(false)
  const [relocate,setRelocate]=useState<{file:ClaraFile;copy:boolean}>()
  const [saving,setSaving]=useState(false)
  const uploader=useRef<HTMLInputElement>(null)
  const lastAction=useRef(createAction)
  const refresh=async()=>setFiles((await api.listFiles({path:directory,term})).files)
  useEffect(()=>{
    const controller=new AbortController()
    const timer=setTimeout(()=>{
      void api.listFiles({path:directory,term},{signal:controller.signal}).then(value=>setFiles(value.files))
        .catch(reason=>{if(!controller.signal.aborted)report(reason)})
    },term?180:0)
    return()=>{clearTimeout(timer);controller.abort()}
  },[directory,term])
  useEffect(()=>{
    if(createAction!==lastAction.current){lastAction.current=createAction;setCreateOpen(true)}
  },[createAction])
  async function upload(file:File){
    const result=await fileRequest(directory.replace(/\/$/,'')+'/'+file.name.replaceAll('\\','_'),{method:'PUT',body:file})
    if(!result.ok)throw new Error(await result.text())
    await refresh()
  }
  const shown=files.filter(file=>!images||file.directory||/\.(?:png|jpe?g|gif|webp|svg|avif|bmp|heic)$/i.test(file.path))
  return <section className="library-page">
    <header className="library-heading">
      <h1>{images?'图像':'全部'}</h1>
      <div className="library-actions">
        <label className="library-search"><Search /><input aria-label="搜索资料空间" placeholder="搜索" value={term} onChange={event=>setTerm(event.target.value)} /></label>
        <div className="menu-anchor"><button className="primary inline" aria-expanded={createOpen} onClick={()=>setCreateOpen(!createOpen)}>创建 <ChevronDown /></button>
          {createOpen && <div className="popup">
            <button className="nav-row" onClick={()=>{setCreateOpen(false);setFolder(true)}}><Folder />新建文件夹</button>
            <button className="nav-row" onClick={()=>{setCreateOpen(false);uploader.current?.click()}}><Plus />上传文件</button>
          </div>}
        </div>
      </div>
    </header>
    <div className="library-toolbar">
      {directory!=='/' && <><IconButton label="上一级" onClick={()=>{setDirectory(directory.slice(0,directory.lastIndexOf('/'))||'/');setTerm('')}}><ArrowLeft /></IconButton><code>{directory}</code></>}
      <div className="toolbar-spacer" />
      <IconButton label="网格视图" aria-pressed={grid} onClick={()=>setGrid(true)}><LayoutGrid /></IconButton>
      <IconButton label="列表视图" aria-pressed={!grid} onClick={()=>setGrid(false)}><List /></IconButton>
    </div>
    <input hidden type="file" ref={uploader} onChange={event=>{const file=event.target.files?.[0];event.target.value='';if(file)void upload(file).catch(report)}} />
    {!shown.length && <div className="library-empty"><BookOpen /><h2>{term?'没有匹配的文件':'把文件放进资料空间'}</h2>
      <p className="subtle">{term?'试试其他关键词。':'上传文档和图像，聊天时也可以直接添加。'}</p>
      {!term && <button className="chip" onClick={()=>uploader.current?.click()}>上传文件</button>}</div>}
    {!!shown.length && <div className={'library-items '+(grid?'grid-view':'list-view')}>
      {!grid && <div className="library-columns"><span>名称</span><span>大小</span><span>上次活动时间</span><span /></div>}
      {shown.map(file=><div className="library-entry" key={file.path}>
        <button className="library-open" onClick={()=>{if(file.directory){setDirectory(file.path);setTerm('')}else void download(file.path).catch(report)}}>
          <span className="library-file-icon">{file.directory?<Folder />:<File />}</span><span>{file.path.split('/').at(-1)}{term&&<small>{file.path}</small>}</span>
        </button>
        <small>{file.directory?'—':formatBytes(file.size)}</small><small>{file.modifiedAt?new Date(Number(file.modifiedAt)).toLocaleDateString():'—'}</small>
        <div className="menu-anchor"><IconButton label={'文件选项 '+file.path.split('/').at(-1)} aria-expanded={fileMenu===file.path} onClick={()=>setFileMenu(fileMenu===file.path?'':file.path)}><MoreHorizontal /></IconButton>
          {fileMenu===file.path && <div className="popup">
            <button className="nav-row" onClick={()=>{setFileMenu('');setRelocate({file,copy:false})}}>移动或重命名</button>
            <button className="nav-row" onClick={()=>{setFileMenu('');setRelocate({file,copy:true})}}>复制</button>
            <button className="nav-row danger" onClick={()=>{setFileMenu('');if(confirm(file.directory?'删除文件夹及其中的文件？':'删除此文件？'))void api.deleteFile({path:file.path,recursive:file.directory}).then(refresh).catch(report)}}>删除</button>
          </div>}
        </div>
      </div>)}
    </div>}
    {folder && <Dialog title="新建文件夹" close={()=>setFolder(false)}><form className="work-form" onSubmit={event=>{
      event.preventDefault()
      const name=String(new FormData(event.currentTarget).get('name')).trim()
      if(!name || name.includes('/') || name.includes('\\') || name==='.' || name==='..'){report(new Error('请输入有效的文件夹名称'));return}
      setSaving(true)
      void api.makeDirectory({path:directory.replace(/\/$/,'')+'/'+name}).then(refresh).then(()=>setFolder(false)).catch(report).finally(()=>setSaving(false))
    }}><input aria-label="文件夹名称" name="name" required /><button className="primary" disabled={saving}>创建</button></form></Dialog>}
    {relocate && <Dialog title={relocate.copy?'复制文件':'移动或重命名'} close={()=>setRelocate(undefined)}><form className="work-form" onSubmit={event=>{
      event.preventDefault()
      const to=String(new FormData(event.currentTarget).get('to')).trim()
      const from=relocate.file.path
      setSaving(true)
      const request=relocate.copy?api.copyFile({from,to}):api.moveFile({from,to})
      void request.then(refresh).then(()=>setRelocate(undefined)).catch(report).finally(()=>setSaving(false))
    }}><label>目标路径<input name="to" defaultValue={relocate.file.path} required /></label><button className="primary" disabled={saving}>保存</button></form></Dialog>}
  </section>
}

function SearchDialog({ close, open }: {close:()=>void;open:(id:string)=>void}) {
  const [hits, setHits] = useState<SearchHit[]>([])
  const [error, setError] = useState('')
  return <div className="modal-veil" onClick={close}><section className="modal search-modal" role="dialog" aria-modal="true" aria-label="搜索聊天" onClick={event => event.stopPropagation()}>
    <form className="search-form" onSubmit={event => {
      event.preventDefault()
      const term = String(new FormData(event.currentTarget).get('term')).trim()
      if (!term) return
      setError('')
      void api.searchMessages({term}).then(result => setHits(result.hits)).catch(reason => setError(errorMessage(reason)))
    }}>
      <Search /><input name="term" autoFocus placeholder="搜索聊天" aria-label="搜索词" />
      <button className="chip">搜索</button>
      <IconButton label="关闭搜索" onClick={close}><X /></IconButton>
    </form>
    {error && <p className="error">{error}</p>}
    <div className="search-results">{hits.map(hit => <button className="search-hit" key={hit.message?.id} onClick={() => open(hit.conversationId)}><strong>{hit.title}</strong><span>{hit.message?.text}</span></button>)}</div>
  </section></div>
}

const loginGrant=new URLSearchParams(location.hash.slice(1)).get('login-link')
if(loginGrant) history.replaceState(null,'',location.pathname)

function App() {
  const [account, setAccount] = useState<Account>()
  const [loading, setLoading] = useState(() => {
    const auth = new URLSearchParams(location.hash.slice(1)).get('auth')
    const token = browserToken()
    if (!loginGrant && auth && auth === token) {
      const pending = sessionStorage.getItem(pendingAdminLogin)
      sessionStorage.removeItem(pendingAdminLogin)
      if (pending && (pending === '/admin' || adminSection(pending))) history.replaceState(null, '', pending)
    }
    return !!token || !!loginGrant
  })
  const [path, setPath] = useState(() => location.pathname)
  const [denied, setDenied] = useState(false)
  const [linkError,setLinkError]=useState('')
  const savedHash = location.pathname === '/' ? location.hash : history.state?.workspaceHash
  const workspaceHash = useRef(typeof savedHash === 'string' && savedHash.startsWith('#chat=') ? savedHash : '')
  const section = adminSection(path)
  const adminRequested = path === '/admin' || section !== undefined
  const inAdmin = !!account?.admin && adminRequested

  function navigateAdmin(next: AdminSection, replace = false) {
    const destination = adminPath(next)
    if (location.pathname !== destination) {
      const state = {workspaceHash: workspaceHash.current}
      if (replace) history.replaceState(state, '', destination)
      else history.pushState(state, '', destination)
    }
    setPath(destination)
  }

  function returnToWorkspace(replace = false) {
    const destination = '/' + workspaceHash.current
    if (replace) history.replaceState(null, '', destination)
    else history.pushState(null, '', destination)
    setPath('/')
  }

  function updateWorkspace(id: string) {
    workspaceHash.current = id ? '#chat=' + encodeURIComponent(id) : ''
    if (location.pathname === '/') history.replaceState(null, '', '/' + workspaceHash.current)
    else history.replaceState({workspaceHash: workspaceHash.current}, '', location.href)
  }

  useEffect(() => {
    function restoreLocation() {
      if (location.pathname === '/' && location.hash !== workspaceHash.current) {
        history.replaceState(null, '', '/' + workspaceHash.current)
      }
      setPath(location.pathname)
    }
    window.addEventListener('popstate', restoreLocation)
    return () => window.removeEventListener('popstate', restoreLocation)
  }, [])

  useEffect(() => {
    if (!account || !adminRequested) return
    if (!account.admin) {
      returnToWorkspace(true)
      setDenied(true)
    } else if (section) {
      localStorage.setItem('clara.admin.last', section)
    } else {
      navigateAdmin(rememberedAdminSection(), true)
    }
  }, [account, path])

  useEffect(() => {
    if (!loading) return
    if (loginGrant) {
      void api.redeemLoginLink({grant:loginGrant}).then(result=>{
        sessionStorage.setItem(tokenKey,result.token)
        setAccount(result.account)
      }).catch(()=>setLinkError('登录链接已使用、已过期或无效')).finally(()=>setLoading(false))
      return
    }
    void api.getAccount({}).then(result => setAccount(result.account)).catch(() => {
      if (sessionStorage.getItem(tokenKey)) sessionStorage.removeItem(tokenKey)
      else localStorage.removeItem(tokenKey)
    }).finally(() => setLoading(false))
  }, [])
  if (loading) return <main className="login"><ClaraMark size="large" /></main>
  if (!account) return <Login onLogin={value=>{setLinkError('');setAccount(value)}} notice={linkError} />
  return <>
    <Shell key={account.id} account={account} setAccount={setAccount} workspaceHash={workspaceHash.current}
      updateWorkspace={updateWorkspace} admin={inAdmin?section??rememberedAdminSection():undefined}
      openAdmin={navigateAdmin} leaveAdmin={()=>returnToWorkspace()} />
    {denied && !inAdmin && <div className="toast" role="alert">
      <span>需要管理员权限</span>
      <IconButton label="关闭权限提示" onClick={() => setDenied(false)}><X /></IconButton>
    </div>}
  </>
}

createRoot(document.getElementById('root')!).render(<App />)
