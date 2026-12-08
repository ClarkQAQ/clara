import { lazy, Suspense, useCallback, useEffect, useLayoutEffect, useRef, useState, type ComponentType, type ReactNode } from 'react'
import { createPortal } from 'react-dom'
import { SquarePen } from 'lucide-react'
import { Markdown, PlanPrompt } from './agent-timeline'
import { ChatHome, ComposerWorkspace, type ChatHomeProps, type ComposerWorkspaceProps } from './chat-home'
import { useChatScroll } from './chat-scroll'
import { chooseDesktopFolder, desktopCall, desktopDevices, savedDesktopModel, ungroupedDesktopWorkspace,
  type DesktopDevice, type DesktopHistory, type DesktopImage, type DesktopLocation, type DesktopSession,
  type DesktopTool, type DesktopTurn, type DesktopWorkspace, type DesktopWorkspaceID } from './desktop-api'
import { ToolOutput } from './diff-code'
import { DisplayError, errorMessage } from './errors'
import { clearHomeComposerDraft, type HomeComposerDraft } from './home-composer-draft'
import { ArrowDownIcon, FolderIcon } from './openai-icons'
import { usePreferences } from './preferences'
import type { SidebarMenuItem } from './sidebar-menu'
import { TooltipButton } from './tooltip'
import type { ModelChoice } from './reasoning'
import type { ListModelsResponse } from './rpc/cloud/v1/models_pb'
import './desktop.css'

type Report = (error: unknown) => void
type LocalLocation = Exclude<DesktopLocation, {kind: 'cloud'}>

const imageTypes = 'image/png,image/jpeg,image/gif,image/webp'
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
  draft?: HomeComposerDraft
  onInputActivity?: (active: boolean) => void
  onActionsOpenChange?: (open: boolean) => void
  visible?: boolean
}

function localImage(file: File, signal: AbortSignal): Promise<DesktopImage> {
  if (!imageTypes.split(',').includes(file.type)) throw new DisplayError('请选择 PNG、JPEG、GIF 或 WebP 图片')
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
      resolve({mediaType: file.type, data: url.slice(url.indexOf(',') + 1)})
    }
    reader.readAsDataURL(file)
  })
}

