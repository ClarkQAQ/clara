import { lazy, Suspense, useCallback, useEffect, useLayoutEffect, useRef, useState, type ComponentType, type ReactNode } from 'react'
import { createPortal } from 'react-dom'
import { SquarePen } from 'lucide-react'
import { TaskThreadHost } from './task-thread'
import { LiveStatus, TeamActivity, teamControl } from './team-activity'
import { executionStatus, modelRetryLabels, turnActivity } from './agent-execution'
import { Markdown, PlanPrompt, TimelineControls } from './agent-timeline'
import { ChatHome, ComposerWorkspace, type ChatHomeProps, type ComposerWorkspaceProps } from './chat-home'
import { useChatScroll } from './chat-scroll'
import { desktopCall, desktopDevices, savedDesktopModel,
  type DesktopAttachment, type DesktopDevice, type DesktopHistory, type DesktopImage, type DesktopSession,
  type DesktopTool, type DesktopTurn, type DesktopWorkspace, type DesktopWorkspaceID } from './desktop-api'
import { ToolOutput } from './diff-code'
import { DesktopImagePreview, DesktopImages, type DesktopImageSource } from './desktop-image'
import { DisplayError, errorMessage } from './errors'
import { useComposerDrafts, type ComposerDraft } from './home-composer-draft'
import { imageUploadAccept } from './image-upload'
import { FolderIcon } from './openai-icons'
import { usePreferences } from './preferences'
import type { SidebarMenuItem } from './sidebar-menu'
import { TooltipButton } from './tooltip'
import { applyRuntimeModes, runtimeModes, type ModelChoice } from './reasoning'
import type { ListModelsResponse } from './rpc/cloud/v1/models_pb'
import './desktop.css'

type Report = (error: unknown) => void

const ProposalCard = lazy(() => import('./proposal-card'))

export function useDesktopDevices(enabled: boolean) {
  const [devices, setDevices] = useState<DesktopDevice[]>([])
  useEffect(() => {
    if (!enabled) return
    const controller = new AbortController()
    let timer: ReturnType<typeof setTimeout>
    async function poll() {
      try {
        const next = await desktopDevices(controller.signal)
        if (!controller.signal.aborted) setDevices(next)
      } catch {
        if (!controller.signal.aborted) setDevices(previous => previous.map(device => ({...device, online: false})))
      }
      if (!controller.signal.aborted) timer = setTimeout(() => void poll(), 5000)
    }
    void poll()
    return () => { controller.abort(); clearTimeout(timer) }
  }, [enabled])
  return devices
}

export type DesktopComposerProps = {
  onSend: (text: string, images: string[], requestId: string) => Promise<void>
  busy: boolean
  placeholder: string
  stop?: () => Promise<void>
  stopping?: boolean
  catalog?: ListModelsResponse
  choice: ModelChoice
  changeModel: (choice: ModelChoice) => Promise<void>
  refreshCatalog: () => void
  report: Report
  plan: {enabled: boolean; toggle: (enabled: boolean) => void; disabled?: boolean; canPause?: boolean}
  planPrompt?: ReactNode
  focusRequest?: number
  openChatSearch: () => void
  questionOpen: boolean
  localImages: {upload: (file: File, signal: AbortSignal) => Promise<string>; discard: (id: string) => void; accept: string}
  workspaceBar?: (onOpen: () => void, busy: boolean) => ReactNode
  draft: ComposerDraft
  onInputActivity?: (active: boolean) => void
  onActionsOpenChange?: (open: boolean) => void
  visible?: boolean
}

function localImage(file: File, signal: AbortSignal): Promise<DesktopImage> {
  return new Promise((resolve, reject) => {
    if (signal.aborted) { reject(signal.reason); return }
    const reader = new FileReader()
    const abort = () => reader.abort()
    signal.addEventListener('abort', abort, {once: true})
    reader.onloadend = () => signal.removeEventListener('abort', abort)
    reader.onerror = () => reject(new DisplayError('无法读取图片'))
    reader.onabort = () => reject(signal.reason)
    reader.onload = () => {
      const url = String(reader.result)
      resolve({filename: file.name, mediaType: file.type, data: url.slice(url.indexOf(',') + 1)})
    }
    reader.readAsDataURL(file)
  })
}

