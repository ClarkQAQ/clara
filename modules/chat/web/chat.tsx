import { t } from '../../../web/src/shared/i18n'
import { lazy, Suspense, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { SquareTerminal, ChevronRight, Lock, GitBranch, ListTree, MessageSquarePlus, Minimize2 } from 'lucide-react'
import { api } from '../../../web/src/shared/api/api'
import { DisplayError } from '../../../web/src/shared/errors/errors'
import type { Event, Turn } from '../../../web/src/rpc/cloud/v1/conversations_pb'
import { usePwaUpdateGuard } from '../../../web/src/app/pwa/pwa-context'
import { PlanPrompt } from './timeline/plan/plan-prompt'
import { TimelineControls } from './timeline/scroll/timeline-controls'
import { isActiveTurn, modelRetryLabels, turnActivity } from './timeline/process/agent-execution'
import { QuestionCard, QuestionControls, useQuestionCards } from './timeline/plan/agent-questions'
import { buildAgentTurnGroups, type AgentTurnGroup } from './timeline/process/agent-turn-groups'
import { TaskThreadHost } from './tasks/task-thread'
import { AgentTurnNavigation } from './timeline/scroll/agent-turn-navigation'
import { usePreferences } from '../../../web/src/shared/preferences/preferences-context'
import { useChatScroll } from './timeline/scroll/chat-scroll'
import { ClaraAvatar, defaultPersonalAgentAvatarPath } from '@clara/personal-agent/web/clara-avatar'
import { conversationFaceState, faceStatusLabels, useFaceCompletion, useFaceFeedback } from './conversation-face'
import { ClaraTyping } from '@clara/personal-agent/web/clara-chat-status'
import type { ComposerCommand } from './composer/actions/composer-actions'
import { StackIcon } from '../../../web/src/shared/ui/openai-icons'
import { ReplyControls, type DraftActions } from './messages/reply-controls'
import { useTimeline } from './timeline/use-timeline'
import type { ComposerSubmission } from './composer/composer-submission'
import { useChatCommands } from './use-chat-commands'
import { useChatMenu } from './use-chat-menu'
import { ChatMenu, ChatDialogs } from './chat-menu'
import { useMessageInteractions } from './messages/use-message-interactions'
import { TimelineRows } from './timeline/timeline-rows'
import { Composer } from './composer/composer'
import { matchesItem, pendingItems } from './timeline/pending-items'
import type { ChatProps } from './chat-props'

import { OpenTerminal } from './terminals/terminal-context'

const TerminalPanel = lazy(() => import('./terminals/terminal-panel'))

export function Chat(props: ChatProps) {
  const {conversation, viewPlans, onTitle, goHome, openChatSearch, catalog, choice, changeModel, modelSave,
    refreshCatalog, report, project, draft: composerDraft, activity, pageActive, chatOpen, visible, markRead,
    subscribeTimeline, onMissing, claraTopbar, shareFace, sidebarFaceVisible, dock = false, dockPlaceholder,
    filePath, knowledgeContext, knowledgePending, onActivity, onKnowledgeChange} = props
  const {reducedMotion} = usePreferences()
  const [terminal, setTerminal] = useState<string>()
  const canOpenTerminal = !viewPlans && !conversation.archived && !conversation.locked
  const openTerminal = canOpenTerminal ? (id = '') => setTerminal(id) : null
  const [inputActive, setInputActive] = useState(false)
  const faceVisible = conversation.clara && (visible || shareFace && sidebarFaceVisible && conversation.avatarPath === defaultPersonalAgentAvatarPath)
  const face = useFaceFeedback(faceVisible)
  const timeline = useTimeline(conversation.id, !conversation.clara, conversation.clara, subscribeTimeline, onTitle, conversation.clara ? face.receive : undefined)
  const {messages: timelineMessages, turns, events, pendingQuestions, contextOperations, online, missing, hasOlder, paging,
    loadOlder, queue, setQueue, plan: approvedPlan, pendingPlan, editableInput, heartbeatRunning, oldestSequence,
    historyLoadFailed, refreshTimeline, connectionEpoch, retryTurnId, retryMessageId, timelineRevision, turnFiles} = timeline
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
  const interactions = useMessageInteractions(props, timeline, messages)
  const {receipts, startSend, pendingReactions, speakingMessageId, reactionMenu, setReactionMenu} = interactions
  const turnGroups = useMemo(() => {
    if (conversation.clara) return undefined
    const knownGroups = new Map<string, string>()
    for (const group of turnFiles) {
      for (const id of group.messageIds) knownGroups.set(id, group.groupId)
    }
    return buildAgentTurnGroups(messages, knownGroups, events)
  }, [conversation.clara, messages, turnFiles, events])
  const turnNavigation = turnGroups && turnGroups.entries.length > 3 ? turnGroups.entries : undefined
  const [turnTarget, setTurnTarget] = useState<string>()
  const turnTargetTimer = useRef<number>(undefined)
  useEffect(() => () => window.clearTimeout(turnTargetTimer.current), [])
  const [draftActions, setDraftActions] = useState<DraftActions | null>(null)
  const [expandedPreview, expandPreview] = useState<string>()
  useLayoutEffect(() => {
    if (!chatOpen) expandPreview(undefined)
  }, [chatOpen])
  const [startAtTop] = useState(conversation.temporary)
  const [focusRequest, setFocusRequest] = useState(0)
  const options = useChatMenu(props, timeline)
  const {menu, setMenu, openContext, setContextOpen, rename, setCustomize, locking, toggleLock} = options
  const actions = useChatCommands(props, timeline, messages, () => jumpToLatest(), setMenu)
  const {
    running, stopping, stopChat, stopTurnId, contextRequest, contextRequestRef, optimisticContextOperation,
    activeContextOperation, manualContextAction, forceQueue, rewriteContext, rewriteDisabled, planMode, changingPlan,
    planActionsDisabled, planModeDisabled, canPausePlan, togglePlanMode, approvePlan, controlPlan,
    retrying, editingInput, supportsBranch, branchDisabled, branch, branching,
  } = actions
  useEffect(() => {
    if (!missing) return
    if (conversation.temporary) report(new DisplayError(() => t('chat.temporary.ended')))
    onMissing()
  }, [conversation.temporary, missing, onMissing, report])
  const unreadReply = visible && activity && activity.latestReplySequence > activity.readSequence &&
    messages.some(message => message.sequence === activity.latestReplySequence) ? activity.latestReplySequence : 0n
  useEffect(() => {
    if (unreadReply) return markRead(conversation.id, unreadReply)
  }, [conversation.id, markRead, unreadReply])
  const claraTyping = !viewPlans && conversation.clara && online && !conversation.paused && !stopping && running?.state === 'running'
  const savingModel = !!modelSave
  const synchronousQuestion = pendingQuestions.find(event => event.kind === 'question' && event.turnId === running?.id)
  const questions = useQuestionCards(pendingQuestions, running?.id)
  const pendingQuestionSequences = useMemo(() => new Set(pendingQuestions.map(event => event.sequence)), [pendingQuestions])
  const showQuestions = !conversation.clara && !conversation.archived && !conversation.locked
  const questionOpen = showQuestions && questions.open.size > 0
  const compactComposer = dock || conversation.clara || conversation.temporary ? true : questionOpen && 'empty'
  const offPageQuestions = questions.cards.filter(item => !questions.missed(item) && !questions.open.has(item.sequence)
    && !events.some(event => event.sequence === item.sequence))
  const finishedTurn = useMemo(() => turns.reduce<Turn | undefined>((latest, turn) =>
    turn.finishedAt > (latest?.finishedAt ?? 0n) ? turn : latest, undefined), [turns])
  const lastContextOperation = contextOperations.at(-1)
  const lastModelCall = running && events.findLast(event => event.kind === 'model.end' && event.turnId === running.id)
  const contextUsageRevision = connectionEpoch ? [connectionEpoch, timelineRevision, planMode, running?.id, running?.state,
    finishedTurn?.id, finishedTurn?.finishedAt, lastContextOperation?.id, lastContextOperation?.state, lastModelCall?.sequence].join(':') : undefined

  const scrollState = useChatScroll(
    conversation.clara, forceQueue, [messages, events, queue, turns, contextOperations, optimisticContextOperation, pendingPlan?.id, approvedPlan?.state, receipts, claraTyping],
    visible && hasOlder && !paging && !historyLoadFailed && oldestSequence !== undefined ? {before: oldestSequence, load: readOlder} : undefined,
    connectionEpoch > 0)
  const {scroll, preservePagePosition, jumpToLatest, jumpToMessage, onScroll, awayFromLatest} = scrollState
  usePwaUpdateGuard({
    dirty: !!editingInput,
    busy: stopping || changingPlan || branching || retrying || locking ||
      !!contextRequest || pendingReactions.size > 0,
    autoBlocked: visible && (!!running || !!speakingMessageId || awayFromLatest || menu || rename || !!reactionMenu || questionOpen),
  })
  useLayoutEffect(() => {
    const target = props.pendingTarget
    if (!target || !visible || !online || !activity) return
    if (viewPlans || conversation.locked || conversation.archived || !pendingItems(activity).some(item => matchesItem(item, target))) {
      props.clearTarget()
      return
    }
    const root = scroll.current?.closest('.chat-layout')
    if (!root || root.closest('[inert]')) return
    let control: HTMLElement | null
    if (target.kind === 'question') {
      const sequence = BigInt(target.key)
      if (!pendingQuestionSequences.has(sequence)) return
      if (!questions.open.has(sequence)) {
        questions.setOpen(sequence, true)
        return
      }
      control = root.querySelector(`[data-question-id="${sequence}"] textarea`)
    } else if (target.kind === 'plan') {
      if (pendingPlan?.id !== target.key) return
      control = root.querySelector('.plan-prompt button:enabled')
    } else {
      const key = CSS.escape(target.key)
      control = root.querySelector(target.kind === 'device' ? `[data-review-turn="${key}"]` : `[data-timeline-message="${key}"] .message-channel button`)
      if (!control && target.kind === 'delivery' && hasOlder && !paging && !historyLoadFailed) readOlder()
    }
    if (!control) return
    if (target.kind === 'delivery' || target.kind === 'plan') jumpToMessage(target.key)
    control.scrollIntoView({block: 'nearest'})
    control.focus({preventScroll: true})
    props.clearTarget()
  })
  const submittedQuestion = useRef<string>(undefined)
  useLayoutEffect(() => {
    if (!submittedQuestion.current || !messages.some(message =>
      message.questionReplies.some(item => item.questionItemId === submittedQuestion.current))) return
    submittedQuestion.current = undefined
    jumpToLatest()
  }, [messages, pendingQuestions])

  const observedRevision = useRef(timelineRevision)
  useLayoutEffect(() => {
    if (observedRevision.current === timelineRevision) return
    observedRevision.current = timelineRevision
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

  function readOlder() {
    void loadOlder(preservePagePosition).catch(report)
  }

  async function send(text: string, paths: string[], requestId: string, options: ComposerSubmission) {
    const acknowledge = conversation.clara ? startSend() : undefined
    if (modelSave) await modelSave
    // Wait for the rewrite to own the conversation before submitting the queued message.
    if (contextRequestRef.current) await contextRequestRef.current.started
    const result = await (conversation.clara ? api.sendClaraMessage : api.sendMessage)({id:conversation.id, text:options.composerContent ? '' : text, requestId, attachmentPaths:paths, ...options, modelSelection:choice})
    if (result.status !== 'removed') {
      acknowledge?.(result.messageId)
      if (!conversation.clara && (editableInput || retryTurnId || retryMessageId || turns.some(turn => turn.continueSequence > 0n))) void refreshTimeline()
    }
    onActivity?.()
    // Wait for ResizeObserver to measure the cleared composer before pinning the timeline.
    requestAnimationFrame(() => requestAnimationFrame(jumpToLatest))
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
  const progressEvent = currentEvents.findLast(event => ['tool','tool.call','step','resume','task','plan'].includes(event.kind))
  const residentRetry = conversation.clara && running?.state === 'running' ? modelRetryLabels(currentEvents, 'main').get('') : undefined
  const toolStatus: Record<string,string> = {
    clara__message__send:t('chat.activity.writing'), clara__channel__list:t('chat.activity.channels'), clara__inbox__read:t('chat.activity.inbox'), clara__context__list:t('chat.activity.history'), clara__session__list:t('chat.activity.chats'),
    clara__context__compress:t('chat.activity.memory'), clara__context__fold:t('chat.activity.memory'), shell:t('chat.activity.tasks'), bash:t('chat.activity.tasks'), codemode:t('chat.activity.tasks'),
    read:t('chat.activity.reference'), clara__library__list:t('chat.activity.files'), clara__library__search:t('chat.activity.searchResources'), clara__source__list:t('chat.activity.searchFiles'),
  }
  const faceState = conversation.clara
    ? conversationFaceState({online, paused: conversation.paused, heartbeatRunning, organizing: forceQueue, running, turns, events, queued: !!queue?.messages.length})
    : 'idle'
  const faceStatus = faceStatusLabels[faceState]
  const residentStatus = viewPlans ? t('common.state.paused') : !online ? faceStatusLabels.connecting : stopping ? t('chat.activity.stopping')
    : conversation.paused ? faceStatusLabels.paused
    : heartbeatRunning ? t('chat.activity.tick')
    : faceState === 'waiting' ? faceStatus
    : residentRetry ?? (forceQueue ? faceStatusLabels.organizing : running?.state === 'running'
      ? progressEvent?.kind === 'tool' || progressEvent?.kind === 'tool.call' ? toolStatus[progressEvent.tool?.name || progressEvent.text] ?? t('chat.activity.busy')
        : progressEvent?.kind === 'task' ? t('chat.activity.team') : progressEvent?.kind === 'plan' ? t('chat.activity.planning') : faceStatusLabels.thinking
      : running?.state === 'queued' || faceState === 'error' ? faceStatus : '')
  const residentActive = !viewPlans && online && !conversation.paused && !stopping && (heartbeatRunning || forceQueue || !!running)

  const plan = conversation.clara ? undefined : {
    enabled: planMode, toggle: togglePlanMode, disabled: planModeDisabled, canPause: canPausePlan,
  }
  const planPrompt = !conversation.clara && (pendingPlan || approvedPlan && approvedPlan.state !== 'discarded') && <PlanPrompt
    approved={approvedPlan} pendingId={pendingPlan?.id} enabled={planMode} busy={changingPlan} disabled={planActionsDisabled}
    approve={approvePlan} revise={() => setFocusRequest(value => value + 1)} resume={id => controlPlan(id, 'resume')}
    discard={id => controlPlan(id, 'discard')} />
  const inspectContext: ComposerCommand = {
    id: 'inspect-context', name: t('chat.action.context'), icon: ListTree, aliases: [t('chat.action.contextDescription'), '/context'], run: openContext,
  }
  const contextCommands: ComposerCommand[] = [
    {id: 'compact', name: t('chat.action.compact'), icon: Minimize2, aliases: [t('chat.action.compactDescription'), '/compact'],
      disabled: rewriteDisabled, run: () => void rewriteContext('compress')},
    {id: 'fold', name: t('chat.action.fold'), icon: StackIcon, aliases: [t('chat.action.foldDescription'), '/fold'],
      disabled: rewriteDisabled, run: () => void rewriteContext('fold')},
  ]
  const branchCommand: ComposerCommand[] = supportsBranch ? [
    {id: 'fork', name: t('chat.action.branch'), icon: GitBranch, aliases: [t('chat.action.branchDescription'), '/fork'],
      disabled: branchDisabled, run: () => void branch()},
  ] : []
  const terminalCommands: ComposerCommand[] = openTerminal
    ? [{id: 'terminal', name: t('chat.terminal.title'), icon: SquareTerminal, aliases: ['/terminal'], run: () => openTerminal()}] : []
  const commands: ComposerCommand[] = [...terminalCommands, ...branchCommand, inspectContext, ...contextCommands,
    {id: 'new-chat', name: t('chat.action.new'), icon: MessageSquarePlus, aliases: [t('chat.action.newDescription'), '/new'], run: goHome},
  ]

  const chatActions = !viewPlans && !conversation.temporary && <ChatMenu chat={props} actions={actions}
    options={options} residentStatus={residentStatus} queue={queue} messages={messages} inspectContext={inspectContext} />
  const claraCaption = conversation.clara && <>
    <h1 title={conversation.title}>{conversation.title}</h1>
    <span className="clara-status" role="status" aria-live={stopping ? 'off' : 'polite'} data-retrying={!!residentRetry} data-active={residentActive}>{residentStatus}</span>
  </>
  const claraIdentity = conversation.clara && <div className="clara-identity">
    <ClaraAvatar size="large" path={conversation.avatarPath} color={conversation.color} name={conversation.title} shared={shareFace ? 'primary' : undefined}
      face={{state: faceState, expression: face.reaction, interactive: true, visible, reducedMotion, inputActive, statusLabel: residentStatus || faceStatus}} />
    {viewPlans ? <div className="clara-caption">{claraCaption}</div>
      : <button type="button" className="clara-caption" onClick={()=>setCustomize(true)} aria-label={t('chat.menu.customize', { title: conversation.title })}>{claraCaption}</button>}
  </div>

  return <OpenTerminal.Provider value={openTerminal}><div className={'chat-layout ' + (conversation.clara ? 'clara-chat' : 'ordinary-chat')}
    data-color={conversation.color} data-start-at-top={startAtTop || undefined} data-mobile-topbar={!!claraTopbar || undefined}>
    {claraTopbar ? createPortal(<>{claraIdentity}{chatActions}</>, claraTopbar) : chatActions}
    <TaskThreadHost key={conversation.id} session={conversation.id} active={!!running} events={events} report={report}>
    <div className="chat-center">
      {!claraTopbar && claraIdentity}
      <div className="timeline-region" data-turn-navigation={turnNavigation ? '' : undefined}>
        <div className="timeline" ref={scroll} onScroll={onScroll} tabIndex={conversation.clara ? -1 : undefined}
          role={conversation.clara ? 'region' : undefined} aria-label={conversation.clara ? t('chat.messages') : undefined}
          data-following={conversation.clara && !awayFromLatest || undefined}>
          <div className="chat-content">
            {hasOlder && <div className="timeline-history-status">
              <span role="status">{paging ? t('chat.loadingEarlier') : ''}</span>
              {historyLoadFailed && !paging && <button type="button" className="chip" onClick={readOlder}>{t('chat.retryEarlier')}</button>}
            </div>}
            <div className="timeline-body">
              {!online && <p className="subtle centered">{t('chat.reconnecting')}</p>}
              {!viewPlans && conversation.clara && messages.length === 0 && <div className="clara-welcome"><button className="chip" onClick={()=>setCustomize(true)}>{t('chat.customize')} {conversation.title} <ChevronRight /></button></div>}
              <ReplyControls value={{draft: draftActions, expanded: expandedPreview, expand: expandPreview}}>
                <QuestionControls value={showQuestions ? questions : undefined}>
                <TimelineRows chat={props} timeline={timeline} actions={actions} options={options}
                  interactions={interactions} scrollState={scrollState} messages={messages} processes={processes}
                  turnGroups={turnGroups} turnTarget={turnTarget} pendingQuestionSequences={pendingQuestionSequences}
                  focusComposer={() => setFocusRequest(value => value + 1)} />
                </QuestionControls>
              </ReplyControls>
              {conversation.clara && <ClaraTyping open={claraTyping && !residentRetry} name={conversation.title} />}
            </div>
          </div>
        </div>
        {turnNavigation && <AgentTurnNavigation entries={turnNavigation} scroll={scroll} onJump={jumpToTurn} />}
        <TimelineControls away={awayFromLatest} activity={timelineActivity} personal={conversation.clara}
          plan={!pendingPlan && approvedPlan?.state === 'running' && running?.state === 'running' && approvedPlan.turnId === running.id ? approvedPlan : undefined}
          runtimeMode={running?.state === 'running' ? running.runtimeMode : undefined} startedAt={running?.startedAt}
          onJump={event => {
            if (conversation.clara && event.detail === 0) scroll.current?.focus({preventScroll: true})
            jumpToLatest()
          }}>
          {showQuestions && questions.cards.length > 0 && <section ref={scrollState.setQuestionStack} className="question-stack" aria-label={t('chat.questions.pending')} hidden={!questionOpen && !offPageQuestions.length}>
            {questions.cards.map(event => <QuestionCard key={event.sequence.toString()} event={event} conversation={conversation.id}
              hidden={!questions.open.has(event.sequence)} reopened={questions.missed(event)} onOpenChange={open => questions.setOpen(event.sequence, open)}
              disabled={!online || savingModel || stopping} report={report} onSubmit={itemID => {
                if (!itemID) return
                submittedQuestion.current = itemID
                jumpToLatest()
              }} />)}
            {offPageQuestions.map(item => <button key={item.sequence.toString()} type="button" className="chip" onClick={() => questions.setOpen(item.sequence, true)}>{t('chat.questions.answer')}</button>)}
          </section>}
        </TimelineControls>
      </div>
      <div className="chat-input">
        {viewPlans && <div className="locked-chat-input">
          <span><Lock aria-hidden="true" />{t('chat.planRequired')}</span>
          <button type="button" className="chip" onClick={viewPlans}>{t('billing.plan.view')}</button>
        </div>}
        {!viewPlans && conversation.paused && <span className="chat-badge">{t('chat.paused', { name: conversation.title })}</span>}
        {conversation.locked && <div className="locked-chat-input">
          <span><Lock />{t('chat.locked')}</span>
          <button type="button" className="chip" disabled={locking} onClick={() => void toggleLock()}>{t('chat.menu.unlock')}</button>
        </div>}
        {conversation.archived && !conversation.locked && <p className="subtle centered">{t('chat.archived')}</p>}
        {conversation.temporary && (conversation.locked || conversation.archived) &&
          <div className="context-fallback">
            <button type="button" className="chip" aria-haspopup="dialog" onClick={openContext}>{inspectContext.name}</button>
          </div>}
        {!viewPlans && !conversation.archived && <Composer personal={conversation.clara} suspended={conversation.locked} compact={compactComposer} onSend={send} conversationId={conversation.id} queue={queue} setQueue={setQueue} catalog={catalog} choice={choice} changeModel={changeModel} refreshCatalog={refreshCatalog} report={report} busy={retrying || changingPlan} placeholder={dockPlaceholder ?? t('chat.send')} focusRequest={focusRequest} project={project} connectionEpoch={connectionEpoch} timelineRevision={connectionEpoch ? timelineRevision : undefined} contextUsageRevision={contextUsageRevision}
          promptSuggestion={!running && !pendingPlan && !pendingQuestions.length && !activeContextOperation ? timeline.promptSuggestion : undefined}
          draft={composerDraft} draftActions={conversation.clara ? undefined : setDraftActions} plan={plan} commands={commands} openChatSearch={openChatSearch} filePath={filePath} knowledgeContext={knowledgeContext} knowledgePending={knowledgePending} docked={dock}
          planIconOnly={conversation.temporary}
          onInputActivity={conversation.clara ? setInputActive : undefined} pageActive={pageActive} visible={visible}
          planPrompt={planPrompt}
          sleeping={timelineActivity === 'sleeping' && running?.runtimeMode === 'persistent'}
          forceQueue={forceQueue} allowFollowups={forceQueue || !!running}
          stop={manualContextAction || stopTurnId ? stopChat : undefined} stopping={stopping}
          stopLabel={manualContextAction ? manualContextAction === 'fold' ? t('chat.stopFolding') : t('chat.stopCompacting') : undefined} />}
      </div>
      {canOpenTerminal && visible && terminal !== undefined && <Suspense fallback={null}>
        <TerminalPanel key={conversation.id + terminal} id={conversation.id} target={terminal} close={() => setTerminal(undefined)} report={report} />
      </Suspense>}
    </div>
    </TaskThreadHost>
    <ChatDialogs chat={props} options={options} />
  </div></OpenTerminal.Provider>
}