export function DesktopChat({location, workspaceLocation, homeGreeting, homePlaceholder, workspaceID, setWorkspaceID, draft,
  onInputActivity, onActionsOpenChange, visible, catalog, choice, changeModel, refreshCatalog, report, openChatSearch, onTitle, Composer}: {
  location: LocalLocation; workspaceLocation: ComposerWorkspaceProps['location']; homeGreeting: Omit<ChatHomeProps, 'children'>
  homePlaceholder: string; workspaceID: DesktopWorkspaceID | ''; setWorkspaceID: (id: DesktopWorkspaceID | '') => void; draft: HomeComposerDraft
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
  const [submitted, setSubmitted] = useState<{id: string; text: string; prior?: string}>()
  const [choosingFolder, setChoosingFolder] = useState(false)
  const [draftKey, setDraftKey] = useState(0)
  const sessionImages = useRef(new Map<string, DesktopImage>())
  const images = session ? sessionImages.current : draft.images
  const [actionsTarget, setActionsTarget] = useState<HTMLElement | null>(null)
  const sessionId = session?.id
  const currentSession = useRef(sessionId)
  currentSession.current = sessionId
  const workspace = workspaces?.find(item => item.id === workspaceID)
  const workspaceKey = workspace?.id || (!workspaceID && location.kind === 'native' ? ungroupedDesktopWorkspace : '')
  const currentWorkspace = useRef(workspaceKey)
  currentWorkspace.current = workspaceKey
  const target = useRef(location)
  target.current = location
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
  const choosing = sending || choosingFolder
  const before = older?.before ?? snapshot?.before ?? 0
  const selectedChoice = model ?? savedDesktopModel(snapshot?.session ?? session) ?? choice
  const sessionTitle = snapshot?.session?.title || session?.title || '本地聊天'
  const {scroll, onScroll, preservePagePosition, jumpToLatest, awayFromLatest} = useChatScroll(false, false,
    [snapshot, older, submitted, sessionId])

  useEffect(() => {
    const controller = new AbortController()
    let timer: ReturnType<typeof setTimeout>
    async function load() {
      try {
        const {workspaces: items} = await desktopCall(target.current, 'workspaces', {}, controller.signal)
        if (controller.signal.aborted) return
        setWorkspaces(items ?? [])
        setError('')
      } catch (reason) {
        if (!controller.signal.aborted) setError(errorMessage(reason))
      }
      if (!controller.signal.aborted && location.kind === 'device') timer = setTimeout(() => void load(), 5000)
    }
    void load()
    return () => { controller.abort(); clearTimeout(timer) }
  }, [refresh, location.kind])

  useEffect(() => {
    const controller = new AbortController()
    if (!workspaceKey) { setSessions([]); setSessionCursor(undefined); return }
    void desktopCall(target.current, 'sessions', {workspace_id: workspaceKey}, controller.signal).then(result => {
      if (!controller.signal.aborted) {
        setSessions(items => {
          const latest = result.sessions ?? []
          return [...latest, ...items.filter(item => !latest.some(session => session.id === item.id))]
        })
        setSessionCursor(result.cursor)
      }
    }).catch(reason => { if (!controller.signal.aborted) report(reason) })
    return () => controller.abort()
  }, [workspaceKey, historyRefresh, report])

  useEffect(() => {
    if (!sessionId) return
    const controller = new AbortController()
    let timer: ReturnType<typeof setTimeout>
    async function poll() {
      let busy = false
      try {
        const next = await desktopCall(target.current, 'history', {session_id: sessionId!, before: -1}, controller.signal)
        if (controller.signal.aborted) return
        setSnapshot(next)
        setSubmitted(previous => {
          if (!previous) return
          const last = next.turns?.at(-1)
          return next.active?.id === previous.id || (last && last.id !== previous.prior) ? undefined : previous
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
  }, [sessionId, historyRefresh])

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
    setDraftPlan(draft.plan)
    setLegacyPlan(false)
    planSend.current = undefined
    setModel(undefined)
    setDraftKey(value => value + 1)
    sessionImages.current.clear()
  }

  async function pickFolder() {
    if (choosingFolder) return
    setChoosingFolder(true)
    try {
      const selected = await chooseDesktopFolder()
      if (!selected?.id) return
      setWorkspaces(items => [...(items ?? []).filter(item => item.id !== selected.id), selected])
      selectWorkspace(selected.id)
      setRefresh(value => value + 1)
    } catch (reason) { report(reason) }
    finally { setChoosingFolder(false) }
  }

  async function send(text: string, paths: string[], requestId: string) {
    if (!workspaceKey || pending || sending) throw new DisplayError('当前无法发送消息')
    setSending(true)
    let current = session
    try {
      if (!current) {
        if (draft.localCreation?.workspace !== workspaceKey) draft.localCreation = {workspace: workspaceKey, id: crypto.randomUUID(), plan: planMode}
        const creation = draft.localCreation
        current = creation.session ??= (await desktopCall(location, 'create', {workspace_id: workspaceKey, plan: creation.plan}, undefined, creation.id)).session
        if (current.planMode !== undefined && current.planMode !== planMode) {
          await desktopCall(location, 'plan_mode', {session_id: current.id, plan: planMode})
          current = creation.session = {...current, planMode}
        }
      }
      const inputImages = paths.flatMap(id => {
        const image = images.get(id)
        return image ? [image] : []
      })
      const legacy = (session ? savedPlanMode : current.planMode) === undefined
      await desktopCall(location, 'send', {session_id: current.id, text, model: selectedChoice.alias, effort: selectedChoice.effort,
        plan: legacy ? planMode : undefined, images: inputImages}, undefined, requestId)
      if (!session) {
        const opened = current
        clearHomeComposerDraft(draft)
        setDraftPlan(undefined)
        if (legacy) setLegacyPlan(planMode)
        setSession(opened)
        setSessions(items => [opened, ...items.filter(item => item.id !== opened.id)])
      }
      setSubmitted({id: requestId, text, prior: snapshot?.turns?.at(-1)?.id})
      paths.forEach(id => images.delete(id))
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
      void changePlan(() => desktopCall(location, 'plan_mode', {session_id: sessionId, plan: enabled}))
    }
  }

  function beginPlan(planId: string, action: 'approve' | 'resume') {
    if (!sessionId || planActionsDisabled || !planMode) return
    void changePlan(async () => {
      if (planSend.current?.planId !== planId || planSend.current.action !== action) {
        planSend.current = {planId, action, id: crypto.randomUUID()}
      }
      const {id} = planSend.current
      await desktopCall(location, 'send', {session_id: sessionId, text: '', model: selectedChoice.alias, effort: selectedChoice.effort,
        approve_plan: action === 'approve' ? planId : undefined, resume_plan: action === 'resume' ? planId : undefined}, undefined, id)
      planSend.current = undefined
      setSubmitted({id, text: '', prior: snapshot?.turns?.at(-1)?.id})
      jumpToLatest()
    })
  }

  function discardPlan(planId: string) {
    if (!sessionId || planActionsDisabled) return
    void changePlan(() => desktopCall(location, 'discard_plan', {session_id: sessionId, plan_id: planId}))
  }

  async function stop() {
    if (!sessionId || stopping) return
    setStopping(true)
    try {
      await desktopCall(location, 'stop', {session_id: sessionId})
      setHistoryRefresh(value => value + 1)
    } catch (reason) { report(reason) }
    finally { setStopping(false) }
  }

  async function answer(answers: Record<string, string>, dismiss: boolean) {
    if (!sessionId) return
    await desktopCall(location, 'answer', {session_id: sessionId, answers, dismiss})
    setHistoryRefresh(value => value + 1)
  }

  async function loadOlder() {
    if (!sessionId || !before || paging) return
    setPaging(true)
    try {
      const next = await desktopCall(location, 'history', {session_id: sessionId, before})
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
      const next = await desktopCall(location, 'sessions', {workspace_id: workspaceKey, cursor: sessionCursor})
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
      {visibleSessions.length > 0 && <select aria-label="本地聊天记录" value={sessionId ?? ''} disabled={choosing || changingPlan}
        onChange={event => openSession(visibleSessions.find(item => item.id === event.target.value))}>
        <option value="" disabled>本地聊天记录</option>
        {visibleSessions.map(item => <option key={item.id} value={item.id}>{item.id === sessionId ? sessionTitle : item.title || '新聊天'}</option>)}
      </select>}
      {sessionCursor && <button type="button" className="chip" disabled={loadingSessions || choosing}
        onClick={() => void loadEarlierSessions()}>{loadingSessions ? '正在读取…' : '更多聊天'}</button>}
      {session && <TooltipButton type="button" className="icon" label="新建本地聊天" disabled={sending || changingPlan} onClick={() => {
        clearHomeComposerDraft(draft)
        openSession()
      }}><SquarePen /></TooltipButton>}
    </div>, actionsTarget) : null
  const status = error ? <p className="error desktop-chat-status" role="alert">{error} <button type="button" className="plain" onClick={() => {
    setRefresh(value => value + 1); setHistoryRefresh(value => value + 1)
  }}>重试</button></p> : location.kind === 'device' && workspaces?.length === 0
    ? <p className="subtle desktop-chat-status">此设备没有共享文件夹。</p> : null
  const approved = activePlan && {id: activePlan.id, state: activePlan.status === 'active' ? 'running' : activePlan.status, summary: activePlan.summary}
  const planPrompt = (pendingPlan || approved && approved.state !== 'stopped' && approved.state !== 'budget_exhausted') && <PlanPrompt
    approved={approved} pendingId={pendingPlan?.id} enabled={planMode} busy={changingPlan} disabled={planActionsDisabled}
    approve={id => beginPlan(id, 'approve')} resume={id => beginPlan(id, 'resume')} discard={discardPlan}
    revise={() => setFocusRequest(value => value + 1)} />
  const composer = <Composer key={draftKey} onSend={send} busy={!workspaceKey || pending || sending || changingPlan || (!session ? !preferencesReady : !snapshot)}
    placeholder={session ? '发送消息' : homePlaceholder} stop={pending && session ? stop : undefined}
    stopping={stopping} catalog={catalog} choice={selectedChoice} changeModel={async value => {setModel(value); await changeModel(value)}}
    workspaceBar={session ? undefined : (onOpen, busy) => <ComposerWorkspace location={workspaceLocation} projects={projects}
      selectedProject={selectedProject} clearProject={() => selectWorkspace('')} projectLoading={!workspaces && !error} busy={busy || choosing}
      projectAction={location.kind === 'native' ? {id: 'choose-folder', label: '选择本机文件夹…', icon: <FolderIcon />, action: () => void pickFolder()} : undefined}
      onOpen={onOpen} />}
    draft={session ? undefined : draft} visible={visible}
    onInputActivity={session ? undefined : onInputActivity} onActionsOpenChange={session ? undefined : onActionsOpenChange}
    refreshCatalog={refreshCatalog} report={report} plan={{enabled: planMode, toggle: togglePlanMode, disabled: planModeDisabled, canPause: canPausePlan}}
    planPrompt={planPrompt} focusRequest={focusRequest}
    openChatSearch={openChatSearch} questionOpen={!!questions?.length}
    localImages={{accept: imageTypes, discard: id => images.delete(id), upload: async (file, signal) => {
      const image = await localImage(file, signal)
      const id = crypto.randomUUID()
      images.set(id, image)
      return id
    }}} />
  if (!session) return <>{actions}<ChatHome {...homeGreeting}>{status}{composer}</ChatHome></>

  return <>{actions}<section className="chat-layout desktop-chat" aria-label={sessionTitle}>
    <div className="chat-center desktop-chat-center">
      <div className="timeline-region">
        <div className="timeline" ref={scroll} onScroll={onScroll}>
          <div className="chat-content">
            {before > 0 && <div className="timeline-history-status"><button className="chip" type="button" disabled={paging}
              onClick={() => void loadOlder()}>{paging ? '正在加载…' : '加载更早的消息'}</button></div>}
            <div className="timeline-body">
              {past.map(turn => <div key={turn.id} data-timeline-message={turn.id}>
                <DesktopPrompt text={turn.prompt} />
                {turn.cells?.map((cell, index) => cell.tool ? <DesktopToolDetails key={index} tool={cell.tool} />
                  : cell.kind === 'proposed_plan' ? <article className="message ordinary-message" key={index}><div className="message-content">
                    <Suspense fallback={<div className="proposal-card"><div className="proposal-preview" /></div>}>
                      <ProposalCard proposal={{markdown: cell.text, before: '', after: ''}} report={report} />
                    </Suspense>
                  </div></article> : cell.text ? <DesktopCell key={index} kind={cell.kind} text={cell.text} />
                  : cell.attachments?.length ? <div className="composer-attachments" key={index}>
                    {cell.attachments.map((attachment, offset) => <span key={attachment.hash + ':' + offset} className="attachment-chip">{attachment.filename}</span>)}
                  </div> : null)}
              </div>)}
              {active && !past.some(turn => turn.id === active.id) && <div data-timeline-message={active.id}>
                <DesktopPrompt text={active.prompt} />
                {active.thought && <DesktopCell kind="reasoning" text={active.thought} />}
                {active.tools?.map(tool => <DesktopToolDetails key={tool.id} tool={tool} />)}
                {active.text && <DesktopCell kind="assistant" text={active.text} />}
                {!active.text && !active.error && !active.questions?.length && <p className="subtle" role="status">正在处理…</p>}
              </div>}
              {active?.error && <DesktopCell kind="error" text={active.error} />}
              {!active && submitted && <div data-timeline-message="submitted">
                <DesktopPrompt text={submitted.text} /><p className="subtle" role="status">正在处理…</p>
              </div>}
            </div>
          </div>
        </div>
        {awayFromLatest && <TooltipButton className="icon jump-latest" label="返回最新消息" onClick={jumpToLatest}><ArrowDownIcon /></TooltipButton>}
      </div>
    </div>
    <div className="chat-input desktop-chat-input">
      {status}
      {!!questions?.length && <DesktopQuestions key={active!.id + ':' + questions.map(item => item.id).join(',')}
        questions={questions} answer={answer} report={report} stop={stop} />}
      {composer}
    </div>
  </section></>
}

function DesktopPrompt({text}: {text: string}) {
  return text ? <article className="message mine ordinary-message"><div className="message-content"><div className="bubble"><Markdown text={text} /></div></div></article> : null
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