export function DesktopChat({deviceId, workspaceLocation, homeGreeting, workspaceID, setWorkspaceID,
  onInputActivity, onActionsOpenChange, visible, catalog, choice, changeModel, refreshCatalog, report, openChatSearch, onTitle, Composer}: {
  deviceId: string; workspaceLocation: ComposerWorkspaceProps['location']; homeGreeting: Omit<ChatHomeProps, 'children'>
  workspaceID: DesktopWorkspaceID | ''; setWorkspaceID: (id: DesktopWorkspaceID | '') => void
  onInputActivity?: (active: boolean) => void; onActionsOpenChange?: (open: boolean) => void; visible?: boolean
  catalog?: ListModelsResponse; choice: ModelChoice
  changeModel: (choice: ModelChoice) => Promise<void>; refreshCatalog: () => void; report: Report; openChatSearch: () => void
  onTitle: (title: string) => void
  Composer: ComponentType<DesktopComposerProps>
}) {
  const {composer: preferences, ready: preferencesReady} = usePreferences()
  const defaultPlan = preferences.defaultPlanMode !== false
  const [workspaces, setWorkspaces] = useState<DesktopWorkspace[]>()
  const [sessions, setSessions] = useState<DesktopSession[]>([])
  const [sessionCursor, setSessionCursor] = useState<string>()
  const [loadingSessions, setLoadingSessions] = useState(false)
  const [session, setSession] = useState<DesktopSession>()
  const drafts = useComposerDrafts()
  const draft = drafts.device(deviceId)
  const activeDraft = session ? drafts.device(deviceId, session.id) : draft
  const [draftPlan, setDraftPlan] = useState(draft.plan)
  const [legacyPlan, setLegacyPlan] = useState(false)
  const [changingPlan, setChangingPlan] = useState(false)
  const [focusRequest, setFocusRequest] = useState(0)
  const planRequest = useRef(false)
  const planSend = useRef<{planId: string; action: 'approve' | 'resume'; id: string}>(undefined)
  const [model, setModel] = useState<ModelChoice>()
  const [snapshot, setSnapshot] = useState<DesktopHistory>()
  const [older, setOlder] = useState<{turns: DesktopTurn[]; before: number}>()
  const [paging, setPaging] = useState(false)
  const [error, setError] = useState('')
  const [refresh, setRefresh] = useState(0)
  const [historyRefresh, setHistoryRefresh] = useState(0)
  const [stopping, setStopping] = useState(false)
  const [sending, setSending] = useState(false)
  const [submitted, setSubmitted] = useState<{id: string; text: string; prior?: string; files?: File[]}>()
  const [preview, setPreview] = useState<DesktopImageSource>()
  const [draftKey, setDraftKey] = useState(0)
  const images = activeDraft.images
  const [actionsTarget, setActionsTarget] = useState<HTMLElement | null>(null)
  const sessionId = session?.id
  const currentSession = useRef(sessionId)
  currentSession.current = sessionId
  const workspace = workspaces?.find(item => item.id === workspaceID)
  const workspaceKey = workspace?.id
  const currentWorkspace = useRef(workspaceKey)
  currentWorkspace.current = workspaceKey
  const active = snapshot?.active
  const pending = (!!active && !active.error) || !!submitted
  const savedPlanMode = snapshot?.session.planMode ?? session?.planMode
  const planMode = session ? savedPlanMode ?? legacyPlan : draftPlan ?? defaultPlan
  const activePlan = snapshot?.plan
  const pendingPlan = snapshot?.pendingPlan
  const canPausePlan = planMode && activePlan?.status === 'active'
  const planActionsDisabled = !snapshot || !!error || pending || stopping || sending || changingPlan
  const planModeDisabled = session ? !snapshot || !!error || stopping || sending || changingPlan || (pending && !canPausePlan) : !preferencesReady
  const questions = active?.error ? undefined : active?.questions
  const live = active && !active.error && !stopping
  const running = live && !questions?.length
  const activity = live && !error ? turnActivity(active.activity ?? [], !!questions?.length) : undefined
  const retry = running && modelRetryLabels(active.activity ?? [], 'main').get('')
  const liveStatus = running && !retry ? executionStatus(active.activity ?? [], active.tools ?? [], active.streaming ?? !!active.text) : undefined
  const before = older?.before ?? snapshot?.before ?? 0
  const selection = model ?? savedDesktopModel(snapshot?.session ?? session) ?? choice
  const selectedChoice = applyRuntimeModes(selection, runtimeModes(preferences))
  const sessionTitle = snapshot?.session?.title || session?.title || '设备聊天'
  const {scroll, onScroll, preservePagePosition, jumpToLatest, awayFromLatest} = useChatScroll(false, false,
    [snapshot, older, submitted, sessionId], undefined, !!sessionId)

  useEffect(() => {
    const controller = new AbortController()
    let timer: ReturnType<typeof setTimeout>
    async function load() {
      try {
        const {workspaces: items} = await desktopCall(deviceId, 'workspaces', {}, controller.signal)
        if (controller.signal.aborted) return
        setWorkspaces(items ?? [])
        setError('')
      } catch (reason) {
        if (!controller.signal.aborted) setError(errorMessage(reason))
      }
      if (!controller.signal.aborted) timer = setTimeout(() => void load(), 5000)
    }
    void load()
    return () => { controller.abort(); clearTimeout(timer) }
  }, [refresh, deviceId])

  useEffect(() => {
    const controller = new AbortController()
    if (!workspaceKey) { setSessions([]); setSessionCursor(undefined); return }
    void desktopCall(deviceId, 'sessions', {workspace_id: workspaceKey}, controller.signal).then(result => {
      if (!controller.signal.aborted) {
        setSessions(items => {
          const latest = result.sessions ?? []
          return [...latest, ...items.filter(item => !latest.some(session => session.id === item.id))]
        })
        setSessionCursor(result.cursor)
      }
    }).catch(reason => { if (!controller.signal.aborted) report(reason) })
    return () => controller.abort()
  }, [deviceId, workspaceKey, historyRefresh, report])

  useEffect(() => {
    if (!sessionId) return
    const controller = new AbortController()
    let timer: ReturnType<typeof setTimeout>
    async function poll() {
      let busy = false
      try {
        const next = await desktopCall(deviceId, 'history', {session_id: sessionId!, before: -1}, controller.signal)
        if (controller.signal.aborted) return
        setSnapshot(next)
        setSubmitted(previous => {
          if (!previous) return
          if (next.active?.id === previous.id) return previous.files?.length && !next.active.error ? previous : undefined
          const last = next.turns?.at(-1)
          return last && last.id !== previous.prior ? undefined : previous
        })
        busy = Boolean(next.active && !next.active.error)
        setError('')
      } catch (reason) {
        if (!controller.signal.aborted) setError(errorMessage(reason))
      }
      if (!controller.signal.aborted) timer = setTimeout(() => void poll(), busy ? 400 : 1500)
    }
    void poll()
    return () => { controller.abort(); clearTimeout(timer) }
  }, [deviceId, sessionId, historyRefresh])

  useLayoutEffect(() => { jumpToLatest() }, [draftKey])
  useLayoutEffect(() => { setActionsTarget(document.getElementById('chat-actions')) }, [])
  useLayoutEffect(() => {
    onTitle(sessionId ? sessionTitle : '')
    return () => onTitle('')
  }, [onTitle, sessionId, sessionTitle])

  function selectWorkspace(id: DesktopWorkspaceID | '') {
    if (id === workspaceID) return
    setWorkspaceID(id)
    setSessions([])
    setSessionCursor(undefined)
    draft.retry = undefined
    draft.localCreation = undefined
  }

  function openSession(value?: DesktopSession) {
    setSession(value)
    setSnapshot(undefined)
    setOlder(undefined)
    setSubmitted(undefined)
    setPreview(undefined)
    setDraftPlan(draft.plan)
    setLegacyPlan(false)
    planSend.current = undefined
    setModel(undefined)
    setDraftKey(value => value + 1)
  }

  async function send(text: string, paths: string[], requestId: string) {
    if (!workspaceKey || pending || sending) throw new DisplayError('当前无法发送消息')
    setSending(true)
    let current = session
    try {
      if (!current) {
        if (draft.localCreation?.workspace !== workspaceKey) draft.localCreation = {workspace: workspaceKey, id: crypto.randomUUID(), plan: planMode}
        const creation = draft.localCreation
        current = creation.session ??= (await desktopCall(deviceId, 'create', {workspace_id: workspaceKey, plan: creation.plan}, undefined, creation.id)).session
        if (current.planMode !== undefined && current.planMode !== planMode) {
          await desktopCall(deviceId, 'plan_mode', {session_id: current.id, plan: planMode})
          current = creation.session = {...current, planMode}
        }
      }
      const inputImages = paths.flatMap(id => {
        const image = images.get(id)
        return image ? [image] : []
      })
      const legacy = (session ? savedPlanMode : current.planMode) === undefined
      await desktopCall(deviceId, 'send', {session_id: current.id, text, model: selectedChoice.alias, effort: selectedChoice.effort, runtime_mode: selectedChoice.runtimeMode ?? '',
        plan: legacy ? planMode : undefined, images: inputImages}, undefined, requestId)
      if (!session) {
        const opened = current
        draft.localCreation = undefined
        setDraftPlan(undefined)
        if (legacy) setLegacyPlan(planMode)
        setSession(opened)
        setSessions(items => [opened, ...items.filter(item => item.id !== opened.id)])
      }
      const files = activeDraft.getSnapshot().attachments.flatMap(file => file.image ? [file.image] : [])
      setSubmitted({id: requestId, text, prior: snapshot?.turns?.at(-1)?.id, files})
      setHistoryRefresh(value => value + 1)
    } catch (reason) { report(reason); throw reason }
    finally { setSending(false) }
  }

  async function changePlan(action: () => Promise<unknown>) {
    if (planRequest.current) return
    planRequest.current = true
    setChangingPlan(true)
    try {
      await action()
    } catch (reason) { report(reason) }
    finally {
      setHistoryRefresh(value => value + 1)
      planRequest.current = false
      setChangingPlan(false)
    }
  }

  function togglePlanMode(enabled: boolean) {
    if (planModeDisabled) return
    if (!sessionId) {
      draft.plan = enabled
      setDraftPlan(enabled)
    } else if (savedPlanMode === undefined) {
      setLegacyPlan(enabled)
    } else {
      void changePlan(() => desktopCall(deviceId, 'plan_mode', {session_id: sessionId, plan: enabled}))
    }
  }

  function beginPlan(planId: string, action: 'approve' | 'resume') {
    const approving = action === 'approve'
    if (!sessionId || planActionsDisabled || (approving && !planMode)) return
    void changePlan(async () => {
      if (planSend.current?.planId !== planId || planSend.current.action !== action) {
        planSend.current = {planId, action, id: crypto.randomUUID()}
      }
      const {id} = planSend.current
      const planAction = approving
        ? {approve_plan: planId, plan: preferences.disablePlanModeOnApproval === false}
        : {resume_plan: planId}
      await desktopCall(deviceId, 'send', {session_id: sessionId, text: '', ...planAction,
        model: selectedChoice.alias, effort: selectedChoice.effort, runtime_mode: selectedChoice.runtimeMode ?? ''}, undefined, id)
      planSend.current = undefined
      setSubmitted({id, text: approving ? 'Please implement the plan.' : '', prior: snapshot?.turns?.at(-1)?.id})
      jumpToLatest()
    })
  }

  function discardPlan(planId: string) {
    if (!sessionId || planActionsDisabled) return
    void changePlan(() => desktopCall(deviceId, 'discard_plan', {session_id: sessionId, plan_id: planId}))
  }

  async function stop() {
    if (!sessionId || stopping) return
    setStopping(true)
    try {
      await desktopCall(deviceId, 'stop', {session_id: sessionId})
      setHistoryRefresh(value => value + 1)
    } catch (reason) { report(reason) }
    finally { setStopping(false) }
  }

  async function answer(answers: Record<string, string>, dismiss: boolean) {
    if (!sessionId) return
    await desktopCall(deviceId, 'answer', {session_id: sessionId, answers, dismiss})
    setHistoryRefresh(value => value + 1)
  }

  async function loadOlder() {
    if (!sessionId || !before || paging) return
    setPaging(true)
    try {
      const next = await desktopCall(deviceId, 'history', {session_id: sessionId, before})
      if (currentSession.current === sessionId) preservePagePosition(() => {
        setOlder(previous => ({turns: [...(next.turns ?? []), ...(previous?.turns ?? [])], before: next.before}))
      })
    } catch (reason) { report(reason) }
    finally { setPaging(false) }
  }

  async function loadEarlierSessions() {
    if (!sessionCursor || loadingSessions || !workspaceKey) return
    setLoadingSessions(true)
    try {
      const next = await desktopCall(deviceId, 'sessions', {workspace_id: workspaceKey, cursor: sessionCursor})
      if (currentWorkspace.current !== workspaceKey) return
      setSessions(previous => [...previous, ...(next.sessions ?? []).filter(item => !previous.some(session => session.id === item.id))])
      setSessionCursor(next.cursor)
    } catch (reason) { report(reason) }
    finally { setLoadingSessions(false) }
  }

  const latest = snapshot?.turns ?? []
  const past = [...(older?.turns ?? []).filter(turn => !latest.some(item => item.id === turn.id)), ...latest]
  const projects: SidebarMenuItem[] = (workspaces ?? []).map(item => ({
    id: item.id, label: item.name, icon: <FolderIcon />, checked: item.id === workspaceID,
    action: () => selectWorkspace(item.id),
  }))
  const selectedProject = workspaceID ? {
    label: workspace?.name ?? (workspaces || error ? '项目不可用' : '正在读取项目'),
  } : undefined
  const visibleSessions = sessions.filter(item => item.id !== draft.localCreation?.session?.id)
  const actions = actionsTarget && (session || visibleSessions.length > 0 || sessionCursor) ? createPortal(
    <div className="desktop-chat-actions">
      {visibleSessions.length > 0 && <select aria-label="设备聊天记录" value={sessionId ?? ''} disabled={sending || changingPlan}
        onChange={event => openSession(visibleSessions.find(item => item.id === event.target.value))}>
        <option value="" disabled>设备聊天记录</option>
        {visibleSessions.map(item => <option key={item.id} value={item.id}>{item.id === sessionId ? sessionTitle : item.title || '新聊天'}</option>)}
      </select>}
      {sessionCursor && <button type="button" className="chip" disabled={loadingSessions || sending}
        onClick={() => void loadEarlierSessions()}>{loadingSessions ? '正在读取…' : '更多聊天'}</button>}
      {session && <TooltipButton type="button" className="icon" label="新建设备聊天" disabled={sending || changingPlan} onClick={() => openSession()}><SquarePen /></TooltipButton>}
    </div>, actionsTarget) : null
  const status = error ? <p className="error desktop-chat-status" role="alert">{error} <button type="button" className="plain" onClick={() => {
    setRefresh(value => value + 1); setHistoryRefresh(value => value + 1)
  }}>重试</button></p> : workspaces?.length === 0
    ? <p className="subtle desktop-chat-status">此设备没有共享文件夹。</p> : null
  const approved = activePlan && {id: activePlan.id, state: activePlan.status === 'active' ? 'running' : activePlan.status, summary: activePlan.summary}
  const planPrompt = (pendingPlan || approved && approved.state !== 'stopped' && approved.state !== 'budget_exhausted') && <PlanPrompt
    approved={approved} pendingId={pendingPlan?.id} enabled={planMode} busy={changingPlan} disabled={planActionsDisabled}
    approve={id => beginPlan(id, 'approve')} resume={id => beginPlan(id, 'resume')} discard={discardPlan}
    revise={() => setFocusRequest(value => value + 1)} />
  const composer = <Composer key={draftKey} onSend={send} busy={!workspaceKey || pending || sending || changingPlan || (!session ? !preferencesReady : !snapshot)}
    placeholder="发送消息" stop={pending && session ? stop : undefined}
    stopping={stopping} catalog={catalog} choice={selectedChoice} changeModel={async value => {setModel(value); await changeModel(value)}}
    workspaceBar={session ? undefined : (onOpen, busy) => <ComposerWorkspace location={workspaceLocation} projects={projects}
      selectedProject={selectedProject} clearProject={() => selectWorkspace('')} projectLoading={!workspaces && !error} busy={busy || sending}
      onOpen={onOpen} />}
    draft={activeDraft} visible={visible}
    onInputActivity={session ? undefined : onInputActivity} onActionsOpenChange={session ? undefined : onActionsOpenChange}
    refreshCatalog={refreshCatalog} report={report} plan={{enabled: planMode, toggle: togglePlanMode, disabled: planModeDisabled, canPause: canPausePlan}}
    planPrompt={planPrompt} focusRequest={focusRequest}
    openChatSearch={openChatSearch} questionOpen={!!questions?.length}
    localImages={{accept: imageUploadAccept, discard: id => images.delete(id), upload: async (file, signal) => {
      const image = await localImage(file, signal)
      const id = crypto.randomUUID()
      images.set(id, image)
      return id
    }}} />
  if (!session) return <>{actions}<ChatHome {...homeGreeting}>{status}{composer}</ChatHome></>

  const imageCards = (files?: DesktopAttachment[] | File[], turnId?: string) => files?.length
    ? <DesktopImages files={files} deviceId={deviceId} sessionId={session.id} turnId={snapshot?.attachmentRead ? turnId : undefined} preview={setPreview} />
    : null
  const activeFiles = active && submitted?.id === active.id ? submitted.files : active?.images?.attachments
  return <>{actions}
  {preview && <DesktopImagePreview file={preview} close={() => setPreview(undefined)} />}
  <section className="chat-layout desktop-chat" aria-label={sessionTitle}>
    <TaskThreadHost key={session.id} session={session.id} device={deviceId} active={!!active && !active.error} report={report}
      events={[...past.flatMap(turn=>turn.cells ?? []),...active?.activity ?? []]}>
    <div className="chat-center desktop-chat-center">
      <div className="timeline-region">
        <div className="timeline" ref={scroll} onScroll={onScroll}>
          <div className="chat-content">
            {before > 0 && <div className="timeline-history-status"><button className="chip" type="button" disabled={paging}
              onClick={() => void loadOlder()}>{paging ? '正在加载…' : '加载更早的消息'}</button></div>}
            <div className="timeline-body">
              {past.map(turn => <div key={turn.id} data-timeline-message={turn.id}>
                <DesktopPrompt text={turn.prompt} images={imageCards(turn.attachments, turn.id)} />
                {turn.cells?.map((cell, index) => cell.kind==='team' || cell.kind==='runtime'
                  ? index===turn.cells.findIndex(item=>item.kind==='team' || item.kind==='runtime') && <TeamActivity key={index} events={turn.cells} active={false} />
                  : cell.tool && teamControl(cell.tool.name) && turn.cells.some(item=>item.kind==='team') ? null : cell.tool ? <DesktopToolDetails key={index} tool={cell.tool} />
                  : cell.kind === 'proposed_plan' ? <article className="message ordinary-message" key={index}><div className="message-content">
                    <Suspense fallback={<div className="proposal-card"><div className="proposal-preview" /></div>}>
                      <ProposalCard proposal={{markdown: cell.text, before: '', after: ''}} report={report} />
                    </Suspense>
                  </div></article> : cell.attachments?.length ? <DesktopPrompt key={index} text={cell.text} images={imageCards(cell.attachments, turn.id)} />
                  : cell.text ? <DesktopCell key={index} kind={cell.kind} text={cell.text} /> : null)}
              </div>)}
              {active && !past.some(turn => turn.id === active.id) && <div data-timeline-message={active.id}>
                <DesktopPrompt text={active.prompt} images={imageCards(activeFiles, active.images?.turnId)} />
                {active.thought && <DesktopCell kind="reasoning" text={active.thought} />}
                {active.activity && <TeamActivity events={active.activity} active={!active.error} liveWait={liveStatus?.wait} />}
                {active.tools?.filter(tool=>tool.status === 'failed' || !teamControl(tool.name) || !active.activity?.some(item=>item.kind==='team'))
                  .map(tool => <DesktopToolDetails key={tool.id} tool={tool} />)}
                {active.text && <DesktopCell kind="assistant" text={active.text} />}
                {retry && <p className="turn-retry-status" role="status">{retry}</p>}
                <LiveStatus status={liveStatus} />
              </div>}
              {active?.error && <DesktopCell kind="error" text={active.error} />}
              {!active && submitted && <div data-timeline-message="submitted">
                <DesktopPrompt text={submitted.text} images={imageCards(submitted.files)} /><p className="thinking-status" role="status">正在处理…</p>
              </div>}
            </div>
          </div>
        </div>
        <TimelineControls away={awayFromLatest} activity={activity} onJump={jumpToLatest}
          planRunning={!pendingPlan && approved?.state === 'running'}
          runtimeMode={active?.runtimeMode ?? snapshot?.session.selection?.runtimeMode} startedAt={active?.startedAt} />
      </div>
    </div>
    <div className="chat-input desktop-chat-input">
      {status}
      {!!questions?.length && <DesktopQuestions key={active!.id + ':' + questions.map(item => item.id).join(',')}
        questions={questions} answer={answer} report={report} stop={stop} />}
      {composer}
    </div>
    </TaskThreadHost>
  </section></>
}

