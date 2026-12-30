import { DeviceNavigation } from '../../features/connections/device-status-card'
import { t } from '../../shared/i18n'
import { useLimits } from '../../shared/api/limits'
import { lazy, Suspense, useCallback, useLayoutEffect, useRef, useState } from 'react'
import { Bookmark } from 'lucide-react'
import { Code, ConnectError } from '@connectrpc/connect'
import { api } from '../../shared/api/api'
import { tokenKey, clearSessionToken, sessionTokenStorage } from '../../shared/api/browser-session'
import { useErrorReporter } from '../../shared/errors/error-provider'
import { DisplayError } from '../../shared/errors/errors'
import type { Conversation } from '../../rpc/cloud/v1/conversations_pb'
import type { SidebarGroup } from '../../rpc/cloud/v1/preferences_pb'
import { useSidebarBilling } from '../../features/settings/account/account-usage'
import { effectivePlan, planLabel } from '../../features/billing/billing-display'
import { isSecuritySubpage } from '../../features/settings/settings-route'
import { usePwaUpdateGuard } from '../pwa/pwa-context'
import { WorkspaceUploads } from '../../features/library/uploads/upload-tasks'
import { createMessageSpeechCache } from '../../features/chat/messages/speech/message-speech-audio'
import { Dialog } from '../../shared/ui/dialog'
import type { AutomationDraft } from '../../features/automations/use-automations'
import { KnowledgeChatWindow } from '../../features/knowledge/dock/knowledge-chat-window'
import { refreshKnowledgeDirectory } from '../../features/knowledge/knowledge-data'
import { confirmKnowledgeNavigation } from '../../features/knowledge/knowledge-route'
import { PreferencesProvider } from '../../shared/preferences/preferences'
import { defaultPersonalAgentName, PersonalAgentNameContext } from '../../features/personal-agent/personal-agent-name'
import { InlineNavigation } from '../../features/chat/messages/inline-reference'
import type { ComposerLibrarySelection } from '../../features/chat/composer/attachments/composer-library'
import { ProjectIcon } from '../../features/chat/sidebar/project-settings'
import { ReplyNotices } from '../../features/chat/timeline/reply-notices'
import { useConversationWorkspace } from '../../features/chat/timeline/conversation-activity'
import { SharedClaraFaceProvider } from '../../features/personal-agent/face/clara-face-shared'
import { composerLibraryBatch } from '../../features/chat/composer/attachments/composer-attachments'
import { ChatSearch } from '../../features/chat/sidebar/chat-search'
import { ChatHome } from '../../features/chat/chat-home'
import { ComposerDraftsContext, createComposerDrafts, useComposerDrafts, type ChatSource } from '../../features/chat/composer/home-composer-draft'
import { TemporaryPersonalization } from '../../features/chat/temporary-personalization'
import { ArrowLeftIcon, SidebarIcon, TemporaryChatIcon } from '../../shared/ui/openai-icons'
import { IconButton } from '../../shared/ui/icon-button'
import type { TimelineTitle } from '../../features/chat/timeline/timeline-state'
import { ComposerEnvironment } from '../../features/chat/composer/composer-environment'
import { useModelChoice } from '../../features/chat/composer/models/use-model-choice'
import { useNavigationDrawer } from './use-navigation-drawer'
import { useTemporaryChat } from '../../features/chat/use-temporary-chat'
import { useWorkspaceDock } from './use-workspace-dock'
import { type ShellProps, type WorkspacePage, useWorkspaceNavigation } from './use-workspace-navigation'
import { WorkspaceSidebar } from './workspace-sidebar'
import { useStartConversation } from './use-start-conversation'
import { WorkspacePages } from './workspace-pages'
import { Composer } from '../../features/chat/composer/composer'

const Chat = lazy(() => import('../../features/chat/chat').then(module => ({default: module.Chat})))

