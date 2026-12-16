import React, { lazy, Suspense, useCallback, useEffect, useEffectEvent, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import {
  Bookmark, Cloud, List, LogOut, Brain, RotateCcw, Monitor, Mic,
  Play, SquarePen, X, Reply, ChevronDown, ChevronRight, Lock, LockOpen, GitBranch, Lightbulb,
  KeyRound, ListTree, LoaderCircle, MessageSquarePlus, Minimize2, ShieldCheck,
} from 'lucide-react'
import { Code, ConnectError } from '@connectrpc/connect'
import { acceptBrowserSession, api, apiURL, discardConversationUpload, tokenKey, uploadChatFile, uploadResource } from './api'
import { browserId, clearSessionToken, pendingOIDCTokenKey, sessionToken, sessionTokenStorage } from './browser-session'
import { ConfirmAction, type ConfirmActionOptions } from './dialog'
import { useErrorReporter } from './error-provider'
import { DisplayError, checkHttpResponse, errorMessage, errorReason, isCanceled, isFormError, reasonMessage, storedErrorMessage } from './errors'
import type { Account } from './rpc/cloud/v1/accounts_pb'
import type { Channel } from './rpc/cloud/v1/integrations_pb'
import type { ChatMessage, ContextOperation, Conversation, ConversationActivity, Event, GetTimelineResponse, Turn, MessageQueue, QueuedMessage, RegenerateReplyRequest } from './rpc/cloud/v1/conversations_pb'
import type { SidebarGroup } from './rpc/cloud/v1/preferences_pb'
import type { Device, Skill } from './rpc/cloud/v1/workspace_pb'
import type { ListModelsResponse } from './rpc/cloud/v1/models_pb'
import { AccountDetails, AccountSecurity } from './account'
import { AccountSecurityHistory, AccountSessions } from './account-activity'
import { AuthenticatorCodeForm } from './account-mfa'
import { accountIdentity, accountInitials } from './account-identity'
import { UsagePopover, useSidebarBilling } from './account-usage'
import { effectivePlan, planLabel } from './billing-display'
import { accountDate, clockTime, formatAccountTime } from './account-time'
import { assertPasskey, passkeyError, supportsPasskeys, type SecurityReturn } from './account-security-auth'
import { NostrDialog, nostrLogin } from './nostr-auth'
import { PageHeading, SettingRow, SettingsGroup } from './settings-components'
import { ManagementNavigation, settingsNavGroups, settingsTitle } from './settings-navigation'
import { isManagementPath, isSecuritySubpage, isBillingSection, settingsPageSection, settingsPath, settingsSection, workspaceReturnPath, type SettingsSection } from './settings-route'
import { AppNotices } from './app-notices'
import { PwaProvider, PwaSettings, usePwaUpdateGuard } from './pwa'
import { UploadTasksProvider, WorkspaceUploads } from './upload-tasks'
import { useServerStatus } from './server-status'
import { adminNavGroups, adminPath, adminSection, pendingManagementLogin, rememberedAdminSection, type AdminSection } from './admin-route'
import { appPages, canonicalPagePath } from './app-routes'
import { ChannelBindings, VoiceSettings, channelPlatforms } from './integrations'
import { ClaraAction, MessageFeedback } from './rpc/cloud/v1/conversations_pb'
import { ContextOperationStatus, Markdown, MessageActions, ModelPartialReply, planCandidateId, PlanCompletion, PlanPrompt, TaskRetryStatus, TimelineControls, TurnProcess, type FeedbackActionProps } from './agent-timeline'
import { isActiveContextOperation, isActiveTurn, modelRetryLabels, turnActivity } from './agent-execution'
import { createMessageSpeechCache, useMessageSpeech, type MessageSpeechCache } from './message-speech'
import type { MessageSpeechAction } from './message-speech-button'
import { QuestionCard } from './agent-questions'
import { updatePendingQuestions } from './question-events'
import { buildAgentTurnGroups, messageDisplayText, type AgentTurnGroup } from './agent-turn-groups'
import { attachmentCanvasId, collectTurnFiles, type TurnFile } from './agent-turn-files'
import { FileAttachment, OpenFilePreview } from './file-preview'
import { TaskThreadHost } from './task-thread'
import { AgentTurnNavigation } from './agent-turn-navigation'
import { LibraryFilePicker } from './library-file-picker'
import { Appearance, Dialog, FilePicker, ModelPicker, Storage, type ModelPickerHandle } from './workspace'
import { AutomationsPage, useAutomations, type AutomationDraft } from './automations'
import { AgentTickPage } from './agent-tick'
import { GlobalInstructions, ImportantMemory } from './global-instructions'
import { TrashPage } from './library-assets'
import { SharedStoragePage } from './storage-sharing'
import { ShareLanding } from './share-landing'
import { rememberShareLogin, shareInviteToken, sharedStoragePath, sharedStorageRoute, type SharedStorageRoute } from './share-route'
import { type KnowledgeSelection } from './knowledge-api'
import { KnowledgePicker } from './knowledge-picker'
import { KnowledgeChatTargetContext, fileChatChoices, isKnowledgeChatCandidate, knowledgeChatChoices, knowledgeChatMeta, type KnowledgeChatReference, type KnowledgeChatTarget } from './knowledge-chat-context'
import { KnowledgeChatWindow } from './knowledge-chat-window'
import { useKnowledgeDockChat } from './knowledge-dock-chat'
import { refreshKnowledgeDirectory } from './knowledge-data'
import { confirmKnowledgeNavigation, knowledgePath, knowledgeRoute, type KnowledgeRoute } from './knowledge-route'
import { applyRuntimeModes, defaultChoice, resolveModelChoice, runtimeMode, runtimeModes, type ModelChoice } from './reasoning'
import { mobileNavigation, SidebarResize } from './sidebar-resize'
import { LibraryBrowser } from './library-browser'
import { LibraryFileView, useLibraryViewer, useFileConversations } from './library-file-view'
import { libraryFileID } from './library-id'
import { fileReference } from './library-nodes'
import { WorkspaceDestinations } from './workspace-destinations'
import type { Destination } from './sidebar-destination-preferences'
import type { CalendarView } from './calendar-date'
import { calendarPath, calendarSectionAt, type CalendarSection } from './calendar-route'
import { PreferencesProvider, usePreferences } from './preferences'
import { claraBrandName, defaultPersonalAgentName, PersonalAgentNameContext, usePersonalAgentName } from './personal-agent-name'
import { useChatScroll } from './chat-scroll'
import { useSmartPunctuation } from './smart-punctuation'
import { useInputActivity } from './use-input-activity'
import { useDeleteConversationConfirmation } from './conversation-delete'
import { ProjectIcon, SidebarConversations } from './sidebar-conversations'
import { conversationIndicator, ReplyNotices, retryAfter, useConversationWorkspace, type ConversationIndicator, type TimelineSubscriber } from './conversation-activity'
import { ClaraAvatar, defaultPersonalAgentAvatarPath } from './clara-avatar'
import { SharedClaraFaceProvider } from './clara-face-shared'
import { PersonalAgentCustomize } from './personal-agent-customize'
import { ClaraReactionBadges, rememberClaraReaction, type ClaraReactionProps } from './clara-reactions'
import type { ClaraMessageReactionState } from './rpc/cloud/v1/resident_pb'
import { conversationFaceState, faceStatusLabels, useFaceCompletion, useFaceFeedback } from './conversation-face'
import { ClaraReceipt, ClaraTyping } from './clara-chat-status'
import { useClaraReceipts, type ReceiptText } from './clara-receipts'
import { ComposerActions, type ComposerActionsHandle, type ComposerCommand, type ComposerSearchPriority } from './composer-actions'
import { ComposerAttachmentCard } from './composer-attachment-card'
import { composerAttachmentKind, composerAttachmentName, composerLibraryBatch, desktopComposerAttachmentBatch, maxDesktopComposerAttachments, transferFiles } from './composer-attachments'
import { ComposerContextUsage } from './composer-context-usage'
import { prepareImageUpload } from './image-upload'
import { useComposerLayout } from './composer-layout'
import { DictationBar, useDictation } from './composer-dictation'
import { ChatSearch } from './chat-search'
import { ConversationContext } from './conversation-context'
import { TooltipButton } from './tooltip'
import { DesktopAuthorization, rememberDesktopAuthorization } from './desktop-auth'
import { cloudLocation, type DesktopLocation, type DesktopWorkspaceID } from './desktop-api'
import { DesktopChat, useDesktopDevices, type DesktopComposerProps } from './desktop-chat'
import { ChatHome, ComposerWorkspace, type ComposerWorkspaceProps } from './chat-home'
import { clearHomeComposerDraft, createHomeComposerDraft, type ComposerAttachment, type HomeComposerDraft } from './home-composer-draft'
import { GeneralSettings } from './general-settings'
import { TemporaryPersonalization } from './temporary-personalization'
import { browserTimezone } from './timezone-options'
import {
  ArchiveIcon, ArrowLeftIcon, ArrowUpIcon, ClockIcon, ComposeIcon, ComposerPlusIcon,
  DesktopIcon, DotsIcon, FileIcon, FolderIcon,
  PauseIcon, RegenerateIcon, SearchIcon, SettingsIcon, SettingsSliderIcon,
  SidebarIcon, StackIcon, StopIcon, TemporaryChatIcon, TrashIcon,
} from './openai-icons'
import './style.css'
import './knowledge-spaces.css'
import './agent-timeline.css'
import './appearance.css'
import { ComposerQueue, ComposerSettings } from './composer-queue'
import { Connections, deviceTestLabel } from './connections'
import './composer.css'
import './clara-chat.css'
import './delegation.css'
import type { ReplyReveal } from './reply-playback'
import { ReplyControls, type DraftActions } from './reply-blocks'
import './temporary-chat.css'
import './library-workspace.css'

const BillingPage = lazy(() => import('./billing-page'))
const AdminPage=lazy(()=>import('./admin').then(module=>({default:module.AdminPage})))
const ProposalCard = lazy(() => import('./proposal-card'))
const KnowledgeSpaceView = lazy(() => import('./knowledge-spaces').then(module => ({default:module.KnowledgeSpaceView})))
const CalendarPage = lazy(() => import('./calendar').then(module => ({default:module.CalendarPage})))

type WorkspacePage = 'chat' | 'schedule'
type Page = WorkspacePage | 'spaces' | 'calendar' | 'settings' | 'admin'
type AgentKind='clara'|'chat'

function modelChoiceKey(account:string,kind:AgentKind) {
  return 'clara.model-choice.'+account+'.'+kind
}

function readModelChoice(account:string,kind:AgentKind):ModelChoice|undefined {
  try {
    const saved=JSON.parse(localStorage.getItem(modelChoiceKey(account,kind))??'null')
    if(typeof saved?.alias==='string' && typeof saved?.effort==='string')return {alias:saved.alias,effort:saved.effort,runtimeMode:kind==='chat'?runtimeMode(saved.runtimeMode):undefined}
  } catch {
    return undefined
  }
}

type ErrorHandler = (error: unknown) => void

function IconButton({ className = 'icon', ...props }: React.ComponentProps<typeof TooltipButton>) {
  return <TooltipButton className={className} {...props} />
}

const searchShortcut = /Mac|iPhone|iPad/.test(navigator.platform) ? '⌘K' : 'Ctrl+K'

type TemporaryPersonalizationChoice = {enabled: boolean; locked: boolean}
type TemporaryChat = { id?: string; saving?: Promise<Conversation>; personalization: TemporaryPersonalizationChoice }
type TimelineTitle = Pick<GetTimelineResponse, 'title' | 'titlePending'>

function discardTemporary(id: string) {
  return api.discardTemporaryConversation({id}, {timeoutMs: 5000}).then(() => {}, () => {})
}

function ClaraMark() {
  return <img className="clara-brand-mark" src="/assets/clara/brand-mark.png" alt="" />
}

function isConnectionFailure(reason: unknown) {
  const {code, cause} = ConnectError.from(reason)
  return code === Code.Unavailable || code === Code.DeadlineExceeded || cause instanceof TypeError
}

function uncertainMutation(reason: unknown) {
  return [Code.Canceled, Code.Unknown, Code.DeadlineExceeded, Code.Internal, Code.Unavailable, Code.DataLoss]
    .includes(ConnectError.from(reason).code)
}

function useRetryOnReconnect(enabled: boolean, retry: () => void) {
  const {status} = useServerStatus()
  const sawDisconnect = useRef(false)
  useEffect(() => {
    if (status === 'offline' || status === 'unreachable') sawDisconnect.current = true
    if (status === 'reachable' && enabled && sawDisconnect.current) {
      sawDisconnect.current = false
      retry()
    }
  }, [status, enabled, retry])
}

function oidcLoginURL(provider: string, browser: string) {
  const url = apiURL('/oidc/' + encodeURIComponent(provider) + '/start')
  url.searchParams.set('timezone', browserTimezone())
  url.searchParams.set('browser_id', browser)
  return url.href
}

function Login({onLogin, notice, inviteToken, initialMfaChallenge, cancelInitialMfa}: {
  onLogin: (account: Account) => void; notice?: string; inviteToken?: string
  initialMfaChallenge?: string | null; cancelInitialMfa?: () => void
}) {
  const [register, setRegister] = useState(false)
  const [busy, setBusy] = useState<'password' | 'passkey'>()
  const [nostrOpen, setNostrOpen] = useState(false)
  const [mfaChallenge, setMfaChallenge] = useState(initialMfaChallenge ?? '')
  const [credentialsEntered, setCredentialsEntered] = useState(false)
  const [oidcBrowserId, setOIDCBrowserId] = useState('')
  const [methods, setMethods] = useState({registration:false, oidc:[] as string[], passkeysEnabled:false, passkeyOrigin:'', nostrEnabled:false})
  const [methodsFailed, setMethodsFailed] = useState(false)
  const [methodsAttempt, setMethodsAttempt] = useState(0)
  const report = useErrorReporter()
  const {status: serverStatus, retry: probeServer} = useServerStatus()
  const retryMethods = useCallback(() => setMethodsAttempt(value => value + 1), [])
  useRetryOnReconnect(methodsFailed, retryMethods)
  usePwaUpdateGuard({dirty: credentialsEntered || !!mfaChallenge, busy: !!busy || nostrOpen})
  useEffect(() => {
    const controller = new AbortController()
    const {signal} = controller
    setMethodsFailed(false)
    void browserId().then(value => {
      if (!signal.aborted) setOIDCBrowserId(value)
    }).catch(reason => {
      if (!signal.aborted) report(reason)
    })
    void api.getAuthMethods({}, {signal, timeoutMs: 15000}).then(result => {
      if (!signal.aborted) setMethods(result)
    }).catch(reason => {
      if (signal.aborted) return
      if (isConnectionFailure(reason)) {
        setMethodsFailed(true)
        probeServer()
      } else report(reason)
    })
    return () => controller.abort()
  }, [methodsAttempt, probeServer, report])
  const [error, setError] = useState('')
  async function completeLogin(result: {account?: Account; token: string; mfaChallenge?: string}, signal?: AbortSignal) {
    signal?.throwIfAborted()
    if (result.mfaChallenge) {
      setMfaChallenge(result.mfaChallenge)
      setCredentialsEntered(false)
      setNostrOpen(false)
      return
    }
    if (!result.account || !result.token) throw new DisplayError('无法读取账号')
    const account = await acceptBrowserSession(result.token, signal)
    signal?.throwIfAborted()
    onLogin(account)
  }
  async function signIn(method: 'password' | 'passkey', action: () => Promise<{account?: Account; token: string; mfaChallenge?: string}>) {
    if (busy) return
    setBusy(method)
    setError('')
    try {
      await completeLogin(await action())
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
    void signIn('password', async () => {
      const input = {...payload, browserId: await browserId()}
      return register ? api.register({...input, timezone: browserTimezone()}) : api.login(input)
    })
  }
  if (mfaChallenge) {
    const verification = <AuthenticatorCodeForm className={inviteToken ? 'share-landing-auth' : 'login-card'} primary="验证并登录"
      cancelLabel="返回登录" cancel={() => { setMfaChallenge(''); cancelInitialMfa?.() }} submit={async code => {
        await completeLogin(await api.completeMFALogin({challenge: mfaChallenge, code}))
      }}>
      {inviteToken ? <h2>两步验证</h2> : <><ClaraMark /><h1>两步验证</h1></>}
    </AuthenticatorCodeForm>
    return inviteToken ? verification : <main className="login">{verification}</main>
  }
  const form = <>
    <form onSubmit={submit} className={inviteToken ? 'share-landing-auth' : 'login-card'} onInput={event => {
      const fields = new FormData(event.currentTarget)
      setCredentialsEntered(!!(fields.get('email') || fields.get('password')))
    }}>
      {!inviteToken && <><ClaraMark /><h1>{claraBrandName}</h1></>}
      <label>邮箱<input type="email" name="email" required autoComplete="username" /></label>
      <label>密码<input type="password" name="password" required autoComplete={register ? 'new-password' : 'current-password'} /></label>
      {(error||notice) && <div role="alert" className="error">{error||notice}</div>}
      <button className="primary" disabled={!!busy}>{register ? '注册' : '登录'}</button>
      {methodsFailed && serverStatus === 'reachable' && <div className="subtle">
        无法读取其他登录方式 <button type="button" className="plain" onClick={retryMethods}>重试</button>
      </div>}
      {!register && methods.passkeysEnabled && supportsPasskeys(methods.passkeyOrigin) && <button type="button" className="chip login-passkey" disabled={!!busy}
        onClick={() => void signIn('passkey', async () => api.finishPasskeyLogin({
          ...await assertPasskey('login'), browserId: await browserId(),
        }))}>
        <KeyRound aria-hidden="true" />{busy === 'passkey' ? '正在验证通行密钥…' : '使用通行密钥登录'}
      </button>}
      {!register && methods.nostrEnabled && <button type="button" className="chip" disabled={!!busy}
        onClick={() => setNostrOpen(true)}>使用 Nostr 登录</button>}
      {methods.registration && <button type="button" className="plain" disabled={!!busy} onClick={() => {setRegister(!register); setError('')}}>{register ? '已有账号？登录' : '没有账号？注册'}</button>}
      {!register && oidcBrowserId && methods.oidc.map(name => <a className="chip" key={name} href={oidcLoginURL(name, oidcBrowserId)} onClick={() => {
        rememberShareLogin(inviteToken)
        rememberDesktopAuthorization()
        const path = location.pathname
        if (isManagementPath(path)) sessionStorage.setItem(pendingManagementLogin, path)
        else sessionStorage.removeItem(pendingManagementLogin)
      }}>通过 {name} 登录</a>)}
    </form>
    {nostrOpen && <NostrDialog title="Nostr 登录" primary="登录" close={() => setNostrOpen(false)} action={async request => {
      const result = await nostrLogin(browserTimezone(), request)
      request.signal.throwIfAborted()
      await completeLogin(result, request.signal)
    }} />}
  </>
  return inviteToken ? form : <main className="login">{form}</main>
}

function conversationHash(id: string) {
  return id ? '#chat=' + encodeURIComponent(id) : ''
}

function workLocationKey(value: DesktopLocation) {
  return value.kind === 'device' ? 'device:' + value.device.id : value.kind
}

type ShellProps = {
  account: Account
  setAccount: (value: Account | undefined) => void
  workspaceHash: string
  updateWorkspace: (id: string) => void
  admin?:AdminSection
  openAdmin: (section:AdminSection) => void
  settings?: SettingsSection
  openSettings: (section: SettingsSection) => void
  leaveManagement: () => void
  openWorkspace: () => void
  spaceRoute?: KnowledgeRoute
  updateSpaceRoute: (route?: KnowledgeRoute) => void
  sharedRoute?: SharedStorageRoute
  updateSharedStorage: (entryId?: string) => void
  calendarSection?: CalendarSection
  updateCalendarRoute: (section?: CalendarSection) => void
  securityReturn?: SecurityReturn
  consumeSecurityReturn: () => void
}

function Shell(props: ShellProps) {
  const workspace = useConversationWorkspace()
  return <PreferencesProvider account={props.account.id} workspaceSidebar={workspace.sidebarSettings}>
    <WorkspaceShell {...props} workspace={workspace} />
  </PreferencesProvider>
}

function WorkspaceShell({ workspace, account, setAccount, workspaceHash, updateWorkspace, admin, openAdmin, settings, openSettings, leaveManagement, openWorkspace, spaceRoute, updateSpaceRoute, sharedRoute, updateSharedStorage, calendarSection, updateCalendarRoute, securityReturn, consumeSecurityReturn }: ShellProps & {workspace: ReturnType<typeof useConversationWorkspace>}) {
  const {composer} = usePreferences()
  const [active, setActive] = useState(() => new URLSearchParams(workspaceHash.slice(1)).get('chat') ?? '')
  const [locationChoice, setLocationChoice] = useState<DesktopLocation>(cloudLocation)
  const [locationDrafts, setLocationDrafts] = useState<Record<string, HomeComposerDraft>>(() => ({
    cloud: createHomeComposerDraft(),
  }))
  const [localProjects, setLocalProjects] = useState<Record<string, DesktopWorkspaceID | ''>>({})
  const locationKey = workLocationKey(locationChoice)
  const [desktopTitle, setDesktopTitle] = useState('')
  const [draftProject, setDraftProject] = useState('')
  const [workspacePage, setPage] = useState<WorkspacePage>('chat')
  const calendarOpen = calendarSection !== undefined
  const managementOpen = admin !== undefined || settings !== undefined
  const settingsSubpage = settings !== undefined && isSecuritySubpage(settings)
  const page=admin?'admin':settings?'settings':spaceRoute?'spaces':calendarOpen?'calendar':workspacePage
  const [knowledgeTarget, setKnowledgeTarget] = useState<KnowledgeChatTarget>()
  const [speechCache] = useState(createMessageSpeechCache)
  const [homeKnowledgeContext, setHomeKnowledgeContext] = useState<KnowledgeChatReference>()
  const [chatKnowledgeContext, setChatKnowledgeContext] = useState<{id: string; context: KnowledgeChatReference}>()
  const viewer = useLibraryViewer()
  const filePath = viewer.node ? fileReference(viewer.node) : undefined
  const dockSpace = page === 'spaces' && spaceRoute?.view !== 'trash' ? spaceRoute?.spaceId : undefined
  const dockTarget = dockSpace && knowledgeTarget?.spaceId === dockSpace && knowledgeTarget.pageId === spaceRoute?.pageId
    ? knowledgeTarget : undefined
  const dockKey = !managementOpen && viewer.id ? 'file:' + viewer.id : dockSpace ? 'space:' + dockSpace : ''
  const dock = !managementOpen && (!!viewer.id || !!dockTarget)
  const {chat: dockChat, update: updateDock, expand: expandDock, select: selectDock} = useKnowledgeDockChat(dockKey, viewer.id ? undefined : spaceRoute?.pageId)
  const chatOpen = dockKey ? dock && dockChat.expanded : page === 'chat'
  const desktopDevices = useDesktopDevices(page === 'chat' && !active && !dockKey)
  const localChat = page === 'chat' && !dockKey && locationChoice.kind !== 'cloud'
  const { conversations, activities, sidebar: projects, ready: workspaceReady,
    notices, foreground, markRead, dismiss, subscribeTimeline, setCurrentChat } = workspace
  const generalSettingsOpen = settings === 'general'
  const [searchFolderVersion, setSearchFolderVersion] = useState(0)
  const [scheduleID,setScheduleID]=useState('')
  const [taskDraft,setTaskDraft]=useState<AutomationDraft>()
  const [calendarDate, setCalendarDate] = useState<string>()
  const [calendarView, setCalendarView] = useState<CalendarView>('month')
  const [catalog,setCatalog]=useState<ListModelsResponse>()
  const [modelChoices,setModelChoices]=useState(()=>({
    clara:readModelChoice(account.id,'clara'),
    chat:readModelChoice(account.id,'chat'),
  }))
  const saves = useRef(new Map<string, Promise<void>>())
  const acknowledged = useRef(new Map<string, ModelChoice>())
  const [overrides, setOverrides] = useState<Record<string,ModelChoice>>({})
  const [pendingModelSaves, setPendingModelSaves] = useState(() => new Map<string, Promise<void>>())
  const [renameItem,setRenameItem]=useState<Conversation>()

  const [drawer, setDrawer] = useState(false)
  const [sidebar, setSidebar] = useState(true)
  const [mobile, setMobile] = useState(() => matchMedia(mobileNavigation).matches)
  const [claraTopbar, setClaraTopbar] = useState<HTMLDivElement | null>(null)
  const [railMenu, setRailMenu] = useState<'profile' | 'usage'>()
  const profile = railMenu === 'profile'
  const usageOpen = railMenu === 'usage'
  const billing = useSidebarBilling(usageOpen)
  const [showPlans, setShowPlans] = useState(false)
  const viewPlans = billing.overview?.rights?.personalAgent === false ? () => setShowPlans(true) : undefined
  const plan = effectivePlan(billing.overview)
  const modelAccess = plan && JSON.stringify([plan.tierId, billing.overview?.rights?.modelIds])
  const planName = planLabel(billing.overview)
  const balanceOnly = !!billing.overview && !billing.error && (!plan || plan.balanceOnly)
  const windows = plan?.windows.map(w=>w.remainingPercent).filter(Number.isFinite) || []
  const remaining = windows.length && !plan?.unlimited ? Math.max(0,Math.min(100,Math.min(...windows))) : undefined
  const quotaLabel = billing.error ? '额度读取失败' : !billing.overview ? '正在读取额度' :
    remaining !== undefined ? '剩余额度 '+Math.round(remaining)+'%' : plan?.unlimited ? '不限额度' : '账户余额'
  const [search, setSearch] = useState(false)
  const [sendingDraft, setSendingDraft] = useState<number>()
  const [homeDraft, setHomeDraft] = useState(0)
  const [plannedHomeDraft, setPlannedHomeDraft] = useState<{draft: number; enabled: boolean}>()
  const homePlanMode = plannedHomeDraft?.draft === homeDraft ? plannedHomeDraft.enabled : undefined
  const [homeInputActive, setHomeInputActive] = useState(false)
  const [homeActionsOpen, setHomeActionsOpen] = useState(false)
  const [temporaryPersonalization, setTemporaryPersonalization] = useState<TemporaryPersonalizationChoice>()
  const temporaryMode = !!temporaryPersonalization
  const [temporaryChat, setTemporaryChat] = useState<Conversation>()
  const [openingChat, setOpeningChat] = useState<Conversation>()
  const [timelineTitle, setTimelineTitle] = useState<{ id: string; pending: boolean }>()
  const [savingTemporary, setSavingTemporary] = useState(false)
  usePwaUpdateGuard({
    autoAllowed: generalSettingsOpen || page === 'chat' && workspaceReady || page === 'spaces' && !!knowledgeTarget,
    autoBlocked: drawer || !!railMenu || search || !!renameItem || homeInputActive ||
      homeActionsOpen || temporaryMode || !!securityReturn,
    dirty: !!temporaryChat || !!taskDraft || viewer.dirty,
    busy: sendingDraft !== undefined || dockChat.sending || pendingModelSaves.size > 0 || savingTemporary,
  })
  const navButton = useRef<HTMLButtonElement>(null)
  const sidebarButton = useRef<HTMLButtonElement>(null)
  const managementBackButton = useRef<HTMLButtonElement>(null)
  const profileButton = useRef<HTMLButtonElement>(null)
  const profileMenu = useRef<HTMLDivElement>(null)
  const usageButton = useRef<HTMLButtonElement>(null)
  const usageMenu = useRef<HTMLDivElement>(null)
  const main = useRef<HTMLElement>(null)
  const draft = useRef<HomeComposerDraft['cloudCreation']>(undefined)
  const temporary = useRef<TemporaryChat>(undefined)
  const navigationVersion = useRef(0)
  const knownActive = useRef('')
  const clara = conversations.find(item => item.clara)
  const personalAgentName = clara?.title || (openingChat?.clara ? openingChat.title : '') || defaultPersonalAgentName
  const listedActive = conversations.find(item => item.id === active)
  const current = temporaryChat ?? listedActive ?? (openingChat?.id === active ? openingChat : undefined)
  const mainChatDraft = useMemo(createHomeComposerDraft, [current?.id])
  const listedDock = conversations.find(item => item.id === dockChat.selectedId)
  const dockCandidate = listedDock ?? dockChat.opening
  const dockConversation = dockCandidate && isKnowledgeChatCandidate(dockCandidate) ? dockCandidate : undefined
  const dockContext = !viewer.id && dockTarget ? {spaceId: dockTarget.spaceId, pageId: dockTarget.pageId ?? ''} : undefined
  const dockMessageContext = viewer.id ? {spaceId: '', pageId: ''} : dockContext
  const dockPlaceholder = viewer.id ? '询问此文件…' : dockContext?.pageId ? '处理此页面…' : '询问此空间…'
  const chat = dockKey ? dockConversation : current
  const currentChat = chatOpen ? chat?.id ?? '' : ''
  const mobileClara = mobile && page === 'chat' && !dockKey && !localChat && !!current?.clara
  const fileReferences = useFileConversations(viewer.id, dockConversation?.updatedAt)
  const dockChats = useMemo(() => viewer.id ? fileChatChoices(conversations, fileReferences.refs)
    : knowledgeChatChoices(conversations, dockSpace ?? ''), [conversations, dockSpace, viewer.id, fileReferences.refs])
  const dockChoicesReady = workspaceReady && (!viewer.id || !!fileReferences.refs || !!fileReferences.refIssue)
  const defaultDockId = dockChats.related[0]?.id ?? ''
  useLayoutEffect(() => {
    if (!dock) return
    if (dockChat.selectedId === undefined && dockChoicesReady) {
      updateDock(value => value.selectedId === undefined ? {...value, selectedId: defaultDockId} : value)
    } else if (dockChat.selectedId && (listedDock || !dockConversation)) {
      updateDock(value => !dockConversation ? {...value, selectedId: '', opening: undefined}
        : value.opening ? {...value, opening: undefined} : value)
    }
  }, [dock, dockChat.selectedId, dockChoicesReady, defaultDockId, listedDock, dockConversation, updateDock])
  useLayoutEffect(() => {
    navigationVersion.current++
  }, [dockKey, spaceRoute?.pageId])
  useLayoutEffect(() => setCurrentChat(currentChat), [setCurrentChat, currentChat])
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
  const branchSource = chat?.branchSourceId ? conversations.find(item => item.id === chat.branchSourceId) : undefined
  const activeProject = current?.groupId || (!active && !localChat && !temporaryMode ? draftProject : '')
  const project = projects?.groups.find(item => item.id === activeProject)
  const dockProject = dockConversation?.groupId ? projects?.groups.find(item => item.id === dockConversation.groupId) : undefined
  const kind=chat?.clara?'clara':'chat'
  const modelSave = chat && pendingModelSaves.get(chat.id)
  const stored = chat && {alias:chat.modelAlias,effort:chat.reasoningEffort,runtimeMode:runtimeMode(chat.runtimeMode)}
  const override = chat && overrides[chat.id]
  const selection = resolveModelChoice(override ?? stored ?? modelChoices[kind] ?? defaultChoice, catalog)
  const modelChoice = applyRuntimeModes(selection, runtimeModes(composer, kind === 'clara'))
  const matches = override && stored && override.alias===stored.alias && override.effort===stored.effort && override.runtimeMode===stored.runtimeMode
  useEffect(() => {
    if (!chat || !matches || modelSave) return
    acknowledged.current.delete(chat.id)
    setOverrides(previous => {
      if (previous[chat.id]!==override) return previous
      const next = {...previous}
      delete next[chat.id]
      return next
    })
  }, [chat?.id, matches, modelSave, override])
  const report = useErrorReporter()
  const schedule=useAutomations(page==='schedule', id=>setScheduleID(current=>current===id?'':current))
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
    if (showingAdmin) return
    refreshCatalog()
    window.addEventListener('focus', refreshCatalog)
    return () => {
      window.removeEventListener('focus', refreshCatalog)
      catalogRequest.current?.abort()
    }
  },[showingAdmin, modelAccess])

  const indicators = useMemo(() => {
    const result = new Map<string, ConversationIndicator>()
    for (const item of activities.values()) {
      const indicator = conversationIndicator(item)
      if (indicator) result.set(item.id, indicator)
    }
    return result
  }, [activities])
  const claraUnread = clara && indicators.get(clara.id) === 'unread'
  function titlePending(id: string) {
    return activities.get(id)?.titlePending ?? (timelineTitle?.id === id && timelineTitle.pending)
  }

  function openChatSearch() {
    setRailMenu(undefined)
    setSearch(true)
  }

  useEffect(() => {
    const keys = (event: KeyboardEvent) => {
      if (event.defaultPrevented || document.querySelector('dialog[open]')) return
      if (event.key === 'Escape') {
        if (railMenu) {
          event.preventDefault()
          setRailMenu(undefined)
          const trigger = railMenu === 'usage' ? usageButton : profileButton
          trigger.current?.focus({preventScroll:true})
          return
        }
        if (drawer) {
          event.preventDefault()
          closeDrawer()
        }
      }
      if (!managementOpen && !event.isComposing && !event.altKey && !event.shiftKey && (event.metaKey || event.ctrlKey) && event.key.toLowerCase() === 'k') {
        event.preventDefault()
        openChatSearch()
      }
    }
    const narrow=matchMedia(mobileNavigation)
    setMobile(narrow.matches)
    const changeNavigation=(event:MediaQueryListEvent)=>{
      setMobile(event.matches)
      setRailMenu(undefined)
      if (!event.matches) setDrawer(false)
    }
    window.addEventListener('keydown', keys)
    narrow.addEventListener('change',changeNavigation)
    return ()=>{
      window.removeEventListener('keydown',keys)
      narrow.removeEventListener('change',changeNavigation)
    }
  }, [managementOpen, railMenu, drawer])

  useEffect(() => {
    if (!railMenu) return
    const menu = railMenu === 'usage' ? usageMenu : profileMenu
    const trigger = railMenu === 'usage' ? usageButton : profileButton
    const dismissOutside = (event: PointerEvent | FocusEvent) => {
      const target = event.target
      if (target instanceof Node && !menu.current?.contains(target) && !trigger.current?.contains(target)) {
        setRailMenu(undefined)
      }
    }
    document.addEventListener('pointerdown', dismissOutside)
    document.addEventListener('focusin', dismissOutside)
    return () => {
      document.removeEventListener('pointerdown', dismissOutside)
      document.removeEventListener('focusin', dismissOutside)
    }
  }, [railMenu])

  const endTemporary = useCallback((pageExit = false) => {
    const session = temporary.current
    if (!session) return
    temporary.current = undefined
    draft.current = undefined
    setTemporaryPersonalization(undefined)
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
    setDrawer(false)
    setRailMenu(undefined)
    setSearch(false)
  }, [endTemporary])

  useLayoutEffect(() => {
    if (managementOpen) prepareNavigation()
  }, [managementOpen, prepareNavigation])

  const showingSpaces = !!spaceRoute
  useLayoutEffect(() => {
    if ((showingSpaces || calendarOpen) && temporary.current) prepareNavigation()
  }, [showingSpaces, calendarOpen, prepareNavigation])

  function openSpace(route: KnowledgeRoute = {}) {
    if (viewer.id && !viewer.close()) return false
    if (spaceRoute && knowledgePath(route) !== knowledgePath(spaceRoute) && !confirmKnowledgeNavigation()) return false
    prepareNavigation()
    updateSpaceRoute(route)
    return true
  }

  function choose(next: WorkspacePage, id = '', opening?: Conversation, homeLocation = cloudLocation) {
    if (spaceRoute && !confirmKnowledgeNavigation()) return false
    if (viewer.id && !viewer.close()) return false
    prepareNavigation()
    if (managementOpen) openWorkspace()
    if (spaceRoute) updateSpaceRoute()
    if (calendarOpen) updateCalendarRoute()
    setPage(next)
    if (next==='chat') {
      setLocationChoice(id ? cloudLocation : homeLocation)
      setChatKnowledgeContext(undefined)
      if (id !== current?.id) setTimelineTitle(undefined)
      setActive(id)
      setOpeningChat(opening)
      updateWorkspace(id)
      if(!id) {
        const key = workLocationKey(homeLocation)
        setLocationDrafts(previous => ({...previous, [key]: createHomeComposerDraft()}))
        if (homeLocation.kind === 'cloud') setDraftProject('')
        setHomeDraft(value=>value+1)
        setHomeKnowledgeContext(undefined)
        draft.current = undefined
      }
    }
    return true
  }

  function selectDockChat(id: string) {
    if (conversations.some(item => item.id === id && isKnowledgeChatCandidate(item))) selectDock(id)
  }

  function openDockFull() {
    if (!choose('chat', dockConversation?.id, dockConversation) || !dockContext) return
    if (dockConversation) setChatKnowledgeContext({id: dockConversation.id, context: dockContext})
    else setHomeKnowledgeContext(dockContext)
  }

  function toggleTemporary() {
    const enable = !temporary.current
    choose('chat')
    if (enable) {
      const personalization = {enabled: true, locked: false}
      temporary.current = {personalization}
      setTemporaryPersonalization(personalization)
    }
  }

  function selectTemporaryPersonalization(enabled: boolean) {
    const session = temporary.current
    if (!session || session.personalization.locked || session.personalization.enabled === enabled) return
    session.personalization = {enabled, locked: false}
    setTemporaryPersonalization(session.personalization)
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
      if (!result.conversation) throw new DisplayError('无法保存聊天')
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
        setTemporaryPersonalization(undefined)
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

  function newChat() {
    choose('chat', '', undefined, locationChoice)
  }

  function startLibraryChat(files: readonly ComposerAttachment[]) {
    if (!choose('chat')) return
    const attachments = composerLibraryBatch(files, [])
    setLocationDrafts(previous => ({...previous, cloud: {...previous.cloud, attachments}}))
  }

  function selectDraftProject(id: string) {
    if (id === draftProject || sendingDraft !== undefined) return
    locationDrafts.cloud.cloudCreation = undefined
    locationDrafts.cloud.retry = undefined
    setDraftProject(id)
  }

  async function openClara() {
    const origin = navigationVersion.current
    try {
      if (clara) return choose('chat', clara.id)
      if (viewPlans) return viewPlans()
      const result = await api.getClara({}).then(result => ({conversation: result.presentation}))
      if (!result.conversation) throw new DisplayError(`无法打开 ${personalAgentName}`)
      if (origin === navigationVersion.current) choose('chat', result.conversation.id, result.conversation)
    } catch (reason) { report(reason) }
  }

  async function changeModel(next:ModelChoice) {
    const value = {...next, runtimeMode: kind==='clara' ? '' as const : runtimeMode(next.runtimeMode)}
    function remember() {
      setModelChoices(choices=>({...choices,[kind]:value}))
      try {localStorage.setItem(modelChoiceKey(account.id,kind),JSON.stringify(value))} catch { /* Keep the in-memory selection. */ }
    }
    if (!chat || !stored) { remember(); return }
    const id = chat.id
    setOverrides(items=>({...items,[id]:value}))
    const previous = saves.current.get(id) ?? Promise.resolve()
    const request = previous.catch(()=>{}).then(async () => {
      const result = await api.setConversationPresentation({id,modelAlias:value.alias,reasoningEffort:value.effort,runtimeMode:value.runtimeMode})
      acknowledged.current.set(id,value)
      if (result.conversation) setTemporaryChat(item => item?.id === id && result.conversation?.temporary
        ? {...result.conversation, title: item.title} : item)
      remember()
    })
    saves.current.set(id, request)
    setPendingModelSaves(new Map(saves.current))
    try {await request} catch (reason) {
      if (saves.current.get(id) === request) {
        const fallback = acknowledged.current.get(id) ?? stored
        setOverrides(items=>({...items,[id]:fallback}))
        refreshCatalog()
        report(reason)
      }
      throw reason
    } finally {
      if (saves.current.get(id) === request) {
        saves.current.delete(id)
        setPendingModelSaves(new Map(saves.current))
      }
    }
  }

  async function start(text: string, paths: string[], requestId: string, options: ComposerSubmission) {
    const origin = navigationVersion.current
    const session = dock ? undefined : temporary.current
    const home = dock ? dockChat.draft : !session ? locationDrafts.cloud : undefined
    const planMode = dock ? dockChat.plan : homePlanMode
    const creation = (): NonNullable<HomeComposerDraft['cloudCreation']> => ({requestId: crypto.randomUUID(), planMode,
      temporaryPersonalization: session?.personalization.enabled})
    const submission = home ? (home.cloudCreation ??= creation()) : (draft.current ??= creation())
    if (session && !session.personalization.locked) {
      session.personalization = {...session.personalization, locked: true}
      setTemporaryPersonalization(session.personalization)
    }
    if (dock) updateDock(value => ({...value, sending: true}))
    else setSendingDraft(homeDraft)
    try {
      if (!submission.conversation) {
        const result = await api.createConversation({ projectId: home && !dock ? draftProject : '', requestId: submission.requestId, temporary: !!session, fallbackTitle: '新聊天', planMode: submission.planMode,
          temporaryPersonalization: submission.temporaryPersonalization,
          meta: options.knowledgeContext?.spaceId ? knowledgeChatMeta(options.knowledgeContext) : undefined })
        if (!result.conversation) throw new DisplayError('无法创建聊天')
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
      if (dock && !isKnowledgeChatCandidate(submission.conversation)) throw new DisplayError('无法打开随附聊天')
      if (planMode !== undefined && submission.conversation.planMode !== planMode) {
        await api.setPlanMode({id, enabled: planMode})
        submission.conversation = {...submission.conversation, planMode}
      }
      if (session && temporary.current !== session) return
      await api.sendMessage({id, text, requestId, attachmentPaths:paths, ...options, modelSelection:modelChoice})
      const firstLine = text.trim().split('\n', 1)[0] || paths[0]?.split('/').at(-1)
      const opened = {...submission.conversation, modelAlias: modelChoice.alias, reasoningEffort: modelChoice.effort, runtimeMode: modelChoice.runtimeMode ?? '',
        title: firstLine ? Array.from(firstLine).slice(0, 36).join('') : submission.conversation.title}
      if (session) {
        if (temporary.current !== session) return
        setTemporaryChat(opened)
        draft.current = undefined
        return
      }
      if (draft.current === submission) draft.current = undefined
      if (home?.cloudCreation === submission) home.cloudCreation = undefined
      if (origin === navigationVersion.current) {
        if (dock) selectDock(id, opened)
        else choose('chat', id, opened)
      }
    } catch (reason) {
      if (!session || temporary.current === session) { report(reason); throw reason }
    }
    finally {
      if (dock) updateDock(value => ({...value, sending: false}))
      else setSendingDraft(current => current === homeDraft ? undefined : current)
    }
  }

  async function logout(revoked = false) {
    if (spaceRoute && !confirmKnowledgeNavigation()) return
    const storage = sessionTokenStorage()
    const token = storage.getItem(tokenKey)
    navigationVersion.current++
    await endTemporary()
    try {
      if (!revoked) await api.logout({}, {headers: {Authorization: token ? 'Bearer ' + token : ''}})
    } catch (reason) {
      if (ConnectError.from(reason).code !== Code.Unauthenticated) return report(reason)
    }
    if (await clearSessionToken(storage, token)) setAccount(undefined)
  }

  function closeDrawer() {
    setDrawer(false)
    requestAnimationFrame(() => navButton.current?.focus({preventScroll:true}))
  }

  function toggleSidebar() {
    if (matchMedia(mobileNavigation).matches) {
      setRailMenu(undefined)
      if (drawer) closeDrawer()
      else {
        setDrawer(true)
        requestAnimationFrame(() => (managementOpen ? managementBackButton : sidebarButton).current?.focus({preventScroll:true}))
      }
      return
    }
    setSidebar(!sidebar)
    requestAnimationFrame(() => {
      const focus = sidebar ? navButton.current : sidebarButton.current
      focus?.focus({preventScroll:true})
    })
  }

  function focusPageHeading() {
    requestAnimationFrame(() => main.current?.querySelector<HTMLElement>('.page-content h1')?.focus({preventScroll:true}))
  }

  function prepareManagementNavigation() {
    if (spaceRoute && !confirmKnowledgeNavigation()) return false
    if (viewer.id && !viewer.suspend()) return false
    prepareNavigation()
    return true
  }

  function openSetting(value: SettingsSection) {
    if (!prepareManagementNavigation()) return
    openSettings(value)
    focusPageHeading()
  }

  function openManagement(value: AdminSection) {
    if (!prepareManagementNavigation()) return
    openAdmin(value)
    if (admin === value) focusPageHeading()
  }

  function returnToApp() {
    prepareNavigation()
    leaveManagement()
    viewer.restore()
    requestAnimationFrame(() => {
      (mobile || !sidebar ? navButton : profileButton).current?.focus({preventScroll:true})
    })
  }

  function openCalendar(section: CalendarSection = 'reminders') {
    if (viewer.id && !viewer.close()) return false
    if (spaceRoute && !confirmKnowledgeNavigation()) return false
    prepareNavigation()
    if (section !== calendarSection) updateCalendarRoute(section)
    if (drawer) requestAnimationFrame(() => navButton.current?.focus())
    return true
  }

  function openSchedule() {
    if (page !== 'schedule') choose('schedule')
    else {
        setDrawer(false)
    }
  }

  function openLibrary(section: 'files' | 'shared') {
    if (section === 'shared') {
      if (spaceRoute && !confirmKnowledgeNavigation()) return false
      prepareNavigation()
      updateSharedStorage()
      return true
    }
    return openSpace()
  }

  function openLibraryFolder(id: string) {
    if (!libraryFileID(id)) return
    const samePage = location.pathname === knowledgePath({})
    if (!openLibrary('files')) return
    const url = new URL(location.href)
    url.searchParams.set('folder', id)
    if (url.href !== location.href) history[samePage ? 'pushState' : 'replaceState'](history.state, '', url)
    setSearchFolderVersion(version => version + 1)
  }

  const openFolderEvent = useEffectEvent((event: globalThis.Event) => {
    const id = (event as CustomEvent<string>).detail
    if (id) openLibraryFolder(id)
  })
  useEffect(() => {
    const open = (event: globalThis.Event) => openFolderEvent(event)
    window.addEventListener('clara:open-folder', open)
    return () => window.removeEventListener('clara:open-folder', open)
  }, [])

  function toggleRailMenu(menu: 'profile' | 'usage') {
    setRailMenu(current => current === menu ? undefined : menu)
  }

  function selectWorkLocation(value: DesktopLocation) {
    const key = workLocationKey(value)
    if (key === locationKey) return
    setLocationDrafts(previous => previous[key] ? previous : {...previous, [key]: createHomeComposerDraft()})
    setLocationChoice(value)
    setHomeInputActive(false)
    requestAnimationFrame(() => main.current?.querySelector<HTMLButtonElement>('button.composer-workspace-location')?.focus({preventScroll: true}))
  }
  const workLocation: ComposerWorkspaceProps['location'] = {
    label: locationChoice.kind === 'device' ? locationChoice.device.name : '云端',
    cloud: locationChoice.kind === 'cloud',
    items: desktopDevices.length ? [
      {id: 'cloud', label: '云端', icon: <Cloud />, checked: locationKey === 'cloud', action: () => selectWorkLocation(cloudLocation)},
      ...desktopDevices.map(device => ({id: 'device:' + device.id,
        label: device.online === false ? `${device.name}（离线）` : device.name, icon: <Monitor />,
        disabled: device.online === false, checked: locationKey === 'device:' + device.id,
        action: () => selectWorkLocation({kind: 'device', device}),
      })),
    ] : undefined,
  }
  const homeGreeting = {avatar: clara?.avatarPath, color: clara?.color, name: personalAgentName,
    greetingVisit: page === 'chat' ? homeDraft : undefined,
    inputActive: homeInputActive, visible: foreground && !drawer && !search && !homeActionsOpen && page === 'chat'}
  const sidebarFaceVisible = !managementOpen && foreground && !search && (mobile ? drawer : sidebar)
  const shareChatFace = page === 'chat' && !dockKey && !localChat && !!current?.clara
  const workspaceChatSelected = page === 'chat' && !viewer.id && !temporaryMode
  function destination(id:Destination) {
    if (id==='reminders') openCalendar('reminders')
    else if(id==='schedule'){if(!viewer.id||viewer.close())openSchedule()}
    else openLibrary(id)
  }
  const ordinaryHome = !temporaryMode && !dockKey
  const homeComposer = <Composer key={dock ? 'dock:' + dockChat.revision : homeDraft} compact={!ordinaryHome} docked={dock} planIconOnly={!dock && temporaryMode} focusRequest={dock ? undefined : homeDraft}
    onSend={start} catalog={catalog} choice={modelChoice} refreshCatalog={refreshCatalog} changeModel={changeModel}
    draft={dock ? dockChat.draft : ordinaryHome ? locationDrafts.cloud : undefined}
    workspaceBar={ordinaryHome ? (onOpen, busy) => <ComposerWorkspace location={workLocation} busy={busy || sendingDraft !== undefined}
      projects={(projects?.groups ?? []).map(item => ({id: item.id, label: item.title, icon: <ProjectIcon project={item} />,
        checked: draftProject === item.id, action: () => selectDraftProject(item.id)}))}
      projectLoading={!projects}
      selectedProject={draftProject ? {label: project?.title ?? (projects ? '项目不可用' : '正在读取项目'),
        icon: project ? <ProjectIcon project={project} /> : undefined} : undefined}
      clearProject={() => selectDraftProject('')} onOpen={onOpen} /> : undefined}
    report={report} busy={dock ? dockChat.sending || !workspaceReady : sendingDraft === homeDraft || ordinaryHome && !!draftProject && !project}
    placeholder={dock ? dockPlaceholder : '发送消息'}
    openChatSearch={openChatSearch} plan={{enabled: dock ? dockChat.plan : homePlanMode, toggle: enabled => {
      if (dock) updateDock(value => ({...value, plan: enabled}))
      else setPlannedHomeDraft({draft: homeDraft, enabled})
    }}}
    filePath={filePath} knowledgeContext={dock ? dockMessageContext : homeKnowledgeContext}
    knowledgePending={viewer.id ? !viewer.node || viewer.dirty : dock && !!dockTarget?.dirty}
    project={dock ? undefined : project} onInputActivity={setHomeInputActive} onActionsOpenChange={setHomeActionsOpen} pageActive={page === 'chat' || dock}
    visible={foreground && !drawer && !search && (page === 'chat' || dock)} />

  return <PersonalAgentNameContext value={personalAgentName}><SharedClaraFaceProvider><div className={'shell ' + (!sidebar && !managementOpen ? 'collapsed ' : '') + (drawer ? 'drawer-open' : '')}
    data-page={page} data-management={managementOpen || undefined} data-file-view={!!viewer.id || undefined}>
    {drawer && <button className="veil" aria-label="关闭导航" onClick={() => {
      setRailMenu(undefined)
      closeDrawer()
    }} />}
    <div className="navigation">
      {managementOpen ? <aside id="workspace-sidebar" className="sidebar management-sidebar" inert={mobile && !drawer}
        aria-label={admin ? '后台管理导航' : '设置导航'}>
        {admin ? <ManagementNavigation key="admin" label="后台管理" searchLabel="搜索管理" groups={adminNavGroups}
          selected={admin} choose={openManagement} leave={returnToApp} returnRef={managementBackButton} /> : settings &&
          <ManagementNavigation key="settings" label="设置" searchLabel="搜索设置" groups={settingsNavGroups}
            selected={settingsSubpage ? 'security' : settingsPageSection(settings)} choose={openSetting} leave={returnToApp} returnRef={managementBackButton} />}
      </aside> : <><aside id="workspace-sidebar" className="sidebar" inert={mobile ? !drawer : !sidebar}
        aria-label="主导航">
        <div className="sidebar-heading"><strong>{claraBrandName}</strong>
          <IconButton label="搜索聊天" shortcut={searchShortcut} onClick={openChatSearch}><SearchIcon/></IconButton>
          <IconButton ref={sidebarButton} label="收起侧栏" onClick={toggleSidebar}><SidebarIcon/></IconButton>
        </div><div className="sidebar-chat-content">
          <div className="nav-shortcuts">
            <button className="nav-row" onClick={newChat}><ComposeIcon />新聊天</button>
            <button className="nav-row" aria-current={workspaceChatSelected && current?.clara ? 'page' : undefined}
              aria-label={viewPlans ? personalAgentName + (clara ? ' · 只读' : ' · 查看套餐') : personalAgentName} onClick={() => void openClara()}>
              <ClaraAvatar path={clara?.avatarPath ?? (current?.clara ? current.avatarPath : defaultPersonalAgentAvatarPath)}
                color={clara?.color} name={personalAgentName} shared="mirror" face={{visible: sidebarFaceVisible}} decorative />
              <span className="sidebar-clara-label">{personalAgentName}</span>
              {viewPlans && <Lock aria-hidden="true" />}
              {claraUnread && <span className="clara-shortcut-unread" aria-label="有未读回复" />}
            </button>
          </div>
          <SidebarConversations conversations={conversations} active={workspaceChatSelected ? active : ''} choose={id=>choose('chat',id)} newChat={newChat}
            rename={setRenameItem} report={report} projects={projects}
            activeProject={workspaceChatSelected ? activeProject : ''} newProjectChat={newProjectChat} activity={indicators} titlePending={titlePending}
            visible={sidebar || drawer}>
            <WorkspaceDestinations active={page === 'spaces' ? 'files' : page === 'calendar' ? 'reminders' : page}
              choose={destination} visible={mobile ? drawer : sidebar} />
          </SidebarConversations>
        </div>
        <div className="workspace-account"><button ref={profileButton} className="account-trigger" aria-label="账号菜单" aria-controls={profile ? "account-menu" : undefined} aria-expanded={profile} onClick={()=>toggleRailMenu('profile')}>
          <span className="avatar">{accountInitials(account)}</span>
          <span>{accountIdentity(account)}{planName && <small>{planName}</small>}</span>
        </button>
          {profile && <div ref={profileMenu} id="account-menu" className="profile-menu" role="group" aria-label="账号菜单">
            <strong>{accountIdentity(account)}</strong>
            {sessionStorage.getItem(tokenKey) && <small className="subtle">代登录会话</small>}
            <button type="button" className="nav-row" onClick={() => openSetting('personalization')}><SettingsSliderIcon />个性化</button>
            <button type="button" className="nav-row" onClick={() => openSetting('general')}><SettingsIcon />设置</button>
            {account.admin && <button type="button" className="nav-row"
              onClick={() => openManagement(rememberedAdminSection())}><ShieldCheck />管理</button>}
            <hr />
            <button type="button" className="nav-row" onClick={() => void logout()}><LogOut />退出登录</button>
          </div>}
          <div className="rail-usage"><TooltipButton ref={usageButton} className="icon" label={quotaLabel} aria-controls="usage-menu" aria-expanded={usageOpen} onClick={()=>toggleRailMenu('usage')}>
            <span className="quota-ring" data-balance={balanceOnly || undefined} style={{'--quota':(remaining??0)+'%'} as React.CSSProperties}>
              {billing.error ? '!' : plan?.unlimited ? '∞' : !balanceOnly && remaining === undefined ? '·' : ''}
            </span></TooltipButton>
            <UsagePopover ref={usageMenu} open={usageOpen} manage={() => openSetting('usage')} billing={billing}/></div></div>
      </aside>
      <SidebarResize /></>}
    </div>
    <main ref={main} className="main" inert={drawer}>
      {managementOpen ? <header className="topbar management-topbar" data-subpage={settingsSubpage || undefined}>
        <IconButton className="icon nav-open" ref={navButton} label="展开导航" aria-controls="workspace-sidebar"
          aria-expanded={drawer} onClick={toggleSidebar}><SidebarIcon /></IconButton>
        {settingsSubpage ? <button type="button" className="settings-subpage-return" onClick={() => openSetting('security')}>
          <ArrowLeftIcon aria-hidden="true" />返回
        </button> : <button type="button" className="management-return" onClick={returnToApp}>
          <ArrowLeftIcon aria-hidden="true" />返回应用
        </button>}
      </header> : <header className="topbar" data-clara={mobileClara || undefined}>
        <IconButton className="icon nav-open" ref={navButton} label="展开导航" aria-controls="workspace-sidebar"
          aria-expanded={mobile ? drawer : sidebar} onClick={toggleSidebar}><SidebarIcon /></IconButton>
        {mobileClara ? <div className="clara-topbar-slot" ref={setClaraTopbar} /> : <>
          {page==='chat' && current && project && <ProjectIcon project={project} className="topbar-project-icon" />}
          {page === 'spaces' ? <div id="knowledge-topbar" className="knowledge-topbar-slot" /> :
            page === 'chat' && <span className="topbar-title" data-title-pending={current && titlePending(current.id) || undefined}>
            {localChat ? desktopTitle : current?.clara ? '' : current?.title}
          </span>}
          {page==='chat' && temporaryChat && <span className="temporary-label"><TemporaryChatIcon />临时聊天</span>}
          {page !== 'spaces' && <div className="topbar-spacer" />}
          {page === 'chat' && !localChat && temporaryPersonalization && <TemporaryPersonalization {...temporaryPersonalization}
            onSelect={selectTemporaryPersonalization} />}
          {page==='chat' && !localChat && !active && !draftProject && !current && <IconButton className="icon temporary-toggle" label="临时聊天"
            tooltip={temporaryMode ? '退出临时聊天' : '临时聊天'} aria-pressed={temporaryMode} onClick={toggleTemporary}><TemporaryChatIcon /></IconButton>}
          {page==='chat' && temporaryChat && <IconButton label="保存聊天" disabled={savingTemporary} onClick={() => void saveTemporary()}><Bookmark /></IconButton>}
          <div id="chat-actions" hidden={page!=='chat'} />
        </>}
      </header>}
      {showPlans && <Suspense><BillingPage close={() => setShowPlans(false)} /></Suspense>}
      {admin && <Suspense fallback={<section className="page-content settings-content admin-content" role="status">正在读取后台…</section>}><AdminPage section={admin} currentAccount={account.id} onAccount={setAccount} /></Suspense>}
      {settings && settings !== 'archive' && <SettingsPage key={settingsPageSection(settings)} section={settings} openFiles={() => openLibrary('files')} report={report}
        subscriptionName={planName}
        account={account} openSetting={openSettings} updateAccount={setAccount} revokeCurrent={logout}
        securityReturn={securityReturn} consumeSecurityReturn={consumeSecurityReturn} />}
      {page === 'spaces' && spaceRoute && !spaceRoute.spaceId && !spaceRoute.view && <section className="library-workspace">
        {sharedRoute ? <SharedStoragePage accountId={account.id} entryId={sharedRoute.entryId} openEntry={updateSharedStorage} returnToLibrary={() => openSpace()} /> :
          <LibraryBrowser accountId={account.id} key={searchFolderVersion}
            navigate={openSpace} trash={()=>openSpace({view:'trash'})}
            openShared={() => openLibrary('shared')} startChat={startLibraryChat} />}

      </section>}
      {page === 'spaces' && spaceRoute?.view === 'trash' && <TrashPage returnToLibrary={() => openSpace()} />}
      {page === 'spaces' && spaceRoute && (spaceRoute.spaceId || spaceRoute.view === 'search') && <Suspense fallback={<section className="workspace-page" role="status">正在读取资料空间…</section>}>
        <KnowledgeChatTargetContext value={setKnowledgeTarget}><KnowledgeSpaceView route={spaceRoute} navigate={openSpace} accountId={account.id} /></KnowledgeChatTargetContext>
      </Suspense>}
      {page==='schedule' && (
        <AutomationsPage viewPlans={viewPlans} item={schedule.items.find(item=>item.id===scheduleID)} draft={taskDraft}
          edit={setTaskDraft} close={()=>setTaskDraft(undefined)} pick={setScheduleID} store={schedule} />)}
      {page==='calendar' && calendarSection && <Suspense fallback={<section className="workspace-page" role="status">正在读取…</section>}>
        <CalendarPage date={calendarDate} select={setCalendarDate} view={calendarView}
          setView={setCalendarView} section={calendarSection} choose={openCalendar} />
      </Suspense>}
      {settings === 'archive' && <ArchivedChats conversations={conversations} open={id => choose('chat', id)} report={report} />}
      {viewer.id && <LibraryFileView key={viewer.id} viewer={{...viewer,...fileReferences}} openChat={id=>choose('chat',id)}/>}
      <ComposerEnvironment value={{mobile, visible: foreground && !drawer && !search, asr: !!billing.overview?.rights?.asr?.enabled}}>
      {localChat ? <DesktopChat key={locationKey + ':' + homeDraft}
        deviceId={locationChoice.device.id} workspaceLocation={workLocation} homeGreeting={homeGreeting}
        visible={foreground && !drawer && !search}
        onInputActivity={setHomeInputActive} onActionsOpenChange={setHomeActionsOpen} draft={locationDrafts[locationKey]}
        workspaceID={localProjects[locationKey] ?? ''} setWorkspaceID={id => setLocalProjects(previous => ({...previous, [locationKey]: id}))}
        catalog={catalog} choice={modelChoice}
        changeModel={changeModel} refreshCatalog={refreshCatalog} report={report} openChatSearch={openChatSearch}
        onTitle={setDesktopTitle} Composer={DesktopSharedComposer} /> : <KnowledgeChatWindow accountId={account.id} dock={dock} visible={page === 'chat' || dock} target={viewer.id ? undefined : dockTarget} fileId={viewer.id}
        conversation={dockConversation} chats={dockChats} expanded={dockChat.expanded} expand={expandDock}
        create={() => selectDock('')} select={selectDockChat} openFull={openDockFull}>{dockKey && !dock ? null : chat ?
        <Chat key={dock ? 'dock:' + dockChat.revision + ':' + chat.id : chat.id} conversation={chat} branchSource={branchSource}
          onTitle={dock ? undefined : updateTimelineTitle} subscribeTimeline={subscribeTimeline}
          onMissing={dock ? () => selectDock('') : chat.temporary ? () => choose('chat') : clearActive}
          goHome={() => choose('chat')} openConversation={(id, opening) => choose('chat', id, opening)} openChatSearch={openChatSearch}
          catalog={catalog} choice={modelChoice} changeModel={changeModel} modelSave={modelSave} refreshCatalog={refreshCatalog} report={report}
          project={dock ? dockProject : project} draft={dock ? undefined : mainChatDraft} activity={activities.get(chat.id)} pageActive={page === 'chat' || dock} chatOpen={chatOpen} speechCache={speechCache}
          claraTopbar={mobileClara ? claraTopbar : null} viewPlans={chat.clara ? viewPlans : undefined}
          shareFace={shareChatFace} sidebarFaceVisible={sidebarFaceVisible}
          dock={dock} dockPlaceholder={dock ? dockPlaceholder : undefined} filePath={filePath} knowledgeContext={dock ? dockMessageContext : chatKnowledgeContext?.id === chat.id ? chatKnowledgeContext.context : undefined}
          knowledgePending={viewer.id ? !viewer.node || viewer.dirty : dock && !!dockTarget?.dirty}
          onActivity={dock ? () => expandDock(true) : undefined}
          onKnowledgeChange={() => refreshKnowledgeDirectory()}
          visible={foreground && !drawer && !search && chatOpen && (chat.temporary || currentChat === chat.id)} markRead={markRead} /> :
        dock ? <div className="knowledge-chat-draft">{dockChat.selectedId === undefined
          ? <p className="knowledge-chat-loading" role="status">正在读取聊天…</p>
          : <div className="home-compose">{homeComposer}</div>}</div> :
        active ? <div className="empty-main"><p>{workspaceReady ? '会话已不存在' : '正在读取会话'}</p>
          <button className="chip" onClick={() => choose('chat')}>返回主页</button></div> :
          ordinaryHome ? <ChatHome {...homeGreeting}>{homeComposer}</ChatHome> :
          <>
            <section className="home temporary-home">
              {temporaryMode && <div className="temporary-intro">
                <h1>临时聊天</h1>
                <p>离开或刷新时，未保存的临时聊天将结束。</p>
              </div>}
              <div className="home-compose">{homeComposer}</div>
            </section>
            {temporaryMode && <p className="temporary-retention">未保存的临时聊天闲置满 24 小时后，服务器会定期清理聊天记录。</p>}
          </>}</KnowledgeChatWindow>}
      </ComposerEnvironment>
      <WorkspaceUploads />
    </main>
    <ReplyNotices notices={notices} conversations={conversations} open={id => choose('chat', id)} dismiss={dismiss} />
    {renameItem && <Dialog title="重命名会话" close={()=>setRenameItem(undefined)}><form className="work-form" onSubmit={event=>{
      event.preventDefault()
      const title=String(new FormData(event.currentTarget).get('title'))
      void api.updateConversation({id:renameItem.id,title}).then(()=>setRenameItem(undefined)).catch(report)
    }}><input aria-label="会话名称" name="title" defaultValue={renameItem.title} required maxLength={120} /><button className="primary">保存</button></form></Dialog>}
    {search && <ChatSearch conversations={conversations} projects={projects?.groups ?? []} close={() => setSearch(false)}
      openConversation={id => choose('chat', id)} openProject={newProjectChat} openSpace={openSpace}
      openFolder={openLibraryFolder} />}
  </div></SharedClaraFaceProvider></PersonalAgentNameContext>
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
type ComposerPlanMode = {enabled?: boolean; toggle: (enabled: boolean) => void; disabled?: boolean; canPause?: boolean}

function planModeCommand(plan: ComposerPlanMode & {enabled: boolean}): ComposerCommand {
  return {
    id: 'plan-mode', name: plan.enabled ? (plan.canPause ? '关闭计划模式并暂停' : '关闭计划模式') : '开启计划模式',
    icon: Lightbulb, aliases: plan.enabled ? ['/agent'] : ['/plan'], disabled: plan.disabled, run: () => plan.toggle(!plan.enabled),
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

function DesktopSharedComposer(props: DesktopComposerProps) {
  return <Composer {...props} knowledgeEnabled={false} />
}

type ComposerUploadRequest = {controller: AbortController; files: Map<string, 'queued' | 'active' | 'removed'>}
const ComposerEnvironment = React.createContext({mobile: false, visible: false, asr: false})

function Composer({ personal = false, onSend, busy, placeholder, reply, clearReply, stop, stopLabel = '停止回复', stopping = false, sleeping = false, allowFollowups = !!stop, forceQueue = false, catalog, choice, changeModel, refreshCatalog, report, plan, planPrompt, commands = [], openChatSearch, focusRequest, conversationId, queue, setQueue, queueReceipt, project, knowledgeEnabled = true, filePath, knowledgeContext, knowledgePending = false, suspended = false, questionOpen = false, compact = false, docked = false, planIconOnly = false, onInputActivity, onActionsOpenChange, pageActive = true, visible = true, timelineRevision, contextUsageRevision, localImages, workspaceBar, draft: homeDraftState, draftActions }: {
  personal?: boolean
  draftActions?: React.Ref<DraftActions | null>
  conversationId?: string; queue?: MessageQueue; setQueue?: (queue: MessageQueue) => void; contextUsageRevision?: string
  queueReceipt?: (id: string) => ReceiptText | undefined
  onSend: (text: string, paths: string[], requestId: string, options: ComposerSubmission) => Promise<void>; busy?: boolean; placeholder: string; reply?: ChatMessage;
  clearReply?: () => void; stop?: () => Promise<void>; stopLabel?: string; stopping?: boolean; sleeping?: boolean; allowFollowups?: boolean; forceQueue?: boolean
  catalog?:ListModelsResponse; choice:ModelChoice; changeModel:(choice:ModelChoice)=>Promise<void>; refreshCatalog:()=>void; report:ErrorHandler
  plan?: ComposerPlanMode; commands?: readonly ComposerCommand[]; openChatSearch: () => void
  planPrompt?: React.ReactNode; focusRequest?: number; compact?: boolean; project?: SidebarGroup; knowledgeEnabled?: boolean
  filePath?:string; knowledgeContext?: KnowledgeChatReference; knowledgePending?: boolean
  suspended?: boolean; questionOpen?: boolean; docked?: boolean; planIconOnly?: boolean
  onInputActivity?: (active: boolean) => void; onActionsOpenChange?: (open: boolean) => void; pageActive?: boolean; visible?: boolean; timelineRevision?: bigint
  localImages?: DesktopComposerProps['localImages']
  workspaceBar?: (onOpen: () => void, busy: boolean) => React.ReactNode
  draft?: HomeComposerDraft
}) {
  const [value, setValue] = useState(homeDraftState?.text ?? '')
  const {appearance, composer: composerPreference, ready: preferencesReady}=usePreferences()
  const modes = runtimeModes(composerPreference, personal)
  const punctuation=useSmartPunctuation(appearance.smartPunctuation,value=>{requestId.current='';setValue(value)})
  const [sending, setSending] = useState(false)
  const [attachments, setAttachments] = useState<ComposerAttachment[]>(homeDraftState?.attachments ?? [])
  const [attachmentPreviewPath, setAttachmentPreviewPath] = useState<string>()
  const projectFolder = project?.folderPath ?? ''
  const projectReady = !project || !!projectFolder
  const knowledgeAccess = knowledgeEnabled
  const requestId = useRef(homeDraftState?.retry?.requestId ?? '')
  const submission = useRef<{draftKey: string; modeKey: string; contextQueue: boolean; knowledgeContext?: KnowledgeChatReference}>(
    homeDraftState?.retry ? {...homeDraftState.retry, contextQueue: false} : undefined,
  )
  const [acting, setActing] = useState(false)
  const actionLock = useRef(false)
  const queueRequest = useRef<{key:string;id:string;version:bigint} | undefined>(undefined)
  const observedTimelineRevision = useRef(timelineRevision)
  const sendLock = useRef(false)
  const [altHeld, setAltHeld] = useState(false)
  const [restoredReply, setRestoredReply] = useState<string>()
  const [restoredQuestion, setRestoredQuestion] = useState<{id: string; quote: string}>()
  const [restoredKnowledgeContext, setRestoredKnowledgeContext] = useState<KnowledgeChatReference>()
  const [confirmation, setConfirmation] = useState<{version: bigint; count: number}>()
  const [pendingWithdrawal, setPendingWithdrawal] = useState<string>()
  const focusAfterWithdrawal = useRef(false)
  const [uploading, setUploading] = useState(false)
  const [pendingUploads, setPendingUploads] = useState<ComposerAttachment[]>([])
  const uploadRequest = useRef<ComposerUploadRequest | null>(null)
  const [draggingFiles, setDraggingFiles] = useState(false)
  const input = useRef<HTMLTextAreaElement>(null)
  const composing = useRef(false)
  const uploader = useRef<HTMLInputElement>(null)
  const [actionSearch, setActionSearch] = useState<ComposerSearch>()
  const addMenu = actionSearch !== undefined
  const inputValue = actionSearch?.text ?? value
  const [skills,setSkills]=useState<Pick<Skill,'name'|'path'>[]>(homeDraftState?.skills ?? [])
  const [knowledge,setKnowledge]=useState<KnowledgeSelection[]>(homeDraftState?.knowledge ?? [])
  const actions=useRef<ComposerActionsHandle>(null)
  const modelPicker = useRef<ModelPickerHandle>(null)
  const hideComposer = !stopping && questionOpen
  const environment = React.useContext(ComposerEnvironment)
  const dictationActive = environment.asr && environment.visible && pageActive && !hideComposer && !suspended
  const selection = useRef<{start: number; end: number; send: boolean}>(undefined)
  const dictation = useDictation({
    active: dictationActive, report,
    onResult(text, send) {
      const range = selection.current
      if (!range) return
      requestId.current = ''
      setValue(value.slice(0, range.start) + text + value.slice(range.end))
      const caret = range.start + text.length
      selection.current = {start: caret, end: caret, send}
    },
  })
  const dictating = dictation.phase !== 'idle'
  const draftLocked = sending || acting || dictating
  const previewedAttachment = attachmentPreviewPath && pageActive
    ? attachments.find(file => file.path === attachmentPreviewPath) : undefined
  const canEditAttachments = pageActive && !suspended && !hideComposer && !draftLocked && !confirmation && !pendingWithdrawal && projectReady
  React.useImperativeHandle<DraftActions | null, DraftActions | null>(draftActions, () => canEditAttachments ? {
    append(text: string) {
      requestId.current = ''
      setActionSearch(undefined)
      setValue(current => current ? current + '\n' + text : text)
      input.current?.focus({preventScroll: true})
    },
  } : null, [canEditAttachments])
  const canDictate = dictationActive && canEditAttachments && !addMenu && !uploading && !busy && !stopping && !previewedAttachment
  const canAddAttachments = canEditAttachments && !uploading && (!localImages || attachments.length < maxDesktopComposerAttachments)
  const inputActivity = useInputActivity(onInputActivity, visible && !suspended && !hideComposer && !addMenu && !sending && !acting)
  const [filePicker,setFilePicker]=useState(false)
  const [knowledgePicker,setKnowledgePicker]=useState(false)
  const composer=useRef<HTMLFormElement>(null)
  const dismissFromEffect = useEffectEvent(() => dismissActions())
  useLayoutEffect(() => () => uploadRequest.current?.controller.abort(), [])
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
  useLayoutEffect(() => {
    if (!homeDraftState) return
    Object.assign(homeDraftState, {text: value, attachments, skills, knowledge})
    if (!requestId.current) homeDraftState.retry = undefined
  }, [homeDraftState, value, attachments, skills, knowledge])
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
  useComposerLayout(composer, input, inputValue, compact && !dictating, suspended || hideComposer)
  function startDictation() {
    const field = input.current
    if (!field || !canDictate || composing.current || sendLock.current || actionLock.current) return
    modelPicker.current?.close()
    selection.current = {start: field.selectionStart, end: field.selectionEnd, send: false}
    field.blur()
    dictation.start()
  }
  const dictationShortcut = useEffectEvent((event: KeyboardEvent) => {
    const escape = event.key === 'Escape' && dictating
    const start = canDictate && event.ctrlKey && event.shiftKey && !event.metaKey && !event.altKey && event.code === 'KeyD'
    if (!escape && !start) return
    if (event.defaultPrevented || event.isComposing || composing.current || event.repeat ||
      document.querySelector('dialog[open], [role="menu"]')) return
    if (escape) {
      event.preventDefault()
      event.stopPropagation()
      if (dictation.phase === 'starting') dictation.cancel()
      else dictation.finish(false)
      return
    }
    if (event.target !== input.current && event.target instanceof HTMLElement &&
      (event.target.isContentEditable || event.target.matches('input, textarea, select'))) return
    event.preventDefault()
    startDictation()
  })
  useEffect(() => {
    if (!dictationActive) return
    window.addEventListener('keydown', dictationShortcut, true)
    return () => window.removeEventListener('keydown', dictationShortcut, true)
  }, [dictationActive])
  const sendDictation = useEffectEvent(() => void send())
  useLayoutEffect(() => {
    if (dictating || !selection.current) return
    const {start, end, send} = selection.current
    selection.current = undefined
    if (!dictationActive) return
    input.current?.focus({preventScroll: true})
    input.current?.setSelectionRange(start, end)
    if (send) sendDictation()
  }, [dictating, dictationActive])
  useEffect(() => {
    if (suspended || hideComposer || !pageActive) dismissFromEffect()
  }, [suspended, hideComposer, pageActive])
  useEffect(() => {
    if (!projectReady || suspended || questionOpen) setFilePicker(false)
    if (suspended || questionOpen) setConfirmation(undefined)
  }, [projectReady, suspended, questionOpen])
  useEffect(() => {
    if (!knowledgeAccess || suspended || questionOpen) setKnowledgePicker(false)
  }, [knowledgeAccess, suspended, questionOpen])
  useEffect(() => {
    if (reply) setRestoredQuestion(undefined)
  }, [reply])
  useLayoutEffect(() => {
    observedTimelineRevision.current = timelineRevision
    setRestoredReply(undefined)
    setRestoredQuestion(undefined)
    if (!homeDraftState) requestId.current = ''
  }, [homeDraftState, timelineRevision])
  useEffect(() => {
    if (forceQueue || stopping) setConfirmation(undefined)
  }, [forceQueue, stopping])
  useEffect(() => {
    if (!pageActive || suspended || hideComposer) setPendingWithdrawal(undefined)
  }, [pageActive, suspended, hideComposer])
  useEffect(() => {
    if (attachmentPreviewPath && !previewedAttachment) setAttachmentPreviewPath(undefined)
  }, [attachmentPreviewPath, previewedAttachment])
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
  function addLibraryFiles(files: ComposerAttachment[]) {
    if (!canEditAttachments || uploading || uploadRequest.current || sendLock.current || actionLock.current) return
    const accepted = composerLibraryBatch(files, attachments)
    if (!accepted.length) return
    requestId.current = ''
    setAttachments([...attachments, ...accepted])
  }
  function removeAttachment(file: ComposerAttachment, button?: HTMLButtonElement) {
    if (button?.matches(':focus-visible') && composer.current) {
      const buttons = Array.from(composer.current.querySelectorAll<HTMLButtonElement>('.composer-file-remove:enabled'))
      const index = buttons.indexOf(button)
      const next = buttons[index + 1] ?? buttons[index - 1] ?? input.current
      next?.focus()
    }
    const files = uploadRequest.current?.files
    const status = files?.get(file.path)
    if (status) {
      if (status === 'queued') files?.delete(file.path)
      if (status === 'active') files?.set(file.path, 'removed')
      setPendingUploads(items => items.filter(item => item.path !== file.path))
      return
    }
    requestId.current = ''
    setAttachments(items => items.filter(item => item.path !== file.path))
    if (localImages) localImages.discard(file.path)
    else if (file.staged) void discardConversationUpload(file.path).catch(report)
  }
  async function addFiles(files: File[], keepActionsOpen = false) {
    if (!files.length || !canEditAttachments || sendLock.current || actionLock.current) return
    if (uploading || uploadRequest.current) {
      report(new DisplayError('附件正在上传，请稍后再添加'))
      return
    }
    const desktopBatch = localImages ? desktopComposerAttachmentBatch(files, attachments.length) : undefined
    if (desktopBatch?.skipped) report(new DisplayError(`每条消息最多添加 ${maxDesktopComposerAttachments} 个附件，${desktopBatch.skipped} 个文件未添加`))
    const accepted = desktopBatch?.accepted ?? files
    if (!accepted.length) return

    const uploads = accepted.map(file => {
      const name = composerAttachmentName(file)
      const directory = localImages ? '' : 'pending:'+crypto.randomUUID()
      const attachment: ComposerAttachment = localImages ? {name, path: ''} : {
        name, path: `${directory}/${name}`, staged: true, mime: file.type,
        image: composerAttachmentKind(name, file.type) === 'image' ? file : undefined,
      }
      return {file, attachment}
    })
    const request: ComposerUploadRequest = {controller: new AbortController(), files: new Map()}
    const {signal} = request.controller
    uploadRequest.current = request
    if (addMenu && !keepActionsOpen) closeActions()
    if (!localImages) {
      uploads.forEach(({attachment}) => request.files.set(attachment.path, 'queued'))
      setPendingUploads(uploads.map(({attachment}) => attachment))
    }
    setUploading(true)
    try {
      for (const {file, attachment} of uploads) {
        if (signal.aborted) break
        const {name, path: pendingPath} = attachment
        if (!localImages) {
          if (!request.files.has(pendingPath)) continue
          request.files.set(pendingPath, 'active')
        }
        let stagedPath = ''
        try {
          const prepared = await prepareImageUpload(file, localImages ? 'desktop-chat' : 'cloud-chat', signal, !!localImages)
          if (signal.aborted || request.files.get(pendingPath) === 'removed') continue
          const uploadName = composerAttachmentName(prepared)

          const uploadedPath = await (localImages ? localImages.upload(prepared, signal) : uploadChatFile(prepared, signal).then(file=>file.path))
          if (!localImages) stagedPath = uploadedPath
          if (signal.aborted || request.files.get(pendingPath) === 'removed') {
            localImages?.discard(uploadedPath)
            continue
          }
          requestId.current = ''
          const uploaded: ComposerAttachment = localImages ? {name: uploadName, path: uploadedPath} : {
            name: uploadName, path: uploadedPath, staged: true, mime: prepared.type,
            image: composerAttachmentKind(uploadName, prepared.type) === 'image' ? prepared : undefined,
          }
          setAttachments(items => [...items, uploaded])
        } catch (reason) {
          if (!signal.aborted && request.files.get(pendingPath) !== 'removed') {
            report(new DisplayError(`无法上传「${name}」。${errorMessage(reason) || '请重试'}`))
          }
        } finally {
          if (!localImages) {
            if (stagedPath && (request.files.get(pendingPath) === 'removed' || signal.aborted)) {
              void discardConversationUpload(stagedPath).catch(reason => {if (!signal.aborted) report(reason)})
            }
            request.files.delete(pendingPath)
            if (!signal.aborted) setPendingUploads(items => items.filter(item => item.path !== pendingPath))
          }
        }
      }
    } finally {
      uploadRequest.current = null
      if (!signal.aborted) setUploading(false)
    }
  }
  const hasContent = !!value.trim() || attachments.length > 0 || skills.length > 0
  const hasDraft = hasContent || knowledge.length > 0
  usePwaUpdateGuard({
    dirty: hasDraft || !!value || !!reply || !!restoredReply || !!restoredQuestion || !!restoredKnowledgeContext,
    busy: draftLocked || uploading || !!pendingWithdrawal,
    autoBlocked: addMenu || draggingFiles,
  })
  const blockedProjectInput = !!projectFolder && attachments.some(file =>
    !file.path.startsWith(projectFolder + '/') && !file.path.startsWith('/mnt/files/'))
  const queuePaused = !!queue?.paused && !!queue.messages.length
  const followup = allowFollowups || queuePaused
  const draft = useMemo(() => ({
    draft: value, skills, replyTo: restoredReply ?? reply?.id, withdrawnMessageId: reply ? undefined : restoredQuestion?.id,
    ...(knowledge.length ? {knowledgeReferences:knowledge.map(({spaceId,pageId}) => ({spaceId,pageId}))} : {}),
    knowledgeContext: restoredKnowledgeContext ?? knowledgeContext,
  }), [value, skills, restoredReply, reply, restoredQuestion, knowledge, restoredKnowledgeContext, knowledgeContext?.spaceId, knowledgeContext?.pageId])
  const paths = useMemo(() => attachments.map(file => file.path), [attachments])
  const draftKey = useMemo(() => JSON.stringify({...draft, knowledgeContext:restoredKnowledgeContext, paths, modelSelection:choice}), [draft, restoredKnowledgeContext, paths, choice])
  const retryContextQueue = !!requestId.current && submission.current?.draftKey === draftKey && submission.current.contextQueue
  const queueOnly = forceQueue || retryContextQueue
  const queueSchedulingBlocked = forceQueue || stopping
  const sendReady = !stopping && !suspended && !hideComposer && !busy && !knowledgePending && !uploading && projectReady && !blockedProjectInput &&
    (knowledgeAccess || !knowledge.length) && preferencesReady
  const canSend = sendReady && hasContent && !dictating
  function sendMode(invert: boolean) {
    if (queueOnly) return 'queue'
    if (!followup) return 'steer'
    const mode = composerPreference.followupMode || 'steer'
    return invert ? mode === 'steer' ? 'queue' : 'steer' : mode
  }
  const currentSendMode = sendMode(altHeld)
  const wakeOnSend = sleeping && sendReady && !queuePaused && currentSendMode === 'steer'
  const inputPlaceholder = actionSearch
    ? actionSearch.priority === 'knowledge' ? '查找 Wiki 页面或空间' : docked && actionSearch.priority === 'default' ? placeholder : '搜索操作和技能'
    : wakeOnSend ? '发送消息唤醒 Clara' : plan?.enabled ? '描述你的任务以生成计划…' : placeholder
  useEffect(() => {
    const key = (event: KeyboardEvent) => setAltHeld(event.altKey)
    const reset = () => setAltHeld(false)
    window.addEventListener('keydown',key)
    window.addEventListener('keyup',key)
    window.addEventListener('blur',reset)
    return () => {window.removeEventListener('keydown',key);window.removeEventListener('keyup',key);window.removeEventListener('blur',reset)}
  }, [])
  function queueAction(action: QueueAction, item?: QueuedMessage) {
    if (action === 'withdraw' && uploadRequest.current) return
    if (action === 'withdraw' && item && (hasDraft || reply || restoredReply || restoredQuestion)) {
      if (!actionLock.current && !sendLock.current) setPendingWithdrawal(item.id)
      return
    }
    void updateQueue(action, item?.id).catch(report)
  }

  async function updateQueue(action: QueueAction, messageId?: string) {
    if (!conversationId || !queue || actionLock.current || sendLock.current) return
    if (action === 'withdraw' && uploadRequest.current) return
    if (queueSchedulingBlocked && (action === 'resume' || action === 'steer')) return
    const revision = observedTimelineRevision.current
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
        const currentRevision = observedTimelineRevision.current === revision
        setValue(item.draft)
        setAttachments(item.attachments.map(({path,name,directory}) => ({path,name,directory})))
        setSkills(item.skills)
        setKnowledge(item.knowledgeReferences.map(({spaceId,pageId}) => ({spaceId,pageId,title:pageId ? 'Wiki 页面' : 'Wiki 空间'})))
        setRestoredKnowledgeContext(item.knowledgeContext)
        clearReply?.()
        setRestoredReply(currentRevision && item.replyTo ? item.replyTo : undefined)
        setRestoredQuestion(currentRevision && item.questionQuote ? {id: item.id, quote: item.questionQuote} : undefined)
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
  function stopReply() {
    if (!stop || stopping || actionLock.current || sendLock.current) return
    void stop()
  }
  async function send(invert = false, resolution?: 'keep' | 'clear', requestedMode?: 'queue') {
    if (!canSend || (addMenu && !requestedMode) || sendLock.current || actionLock.current || uploadRequest.current) return
    const queueAction = queueOnly || requestedMode ? undefined : resolution
    const mode = queueAction ? 'steer' : requestedMode ?? sendMode(invert)
    if (mode === 'steer' && queuePaused && !queueAction) {
      setConfirmation({version:queue!.version,count:queue!.messages.length})
      return
    }
    const queueVersion = queueAction ? confirmation?.version : undefined
    const modeKey = JSON.stringify([mode, queueAction, String(queueVersion ?? '')])
    if (!requestId.current || submission.current?.draftKey !== draftKey || submission.current.modeKey !== modeKey ||
        homeDraftState && homeDraftState.retry?.requestId !== requestId.current) {
      requestId.current = ''
      submission.current = {draftKey, modeKey, contextQueue:queueOnly, knowledgeContext:draft.knowledgeContext}
    }
    const options: ComposerSubmission = {...draft, knowledgeContext:submission.current?.knowledgeContext, mode, queueAction, queueVersion}
    requestId.current ||= crypto.randomUUID()
    if (homeDraftState) homeDraftState.retry = {requestId: requestId.current, draftKey, modeKey, knowledgeContext: options.knowledgeContext}
    sendLock.current=true
    inputActivity.clear()
    setSending(true)
    const text = [...skills.map(skill => `使用技能「${skill.name}」（${skill.path}）。`), value].filter(Boolean).join('\n\n')
    try {
      await onSend(text, filePath ? [...new Set([...paths,filePath])] : paths, requestId.current, options)
      if (homeDraftState) clearHomeComposerDraft(homeDraftState)
      setValue('');setAttachments([]);setSkills([]);setKnowledge([]);setRestoredReply(undefined);setRestoredQuestion(undefined);setRestoredKnowledgeContext(undefined);requestId.current='';setConfirmation(undefined)
    } catch (reason) {
      if (ConnectError.from(reason).code === Code.Aborted || ConnectError.from(reason).code === Code.FailedPrecondition) {
        setConfirmation(undefined)
        if (conversationId) void api.getMessageQueue({id:conversationId}).then(result => {if(result.queue)setQueue?.(result.queue)}).catch(() => {})
      }
    } finally {sendLock.current=false;setSending(false)}
  }
  const planEnabled = plan?.enabled ?? (composerPreference.defaultPlanMode !== false)
  const planCommand = plan && planModeCommand({...plan, enabled: planEnabled,
    disabled: plan.disabled || (!plan.canPause && busy) || sending || acting})
  const compactPlanButton = docked || planIconOnly
  const planButton = planCommand && <TooltipButton className="composer-plan-mode" data-icon-only={compactPlanButton || undefined}
    label="计划模式" tooltip={planCommand.name} aria-pressed={planEnabled} disabled={planCommand.disabled}
    onClick={() => {dismissActions();input.current?.focus();planCommand.run()}}>
    <Lightbulb aria-hidden="true" fill={planEnabled ? 'currentColor' : 'none'} />{!compactPlanButton && '计划'}
  </TooltipButton>
  const menuCommands: ComposerCommand[] = []
  if (planCommand && (actionSearch?.priority === 'commands' || actionSearch?.queryCharacters.some(Boolean))) menuCommands.push(planCommand)
  menuCommands.push(...commands,
    {id: 'model', name: '选择模型', icon: Brain, aliases: ['设置模型和推理强度', '/model'], run: () => modelPicker.current?.open()},
    {id: 'search-chat', name: '搜索聊天', icon: SearchIcon, aliases: ['查找并继续已有聊天', '/resume'], run: openChatSearch},
  )
  if (stop) menuCommands.push({id: 'stop', name: stopLabel, icon: StopIcon, aliases: ['停止当前操作', '/cancel'], disabled: stopping || acting || sending, run: stopReply})
  if ((followup || queueOnly) && hasContent) menuCommands.push({
    id: 'queue-draft', name: '排队发送草稿', icon: List, aliases: ['把当前草稿加入消息队列', '/follow'],
    disabled: !canSend || sending || acting, run: () => void send(false, undefined, 'queue'),
  })
  if (queuePaused) menuCommands.push({id: 'resume-queue', name: '继续队列', icon: Play, aliases: ['处理已排队的消息'],
    disabled: queueSchedulingBlocked, run: () => queueAction('resume'),
  })
  const buttonLabel = stopping ? '正在停止'
    : localImages && stop ? stopLabel
    : hasContent ? currentSendMode === 'queue' ? '排队发送' : '发送消息'
    : stop ? stopLabel : queuePaused ? '继续队列' : '发送消息'
  const sendShortcut = !stopping && hasContent && followup && !queueOnly
  return <>
  {previewedAttachment && <OpenFilePreview key={previewedAttachment.path} file={previewedAttachment}
    close={() => setAttachmentPreviewPath(undefined)} report={report} />}
  {!suspended && <>{!questionOpen && planPrompt}
  {queue && !hideComposer && <ComposerQueue queue={queue} busy={draftLocked} withdrawalBlocked={uploading} schedulingBlocked={queueSchedulingBlocked} receipt={queueReceipt} action={queueAction} report={report} />}
  {conversationId && <span className="composer-stop-status" role="status">{stopping ? buttonLabel : ''}</span>}
  {!hideComposer && workspaceBar?.(() => {
    modelPicker.current?.close()
    dismissActions()
  }, draftLocked || uploading)}
  <form ref={composer} className="composer" data-compact={compact && !dictating} data-dictating={dictating || undefined}
    data-actions-open={addMenu} data-file-drag={draggingFiles && canAddAttachments} hidden={hideComposer}
    onSubmit={event => {event.preventDefault(); void send()}}
    onDragOver={event => {
      if (!event.dataTransfer.types.includes('Files')) return
      event.preventDefault()
      event.dataTransfer.dropEffect = 'copy'
      setDraggingFiles(true)
    }}
    onDragLeave={event => {
      if (event.relatedTarget instanceof Node && event.currentTarget.contains(event.relatedTarget)) return
      setDraggingFiles(false)
    }}
    onDrop={event => {
      setDraggingFiles(false)
      const files = transferFiles(event.dataTransfer)
      if (!files.length && !event.dataTransfer.types.includes('Files')) return
      event.preventDefault()
      void addFiles(files)
    }}>
    {(reply || restoredReply || restoredQuestion) && <div className="quote-preview"><Reply /><span>{reply ? messageDisplayText(reply).slice(0, 120) : restoredQuestion?.quote ?? '引用原消息'}</span><IconButton label="取消引用" disabled={draftLocked} onClick={() => {clearReply?.();setRestoredReply(undefined);setRestoredQuestion(undefined);requestId.current=''}}><X /></IconButton></div>}
    {!localImages && <span className="composer-upload-announcement" role="status">{pendingUploads.length ? '正在上传附件…' : ''}</span>}
    {(attachments.length > 0 || pendingUploads.length > 0 || skills.length > 0 || knowledge.length > 0 || localImages && uploading) &&
      <div className={localImages ? 'composer-attachments' : 'composer-attachments cloud-composer-attachments'}>
        {localImages ? attachments.map(file => <div className="attachment-chip" key={file.path}>
          <FileIcon /><span>{file.name}</span><IconButton label={'移除 ' + file.name} disabled={draftLocked}
            onClick={() => removeAttachment(file)}><X /></IconButton>
        </div>) : (attachments.length > 0 || pendingUploads.length > 0) &&
          <ul className="composer-file-cards" role="list" aria-label="附件">
            {[...attachments, ...pendingUploads].map((file, index) => <ComposerAttachmentCard key={file.path} file={file}
              uploading={index >= attachments.length} disabled={draftLocked} onRemove={button => removeAttachment(file, button)}
              onPreview={button => {
                button.focus({preventScroll: true})
                setAttachmentPreviewPath(file.path)
              }} />)}
          </ul>}
        {skills.map(skill => <span className="attachment-chip" key={skill.path}>
          <span>{skill.name}</span><IconButton label={'移除技能 ' + skill.name} disabled={draftLocked} onClick={() => {setSkills(items => items.filter(item => item.path !== skill.path));requestId.current=''}}><X /></IconButton>
        </span>)}
        {knowledge.map(reference => <span className="attachment-chip" key={reference.spaceId + ':' + reference.pageId}>
          <StackIcon /><span>{reference.title}</span><IconButton label={'移除 Wiki 引用 ' + reference.title} disabled={draftLocked}
            onClick={() => {setKnowledge(items => items.filter(item => item !== reference));requestId.current=''}}><X /></IconButton>
        </span>)}
        {localImages && uploading && <span className="composer-upload-status" role="status">正在上传附件…</span>}
      </div>}
    {!projectReady && <p className="subtle" role="status">请在项目设置中选择工作文件夹。</p>}
    {blockedProjectInput && <p className="subtle" role="status">请移除工作文件夹以外的资料库文件。</p>}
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
      ref={input} readOnly={draftLocked} hidden={dictating && !value} value={inputValue} rows={1}
      placeholder={inputPlaceholder}
      aria-label={placeholder}
      onPaste={event => {
        const files = transferFiles(event.clipboardData)
        if (!files.length) return
        const hasText = !!event.clipboardData.getData('text/plain')
        if (!hasText) event.preventDefault()
        void addFiles(files, hasText)
      }}
      onChange={event => {
        const {value: text, selectionStart} = event.currentTarget
        const {data, inputType, isComposing} = event.nativeEvent as InputEvent
        const wikiTrigger = data === '@' && knowledgeAccess && knowledge.length < 10 &&
          (selectionStart === 1 || /\s/.test(text[selectionStart - 2]))
        if (!localImages && (inputType === 'insertText' || inputType === 'insertCompositionText') && !isComposing && !composing.current &&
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
        if (dictating || composing.current || event.nativeEvent.isComposing) return
        if(addMenu) {actions.current?.keyDown(event);return}
        if(punctuation.onKeyDown(event)) {
          inputActivity.pulse()
          return
        }
        if(event.key === 'Enter' && !event.shiftKey) {event.preventDefault();void send(event.altKey)}
      }} />
    {dictating ? <DictationBar dictation={dictation} canSend={sendReady && !(localImages && stop)} /> : <div className="composer-tools">
      <div className="composer-start-tools">
        {localImages ? <IconButton label="添加图片" disabled={busy || !canAddAttachments}
          onClick={() => uploader.current?.click()}><ComposerPlusIcon /></IconButton> :
        <div className="add-anchor"><IconButton label="添加内容" disabled={sending || acting} aria-expanded={addMenu} aria-haspopup="listbox" onClick={()=>{
          if (addMenu) dismissActions()
          else {
            modelPicker.current?.close()
            setActionSearch(startComposerSearch(value))
          }
          input.current?.focus()
        }}><ComposerPlusIcon /></IconButton></div>}
        {!compactPlanButton && planButton}
      </div>
      <input type="file" hidden multiple ref={uploader} accept={localImages?.accept} onChange={event => {
        const files = Array.from(event.currentTarget.files ?? [])
        event.currentTarget.value = ''
        void addFiles(files)
      }} />
      <span className="composer-spacer" />
      <div className="composer-model-tools">
        {preferencesReady && composerPreference.showContextUsage !== false && pageActive && visible && !hideComposer && !suspended &&
          <ComposerContextUsage conversation={conversationId} choice={choice} revision={contextUsageRevision}
            homeLimit={conversationId ? undefined : catalog?.models.find(item => item.alias === (choice.alias || catalog.defaultAlias))?.contextWindow}
            onPin={() => {modelPicker.current?.close();dismissActions()}} />}
        {compactPlanButton && planButton}
        <ModelPicker key={`${modes.ultra}-${modes.persistent}`} modes={modes} ref={modelPicker} catalog={catalog} choice={choice} change={changeModel} refresh={refreshCatalog}
          iconOnly={docked || (compact && environment.mobile && environment.asr)}
          onTriggerOpen={() => dismissActions()} />
        {environment.asr && <TooltipButton className="icon composer-mic" label="听写" shortcut="Ctrl + Shift + D"
          aria-keyshortcuts="Control+Shift+D" side="above" disabled={!canDictate} onClick={startDictation}><Mic /></TooltipButton>}
      </div>
      <TooltipButton className="send" label={buttonLabel} side="above"
        data-stopping={stopping || undefined}
        data-sync-pending={!stopping && hasContent && knowledgePending ? true : undefined}
        tooltip={sendShortcut ? `${buttonLabel} · 切换${currentSendMode === 'queue' ? '引导' : '排队'}` : buttonLabel}
        shortcut={sendShortcut ? 'Alt' : undefined}
        disabled={stopping || addMenu || sending || acting || (!(localImages && stop) && (hasContent ? !canSend : !stop && (!queuePaused || queueSchedulingBlocked)))}
        onClick={event => {if(localImages && stop)void stopReply();else if(hasContent)void send(event.altKey);else if(stop)void stopReply();else if(queuePaused)queueAction('resume')}}>
        {stopping ? <LoaderCircle size={18} aria-hidden="true" /> : (localImages || !hasContent) && stop ? <StopIcon /> : !hasContent && queuePaused ? <Play size={20} fill="currentColor" /> : <ArrowUpIcon />}
      </TooltipButton>
    </div>}
    {actionSearch && !hideComposer && pageActive && <ComposerActions filesLabel={projectFolder ? '从项目文件夹添加' : '从资料空间添加'} ref={actions} docked={docked} priority={actionSearch.priority} commands={menuCommands} query={actionSearch.queryCharacters.join('')}
      input={input.current} close={closeActions} dismiss={() => dismissActions()} uploadsDisabled={!canAddAttachments}
      pickKnowledge={knowledgeAccess && knowledge.length < 10 ? pickKnowledge : undefined}
      showKnowledgePicker={knowledgeAccess && knowledge.length < 10 ? () => {closeActions();setKnowledgePicker(true)} : undefined}
      upload={()=>{closeActions();uploader.current?.click()}} files={()=>{closeActions();setFilePicker(true)}}
      pick={skill=>{setSkills(items=>items.some(item=>item.path===skill.path)?items:[...items,skill]);requestId.current='';closeActions()}} />}
  </form>
  {confirmation && !queueSchedulingBlocked && !questionOpen && <Dialog title="发送消息？" close={() => {if(!sending)setConfirmation(undefined)}} className="send-confirmation">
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
  {filePicker && projectReady && !questionOpen && (projectFolder
    ? <FilePicker key={projectFolder} root={projectFolder} includeFolders close={() => setFilePicker(false)} pick={addLibraryFiles} />
    : <LibraryFilePicker close={() => setFilePicker(false)} pick={addLibraryFiles} />)}
  {knowledgePicker && knowledgeAccess && !questionOpen && <KnowledgePicker title="从资料空间引用" pick={pickKnowledge} close={() => setKnowledgePicker(false)} />}
  </>}
  </>
}

type FeedbackState = Pick<ChatMessage, 'feedback' | 'feedbackRevision'>
type ClaraReactionState = Pick<ClaraMessageReactionState, 'messageId' | 'userEmoji' | 'claraEmoji' | 'version'>

type Timeline = Pick<GetTimelineResponse, 'messages' | 'turns' | 'hasOlder' | 'queue' | 'contextOperations' | 'turnFiles' | 'timelineRevision' | 'retryTurnId' | 'retryMessageId' | 'editableInput' | 'plan' | 'pendingPlan'> & {
  events: Event[]; pendingQuestions: Event[]; planMode?: boolean; playbackEpoch: number; liveTurns: Set<string>; liveMessages: Set<string>
  connectionEpoch: number; branchAfterMessageSequence?: bigint; oldestPagedSequence?: bigint
  feedbackUpdates: ReadonlyMap<string, FeedbackState>
  recoveryPending: boolean
  heartbeatRunning: boolean
}
type ExecutionSnapshot = Pick<GetTimelineResponse, 'turns' | 'contextOperations'>
type TimelineRefresh = {resolve: (snapshot?: ExecutionSnapshot) => void}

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
  onTitle?: (id: string, value: TimelineTitle) => void, onFace?: (event?: Event) => void) {
  const [timeline, setTimeline] = useState<Timeline>({
    messages: [], turns: [], events: [], pendingQuestions: [], contextOperations: [], hasOlder: false, playbackEpoch: 0, connectionEpoch: 0, liveTurns: new Set(), liveMessages: new Set(),
    turnFiles: [], timelineRevision: 0n, retryTurnId: '', retryMessageId: '', feedbackUpdates: new Map(), recoveryPending: false, heartbeatRunning: false,
  })
  const [online, setOnline] = useState(true)
  const [missing, setMissing] = useState(false)
  const [paging, setPaging] = useState(false)
  const [failedPage, setFailedPage] = useState<{before: bigint; revision: bigint}>()
  const [reactions, setReactions] = useState<ReadonlyMap<string, ClaraReactionState>>(new Map())
  const [requestedRefresh, setRequestedRefresh] = useState<TimelineRefresh>()
  const pendingRefresh = useRef<TimelineRefresh>(undefined)
  const committedOldestPagedSequence = useRef<bigint>(undefined)
  const loading = useRef<AbortController>(undefined)
  const timelineRevision = useRef(0n)
  const updateTitle = useRef(onTitle)
  updateTitle.current = onTitle
  const faceEvents = useRef(onFace)
  faceEvents.current = onFace

  useLayoutEffect(() => {
    committedOldestPagedSequence.current = timeline.oldestPagedSequence
  }, [timeline.oldestPagedSequence])

  function markRecoveryPending() {
    if (!resident) setTimeline(previous => previous.recoveryPending ? previous : {...previous, recoveryPending: true})
  }

  function refreshTimeline() {
    markRecoveryPending()
    return new Promise<ExecutionSnapshot | undefined>(resolve => {
      pendingRefresh.current?.resolve()
      const request = {resolve}
      pendingRefresh.current = request
      setRequestedRefresh(request)
    })
  }

  useEffect(() => () => {
    pendingRefresh.current?.resolve()
    pendingRefresh.current = undefined
  }, [id])

  function mergeReactions(updates: ClaraReactionState[]) {
    if (!updates.length) return
    setReactions(previous => {
      let merged: Map<string, ClaraReactionState> | undefined
      for (const update of updates) {
        if (update.version <= timelineRevision.current) continue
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

  function historicalTurn(turn: Turn) {
    return !resident && turn.continueSequence ? {...turn, continueSequence: 0n} : turn
  }

  useEffect(() => {
    const controller = new AbortController()
    const { signal } = controller
    let cursor = 0n
    let snapshotCursor = 0n
    let subscribed = false
    let queued: Event[] = []
    let flushTimer: number | undefined
    function finishRefresh(snapshot?: ExecutionSnapshot) {
      if (!requestedRefresh || pendingRefresh.current !== requestedRefresh) return
      pendingRefresh.current = undefined
      requestedRefresh.resolve(snapshot)
    }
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
      if ('titlePending' in value) updateTitle.current?.(id, value)
      const revision = value.timelineRevision
      const invalidated = timelineRevision.current !== revision
      if (invalidated) {
        timelineRevision.current = revision
        loading.current?.abort()
      }
      if ('reactions' in value) {
        if (invalidated) setReactions(new Map())
        mergeReactions(value.reactions)
      }
      const recoveredFeedback = new Map<string, FeedbackState>()
      const first = value.messages[0]?.sequence
      const oldest = committedOldestPagedSequence.current
      if ((cursorExpired || (resident && !subscribed)) && !invalidated && oldest !== undefined && first !== undefined) {
        loading.current?.abort()
        let before = first
        while (before > oldest) {
          const page = await (resident ? api.getClaraTimeline : api.getTimeline)({id, before, after: oldest - 1n}, {signal})
          if (signal.aborted) return
          if (page.timelineRevision !== revision || !page.messages.length) break
          for (const message of page.messages) recoveredFeedback.set(message.id, message)
          before = page.messages[0].sequence
        }
      }
      setTimeline(previous => {
        const previousLast = previous.messages.at(-1)?.sequence
        const gap = invalidated || (value.hasOlder && first !== undefined && previousLast !== undefined && first > previousLast)
        const older = first !== undefined && !gap
          ? previous.messages.filter(item => item.sequence < first).map(message => mergeMessageFeedback(message, recoveredFeedback.get(message.id)))
          : []
        const feedbackUpdates = resident && invalidated ? new Map<string, FeedbackState>() : previous.feedbackUpdates
        const previousByID = new Map(previous.messages.map(message => [message.id, message]))
        const messages = value.messages.map(message => mergeMessageFeedback(
          mergeMessageFeedback(message, previousByID.get(message.id)), feedbackUpdates.get(message.id)))
        const freshTurns = new Set(value.turns.map(turn => turn.id))
        const olderTurnIDs = new Set(older.map(message => message.turnId))
        const olderTurns = previous.turns.filter(turn => olderTurnIDs.has(turn.id) && !freshTurns.has(turn.id)).map(historicalTurn)
        const oldEvents = previous.events.filter(event => olderTurnIDs.has(event.turnId) && !freshTurns.has(event.turnId) && !isDraftEvent(event))
        const oldOperations = first !== undefined && !gap
          ? previous.contextOperations.filter(operation => !isActiveContextOperation(operation) && operation.afterMessageSequence < first)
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
            if (!known.has(message.id) || previous.liveMessages.has(message.id)) liveMessages.add(message.id)
          }
        }
        const queueAhead = !!(previous.queue && value.queue && previous.queue.version > value.queue.version)
        return {messages: [...older, ...messages], turns: [...value.turns, ...olderTurns], feedbackUpdates,
          events: mergeEvents(oldEvents, value.process), hasOlder: older.length ? previous.hasOlder : value.hasOlder,
          oldestPagedSequence: gap ? undefined : previous.oldestPagedSequence,
          pendingQuestions: 'pendingQuestions' in value ? value.pendingQuestions : [],
          contextOperations: mergeContextOperations(oldOperations, value.contextOperations),
          queue: queueAhead ? previous.queue : value.queue, planMode: value.planMode,
          plan: 'plan' in value ? value.plan : undefined, pendingPlan: 'pendingPlan' in value ? value.pendingPlan : undefined,
          playbackEpoch: previous.playbackEpoch + (live && !invalidated ? 0 : 1), connectionEpoch: previous.connectionEpoch + (newSubscription ? 1 : 0),
          liveTurns, liveMessages, timelineRevision: revision,
          branchAfterMessageSequence: 'branchAfterMessageSequence' in value ? value.branchAfterMessageSequence : undefined,
          retryTurnId: 'retryTurnId' in value ? value.retryTurnId : '', retryMessageId: 'retryMessageId' in value ? value.retryMessageId : '',
          editableInput: 'editableInput' in value ? value.editableInput : undefined, recoveryPending: !resident && queueAhead,
          heartbeatRunning: 'heartbeatRunning' in value && value.heartbeatRunning,
          turnFiles: 'turnFiles' in value ? mergeTurnFiles(gap ? [] : previous.turnFiles, value.turnFiles) : []}
      })
      snapshotCursor = value.cursor
      if (!subscribed || cursorExpired || invalidated) cursor = snapshotCursor
      return value
    }
    async function watch() {
      let cursorExpired = false
      while (!signal.aborted) {
        let watching = false
        try {
          faceEvents.current?.()
          const current = await snapshot(cursorExpired, true, cursorExpired)
          if (signal.aborted) return
          finishRefresh(current)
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
              faceEvents.current?.(event)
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
            if (event.sequence <= snapshotCursor) continue
            if (smooth && event.kind === 'text.delta') {
              queued.push(event)
              flushTimer ??= window.setTimeout(flush, 33)
              continue
            }
            flush()
            if ((!resident && event.kind === 'tool.boundary') ||
              ['state', 'message', 'mode', 'queue', 'lock', 'plan.changed', 'context.operation', 'conversation.title', 'timeline.regenerated', 'timeline.cleared'].includes(event.kind)) {
              if (event.kind !== 'conversation.title') markRecoveryPending()
              if (!resident || event.kind !== 'lock') await snapshot(true)
            } else {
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
          if (watching && code === Code.FailedPrecondition) {
            flush()
            cursorExpired = true
            continue
          }
          setOnline(false)
          if (code === Code.NotFound) {
            setMissing(true)
            finishRefresh()
            return
          }
          if (code === Code.Unauthenticated || code === Code.PermissionDenied) {
            finishRefresh()
            return
          }
        } finally {
          if (!signal.aborted) faceEvents.current?.()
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
  }, [id, smooth, resident, subscribe, requestedRefresh])

  const oldestSequence = timeline.messages[0]?.sequence
  const historyLoadFailed = failedPage?.before === oldestSequence && failedPage?.revision === timeline.timelineRevision
  async function loadOlder(commitPage: (applyPage: () => void) => void) {
    const before = oldestSequence
    if (!timeline.hasOlder || before === undefined || loading.current) return
    const controller = new AbortController()
    loading.current = controller
    setPaging(true)
    setFailedPage(undefined)
    try {
      const value = await (resident ? api.getClaraTimeline : api.getTimeline)({id, before}, {signal: controller.signal})
      if (controller.signal.aborted || value.timelineRevision !== timelineRevision.current) return
      commitPage(() => {
        if ('reactions' in value) mergeReactions(value.reactions)
        setTimeline(previous => {
          if (previous.messages[0]?.sequence !== before) return previous
          const currentTurns = new Set(previous.turns.map(turn => turn.id))
          const older = value.messages.filter(item => item.sequence < before)
            .map(message => mergeMessageFeedback(message, previous.feedbackUpdates.get(message.id)))
          return {...previous, messages: [...older, ...previous.messages],
            oldestPagedSequence: older[0]?.sequence ?? previous.oldestPagedSequence,
            turns: [...previous.turns, ...value.turns.filter(turn => !currentTurns.has(turn.id)).map(historicalTurn)],
            events: mergeEvents(value.process.filter(event => !isDraftEvent(event)), previous.events),
            contextOperations: mergeContextOperations(value.contextOperations, previous.contextOperations), hasOlder: older.length > 0 && value.hasOlder,
            turnFiles: 'turnFiles' in value ? mergeTurnFiles(value.turnFiles, previous.turnFiles) : []}
        })
      })
    } catch (reason) {
      if (!controller.signal.aborted) {
        setFailedPage({before, revision: timeline.timelineRevision})
        throw reason
      }
    } finally {
      loading.current = undefined
      setPaging(false)
    }
  }
  function setQueue(queue: MessageQueue) {
    setTimeline(previous => {
      if (previous.queue && previous.queue.version > queue.version) return previous
      const recoveryPending = previous.recoveryPending || (!resident && queue.version > (previous.queue?.version ?? 0n))
      return {...previous, queue, recoveryPending}
    })
    if (!resident && queue.version > (timeline.queue?.version ?? 0n)) void refreshTimeline()
  }
  return {...timeline, online, missing, paging, oldestSequence, historyLoadFailed, loadOlder, refreshTimeline, setFeedback, setQueue, reactions, mergeReactions}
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
type StopRequest = {turnId: string} | {contextOperationId: string} | {startingContext: ContextRequest}

function Chat({ conversation, viewPlans, branchSource, onTitle, goHome, openConversation, openChatSearch, catalog, choice, changeModel, modelSave, refreshCatalog, report, project, draft, activity, pageActive, chatOpen, speechCache, visible, markRead, subscribeTimeline, onMissing, claraTopbar, shareFace, sidebarFaceVisible, dock = false, dockPlaceholder, filePath, knowledgeContext, knowledgePending, onActivity, onKnowledgeChange }: {
  conversation: Conversation; goHome: () => void; openConversation: (id:string, opening?: Conversation) => void; catalog?:ListModelsResponse; refreshCatalog:()=>void; report: ErrorHandler
  openChatSearch: () => void
  choice:ModelChoice; changeModel:(choice:ModelChoice)=>Promise<void>; modelSave?:Promise<void>; project?:SidebarGroup; branchSource?:Conversation
  draft?: HomeComposerDraft
  activity?:ConversationActivity; pageActive:boolean; chatOpen:boolean; visible:boolean; markRead:(id:string,sequence:bigint)=>() => void
  speechCache: MessageSpeechCache
  onTitle?: (id: string, value: TimelineTitle) => void
  onMissing: () => void
  claraTopbar: HTMLDivElement | null
  viewPlans?: () => void
  shareFace: boolean
  sidebarFaceVisible: boolean
  subscribeTimeline: TimelineSubscriber
  dock?: boolean; dockPlaceholder?: string; filePath?:string; knowledgeContext?: KnowledgeChatReference; knowledgePending?: boolean; onActivity?: () => void; onKnowledgeChange?: () => void
}) {
  const {reducedMotion, timezone} = usePreferences()
  const personalAgentDetails = useRef<HTMLButtonElement>(null)
  const [inputActive, setInputActive] = useState(false)
  const faceVisible = conversation.clara && (visible || shareFace && sidebarFaceVisible && conversation.avatarPath === defaultPersonalAgentAvatarPath)
  const face = useFaceFeedback(faceVisible)
  const {messages: timelineMessages, turns, events, pendingQuestions, contextOperations, online, missing, hasOlder, paging, loadOlder, queue, setQueue,
    planMode: timelineMode, plan: approvedPlan, pendingPlan, editableInput, recoveryPending, heartbeatRunning,
    oldestSequence, historyLoadFailed, refreshTimeline, setFeedback, liveTurns, liveMessages, playbackEpoch, connectionEpoch, retryTurnId, retryMessageId, timelineRevision, turnFiles, reactions, mergeReactions,
    branchAfterMessageSequence = conversation.branchAfterMessageSequence} =
    useTimeline(conversation.id, !conversation.clara, conversation.clara, subscribeTimeline, onTitle, conversation.clara ? face.receive : undefined)
  useFaceCompletion(turns, connectionEpoch, faceVisible && online, face.complete)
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
  const [panel, setPanel] = useState<false | true | 'activity'>(false)
  const [draftActions, setDraftActions] = useState<DraftActions | null>(null)
  const [expandedPreview, expandPreview] = useState<string>()
  useLayoutEffect(() => {
    if (!chatOpen) expandPreview(undefined)
  }, [chatOpen])
  const activityButton = useRef<HTMLButtonElement>(null)
  const [startAtTop] = useState(conversation.temporary)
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
  const deleteConversation = useDeleteConversationConfirmation()
  const [contextOpen, setContextOpen] = useState(false)
  useEffect(() => {
    if (!pageActive) {
      setConfirmation(undefined)
      setContextOpen(false)
    }
  }, [pageActive])
  const [devices, setDevices] = useState<Device[]>([])
  const [channels, setChannels] = useState<Channel[]>([])
  const {enabled: speechEnabled, active: activeSpeech, toggle: toggleSpeech, stop: stopSpeech} =
    useMessageSpeech(conversation.id, speechCache, report, chatOpen)
  const speakingMessageId = activeSpeech?.messageId
  useLayoutEffect(() => {
    if (speakingMessageId && (!chatOpen || !messages.some(message => message.id === speakingMessageId))) stopSpeech()
  }, [chatOpen, messages, speakingMessageId, stopSpeech])
  const [rename, setRename] = useState(false)
  const [customize,setCustomize]=useState(false)
  const [changingPlan, setChangingPlan] = useState(false)
  const planChange = useRef(false)
  const [branching, setBranching] = useState(false)
  const branchRequest = useRef(false)
  const [retryRevision, setRetryRevision] = useState<bigint>()
  const [continuingTurn, setContinuingTurn] = useState<string>()
  const [editingInput, setEditingInput] = useState<{messageId: string; turnId: string}>()
  const [submittingEdit, setSubmittingEdit] = useState(false)
  const editRequest = useRef<{messageId: string; turnId: string; text: string; requestId: string; selection: ModelChoice}>(undefined)
  const retryInFlight = useRef(false)
  const [locking, setLocking] = useState(false)
  const [focusRequest, setFocusRequest] = useState(0)
  const [contextRequest, setContextRequest] = useState<ContextRequest>()
  const contextRequestRef = useRef<ContextRequest>(undefined)
  const [stopRequest, setStopRequest] = useState<StopRequest>()
  const stopRequestRef = useRef<StopRequest>(undefined)
  useLayoutEffect(() => () => {stopRequestRef.current = undefined}, [])
  const observedContextOperation = contextRequest && contextOperations.findLast(contextRequest.matches)
  const optimisticContextOperation = observedContextOperation ? undefined : contextRequest?.optimistic
  const activeContextOperation = contextOperations.findLast(isActiveContextOperation)
  const contextAction = (activeContextOperation ?? optimisticContextOperation)?.action
  const manualContextAction = activeContextOperation?.turnId ? undefined : contextAction
  const manualOperation = manualContextAction ? activeContextOperation : undefined
  const startingContext = optimisticContextOperation && contextRequest
  const running = turns.find(isActiveTurn)
  const stopTurnId = conversation.clara ? undefined : activeContextOperation?.turnId || running?.id
  const forceQueue = !!contextAction

  function matchesStopRequest(request?: StopRequest) {
    if (!request) return false
    if ('turnId' in request) return request.turnId === stopTurnId
    if ('contextOperationId' in request) return request.contextOperationId === manualOperation?.id
    if (manualOperation) return request.startingContext.matches(manualOperation)
    return request.startingContext === startingContext
  }

  const stopPending = matchesStopRequest(stopRequest)
  const stopping = stopPending || running?.state === 'stopping' || activeContextOperation?.state === 'stopping'
  useEffect(() => {
    if (!stopRequest || stopPending || stopRequestRef.current !== stopRequest) return
    stopRequestRef.current = undefined
    setStopRequest(undefined)
  }, [stopPending, stopRequest])

  useEffect(() => {
    if (!contextRequest || !observedContextOperation) return
    contextRequest.observed = true
    contextRequest.resolve(isActiveContextOperation(observedContextOperation) ? observedContextOperation : undefined)
  }, [contextRequest, observedContextOperation])
  useEffect(() => {
    if (!missing) return
    if (conversation.temporary) report(new DisplayError('临时聊天已结束'))
    onMissing()
  }, [conversation.temporary, missing, onMissing, report])
  const unreadReply = visible && activity && activity.latestReplySequence > activity.readSequence &&
    messages.some(message => message.sequence === activity.latestReplySequence) ? activity.latestReplySequence : 0n
  useEffect(() => {
    if (unreadReply) return markRead(conversation.id, unreadReply)
  }, [conversation.id, markRead, unreadReply])
  const claraTyping = !viewPlans && conversation.clara && online && !conversation.paused && !stopping && running?.state === 'running'
  const retrying = retryRevision === timelineRevision || !!continuingTurn || submittingEdit
  const savingModel = !!modelSave
  const retryDisabled = retrying || !online || savingModel || stopping
  const synchronousQuestion = pendingQuestions.find(event => event.kind === 'question' && event.turnId === running?.id)
  const asynchronousQuestions = useMemo(() => pendingQuestions.filter(event => event.kind === 'question.async'), [pendingQuestions])
  const pendingQuestionSequences = useMemo(() => new Set(pendingQuestions.map(event => event.sequence)), [pendingQuestions])
  const showQuestions = !conversation.clara && !conversation.archived && !conversation.locked
  const questionOpen = showQuestions && !!synchronousQuestion
  const planMode = !conversation.clara && (timelineMode ?? conversation.planMode)
  const finishedTurn = useMemo(() => turns.reduce<Turn | undefined>((latest, turn) =>
    turn.finishedAt > (latest?.finishedAt ?? 0n) ? turn : latest, undefined), [turns])
  const lastContextOperation = contextOperations.at(-1)
  const lastModelCall = running && events.findLast(event => event.kind === 'model.end' && event.turnId === running.id)
  const contextUsageRevision = connectionEpoch ? [connectionEpoch, timelineRevision, planMode, running?.id, running?.state,
    finishedTurn?.id, finishedTurn?.finishedAt, lastContextOperation?.id, lastContextOperation?.state, lastModelCall?.sequence].join(':') : undefined
  const supportsBranch = !conversation.clara && !conversation.temporary
  const canEditChat = !conversation.locked && !conversation.archived && online
  const canRecover = canEditChat && !conversation.paused && !running && !forceQueue && !recoveryPending
  const editTurnId = editableInput?.turnId || retryTurnId
  const canEditInput = !!(editableInput && editTurnId) && canEditChat && !conversation.paused &&
    !recoveryPending && !retryDisabled && !changingPlan
  useLayoutEffect(() => {
    if (editingInput && (editingInput.messageId !== editableInput?.messageId || editingInput.turnId !== editTurnId)) {
      setEditingInput(undefined)
    }
  }, [editingInput, editableInput?.messageId, editTurnId])
  const rewriteDisabled = !canEditChat || !!running || forceQueue || !!contextRequest || !!queue?.messages.length || changingPlan || retrying
  const branchDisabled = conversation.locked || !online || !!running || forceQueue || branching
  const canPausePlan = planMode && approvedPlan?.state === 'running'
  const planModeDisabled = !canEditChat || stopping || changingPlan || retrying || forceQueue || !!contextRequest ||
    (!canPausePlan && !!running)
  const planActionsDisabled = !canEditChat || !!running || forceQueue || !!contextRequest || changingPlan || retrying || stopping || savingModel
  const planCandidate = planActionsDisabled || editingInput || recoveryPending ? undefined
    : planCandidateId({messages, turns, planMode, pendingPlan})

  const {scroll, preservePagePosition, followReveal, jumpToLatest, jumpToMessage, onScroll, awayFromLatest} = useChatScroll(
    conversation.clara, forceQueue, [messages, events, turns, contextOperations, optimisticContextOperation, pendingPlan?.id, approvedPlan?.state, receipts, claraTyping],
    visible && hasOlder && !paging && !historyLoadFailed && oldestSequence !== undefined ? {before: oldestSequence, load: readOlder} : undefined,
    connectionEpoch > 0)
  usePwaUpdateGuard({
    dirty: !!reply || !!editingInput,
    busy: stopping || changingPlan || branching || retrying || locking ||
      !!contextRequest || pendingReactions.size > 0,
    autoBlocked: visible && (!!running || !!speakingMessageId || awayFromLatest || menu || rename || !!reactionMenu || questionOpen),
  })
  const observedRevision = useRef(timelineRevision)
  useLayoutEffect(() => {
    if (observedRevision.current === timelineRevision) return
    observedRevision.current = timelineRevision
    setReply(undefined)
    setTurnTarget(undefined)
    if (conversation.clara) {
      setContextOpen(false)
      setReactionMenu(undefined)
    }
    jumpToLatest()
  }, [timelineRevision])

  function jumpToTurn(entry: AgentTurnGroup) {
    if (!jumpToMessage(entry.targetMessageId)) return
    window.clearTimeout(turnTargetTimer.current)
    setTurnTarget(entry.inputMessageId)
    if (entry.inputMessageId) turnTargetTimer.current = window.setTimeout(() => setTurnTarget(undefined), 1500)
  }
  useEffect(() => {
    if (panel === true) {
      void api.listDevices({}).then(value => setDevices(value.devices)).catch(report)
      void api.listChannels({}).then(value => setChannels(value.channels)).catch(report)
    }
  }, [panel])

  useEffect(() => {
    if (!panel) return
    function outside(event: PointerEvent) {
      const target = event.target as Element
      if (!target.closest('.floating-actions, dialog, [role="menu"]')) setPanel(false)
    }
    function escape(event: KeyboardEvent) {
      if (event.key === 'Escape' && !document.querySelector('dialog[open], [role="menu"]')) {
        setPanel(false)
        const opener = panel === 'activity' ? activityButton : personalAgentDetails
        opener.current?.focus()
      }
    }
    document.addEventListener('pointerdown', outside)
    document.addEventListener('keydown', escape)
    return () => {
      document.removeEventListener('pointerdown', outside)
      document.removeEventListener('keydown', escape)
    }
  }, [panel])

  function readOlder() {
    void loadOlder(preservePagePosition).catch(report)
  }

  async function send(text: string, paths: string[], requestId: string, options: ComposerSubmission) {
    const acknowledge = conversation.clara ? startSend() : undefined
    try {
      if (modelSave) await modelSave
      // Wait for the rewrite to own the conversation before submitting the queued message.
      if (contextRequestRef.current) await contextRequestRef.current.started
      const result = await (conversation.clara ? api.sendClaraMessage : api.sendMessage)({id:conversation.id, text, replyTo:reply?.id ?? '', requestId, attachmentPaths:paths, ...options, modelSelection:choice})
      if (result.status !== 'removed') {
        acknowledge?.(result.messageId)
        if (!conversation.clara && (editableInput || retryTurnId || retryMessageId || turns.some(turn => turn.continueSequence > 0n))) void refreshTimeline()
      }
      onActivity?.()
      setReply(undefined)
      if (!conversation.clara) jumpToLatest()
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

  async function changePlan(action: () => Promise<unknown>) {
    if (planChange.current) return
    planChange.current = true
    setChangingPlan(true)
    setMenu(false)
    try {
      await action()
      await refreshTimeline()
    } catch (reason) {
      if (errorReason(reason) === 'plan_stale' || uncertainMutation(reason)) void refreshTimeline()
      report(reason)
    } finally {planChange.current = false;setChangingPlan(false)}
  }

  function togglePlanMode(enabled: boolean) {
    if (conversation.clara || planModeDisabled || contextRequestRef.current) return
    void changePlan(() => api.setPlanMode({id: conversation.id, enabled}))
  }

  async function stopChat() {
    if (stopping || matchesStopRequest(stopRequestRef.current)) return
    let request: StopRequest | undefined
    if (manualOperation) request = {contextOperationId: manualOperation.id}
    else if (startingContext) request = {startingContext}
    else if (stopTurnId) request = {turnId: stopTurnId}
    if (!request) return

    stopRequestRef.current = request
    setStopRequest(request)
    const stop = conversation.clara ? api.stopClaraRun : api.stopTurn
    const id = conversation.id
    try {
      if ('startingContext' in request) {
        const operation = await request.startingContext.started
        if (!operation || stopRequestRef.current !== request) return
        request = {contextOperationId: operation.id}
        stopRequestRef.current = request
        setStopRequest(request)
        if (operation.state === 'stopping') return
      }
      await stop({id, ...request})
    } catch (reason) {
      const failedRequest = request
      if (stopRequestRef.current !== failedRequest) return
      if (uncertainMutation(reason)) {
        const snapshot = await refreshTimeline()
        if (!snapshot || stopRequestRef.current !== failedRequest) return
        const target = 'turnId' in failedRequest
          ? snapshot.turns.find(turn => turn.id === failedRequest.turnId)
          : 'contextOperationId' in failedRequest && snapshot.contextOperations.find(operation => operation.id === failedRequest.contextOperationId)
        if (!target || (target.state !== 'running' && target.state !== 'queued')) return
      }
      stopRequestRef.current = undefined
      setStopRequest(undefined)
      report(reason)
    }
  }

  function approvePlan(messageId: string) {
    if (planActionsDisabled || !planMode) return
    void changePlan(async () => {
      await api.approvePlan({id: conversation.id, messageId, modelSelection: choice})
      setReply(undefined)
      jumpToLatest()
    })
  }

  function controlPlan(planId: string, action: 'resume' | 'discard' | 'propose') {
    if (planActionsDisabled || (action === 'propose' && !planMode)) return
    void changePlan(() => api.controlPlan({id: conversation.id, planId, action}))
  }

  async function regenerate(target: RegenerateReplyRequest['target']) {
    if (editingInput || retryInFlight.current || retryDisabled || !canRecover) return
    retryInFlight.current = true
    setRetryRevision(timelineRevision)
    try {
      await api.regenerateReply({id: conversation.id, target, modelSelection: choice})
      void refreshTimeline()
    } catch (reason) {
      setRetryRevision(undefined)
      if (errorReason(reason) === 'retry_stale') void refreshTimeline()
      report(reason)
    } finally {
      retryInFlight.current = false
    }
  }

  async function submitEdit(text: string) {
    if (!editingInput || !canEditInput || retryInFlight.current || editingInput.messageId !== editableInput?.messageId ||
      editingInput.turnId !== editTurnId) return
    const {messageId, turnId} = editingInput
    let request = editRequest.current
    if (!request || request.messageId !== messageId || request.turnId !== turnId || request.text !== text) {
      request = {messageId, turnId, text, requestId: crypto.randomUUID(), selection: choice}
      editRequest.current = request
    }
    retryInFlight.current = true
    setSubmittingEdit(true)
    try {
      await api.regenerateReply({id: conversation.id, target: {case: 'turnId', value: turnId}, modelSelection: request.selection,
        edit: {messageId, text, requestId: request.requestId}})
      editRequest.current = undefined
      setEditingInput(undefined)
      void refreshTimeline()
    } catch (reason) {
      const uncertain = uncertainMutation(reason)
      if (!uncertain) editRequest.current = undefined
      if (uncertain || errorReason(reason) === 'retry_stale') void refreshTimeline()
      report(reason)
    } finally {
      retryInFlight.current = false
      setSubmittingEdit(false)
    }
  }

  async function continueTurn(turn: Turn) {
    if (retryInFlight.current || retryDisabled || running || forceQueue || !turn.continueSequence) return
    if (!conversation.clara && !canRecover) return
    retryInFlight.current = true
    setContinuingTurn(turn.id)
    try {
      await api.continueTurn({id: conversation.id, turnId: turn.id, failureSequence: turn.continueSequence,
        modelSelection: choice.alias ? choice : undefined})
      await refreshTimeline()
    } catch (reason) {
      if (errorReason(reason) === 'continue_stale') void refreshTimeline()
      report(reason)
    } finally {
      retryInFlight.current = false
      setContinuingTurn(undefined)
    }
  }

  async function branch(messageId?: string) {
    if (!supportsBranch || branchDisabled || branchRequest.current) return
    branchRequest.current = true
    setBranching(true)
    setMenu(false)
    try {
      const value = await api.branchConversation({id: conversation.id, messageId, titlePrefix:'分支 · '})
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

  const currentEvents = running ? processes.get(running.id) ?? [] : []
  const live = online && !conversation.paused && !stopping &&
    (running?.state === 'running' || activeContextOperation?.state === 'running' || (conversation.clara && heartbeatRunning))
  const timelineActivity = live ? turnActivity(currentEvents, !!synchronousQuestion) : undefined
  const progressEvent = currentEvents.findLast(event => ['tool','step','resume','task','plan'].includes(event.kind))
  const residentRetry = conversation.clara && running?.state === 'running' ? modelRetryLabels(currentEvents, 'main').get('') : undefined
  const toolStatus: Record<string,string> = {
    message_send:'正在写消息', channel_list:'查看渠道', message_search:'翻找记录',
    compress_context:'整理记忆', fold_context:'整理记忆', exec_command:'执行任务',
    read:'查阅资料', list:'查看文件', grep:'查找资料', glob:'查找文件',
  }
  const faceState = conversation.clara
    ? conversationFaceState({online, paused: conversation.paused, heartbeatRunning, organizing: forceQueue, running, turns, events, queued: !!queue?.messages.length})
    : 'idle'
  const faceStatus = faceStatusLabels[faceState]
  const residentStatus = viewPlans ? '已暂停' : !online ? faceStatusLabels.connecting : stopping ? '正在停止'
    : conversation.paused ? faceStatusLabels.paused
    : heartbeatRunning ? '正在执行心跳'
    : faceState === 'waiting' ? faceStatus
    : residentRetry ?? (forceQueue ? faceStatusLabels.organizing : running?.state === 'running'
      ? progressEvent?.kind === 'tool' ? toolStatus[progressEvent.text] ?? '忙着做事'
        : progressEvent?.kind === 'task' ? '协作中' : progressEvent?.kind === 'plan' ? '梳理计划' : faceStatusLabels.thinking
      : running?.state === 'queued' || faceState === 'error' ? faceStatus : '')
  const residentActive = !viewPlans && online && !conversation.paused && !stopping && (heartbeatRunning || forceQueue || !!running)
  const latestResidentResult = conversation.clara ? turns.find(turn => !isActiveTurn(turn)) : undefined

  function process(turn: Turn, final?: ChatMessage, renderFinal?: (draft?: string, reveals?: ReplyReveal[], live?: boolean) => React.ReactNode) {
    const group = processes.get(turn.id) ?? []
    const latestDelivery = group.findLast(item => item.kind === 'channel.interrupted' || item.kind === 'channel.retry')
    const delivery = !conversation.clara && latestDelivery?.kind === 'channel.interrupted' ? latestDelivery : undefined
    const error = !conversation.clara || turn.id === latestResidentResult?.id || turn.requiresConfirmation
      ? storedErrorMessage(turn.errorDetail, turn.error, conversation.clara ? '运行未完成，请重试。' : '运行未完成。', turn.state === 'failed' ? turn.id : undefined)
      : ''
    const continueAction = !viewPlans && turn.continueSequence > 0n && (conversation.clara || canRecover) ? <button type="button" className="chip turn-retry"
      disabled={retryDisabled || !canEditChat || conversation.paused || !!running || forceQueue} onClick={() => void continueTurn(turn)}>
      <Play aria-hidden="true" />{continuingTurn === turn.id ? '正在继续…' : '继续'}</button> : undefined
    const notices = <>
      {error && <p className="error turn-error">{error}</p>}
      {!viewPlans && turn.requiresConfirmation && <button className="chip" disabled={conversation.locked} onClick={event => requestConfirmation({
        title: '核对上一次操作',
        description: conversation.clara ? '请确认已核对上一次操作的结果。确认后可以发送新消息继续。' : '请确认已核对上一次操作的结果。',
        label: conversation.clara ? '允许继续' : '确认',
        run: async () => {
          await api.confirmInterruptedTurn({id: conversation.id, turnId: turn.id})
          if (!conversation.clara) void refreshTimeline()
        },
      }, event.currentTarget)}>{conversation.clara ? '已核对，允许继续' : '已核对'}</button>}
      {delivery && <div><p className="error">渠道发送结果未知，请核对后再重新发送。</p><button className="chip" disabled={conversation.locked}
        onClick={event => retryDelivery(turn.id, event.currentTarget)}>重新发送渠道回复</button></div>}
    </>
    if (!conversation.clara) {
      const files = filesByGroup.get(turn.id)
      const canRegenerate = canRecover && turn.id === retryTurnId && (turn.state === 'stopped' || turn.state === 'failed' ||
        (!final && turn.state === 'completed' && !!files?.length))
      const action = continueAction ?? (canRegenerate && <button type="button" className="chip turn-retry" disabled={retryDisabled || !!editingInput}
        onClick={() => void regenerate({case: 'turnId', value: turn.id})}>
        <RegenerateIcon />{retryRevision === timelineRevision ? '正在重新生成…' : '重新生成回复'}</button>)
      return <TurnProcess key={turn.id} turn={turn} events={group} finalText={final?.text} structured={!!final?.proposal} away={awayFromLatest}
        renderFinal={renderFinal} conversation={conversation.id} notices={notices} report={report}
        epoch={playbackEpoch} animateInitial={liveTurns.has(turn.id)} onReveal={followReveal}
        contextOperationRunning={activeContextOperation?.turnId === turn.id} pendingQuestions={pendingQuestionSequences}
        files={files} outputs={outputMessagesByTurn.get(turn.id)?.map(message => renderTimelineMessage(message))}
        action={action} />
    }
    if (turn.state === 'running') return <TaskRetryStatus key={turn.id} events={group} />
    if (!error && !turn.requiresConfirmation && !continueAction) return null
    return <div className="resident-notice" key={turn.id}><ModelPartialReply turn={turn} events={group} report={report} />{notices}{continueAction}</div>
  }

  async function control(action:ClaraAction) {
    await api.controlClara({id: conversation.id, action})
    setMenu(false)
    if (action === ClaraAction.CLEAR_MESSAGES) {
      setReply(undefined)
      void refreshTimeline()
    }
  }

  const byTurn = new Map(turns.map(turn => [turn.id, turn]))
  const byMessage = new Map(messages.map(message => [message.id, message]))
  const finalMessages = new Map<string, string>()
  const lastMessages = new Map<string, string>()
  const outputMessagesByTurn = new Map<string, ChatMessage[]>()
  const fileMessagesByGroup = new Map<string, Map<string, ChatMessage>>()
  function isTurnOutput(message: ChatMessage) {
    return !conversation.clara && message.role === 'assistant' && !!message.attachment && byTurn.has(message.turnId)
  }
  function addFileMessages(groupId: string, items: ChatMessage[]) {
    const group = fileMessagesByGroup.get(groupId) ?? new Map<string, ChatMessage>()
    for (const item of items) group.set(item.id, item)
    fileMessagesByGroup.set(groupId, group)
  }
  for (const message of messages) {
    const groupId = turnGroups?.byMessage.get(message.id)
    if (groupId && message.attachment) addFileMessages(groupId, [message])
    if (isTurnOutput(message)) {
      const outputs = outputMessagesByTurn.get(message.turnId) ?? []
      outputs.push(message)
      outputMessagesByTurn.set(message.turnId, outputs)
    }
    if (!message.turnId) continue
    lastMessages.set(message.turnId, message.id)
    if (message.role === 'assistant' && !message.attachment && !finalMessages.has(message.turnId)) finalMessages.set(message.turnId, message.id)
  }
  for (const group of turnFiles) addFileMessages(group.groupId, group.messages)
  const completedPlanMessageId = approvedPlan?.state === 'completed'
    ? finalMessages.get(approvedPlan.turnId) ?? outputMessagesByTurn.get(approvedPlan.turnId)?.at(-1)?.id
    : undefined
  const filesByGroup = new Map<string, TurnFile[]>()
  for (const [groupId, members] of fileMessagesByGroup) {
    const ordered = [...members.values()].sort((a, b) => a.sequence < b.sequence ? -1 : a.sequence > b.sequence ? 1 : 0)
    filesByGroup.set(groupId, collectTurnFiles(ordered, byMessage))
  }
  const today = accountDate(Date.now(), timezone)
  let previousDate: ReturnType<typeof accountDate> | undefined
  let previousTimestamp = 0n
  function timelineDate(id: string, timestamp: bigint) {
    const date = accountDate(timestamp, timezone)
    const groupDate = !previousDate?.equals(date) || (conversation.clara && timestamp - previousTimestamp > 30n * 60_000n)
    previousDate = date
    previousTimestamp = timestamp
    if (!groupDate) return null
    return <time className="time" key={'date:' + id} dateTime={new Date(Number(timestamp)).toISOString()}>
      {!conversation.clara && date.equals(today)
        ? '今天 ' + formatAccountTime(timestamp, timezone, clockTime)
        : formatAccountTime(timestamp, timezone, { month: 'long', day: 'numeric', ...clockTime })}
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
      const retry = operation.state === 'running' ? modelRetryLabels(processes.get(operation.id) ?? [], 'compaction').get(operation.id) : undefined
      rows.push(<ContextOperationStatus key={'context:' + operation.id} operation={operation} retry={retry} />)
      nextContextRow++
    }
    if (rows.length) previousDate = undefined
    return rows
  }
  function renderTimelineMessage(message: ChatMessage, {draft, reveals, retry, live}: {
    draft?: string; reveals?: ReplyReveal[]; retry?: () => void; live?: boolean
  } = {}) {
    const groupId = turnGroups?.byMessage.get(message.id)
    const files = groupId ? filesByGroup.get(groupId) : undefined
    const reaction = conversation.clara && message.channelId === 'web' && (message.role === 'user' || message.role === 'assistant') ? {
      userEmoji: reactions.get(message.id)?.userEmoji, claraEmoji: reactions.get(message.id)?.claraEmoji,
      recentKey: conversation.id,
      onSelect: (emoji: string) => void selectReaction(message.id, emoji),
      disabled: !!viewPlans || !online || conversation.locked || pendingReactions.has(message.id),
      open: reactionMenu === message.id,
      onOpenChange: (open: boolean) => setReactionMenu(current => open ? message.id : current === message.id ? undefined : current),
    } : undefined
    const receipt = receipts.get(message.id)
    const speech: MessageSpeechAction | undefined = speechEnabled && !message.attachment && message.speechEligible ? {
      phase: activeSpeech?.messageId === message.id ? activeSpeech.phase : 'idle',
      onClick: () => toggleSpeech(message.id, message.proposal?.markdown ?? message.text),
    } : undefined
    const canRate = !conversation.locked && !conversation.temporary && message.role === 'assistant' &&
      !message.attachment && draft === undefined && (!conversation.clara || !!message.turnId)
    const edit = editableInput?.messageId === message.id && editTurnId ? {
      initialText: editableInput.draft,
      hasAttachments: editableInput.hasAttachments,
      correction: editableInput.correction,
      active: editingInput?.messageId === message.id && editingInput.turnId === editTurnId,
      start: canEditInput ? () => setEditingInput({messageId: message.id, turnId: editTurnId}) : undefined,
      cancel: () => setEditingInput(undefined),
      submit: submitEdit,
      busy: submittingEdit,
      blocked: !canEditInput,
    } : undefined
    return <Message key={message.id} message={message} draft={draft} retryDelivery={retryDelivery} clara={conversation.clara}
      receipt={receipt?.queued ? undefined : receipt?.text}
      submitFeedback={canRate ? async feedback => {
        const result = await api.setMessageFeedback({id: conversation.id, messageId: message.id, feedback})
        setFeedback(message.id, result)
      } : undefined}
      reaction={reaction}
      timelineTurn={groupId} turnTarget={turnTarget === message.id} turnFiles={files}
      reveals={reveals} live={live ?? liveMessages.has(message.id)} quote={byMessage.get(message.replyTo)} onReply={conversation.locked || viewPlans ? undefined : () => {
      setReply(message)
      if (!conversation.clara) setFocusRequest(value => value + 1)
    }} report={report} speech={speech} ordinary={!conversation.clara ? {
      planCompleted: message.id === completedPlanMessageId,
      branch: supportsBranch && !branchDisabled && message.role === 'assistant' && !message.attachment ? () => void branch(message.id) : undefined,
      proposePlan: message.id === planCandidate && finalMessages.get(message.turnId) === message.id ? () => controlPlan(message.id, 'propose') : undefined,
      regenerate: retry, retrying: retryDisabled || !!editingInput, edit,
    } : undefined} />
  }
  const timelineRows = messages.flatMap((message, i) => {
    const turn = byTurn.get(message.turnId)
    const final = turn && finalMessages.get(turn.id) === message.id
    const endOfUnfinished = turn && !conversation.clara && !finalMessages.has(turn.id) && lastMessages.get(turn.id) === message.id && (!isActiveTurn(turn) || i === messages.length - 1)
    const retry = canRecover && message.role === 'assistant' && !message.attachment && (message.id === retryMessageId || (final && turn.id === retryTurnId && turn.state === 'completed'))
      ? () => void regenerate(message.id === retryMessageId ? {case: 'messageId', value: message.id} : {case: 'turnId', value: message.turnId})
      : undefined
    const output = isTurnOutput(message)
    const rows = timelineMarkersBefore(message.sequence)
    if (!output || endOfUnfinished) rows.push(timelineDate(message.id, message.createdAt))
    if (final && !conversation.clara) {
      rows.push(process(turn, message, (draft, reveals, live) => renderTimelineMessage(message, {draft, reveals, retry, live})))
    } else if (!output) {
      rows.push(renderTimelineMessage(message, {retry}))
    }
    if (endOfUnfinished) rows.push(process(turn))
    return rows
  })
  timelineRows.push(...timelineMarkersBefore())
  const plan = conversation.clara ? undefined : {
    enabled: planMode, toggle: togglePlanMode, disabled: planModeDisabled, canPause: canPausePlan,
  }
  const planPrompt = !conversation.clara && (pendingPlan || approvedPlan && approvedPlan.state !== 'discarded') && <PlanPrompt
    approved={approvedPlan} pendingId={pendingPlan?.id} enabled={planMode} busy={changingPlan} disabled={planActionsDisabled}
    approve={approvePlan} revise={() => setFocusRequest(value => value + 1)} resume={id => controlPlan(id, 'resume')}
    discard={id => controlPlan(id, 'discard')} />
  function openContext() {
    setMenu(false)
    setContextOpen(true)
  }
  const inspectContext: ComposerCommand = {
    id: 'inspect-context', name: '查看上下文', icon: ListTree, aliases: ['查看下一轮上下文与最近一轮用量', '/context'], run: openContext,
  }
  const contextCommands: ComposerCommand[] = [
    {id: 'compact', name: '压缩上下文', icon: Minimize2, aliases: ['生成摘要以腾出上下文空间', '/compact'],
      disabled: rewriteDisabled, run: () => void rewriteContext('compress')},
    {id: 'fold', name: '折叠上下文', icon: StackIcon, aliases: ['折叠较早的内容以腾出上下文空间', '/fold'],
      disabled: rewriteDisabled, run: () => void rewriteContext('fold')},
  ]
  const branchCommand: ComposerCommand[] = supportsBranch ? [
    {id: 'fork', name: '创建分支', icon: GitBranch, aliases: ['从当前聊天创建一个分支', '/fork'],
      disabled: branchDisabled, run: () => void branch()},
  ] : []
  const commands: ComposerCommand[] = [...branchCommand, inspectContext, ...contextCommands,
    {id: 'new-chat', name: '新建聊天', icon: MessageSquarePlus, aliases: ['打开新聊天的输入框', '/new'], run: goHome},
  ]

  const chatActions = !viewPlans && !conversation.temporary && (
    <div className="floating-actions">
      <div className="menu-anchor chat-options">
        <IconButton ref={chatOptions} label="聊天选项" onClick={() => {
          if (conversation.clara) setPanel(false)
          setMenu(!menu)
        }}><DotsIcon /></IconButton>
        {menu && <div className="popup">
          <button className="nav-row" disabled={conversation.locked} onClick={() => {
            setMenu(false)
            if (conversation.clara) {
              chatOptions.current?.focus({preventScroll: true})
              setCustomize(true)
            } else setRename(true)
          }}><ComposeIcon />重命名</button>
          {!conversation.clara && <button className="nav-row" disabled={locking || !!running || forceQueue} onClick={() => void toggleLock()}>
            {conversation.locked ? <LockOpen /> : <Lock />}{conversation.locked ? '解锁聊天' : '锁定聊天'}
          </button>}
          {conversation.clara && <>
            {conversation.paused ? <button className="nav-row" onClick={() => void control(ClaraAction.RESTART).catch(report)}><RotateCcw />重启</button> :
              <button className="nav-row" onClick={() => void control(ClaraAction.PAUSE).catch(report)}><PauseIcon />暂停</button>}
            <button className="nav-row" disabled={!!running || forceQueue || !!queue?.messages.length} onClick={() => confirmFromMenu({
              title: '重置上下文',
              description: `这会重置 ${conversation.title} 的模型上下文。聊天记录仍可查看。`,
              label: '重置上下文',
              danger: true,
              run: () => control(ClaraAction.RESET),
            })}><RotateCcw />重置上下文</button>
            <button type="button" className="nav-row danger" disabled={!canEditChat || !!running || forceQueue || !!queue?.messages.length}
              onClick={() => confirmFromMenu({
                title: '清空消息',
                description: `将永久删除 ${conversation.title} 的聊天消息并清空上下文。`,
                label: '清空消息',
                danger: true,
                run: () => control(ClaraAction.CLEAR_MESSAGES),
              })}><TrashIcon />清空消息</button>
          </>}
          {!conversation.clara && <><button className="nav-row" disabled={conversation.locked} onClick={() => void archive()}><ArchiveIcon />{conversation.archived ? '恢复' : '归档'}</button>
            <button className="nav-row danger" disabled={conversation.locked} onClick={() => confirmFromMenu(deleteConversation(conversation, goHome))}><TrashIcon />永久删除</button></>}
          <button type="button" className="nav-row" aria-haspopup="dialog" onClick={() => {
            chatOptions.current?.focus()
            openContext()
          }}><ListTree aria-hidden="true" />{inspectContext.name}</button>
        </div>}
      </div>
      {conversation.clara && <IconButton ref={activityButton} label="个人 Agent 活动" aria-expanded={panel === 'activity'} aria-controls="agent-activity" onClick={() => {setPanel(panel === 'activity' ? false : 'activity');setMenu(false)}}><ClockIcon /></IconButton>}
      {conversation.clara && <IconButton ref={personalAgentDetails} label={`${conversation.title} 详情`} aria-expanded={panel === true} aria-controls="clara-details" onClick={() => {setPanel(panel !== true);setMenu(false)}}><SettingsSliderIcon /></IconButton>}
      {panel === 'activity' && <aside id="agent-activity" className="clara-panel tick-activity" aria-label="个人 Agent 活动">
        <AgentTickPage />
      </aside>}
      {panel === true && <aside id="clara-details" className="clara-panel" aria-label={`${conversation.title} 资料`}>
        <div className="clara-panel-content">
          <div className="clara-profile">
            <button className="profile-avatar" aria-label={`定制 ${conversation.title}`} onClick={()=>setCustomize(true)}>
              <ClaraAvatar size="large" path={conversation.avatarPath} color={conversation.color} name={conversation.title} /><span><SquarePen /></span>
            </button>
            <div><strong>{conversation.title}</strong><div className="subtle">{residentStatus || (messages.length?'上次活跃：'+formatAccountTime(messages.at(-1)!.createdAt, timezone, { month: 'numeric', day: 'numeric', ...clockTime }):'暂无聊天记录')}</div></div>
          </div>
          <div className="profile-channels">
            {channelPlatforms.map(({id,label,icon:Icon}) => <button key={id} onClick={()=>{setPanel(false);setContactPlatform(id)}} aria-label={'绑定 '+label}>
              <Icon /><span>{label}</span>{channels.some(channel=>channel.platform===id && channel.enabled) && <i aria-label="已连接" />}
            </button>)}
          </div>
          <div className="device-local"><span className="workspace-symbol"><FolderIcon /></span><div>{conversation.title} 的工作空间<div className="subtle">账号沙盒 · 已就绪</div></div></div>
          <section><h3>SSH 连接</h3>
            {devices.length === 0 && <p className="subtle">暂无 SSH 连接</p>}
            {devices.map(device => <div key={device.alias} className="profile-device">
              <span data-connected={!!device.keyId && device.connected && device.enabled}><DesktopIcon /></span>
              <div>{device.alias}<small>{!device.enabled && '未启用 · '}{deviceTestLabel(device)}</small></div>
            </div>)}
          </section>
        </div>
      </aside>}
    </div>
  )
  const claraCaption = conversation.clara && <>
    <h1 title={conversation.title}>{conversation.title}</h1>
    <span className="clara-status" role="status" aria-live={stopping ? 'off' : 'polite'} data-retrying={!!residentRetry} data-active={residentActive}>{residentStatus}</span>
  </>
  const claraIdentity = conversation.clara && <div className="clara-identity">
    <ClaraAvatar size="large" path={conversation.avatarPath} color={conversation.color} name={conversation.title} shared={shareFace ? 'primary' : undefined}
      face={{state: faceState, expression: face.reaction, interactive: true, visible, reducedMotion, inputActive, statusLabel: residentStatus || faceStatus}} />
    {viewPlans ? <div className="clara-caption">{claraCaption}</div>
      : <button type="button" className="clara-caption" onClick={()=>setCustomize(true)} aria-label={`定制 ${conversation.title}`}>{claraCaption}</button>}
  </div>

  return <div className={'chat-layout ' + (conversation.clara ? 'clara-chat' : 'ordinary-chat')}
    data-color={conversation.color} data-start-at-top={startAtTop || undefined} data-mobile-topbar={!!claraTopbar || undefined}>
    {claraTopbar ? createPortal(<>{claraIdentity}{chatActions}</>, claraTopbar) : chatActions}
    <TaskThreadHost key={conversation.id} session={conversation.id} active={!!running} events={events} report={report}>
    <div className="chat-center">
      {!claraTopbar && claraIdentity}
      <div className="timeline-region" data-turn-navigation={turnNavigation ? '' : undefined}>
        <div className="timeline" ref={scroll} onScroll={onScroll} tabIndex={conversation.clara ? -1 : undefined}
          role={conversation.clara ? 'region' : undefined} aria-label={conversation.clara ? '聊天消息' : undefined}
          data-following={conversation.clara && !awayFromLatest || undefined}>
          <div className="chat-content">
            {hasOlder && <div className="timeline-history-status">
              <span role="status">{paging ? '正在加载更早的消息…' : ''}</span>
              {historyLoadFailed && !paging && <button type="button" className="chip" onClick={readOlder}>重试加载更早的消息</button>}
            </div>}
            <div className="timeline-body">
              {!online && <p className="subtle centered">正在重新连接…</p>}
              {!viewPlans && conversation.clara && messages.length === 0 && <div className="clara-welcome"><button className="chip" onClick={()=>setCustomize(true)}>定制 {conversation.title} <ChevronRight /></button></div>}
              <ReplyControls value={{draft: draftActions, expanded: expandedPreview, expand: expandPreview}}>
                {timelineRows}
                {[...turns].reverse().filter(turn => (conversation.clara || !finalMessages.has(turn.id)) && (conversation.clara || !lastMessages.has(turn.id) || (isActiveTurn(turn) && messages.at(-1)?.turnId !== turn.id))).map(turn => process(turn))}
              </ReplyControls>
              {conversation.clara && <ClaraTyping open={claraTyping && !residentRetry} name={conversation.title} />}
            </div>
          </div>
        </div>
        {turnNavigation && <AgentTurnNavigation entries={turnNavigation} scroll={scroll} onJump={jumpToTurn} />}
        <TimelineControls away={awayFromLatest} activity={timelineActivity} personal={conversation.clara}
          planRunning={!pendingPlan && approvedPlan?.state === 'running' && running?.state === 'running' && approvedPlan.turnId === running.id}
          runtimeMode={running?.state === 'running' ? running.runtimeMode : undefined} startedAt={running?.startedAt}
          onJump={event => {
            if (conversation.clara && event.detail === 0) scroll.current?.focus({preventScroll: true})
            jumpToLatest()
          }} />
      </div>
      <div className="chat-input">
        {viewPlans && <div className="locked-chat-input">
          <span><Lock aria-hidden="true" />当前套餐不含个人 Agent</span>
          <button type="button" className="chip" onClick={viewPlans}>查看套餐</button>
        </div>}
        {!viewPlans && conversation.paused && <span className="chat-badge">{conversation.title} 已暂停 · 新消息将排队</span>}
        {conversation.locked && <div className="locked-chat-input">
          <span><Lock />聊天已锁定</span>
          <button type="button" className="chip" disabled={locking} onClick={() => void toggleLock()}>解锁聊天</button>
        </div>}
        {conversation.archived && !conversation.locked && <p className="subtle centered">这段聊天已归档。</p>}
        {showQuestions && asynchronousQuestions.length > 0 && <section className="question-stack" aria-label="待回答的问题" hidden={questionOpen}>
          {asynchronousQuestions.map(event => <QuestionCard key={event.sequence.toString()} event={event} conversation={conversation.id}
            disabled={!online || savingModel || stopping} report={report} onSubmit={sent => {if (sent) jumpToLatest()}} />)}
        </section>}
        {questionOpen && synchronousQuestion && <div hidden={stopping}>
          <QuestionCard key={synchronousQuestion.sequence.toString()} event={synchronousQuestion} conversation={conversation.id}
            selected={visible && !stopping} disabled={!online || stopping} report={report} onSubmit={() => jumpToLatest()} />
        </div>}
        {conversation.temporary && (questionOpen || conversation.locked || conversation.archived) &&
          <div className="context-fallback">
            <button type="button" className="chip" aria-haspopup="dialog" onClick={openContext}>{inspectContext.name}</button>
          </div>}
        {!viewPlans && !conversation.archived && <Composer personal={conversation.clara} suspended={conversation.locked} questionOpen={questionOpen} compact={dock || conversation.clara || conversation.temporary} onSend={send} conversationId={conversation.id} queue={queue} setQueue={setQueue} catalog={catalog} choice={choice} changeModel={changeModel} refreshCatalog={refreshCatalog} report={report} busy={retrying || changingPlan} placeholder={dockPlaceholder ?? '发送消息'} reply={reply} clearReply={() => setReply(undefined)} focusRequest={focusRequest} project={project} timelineRevision={timelineRevision} contextUsageRevision={contextUsageRevision}
          draft={draft} draftActions={conversation.clara ? undefined : setDraftActions} plan={plan} commands={commands} openChatSearch={openChatSearch} filePath={filePath} knowledgeContext={knowledgeContext} knowledgePending={knowledgePending} docked={dock}
          planIconOnly={conversation.temporary}
          onInputActivity={conversation.clara ? setInputActive : undefined} pageActive={pageActive} visible={visible}
          queueReceipt={conversation.clara ? id => {const receipt = receipts.get(id); return receipt?.queued ? receipt.text : undefined} : undefined}
          planPrompt={planPrompt}
          sleeping={timelineActivity === 'sleeping' && running?.runtimeMode === 'persistent'}
          forceQueue={forceQueue} allowFollowups={forceQueue || !!running}
          stop={manualContextAction || stopTurnId ? stopChat : undefined} stopping={stopping}
          stopLabel={manualContextAction ? manualContextAction === 'fold' ? '停止折叠' : '停止压缩' : undefined} />}
      </div>
    </div>
    </TaskThreadHost>
    {!viewPlans && contactPlatform && <Dialog title="绑定聊天渠道" className="contact-dialog" close={()=>{setContactPlatform(undefined);setPanel(true)}}>
      <ClaraAvatar size="large" path={conversation.avatarPath} color={conversation.color} name={conversation.title} />
      <ChannelBindings initialPlatform={contactPlatform} onChannelsChange={setChannels} report={report} />
    </Dialog>}
    {!viewPlans && customize && <PersonalAgentCustomize conversation={conversation} close={()=>setCustomize(false)} report={report} />}
    {pageActive && contextOpen && <ConversationContext id={conversation.id} choice={choice} close={() => setContextOpen(false)} />}
    {pageActive && confirmation && <ConfirmAction action={confirmation} close={() => setConfirmation(undefined)} />}
    {rename && !conversation.locked && <div className="modal-veil" onClick={() => setRename(false)}><form className="modal" onClick={event => event.stopPropagation()} onSubmit={event => {
      event.preventDefault()
      const title = String(new FormData(event.currentTarget).get('title'))
      void api.updateConversation({id:conversation.id,title}).then(() => setRename(false)).catch(report)
    }}><h2>重命名</h2><input name="title" defaultValue={conversation.title} autoFocus maxLength={120} required /><button className="primary">保存</button></form></div>}
  </div>
}

type MessageEdit = {
  initialText: string
  hasAttachments: boolean
  correction: boolean
  active: boolean
  busy: boolean
  blocked: boolean
  start?: () => void
  cancel: () => void
  submit: (text: string) => void
}

function MessageEditor({edit, quote, cancel}: {edit: MessageEdit; quote?: React.ReactNode; cancel: () => void}) {
  const [text, setText] = useState(edit.initialText)
  const input = useRef<HTMLTextAreaElement>(null)
  const draft = text.trim()
  const tooLong = new TextEncoder().encode(draft).length > 65536
  const canSubmit = !edit.blocked && !tooLong && (!!draft || edit.hasAttachments)
  useLayoutEffect(() => {
    const field = input.current
    field?.focus({preventScroll: true})
    field?.setSelectionRange(field.value.length, field.value.length)
  }, [])
  return <form className="message-editor" onSubmit={event => {
    event.preventDefault()
    if (canSubmit) edit.submit(draft)
  }} onKeyDown={event => {
    if (event.key === 'Escape' && !event.nativeEvent.isComposing && !edit.busy) {
      event.preventDefault()
      event.stopPropagation()
      cancel()
    }
  }}>
    {quote}
    <textarea ref={input} aria-label="编辑消息" aria-invalid={tooLong || undefined} readOnly={edit.busy}
      rows={2} value={text} onChange={event => setText(event.target.value)} />
    {tooLong && <span className="error" role="status">消息超过长度限制。</span>}
    <div className="message-editor-actions">
      <button className="chip" type="button" disabled={edit.busy} onClick={cancel}>取消</button>
      <button className="primary" type="submit" disabled={!canSubmit}>
        {edit.busy ? '正在发送…' : edit.correction ? '发送修正' : '发送'}
      </button>
    </div>
  </form>
}

function Message({ message, draft, reveals, live, quote, onReply, report, speech, clara, ordinary, timelineTurn, turnTarget, turnFiles, reaction, receipt, retryDelivery, submitFeedback }: {
  message: ChatMessage; draft?: string; reveals?: ReplyReveal[]; live?: boolean; quote?: ChatMessage; onReply?: () => void; report: ErrorHandler; speech?: MessageSpeechAction; clara?: boolean
  ordinary?: {branch?: () => void; proposePlan?: () => void; planCompleted?: boolean; regenerate?: () => void; retrying?: boolean; edit?: MessageEdit}
  submitFeedback?: (value: MessageFeedback) => Promise<void>
  timelineTurn?: string; turnTarget?: boolean; turnFiles?: TurnFile[]; receipt?: ReceiptText
  reaction?: ClaraReactionProps
  retryDelivery: (turnId: string, trigger: HTMLButtonElement, messageId: string) => void
}) {
  const {timezone} = usePreferences()
  const personalAgentName = usePersonalAgentName()
  const [feedbackBusy, setFeedbackBusy] = useState(false)
  const [fading, setFading] = useState(live ?? false)
  const edit = ordinary?.edit
  const editTrigger = useRef<HTMLButtonElement>(null)
  const restoreEditFocus = useRef(false)
  useLayoutEffect(() => {
    if (edit?.active || !restoreEditFocus.current) return
    restoreEditFocus.current = false
    editTrigger.current?.focus({preventScroll: true})
  }, [edit?.active])
  useEffect(() => {
    if (!fading) return
    const timer = window.setTimeout(() => setFading(false), 200)
    return () => window.clearTimeout(timer)
  }, [fading])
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
  const attachment = message.attachment
  const attachmentWithText = !!(ordinary && mine && attachment && message.text)
  const text = draft ?? message.text
  const quoteMarkup = message.questionQuote ? <blockquote className="question-quote">{message.questionQuote}</blockquote> :
    quote && <blockquote>{messageDisplayText(quote).slice(0,140)}</blockquote>
  const reactionBadges = reaction && <ClaraReactionBadges userEmoji={reaction.userEmoji} claraEmoji={reaction.claraEmoji}
    onRemove={() => reaction.onSelect('')} disabled={reaction.disabled} />
  const fileBubble = attachment && <div className="message-file-bubble" data-message-bubble>
    <FileAttachment key={attachment.path} file={attachment} canvasId={attachmentCanvasId(message)} report={report} />
    {reactionBadges}
  </div>
  const textBubble = <div className="bubble" data-message-bubble>
    {quoteMarkup}
    {manager && <div className="message-label">来自 {personalAgentName}</div>}
    {mine || clara ? <span>{message.text}</span> :
      ordinary && message.proposal ? <Suspense fallback={<div className="proposal-card"><div className="proposal-preview" /></div>}>
        <ProposalCard proposal={message.proposal} report={report} files={turnFiles} feedback={feedback} />
      </Suspense> :
      <Markdown text={text} reveals={reveals} files={turnFiles} report={report}
        reply={ordinary && message.role === 'assistant' ? draft !== undefined ? 'streaming' : live ? 'live' : 'history' : undefined} />}
    {reactionBadges}
  </div>
  const actions = draft === undefined && <MessageActions message={message} report={report} reply={onReply} branch={ordinary?.branch}
    speech={speech} reaction={reaction} feedback={feedback} regenerate={ordinary?.regenerate} proposePlan={ordinary?.proposePlan}
    edit={edit?.start} editTrigger={editTrigger} retrying={ordinary?.retrying} placement={clara ? 'side' : 'below'} />
  return <article className={'message ' + (mine ? 'mine' : 'theirs') + (ordinary ? ' ordinary-message' : '') + (manager ? ' manager-message' : '')} data-timeline-message={message.id}
    data-timeline-turn={timelineTurn} data-turn-target={turnTarget ? '' : undefined}
    data-streaming-reply={draft !== undefined ? '' : undefined} data-live-message={fading ? '' : undefined}>
    {!!message.knowledgeReferences.length && <div className="composer-attachments" aria-label="Wiki 引用">
      {message.knowledgeReferences.map(({spaceId,pageId}) => <a className="attachment-chip" href={knowledgePath({spaceId,pageId})} key={spaceId + ':' + pageId}>
        <StackIcon />{pageId ? 'Wiki 页面' : 'Wiki 空间'}
      </a>)}
    </div>}
    <div className="message-content">
      {attachment && !attachmentWithText && !edit?.active && message.id === message.sendKey && quoteMarkup && <div className="bubble">{quoteMarkup}</div>}
      {clara ? <div className="clara-message-row">{fileBubble || textBubble}{actions}</div> :
        edit?.active ? <><MessageEditor edit={edit} quote={quoteMarkup} cancel={() => {
          restoreEditFocus.current = true
          edit.cancel()
        }} />{fileBubble}</> : <>
          {(!attachment || attachmentWithText) && textBubble}
          {fileBubble}
          {ordinary?.planCompleted && draft === undefined && <PlanCompletion />}
          {actions}
        </>}
      {clara && mine && message.channelId === 'web' && message.id === message.sendKey && <ClaraReceipt text={receipt} placement="message" />}
      {!ordinary && message.channelId !== 'web' && <div className="message-channel" data-channel={message.channelId}>
        <span className="channel-name" title={message.channelLabel || '历史渠道未知'}>{message.channelLabel || '历史渠道未知'}</span>
        <span className="message-receipt">{({read:'已读',pending:'待发送',sending:'发送中',delivered:'已送达',interrupted:'待核对',quote_unavailable:'引用失败',attachment_unavailable:'附件发送失败',canceled:'已取消'} as Record<string,string>)[message.deliveryState] ?? (mine?'已发送':message.deliveryState)}</span>
        {mine && !attachment && <time dateTime={new Date(Number(message.createdAt)).toISOString()}>{formatAccountTime(message.createdAt, timezone, {...clockTime, hourCycle: 'h23'})}</time>}
        {message.deliveryState === 'interrupted' && message.id === message.sendKey && <button className="chip"
          onClick={event => retryDelivery(message.turnId, event.currentTarget, message.id)}>重新发送</button>}
      </div>}
    </div>
  </article>
}

function SettingsPage({ report, section, openFiles, openSetting, account, subscriptionName, updateAccount, revokeCurrent, securityReturn, consumeSecurityReturn }: {
  section: SettingsSection; openFiles: () => void; report: ErrorHandler
  openSetting: (section: SettingsSection) => void
  subscriptionName?: string
  account: Account; updateAccount: (account: Account) => void; revokeCurrent: (revoked?: boolean) => Promise<void>
  securityReturn?: SecurityReturn; consumeSecurityReturn: () => void
}) {
  const headingRef = useCallback((node: HTMLHeadingElement | null) => {
    node?.focus({preventScroll: true})
  }, [])
  const heading = {title: settingsTitle(section), headingRef}
  if (isBillingSection(section)) return <section className="page-content settings-content billing-page">
    <Suspense fallback={<p role="status">正在读取…</p>}>
      <BillingPage section={section} select={openSetting} heading={heading} />
    </Suspense>
  </section>
  const accountActions = {account, updateAccount, revokeCurrent, securityReturn, consumeSecurityReturn}
  return <section className="page-content settings-content">
    {section === 'devices' ? <Connections report={report} heading={heading} /> : <PageHeading {...heading} />}
    {section==='personalization' && <>
      <GlobalInstructions />
      <ImportantMemory />
      <ComposerSettings report={report} />
      <VoiceSettings report={report} />
    </>}
    {section==='appearance' && <Appearance />}
    {section==='storage' && <Storage openFiles={openFiles} report={report} />}
    {section==='general' && <>
      <GeneralSettings />
      <PwaSettings />
    </>}
    {section==='account' && <AccountDetails {...accountActions} plans={() => openSetting('subscription')} subscriptionName={subscriptionName} />}
    {(section==='security' || section==='securityPasskeys') && <AccountSecurity {...accountActions} open={openSetting} passkeys={section==='securityPasskeys'} />}
    {section==='securitySessions' && <AccountSessions accountId={account.id} revokeCurrent={revokeCurrent} />}
    {section==='securityHistory' && <AccountSecurityHistory key={account.id} />}
  </section>
}

function ArchivedChats({conversations, open, report}: {
  conversations: readonly Conversation[]; open: (id: string) => void; report: ErrorHandler
}) {
  const archived = conversations.filter(item => item.archived)
  return <section className="page-content settings-content">
    <PageHeading title="已归档的聊天" />
    <SettingsGroup>
      {archived.length ? archived.map(item => <SettingRow key={item.id}
        label={<button type="button" className="settings-archive-title" onClick={() => open(item.id)}>{item.title}</button>}>
        <button type="button" className="chip" disabled={item.locked} aria-label={`恢复 ${item.title}`}
          onClick={() => void api.updateConversation({id: item.id, archived: false}).catch(report)}>恢复</button>
      </SettingRow>) : <p className="settings-archive-empty subtle">暂无已归档的聊天</p>}
    </SettingsGroup>
  </section>
}

type AppStartup = {
  loginGrant: string | null
  oidcToken: string | null
  initialAuthError: string
  initialSecurityReturn: SecurityReturn | undefined
  initialMfaChallenge: string | null
}

function App({loginGrant, oidcToken, initialAuthError, initialSecurityReturn, initialMfaChallenge}: AppStartup) {
  const [account, setAccount] = useState<Account>()
  const [securityReturn, setSecurityReturn] = useState(initialSecurityReturn)
  const consumeSecurityReturn = useCallback(() => setSecurityReturn(undefined), [])
  const [loading, setLoading] = useState(() => !initialMfaChallenge && (!!sessionToken() || !!loginGrant || !!oidcToken))
  const [path, setPath] = useState(() => location.pathname)
  const [inviteToken, setInviteToken] = useState(() => shareInviteToken(location.pathname, location.hash))
  const activePath = useRef(path)
  activePath.current = path
  const report = useErrorReporter()
  const {status: serverStatus, retry: probeServer} = useServerStatus()
  const [attempt, setAttempt] = useState(0)
  const [restoreFailure, setRestoreFailure] = useState<
    'connection' | 'request' | 'nostr_admission_denied' | 'nostr_admission_unavailable' | 'nostr_disabled'
  >()
  const pendingGrant = useRef(loginGrant)
  const pendingOIDC = useRef(oidcToken)
  const pendingMfa = useRef(initialMfaChallenge)
  const clearPendingOIDC = useCallback(() => {
    pendingOIDC.current = null
    sessionStorage.removeItem(pendingOIDCTokenKey)
  }, [])
  usePwaUpdateGuard({busy: loading, dirty: !!restoreFailure && !!(pendingGrant.current || pendingOIDC.current), autoBlocked: !account})
  const [linkError,setLinkError]=useState(initialAuthError)
  const savedHash = location.pathname === appPages.home ? location.hash : history.state?.workspaceHash
  const workspaceHash = useRef(typeof savedHash === 'string' && savedHash.startsWith('#chat=') ? savedHash : '')
  const section = adminSection(path)
  const settings = settingsSection(path)
  const sharedRoute = sharedStorageRoute(path)
  const spaceRoute = sharedRoute ? {} : knowledgeRoute(path)
  const adminRequested = canonicalPagePath(path) === appPages.admin || section !== undefined
  const inAdmin = !!account?.admin && adminRequested
  const disconnected = serverStatus === 'offline' || serverStatus === 'unreachable'
  const restoreNotice = restoreFailure?.startsWith('nostr_') ? reasonMessage(restoreFailure) : undefined

  const retryRestore = useCallback(() => {
    setLoading(true)
    setAttempt(value => value + 1)
  }, [])

  function switchAccount() {
    try {
      sessionStorage.removeItem(tokenKey)
      localStorage.removeItem(tokenKey)
      pendingGrant.current = null
      clearPendingOIDC()
      setLinkError('')
      setRestoreFailure(undefined)
    } catch (reason) {
      report(reason)
    }
  }

  useRetryOnReconnect(!loading && restoreFailure === 'connection' && !pendingGrant.current, retryRestore)

  function navigateManagement(destination: string, replace = false) {
    if (location.pathname !== destination) {
      const workspaceReturn = isManagementPath(location.pathname) ? workspaceReturnPath(history.state?.workspaceReturn, location.origin)
        : location.pathname + location.search + location.hash
      const state = {workspaceHash: workspaceHash.current, workspaceReturn}
      if (replace) history.replaceState(state, '', destination)
      else history.pushState(state, '', destination)
    }
    setPath(destination)
  }

  function returnToWorkspace(replace = false) {
    const destination = appPages.home + workspaceHash.current
    if (replace) history.replaceState(null, '', destination)
    else history.pushState(null, '', destination)
    setPath(appPages.home)
  }

  function leaveManagement() {
    const destination = workspaceReturnPath(history.state?.workspaceReturn, location.origin)
    if (!destination) return returnToWorkspace()
    history.pushState({workspaceHash: workspaceHash.current}, '', destination)
    setPath(location.pathname)
  }

  function updateSpaceRoute(route?: KnowledgeRoute) {
    if (!route) returnToWorkspace()
    else {
      const destination = knowledgePath(route)
      if (location.pathname !== destination) history.pushState({workspaceHash: workspaceHash.current}, '', destination)
      setPath(destination)
    }
  }

  function updateSharedStorage(entryId?: string) {
    const destination = sharedStoragePath(entryId)
    if (canonicalPagePath(location.pathname) !== destination) {
      history.pushState({workspaceHash: workspaceHash.current}, '', destination)
    }
    setPath(destination)
  }

  function updateCalendarRoute(section?: CalendarSection) {
    if (!section) returnToWorkspace()
    else {
      const destination = calendarPath(section)
      if (canonicalPagePath(location.pathname) !== destination) history.pushState({workspaceHash: workspaceHash.current}, '', destination)
      setPath(destination)
    }
  }

  function updateWorkspace(id: string) {
    workspaceHash.current = conversationHash(id)
    if (location.pathname === appPages.home) history.replaceState(history.state, '', appPages.home + location.search + workspaceHash.current)
    else history.replaceState({...history.state, workspaceHash: workspaceHash.current}, '', location.href)
  }

  useEffect(() => {
    function restoreLocation() {
      const previous = activePath.current
      if (previous !== location.pathname && knowledgeRoute(previous)?.pageId && !confirmKnowledgeNavigation()) {
        history.pushState({workspaceHash:workspaceHash.current}, '', previous)
        return
      }
      if (location.pathname === appPages.home && location.hash !== workspaceHash.current) {
        history.replaceState(history.state, '', appPages.home + location.search + workspaceHash.current)
      }
      setPath(location.pathname)
      setInviteToken(shareInviteToken(location.pathname, location.hash))
    }
    function restoreInviteHash() {
      if (canonicalPagePath(location.pathname) === appPages.shareInvite) {
        setInviteToken(shareInviteToken(location.pathname, location.hash))
      }
    }
    window.addEventListener('popstate', restoreLocation)
    window.addEventListener('hashchange', restoreInviteHash)
    return () => {
      window.removeEventListener('popstate', restoreLocation)
      window.removeEventListener('hashchange', restoreInviteHash)
    }
  }, [])

  useEffect(() => {
    if (canonicalPagePath(path) === appPages.legacySecurityApiKey) navigateManagement(settingsPath('security'), true)
  }, [path])

  useEffect(() => {
    if (!account || !adminRequested) return
    if (!account.admin) {
      returnToWorkspace(true)
      report(new DisplayError('需要管理员权限'))
    } else if (section) {
      localStorage.setItem('clara.admin.last', section)
    } else {
      navigateManagement(adminPath(rememberedAdminSection()), true)
    }
  }, [account, path])

  useEffect(() => {
    if (!loading) return
    const controller = new AbortController()
    const grant = pendingGrant.current
    const oidc = pendingOIDC.current
    const storage = sessionTokenStorage()
    const token = storage.getItem(tokenKey)
    let superseded = false
    function current() {
      if (controller.signal.aborted) return false
      if (sessionTokenStorage() !== storage || storage.getItem(tokenKey) !== token) {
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
        if (oidc) {
          const account = await acceptBrowserSession(oidc, controller.signal)
          if (controller.signal.aborted) return
          clearPendingOIDC()
          setAccount(account)
          setRestoreFailure(undefined)
          return
        }
        const result = grant
          ? await api.redeemLoginLink({grant}, options)
          : await api.getAccount({}, options)
        if (!current()) return
        if (!result.account) throw new DisplayError('无法读取账号，请重试')
        if ('token' in result) sessionStorage.setItem(tokenKey, result.token)
        setAccount(result.account)
        setRestoreFailure(undefined)
      } catch (reason) {
        if (oidc ? controller.signal.aborted : !current()) return
        const code = errorReason(reason)
        if (code === 'nostr_admission_denied' || code === 'nostr_admission_unavailable' || code === 'nostr_disabled') {
          setRestoreFailure(code)
        } else if (ConnectError.from(reason).code === Code.Unauthenticated) {
          if (oidc) {
            clearPendingOIDC()
            const fallback = localStorage.getItem(tokenKey)
            if (fallback && fallback !== oidc) {
              superseded = true
              setAttempt(value => value + 1)
              return
            }
            setLinkError(reasonMessage('oidc_sign_in_failed') ?? '')
          } else {
            if (!grant) storage.removeItem(tokenKey)
            setLinkError(grant ? '登录链接已使用、已过期或无效' : errorMessage(reason))
          }
          setRestoreFailure(undefined)
        } else {
          const connectionFailure = isConnectionFailure(reason)
          setRestoreFailure(connectionFailure ? 'connection' : 'request')
          if (connectionFailure) probeServer()
          else if (!isCanceled(reason)) report(reason)
        }
      } finally {
        if (!controller.signal.aborted && !superseded) setLoading(false)
      }
    }
    void restore()
    return () => controller.abort()
  }, [attempt, clearPendingOIDC, probeServer, report])
  if (restoreFailure) return <main className="login">
    <section className="login-card" aria-busy={loading}>
      <ClaraMark />
      <h1>{pendingGrant.current ? '暂时无法完成链接登录' : '暂时无法恢复会话'}</h1>
      {restoreNotice && <p role="alert" className="error">{restoreNotice}</p>}
      {!disconnected && <button type="button" className="primary" disabled={loading} onClick={retryRestore}>
        {loading ? '正在重试…' : '重试'}
      </button>}
      {restoreNotice && <button type="button" className="chip" disabled={loading} onClick={switchAccount}>切换账号</button>}
    </section>
  </main>
  if (loading) return <main className="login" aria-busy="true"><ClaraMark /></main>
  function signedIn(value: Account) {
    pendingMfa.current = null
    setLinkError('')
    setAccount(value)
    consumeSecurityReturn()
  }
  if (canonicalPagePath(path) === appPages.shareInvite) return <ShareLanding key={`${inviteToken ?? ''}:${account?.id ?? ''}`}
    token={inviteToken} identity={account ? accountIdentity(account) : undefined}
    login={<Login onLogin={signedIn} notice={linkError} inviteToken={inviteToken} initialMfaChallenge={pendingMfa.current}
      cancelInitialMfa={() => { pendingMfa.current = null }} />}
    open={destination => {
      history.replaceState({workspaceHash: workspaceHash.current}, '', destination)
      setPath(destination)
    }}
    onUnauthenticated={message => {
      sessionStorage.removeItem(tokenKey)
      localStorage.removeItem(tokenKey)
      setLinkError(message)
      setAccount(undefined)
    }} />
  if (!account) return <Login onLogin={signedIn} notice={linkError} initialMfaChallenge={pendingMfa.current}
    cancelInitialMfa={() => { pendingMfa.current = null }} />
  if (canonicalPagePath(path) === appPages.desktopAuthorize) return <DesktopAuthorization identity={accountIdentity(account)} mark={<ClaraMark />} />
  return <UploadTasksProvider key={account.id}><Shell account={account} setAccount={setAccount} workspaceHash={workspaceHash.current}
      updateWorkspace={updateWorkspace} admin={inAdmin?section??rememberedAdminSection():undefined}
      openAdmin={next=>navigateManagement(adminPath(next))} settings={settings} openSettings={next=>navigateManagement(settingsPath(next))}
      leaveManagement={leaveManagement} openWorkspace={()=>returnToWorkspace()} spaceRoute={spaceRoute} updateSpaceRoute={updateSpaceRoute}
      sharedRoute={sharedRoute} updateSharedStorage={updateSharedStorage}
      calendarSection={calendarSectionAt(path)} updateCalendarRoute={updateCalendarRoute}
      securityReturn={securityReturn} consumeSecurityReturn={consumeSecurityReturn} /></UploadTasksProvider>
}

export function Application(startup: AppStartup) {
  const {status} = useServerStatus()
  return <PwaProvider serverAvailable={status === 'reachable'}>
    <App {...startup} />
    <AppNotices />
  </PwaProvider>
}