function DesktopPrompt({text, images}: {text: string; images: ReactNode}) {
  if (!text && !images) return null
  return <article className="message mine ordinary-message"><div className="message-content">
    {images}
    {text && !(images && text === '[attachment]') && <div className="bubble"><Markdown text={text} /></div>}
  </div></article>
}

function DesktopCell({kind, text}: {kind: string; text: string}) {
  if (kind === 'reasoning' || kind === 'thought') return <details className="desktop-tool"><summary>推理过程</summary><Markdown text={text} /></details>
  if (kind === 'error' || kind === 'notice' || kind === 'activity') return <p className={kind === 'error' ? 'error' : 'subtle'}>{text}</p>
  return <article className="message ordinary-message"><div className="message-content"><Markdown text={text} /></div></article>
}

function DesktopToolDetails({tool}: {tool: DesktopTool}) {
  return <details className="desktop-tool">
    <summary>{tool.title || tool.name}{tool.status === 'failed' ? '（失败）' : ''}</summary>
    {tool.detail && <p className="subtle">{tool.detail}</p>}
    {(tool.error || tool.output) && <ToolOutput text={tool.error || tool.output} truncated={false} />}
  </details>
}

function DesktopQuestions({questions, answer, report, stop}: {
  questions: NonNullable<DesktopHistory['active']>['questions']; answer: (values: Record<string, string>, dismiss: boolean) => Promise<void>
  report: Report; stop: () => Promise<void>
}) {
  const [busy, setBusy] = useState(false)
  const [answers, setAnswers] = useState<Record<string, string>>({})
  const submit = useCallback(async () => {
    setBusy(true)
    try { await answer(answers, false) }
    catch (reason) { report(reason); setBusy(false) }
  }, [answer, answers, report])
  return <form className="composer desktop-questions" onSubmit={event => {event.preventDefault(); if (!busy) void submit()}}>
    {questions?.map(item => <fieldset key={item.id} disabled={busy}>
      <legend>{item.text}</legend>
      {item.options?.map(option => <button type="button" className="chip" key={option.label} title={option.description}
        aria-pressed={answers[item.id] === option.label} onClick={() => setAnswers(previous => ({...previous, [item.id]: option.label}))}>{option.label}</button>)}
      <input aria-label={item.text} value={answers[item.id] ?? ''} onChange={event => {
        const value = event.target.value
        setAnswers(previous => ({...previous, [item.id]: value}))
      }} placeholder="输入答案" />
    </fieldset>)}
    <div className="desktop-question-actions">
      <button type="button" className="chip" onClick={() => void stop()}>停止回复</button>
      <button className="primary" disabled={busy || !questions?.every(item => answers[item.id]?.trim())}>提交回答</button>
    </div>
  </form>
}