export function Shell(props: ShellProps) {
  const workspace = useConversationWorkspace()
  const [drafts] = useState(() => createComposerDrafts(props.account.id))
  return <PreferencesProvider account={props.account.id} workspaceSidebar={workspace.sidebarSettings}>
    <ComposerDraftsContext value={drafts}>
      <WorkspaceShell {...props} workspace={workspace} />
    </ComposerDraftsContext>
  </PreferencesProvider>
}

function retentionLabel(ms: number) {
  if (ms % 3600000 === 0) return t('app.hours', { count: (ms / 3600000) })
  if (ms % 60000 === 0) return t('app.minutes', { count: (ms / 60000) })
  return t('app.seconds', { count: (ms / 1000) })
}

function WorkspaceShell(props: ShellProps & {workspace: ReturnType<typeof useConversationWorkspace>}) {
  const {temporary_ttl} = useLimits()
  const {workspace, account, setAccount, workspaceHash, updateWorkspace, admin, settings,
    spaceRoute, calendarSection, securityReturn} = props
  const [active, setActive] = useState(() => new URLSearchParams(workspaceHash.slice(1)).get('chat') ?? '')
  const drafts = useComposerDrafts()
  const [draftProject, setDraftProject] = useState('')
  const [workspacePage, setPage] = useState<WorkspacePage>('chat')
  const calendarOpen = calendarSection !== undefined
  const managementOpen = admin !== undefined || settings !== undefined
  const settingsSubpage = settings !== undefined && isSecuritySubpage(settings)
  const page = admin ? 'admin' : settings ? 'settings' : spaceRoute ? 'spaces' : calendarOpen ? 'calendar' : workspacePage
  const [speechCache] = useState(createMessageSpeechCache)
  const [fullSource, setFullSource] = useState<ChatSource | undefined>(() => {
    const saved = history.state?.chatSource
    if (saved?.account === account.id && saved.id === active) return saved.source
  })
  const { conversations, activities, sidebar: projects, ready: workspaceReady,
    notices, foreground, markRead, dismiss, subscribeTimeline, setCurrentChat } = workspace
  const generalSettingsOpen = settings === 'general'
  const [taskDraft, setTaskDraft] = useState<AutomationDraft>()
  const [renameItem, setRenameItem] = useState<Conversation>()
  const [claraTopbar, setClaraTopbar] = useState<HTMLDivElement | null>(null)
  const navigation = useNavigationDrawer(managementOpen)
  const {drawer, sidebar, mobile, railMenu, setRailMenu, usageOpen, search, setSearch, navButton,
    openChatSearch, closeDrawer, toggleSidebar} = navigation
  const billing = useSidebarBilling(usageOpen)
  const [showPlans, setShowPlans] = useState(false)
  const viewPlans = billing.overview?.rights?.personalAgent === false ? () => setShowPlans(true) : undefined
  const plan = effectivePlan(billing.overview)
  const modelAccess = plan && JSON.stringify([plan.tierId, billing.overview?.rights?.modelIds])
  const planName = planLabel(billing.overview)
  const [homeDraft, setHomeDraft] = useState(0)
  const [homeInputActive, setHomeInputActive] = useState(false)
  const [homeActionsOpen, setHomeActionsOpen] = useState(false)
  const [openingChat, setOpeningChat] = useState<Conversation>()
  const [timelineTitle, setTimelineTitle] = useState<{ id: string; pending: boolean }>()
  const navigationVersion = useRef(0)
  const knownActive = useRef('')
  const session = useTemporaryChat(navigationVersion, setHomeDraft, (id, saved) => {
    setOpeningChat(saved)
    setActive(id)
    updateWorkspace(id)
  })
  const {temporary, temporaryChat, setTemporaryChat, temporaryPersonalization,
    temporaryMode, temporaryDraft, savingTemporary, startTemporary, endTemporary,
    selectTemporaryPersonalization, saveTemporary} = session
  const dockState = useWorkspaceDock({accountId: account.id, page, spaceRoute, managementOpen, workspace, fullSource,
    temporaryDraft: temporaryMode ? temporaryDraft : undefined})
  const {
    knowledgeTarget, viewer, dock, dockKey, dockTarget, dockChat, dockBubble, dockConversation,
    dockSource, dockPlaceholder, dockChats, home, chatOpen, chatActive, filePath, knowledgeContext,
    expandDock, selectDock, updateDock, selectDockChat,
  } = dockState
  const clara = conversations.find(item => item.clara)
  const personalAgentName = clara?.title || (openingChat?.clara ? openingChat.title : '') || defaultPersonalAgentName
  const listedActive = conversations.find(item => item.id === active)
  const current = temporaryChat ?? listedActive ?? (openingChat?.id === active ? openingChat : undefined)
  const chat = dockKey ? dockConversation : current
  const currentChat = chatOpen ? chat?.id ?? '' : ''
  const mobileClara = mobile && page === 'chat' && !dockKey && !!current?.clara
  const {catalog, modelChoice, modelSave, pendingModelSaves, changeModel, refreshCatalog} =
    useModelChoice(account.id, chat, !!admin, modelAccess, setTemporaryChat)

  useLayoutEffect(() => {
    navigationVersion.current++
  }, [dockKey, spaceRoute?.pageId])
  useLayoutEffect(() => {
    if (page !== 'chat' || dockKey || (!fullSource && !history.state?.chatSource)) return
    const chatSource = fullSource && {account: account.id, id: active, source: fullSource}
    history.replaceState({...history.state, chatSource}, '')
  }, [page, dockKey, account.id, active, fullSource])
  useLayoutEffect(() => setCurrentChat(currentChat), [setCurrentChat, currentChat])
  const clearActive = useCallback(() => {
    setActive('')
    setFullSource(undefined)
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
  useLayoutEffect(() => {
    if (draftProject && projects && !projects.groups.some(item => item.id === draftProject)) setDraftProject('')
  }, [draftProject, projects])
  const activeProject = current?.groupId || (!active && !temporaryMode ? draftProject : '')
  const project = projects?.groups.find(item => item.id === activeProject)
  const dockProject = dockConversation?.groupId ? projects?.groups.find(item => item.id === dockConversation.groupId) : undefined
  const report = useErrorReporter()

  function titlePending(id: string) {
    return activities.get(id)?.titlePending ?? (timelineTitle?.id === id && timelineTitle.pending)
  }

  const routes = useWorkspaceNavigation({
    props, navigation, viewer, session, navigationVersion, setHomeDraft, page, setPage,
    openChat(id, opening) {
      setFullSource(undefined)
      if (id !== current?.id) setTimelineTitle(undefined)
      setActive(id)
      setOpeningChat(opening)
      updateWorkspace(id)
      if (!id) setDraftProject('')
    },
  })
  const {main, choose, openSpace, openSetting, returnToApp, openLibraryFolder} = routes
  const {start, sendingDraft, homePlanMode, setPlannedHomeDraft} = useStartConversation({
    navigationVersion, dockState, temporarySession: session, homeDraft, draftProject, modelChoice, choose,
  })

  usePwaUpdateGuard({
    autoAllowed: generalSettingsOpen || page === 'chat' && workspaceReady || page === 'spaces' && !!knowledgeTarget,
    autoBlocked: drawer || !!railMenu || search || !!renameItem || homeInputActive ||
      homeActionsOpen || temporaryMode || !!securityReturn,
    dirty: !!temporaryChat || !!taskDraft || viewer.dirty,
    busy: sendingDraft !== undefined || dockChat.sending || pendingModelSaves.size > 0 || savingTemporary,
  })

  function openReferencedChat(id: string) {
    if (workspaceReady && !conversations.some(item => item.id === id)) {
      report(new DisplayError(() => t('app.chatUnavailable')))
      return false
    }
    return choose('chat', id)
  }

  function openDockFull() {
    if (choose('chat', dockConversation?.id, dockConversation)) setFullSource(dockSource)
  }

  function toggleTemporary() {
    const enable = !temporary.current
    choose('chat')
    if (enable) startTemporary()
  }

  function updateTimelineTitle(id: string, {title, titlePending}: TimelineTitle) {
    setTimelineTitle(previous => previous?.id === id && previous.pending === titlePending ? previous : {id, pending: titlePending})
    if (title) setTemporaryChat(item => item?.id === id && item.title !== title ? {...item, title} : item)
  }

  function newProjectChat(item: SidebarGroup) {
    if (choose('chat')) setDraftProject(item.id)
  }

  function startLibraryChat(selection: ComposerLibrarySelection) {
    if (!choose('chat')) return
    const draft = drafts.home()
    const {attachments, parts} = draft.getSnapshot()
    draft.selection.current = undefined
    draft.edit({
      parts: [...parts, ...selection.parts],
      attachments: [...attachments, ...composerLibraryBatch(selection.attachments, attachments)],
    })
  }

  async function openClara() {
    const origin = navigationVersion.current
    try {
      if (clara) return choose('chat', clara.id)
      if (viewPlans) return viewPlans()
      const result = await api.getClara({}).then(result => ({conversation: result.presentation}))
      if (!result.conversation) throw new DisplayError(() => t('app.openFailed', { name: personalAgentName }))
      if (origin === navigationVersion.current) choose('chat', result.conversation.id, result.conversation)
    } catch (reason) { report(reason) }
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

  const homeGreeting = {avatar: clara?.avatarPath, color: clara?.color, name: personalAgentName,
    greetingVisit: page === 'chat' ? homeDraft : undefined,
    inputActive: homeInputActive, visible: foreground && !drawer && !search && !homeActionsOpen && page === 'chat'}
  const sidebarFaceVisible = !managementOpen && foreground && !search && (mobile ? drawer : sidebar)
  const shareChatFace = page === 'chat' && !dockKey && !!current?.clara
  const workspaceChatSelected = page === 'chat' && !viewer.id && !temporaryMode
  const ordinaryHome = !temporaryMode && !dockKey
  const homeComposer = <Composer key={dock ? 'dock:' + dockChat.revision : homeDraft} compact={!ordinaryHome} docked={dock} planIconOnly={!dock && temporaryMode} focusRequest={dock ? undefined : homeDraft}
    onSend={start} catalog={catalog} choice={modelChoice} refreshCatalog={refreshCatalog} changeModel={changeModel}
    draft={home}
    report={report} busy={dock ? dockChat.sending || !workspaceReady : sendingDraft === homeDraft}
    placeholder={dock ? dockPlaceholder : t('app.send')}
    openChatSearch={openChatSearch} plan={{enabled: dock ? dockChat.plan : homePlanMode, toggle: enabled => {
      if (dock) updateDock(value => ({...value, plan: enabled}))
      else setPlannedHomeDraft({draft: homeDraft, enabled})
    }}}
    filePath={filePath} knowledgeContext={knowledgeContext}
    knowledgePending={viewer.id ? !viewer.node || viewer.dirty : dock && !!dockTarget?.dirty}
    project={dock ? undefined : project} onInputActivity={setHomeInputActive} onActionsOpenChange={setHomeActionsOpen} pageActive={chatActive}
    visible={foreground && !drawer && !search && chatActive} />

  return <PersonalAgentNameContext value={personalAgentName}><SharedClaraFaceProvider>
    <DeviceNavigation value={{open: openReferencedChat, newTab: temporaryMode || !!chat?.temporary}}><div className={'shell ' + (!sidebar && !managementOpen ? 'collapsed ' : '') + (drawer ? 'drawer-open' : '')}
    data-page={page} data-management={managementOpen || undefined} data-file-view={!!viewer.id || undefined}>
    {drawer && <button className="veil" aria-label={t('app.closeNavigation')} onClick={() => {
      setRailMenu(undefined)
      closeDrawer()
    }} />}
    <WorkspaceSidebar shell={props} navigation={navigation} routes={routes} workspace={workspace}
      billing={billing} page={page} active={active} current={current} clara={clara} viewPlans={viewPlans}
      personalAgentName={personalAgentName} sidebarFaceVisible={sidebarFaceVisible}
      workspaceChatSelected={workspaceChatSelected} activeProject={activeProject} newProjectChat={newProjectChat}
      openClara={openClara} titlePending={titlePending} setRenameItem={setRenameItem} logout={logout} />
    <main ref={main} className="main" inert={drawer}>
      {managementOpen ? <header className="topbar management-topbar" data-subpage={settingsSubpage || undefined}>
        <IconButton className="icon nav-open" ref={navButton} label={t('app.openNavigation')} aria-controls="workspace-sidebar"
          aria-expanded={drawer} onClick={toggleSidebar}><SidebarIcon /></IconButton>
        {settingsSubpage ? <button type="button" className="settings-subpage-return" onClick={() => openSetting('security')}>
          <ArrowLeftIcon aria-hidden="true" />{t('app.back')}
        </button> : <button type="button" className="management-return" onClick={returnToApp}>
          <ArrowLeftIcon aria-hidden="true" />{t('app.backToApp')}
        </button>}
      </header> : <header className="topbar" data-clara={mobileClara || undefined}>
        <IconButton className="icon nav-open" ref={navButton} label={t('app.openNavigation')} aria-controls="workspace-sidebar"
          aria-expanded={mobile ? drawer : sidebar} onClick={toggleSidebar}><SidebarIcon /></IconButton>
        {mobileClara ? <div className="clara-topbar-slot" ref={setClaraTopbar} /> : <>
          {page==='chat' && current && project && <ProjectIcon project={project} className="topbar-project-icon" />}
          {page === 'spaces' ? <div id="knowledge-topbar" className="knowledge-topbar-slot" /> :
            page === 'chat' && <span className="topbar-title" data-title-pending={current && titlePending(current.id) || undefined}>
            {current?.clara ? '' : current?.title}
          </span>}
          {page==='chat' && temporaryChat && <span className="temporary-label"><TemporaryChatIcon />{t('app.temporaryChat')}</span>}
          {page !== 'spaces' && <div className="topbar-spacer" />}
          {page === 'chat' && temporaryPersonalization && <TemporaryPersonalization {...temporaryPersonalization}
            onSelect={selectTemporaryPersonalization} />}
          {page==='chat' && !active && !draftProject && !current && <IconButton className="icon temporary-toggle" label={t('app.temporaryChat')}
            tooltip={temporaryMode ? t('app.exitTemporary') : t('app.temporaryChat')} aria-pressed={temporaryMode} onClick={toggleTemporary}><TemporaryChatIcon /></IconButton>}
          {page==='chat' && temporaryChat && <IconButton label={t('app.saveChat')} disabled={savingTemporary} onClick={() => void saveTemporary()}><Bookmark /></IconButton>}
        </>}
      </header>}
      <WorkspacePages shell={props} routes={routes} dockState={dockState} page={page}
        showPlans={showPlans} setShowPlans={setShowPlans} planName={planName} viewPlans={viewPlans}
        taskDraft={taskDraft} setTaskDraft={setTaskDraft} logout={logout} startLibraryChat={startLibraryChat}
        workspace={workspace} />
      <InlineNavigation value={{openSpace, openChat: openReferencedChat, openDevice: device => openSetting('devices', device),
        newTab: temporaryMode || !!chat?.temporary}}>
      <ComposerEnvironment value={{mobile, visible: foreground && !drawer && !search, asr: !!billing.overview?.rights?.asr?.enabled,
        temporary: !dock && (temporaryMode || !!chat?.temporary), conversationId: chat?.id}}>
      <KnowledgeChatWindow accountId={account.id} dock={dock} bubble={dockBubble} visible={page === 'chat' || dock} target={viewer.id ? undefined : dockTarget} fileId={viewer.id}
        conversation={dockConversation} chats={dockChats} expanded={dockChat.expanded} expand={expandDock}
        create={() => selectDock('')} select={selectDockChat} openFull={openDockFull}>{dockKey && !dock ? null : chat ?
        <Suspense fallback={<p className={dock ? 'knowledge-chat-loading' : 'empty-main'} role="status">{t('app.loadingChat')}</p>}>
          <Chat key={dock ? 'dock:' + dockChat.revision + ':' + chat.id : chat.id} conversation={chat} branchSource={branchSource}
            onTitle={dock ? undefined : updateTimelineTitle} subscribeTimeline={subscribeTimeline}
            onMissing={dock ? () => selectDock('') : chat.temporary ? () => choose('chat') : clearActive}
            goHome={() => choose('chat')} openConversation={(id, opening) => choose('chat', id, opening)} openChatSearch={openChatSearch}
            catalog={catalog} choice={modelChoice} changeModel={changeModel} modelSave={modelSave} refreshCatalog={refreshCatalog} report={report}
            project={dock ? dockProject : project} draft={chat.temporary ? temporaryDraft : drafts.conversation(chat.id)} activity={activities.get(chat.id)}
            pendingTarget={workspace.target?.id === chat.id ? workspace.target : undefined} clearTarget={() => workspace.setTarget(undefined)} pageActive={chatActive} chatOpen={chatOpen} speechCache={speechCache}
            claraTopbar={mobileClara ? claraTopbar : null} viewPlans={chat.clara ? viewPlans : undefined}
            shareFace={shareChatFace} sidebarFaceVisible={sidebarFaceVisible}
            dock={dock} dockPlaceholder={dock ? dockPlaceholder : undefined} filePath={filePath} knowledgeContext={knowledgeContext}
            knowledgePending={viewer.id ? !viewer.node || viewer.dirty : dock && !!dockTarget?.dirty}
            onActivity={dock ? () => expandDock(true) : undefined}
            onKnowledgeChange={() => refreshKnowledgeDirectory()}
            visible={foreground && !drawer && !search && chatOpen && (chat.temporary || currentChat === chat.id)} markRead={markRead} />
        </Suspense> :
        dock ? <div className="knowledge-chat-draft">{dockChat.selectedId === undefined
          ? <p className="knowledge-chat-loading" role="status">{t('app.loadingChat')}</p>
          : <div className="home-compose">{homeComposer}</div>}</div> :
        active ? <div className="empty-main"><p>{workspaceReady ? t('app.chatMissing') : t('app.loadingConversation')}</p>
          <button className="chip" onClick={() => choose('chat')}>{t('app.home')}</button></div> :
          ordinaryHome ? <ChatHome {...homeGreeting}>{homeComposer}</ChatHome> :
          <>
            <section className="home temporary-home">
              {temporaryMode && <div className="temporary-intro">
                <h1>{t('app.temporaryChat')}</h1>
                <p>{t('app.temporaryEnd')}</p>
              </div>}
              <div className="home-compose">{homeComposer}</div>
            </section>
            {temporaryMode && <p className="temporary-retention">{t('app.temporaryRetention', { duration: retentionLabel(temporary_ttl) })}</p>}
          </>}</KnowledgeChatWindow>
      </ComposerEnvironment>
      </InlineNavigation>
      <WorkspaceUploads accountId={account.id} />
    </main>
    <ReplyNotices notices={viewPlans ? notices.filter(item => item.id !== clara?.id) : notices} conversations={conversations} open={(id, target) => {
      workspace.setTarget(target)
      choose('chat', id)
    }} dismiss={dismiss} />
    {renameItem && <Dialog title={t('app.renameChat')} close={()=>setRenameItem(undefined)}><form className="work-form" onSubmit={event=>{
      event.preventDefault()
      const title=String(new FormData(event.currentTarget).get('title'))
      void api.updateConversation({id:renameItem.id,title}).then(()=>setRenameItem(undefined)).catch(report)
    }}><input aria-label={t('app.chatName')} name="title" defaultValue={renameItem.title} required maxLength={120} /><button className="primary">{t('common.save')}</button></form></Dialog>}
    {search && <ChatSearch conversations={conversations} projects={projects?.groups ?? []} close={() => setSearch(false)}
      openConversation={id => choose('chat', id)} openProject={newProjectChat} openSpace={openSpace}
      openFolder={openLibraryFolder} />}
  </div></DeviceNavigation></SharedClaraFaceProvider></PersonalAgentNameContext>
}
