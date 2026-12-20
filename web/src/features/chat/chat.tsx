import { useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { ChevronRight, Lock, GitBranch, ListTree, MessageSquarePlus, Minimize2 } from 'lucide-react'
import { api } from '../../shared/api/api'
import { DisplayError } from '../../shared/errors/errors'
import type { Event, Turn } from '../../rpc/cloud/v1/conversations_pb'
import { usePwaUpdateGuard } from '../../app/pwa/pwa-context'
import { PlanPrompt } from './timeline/plan/plan-prompt'
import { TimelineControls } from './timeline/scroll/timeline-controls'
import { isActiveTurn, modelRetryLabels, turnActivity } from './timeline/process/agent-execution'
import { QuestionCard, QuestionControls } from './timeline/plan/agent-questions'
import { buildAgentTurnGroups, type AgentTurnGroup } from './timeline/process/agent-turn-groups'
import { TaskThreadHost } from './tasks/task-thread'
import { AgentTurnNavigation } from './timeline/scroll/agent-turn-navigation'
import { usePreferences } from '../../shared/preferences/preferences-context'
import { useChatScroll } from './timeline/scroll/chat-scroll'
import { ClaraAvatar, defaultPersonalAgentAvatarPath } from '../personal-agent/clara-avatar'
import { conversationFaceState, faceStatusLabels, useFaceCompletion, useFaceFeedback } from './conversation-face'
import { ClaraTyping } from '../personal-agent/clara-chat-status'
import type { ComposerCommand } from './composer/actions/composer-actions'
import { StackIcon } from '../../shared/ui/openai-icons'
import { ReplyControls, type DraftActions } from './messages/reply-controls'
import { useTimeline } from './timeline/use-timeline'
import type { ComposerSubmission } from './composer/composer-submission'
import { useChatCommands } from './use-chat-commands'
import { useChatMenu } from './use-chat-menu'
import { ChatMenu, ChatDialogs } from './chat-menu'
import { useMessageInteractions } from './messages/use-message-interactions'
import { TimelineRows } from './timeline/timeline-rows'
import { Composer } from './composer/composer'
import type { ChatProps } from './chat-props'

export function Chat(props: ChatProps) {
  const {conversation, viewPlans, onTitle, goHome, openChatSearch, catalog, choice, changeModel, modelSave,
    refreshCatalog, report, project, draft: composerDraft, activity, pageActive, chatOpen, visible, markRead,
    subscribeTimeline, onMissing, claraTopbar, shareFace, sidebarFaceVisible, dock = false, dockPlaceholder,
    filePath, knowledgeContext, knowledgePending, onActivity, onKnowledgeChange} = props
  const {reducedMotion} = usePreferences()
  const [inputActive, setInputActive] = useState(false)
  const faceVisible = conversation.clara && (visible || shareFace && sidebarFaceVisible && conversation.avatarPath === defaultPersonalAgentAvatarPath)
  const face = useFaceFeedback(faceVisible)
  const timeline = useTimeline(conversation.id, !conversation.clara, conversation.clara, subscribeTimeline, onTitle, conversation.clara ? face.receive : undefined)
  const {messages: timelineMessages, turns, events, pendingQuestions, contextOperations, online, missing, hasOlder, paging,
    loadOlder, queue, setQueue, plan: approvedPlan, pendingPlan, editableInput, heartbeatRunning, oldestSequence,
    historyLoadFailed, refreshTimeline, connectionEpoch, retryTurnId, retryMessageId, timelineRevision, turnFiles,
    branchAfterMessageSequence = conversation.branchAfterMessageSequence} = timeline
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
    return buildAgentTurnGroups(messages, branchAfterMessageSequence, knownGroups, events)
  }, [conversation.clara, branchAfterMessageSequence, messages, turnFiles, events])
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
    if (conversation.temporary) report(new DisplayError('临时聊天已结束'))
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
  const [hiddenQuestions, setHiddenQuestions] = useState(() => new Set<bigint>())
  const reopenQuestion = (sequence: bigint) => setHiddenQuestions(current => {
    const next = new Set(current)
    next.delete(sequence)
    return next
  })
  const pendingQuestionSequences = useMemo(() => new Set(pendingQuestions.map(event => event.sequence)), [pendingQuestions])
  const showQuestions = !conversation.clara && !conversation.archived && !conversation.locked
  const questionOpen = showQuestions && pendingQuestions.some(event => !hiddenQuestions.has(event.sequence))
  const finishedTurn = useMemo(() => turns.reduce<Turn | undefined>((latest, turn) =>
    turn.finishedAt > (latest?.finishedAt ?? 0n) ? turn : latest, undefined), [turns])
  const lastContextOperation = contextOperations.at(-1)
  const lastModelCall = running && events.findLast(event => event.kind === 'model.end' && event.turnId === running.id)
  const contextUsageRevision = connectionEpoch ? [connectionEpoch, timelineRevision, planMode, running?.id, running?.state,
    finishedTurn?.id, finishedTurn?.finishedAt, lastContextOperation?.id, lastContextOperation?.state, lastModelCall?.sequence].join(':') : undefined

  const scrollState = useChatScroll(
    conversation.clara, forceQueue, [messages, events, turns, contextOperations, optimisticContextOperation, pendingPlan?.id, approvedPlan?.state, receipts, claraTyping],
    visible && hasOlder && !paging && !historyLoadFailed && oldestSequence !== undefined ? {before: oldestSequence, load: readOlder} : undefined,
    connectionEpoch > 0)
  const {scroll, preservePagePosition, jumpToLatest, jumpToMessage, onScroll, awayFromLatest} = scrollState
  usePwaUpdateGuard({
    dirty: !!editingInput,
    busy: stopping || changingPlan || branching || retrying || locking ||
      !!contextRequest || pendingReactions.size > 0,
    autoBlocked: visible && (!!running || !!speakingMessageId || awayFromLatest || menu || rename || !!reactionMenu || questionOpen),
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
    if (!conversation.clara) jumpToLatest()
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
    message_send:'正在写消息', channel_list:'查看渠道', inbox_read:'读取收件箱', message_search:'翻找记录', conversation_search:'查找聊天',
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

  const plan = conversation.clara ? undefined : {
    enabled: planMode, toggle: togglePlanMode, disabled: planModeDisabled, canPause: canPausePlan,
  }
  const planPrompt = !conversation.clara && (pendingPlan || approvedPlan && approvedPlan.state !== 'discarded') && <PlanPrompt
    approved={approvedPlan} pendingId={pendingPlan?.id} enabled={planMode} busy={changingPlan} disabled={planActionsDisabled}
    approve={approvePlan} revise={() => setFocusRequest(value => value + 1)} resume={id => controlPlan(id, 'resume')}
    discard={id => controlPlan(id, 'discard')} />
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
                <QuestionControls value={showQuestions ? {hidden: hiddenQuestions, reopen: reopenQuestion} : undefined}>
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
        {showQuestions && pendingQuestions.length > 0 && <section className="question-stack" aria-label="待回答的问题" hidden={!questionOpen}>
          {pendingQuestions.map(event => <QuestionCard key={event.sequence.toString()} event={event} conversation={conversation.id}
            hidden={hiddenQuestions.has(event.sequence)} onHide={() => setHiddenQuestions(current => new Set(current).add(event.sequence))}
            disabled={!online || savingModel || stopping} report={report} onSubmit={itemID => {
              if (!itemID) return
              submittedQuestion.current = itemID
              jumpToLatest()
            }} />)}
        </section>}
        {showQuestions && pendingQuestions.filter(item => hiddenQuestions.has(item.sequence) && !events.some(event => event.sequence === item.sequence))
          .map(item => <button key={item.sequence.toString()} type="button" className="chip" onClick={() => reopenQuestion(item.sequence)}>回答问题</button>)}
        {conversation.temporary && (conversation.locked || conversation.archived) &&
          <div className="context-fallback">
            <button type="button" className="chip" aria-haspopup="dialog" onClick={openContext}>{inspectContext.name}</button>
          </div>}
        {!viewPlans && !conversation.archived && <Composer personal={conversation.clara} suspended={conversation.locked} compact={dock || conversation.clara || conversation.temporary} onSend={send} conversationId={conversation.id} queue={queue} setQueue={setQueue} catalog={catalog} choice={choice} changeModel={changeModel} refreshCatalog={refreshCatalog} report={report} busy={retrying || changingPlan} placeholder={dockPlaceholder ?? '发送消息'} focusRequest={focusRequest} project={project} timelineRevision={connectionEpoch ? timelineRevision : undefined} contextUsageRevision={contextUsageRevision}
          draft={composerDraft} draftActions={conversation.clara ? undefined : setDraftActions} plan={plan} commands={commands} openChatSearch={openChatSearch} filePath={filePath} knowledgeContext={knowledgeContext} knowledgePending={knowledgePending} docked={dock}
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
    <ChatDialogs chat={props} options={options} />
  </div>
}
