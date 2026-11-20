import React, { lazy, Suspense, useCallback, useEffect, useEffectEvent, useImperativeHandle, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { createRoot } from 'react-dom/client'
import { createPortal, flushSync } from 'react-dom'
import {
  Bookmark, List, LogOut, Image, Brain, RotateCcw,
  Play, SquarePen, X, Reply, ChevronDown, ChevronRight, Lock, LockOpen, GitBranch, Lightbulb,
  KeyRound, ListTree, MessageSquarePlus, Minimize2, ShieldCheck, Target,
} from 'lucide-react'
import { Code, ConnectError } from '@connectrpc/connect'
import { api, apiURL, download, fileRequest, tokenKey, uploadResource } from './api'
import { ConfirmAction, type ConfirmActionOptions } from './dialog'
import { ErrorProvider, useErrorReporter } from './error-provider'
import { errorMessage, isCanceled, isFormError } from './errors'
import type { Account } from './rpc/clara/v1/accounts_pb'
import type { Channel } from './rpc/clara/v1/integrations_pb'
import type { ChatMessage, ContextOperation, Conversation, ConversationActivity, Event, GetTimelineResponse, Goal, Turn, MessageQueue, QueuedMessage, RegenerateReplyRequest } from './rpc/clara/v1/conversations_pb'
import type { SidebarGroup } from './rpc/clara/v1/preferences_pb'
import type { Device, File as ClaraFile, Skill } from './rpc/clara/v1/workspace_pb'
import type { ListModelsResponse } from './rpc/clara/v1/models_pb'
import { AccountSettings, browserToken } from './account'
import { assertPasskey, passkeyError, readSecurityReturn, supportsPasskeys, type SecurityReturn } from './account-security-auth'
import { NavGroup, NavSearch } from './panels'
import { adminNav, adminPath, adminSection, pendingAdminLogin, rememberedAdminSection, type AdminSection } from './admin-route'
import { Integrations, channelPlatforms } from './integrations'
import { ClaraAction, MessageFeedback, TurnMode } from './rpc/clara/v1/conversations_pb'
import { ContextOperationStatus, isActiveTurn, Markdown, MessageActions, PlanPrompt, TurnProcess, type FeedbackActionProps } from './agent-timeline'
import { QuestionCard } from './agent-questions'
import { updatePendingQuestions } from './question-events'
import { buildAgentTurnGroups, type AgentTurnGroup } from './agent-turn-groups'
import { collectTurnFiles, isTurnFileMessage, TurnFiles, type TurnFile } from './agent-turn-files'
import { AgentTurnNavigation } from './agent-turn-navigation'
import { Appearance, Dialog, FilePicker, ModelPicker, Storage, formatBytes, palette, type ModelPickerHandle } from './workspace'
import { AutomationsPage, emptyAutomationDraft, useAutomations, type AutomationDraft } from './automations'
import { AutomationSidebar, AutomationSidebarTools, useAutomationSidebar } from './automation-sidebar'
import { GlobalInstructions, ImportantMemory } from './global-instructions'
import { SkillsPage, StickersPage, TrashPage } from './library-assets'
import { MemoryPage } from './memory-library'
import { SharedStoragePage, StorageShareDialog } from './storage-sharing'
import { type KnowledgeSelection } from './knowledge-api'
import { KnowledgePicker } from './knowledge-picker'
import { KnowledgeChatTargetContext, conversationKnowledgeContext, isKnowledgeChatCandidate, knowledgeChatChoices, knowledgeChatMeta, type KnowledgeChatReference, type KnowledgeChatTarget } from './knowledge-chat-context'
import { KnowledgeChatWindow } from './knowledge-chat-window'
import { refreshKnowledgeDirectory } from './knowledge-data'
import { KnowledgeCreateMenu, type KnowledgeCreateAction } from './knowledge-create-menu'
import { confirmKnowledgeNavigation, knowledgePath, knowledgeRoute, type KnowledgeRoute, type LibrarySection } from './knowledge-route'
import { defaultChoice, resolveModelChoice, type ModelChoice } from './reasoning'
import { mobileNavigation, SidebarResize } from './sidebar-resize'
import { useSidebarPreview, type NavigationArea } from './sidebar-preview'
import { PreferencesProvider, usePreferences } from './preferences'
import { getTimelineViewport, useChatScroll } from './chat-scroll'
import { useSmartPunctuation } from './smart-punctuation'
import { useInputActivity } from './use-input-activity'
import { deleteConversationConfirmation, ProjectIcon, SidebarConversations } from './sidebar-conversations'
import { conversationIndicator, ReplyNotices, retryAfter, useConversationWorkspace, type ConversationIndicator, type TimelineSubscriber } from './conversation-activity'
import { ClaraAvatar, HomeGreeting, claraAvatarPresets } from './clara-avatar'
import { ClaraFace } from './clara-face'
import { ClaraReactionBadges, ClaraReactionButton, rememberClaraReaction } from './clara-reactions'
import type { ClaraMessageReactionState } from './rpc/clara/v1/resident_pb'
import { conversationFaceState, faceStatusLabels, useFaceCompletion, useFaceFeedback } from './conversation-face'
import { useClaraReceipts } from './clara-receipts'
import { ComposerActions, type ComposerActionsHandle, type ComposerCommand, type ComposerSearchPriority } from './composer-actions'
import { useComposerLayout } from './composer-layout'
import { ChatSearch } from './chat-search'
import { ConversationContext } from './conversation-context'
import { TooltipButton } from './tooltip'
import {
  ArchiveIcon, ArrowDownIcon, ArrowLeftIcon, ArrowUpIcon, BookOpenIcon, ClockIcon, ComposeIcon, ComposerPlusIcon,
  CopyIcon, DesktopIcon, DotsIcon, EditIcon, FileIcon, FolderIcon, FoldersIcon, HomeFilledIcon,
  HomeIcon, LinkIcon, PaletteIcon, PaperclipIcon, PauseIcon, SearchIcon, SettingsIcon, SettingsSliderIcon,
  ShieldLockIcon, SidebarIcon, SpeakerIcon, StackIcon, StopIcon, StorageIcon, TemporaryChatIcon, TrashIcon,
  UsersIcon, VoiceIcon,
} from './openai-icons'
import './style.css'
import './knowledge-spaces.css'
import './agent-timeline.css'
import './appearance.css'
import { ComposerQueue, ComposerSettings } from './composer-queue'
import './composer.css'
import './clara-customize.css'
import './clara-chat.css'
import './delegation.css'
import type { ReplyReveal } from './reply-playback'
import './temporary-chat.css'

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
const KnowledgeSpaceView = lazy(() => import('./knowledge-spaces').then(module => ({default:module.KnowledgeSpaceView})))
const KnowledgeSidebar = lazy(() => import('./knowledge-spaces').then(module => ({default:module.KnowledgeSidebar})))
const KnowledgeCreateDialog = lazy(() => import('./knowledge-spaces').then(module => ({default:module.KnowledgeCreateDialog})))

type WorkspacePage = Exclude<NavigationArea, 'spaces'> | 'settings' | 'archive'
type Page = WorkspacePage | 'spaces' | 'admin'
const personalSettingsSections=[
  ['general','常规',SettingsIcon],['personalization','个性化',SettingsSliderIcon],['appearance','外观',PaletteIcon],['account','账号与安全',ShieldLockIcon],
  ['archive','已归档的聊天',ArchiveIcon],['voice','语音',VoiceIcon],['storage','存储',StorageIcon],
] as const
const integrationSettingsSections=[
  ['channels','渠道',LinkIcon],['devices','设备',DesktopIcon],
] as const
const settingsSections=[...personalSettingsSections,...integrationSettingsSections] as const
type Section = typeof settingsSections[number][0]
const managedLibraryPages = {skills:SkillsPage, stickers:StickersPage, memory:MemoryPage, shared:SharedStoragePage}
type FileCreateActions = {folder: () => void; upload: () => void}
const pageNames:Record<Page,string>={chat:'Clara',settings:'设置',spaces:'资料空间',archive:'设置',schedule:'自动化',admin:'管理'}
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

function IconButton({ className = 'icon', ...props }: React.ComponentProps<typeof TooltipButton>) {
  return <TooltipButton className={className} {...props} />
}

const searchShortcut = /Mac|iPhone|iPad/.test(navigator.platform) ? '⌘K' : 'Ctrl+K'

type TemporaryChat = { id?: string; saving?: Promise<Conversation> }
type TimelineTitle = Pick<GetTimelineResponse, 'title' | 'titlePending'>

function discardTemporary(id: string) {
  return api.discardTemporaryConversation({id}, {timeoutMs: 5000}).then(() => {}, () => {})
}

function ClaraMark({ size = '', color = 'blue' }: {size?: string;color?:string}) {
  return <span className={'clara-mark ' + size} data-color={color} aria-hidden="true" />
}

function Login({ onLogin, notice }: {onLogin: (account: Account) => void; notice?:string}) {
  const [register, setRegister] = useState(false)
  const [busy, setBusy] = useState<'password' | 'passkey'>()
  const [methods, setMethods] = useState({registration:false, oidc:[] as string[], passkeysEnabled:false, passkeyOrigin:''})
  const report = useErrorReporter()
  useEffect(() => {
    const controller = new AbortController()
    void api.getAuthMethods({}, {signal: controller.signal}).then(setMethods).catch(reason => {
      if (!controller.signal.aborted) report(reason)
    })
    return () => controller.abort()
  }, [report])
  const [error, setError] = useState('')
  async function signIn(method: 'password' | 'passkey', action: () => Promise<{account?: Account; token: string}>) {
    if (busy) return
    setBusy(method)
    setError('')
    try {
      const result = await action()
      if (!result.account) throw new Error('无法读取账号')
      sessionStorage.removeItem(tokenKey)
      localStorage.setItem(tokenKey, result.token)
      onLogin(result.account)
    } catch (reason) {
      const browserError = method === 'passkey' ? passkeyError(reason) : undefined
      if (browserError) setError(browserError)
      else if (isFormError(reason) || ConnectError.from(reason).code === Code.Unauthenticated) setError(errorMessage(reason))
      else report(reason)
    } finally { setBusy(undefined) }
  }
  function submit(event: React.FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const form = new FormData(event.currentTarget)
    const payload = {email: String(form.get('email')), password: String(form.get('password'))}
    void signIn('password', () => register ? api.register(payload) : api.login(payload))
  }
  return <main className="login">
    <form onSubmit={submit} className="login-card">
      <ClaraMark size="large" />
      <h1>Clara</h1>
      <p>{register ? '创建你的 Clara 账号' : '登录你的工作空间'}</p>
      <label>邮箱<input type="email" name="email" required autoComplete="username" /></label>
      <label>密码<input type="password" name="password" required autoComplete={register ? 'new-password' : 'current-password'} /></label>
      {(error||notice) && <div role="alert" className="error">{error||notice}</div>}
      <button className="primary" disabled={!!busy}>{register ? '注册' : '登录'}</button>
      {!register && methods.passkeysEnabled && supportsPasskeys(methods.passkeyOrigin) && <button type="button" className="chip login-passkey" disabled={!!busy}
        onClick={() => void signIn('passkey', async () => api.finishPasskeyLogin(await assertPasskey('login')))}>
        <KeyRound aria-hidden="true" />{busy === 'passkey' ? '正在验证通行密钥…' : '使用通行密钥登录'}
      </button>}
      {methods.registration && <button type="button" className="plain" disabled={!!busy} onClick={() => {setRegister(!register); setError('')}}>{register ? '已有账号？登录' : '没有账号？注册'}</button>}
      {!register && methods.oidc.map(name => <a className="chip" key={name} href={apiURL('/oidc/' + encodeURIComponent(name) + '/start').href} onClick={() => {
        const path = location.pathname
        if (path === '/admin' || adminSection(path)) sessionStorage.setItem(pendingAdminLogin, path)
        else sessionStorage.removeItem(pendingAdminLogin)
      }}>通过 {name} 登录</a>)}
    </form>
  </main>
}

function conversationHash(id: string) {
  return id ? '#chat=' + encodeURIComponent(id) : ''
}

function Shell({ account, setAccount, workspaceHash, updateWorkspace, admin, openAdmin, leaveAdmin, spaceRoute, updateSpaceRoute, securityReturn, consumeSecurityReturn }: {
  account: Account
  setAccount: (value: Account | undefined) => void
  workspaceHash: string
  updateWorkspace: (id: string) => void
  admin?:AdminSection
  openAdmin: (section:AdminSection) => void
  leaveAdmin: () => void
  spaceRoute?: KnowledgeRoute
  updateSpaceRoute: (route?: KnowledgeRoute) => void
  securityReturn?: SecurityReturn
  consumeSecurityReturn: () => void
}) {
  const [active, setActive] = useState(() => new URLSearchParams(workspaceHash.slice(1)).get('chat') ?? '')
  const [draftProject, setDraftProject] = useState('')
  const [workspacePage, setPage] = useState<WorkspacePage>(() => securityReturn ? 'settings' : 'chat')
  const page=admin?'admin':spaceRoute?'spaces':workspacePage
  const [knowledgeTarget, setKnowledgeTarget] = useState<KnowledgeChatTarget>()
  const [homeKnowledgeContext, setHomeKnowledgeContext] = useState<KnowledgeChatReference>()
  const [chatKnowledgeContext, setChatKnowledgeContext] = useState<{id: string; context: KnowledgeChatReference}>()
  const [dockSpace, setDockSpace] = useState('')
  const [dockExpanded, setDockExpanded] = useState(false)
  const dock = page === 'spaces' && !!knowledgeTarget && knowledgeTarget.spaceId === spaceRoute?.spaceId
  const currentChat = page === 'chat' || dock && dockExpanded ? active : ''
  const { conversations, activities, sidebar: projects, sidebarSettings, ready: workspaceReady,
    notices, foreground, markRead, dismiss, subscribeTimeline } = useConversationWorkspace(currentChat)
  const [section,setSection]=useState<Section>(() => securityReturn ? 'account' : 'general')
  const [settingsTerm,setSettingsTerm]=useState('')
  const [adminTerm,setAdminTerm]=useState('')
  const [librarySection,setLibrarySection]=useState<LibrarySection>('files')
  const ManagedLibraryPage = librarySection === 'files' ? undefined : managedLibraryPages[librarySection]
  const [knowledgeCreate,setKnowledgeCreate]=useState<'page' | 'space'>()
  const fileCreate = useRef<FileCreateActions>(null)
  const [scheduleID,setScheduleID]=useState('')
  const [taskDraft,setTaskDraft]=useState<AutomationDraft>()
  const [catalog,setCatalog]=useState<ListModelsResponse>()
  const [modelChoices,setModelChoices]=useState(()=>({
    clara:readModelChoice(account.id,'clara'),
    chat:readModelChoice(account.id,'chat'),
  }))
  const [savingModel,setSavingModel]=useState(false)
  const [renameItem,setRenameItem]=useState<Conversation>()
  const automationSidebar=useAutomationSidebar()

  const [drawer, setDrawer] = useState(false)
  const [sidebar, setSidebar] = useState(true)
  const {preview, close: closeSidebarPreview, show: showSidebarPreview, trigger: sidebarPreviewTrigger} = useSidebarPreview(!sidebar)
  const activeArea = page === 'archive' ? 'settings' : page
  const previewArea = preview?.open ? preview.area : undefined
  const sidebarArea = !sidebar && !drawer ? preview?.area ?? activeArea : activeArea
  const [profile, setProfile] = useState(false)
  const [search, setSearch] = useState(false)
  const [sendingDraft, setSendingDraft] = useState<number>()
  const [homeDraft, setHomeDraft] = useState(0)
  const [plannedHomeDraft, setPlannedHomeDraft] = useState<number>()
  const homePlanMode = plannedHomeDraft === homeDraft
  const [homeInputActive, setHomeInputActive] = useState(false)
  const [homeActionsOpen, setHomeActionsOpen] = useState(false)
  const [temporaryMode, setTemporaryMode] = useState(false)
  const [temporaryChat, setTemporaryChat] = useState<Conversation>()
  const [openingChat, setOpeningChat] = useState<Conversation>()
  const [timelineTitle, setTimelineTitle] = useState<{ id: string; pending: boolean }>()
  const [savingTemporary, setSavingTemporary] = useState(false)
  const [faceSlot, setFaceSlot] = useState<HTMLSpanElement | null>(null)
  const navButton = useRef<HTMLButtonElement>(null)
  const rail = useRef<HTMLElement>(null)
  const sidebarButton = useRef<HTMLButtonElement>(null)
  const profileButton = useRef<HTMLButtonElement>(null)
  const profileMenu = useRef<HTMLDivElement>(null)
  const main = useRef<HTMLElement>(null)
  const draft = useRef<{ requestId: string; conversation?: Conversation; planModeUnknown?: boolean }>(undefined)
  const temporary = useRef<TemporaryChat>(undefined)
  const navigationVersion = useRef(0)
  const knownActive = useRef('')
  const clara = conversations.find(item => item.clara)
  const listedActive = conversations.find(item => item.id === active)
  const current = temporaryChat ?? listedActive ?? (openingChat?.id === active ? openingChat : undefined)
  const dockChats = useMemo(() => knowledgeChatChoices(conversations, knowledgeTarget?.spaceId ?? ''), [conversations, knowledgeTarget?.spaceId])
  useEffect(() => {
    if (page !== 'spaces' || !spaceRoute?.spaceId) setDockSpace('')
  }, [page, spaceRoute?.spaceId])
  useLayoutEffect(() => {
    if (!dock || !workspaceReady || !knowledgeTarget || dockSpace === knowledgeTarget.spaceId) return
    const sameConversation = current && isKnowledgeChatCandidate(current) && (
      conversationKnowledgeContext(current)?.spaceId === knowledgeTarget.spaceId ||
      (chatKnowledgeContext?.id === current.id && chatKnowledgeContext.context.spaceId === knowledgeTarget.spaceId)
    )
    const sameDraft = !active && homeKnowledgeContext?.spaceId === knowledgeTarget.spaceId
    if (sameConversation || sameDraft) {
      setDockSpace(knowledgeTarget.spaceId)
      return
    }
    const recent = dockChats.related[0]
    setDockSpace(knowledgeTarget.spaceId)
    setActive(recent?.id ?? '')
    setOpeningChat(undefined)
    setDraftProject('')
    setTimelineTitle(undefined)
    setHomeKnowledgeContext({spaceId: knowledgeTarget.spaceId, pageId: knowledgeTarget.pageId ?? ''})
    setHomeDraft(value => value + 1)
    draft.current = undefined
    updateWorkspace(recent?.id ?? '')
  }, [dock, workspaceReady, knowledgeTarget?.spaceId, dockSpace, dockChats.related, updateWorkspace, current, active, chatKnowledgeContext, homeKnowledgeContext?.spaceId])
  useLayoutEffect(() => {
    if (!dock || !current || !knowledgeTarget || dockSpace !== knowledgeTarget.spaceId) return
    setChatKnowledgeContext({id: current.id, context: {spaceId: knowledgeTarget.spaceId, pageId: knowledgeTarget.pageId ?? ''}})
  }, [dock, current?.id, knowledgeTarget?.spaceId, knowledgeTarget?.pageId, dockSpace])
  const lastDockReply = useRef<{id: string; sequence: bigint; state?: string} | undefined>(undefined)
  const dockReply = activities.get(active)?.latestReplySequence ?? 0n
  const dockActivity = activities.get(active)?.state
  useEffect(() => {
    const previous = lastDockReply.current
    lastDockReply.current = {id: active, sequence: dockReply, state: dockActivity}
    const started = (dockActivity === 'running' || dockActivity === 'queued') && dockActivity !== previous?.state
    if (dock && previous?.id === active && (dockReply > previous.sequence || started) &&
      !knowledgeTarget?.editorRoot?.current?.contains(document.activeElement)) setDockExpanded(true)
  }, [dock, active, dockReply, dockActivity, knowledgeTarget?.editorRoot])
  const clearActive = useCallback(() => {
    setActive('')
    setOpeningChat(undefined)
    setTimelineTitle(undefined)
    updateWorkspace('')
  }, [updateWorkspace])
  useLayoutEffect(() => {
    if (listedActive) setOpeningChat(value => value?.id === listedActive.id ? undefined : value)
    if (active && !listedActive && knownActive.current === active) clearActive()
    knownActive.current = listedActive?.id ?? ''
  }, [active, listedActive, clearActive])
  const branchSource = current?.branchSourceId ? conversations.find(item => item.id === current.branchSourceId) : undefined
  const activeProject = current?.groupId || (!active ? draftProject : '')
  const project = projects?.groups.find(item => item.id === activeProject)
  useEffect(() => {
    if (projects && draftProject && !project) {
      draft.current = undefined
      setDraftProject('')
    }
  }, [draftProject, project, projects])
  const kind=current?.clara?'clara':'chat'
  const modelChoice=resolveModelChoice(current
    ? {alias:current.modelAlias,effort:current.reasoningEffort}
    : modelChoices[kind] ?? defaultChoice, catalog)
  const report = useErrorReporter()
  const schedule=useAutomations(page==='schedule' || previewArea==='schedule', id=>setScheduleID(current=>current===id?'':current))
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

  const indicators = useMemo(() => {
    const result = new Map<string, ConversationIndicator>()
    for (const item of activities.values()) {
      const indicator = conversationIndicator(item)
      if (indicator) result.set(item.id, indicator)
    }
    return result
  }, [activities])
  const anyUnread = [...activities.values()].some(item => item.latestReplySequence > item.readSequence)
  const claraUnread = clara && indicators.get(clara.id) === 'unread'
  function titlePending(id: string) {
    return activities.get(id)?.titlePending ?? (timelineTitle?.id === id && timelineTitle.pending)
  }

  function openChatSearch() {
    setProfile(false)
    setSearch(true)
  }

  useEffect(() => {
    const keys = (event: KeyboardEvent) => {
      if (event.defaultPrevented || document.querySelector('dialog[open]')) return
      if (event.key === 'Escape') {
        setProfile(false)
        if (profile) {
          event.preventDefault()
          profileButton.current?.focus({preventScroll:true})
          return
        }
        setDrawer(false)
        closeSidebarPreview()
        if (document.activeElement?.closest('[data-sidebar-preview] #workspace-sidebar')) {
          rail.current?.querySelector<HTMLButtonElement>('[data-sidebar-preview-trigger][aria-expanded="true"]')?.focus({preventScroll:true})
        }
      }
      if (!showingAdmin && !event.isComposing && !event.altKey && !event.shiftKey && (event.metaKey || event.ctrlKey) && event.key.toLowerCase() === 'k') {
        event.preventDefault()
        openChatSearch()
      }
    }
    const narrow=matchMedia(mobileNavigation)
    const changeNavigation=(event:MediaQueryListEvent)=>{
      setProfile(false)
      if (event.matches) closeSidebarPreview()
      else setDrawer(false)
    }
    window.addEventListener('keydown', keys)
    narrow.addEventListener('change',changeNavigation)
    return ()=>{
      window.removeEventListener('keydown',keys)
      narrow.removeEventListener('change',changeNavigation)
    }
  }, [showingAdmin, closeSidebarPreview, profile])

  useEffect(() => {
    if (!profile) return
    const dismissOutside = (event: PointerEvent | FocusEvent) => {
      const target = event.target
      if (target instanceof Node && !profileMenu.current?.contains(target) && !profileButton.current?.contains(target)) {
        setProfile(false)
      }
    }
    document.addEventListener('pointerdown', dismissOutside)
    document.addEventListener('focusin', dismissOutside)
    return () => {
      document.removeEventListener('pointerdown', dismissOutside)
      document.removeEventListener('focusin', dismissOutside)
    }
  }, [profile])

  const endTemporary = useCallback((pageExit = false) => {
    const session = temporary.current
    if (!session) return
    temporary.current = undefined
    draft.current = undefined
    setTemporaryMode(false)
    setTemporaryChat(undefined)
    setSavingTemporary(false)
    const id = session.id
    if (!id) return
    if (session.saving) return pageExit ? undefined : session.saving.then(() => {}, () => discardTemporary(id))
    return discardTemporary(id)
  }, [])

  useEffect(() => {
    const pageHide = () => {
      if (!temporary.current) return
      navigationVersion.current++
      void endTemporary(true)
      setHomeDraft(value => value + 1)
    }
    window.addEventListener('pagehide', pageHide)
    return () => window.removeEventListener('pagehide', pageHide)
  }, [endTemporary])

  const prepareNavigation = useCallback(() => {
    navigationVersion.current++
    if (temporary.current) {
      void endTemporary()
      setHomeDraft(value => value + 1)
    }
    closeSidebarPreview()
    setDrawer(false)
    setProfile(false)
    setSearch(false)
    setKnowledgeCreate(undefined)
  }, [closeSidebarPreview, endTemporary])

  useLayoutEffect(() => {
    if (showingAdmin) prepareNavigation()
  }, [showingAdmin, prepareNavigation])

  const showingSpaces = !!spaceRoute
  useLayoutEffect(() => {
    if (showingSpaces && temporary.current) prepareNavigation()
  }, [showingSpaces, prepareNavigation])

  function openSpace(route: KnowledgeRoute = {}) {
    if (spaceRoute && knowledgePath(route) !== knowledgePath(spaceRoute) && !confirmKnowledgeNavigation()) return false
    prepareNavigation()
    updateSpaceRoute(route)
    return true
  }

  function choose(next: WorkspacePage, id = '', opening?: Conversation) {
    if (spaceRoute && !confirmKnowledgeNavigation()) return
    prepareNavigation()
    if (admin) leaveAdmin()
    if (spaceRoute) updateSpaceRoute()
    setPage(next)
    if (next==='chat') {
      setChatKnowledgeContext(undefined)
      if (id !== current?.id) setTimelineTitle(undefined)
      setActive(id)
      setOpeningChat(opening)
      setDraftProject('')
      updateWorkspace(id)
      if(!id) {
        setHomeDraft(value=>value+1)
        setHomeKnowledgeContext(undefined)
        draft.current = undefined
      }
    }
  }

  function newDockChat() {
    navigationVersion.current++
    setActive('')
    setOpeningChat(undefined)
    setDraftProject('')
    setTimelineTitle(undefined)
    setHomeDraft(value => value + 1)
    setHomeKnowledgeContext(knowledgeTarget ? {spaceId: knowledgeTarget.spaceId, pageId: knowledgeTarget.pageId ?? ''} : undefined)
    draft.current = undefined
    updateWorkspace('')
    setDockExpanded(false)
  }

  function selectDockChat(id: string) {
    setDockExpanded(true)
    if (id === active) return
    navigationVersion.current++
    setActive(id)
    setOpeningChat(undefined)
    setDraftProject('')
    setTimelineTitle(undefined)
    draft.current = undefined
    updateWorkspace(id)
  }

  function openDockFull() {
    if (!confirmKnowledgeNavigation()) return
    prepareNavigation()
    updateSpaceRoute()
    setPage('chat')
    if (!active && knowledgeTarget) setHomeKnowledgeContext({spaceId: knowledgeTarget.spaceId, pageId: knowledgeTarget.pageId ?? ''})
  }

  function toggleTemporary() {
    const enable = !temporary.current
    choose('chat')
    if (enable) {
      temporary.current = {}
      setTemporaryMode(true)
    }
  }

  function updateTimelineTitle(id: string, {title, titlePending}: TimelineTitle) {
    setTimelineTitle(previous => previous?.id === id && previous.pending === titlePending ? previous : {id, pending: titlePending})
    if (title) setTemporaryChat(item => item?.id === id && item.title !== title ? {...item, title} : item)
  }

  async function saveTemporary() {
    const session = temporary.current
    if (!session?.id || session.saving) return
    const id = session.id
    setSavingTemporary(true)
    const saving = api.saveTemporaryConversation({id}).then(result => {
      if (!result.conversation) throw new Error('无法保存聊天')
      return result.conversation
    })
    session.saving = saving
    try {
      const saved = await saving
      if (temporary.current === session) {
        temporary.current = undefined
        setOpeningChat(saved)
        setActive(id)
        updateWorkspace(id)
        setTemporaryChat(undefined)
        setTemporaryMode(false)
      }
    } catch (reason) {
      if (temporary.current === session) report(reason)
    } finally {
      if (temporary.current === session || !temporary.current) setSavingTemporary(false)
      session.saving = undefined
    }
  }

  function newProjectChat(item: SidebarGroup) {
    choose('chat')
    setDraftProject(item.id)
  }

  async function openClara() {
    const origin = navigationVersion.current
    try {
      if (clara) return choose('chat', clara.id)
      const result = await api.getClara({}).then(result => ({conversation: result.presentation}))
      if (!result.conversation) throw new Error('无法创建 Clara')
      if (origin === navigationVersion.current) choose('chat', result.conversation.id, result.conversation)
    } catch (reason) { report(reason) }
  }

  async function changeModel(value:ModelChoice) {
    if(savingModel)return
    setModelChoices(choices=>({...choices,[kind]:value}))
    try {localStorage.setItem(modelChoiceKey(account.id,kind),JSON.stringify(value))} catch { /* Retain the selection in memory. */ }
    if(current) {
      setSavingModel(true)
      try {
        const result = await api.setConversationPresentation({id:current.id,modelAlias:value.alias,reasoningEffort:value.effort})
        if (result.conversation) setTemporaryChat(item => item?.id === current.id && result.conversation?.temporary
          ? {...result.conversation, title: item.title} : item)
      } catch(reason) {
        refreshCatalog()
        report(reason)
        throw reason
      } finally {
        setSavingModel(false)
      }
    }
  }

  async function start(text: string, paths: string[], requestId: string, options: ComposerSubmission) {
    const origin = navigationVersion.current
    const session = temporary.current
    const submission = draft.current ??= { requestId: crypto.randomUUID() }
    setSendingDraft(homeDraft)
    try {
      if (!submission.conversation) {
        const result = await api.createConversation({ projectId: draftProject, requestId: submission.requestId, temporary: !!session,
          meta: options.knowledgeContext ? knowledgeChatMeta(options.knowledgeContext) : undefined })
        if (!result.conversation) throw new Error('无法创建聊天')
        submission.conversation = result.conversation
        if (session) {
          if (temporary.current !== session) {
            void discardTemporary(result.conversation.id)
            return
          }
          session.id = result.conversation.id
        }
      }
      const id = submission.conversation.id
      if (submission.planModeUnknown || submission.conversation.planMode !== homePlanMode) {
        submission.planModeUnknown = true
        await api.setPlanMode({id, enabled: homePlanMode})
        submission.planModeUnknown = false
        submission.conversation = {...submission.conversation, planMode: homePlanMode}
      }
      if (session && temporary.current !== session) return
      await api.sendMessage({id, text, requestId, attachmentPaths:paths, ...options, modelSelection:modelChoice})
      const firstLine = text.trim().split('\n', 1)[0] || paths[0]?.split('/').at(-1)
      const opened = {...submission.conversation, modelAlias: modelChoice.alias, reasoningEffort: modelChoice.effort,
        title: firstLine ? Array.from(firstLine).slice(0, 36).join('') : submission.conversation.title}
      if (session) {
        if (temporary.current !== session) return
        setTemporaryChat(opened)
        draft.current = undefined
        return
      }
      if (draft.current === submission) draft.current = undefined
      if (origin === navigationVersion.current) {
        if (dock) {
          setActive(id)
          setOpeningChat(opened)
          updateWorkspace(id)
          setDockExpanded(true)
        } else choose('chat', id, opened)
      }
    } catch (reason) {
      if (!session || temporary.current === session) { report(reason); throw reason }
    }
    finally { setSendingDraft(current => current === homeDraft ? undefined : current) }
  }

  async function logout() {
    if (spaceRoute && !confirmKnowledgeNavigation()) return
    navigationVersion.current++
    await endTemporary()
    try { await api.logout({}) } catch (reason) {
      if (ConnectError.from(reason).code !== Code.Unauthenticated) return report(reason)
    }
    if (sessionStorage.getItem(tokenKey)) sessionStorage.removeItem(tokenKey)
    else localStorage.removeItem(tokenKey)
    setAccount(undefined)
  }

  function toggleSidebar() {
    if (matchMedia(mobileNavigation).matches) {
      setProfile(false)
      setDrawer(!drawer)
      return
    }
    if (previewArea && previewArea !== activeArea) chooseNavigationArea(previewArea, previewArea === 'chat' ? active : '')
    else closeSidebarPreview()
    setSidebar(!sidebar)
    requestAnimationFrame(() => {
      const focus = sidebar
        ? rail.current?.querySelector<HTMLButtonElement>(`[data-sidebar-preview-trigger="${activeArea}"]`) ?? profileButton.current
        : sidebarButton.current
      focus?.focus({preventScroll:true})
    })
  }

  function focusPageHeading() {
    requestAnimationFrame(() => main.current?.querySelector<HTMLElement>('.page-content h1')?.focus({preventScroll:true}))
  }

  function openSetting(value:Section) {
    setSection(value)
    choose(value==='archive'?'archive':'settings')
    focusPageHeading()
  }

  function openManagement(value: AdminSection) {
    if (spaceRoute && !confirmKnowledgeNavigation()) return
    prepareNavigation()
    openAdmin(value)
    if (admin === value) focusPageHeading()
  }

  function openAccountPage(target: 'settings' | 'admin') {
    if (!matchMedia(mobileNavigation).matches) setSidebar(true)
    if (target === 'settings') openSetting('general')
    else openManagement(rememberedAdminSection())
  }

  function chooseNavigationArea(area: NavigationArea, id = '') {
    if (area === 'spaces') {
      openSpace(spaceRoute)
    } else if (area === 'chat' && dock) {
      openDockFull()
    } else if (area === 'chat' && admin) {
      prepareNavigation()
      leaveAdmin()
      setPage('chat')
    } else choose(area, id)
  }

  function chooseRail(area: NavigationArea, event: React.MouseEvent<HTMLButtonElement>) {
    const keyboard = event.detail === 0
    const touch = 'pointerType' in event.nativeEvent && event.nativeEvent.pointerType === 'touch'
    const openPreview = !sidebar && !matchMedia(mobileNavigation).matches
    const openCurrentPreview = openPreview && area === activeArea && (keyboard || touch)
    if (!openCurrentPreview) chooseNavigationArea(area)
    if (openPreview) {
      showSidebarPreview(area)
      if (keyboard) requestAnimationFrame(() => sidebarButton.current?.focus({preventScroll:true}))
    }
  }

  function openSchedule() {
    if (page !== 'schedule') choose('schedule')
    else {
      closeSidebarPreview()
      setDrawer(false)
    }
  }

  function openLibrary(section: LibrarySection) {
    if (!openSpace()) return false
    setLibrarySection(section)
    return true
  }

  function createKnowledge(action: KnowledgeCreateAction) {
    if (action === 'page' || action === 'space') {
      closeSidebarPreview()
      setDrawer(false)
      setKnowledgeCreate(action)
    } else {
      let opened = false
      // Mount the file input in the same click so the browser retains user activation.
      flushSync(() => { opened = openLibrary('files') })
      if (opened) fileCreate.current?.[action]()
    }
  }

  function railButton(area: NavigationArea, label: string, icon: React.ReactNode) {
    return <IconButton className={area === 'chat' ? 'icon rail-home' : undefined} label={label} side="right"
      aria-current={activeArea === area ? 'page' : undefined} {...sidebarPreviewTrigger(area)}
      onClick={event => chooseRail(area, event)}>
      {icon}{area === 'chat' && anyUnread && <span className="rail-home-unread" aria-label="有未读回复" />}
    </IconButton>
  }

  const newTask=()=>{openSchedule();setTaskDraft(emptyAutomationDraft())}
  const homeSelected = activeArea === 'chat'

  return <PreferencesProvider key={account.id} account={account.id} workspaceSidebar={sidebarSettings}><div className={'shell ' + (!sidebar ? 'collapsed ' : '') + (drawer ? 'drawer-open' : '')}
    data-page={page} data-sidebar-preview={previewArea}>
    {drawer && <button className="veil" aria-label="关闭导航" onClick={() => {
      setProfile(false)
      setDrawer(false)
      navButton.current?.focus()
    }} />}
    <div className="navigation">
      <nav ref={rail} className="rail" aria-label="主导航">
        {railButton('chat', '主页', homeSelected ? <HomeFilledIcon /> : <HomeIcon />)}
        {railButton('spaces', '资料空间', <FoldersIcon />)}
        {railButton('schedule', pageNames.schedule, <ClockIcon />)}
        <div className="rail-spacer" />
        <TooltipButton ref={profileButton} className="icon" label="账号菜单" side="right"
          aria-expanded={profile} aria-controls={profile ? 'account-menu' : undefined} onClick={() => {
            closeSidebarPreview()
            setProfile(value => !value)
          }}><span className="avatar" aria-hidden="true">{account.email.slice(0,2).toUpperCase()}</span></TooltipButton>
      </nav>
      {profile && <div ref={profileMenu} id="account-menu" className="profile-menu" role="group" aria-label="账号菜单">
        <strong>{account.email}</strong>
        {sessionStorage.getItem(tokenKey) && <small className="subtle">代登录会话</small>}
        <button type="button" className="nav-row" aria-current={activeArea === 'settings' ? 'page' : undefined}
          onClick={() => openAccountPage('settings')}><SettingsIcon />设置</button>
        {account.admin && <button type="button" className="nav-row" aria-current={activeArea === 'admin' ? 'page' : undefined}
          onClick={() => openAccountPage('admin')}><ShieldCheck />管理</button>}
        <hr />
        <button type="button" className="nav-row" onClick={() => void logout()}><LogOut />退出登录</button>
      </div>}
      <aside id="workspace-sidebar" className="sidebar" inert={!sidebar && !drawer && !previewArea}
        aria-label={pageNames[sidebarArea]+'导航'}>
        <div className="sidebar-heading">
          <strong>{pageNames[sidebarArea]}</strong>
          {sidebarArea==='chat' && <IconButton label="搜索聊天" shortcut={searchShortcut} aria-keyshortcuts={searchShortcut==='⌘K' ? 'Meta+K' : 'Control+K'} onClick={event => {
            event.currentTarget.focus({preventScroll:true})
            openChatSearch()
          }}><SearchIcon /></IconButton>}
          {sidebarArea==='schedule' && <AutomationSidebarTools sidebar={automationSidebar} />}
          {sidebarArea==='spaces' && <IconButton label="搜索空间页面" onClick={() => openSpace({view:'search'})}><SearchIcon /></IconButton>}
          <IconButton ref={sidebarButton} label={previewArea ? '固定侧栏' : '收起侧栏'} aria-controls="workspace-sidebar"
            onClick={toggleSidebar}><SidebarIcon /></IconButton>
        </div>
        {sidebarArea==='settings' ? <div className="nav-content">
          <NavSearch label="搜索设置" value={settingsTerm} change={setSettingsTerm} />
          <NavGroup title="个人" items={personalSettingsSections} term={settingsTerm} selected={section} choose={openSetting} />
          <NavGroup title="集成" items={integrationSettingsSections} term={settingsTerm} selected={section} choose={openSetting} />
        </div> : sidebarArea==='admin' ? <div className="nav-content">
          <NavSearch label="搜索管理" value={adminTerm} change={setAdminTerm} />
          <NavGroup title="后台管理" showCaption={false} items={adminNav} term={adminTerm} selected={admin} choose={openManagement} />
        </div> : sidebarArea==='spaces' ? <Suspense fallback={<p className="sidebar-empty" role="status">正在读取资料空间…</p>}>
          <KnowledgeSidebar route={spaceRoute} navigate={openSpace} create={createKnowledge}
            librarySection={librarySection} openLibrary={openLibrary} />
        </Suspense> : sidebarArea==='schedule' ? <AutomationSidebar sidebar={automationSidebar} store={schedule} selected={scheduleID} create={newTask}
          open={id=>{openSchedule();setScheduleID(id)}} edit={setTaskDraft} /> : null}
        <div className="sidebar-chat-content" hidden={sidebarArea!=='chat'}>
          <div className="nav-shortcuts">
            <button className="nav-row" onClick={() => choose('chat')}><ComposeIcon />新聊天</button>
            <button className={'nav-row ' + (current?.clara ? 'selected' : '')} aria-label={clara?.title ?? 'Clara'} onClick={() => void openClara()}>
              <ClaraAvatar path={clara?.avatarPath ?? 'preset:clara/face'} color={clara?.color} name={clara?.title} />
              <span className="sidebar-clara-label">{clara?.title ?? 'Clara'}</span>
              {claraUnread && <span className="clara-shortcut-unread" aria-label="有未读回复" />}
            </button>
          </div>
          <SidebarConversations conversations={conversations} active={active} choose={id=>choose('chat',id)} newChat={()=>choose('chat')}
            rename={setRenameItem} report={report} projects={projects}
            activeProject={activeProject} newProjectChat={newProjectChat} activity={indicators} titlePending={titlePending}
            visible={sidebarArea==='chat' && (sidebar || drawer || !!previewArea)} />
        </div>
      </aside>
      <SidebarResize />
    </div>
    <main ref={main} className="main" inert={drawer}>
      <header className="topbar">
        <IconButton className="icon nav-open" ref={navButton} label="展开导航" aria-controls="workspace-sidebar"
          aria-expanded={drawer} onClick={toggleSidebar}><SidebarIcon /></IconButton>
        {page==='chat' && project && <ProjectIcon project={project} className="topbar-project-icon" />}
        {page==='chat' && current && !current.clara && <span className="topbar-face-slot" ref={setFaceSlot} />}
        {page === 'spaces' ? <div id="knowledge-topbar" className="knowledge-topbar-slot">
          <span className="wiki-topbar-fallback">资料空间</span>
        </div> : <span className="topbar-title" data-title-pending={page === 'chat' && current && titlePending(current.id) || undefined}>
          {page==='chat' ? (current?.clara ? '' : current?.title ?? project?.title) : pageNames[page]}
        </span>}
        {page==='chat' && temporaryChat && <span className="temporary-label"><TemporaryChatIcon />临时聊天</span>}
        {page !== 'spaces' && <div className="topbar-spacer" />}
        {page==='chat' && !active && !project && !current && <IconButton className="icon temporary-toggle" label="临时聊天"
          tooltip={temporaryMode ? '退出临时聊天' : '临时聊天'} aria-pressed={temporaryMode} onClick={toggleTemporary}><TemporaryChatIcon /></IconButton>}
        {page==='chat' && temporaryChat && <IconButton label="保存聊天" disabled={savingTemporary} onClick={() => void saveTemporary()}><Bookmark /></IconButton>}
        <div id="chat-actions" hidden={page!=='chat'} />
      </header>
      {admin && <Suspense fallback={<section className="page-content settings-content admin-content" role="status">正在读取后台…</section>}><AdminPage section={admin} currentAccount={account.id} onAccount={setAccount} /></Suspense>}
      {page === 'settings' && <SettingsPage key={section} section={section} openFiles={() => openLibrary('files')} report={report}
        account={account} updateAccount={setAccount} revokeCurrent={logout} securityReturn={securityReturn} consumeSecurityReturn={consumeSecurityReturn} />}
      {page === 'spaces' && spaceRoute && !spaceRoute.spaceId && !spaceRoute.view && <section className="library-workspace" aria-label={ManagedLibraryPage ? undefined : '全部'}>
        {ManagedLibraryPage ? <ManagedLibraryPage /> : <FilesPage report={report} ref={fileCreate} create={createKnowledge} />}
      </section>}
      {page === 'spaces' && spaceRoute?.view === 'trash' && <TrashPage />}
      {page === 'spaces' && spaceRoute && (spaceRoute.spaceId || spaceRoute.view === 'search') && <Suspense fallback={<section className="page-content" role="status">正在读取资料空间…</section>}>
        <KnowledgeChatTargetContext value={setKnowledgeTarget}><KnowledgeSpaceView route={spaceRoute} navigate={openSpace} accountId={account.id} /></KnowledgeChatTargetContext>
      </Suspense>}
      {knowledgeCreate && <Suspense fallback={null}><KnowledgeCreateDialog action={knowledgeCreate} spaceId={spaceRoute?.spaceId}
        navigate={openSpace} close={() => setKnowledgeCreate(undefined)} /></Suspense>}
      {page==='schedule' && <AutomationsPage item={schedule.items.find(item=>item.id===scheduleID)} draft={taskDraft}
        edit={setTaskDraft} close={()=>setTaskDraft(undefined)} pick={setScheduleID} store={schedule} />}
      {page === 'archive' && <section className="page-content settings-content"><h1 tabIndex={-1}>已归档的聊天</h1>
        {conversations.filter(item => item.archived).map(item => <div className="setting-row" key={item.id}>
          <button className="plain" onClick={() => choose('chat', item.id)}>{item.title}</button>
          <button className="chip" disabled={item.locked} onClick={() => void api.updateConversation({id:item.id,archived:false}).catch(report)}>恢复</button>
        </div>)}
      </section>}
      <KnowledgeChatWindow accountId={account.id} dock={dock} visible={page === 'chat' || dock} target={knowledgeTarget}
        conversation={current} chats={dockChats} expanded={dockExpanded} expand={setDockExpanded}
        create={newDockChat} select={selectDockChat} openFull={openDockFull}>{current ?
        <Chat key={current.id} conversation={current} branchSource={branchSource} onTitle={updateTimelineTitle} subscribeTimeline={subscribeTimeline}
          onMissing={current.temporary ? () => choose('chat') : clearActive}
          goHome={() => choose('chat')} openConversation={(id, opening) => choose('chat', id, opening)} openChatSearch={openChatSearch}
          catalog={catalog} choice={modelChoice} changeModel={changeModel} savingModel={savingModel} refreshCatalog={refreshCatalog} report={report}
          project={project} faceSlot={dock ? null : faceSlot} activity={activities.get(current.id)} pageActive={page === 'chat' || dock}
          dock={dock} knowledgeContext={dock && knowledgeTarget ? {spaceId: knowledgeTarget.spaceId, pageId: knowledgeTarget.pageId ?? ''} : chatKnowledgeContext?.id === current.id ? chatKnowledgeContext.context : undefined}
          knowledgePending={dock && !!knowledgeTarget?.dirty}
          onActivity={() => {if (dock) setDockExpanded(true)}} onKnowledgeChange={() => refreshKnowledgeDirectory()}
          visible={foreground && !drawer && !search && (page === 'chat' || dock && dockExpanded) && (current.temporary || currentChat === current.id)} markRead={markRead} /> :
        active ? <div className="empty-main"><p>{workspaceReady ? '会话已不存在' : '正在读取会话'}</p>
          <button className="chip" onClick={() => choose('chat')}>返回主页</button></div> :
          <section className={temporaryMode ? 'home temporary-home' : 'home'}>
            {temporaryMode ? <div className="temporary-intro">
              <h1>临时聊天</h1>
              <p>离开或刷新时结束聊天。点「保存聊天」可将对话加入历史记录。</p>
            </div> : !project && !dock && <HomeGreeting key={homeDraft} avatar={clara?.avatarPath} color={clara?.color} name={clara?.title}
              inputActive={homeInputActive} visible={foreground && !drawer && !search && !homeActionsOpen && page === 'chat'} />}
            <div className="home-compose" key="home-compose"><Composer key={homeDraft} compact={temporaryMode || dock} docked={dock} quickActions={!temporaryMode && !dock} focusRequest={homeDraft} onSend={start} catalog={catalog} choice={modelChoice} refreshCatalog={refreshCatalog} changeModel={changeModel}
              report={report} busy={sendingDraft === homeDraft || savingModel || !!draftProject && !project || dock && (!workspaceReady || !!knowledgeTarget?.dirty)} placeholder={temporaryMode ? '发送消息' : dock ? knowledgeTarget?.pageId ? '处理此页面…' : '询问此空间…' : project ? '在「' + project.title + '」中新建聊天' : '交给 Clara'}
              openChatSearch={openChatSearch} plan={{enabled: homePlanMode, toggle: () => setPlannedHomeDraft(homePlanMode ? undefined : homeDraft)}}
              knowledgeContext={dock && knowledgeTarget ? {spaceId: knowledgeTarget.spaceId, pageId: knowledgeTarget.pageId ?? ''} : homeKnowledgeContext}
              knowledgePending={dock && !!knowledgeTarget?.dirty}
              project={project} onInputActivity={setHomeInputActive} onActionsOpenChange={setHomeActionsOpen} pageActive={page === 'chat' || dock} visible={foreground && !drawer && !search && (page === 'chat' || dock)}
              onFile={file => uploadAttachment(file, draftProject).catch(reason => {report(reason);throw reason})} />
            </div>
          </section>}</KnowledgeChatWindow>
    </main>
    <ReplyNotices notices={notices} conversations={conversations} open={id => choose('chat', id)} dismiss={dismiss} />
    {renameItem && <Dialog title="重命名会话" close={()=>setRenameItem(undefined)}><form className="work-form" onSubmit={event=>{
      event.preventDefault()
      const title=String(new FormData(event.currentTarget).get('title'))
      void api.updateConversation({id:renameItem.id,title}).then(()=>setRenameItem(undefined)).catch(report)
    }}><input aria-label="会话名称" name="title" defaultValue={renameItem.title} required maxLength={120} /><button className="primary">保存</button></form></Dialog>}
    {search && <ChatSearch conversations={conversations} projects={projects?.groups ?? []} close={() => setSearch(false)}
      openConversation={id => choose('chat', id)} openProject={newProjectChat} />}
  </div></PreferencesProvider>
}

type ComposerSubmission = {
  mode: string
  queueAction?: string
  queueVersion?: bigint
  draft: string
  skills: Pick<Skill, 'name' | 'path'>[]
  knowledgeReferences?: {spaceId:string;pageId:string}[]
  knowledgeContext?: KnowledgeChatReference
  replyTo?: string
  withdrawnMessageId?: string
}

type QueueAction = 'resume' | 'steer' | 'remove' | 'withdraw'
type ComposerPlanMode = {enabled: boolean; toggle: () => void; disabled?: boolean}

function planModeCommand(plan: ComposerPlanMode): ComposerCommand {
  return {
    id: 'plan-mode', name: plan.enabled ? '退出计划模式' : '进入计划模式',
    description: plan.enabled ? '切换回执行模式' : '先讨论任务并生成计划',
    icon: Lightbulb, aliases: [plan.enabled ? '/agent' : '/plan'], disabled: plan.disabled, run: plan.toggle,
  }
}

type ComposerSearch = {text: string; priority: ComposerSearchPriority; queryCharacters: (string | null)[]}

function startComposerSearch(text: string, priority: ComposerSearchPriority = 'default', triggerIndex?: number): ComposerSearch {
  const queryCharacters = Array<string | null>(text.length).fill('')
  if (triggerIndex !== undefined) queryCharacters[triggerIndex] = null
  return {text, priority, queryCharacters}
}

function editComposerSearch(search: ComposerSearch, text: string, caret: number, inserted: string) {
  // Match the unchanged suffix after the caret first, so repeated characters are attributed to the edit at the caret.
  let oldEnd = search.text.length
  let newEnd = text.length
  while (oldEnd > 0 && newEnd > caret && search.text[oldEnd - 1] === text[newEnd - 1]) {
    oldEnd--
    newEnd--
  }
  const prefixLimit = text.slice(0, caret).endsWith(inserted) ? caret - inserted.length : caret
  let start = 0
  while (start < prefixLimit && start < oldEnd && search.text[start] === text[start]) start++

  return {
    priority: search.priority,
    text,
    queryCharacters: [
      ...search.queryCharacters.slice(0, start),
      ...text.slice(start, newEnd).split(''),
      ...search.queryCharacters.slice(oldEnd),
    ],
  }
}

function Composer({ onSend, busy, placeholder, reply, clearReply, stop, stopLabel = '停止回复', forceQueue = false, onFile, catalog, choice, changeModel, refreshCatalog, report, plan, planPrompt, commands = [], openChatSearch, focusRequest, conversationId, queue, setQueue, queueReceipt, project, knowledgeEnabled = true, knowledgeContext, knowledgePending = false, quickActions = false, suspended = false, questionOpen = false, showAlongsidePlan = false, compact = false, docked = false, onInputActivity, onActionsOpenChange, pageActive = true, visible = true, timelineRevision }: {
  conversationId?: string; queue?: MessageQueue; setQueue?: (queue: MessageQueue) => void
  queueReceipt?: (id: string) => string | undefined
  onSend: (text: string, paths: string[], requestId: string, options: ComposerSubmission) => Promise<void>; busy?: boolean; placeholder: string; reply?: ChatMessage;
  clearReply?: () => void; stop?: () => Promise<unknown>; stopLabel?: string; forceQueue?: boolean; onFile?: (file: File) => Promise<string>
  catalog?:ListModelsResponse; choice:ModelChoice; changeModel:(choice:ModelChoice)=>Promise<void>; refreshCatalog:()=>void; report:ErrorHandler
  plan?: ComposerPlanMode; commands?: readonly ComposerCommand[]; openChatSearch: () => void
  planPrompt?: React.ReactNode; focusRequest?: number; compact?: boolean; project?: SidebarGroup; knowledgeEnabled?: boolean
  knowledgeContext?: KnowledgeChatReference; knowledgePending?: boolean; quickActions?: boolean
  suspended?: boolean; questionOpen?: boolean; showAlongsidePlan?: boolean; docked?: boolean
  onInputActivity?: (active: boolean) => void; onActionsOpenChange?: (open: boolean) => void; pageActive?: boolean; visible?: boolean; timelineRevision?: bigint
}) {
  const [value, setValue] = useState('')
  const {appearance, composer: composerPreference, ready: preferencesReady}=usePreferences()
  const punctuation=useSmartPunctuation(appearance.smartPunctuation,value=>{requestId.current='';setValue(value)})
  const [sending, setSending] = useState(false)
  const [attachments, setAttachments] = useState<{path:string;name:string}[]>([])
  const workspaceAccess = project?.workspaceAccess !== false
  const knowledgeAccess = knowledgeEnabled
  const requestId = useRef('')
  const submission = useRef<{draftKey: string; modeKey: string; contextQueue: boolean; knowledgeContext?: KnowledgeChatReference}>(undefined)
  const [acting, setActing] = useState(false)
  const actionLock = useRef(false)
  const queueRequest = useRef<{key:string;id:string;version:bigint} | undefined>(undefined)
  const sendLock = useRef(false)
  const [altHeld, setAltHeld] = useState(false)
  const [restoredReply, setRestoredReply] = useState<string>()
  const [restoredQuestion, setRestoredQuestion] = useState<{id: string; quote: string}>()
  const [restoredKnowledgeContext, setRestoredKnowledgeContext] = useState<KnowledgeChatReference>()
  const [confirmation, setConfirmation] = useState<{version: bigint; count: number}>()
  const [pendingWithdrawal, setPendingWithdrawal] = useState<string>()
  const focusAfterWithdrawal = useRef(false)
  const [uploading, setUploading] = useState(false)
  const input = useRef<HTMLTextAreaElement>(null)
  const composing = useRef(false)
  const uploader = useRef<HTMLInputElement>(null)
  const [actionSearch, setActionSearch] = useState<ComposerSearch>()
  const addMenu = actionSearch !== undefined
  const inputValue = actionSearch?.text ?? value
  const inputPlaceholder = actionSearch
    ? actionSearch.priority === 'knowledge' ? '查找 Wiki 页面或空间' : docked && actionSearch.priority === 'default' ? placeholder : '搜索操作和技能'
    : plan?.enabled ? '描述你的任务以生成计划…' : placeholder
  const [skills,setSkills]=useState<Pick<Skill,'name'|'path'>[]>([])
  const [knowledge,setKnowledge]=useState<KnowledgeSelection[]>([])
  const actions=useRef<ComposerActionsHandle>(null)
  const modelPicker = useRef<ModelPickerHandle>(null)
  const hideComposer = questionOpen || (!!planPrompt && !showAlongsidePlan)
  const inputActivity = useInputActivity(onInputActivity, visible && !suspended && !hideComposer && !addMenu && !sending && !acting)
  const [filePicker,setFilePicker]=useState(false)
  const [knowledgePicker,setKnowledgePicker]=useState(false)
  const composer=useRef<HTMLFormElement>(null)
  const dismissFromEffect = useEffectEvent(() => dismissActions())
  useLayoutEffect(() => {
    if (focusRequest) input.current?.focus()
  }, [focusRequest])
  useLayoutEffect(() => {
    if (pendingWithdrawal || acting || !focusAfterWithdrawal.current) return
    focusAfterWithdrawal.current = false
    if (pageActive && !hideComposer && !suspended) input.current?.focus()
  }, [pendingWithdrawal, acting, pageActive, hideComposer, suspended])
  useLayoutEffect(() => {
    onActionsOpenChange?.(addMenu)
  }, [addMenu, onActionsOpenChange])
  useEffect(() => () => onActionsOpenChange?.(false), [onActionsOpenChange])
  useEffect(() => {
    if (!addMenu) return
    function outside(event: PointerEvent) {
      const target = event.target
      if (target === input.current || (target instanceof Element && composer.current?.contains(target) && target.closest('.composer-actions, .add-anchor'))) return
      dismissFromEffect()
    }
    function escape(event: KeyboardEvent) {
      if (event.key === 'Escape' && !event.isComposing && !composing.current) dismissFromEffect()
    }
    document.addEventListener('pointerdown', outside)
    document.addEventListener('keydown', escape)
    return () => {
      document.removeEventListener('pointerdown', outside)
      document.removeEventListener('keydown', escape)
    }
  }, [addMenu])
  useComposerLayout(composer, input, inputValue, compact, suspended || questionOpen)
  useEffect(() => {
    if (suspended || hideComposer || !pageActive) dismissFromEffect()
  }, [suspended, hideComposer, pageActive])
  useEffect(() => {
    if (!workspaceAccess || suspended || questionOpen) setFilePicker(false)
    if (suspended || questionOpen) setConfirmation(undefined)
  }, [workspaceAccess, suspended, questionOpen])
  useEffect(() => {
    if (!knowledgeAccess || suspended || questionOpen) setKnowledgePicker(false)
  }, [knowledgeAccess, suspended, questionOpen])
  useEffect(() => {
    if (reply) setRestoredQuestion(undefined)
  }, [reply])
  useLayoutEffect(() => {
    setRestoredReply(undefined)
    setRestoredQuestion(undefined)
    requestId.current = ''
  }, [timelineRevision])
  useEffect(() => {
    if (forceQueue) setConfirmation(undefined)
  }, [forceQueue])
  useEffect(() => {
    if (!pageActive || suspended || hideComposer) setPendingWithdrawal(undefined)
  }, [pageActive, suspended, hideComposer])
  function closeActions() {
    setActionSearch(undefined)
    input.current?.focus()
  }
  function dismissActions(text = actionSearch?.text) {
    if (text === undefined) return
    setActionSearch(undefined)
    if (text !== value) {
      requestId.current = ''
      setValue(text)
    }
  }
  function pickKnowledge(reference: KnowledgeSelection) {
    setKnowledge(previous => previous.length < 10 && !previous.some(item => item.spaceId === reference.spaceId && item.pageId === reference.pageId)
      ? [...previous,reference] : previous)
    requestId.current = ''
    closeActions()
  }
  const hasContent = !!value.trim() || attachments.length > 0 || skills.length > 0
  const hasDraft = hasContent || knowledge.length > 0
  const blockedProjectInput = project?.workspaceAccess === false &&
    (skills.length > 0 || attachments.some(file => !file.path.startsWith('/.agents/projects/' + project.id + '/')))
  const queuePaused = !!queue?.paused && !!queue.messages.length
  const followup = !!stop || queuePaused
  const draft = useMemo(() => ({
    draft: value, skills, replyTo: restoredReply ?? reply?.id, withdrawnMessageId: reply ? undefined : restoredQuestion?.id,
    ...(knowledge.length ? {knowledgeReferences:knowledge.map(({spaceId,pageId}) => ({spaceId,pageId}))} : {}),
    knowledgeContext: restoredKnowledgeContext ?? knowledgeContext,
  }), [value, skills, restoredReply, reply, restoredQuestion, knowledge, restoredKnowledgeContext, knowledgeContext?.spaceId, knowledgeContext?.pageId])
  const paths = useMemo(() => attachments.map(file => file.path), [attachments])
  const draftKey = useMemo(() => JSON.stringify({...draft, knowledgeContext:restoredKnowledgeContext, paths, modelSelection:choice}), [draft, restoredKnowledgeContext, paths, choice])
  const retryContextQueue = !!requestId.current && submission.current?.draftKey === draftKey && submission.current.contextQueue
  const queueOnly = forceQueue || retryContextQueue
  const canSend = !suspended && !hideComposer && hasContent && !busy && !knowledgePending && !uploading && !blockedProjectInput &&
    (knowledgeAccess || !knowledge.length) && preferencesReady
  function sendMode(invert: boolean) {
    if (queueOnly) return 'queue'
    if (!followup) return 'steer'
    const mode = composerPreference.followupMode || 'steer'
    return invert ? mode === 'steer' ? 'queue' : 'steer' : mode
  }
  useEffect(() => {
    const key = (event: KeyboardEvent) => setAltHeld(event.altKey)
    const reset = () => setAltHeld(false)
    window.addEventListener('keydown',key)
    window.addEventListener('keyup',key)
    window.addEventListener('blur',reset)
    return () => {window.removeEventListener('keydown',key);window.removeEventListener('keyup',key);window.removeEventListener('blur',reset)}
  }, [])
  function queueAction(action: QueueAction, item?: QueuedMessage) {
    if (action === 'withdraw' && item && (hasDraft || reply || restoredReply || restoredQuestion)) {
      if (!actionLock.current && !sendLock.current) setPendingWithdrawal(item.id)
      return
    }
    void updateQueue(action, item?.id).catch(report)
  }

  async function updateQueue(action: QueueAction, messageId?: string) {
    if (!conversationId || !queue || actionLock.current || sendLock.current) return
    if (forceQueue && (action === 'resume' || action === 'steer')) return
    actionLock.current = true
    setActing(true)
    try {
      const key = action + ':' + (messageId ?? '')
      if (queueRequest.current?.key !== key) queueRequest.current = {key,id:crypto.randomUUID(),version:queue.version}
      const result = await api.updateMessageQueue({id:conversationId,messageId,action,version:queueRequest.current.version,requestId:queueRequest.current.id})
      queueRequest.current=undefined
      if (result.queue) setQueue?.(result.queue)
      if (result.withdrawn) {
        const item = result.withdrawn
        setValue(item.draft)
        setAttachments(item.attachments.map(file => ({path:file.path,name:file.name})))
        setSkills(item.skills)
        setKnowledge(item.knowledgeReferences.map(({spaceId,pageId}) => ({spaceId,pageId,title:pageId ? 'Wiki 页面' : 'Wiki 空间'})))
        setRestoredKnowledgeContext(item.knowledgeContext)
        clearReply?.()
        setRestoredReply(item.replyTo || undefined)
        setRestoredQuestion(item.questionQuote ? {id: item.id, quote: item.questionQuote} : undefined)
        requestId.current = ''
        setActionSearch(undefined)
        if (pendingWithdrawal) focusAfterWithdrawal.current = true
        else input.current?.focus()
      }
    } catch (reason) {
      if ([Code.Aborted,Code.InvalidArgument,Code.FailedPrecondition,Code.NotFound].includes(ConnectError.from(reason).code)) queueRequest.current=undefined
      void api.getMessageQueue({id:conversationId}).then(result => {if(result.queue)setQueue?.(result.queue)}).catch(() => {})
      throw reason
    } finally {actionLock.current=false;setActing(false)}
  }
  async function stopReply() {
    if (!stop || actionLock.current) return
    actionLock.current=true
    setActing(true)
    try {await stop()} catch(reason) {report(reason)} finally {actionLock.current=false;setActing(false)}
  }
  async function send(invert = false, resolution?: 'keep' | 'clear', requestedMode?: 'queue') {
    if (!canSend || (addMenu && !requestedMode) || sendLock.current || actionLock.current) return
    const queueAction = queueOnly || requestedMode ? undefined : resolution
    const mode = queueAction ? 'steer' : requestedMode ?? sendMode(invert)
    if (mode === 'steer' && queuePaused && !queueAction) {
      setConfirmation({version:queue!.version,count:queue!.messages.length})
      return
    }
    const queueVersion = queueAction ? confirmation?.version : undefined
    const modeKey = JSON.stringify([mode, queueAction, String(queueVersion ?? '')])
    if (!requestId.current || submission.current?.draftKey !== draftKey || submission.current.modeKey !== modeKey) {
      requestId.current = ''
      submission.current = {draftKey, modeKey, contextQueue:queueOnly, knowledgeContext:draft.knowledgeContext}
    }
    const options: ComposerSubmission = {...draft, knowledgeContext:submission.current?.knowledgeContext, mode, queueAction, queueVersion}
    requestId.current ||= crypto.randomUUID()
    sendLock.current=true
    inputActivity.clear()
    setSending(true)
    const text = [...skills.map(skill => `使用技能「${skill.name}」（${skill.path}）。`), value].filter(Boolean).join('\n\n')
    try {
      await onSend(text, paths, requestId.current, options)
      setValue('');setAttachments([]);setSkills([]);setKnowledge([]);setRestoredReply(undefined);setRestoredQuestion(undefined);setRestoredKnowledgeContext(undefined);requestId.current='';setConfirmation(undefined)
    } catch (reason) {
      if (ConnectError.from(reason).code === Code.Aborted || ConnectError.from(reason).code === Code.FailedPrecondition) {
        setConfirmation(undefined)
        if (conversationId) void api.getMessageQueue({id:conversationId}).then(result => {if(result.queue)setQueue?.(result.queue)}).catch(() => {})
      }
    } finally {sendLock.current=false;setSending(false)}
  }
  const planCommand = plan && planModeCommand({...plan, disabled: plan.disabled || busy || sending || acting})
  const menuCommands: ComposerCommand[] = []
  if (planCommand) menuCommands.push(planCommand)
  menuCommands.push(...commands,
    {id: 'model', name: '选择模型', description: '设置模型和推理强度', icon: Brain, aliases: ['/model'], run: () => modelPicker.current?.open()},
    {id: 'search-chat', name: '搜索聊天', description: '查找并继续已有聊天', icon: SearchIcon, aliases: ['/resume'], run: openChatSearch},
  )
  if (stop) menuCommands.push({id: 'stop', name: '停止当前操作', description: stopLabel, icon: StopIcon, aliases: ['/cancel'], run: () => void stopReply()})
  if ((followup || queueOnly) && hasContent) menuCommands.push({
    id: 'queue-draft', name: '排队发送草稿', description: '把当前草稿加入消息队列', icon: List, aliases: ['/follow'],
    disabled: !canSend || sending || acting, run: () => void send(false, undefined, 'queue'),
  })
  if (queuePaused) menuCommands.push({id: 'resume-queue', name: '继续队列', description: '处理已排队的消息', icon: Play,
    disabled: forceQueue, run: () => queueAction('resume'),
  })
  const buttonLabel = hasContent ? sendMode(altHeld) === 'queue' ? '排队发送' : '发送消息' : stop ? stopLabel : queuePaused ? '继续队列' : '发送消息'
  if (suspended) return null
  return <>{!questionOpen && planPrompt && <div className="plan-composer">
    {planPrompt}{hideComposer && <ModelPicker catalog={catalog} choice={choice} change={changeModel} refresh={refreshCatalog} />}
  </div>}
  {queue && !hideComposer && <ComposerQueue queue={queue} busy={acting || sending} forceQueue={forceQueue} receipt={queueReceipt} action={queueAction} report={report} />}
  <form ref={composer} className="composer" data-compact={compact} data-actions-open={addMenu} hidden={hideComposer} onSubmit={event => {event.preventDefault(); void send()}}>
    {(reply || restoredReply || restoredQuestion) && <div className="quote-preview"><Reply /><span>{reply ? (reply.proposal?.markdown ?? reply.text).slice(0, 120) : restoredQuestion?.quote ?? '引用原消息'}</span><IconButton label="取消引用" disabled={sending || acting} onClick={() => {clearReply?.();setRestoredReply(undefined);setRestoredQuestion(undefined);requestId.current=''}}><X /></IconButton></div>}
    {(attachments.length>0 || skills.length>0 || knowledge.length>0) && <div className="composer-attachments">{attachments.map(file => <div className="attachment-chip" key={file.path}><FileIcon /><span>{file.name}</span><IconButton label={'移除 ' + file.name} disabled={sending || acting} onClick={() => {
      requestId.current=''
      setAttachments(items => items.filter(item => item.path !== file.path))
    }}><X /></IconButton></div>)}
    {skills.map(skill => <span className="attachment-chip" key={skill.path}>
      <span>{skill.name}</span><IconButton label={'移除技能 ' + skill.name} disabled={sending || acting} onClick={() => {setSkills(items => items.filter(item => item.path !== skill.path));requestId.current=''}}><X /></IconButton>
    </span>)}
    {knowledge.map(reference => <span className="attachment-chip" key={reference.spaceId + ':' + reference.pageId}>
      <StackIcon /><span>{reference.title}</span><IconButton label={'移除 Wiki 引用 ' + reference.title} disabled={sending || acting}
        onClick={() => {setKnowledge(items => items.filter(item => item !== reference));requestId.current=''}}><X /></IconButton>
    </span>)}</div>}
    {blockedProjectInput && <p className="subtle" role="status">项目已停用资料库，请移除之前选取的文件和技能。</p>}
    {knowledgePending && <p className="subtle" role="status">正在同步页面，完成后即可发送。</p>}
    {!knowledgeAccess && !!knowledge.length && <p className="subtle" role="status">此聊天未启用资料空间访问，请移除 Wiki 引用。</p>}
    <textarea onInput={event => {
      if (addMenu) return
      punctuation.onInput(event)
      inputActivity.pulse()
    }} onCompositionStart={() => {
      composing.current = true
      punctuation.onCompositionStart()
      if (!addMenu) inputActivity.pulse()
    }} onCompositionUpdate={inputActivity.pulse} onCompositionEnd={() => {
      composing.current = false
      punctuation.onCompositionEnd()
      if (!addMenu) inputActivity.pulse()
    }} onBlur={inputActivity.clear}
      ref={input} readOnly={sending || acting} value={inputValue} rows={1}
      placeholder={inputPlaceholder}
      aria-label={placeholder}
      onChange={event => {
        const {value: text, selectionStart} = event.currentTarget
        const {data, inputType, isComposing} = event.nativeEvent as InputEvent
        const wikiTrigger = data === '@' && knowledgeAccess && knowledge.length < 10 &&
          (selectionStart === 1 || /\s/.test(text[selectionStart - 2]))
        if ((inputType === 'insertText' || inputType === 'insertCompositionText') && !isComposing && !composing.current &&
          (wikiTrigger || data === '$' || (data === '/' && inputValue === '')) && text[selectionStart - 1] === data) {
          modelPicker.current?.close()
          setActionSearch(startComposerSearch(text, wikiTrigger ? 'knowledge' : data === '$' ? 'skills' : 'commands', selectionStart - 1))
          return
        }
        if (actionSearch) {
          const search = inputType === 'historyUndo' && text === value && actionSearch.priority === 'default'
            ? startComposerSearch(value)
            : editComposerSearch(actionSearch, text, selectionStart, data ?? '')
          if (search.priority !== 'default' && !search.queryCharacters.includes(null)) dismissActions(text)
          else setActionSearch(search)
          return
        }
        requestId.current = ''
        setValue(text)
      }}
      onKeyDown={event => {
        if (composing.current || event.nativeEvent.isComposing) return
        if(addMenu) {actions.current?.keyDown(event);return}
        if(punctuation.onKeyDown(event)) {
          inputActivity.pulse()
          return
        }
        if(event.key === 'Enter' && !event.shiftKey) {event.preventDefault();void send(event.altKey)}
      }} />
    <div className="composer-tools">
      <div className="composer-start-tools">
        <div className="add-anchor"><IconButton label="添加内容" disabled={sending || acting} aria-expanded={addMenu} aria-haspopup="listbox" onClick={()=>{
          if (addMenu) dismissActions()
          else {
            modelPicker.current?.close()
            setActionSearch(startComposerSearch(value))
          }
          input.current?.focus()
        }}><ComposerPlusIcon /></IconButton></div>
        {plan?.enabled && planCommand && <TooltipButton className="composer-plan-mode" label={planCommand.name} disabled={planCommand.disabled}
          onClick={() => {dismissActions();input.current?.focus();planCommand.run()}}><Lightbulb aria-hidden="true" />计划</TooltipButton>}
      </div>
      {onFile && <input type="file" hidden ref={uploader} onChange={event => {
          const file = event.target.files?.[0]
          event.target.value = ''
          if (!file) return
          setUploading(true)
          void onFile(file).then(path => {requestId.current='';setAttachments(items => [...items,{path,name:file.name}])}).catch(() => {}).finally(() => setUploading(false))
        }} />}
      <span className="composer-spacer" />
      <ModelPicker ref={modelPicker} catalog={catalog} choice={choice} change={changeModel} refresh={refreshCatalog} iconOnly={docked}
        onTriggerOpen={() => dismissActions()} />
      <TooltipButton className="send" label={buttonLabel} side="above"
        tooltip={hasContent && followup && !queueOnly ? `${buttonLabel} · 切换${sendMode(altHeld) === 'queue' ? '引导' : '排队'}` : buttonLabel}
        shortcut={hasContent && followup && !queueOnly ? 'Alt' : undefined}
        disabled={addMenu || sending || acting || (hasContent ? !canSend : !stop && (!queuePaused || forceQueue))}
        onClick={event => {if(hasContent)void send(event.altKey);else if(stop)void stopReply();else if(queuePaused)queueAction('resume')}}>
        {!hasContent && stop ? <StopIcon /> : !hasContent && queuePaused ? <Play size={20} fill="currentColor" /> : <ArrowUpIcon />}
      </TooltipButton>
    </div>
    {actionSearch && !hideComposer && pageActive && <ComposerActions ref={actions} docked={docked} priority={actionSearch.priority} commands={menuCommands} query={actionSearch.queryCharacters.join('')}
      input={input.current} close={closeActions} dismiss={() => dismissActions()} uploadsDisabled={!onFile || uploading || attachments.length >= 10} workspaceAccess={workspaceAccess}
      pickKnowledge={knowledgeAccess && knowledge.length < 10 ? pickKnowledge : undefined}
      showKnowledgePicker={knowledgeAccess && knowledge.length < 10 ? () => {closeActions();setKnowledgePicker(true)} : undefined}
      upload={()=>{closeActions();uploader.current?.click()}} files={()=>{closeActions();setFilePicker(true)}}
      pick={skill=>{setSkills(items=>items.some(item=>item.path===skill.path)?items:[...items,skill]);requestId.current='';closeActions()}} />}
  </form>
  {quickActions && !hideComposer && <div className="composer-quick-actions" aria-label="快捷操作">
    {onFile && <button type="button" disabled={sending || acting || uploading || attachments.length >= 10}
      onClick={() => uploader.current?.click()}><PaperclipIcon />添加文件</button>}
    {knowledgeAccess && <button type="button" disabled={sending || acting || knowledge.length >= 10}
      onClick={() => {dismissActions();setKnowledgePicker(true)}}><StackIcon />引用资料</button>}
    {workspaceAccess && <button type="button" disabled={sending || acting} onClick={() => {
      modelPicker.current?.close()
      setActionSearch(startComposerSearch(value, 'skills'))
      input.current?.focus()
    }}><BookOpenIcon />选择技能</button>}
  </div>}
  {confirmation && !forceQueue && !questionOpen && <Dialog title="发送消息？" close={() => {if(!sending)setConfirmation(undefined)}} className="send-confirmation">
    <p>你即将发送一条消息。要清除之前已排队的 {confirmation.count} 条消息吗？</p>
    <footer><button type="button" className="chip danger" disabled={sending} onClick={() => void send(false,'clear')}>清空队列</button><button type="button" className="primary" disabled={sending} onClick={() => void send(false,'keep')}>发送消息</button></footer>
  </Dialog>}
  {pageActive && !hideComposer && pendingWithdrawal && <ConfirmAction action={{
    title: '替换草稿',
    description: '取回这条排队消息进行编辑会覆盖输入框中的草稿。',
    label: '替换草稿',
    danger: true,
    run: () => updateQueue('withdraw', pendingWithdrawal),
  }} close={() => setPendingWithdrawal(undefined)} />}
  {filePicker && workspaceAccess && !questionOpen && <FilePicker close={()=>setFilePicker(false)} report={report} pick={file=>{
    requestId.current=''
    setAttachments(items=>items.some(item=>item.path===file.path)?items:[...items,{path:file.path,name:file.path.split('/').at(-1) || file.path}])
  }} />}
  {knowledgePicker && knowledgeAccess && !questionOpen && <KnowledgePicker title="从资料空间引用" pick={pickKnowledge} close={() => setKnowledgePicker(false)} />}
  </>
}

type FeedbackState = Pick<ChatMessage, 'feedback' | 'feedbackRevision'>
type ClaraReactionState = Pick<ClaraMessageReactionState, 'messageId' | 'userEmoji' | 'claraEmoji' | 'version'>

type Timeline = Pick<GetTimelineResponse, 'messages' | 'turns' | 'hasOlder' | 'queue' | 'contextOperations' | 'turnFiles' | 'timelineRevision' | 'retryTurnId' | 'retryMessageId'> & {
  events: Event[]; pendingQuestions: Event[]; planMode?: boolean; playbackEpoch: number; liveTurns: Set<string>; liveMessages: Set<string>
  connectionEpoch: number; branchAfterMessageSequence?: bigint
  feedbackUpdates: ReadonlyMap<string, FeedbackState>
}

function mergeMessageFeedback(message: ChatMessage, update?: FeedbackState): ChatMessage {
  if (!update || update.feedbackRevision <= message.feedbackRevision) return message
  return {...message, feedback: update.feedback, feedbackRevision: update.feedbackRevision, disliked: update.feedback === MessageFeedback.NEGATIVE}
}

function mergeTurnFiles(first: Timeline['turnFiles'], second: Timeline['turnFiles']) {
  const byGroup = new Map(first.map(group => [group.groupId, group]))
  for (const group of second) {
    const prior = byGroup.get(group.groupId)
    byGroup.set(group.groupId, prior?.messageIds.length && group.messageIds.length
      ? {...group, messageIds: [...new Set([...prior.messageIds, ...group.messageIds])]}
      : group)
  }
  return [...byGroup.values()]
}

function mergeEvents(first: Event[], second: Event[]) {
  const bySequence = new Map([...first, ...second].map(event => [event.sequence, event]))
  return [...bySequence.values()].sort((a, b) => a.sequence < b.sequence ? -1 : 1)
}

function mergeContextOperations(first: ContextOperation[], second: ContextOperation[]) {
  const byId = new Map([...first, ...second].map(operation => [operation.id, operation]))
  return [...byId.values()].sort((a, b) => {
    if (a.afterMessageSequence !== b.afterMessageSequence) return a.afterMessageSequence < b.afterMessageSequence ? -1 : 1
    return a.sequence < b.sequence ? -1 : a.sequence > b.sequence ? 1 : 0
  })
}

function isDraftEvent(event: Event) {
  return event.kind === 'text.delta' || event.kind === 'reasoning.preview'
}

function useTimeline(id: string, smooth: boolean, resident: boolean, subscribe: TimelineSubscriber,
  onTitle: (id: string, value: TimelineTitle) => void, onFace: (event?: Event) => void) {
  const [timeline, setTimeline] = useState<Timeline>({
    messages: [], turns: [], events: [], pendingQuestions: [], contextOperations: [], hasOlder: false, playbackEpoch: 0, connectionEpoch: 0, liveTurns: new Set(), liveMessages: new Set(),
    turnFiles: [], timelineRevision: 0n, retryTurnId: '', retryMessageId: '', feedbackUpdates: new Map(),
  })
  const [online, setOnline] = useState(true)
  const [goalChanges, setGoalChanges] = useState(0)
  const [missing, setMissing] = useState(false)
  const [paging, setPaging] = useState(false)
  const [reactions, setReactions] = useState<ReadonlyMap<string, ClaraReactionState>>(new Map())
  const didPage = useRef(false)
  const oldestPagedSequence = useRef<bigint>(undefined)
  const loading = useRef<AbortController>(undefined)
  const timelineRevision = useRef(0n)
  const updateTitle = useRef(onTitle)
  updateTitle.current = onTitle
  const faceEvents = useRef(onFace)
  faceEvents.current = onFace

  function mergeReactions(updates: ClaraReactionState[]) {
    if (!updates.length) return
    setReactions(previous => {
      let merged: Map<string, ClaraReactionState> | undefined
      for (const update of updates) {
        const current = (merged ?? previous).get(update.messageId)
        if (current && current.version >= update.version) continue
        merged ??= new Map(previous)
        merged.set(update.messageId, update)
      }
      return merged ?? previous
    })
  }

  function setFeedback(id: string, update: FeedbackState) {
    setTimeline(previous => {
      const current = previous.feedbackUpdates.get(id)
      if (current && current.feedbackRevision >= update.feedbackRevision) return previous
      const feedbackUpdates = new Map(previous.feedbackUpdates).set(id, update)
      const messages = previous.messages.map(message => message.id === id ? mergeMessageFeedback(message, update) : message)
      return {...previous, messages, feedbackUpdates}
    })
  }

  useEffect(() => {
    const controller = new AbortController()
    const { signal } = controller
    let cursor = 0n
    let snapshotCursor = 0n
    let subscribed = false
    let queued: Event[] = []
    let flushTimer: number | undefined
    function flush() {
      window.clearTimeout(flushTimer)
      flushTimer = undefined
      if (!queued.length) return
      const batch = queued
      queued = []
      if (!signal.aborted) setTimeline(previous => ({...previous, events: [...previous.events, ...batch]}))
    }
    async function snapshot(live: boolean, newSubscription = false, cursorExpired = false) {
      const value = await (resident
        ? api.getClaraTimeline({id, reactionsAfter: subscribed ? snapshotCursor : undefined}, {signal})
        : api.getTimeline({id}, {signal}))
      if (signal.aborted) return
      if ('reactions' in value) mergeReactions(value.reactions)
      if ('titlePending' in value) updateTitle.current(id, value)
      const revision = 'timelineRevision' in value ? value.timelineRevision : 0n
      const invalidated = timelineRevision.current !== revision
      if (invalidated) {
        timelineRevision.current = revision
        loading.current?.abort()
        didPage.current = false
        oldestPagedSequence.current = undefined
      }
      const recoveredFeedback = new Map<string, FeedbackState>()
      const first = value.messages[0]?.sequence
      const oldest = oldestPagedSequence.current
      if (cursorExpired && !resident && oldest !== undefined && first !== undefined) {
        loading.current?.abort()
        let before = first
        while (before > oldest) {
          const page = await api.getTimeline({id, before, after: oldest - 1n}, {signal})
          if (signal.aborted) return
          if (page.timelineRevision !== revision || !page.messages.length) break
          for (const message of page.messages) recoveredFeedback.set(message.id, message)
          before = page.messages[0].sequence
        }
      }
      setTimeline(previous => {
        const gap = invalidated || (first !== undefined && previous.messages.length > 0 && first > previous.messages.at(-1)!.sequence
          && value.hasOlder && value.messages.length === 500)
        const older = first !== undefined && !gap
          ? previous.messages.filter(item => item.sequence < first).map(message => mergeMessageFeedback(message, recoveredFeedback.get(message.id)))
          : []
        const previousByID = new Map(previous.messages.map(message => [message.id, message]))
        const messages = value.messages.map(message => mergeMessageFeedback(
          mergeMessageFeedback(message, previousByID.get(message.id)), previous.feedbackUpdates.get(message.id)))
        const freshTurns = new Set(value.turns.map(turn => turn.id))
        const olderTurnIDs = new Set(older.map(message => message.turnId))
        const olderTurns = previous.turns.filter(turn => olderTurnIDs.has(turn.id) && !freshTurns.has(turn.id))
        const oldEvents = previous.events.filter(event => olderTurnIDs.has(event.turnId) && !freshTurns.has(event.turnId) && !isDraftEvent(event))
        const oldOperations = first !== undefined && !gap
          ? previous.contextOperations.filter(operation => operation.state !== 'running' && operation.afterMessageSequence < first)
          : []
        const liveTurns = new Set<string>()
        if (live && smooth) {
          const known = new Set(previous.turns.map(turn => turn.id))
          for (const turn of value.turns) {
            if (!known.has(turn.id) || previous.liveTurns.has(turn.id)) liveTurns.add(turn.id)
          }
        }
        const liveMessages = new Set<string>()
        if (live && resident && !gap) {
          const known = new Set(previous.messages.map(message => message.id))
          for (const message of value.messages) {
            if (message.role === 'assistant' && (!known.has(message.id) || previous.liveMessages.has(message.id))) liveMessages.add(message.id)
          }
        }
        return {messages: [...older, ...messages], turns: [...value.turns, ...olderTurns], feedbackUpdates: previous.feedbackUpdates,
          events: mergeEvents(oldEvents, value.process), hasOlder: didPage.current && !gap ? previous.hasOlder : value.hasOlder,
          pendingQuestions: 'pendingQuestions' in value ? value.pendingQuestions : [],
          contextOperations: mergeContextOperations(oldOperations, value.contextOperations),
          queue:previous.queue && value.queue && previous.queue.version > value.queue.version ? previous.queue : value.queue, planMode: value.planMode,
          playbackEpoch: previous.playbackEpoch + (live && !invalidated ? 0 : 1), connectionEpoch: previous.connectionEpoch + (newSubscription ? 1 : 0),
          liveTurns, liveMessages, timelineRevision: revision,
          branchAfterMessageSequence: 'branchAfterMessageSequence' in value ? value.branchAfterMessageSequence : undefined,
          retryTurnId: 'retryTurnId' in value ? value.retryTurnId : '', retryMessageId: 'retryMessageId' in value ? value.retryMessageId : '',
          turnFiles: 'turnFiles' in value ? mergeTurnFiles(gap ? [] : previous.turnFiles, value.turnFiles) : []}
      })
      snapshotCursor = value.cursor
      if (!subscribed || resident || cursorExpired || invalidated) cursor = snapshotCursor
    }
    async function watch() {
      let cursorExpired = false
      while (!signal.aborted) {
        let watching = false
        try {
          faceEvents.current()
          await snapshot(cursorExpired, true, cursorExpired)
          if (signal.aborted) return
          subscribed = true
          cursorExpired = false
          setOnline(true)
          watching = true
          let lastFaceSequence = snapshotCursor
          for await (const event of subscribe(id, cursor, signal)) {
            if (signal.aborted) continue
            if (event.kind === 'face.expression') {
              if (event.sequence <= lastFaceSequence) continue
              lastFaceSequence = event.sequence
              if (event.sequence > cursor) cursor = event.sequence
              faceEvents.current(event)
              continue
            }
            if (event.sequence <= cursor) continue
            cursor = event.sequence
            if (resident && event.kind === 'message.reaction') {
              const update: Omit<ClaraReactionState, 'version'> = JSON.parse(event.text)
              mergeReactions([{...update, version: event.sequence}])
              continue
            }
            // Timeline snapshots cover the newest page, so feedback for older messages still needs to be replayed.
            if (event.kind === 'feedback') {
              const {id, feedback, disliked}: {id: string; feedback?: MessageFeedback; disliked?: boolean} = JSON.parse(event.text)
              setFeedback(id, {
                feedback: feedback ?? (disliked ? MessageFeedback.NEGATIVE : MessageFeedback.UNSPECIFIED), feedbackRevision: event.sequence,
              })
              continue
            }
            if (event.kind === 'goal.changed') {
              setGoalChanges(value => value + 1)
              continue
            }
            if (event.sequence <= snapshotCursor) continue
            if (smooth && event.kind === 'text.delta') {
              queued.push(event)
              flushTimer ??= window.setTimeout(flush, 33)
              continue
            }
            flush()
            if (['state', 'message', 'mode', 'queue', 'context.operation', 'conversation.title', 'timeline.regenerated'].includes(event.kind)) await snapshot(true)
            else {
              if (event.kind === 'lock') {
                if (!resident) await snapshot(true)
                continue
              }
              setTimeline(previous => {
                const clearsDraft = (event.kind === 'step' && event.text !== 'final') ||
                  event.kind === 'progress' || event.kind === 'resume' || event.kind === 'model.start'
                const clearsPreview = ['reasoning.preview', 'reasoning.summary', 'reasoning.text', 'model.start', 'model.end', 'resume'].includes(event.kind)
                const events = clearsDraft || clearsPreview ? previous.events.filter(item => item.turnId !== event.turnId ||
                  !((clearsDraft && item.kind === 'text.delta') || (clearsPreview && item.kind === 'reasoning.preview'))) : previous.events
                return {...previous, events: [...events, event], pendingQuestions: updatePendingQuestions(previous.pendingQuestions, event)}
              })
            }
          }
          if (!signal.aborted) setOnline(false)
        } catch (reason) {
          if (signal.aborted) return
          const code = ConnectError.from(reason).code
          if (watching && smooth && code === Code.FailedPrecondition) {
            flush()
            cursorExpired = true
            continue
          }
          setOnline(false)
          if (code === Code.NotFound) {
            setMissing(true)
            return
          }
          if (code === Code.Unauthenticated || code === Code.PermissionDenied) return
        } finally {
          if (!signal.aborted) faceEvents.current()
        }
        flush()
        await retryAfter(signal, 600)
      }
    }
    void watch()
    return () => {
      controller.abort()
      loading.current?.abort()
      window.clearTimeout(flushTimer)
    }
  }, [id, smooth, resident, subscribe])

  async function loadOlder(beforeUpdate: () => void) {
    const before = timeline.messages[0]?.sequence
    if (!before || loading.current) return
    const controller = new AbortController()
    loading.current = controller
    setPaging(true)
    try {
      const value = await (resident ? api.getClaraTimeline : api.getTimeline)({id, before}, {signal: controller.signal})
      if (controller.signal.aborted || ('timelineRevision' in value && value.timelineRevision !== timelineRevision.current)) return
      if ('reactions' in value) mergeReactions(value.reactions)
      beforeUpdate()
      didPage.current = true
      const oldest = value.messages[0]?.sequence
      if (oldest !== undefined && (oldestPagedSequence.current === undefined || oldest < oldestPagedSequence.current)) {
        oldestPagedSequence.current = oldest
      }
      setTimeline(previous => {
        const first = previous.messages[0]?.sequence ?? before
        const currentTurns = new Set(previous.turns.map(turn => turn.id))
        const older = value.messages.filter(item => item.sequence < first)
          .map(message => mergeMessageFeedback(message, previous.feedbackUpdates.get(message.id)))
        return {...previous, messages: [...older, ...previous.messages],
          turns: [...previous.turns, ...value.turns.filter(turn => !currentTurns.has(turn.id))],
          events: mergeEvents(value.process.filter(event => !isDraftEvent(event)), previous.events),
          contextOperations: mergeContextOperations(value.contextOperations, previous.contextOperations), hasOlder: value.hasOlder,
          turnFiles: 'turnFiles' in value ? mergeTurnFiles(value.turnFiles, previous.turnFiles) : []}
      })
    } catch (reason) {
      if (!controller.signal.aborted) throw reason
    } finally {
      loading.current = undefined
      setPaging(false)
    }
  }
  const setQueue = (queue: MessageQueue) => setTimeline(previous => ({...previous,queue: !previous.queue || queue.version >= previous.queue.version ? queue : previous.queue}))
  return {...timeline, online, missing, goalChanges, paging, loadOlder, setFeedback, setQueue, reactions, mergeReactions}
}

type ContextAction = 'compress' | 'fold'
type ContextRow = Pick<ContextOperation, 'id' | 'action' | 'state' | 'afterMessageSequence' | 'startedAt' | 'finishedAt'>
type ContextRequest = {
  optimistic: ContextRow
  matches: (operation: ContextOperation) => boolean
  observed: boolean
  started: Promise<ContextOperation | undefined>
  resolve: (operation?: ContextOperation) => void
}

function Chat({ conversation, branchSource, onTitle, goHome, openConversation, openChatSearch, catalog, choice, changeModel, savingModel, refreshCatalog, report, project, activity, pageActive, visible, markRead, faceSlot, subscribeTimeline, onMissing, dock = false, knowledgeContext, knowledgePending, onActivity, onKnowledgeChange }: {
  conversation: Conversation; goHome: () => void; openConversation: (id:string, opening?: Conversation) => void; catalog?:ListModelsResponse; refreshCatalog:()=>void; report: ErrorHandler
  openChatSearch: () => void
  choice:ModelChoice; changeModel:(choice:ModelChoice)=>Promise<void>; savingModel:boolean; project?:SidebarGroup; branchSource?:Conversation
  activity?:ConversationActivity; pageActive:boolean; visible:boolean; markRead:(id:string,sequence:bigint)=>() => void
  onTitle: (id: string, value: TimelineTitle) => void
  onMissing: () => void
  subscribeTimeline: TimelineSubscriber
  faceSlot: HTMLSpanElement | null
  dock?: boolean; knowledgeContext?: KnowledgeChatReference; knowledgePending?: boolean; onActivity?: () => void; onKnowledgeChange?: () => void
}) {
  const {reducedMotion} = usePreferences()
  const [inputActive, setInputActive] = useState(false)
  const face = useFaceFeedback(visible)
  const {messages: timelineMessages, turns, events, pendingQuestions, contextOperations, online, missing, goalChanges, hasOlder, paging, loadOlder, queue, setQueue, planMode: timelineMode,
    setFeedback, liveTurns, liveMessages, playbackEpoch, connectionEpoch, retryTurnId, retryMessageId, timelineRevision, turnFiles, reactions, mergeReactions,
    branchAfterMessageSequence = conversation.branchAfterMessageSequence} =
    useTimeline(conversation.id, !conversation.clara, conversation.clara, subscribeTimeline, onTitle, face.receive)
  useFaceCompletion(turns, connectionEpoch, visible && online, face.complete)
  const messages = useMemo(() => conversation.clara
    ? timelineMessages.filter(message => message.role !== 'callback' && !message.callback)
    : timelineMessages, [conversation.clara, timelineMessages])
  const completedTurns = useRef<Set<string> | undefined>(undefined)
  useEffect(() => {
    const completed = turns.filter(turn => !isActiveTurn(turn))
    if (completedTurns.current && completed.some(turn => !completedTurns.current!.has(turn.id))) onKnowledgeChange?.()
    completedTurns.current ??= new Set()
    for (const turn of completed) completedTurns.current.add(turn.id)
  }, [turns, onKnowledgeChange])
  const { receipts, startSend } = useClaraReceipts(conversation.clara && visible && online, connectionEpoch, messages, turns, queue)
  const turnGroups = useMemo(() => {
    if (conversation.clara) return undefined
    const knownGroups = new Map<string, string>()
    for (const group of turnFiles) {
      for (const id of group.messageIds) knownGroups.set(id, group.groupId)
    }
    return buildAgentTurnGroups(messages, branchAfterMessageSequence, knownGroups)
  }, [conversation.clara, branchAfterMessageSequence, messages, turnFiles])
  const turnNavigation = turnGroups && turnGroups.entries.length > 3 ? turnGroups.entries : undefined
  const [turnTarget, setTurnTarget] = useState<string>()
  const turnTargetTimer = useRef<number>(undefined)
  useEffect(() => () => window.clearTimeout(turnTargetTimer.current), [])
  const [panel, setPanel] = useState(false)
  const [startAtTop] = useState(conversation.temporary)
  const panelRef = useRef<HTMLElement>(null)
  const [contactPlatform, setContactPlatform] = useState<string>()
  const [reply, setReply] = useState<ChatMessage>()
  const [reactionMenu, setReactionMenu] = useState<string>()
  const [pendingReactions, setPendingReactions] = useState<ReadonlySet<string>>(new Set())
  useEffect(() => {
    if (!visible || !online) setReactionMenu(undefined)
  }, [visible, online])
  const [menu, setMenu] = useState(false)
  const chatOptions = useRef<HTMLButtonElement>(null)
  const [confirmation, setConfirmation] = useState<ConfirmActionOptions>()
  const [contextOpen, setContextOpen] = useState(false)
  useEffect(() => {
    if (!pageActive) {
      setConfirmation(undefined)
      setContextOpen(false)
    }
  }, [pageActive])
  const [devices, setDevices] = useState<Device[]>([])
  const [channels, setChannels] = useState<Channel[]>([])
  const [speechEnabled, setSpeechEnabled] = useState(false)
  const [rename, setRename] = useState(false)
  const [customize,setCustomize]=useState(false)
  const [goalOpen, setGoalOpen] = useState(false)
  const [goal, setGoal] = useState<Goal>()
  const [changingGoal, setChangingGoal] = useState(false)
  const goalChange = useRef(false)
  const goalInput = useRef<HTMLInputElement>(null)
  const [changingPlan, setChangingPlan] = useState(false)
  const planChange = useRef(false)
  const [branching, setBranching] = useState(false)
  const branchRequest = useRef(false)
  const [dismissedPlan, setDismissedPlan] = useState('')
  const [approving, setApproving] = useState(false)
  const [retryRevision, setRetryRevision] = useState<bigint>()
  const retryInFlight = useRef(false)
  const [locking, setLocking] = useState(false)
  const [focusRequest, setFocusRequest] = useState(0)
  const [contextRequest, setContextRequest] = useState<ContextRequest>()
  const contextRequestRef = useRef<ContextRequest>(undefined)
  const observedContextOperation = contextRequest && contextOperations.findLast(contextRequest.matches)
  const optimisticContextOperation = observedContextOperation ? undefined : contextRequest?.optimistic
  const activeContextOperation = contextOperations.findLast(operation => operation.state === 'running')
  const contextAction = (activeContextOperation ?? optimisticContextOperation)?.action
  const manualContextAction = activeContextOperation?.turnId ? undefined : contextAction
  const forceQueue = !!contextAction
  useEffect(() => {
    if (!contextRequest || !observedContextOperation) return
    contextRequest.observed = true
    contextRequest.resolve(observedContextOperation.state === 'running' ? observedContextOperation : undefined)
  }, [contextRequest, observedContextOperation])
  useEffect(() => {
    if (!missing) return
    if (conversation.temporary) report(new Error('临时聊天已结束'))
    onMissing()
  }, [conversation.temporary, missing, onMissing, report])
  const unreadReply = visible && activity && activity.latestReplySequence > activity.readSequence &&
    messages.some(message => message.sequence === activity.latestReplySequence) ? activity.latestReplySequence : 0n
  useEffect(() => {
    if (unreadReply) return markRead(conversation.id, unreadReply)
  }, [conversation.id, markRead, unreadReply])
  useEffect(() => {
    if (!connectionEpoch || conversation.clara || conversation.temporary || changingGoal) return
    const controller = new AbortController()
    const {signal} = controller
    void api.getGoal({id:conversation.id}, {signal}).then(value => {
      if (!signal.aborted && !goalChange.current) setGoal(value.goal)
    }).catch(() => {})
    return () => controller.abort()
  }, [conversation.id, conversation.clara, conversation.temporary, connectionEpoch, goalChanges, changingGoal])
  const running = turns.find(isActiveTurn)
  const claraTyping = conversation.clara && online && !conversation.paused && running?.state === 'running'
  const retrying = retryRevision === timelineRevision
  const synchronousQuestion = pendingQuestions.find(event => event.kind === 'question' && event.turnId === running?.id)
  const asynchronousQuestions = useMemo(() => pendingQuestions.filter(event => event.kind === 'question.async'), [pendingQuestions])
  const pendingQuestionSequences = useMemo(() => new Set(pendingQuestions.map(event => event.sequence)), [pendingQuestions])
  const showQuestions = !conversation.clara && !conversation.archived && !conversation.locked
  const questionOpen = showQuestions && !!synchronousQuestion
  const outputs = messages.filter(message => message.role === 'attachment' || message.attachments.length > 0).slice(-4)
  const planMode = !conversation.clara && (timelineMode ?? conversation.planMode)
  const supportsBranchAndGoal = !conversation.clara && !conversation.temporary
  const canEditChat = !conversation.locked && !conversation.archived && online
  const rewriteDisabled = !canEditChat || !!running || forceQueue || !!contextRequest || !!queue?.messages.length || changingPlan || retrying
  const branchDisabled = conversation.locked || !online || !!running || forceQueue || branching
  const latest = messages.at(-1)
  const proposalTurn = latest?.proposal && turns.find(turn => turn.id === latest.turnId)
  const proposal = !conversation.archived && !conversation.locked && planMode && !running && !forceQueue && !queue?.messages.length && online
    && latest?.proposal && proposalTurn && proposalTurn.mode === TurnMode.PLAN && proposalTurn.state === 'completed'
    && dismissedPlan !== latest.id && !sessionStorage.getItem('clara.plan.dismissed.' + latest.id) ? latest : undefined

  const {scroll,pageAnchor,followReveal,jumpToLatest,jumpToMessage,onScroll,awayFromLatest}=useChatScroll(conversation.clara,forceQueue,[messages,events,turns,contextOperations,optimisticContextOperation,proposal?.id,receipts,claraTyping])
  const observedRevision = useRef(timelineRevision)
  useLayoutEffect(() => {
    if (observedRevision.current === timelineRevision) return
    observedRevision.current = timelineRevision
    pageAnchor.current = null
    setReply(undefined)
    setTurnTarget(undefined)
    jumpToLatest()
  }, [timelineRevision])

  function jumpToTurn(entry: AgentTurnGroup) {
    if (!jumpToMessage(entry.targetMessageId)) return
    window.clearTimeout(turnTargetTimer.current)
    setTurnTarget(entry.inputMessageId)
    if (entry.inputMessageId) turnTargetTimer.current = window.setTimeout(() => setTurnTarget(undefined), 1500)
  }
  useEffect(() => {
    if (panel) {
      void api.listDevices({}).then(value => setDevices(value.devices)).catch(report)
      void api.listChannels({}).then(value => setChannels(value.channels)).catch(report)
    }
  }, [panel])

  useEffect(() => {
    if (!panel) return
    function outside(event: PointerEvent) {
      const target = event.target as Element
      if (!panelRef.current?.contains(target) && !target.closest('.floating-actions, dialog')) setPanel(false)
    }
    function escape(event: KeyboardEvent) {
      if (event.key === 'Escape' && !document.querySelector('dialog[open]')) {
        setPanel(false)
        document.querySelector<HTMLButtonElement>('[aria-label="Clara 详情"]')?.focus()
      }
    }
    document.addEventListener('pointerdown', outside)
    document.addEventListener('keydown', escape)
    return () => {
      document.removeEventListener('pointerdown', outside)
      document.removeEventListener('keydown', escape)
    }
  }, [panel])

  useEffect(() => {void api.getSpeech({}).then(value => setSpeechEnabled(value.voices.length > 0)).catch(() => {})}, [])

  function readOlder() {
    void loadOlder(() => {
      const node = scroll.current
      if (!node || conversation.clara) return
      const {top} = getTimelineViewport(node)
      const rows = node.querySelectorAll<HTMLElement>('[data-timeline-message]')
      const anchor = Array.from(rows).find(row => row.getBoundingClientRect().bottom > top)
      if (anchor) pageAnchor.current = {node: anchor, offset: anchor.getBoundingClientRect().top}
    }).catch(report)
  }

  async function send(text: string, paths: string[], requestId: string, options: ComposerSubmission) {
    const acknowledge = conversation.clara ? startSend() : undefined
    try {
      // Wait for the rewrite to own the conversation before submitting the queued message.
      if (contextRequestRef.current) await contextRequestRef.current.started
      const result = await (conversation.clara ? api.sendClaraMessage : api.sendMessage)({id:conversation.id, text, replyTo:reply?.id ?? '', requestId, attachmentPaths:paths, ...options, modelSelection:choice})
      if (result.status !== 'removed') acknowledge?.(result.messageId)
      onActivity?.()
      setReply(undefined)
      jumpToLatest()
    } catch (reason) {report(reason); throw reason}
  }

  async function rewriteContext(action: ContextAction) {
    if (rewriteDisabled || contextRequestRef.current || planChange.current) return
    const afterMessageSequence = timelineMessages.at(-1)?.sequence ?? 0n
    const lastOperationSequence = contextOperations.reduce((latest, operation) => operation.sequence > latest ? operation.sequence : latest, 0n)
    let resolve!: ContextRequest['resolve']
    const started = new Promise<ContextOperation | undefined>(done => { resolve = done })
    const request: ContextRequest = {
      optimistic: {id:'pending-context', action, state:'running', afterMessageSequence, startedAt:BigInt(Date.now()), finishedAt:0n},
      matches: operation => operation.action === action && !operation.turnId &&
        operation.sequence > lastOperationSequence && operation.afterMessageSequence >= afterMessageSequence,
      observed: false, started, resolve,
    }
    contextRequestRef.current = request
    setContextRequest(request)
    setMenu(false)
    jumpToLatest()
    const id = conversation.id
    try {
      if (conversation.clara) await api.rewriteClaraContext({id, action})
      else if (action === 'compress') await api.compressConversation({id})
      else await api.foldConversation({id})
    } catch (reason) {
      if (!request.observed) {
        const snapshot = await (conversation.clara ? api.getClaraTimeline : api.getTimeline)({id}).catch(() => undefined)
        if (!snapshot?.contextOperations.some(request.matches)) report(reason)
      }
    } finally {
      request.resolve()
      contextRequestRef.current = undefined
      setContextRequest(undefined)
    }
  }

  async function togglePlanMode() {
    if (conversation.clara || rewriteDisabled || contextRequestRef.current || planChange.current) return
    const enabled = !planMode
    planChange.current = true
    setChangingPlan(true)
    setMenu(false)
    try {
      await api.setPlanMode({id: conversation.id, enabled})
    } catch (reason) {report(reason)}
    finally {planChange.current = false;setChangingPlan(false)}
  }

  function openGoal() {
    if (!supportsBranchAndGoal || !canEditChat) return
    setMenu(false)
    setGoalOpen(true)
  }

  async function changeGoal(action: 'start' | 'pause' | 'resume' | 'stop', objective = '', turnBudget = 0n) {
    if (!supportsBranchAndGoal || !canEditChat || goalChange.current) return
    goalChange.current = true
    setChangingGoal(true)
    try {
      const result = await api.setGoal({id: conversation.id, action, objective, turnBudget})
      setGoal(result.goal)
      if (action === 'start') setGoalOpen(false)
    } catch (reason) {report(reason)}
    finally {
      goalChange.current = false
      setChangingGoal(false)
    }
  }

  async function stopChat() {
    const stop = conversation.clara ? api.stopClaraRun : api.stopTurn
    const id = conversation.id
    if (manualContextAction) {
      const operation = activeContextOperation ?? await contextRequest?.started
      if (operation) await stop({id, contextOperationId:operation.id})
    } else {
      const turnId = activeContextOperation?.turnId || running?.id
      if (turnId) await stop({id, turnId})
    }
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
    } catch (reason) {report(reason)} finally {setApproving(false)}
  }

  async function regenerate(target: RegenerateReplyRequest['target']) {
    if (retryInFlight.current || retrying || savingModel || !online) return
    retryInFlight.current = true
    setRetryRevision(timelineRevision)
    try {
      await api.regenerateReply({id: conversation.id, target, modelSelection: choice})
    } catch (reason) {
      setRetryRevision(undefined)
      report(reason)
    } finally {
      retryInFlight.current = false
    }
  }

  async function branch(messageId?: string) {
    if (!supportsBranchAndGoal || branchDisabled || branchRequest.current) return
    branchRequest.current = true
    setBranching(true)
    setMenu(false)
    try {
      const value = await api.branchConversation({id: conversation.id, messageId})
      if (value.conversation) openConversation(value.conversation.id, value.conversation)
    } catch (reason) {report(reason)}
    finally {branchRequest.current = false;setBranching(false)}
  }

  async function archive() {
    try { await api.updateConversation({id:conversation.id, archived:!conversation.archived}); setMenu(false) } catch (reason) {report(reason)}
  }

  function requestConfirmation(action: ConfirmActionOptions, trigger: HTMLElement | null) {
    trigger?.focus({preventScroll: true})
    setConfirmation(action)
  }

  function confirmFromMenu(action: ConfirmActionOptions) {
    setMenu(false)
    requestConfirmation(action, chatOptions.current)
  }

  function retryDelivery(turnId: string, trigger: HTMLButtonElement, messageId?: string) {
    requestConfirmation({
      title: messageId ? '重新发送渠道消息' : '重新发送渠道回复',
      description: messageId ? '请先核对渠道是否收到这条消息，确认未收到后再重新发送。' : '请先核对渠道是否收到这条回复，确认未收到后再重新发送。',
      label: '重新发送',
      run: async () => { await api.retryChannelDelivery({id: conversation.id, turnId, messageId}) },
    }, trigger)
  }

  async function remove() {
    await api.deleteConversation({id: conversation.id})
    goHome()
  }

  async function toggleLock() {
    if (locking) return
    setLocking(true)
    try {
      await api.setConversationLocked({id:conversation.id, locked:!conversation.locked})
      setMenu(false)
    } catch (reason) {
      report(reason)
    } finally {
      setLocking(false)
    }
  }

  async function attach(file: File) {
    return uploadAttachment(file, conversation.groupId).catch(reason => {report(reason);throw reason})
  }

  async function selectReaction(messageId: string, emoji: string) {
    if (!online || conversation.locked || pendingReactions.has(messageId)) return
    setPendingReactions(previous => new Set(previous).add(messageId))
    try {
      const result = await api.setClaraMessageReaction({id: conversation.id, messageId, emoji})
      if (result.state) {
        mergeReactions([result.state])
        if (result.state.userEmoji) rememberClaraReaction(conversation.id, result.state.userEmoji)
      }
    } catch (reason) {
      report(reason)
    } finally {
      setPendingReactions(previous => {
        const pending = new Set(previous)
        pending.delete(messageId)
        return pending
      })
    }
  }

  const processes = new Map<string, Event[]>()
  for (const event of events) {
    const group = processes.get(event.turnId) ?? []
    group.push(event)
    processes.set(event.turnId, group)
  }

  const progressEvent = running && processes.get(running.id)?.findLast(event => ['tool','step','resume','task','plan'].includes(event.kind))
  const toolStatus: Record<string,string> = {
    message_send:'正在写消息', channel_list:'查看渠道', message_search:'翻找记录',
    compress_context:'整理记忆', fold_context:'整理记忆', exec_command:'执行任务',
    read:'查阅资料', list:'查看文件', grep:'查找资料', glob:'查找文件',
  }
  const residentStatus = !online ? '重新连接中' : conversation.paused ? '已暂停' : forceQueue ? '整理记忆' : running?.state==='queued' ? '等待开始' : running
    ? progressEvent?.kind==='tool' ? toolStatus[progressEvent.text] ?? '忙着做事' : progressEvent?.kind==='task' ? '协作中' : progressEvent?.kind==='plan' ? '梳理计划' : '正在思考'
    : ''
  const faceState = conversationFaceState({online, paused: conversation.paused, organizing: forceQueue, running, turns, events, queued: !!queue?.messages.length, awaitingPlan: !!proposal, awaitingQuestion: questionOpen})
  const faceStatus = faceStatusLabels[faceState]
  const latestResidentResult = conversation.clara ? turns.find(turn => !isActiveTurn(turn)) : undefined

  function process(turn: Turn, final?: ChatMessage, renderFinal?: (draft?: string, reveals?: ReplyReveal[]) => React.ReactNode) {
    const group = processes.get(turn.id) ?? []
    const latestDelivery = group.findLast(item => item.kind === 'channel.interrupted' || item.kind === 'channel.retry')
    const delivery = !conversation.clara && latestDelivery?.kind === 'channel.interrupted' ? latestDelivery : undefined
    const error = !conversation.clara || turn.id === latestResidentResult?.id || turn.requiresConfirmation ? turn.error : ''
    const notices = <>
      {error && <p className="error">{error}</p>}
      {turn.requiresConfirmation && <button className="chip" disabled={conversation.locked} onClick={event => requestConfirmation({
        title: '核对上一次操作',
        description: '请确认已核对上一次操作的结果。确认后可以发送新消息继续。',
        label: '允许继续',
        run: async () => { await api.confirmInterruptedTurn({id: conversation.id, turnId: turn.id}) },
      }, event.currentTarget)}>已核对，允许继续</button>}
      {delivery && <div><p className="error">{delivery.text}</p><button className="chip" disabled={conversation.locked}
        onClick={event => retryDelivery(turn.id, event.currentTarget)}>重新发送渠道回复</button></div>}
    </>
    if (!conversation.clara) {
      const files = filesByGroup.get(turn.id)
      const retryDisabled = retrying || !online || savingModel
      const regenerateTurn = () => void regenerate({case: 'turnId', value: turn.id})
      const retry = turn.id === retryTurnId && (turn.state === 'stopped' || turn.state === 'failed')
        ? regenerateTurn : undefined
      const fileMessage = !final && turn.id === retryTurnId && turn.state === 'completed'
        ? [...(fileMessagesByGroup.get(turn.id)?.values() ?? [])].find(isTurnFileMessage) : undefined
      return <React.Fragment key={turn.id}><TurnProcess turn={turn} events={group} finalText={final?.text} structured={!!final?.proposal}
        renderFinal={renderFinal} conversation={conversation.id} notices={notices} report={report}
        epoch={playbackEpoch} animateInitial={liveTurns.has(turn.id)} onReveal={followReveal}
        contextOperationRunning={activeContextOperation?.turnId === turn.id} pendingQuestions={pendingQuestionSequences}
        files={files} retry={retry} retrying={retryDisabled} />
        {!final && !!files?.length && renderTurnFiles(turn.id, files, fileMessage && <MessageActions message={fileMessage} report={report}
          speaking={false} regenerate={regenerateTurn} retrying={retryDisabled} />)}
      </React.Fragment>
    }
    if (!error && !turn.requiresConfirmation) return null
    return <div className="resident-notice" key={turn.id}>{notices}</div>
  }

  async function control(action:ClaraAction) {
    await api.controlClara({id: conversation.id, action})
    setMenu(false)
  }

  const byTurn = new Map(turns.map(turn => [turn.id, turn]))
  const byMessage = new Map(messages.map(message => [message.id, message]))
  const finalMessages = new Map<string, string>()
  const lastMessages = new Map<string, string>()
  const navigationTargets = new Map(turnGroups?.entries.map(entry => [entry.id, entry.targetMessageId]))
  const groupHosts = new Map<string, ChatMessage>()
  const fileMessagesByGroup = new Map<string, Map<string, ChatMessage>>()
  function addFileMessages(groupId: string, items: ChatMessage[]) {
    const group = fileMessagesByGroup.get(groupId) ?? new Map<string, ChatMessage>()
    for (const item of items) group.set(item.id, item)
    fileMessagesByGroup.set(groupId, group)
  }
  for (const message of messages) {
    const groupId = turnGroups?.byMessage.get(message.id)
    if (groupId) {
      if (message.role === 'attachment' || (message.role === 'assistant' && message.attachments.length)) addFileMessages(groupId, [message])
      if (message.role === 'assistant' || groupHosts.get(groupId)?.role !== 'assistant') groupHosts.set(groupId, message)
    }
    if (!message.turnId) continue
    lastMessages.set(message.turnId, message.id)
    if (message.role === 'assistant' && !finalMessages.has(message.turnId)) finalMessages.set(message.turnId, message.id)
  }
  for (const group of turnFiles) if (groupHosts.has(group.groupId)) addFileMessages(group.groupId, group.messages)
  const filesByGroup = new Map<string, TurnFile[]>()
  for (const [groupId, members] of fileMessagesByGroup) {
    const ordered = [...members.values()].sort((a, b) => a.sequence < b.sequence ? -1 : a.sequence > b.sequence ? 1 : 0)
    filesByGroup.set(groupId, collectTurnFiles(ordered))
  }
  function renderTurnFiles(groupId: string, files: TurnFile[], actions?: React.ReactNode) {
    const targetId = navigationTargets.get(groupId)
    const target = targetId ? byMessage.get(targetId) : undefined
    const anchor = target && isTurnFileMessage(target) ? target.id : undefined
    return <div className="ordinary-message message theirs" key={'files:' + groupId}>
      <TurnFiles files={files} report={report} messageId={anchor} groupId={groupId} turnTarget={!!anchor && turnTarget === anchor} />
      {actions}
    </div>
  }
  let previousDate: Date | undefined
  function timelineDate(id: string, timestamp: bigint) {
    const created = new Date(Number(timestamp))
    const groupDate = !previousDate || previousDate.toDateString() !== created.toDateString() ||
      (conversation.clara && +created - +previousDate > 30*60_000)
    previousDate = created
    if (!groupDate) return null
    return <time className="time" key={'date:' + id} dateTime={created.toISOString()}>
      {!conversation.clara && created.toDateString() === new Date().toDateString()
        ? '今天 ' + created.toLocaleTimeString('zh-CN', {hour: '2-digit', minute: '2-digit'})
        : new Intl.DateTimeFormat('zh-CN', {month:'long', day:'numeric', hour:'2-digit', minute:'2-digit'}).format(created)}
    </time>
  }
  const contextRows: ContextRow[] = optimisticContextOperation ? [...contextOperations, optimisticContextOperation] : contextOperations
  const branchSequence = branchAfterMessageSequence
  const firstSequence = messages[0]?.sequence
  let showBranchOrigin = !!conversation.branchSourceId && (hasOlder
    ? firstSequence !== undefined && firstSequence <= branchSequence
    : firstSequence !== undefined || branchSequence === 0n)
  let nextContextRow = 0
  function timelineMarkersBefore(messageSequence?: bigint) {
    const rows: React.ReactNode[] = []
    if (showBranchOrigin && (messageSequence === undefined || messageSequence > branchSequence)) {
      rows.push(<div className="branch-origin" key="branch-origin">
        <span className="branch-origin-label">
          <GitBranch aria-hidden="true" />
          <span>接续自 {branchSource ? <a href={conversationHash(branchSource.id)} onClick={event => {
            if (event.button !== 0 || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return
            event.preventDefault()
            openConversation(branchSource.id)
          }}>{branchSource.title}</a> : conversation.branchSourceTitle}</span>
        </span>
      </div>)
      showBranchOrigin = false
    }
    while (nextContextRow < contextRows.length) {
      const operation = contextRows[nextContextRow]
      if (messageSequence !== undefined && operation.afterMessageSequence >= messageSequence) break
      rows.push(<ContextOperationStatus key={'context:' + operation.id} operation={operation} />)
      nextContextRow++
    }
    if (rows.length) previousDate = undefined
    return rows
  }
  const timelineRows = messages.flatMap((message, i) => {
    const turn = byTurn.get(message.turnId)
    const final = turn && finalMessages.get(turn.id) === message.id
    const endOfUnfinished = turn && !conversation.clara && !finalMessages.has(turn.id) && lastMessages.get(turn.id) === message.id && (!isActiveTurn(turn) || i === messages.length - 1)
    const groupId = turnGroups?.byMessage.get(message.id)
    const files = groupId ? filesByGroup.get(groupId) : undefined
    const hostsFiles = !!groupId && groupHosts.get(groupId)?.id === message.id && !!files?.length
    const fileOnly = !conversation.clara && isTurnFileMessage(message)
    const retry = message.role === 'assistant' && (message.id === retryMessageId || (final && turn.id === retryTurnId && turn.state === 'completed'))
      ? () => void regenerate(message.id === retryMessageId ? {case: 'messageId', value: message.id} : {case: 'turnId', value: message.turnId})
      : undefined
    const rows = timelineMarkersBefore(message.sequence)
    if (!fileOnly || hostsFiles) rows.push(timelineDate(message.id, message.createdAt))
    const reaction = conversation.clara && message.channelId === 'web' && (message.role === 'user' || message.role === 'assistant') ? {
      userEmoji: reactions.get(message.id)?.userEmoji, claraEmoji: reactions.get(message.id)?.claraEmoji,
      recentKey: conversation.id,
      onSelect: (emoji: string) => void selectReaction(message.id, emoji),
      disabled: !online || conversation.locked || pendingReactions.has(message.id),
      open: reactionMenu === message.id,
      onOpenChange: (open: boolean) => setReactionMenu(current => open ? message.id : current === message.id ? undefined : current),
    } : undefined
    const receipt = receipts.get(message.id)
    const renderMessage = (draft?: string, reveals?: ReplyReveal[]) => <Message key={message.id} message={message} draft={draft} retryDelivery={retryDelivery}
      receipt={receipt?.queued ? undefined : receipt?.text}
      reaction={reaction}
      timelineTurn={groupId} turnTarget={turnTarget === message.id} turnFiles={files} showFiles={hostsFiles && message.role === 'assistant'}
      reveals={reveals} live={liveMessages.has(message.id)} quote={byMessage.get(message.replyTo)} onReply={conversation.locked ? undefined : () => {
      setReply(message)
      if (proposal) dismissProposal(proposal)
      if (!conversation.clara) setFocusRequest(value => value + 1)
    }} report={report} speechEnabled={speechEnabled} ordinary={!conversation.clara ? {
      branch: supportsBranchAndGoal && !branchDisabled && message.role === 'assistant' ? () => void branch(message.id) : undefined,
      regenerate: retry, retrying: retrying || !online || savingModel,
      feedback: conversation.locked || conversation.temporary || message.role !== 'assistant' || draft !== undefined ? undefined : async feedback => {
        const result = await api.setMessageFeedback({id: conversation.id, messageId: message.id, feedback})
        setFeedback(message.id, result)
      },
    } : undefined} />
    if (final && !conversation.clara) rows.push(process(turn, message, renderMessage))
    else if (!fileOnly) rows.push(renderMessage())
    if (endOfUnfinished) rows.push(process(turn))
    if (hostsFiles && !turn && message.role !== 'assistant' && files) rows.push(renderTurnFiles(groupId, files))
    return rows
  })
  timelineRows.push(...timelineMarkersBefore())
  const plan: ComposerPlanMode | undefined = conversation.clara ? undefined : {
    enabled: planMode, toggle: () => void togglePlanMode(), disabled: rewriteDisabled,
  }
  function openContext() {
    setMenu(false)
    setContextOpen(true)
  }
  const inspectContext: ComposerCommand = {
    id: 'inspect-context', name: '查看上下文', description: '查看下一轮上下文与最近一轮用量', icon: ListTree, aliases: ['/context'], run: openContext,
  }
  const contextCommands: ComposerCommand[] = [
    {id: 'compact', name: '压缩上下文', description: '生成摘要以腾出上下文空间', icon: Minimize2, aliases: ['/compact'],
      disabled: rewriteDisabled, run: () => void rewriteContext('compress')},
    {id: 'fold', name: '折叠上下文', description: '折叠较早的内容以腾出上下文空间', icon: StackIcon, aliases: ['/fold'],
      disabled: rewriteDisabled, run: () => void rewriteContext('fold')},
  ]
  const branchCommand: ComposerCommand[] = supportsBranchAndGoal ? [
    {id: 'fork', name: '创建分支', description: '从当前聊天创建一个分支', icon: GitBranch, aliases: ['/fork'],
      disabled: branchDisabled, run: () => void branch()},
  ] : []
  const goalCommand: ComposerCommand[] = supportsBranchAndGoal ? [
    {id: 'goal', name: '持续目标', description: '设置或管理持续目标', icon: Target, aliases: ['/goal'], disabled: !canEditChat, run: openGoal},
  ] : []
  const optionsCommands = [...branchCommand, ...contextCommands, ...(plan ? [planModeCommand(plan)] : []), ...goalCommand]
  const commands: ComposerCommand[] = [...branchCommand, inspectContext, ...contextCommands, ...goalCommand,
    {id: 'new-chat', name: '新建聊天', description: '打开新聊天的输入框', icon: MessageSquarePlus, aliases: ['/new'], run: goHome},
  ]
  if (supportsBranchAndGoal && goal?.state === 'active') commands.push({
    id: 'pause-goal', name: '暂停目标', description: '暂停当前持续目标', icon: PauseIcon, aliases: ['/pause'],
    disabled: !canEditChat || changingGoal, run: () => void changeGoal('pause'),
  })
  if (supportsBranchAndGoal && (goal?.state === 'paused' || goal?.state === 'blocked')) commands.push({
    id: 'continue-goal', name: '继续目标', description: '继续当前持续目标', icon: Play, aliases: ['/continue'],
    disabled: !canEditChat || changingGoal, run: () => void changeGoal('resume'),
  })

  return <div className={'chat-layout ' + (conversation.clara ? 'clara-chat' : 'ordinary-chat') + (panel ? ' with-panel':'')}
    data-color={conversation.color} data-start-at-top={startAtTop || undefined}>
    {!conversation.clara && faceSlot && createPortal(<ClaraFace state={faceState} expression={face.reaction}
      interactive visible={visible} reducedMotion={reducedMotion} inputActive={inputActive} label={conversation.title + ' 的头像'} statusLabel={faceStatus} />, faceSlot)}
    {!conversation.temporary && <div className="floating-actions">
      {conversation.clara && <IconButton label="Clara 详情" aria-expanded={panel} aria-controls="clara-details" onClick={() => {setPanel(!panel);setMenu(false)}}><SettingsSliderIcon /></IconButton>}
      <div className="menu-anchor chat-options">
        <IconButton ref={chatOptions} label="聊天选项" onClick={() => setMenu(!menu)}><DotsIcon /></IconButton>
        {menu && <div className="popup">
          <button className="nav-row" disabled={conversation.locked} onClick={() => {setMenu(false);if(conversation.clara)setCustomize(true);else setRename(true)}}><ComposeIcon />重命名</button>
          {!conversation.clara && <button className="nav-row" disabled={locking || !!running || forceQueue} onClick={() => void toggleLock()}>
            {conversation.locked ? <LockOpen /> : <Lock />}{conversation.locked ? '解锁聊天' : '锁定聊天'}
          </button>}
          {conversation.clara && <>
            {conversation.paused ? <button className="nav-row" onClick={() => void control(ClaraAction.RESTART).catch(report)}><RotateCcw />重启</button> :
              <button className="nav-row" onClick={() => void control(ClaraAction.PAUSE).catch(report)}><PauseIcon />暂停</button>}
            <button className="nav-row" disabled={!!running || forceQueue || !!queue?.messages.length} onClick={() => confirmFromMenu({
              title: '重置上下文',
              description: '这会重置 Clara 的模型上下文。聊天记录仍可查看。',
              label: '重置上下文',
              danger: true,
              run: () => control(ClaraAction.RESET),
            })}><RotateCcw />重置上下文</button>
          </>}
          {!conversation.clara && <><button className="nav-row" disabled={conversation.locked} onClick={() => void archive()}><ArchiveIcon />{conversation.archived ? '恢复' : '归档'}</button>
            <button className="nav-row danger" disabled={conversation.locked} onClick={() => confirmFromMenu({...deleteConversationConfirmation, run: remove})}><TrashIcon />永久删除</button></>}
          <button type="button" className="nav-row" aria-haspopup="dialog" onClick={() => {
            chatOptions.current?.focus()
            openContext()
          }}><ListTree aria-hidden="true" />{inspectContext.name}</button>
          {optionsCommands.map(command => <button type="button" key={command.id} className="nav-row"
            disabled={command.disabled} onClick={command.run}>{command.name}</button>)}
        </div>}
      </div>
    </div>}
    <div className="chat-center">
      {conversation.clara && <div className="clara-identity">
        <ClaraAvatar size="large" path={conversation.avatarPath} color={conversation.color} name={conversation.title}
          face={{state: faceState, expression: face.reaction, interactive: true, visible, reducedMotion, inputActive, statusLabel: faceStatus}} />
        <button type="button" className="clara-caption" onClick={()=>setCustomize(true)} aria-label="定制 Clara"><h1 title={conversation.title}>{conversation.title}</h1><span className="clara-status" role="status" aria-live="polite" data-active={(!!running || forceQueue) && online && !conversation.paused}>{faceState === 'waiting' || faceState === 'error' ? faceStatus : residentStatus}</span></button>
      </div>}
      <div className="timeline-region" data-turn-navigation={turnNavigation ? '' : undefined}>
        <div className="timeline" ref={scroll} onScroll={onScroll}>
          <div className="chat-content"><div className="timeline-body">
            {hasOlder && <div className="centered"><button className="chip" disabled={paging} onClick={readOlder}>载入更早的消息</button></div>}
            {!online && <p className="subtle centered">正在重新连接…</p>}
            {conversation.clara && messages.length === 0 && <div className="clara-welcome"><p>我可以和你聊天，也可以创建、跟进和管理普通 Agent 的工作。</p><button className="chip" onClick={()=>setCustomize(true)}>定制 Clara <ChevronRight /></button></div>}
            {timelineRows}
            {[...turns].reverse().filter(turn => (conversation.clara || !finalMessages.has(turn.id)) && (conversation.clara || !lastMessages.has(turn.id) || (isActiveTurn(turn) && messages.at(-1)?.turnId !== turn.id))).map(turn => process(turn))}
            {claraTyping && <div className="clara-typing" role="status" aria-label={`${conversation.title} 正在处理`}>
              <span aria-hidden="true" /><span aria-hidden="true" /><span aria-hidden="true" />
            </div>}
          </div></div>
        </div>
        {turnNavigation && <AgentTurnNavigation entries={turnNavigation} scroll={scroll} onJump={jumpToTurn} />}
        {!conversation.clara && awayFromLatest && <IconButton className="icon jump-latest" label="返回最新消息" onClick={jumpToLatest}><ArrowDownIcon /></IconButton>}
      </div>
      <div className="chat-input">
        {conversation.paused && <span className="chat-badge">Clara 已暂停 · 新消息将排队</span>}
        {supportsBranchAndGoal && goal && <button className="chat-badge" disabled={!canEditChat} onClick={openGoal}>持续目标 · {goal.state} · {String(goal.turnsUsed)}/{String(goal.turnBudget)}</button>}
        {conversation.locked && <div className="locked-chat-input">
          <span><Lock />聊天已锁定</span>
          <button type="button" className="chip" disabled={locking} onClick={() => void toggleLock()}>解锁聊天</button>
        </div>}
        {conversation.archived && !conversation.locked && <p className="subtle centered">这段聊天已归档。</p>}
        {showQuestions && asynchronousQuestions.length > 0 && <section className="question-stack" aria-label="待回答的问题" hidden={questionOpen}>
          {asynchronousQuestions.map(event => <QuestionCard key={event.sequence.toString()} event={event} conversation={conversation.id}
            disabled={!online || savingModel} report={report} onSubmit={sent => {if (sent) jumpToLatest()}} />)}
        </section>}
        {questionOpen && synchronousQuestion && <QuestionCard key={synchronousQuestion.sequence.toString()} event={synchronousQuestion} conversation={conversation.id}
          selected={visible} disabled={!online} report={report} onSubmit={() => jumpToLatest()} />}
        {conversation.temporary && (questionOpen || conversation.locked || conversation.archived || (!!proposal && asynchronousQuestions.length === 0)) &&
          <div className="context-fallback">
            <button type="button" className="chip" aria-haspopup="dialog" onClick={openContext}>{inspectContext.name}</button>
          </div>}
        {!conversation.archived && <Composer suspended={conversation.locked} questionOpen={questionOpen} showAlongsidePlan={asynchronousQuestions.length > 0} compact={dock || conversation.clara || conversation.temporary} onSend={send} conversationId={conversation.id} queue={queue} setQueue={setQueue} catalog={catalog} choice={choice} changeModel={changeModel} refreshCatalog={refreshCatalog} report={report} busy={savingModel || retrying || changingPlan} placeholder={dock ? knowledgeContext?.pageId ? '处理此页面…' : '询问此空间…' : '发送消息'} reply={reply} clearReply={() => setReply(undefined)} focusRequest={focusRequest} project={project} timelineRevision={timelineRevision}
          plan={plan} commands={commands} openChatSearch={openChatSearch} knowledgeContext={knowledgeContext} knowledgePending={knowledgePending} docked={dock}
          onInputActivity={setInputActive} pageActive={pageActive} visible={visible}
          queueReceipt={id => {const receipt = receipts.get(id); return receipt?.queued ? receipt.text : undefined}}
          planPrompt={proposal && <PlanPrompt busy={approving||savingModel} approve={() => void approvePlan(proposal)} revise={() => dismissProposal(proposal, true)} dismiss={() => dismissProposal(proposal)} />}
          onFile={attach} forceQueue={forceQueue} stop={forceQueue || running ? stopChat : undefined}
          stopLabel={manualContextAction ? manualContextAction === 'fold' ? '停止折叠' : '停止压缩' : undefined} />}
      </div>
    </div>
    {panel && <aside ref={panelRef} id="clara-details" className="clara-panel" aria-label="Clara 资料">
      <IconButton label="关闭详情" className="icon profile-close" onClick={() => setPanel(false)}><X /></IconButton>
      <div className="clara-panel-content">
        <div className="clara-profile">
          <button className="profile-avatar" aria-label="定制 Clara" onClick={()=>setCustomize(true)}>
            <ClaraAvatar size="large" path={conversation.avatarPath} color={conversation.color} name={conversation.title} /><span><SquarePen /></span>
          </button>
          <div><strong>{conversation.title}</strong><div className="subtle">{conversation.paused?'已暂停':running?'正在工作':messages.length?'上次活跃：'+new Intl.DateTimeFormat('zh-CN',{month:'numeric',day:'numeric',hour:'2-digit',minute:'2-digit'}).format(Number(messages.at(-1)!.createdAt)):'随时可以开始聊天'}</div></div>
        </div>
        <div className="profile-channels">
          {channelPlatforms.map(({id,label,icon:Icon}) => <button key={id} onClick={()=>{setPanel(false);setContactPlatform(id)}} aria-label={'绑定 '+label}>
            <Icon /><span>{label}</span>{channels.some(channel=>channel.platform===id && channel.enabled) && <i aria-label="已连接" />}
          </button>)}
        </div>
        <div className="device-local"><span className="workspace-symbol"><FolderIcon /></span><div>{conversation.title} 的工作空间<div className="subtle">账号沙盒 · 已就绪</div></div></div>
        <section><h3>设备</h3>
          {devices.length === 0 && <p className="subtle">暂无已连接的设备</p>}
          {devices.map(device => <div key={device.alias} className="profile-device"><span data-connected={device.connected && device.enabled}><DesktopIcon /></span><div>{device.alias}<small>{deviceStatus(device)}</small></div></div>)}
        </section>
        <section><h3>近期活动</h3><p className="subtle">{running?.state==='queued'?'任务已排队':running?'任务执行中':turns.length?'最近任务已结束':'最近无活动'}</p></section>
        <section><h3>输出内容</h3>
          {!outputs.length && <p className="subtle">暂无输出文件</p>}
          {outputs.map(message => message.attachments.length ? message.attachments.map(file=><Attachment key={message.id+file.path} value={file} report={report} />) : <Message key={message.id} message={message} retryDelivery={retryDelivery} onReply={() => setReply(message)} report={report} />)}
        </section>
      </div>
    </aside>}
    {contactPlatform && <Dialog title={'随时联系 '+conversation.title} className="contact-dialog" close={()=>{setContactPlatform(undefined);setPanel(true)}}>
      <ClaraAvatar size="large" path={conversation.avatarPath} color={conversation.color} name={conversation.title} />
      <Integrations section="channels" initialPlatform={contactPlatform} onChannelsChange={setChannels} report={report} />
    </Dialog>}
    {customize && <ClaraCustomize conversation={conversation} close={()=>setCustomize(false)} report={report} />}
    {pageActive && contextOpen && <ConversationContext id={conversation.id} choice={choice} close={() => setContextOpen(false)} />}
    {pageActive && confirmation && <ConfirmAction action={confirmation} close={() => setConfirmation(undefined)} />}
    {pageActive && supportsBranchAndGoal && !conversation.locked && !conversation.archived && goalOpen && <Dialog title="持续目标" initialFocus={goalInput} close={() => setGoalOpen(false)}>
      <form className="work-form" onSubmit={event => {
        event.preventDefault()
        const data = new FormData(event.currentTarget)
        void changeGoal('start', String(data.get('objective')), BigInt(String(data.get('turns') || '5')))
      }}>
        {goal && <p>{goal.objective}<br /><small>{goal.summary || goal.state}</small></p>}
        {goal && ['active','paused','blocked'].includes(goal.state) ? <div className="inline">
          {(goal.state === 'active' ? ['pause','stop'] as const : ['resume','stop'] as const).map(action => <button type="button" className="chip" key={action}
            disabled={changingGoal || !canEditChat} onClick={() => void changeGoal(action)}>{action === 'pause' ? '暂停' : action === 'resume' ? '继续' : '停止'}</button>)}
        </div> : <><input ref={goalInput} name="objective" placeholder="目标" required maxLength={8192} /><label>最多轮次 <input name="turns" type="number" defaultValue="5" min="1" max="100" /></label><button className="primary" disabled={changingGoal || !canEditChat}>开始</button></>}
      </form>
    </Dialog>}
    {rename && !conversation.locked && <div className="modal-veil" onClick={() => setRename(false)}><form className="modal" onClick={event => event.stopPropagation()} onSubmit={event => {
      event.preventDefault()
      const title = String(new FormData(event.currentTarget).get('title'))
      void api.updateConversation({id:conversation.id,title}).then(() => setRename(false)).catch(report)
    }}><h2>重命名</h2><input name="title" defaultValue={conversation.title} autoFocus maxLength={120} required /><button className="primary">保存</button></form></div>}
  </div>
}

function Message({ message, draft, reveals, live, quote, onReply, report, speechEnabled, ordinary, timelineTurn, turnTarget, turnFiles, showFiles, reaction, receipt, retryDelivery }: {
  message: ChatMessage; draft?: string; reveals?: ReplyReveal[]; live?: boolean; quote?: ChatMessage; onReply?: () => void; report: ErrorHandler; speechEnabled?: boolean
  ordinary?: {branch?: () => void; feedback?: (value: MessageFeedback) => Promise<void>; regenerate?: () => void; retrying?: boolean}
  timelineTurn?: string; turnTarget?: boolean; turnFiles?: TurnFile[]; showFiles?: boolean; receipt?: string
  reaction?: Omit<React.ComponentProps<typeof ClaraReactionButton>, 'messageId'>
  retryDelivery: (turnId: string, trigger: HTMLButtonElement, messageId: string) => void
}) {
  const [audio, setAudio] = useState('')
  const [speaking, setSpeaking] = useState(false)
  const [feedbackBusy, setFeedbackBusy] = useState(false)
  const [fading, setFading] = useState(live ?? false)
  useEffect(() => () => {if (audio) URL.revokeObjectURL(audio)}, [audio])
  useEffect(() => {
    if (!fading) return
    const timer = window.setTimeout(() => setFading(false), 200)
    return () => window.clearTimeout(timer)
  }, [fading])
  async function speak() {
    setSpeaking(true)
    try {
      const result = await api.synthesizeSpeech({text:message.proposal?.markdown ?? message.text})
      const file = await fileRequest(result.path)
      if (!file.ok) throw new Error('无法读取合成音频')
      setAudio(URL.createObjectURL(new Blob([await file.arrayBuffer()], {type:'audio/wav'})))
    } catch (reason) {report(reason)} finally {setSpeaking(false)}
  }
  const submitFeedback = ordinary?.feedback
  const feedback: FeedbackActionProps | undefined = submitFeedback && {
    value: message.feedback,
    busy: feedbackBusy,
    select: async value => {
      if (feedbackBusy) return
      setFeedbackBusy(true)
      try {await submitFeedback(value)} catch (reason) {report(reason)} finally {setFeedbackBusy(false)}
    },
  }
  const manager = message.role === 'clara'
  const mine = message.role === 'user' || message.role === 'channel' || manager
  let attachment: {path:string;name:string;mime?:string} | undefined
  if (message.role === 'attachment') {
    try { attachment = JSON.parse(message.text) } catch { /* Fall back to text for incomplete data. */ }
  }
  const userFiles = ordinary && mine && message.attachments.length > 0
  return <article className={'message ' + (mine ? 'mine' : 'theirs') + (ordinary ? ' ordinary-message' : '') + (manager ? ' manager-message' : '')} data-timeline-message={message.id}
    data-timeline-turn={timelineTurn} data-turn-target={turnTarget ? '' : undefined}
    data-streaming-reply={draft !== undefined ? '' : undefined} data-live-message={fading ? '' : undefined}>
    {userFiles && <div className="message-files">{message.attachments.map(file => <Attachment key={file.path} value={{...file, mime: imageMime(file.name)}} report={report} />)}</div>}
    {!!message.knowledgeReferences.length && <div className="composer-attachments" aria-label="Wiki 引用">
      {message.knowledgeReferences.map(({spaceId,pageId}) => <a className="attachment-chip" href={knowledgePath({spaceId,pageId})} key={spaceId + ':' + pageId}>
        <StackIcon />{pageId ? 'Wiki 页面' : 'Wiki 空间'}
      </a>)}
    </div>}
    <div className="message-content">
    {(!userFiles || quote || message.questionQuote || message.text) && <div className="bubble">
      {message.questionQuote ? <blockquote className="question-quote">{message.questionQuote}</blockquote> :
        quote && <blockquote>{(quote.proposal?.markdown ?? quote.text).slice(0,140)}</blockquote>}
      {manager && <div className="message-label">来自 {message.source?.name || 'Clara'}</div>}
      {attachment ? <Attachment value={attachment} report={report} /> :
        mine ? <span>{message.text}</span> :
        ordinary && message.proposal ? <Suspense fallback={<div className="proposal-card"><div className="proposal-preview" /></div>}>
          <ProposalCard proposal={message.proposal} report={report} files={turnFiles} feedback={feedback} />
        </Suspense> :
        <Markdown text={draft ?? message.text} reveals={reveals} files={turnFiles} report={report} />}
      {!userFiles && !(ordinary && message.role === 'assistant') && message.attachments.map(file => <Attachment key={file.path} value={file} report={report} />)}
      {reaction && <ClaraReactionBadges userEmoji={reaction.userEmoji} claraEmoji={reaction.claraEmoji}
        onRemove={() => reaction.onSelect('')} disabled={reaction.disabled} />}
    </div>}
      {!ordinary && message.channelId === 'web' && receipt && <div className="message-channel" data-channel="web">
        <span className="message-receipt" role="status">{receipt}</span>
      </div>}
      {!ordinary && message.channelId !== 'web' && <div className="message-channel" data-channel={message.channelId}>
        <span className="channel-name" title={message.channelLabel || '历史渠道未知'}>{message.channelLabel || '历史渠道未知'}</span>
        <span className="message-receipt">{({read:'已读',pending:'待发送',sending:'发送中',delivered:'已送达',interrupted:'待核对',canceled:'已取消'} as Record<string,string>)[message.deliveryState] ?? (mine?'已发送':message.deliveryState)}</span>
        {mine && <time dateTime={new Date(Number(message.createdAt)).toISOString()}>{new Date(Number(message.createdAt)).toLocaleTimeString('zh-CN',{hour:'2-digit',minute:'2-digit',hour12:false})}</time>}
        {message.deliveryState === 'interrupted' && <button className="chip"
          onClick={event => retryDelivery(message.turnId, event.currentTarget, message.id)}>重新发送</button>}
      </div>}
    </div>
    {showFiles && turnFiles && <TurnFiles files={turnFiles} report={report} groupId={timelineTurn} />}
    {draft !== undefined ? null : ordinary ? <MessageActions message={message} report={report} reply={onReply} branch={ordinary.branch}
      speak={speechEnabled ? () => void speak() : undefined} speaking={speaking} feedback={feedback}
      regenerate={ordinary.regenerate} retrying={ordinary.retrying} /> :
    <div className="bubble-actions">
      <IconButton label="引用回复" onClick={onReply}><Reply /></IconButton>
      {reaction && <ClaraReactionButton messageId={message.id} {...reaction} />}
      {speechEnabled && message.role === 'assistant' && <IconButton label="朗读" onClick={() => void speak()} disabled={speaking}><SpeakerIcon /></IconButton>}
    </div>}
    {audio && <audio className="speech-player" autoPlay controls src={audio} />}
  </article>
}

function imageMime(name: string) {
  const extension = name.split('.').at(-1)?.toLowerCase()
  if (extension === 'jpg' || extension === 'jpeg') return 'image/jpeg'
  if (extension === 'png' || extension === 'gif' || extension === 'webp') return 'image/' + extension
}

async function uploadAttachment(file: File, projectId = '') {
  const root = projectId ? '/.agents/projects/' + projectId : ''
  const name = root + '/uploads/' + crypto.randomUUID() + '/' + file.name.replaceAll('\\', '_')
  const result = await uploadResource({kind:'file', path:name}, file)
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
    <button className="plain" onClick={() => void download(value.path,value.name).catch(report)}><FileIcon />{value.name}</button>
  </div>
}

function deviceStatus(device:Device) {
  if (!device.enabled) return '已撤销'
  if (!device.checkedAt) return '未检查'
  return device.connected ? 'SSH/SFTP 已连接' : '连接失败'
}

function ClaraCustomize({conversation,close,report}:{conversation:Conversation;close:()=>void;report:ErrorHandler}) {
  const [title, setTitle] = useState(conversation.title)
  const [color, setColor] = useState(conversation.color || 'blue')
  const [avatarPath, setAvatarPath] = useState(conversation.avatarPath)
  const [uploading, setUploading] = useState(false)
  const [saving, setSaving] = useState(false)
  const uploader = useRef<HTMLInputElement>(null)
  const busy = uploading || saving
  return <Dialog title="定制 Clara" close={close} className="clara-customize">
    <form onSubmit={event => {
      event.preventDefault()
      if (busy || !title.trim()) return
      setSaving(true)
      void api.setConversationPresentation({id:conversation.id,title:title.trim(),color,avatarPath})
        .then(close).catch(report).finally(() => setSaving(false))
    }}>
      <div className="customize-body">
        <div className="custom-preview">
          <ClaraAvatar size="custom-avatar" path={avatarPath} color={color} name={title} />
          <div className="custom-profile-fields">
            <label>名称<input aria-label="Clara 名称" maxLength={120} required disabled={saving} value={title} onChange={event => setTitle(event.target.value)} /></label>
            <div className="custom-upload-actions">
              <button type="button" className="plain" disabled={busy} onClick={() => uploader.current?.click()}><Image />{uploading ? '上传中…' : '上传头像'}</button>
              {avatarPath && <button type="button" className="plain" disabled={busy} onClick={() => setAvatarPath('')}>移除头像</button>}
            </div>
          </div>
          <input hidden ref={uploader} aria-label="Clara 头像" type="file" accept="image/png,image/jpeg,image/gif,image/webp" disabled={busy} onChange={event => {
            const file = event.target.files?.[0]
            event.target.value = ''
            if (!file) return
            if (file.size > 5 * 1024 * 1024) {report(new Error('头像不能超过 5 MB'));return}
            setUploading(true)
            void uploadAttachment(file).then(setAvatarPath).catch(report).finally(() => setUploading(false))
          }} />
        </div>
        <fieldset className="custom-options" disabled={busy}>
          <legend>Clara 角色</legend>
          <div className="avatar-options">{claraAvatarPresets.map(preset =>
            <button type="button" key={preset.path} aria-label={'Clara · ' + preset.label} aria-pressed={avatarPath === preset.path} onClick={() => setAvatarPath(preset.path)}>
              <ClaraAvatar path={preset.path} /><span>{preset.label}</span>
            </button>)}</div>
        </fieldset>
        <fieldset className="custom-options" disabled={busy}>
          <legend>颜色圆环</legend>
          <div className="color-options">{palette.map(([key,label]) =>
            <button type="button" key={key} aria-label={label} aria-pressed={!avatarPath && color === key} onClick={() => {setColor(key);setAvatarPath('')}}>
              <ClaraMark color={key} />
            </button>)}</div>
        </fieldset>
      </div>
      <footer className="customize-footer">
        <button type="button" className="chip" disabled={saving} onClick={close}>取消</button>
        <button className="primary" disabled={busy || !title.trim()}>{saving ? '保存中…' : '保存'}</button>
      </footer>
    </form>
  </Dialog>
}

function SettingsPage({ report, section, openFiles, account, updateAccount, revokeCurrent, securityReturn, consumeSecurityReturn }: {
  section: Section; openFiles: () => void; report: ErrorHandler
  account: Account; updateAccount: (account: Account) => void; revokeCurrent: () => Promise<void>
  securityReturn?: SecurityReturn; consumeSecurityReturn: () => void
}) {
  const heading = useRef<HTMLHeadingElement>(null)
  const [devices, setDevices] = useState<Device[]>([])
  const [publicKey, setPublicKey] = useState('')
  async function refreshDevices() {
    const value = await api.listDevices({})
    setDevices(value.devices)
    setPublicKey(value.publicKey)
  }
  useEffect(() => {if(section==='devices')void refreshDevices().catch(report)}, [section])
  useLayoutEffect(() => {
    if (section === 'account' && securityReturn) heading.current?.focus({preventScroll: true})
  }, [section, securityReturn])
  return <section className={'page-content settings-content' + (section === 'account' ? ' account-settings-content' : '')}>
    <h1 ref={heading} tabIndex={-1}>{settingsSections.find(item=>item[0]===section)?.[1]}</h1>
    {section==='personalization' && <><GlobalInstructions /><ImportantMemory /></>}
    {section==='appearance' && <Appearance />}
    {section==='storage' && <Storage openFiles={openFiles} report={report} />}
    {section==='general' && <ComposerSettings report={report} />}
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
    {section==='account' && <AccountSettings account={account} updateAccount={updateAccount} revokeCurrent={revokeCurrent}
      securityReturn={securityReturn} consumeSecurityReturn={consumeSecurityReturn} report={report} />}
  </section>
}

function FilesPage({report, ref, create}: {report: ErrorHandler; ref: React.Ref<FileCreateActions>; create: (action: KnowledgeCreateAction) => void}) {
  const [directory,setDirectory]=useState('/')
  const [files,setFiles]=useState<ClaraFile[]>([])
  const [fileMenu,setFileMenu]=useState('')
  const fileOptions = useRef<HTMLButtonElement>(null)
  const [confirmation, setConfirmation] = useState<ConfirmActionOptions>()
  const [term,setTerm]=useState('')
  const [folder,setFolder]=useState(false)
  const [relocate,setRelocate]=useState<{file:ClaraFile;copy:boolean}>()
  const [sharing,setSharing]=useState<ClaraFile>()
  const [saving,setSaving]=useState(false)
  const uploader=useRef<HTMLInputElement>(null)
  useImperativeHandle(ref, () => ({folder: () => setFolder(true), upload: () => uploader.current?.click()}), [])
  const refresh=async()=>setFiles((await api.listFiles({path:directory,term})).files)
  useEffect(()=>{
    const controller=new AbortController()
    const timer=setTimeout(()=>{
      void api.listFiles({path:directory,term},{signal:controller.signal}).then(value=>setFiles(value.files))
        .catch(reason=>{if(!controller.signal.aborted)report(reason)})
    },term?180:0)
    return()=>{clearTimeout(timer);controller.abort()}
  },[directory,term])
  async function upload(file:File){
    const result=await uploadResource({kind:'file', path:directory.replace(/\/$/,'')+'/'+file.name.replaceAll('\\','_')}, file)
    if(!result.ok)throw new Error(await result.text())
    await refresh()
  }

  function moveToTrash(file: ClaraFile) {
    setFileMenu('')
    async function remove() {
      await api.deleteFile({path: file.path, recursive: file.directory})
      await refresh().catch(report)
    }
    if (!file.directory) {
      void remove().catch(report)
      return
    }
    fileOptions.current?.focus({preventScroll: true})
    setConfirmation({
      title: '将文件夹移到回收站',
      description: '将此文件夹及其中的文件移到回收站？',
      label: '移到回收站',
      danger: true,
      run: remove,
    })
  }

  return <section className="library-page">
    <header className="library-heading">
      <h1>文件</h1>
      <div className="library-actions">
        <label className="library-search"><SearchIcon /><input aria-label="搜索资料库" placeholder="搜索" value={term} onChange={event=>setTerm(event.target.value)} /></label>
        <KnowledgeCreateMenu create={create} primary />
      </div>
    </header>
    {directory!=='/' && <div className="library-toolbar">
      <IconButton label="上一级" onClick={()=>{setDirectory(directory.slice(0,directory.lastIndexOf('/'))||'/');setTerm('')}}><ArrowLeftIcon /></IconButton>
      <code>{directory}</code>
    </div>}
    <input hidden type="file" ref={uploader} onChange={event=>{const file=event.target.files?.[0];event.target.value='';if(file)void upload(file).catch(report)}} />
    {!files.length && <div className="library-empty"><BookOpenIcon /><h2>{term?'没有匹配的文件':'把文件放进资料库'}</h2>
      <p className="subtle">{term?'试试其他关键词。':'上传文档和图像，聊天时也可以直接添加。'}</p>
      {!term && <button className="chip" onClick={()=>uploader.current?.click()}>上传文件</button>}</div>}
    {!!files.length && <div className="library-items">
      <div className="library-columns"><span>名称</span><span>大小</span><span>上次活动时间</span><span /></div>
      {files.map(file=><div className="library-entry" key={file.path}>
        <button className="library-open" onClick={()=>{if(file.directory){setDirectory(file.path);setTerm('')}else void download(file.path).catch(report)}}>
          <span className="library-file-icon">{file.directory?<FolderIcon />:<FileIcon />}</span><span>{file.path.split('/').at(-1)}{term&&<small>{file.path}</small>}</span>
        </button>
        <small>{file.directory?'—':formatBytes(file.size)}</small><small>{file.modifiedAt?new Date(Number(file.modifiedAt)).toLocaleDateString():'—'}</small>
        <div className="menu-anchor"><IconButton label={'文件选项 '+file.path.split('/').at(-1)} aria-expanded={fileMenu===file.path} onClick={event => {
          fileOptions.current = event.currentTarget
          setFileMenu(fileMenu === file.path ? '' : file.path)
        }}><DotsIcon /></IconButton>
          {fileMenu===file.path && <div className="popup">
            {file.entryId && <button className="nav-row" onClick={()=>{
              fileOptions.current?.focus({preventScroll:true})
              setFileMenu('');setSharing(file)
            }}><UsersIcon />共享</button>}
            <button className="nav-row" onClick={()=>{setFileMenu('');setRelocate({file,copy:false})}}><EditIcon />移动或重命名</button>
            <button className="nav-row" onClick={()=>{setFileMenu('');setRelocate({file,copy:true})}}><CopyIcon />复制</button>
            <button className="nav-row danger" onClick={() => moveToTrash(file)}><TrashIcon />移到回收站</button>
          </div>}
        </div>
      </div>)}
    </div>}
    {folder && <Dialog title="新建文件夹" close={()=>setFolder(false)} closeDisabled={saving}><form className="work-form" onSubmit={event=>{
      event.preventDefault()
      const name=String(new FormData(event.currentTarget).get('name')).trim()
      if(!name || name.includes('/') || name.includes('\\') || name==='.' || name==='..'){report(new Error('请输入有效的文件夹名称'));return}
      setSaving(true)
      void api.makeDirectory({path:directory.replace(/\/$/,'')+'/'+name}).then(refresh).then(()=>setFolder(false)).catch(report).finally(()=>setSaving(false))
    }}>
      <input aria-label="文件夹名称" name="name" required autoFocus disabled={saving} />
      <div className="dialog-actions">
        <button type="button" className="chip" disabled={saving} onClick={() => setFolder(false)}>取消</button>
        <button className="primary" disabled={saving}>创建</button>
      </div>
    </form></Dialog>}
    {relocate && <Dialog title={relocate.copy?'复制文件':'移动或重命名'} close={()=>setRelocate(undefined)}><form className="work-form" onSubmit={event=>{
      event.preventDefault()
      const to=String(new FormData(event.currentTarget).get('to')).trim()
      const from=relocate.file.path
      setSaving(true)
      const request=relocate.copy?api.copyFile({from,to}):api.moveFile({from,to})
      void request.then(refresh).then(()=>setRelocate(undefined)).catch(report).finally(()=>setSaving(false))
    }}><label>目标路径<input name="to" defaultValue={relocate.file.path} required /></label><button className="primary" disabled={saving}>保存</button></form></Dialog>}
    {confirmation && <ConfirmAction action={confirmation} close={() => setConfirmation(undefined)} />}
    {sharing && <StorageShareDialog target={{entryId:sharing.entryId,name:sharing.path.split('/').at(-1) || sharing.path,
      kind:sharing.directory ? 'folder' : 'file'}} close={() => setSharing(undefined)} />}
  </section>
}

const loginGrant=new URLSearchParams(location.hash.slice(1)).get('login-link')
if(loginGrant) history.replaceState(null,'',location.pathname)
const initialSecurityReturn = readSecurityReturn()

function App() {
  const [account, setAccount] = useState<Account>()
  const [securityReturn, setSecurityReturn] = useState(initialSecurityReturn)
  const consumeSecurityReturn = useCallback(() => setSecurityReturn(undefined), [])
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
  const activePath = useRef(path)
  activePath.current = path
  const report = useErrorReporter()
  const [attempt, setAttempt] = useState(0)
  const [restoreFailed, setRestoreFailed] = useState(false)
  const pendingGrant = useRef(loginGrant)
  const [linkError,setLinkError]=useState('')
  const savedHash = location.pathname === '/' ? location.hash : history.state?.workspaceHash
  const workspaceHash = useRef(typeof savedHash === 'string' && savedHash.startsWith('#chat=') ? savedHash : '')
  const section = adminSection(path)
  const spaceRoute = knowledgeRoute(path)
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

  function updateSpaceRoute(route?: KnowledgeRoute) {
    if (!route) returnToWorkspace()
    else {
      const destination = knowledgePath(route)
      if (location.pathname !== destination) history.pushState({workspaceHash: workspaceHash.current}, '', destination)
      setPath(destination)
    }
  }

  function updateWorkspace(id: string) {
    workspaceHash.current = conversationHash(id)
    if (location.pathname === '/') history.replaceState(null, '', '/' + workspaceHash.current)
    else history.replaceState({workspaceHash: workspaceHash.current}, '', location.href)
  }

  useEffect(() => {
    function restoreLocation() {
      const previous = activePath.current
      if (previous !== location.pathname && knowledgeRoute(previous)?.pageId && !confirmKnowledgeNavigation()) {
        history.pushState({workspaceHash:workspaceHash.current}, '', previous)
        return
      }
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
      report(new Error('需要管理员权限'))
    } else if (section) {
      localStorage.setItem('clara.admin.last', section)
    } else {
      navigateAdmin(rememberedAdminSection(), true)
    }
  }, [account, path])

  useEffect(() => {
    if (!loading) return
    const controller = new AbortController()
    const grant = pendingGrant.current
    const sessionToken = sessionStorage.getItem(tokenKey)
    const storage = sessionToken !== null ? sessionStorage : localStorage
    const token = storage.getItem(tokenKey)
    let superseded = false
    function current() {
      if (controller.signal.aborted) return false
      const activeStorage = sessionStorage.getItem(tokenKey) !== null ? sessionStorage : localStorage
      if (activeStorage !== storage || storage.getItem(tokenKey) !== token) {
        superseded = true
        pendingGrant.current = null
        setAttempt(value => value + 1)
        return false
      }
      return true
    }
    async function restore() {
      try {
        const options = {signal: controller.signal, timeoutMs: 15000}
        const result = grant
          ? await api.redeemLoginLink({grant}, options)
          : await api.getAccount({}, options)
        if (!current()) return
        if (!result.account) throw new Error('无法读取账号，请重试')
        if ('token' in result) sessionStorage.setItem(tokenKey, result.token)
        setAccount(result.account)
        setRestoreFailed(false)
      } catch (reason) {
        if (!current()) return
        if (ConnectError.from(reason).code === Code.Unauthenticated) {
          if (!grant) storage.removeItem(tokenKey)
          setLinkError(grant ? '登录链接已使用、已过期或无效' : '登录信息无效或已过期')
          setRestoreFailed(false)
        } else {
          setRestoreFailed(true)
          if (!isCanceled(reason)) report(reason)
        }
      } finally {
        if (!controller.signal.aborted && !superseded) setLoading(false)
      }
    }
    void restore()
    return () => controller.abort()
  }, [attempt, report])
  if (restoreFailed) return <main className="login">
    <section className="login-card" aria-busy={loading}>
      <ClaraMark size="large" />
      <h1>{pendingGrant.current ? '暂时无法完成链接登录' : '暂时无法恢复会话'}</h1>
      <p>请检查网络连接后重试。</p>
      <button type="button" className="primary" disabled={loading} onClick={() => {
        setLoading(true)
        setAttempt(value => value + 1)
      }}>{loading ? '正在重试…' : '重试'}</button>
    </section>
  </main>
  if (loading) return <main className="login"><ClaraMark size="large" /></main>
  if (!account) return <Login onLogin={value=>{setLinkError('');setAccount(value);consumeSecurityReturn()}} notice={linkError} />
  return <Shell key={account.id} account={account} setAccount={setAccount} workspaceHash={workspaceHash.current}
      updateWorkspace={updateWorkspace} admin={inAdmin?section??rememberedAdminSection():undefined}
      openAdmin={navigateAdmin} leaveAdmin={()=>returnToWorkspace()} spaceRoute={spaceRoute} updateSpaceRoute={updateSpaceRoute}
      securityReturn={securityReturn} consumeSecurityReturn={consumeSecurityReturn} />
}

createRoot(document.getElementById('root')!).render(<ErrorProvider><App /></ErrorProvider>)
