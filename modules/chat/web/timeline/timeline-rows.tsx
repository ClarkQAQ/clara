import { rich, t } from '../../../../web/src/shared/i18n'
import type React from 'react'
import { Play, GitBranch } from 'lucide-react'
import { api } from '../../../../web/src/shared/api/api'
import { storedErrorMessage } from '../../../../web/src/shared/errors/errors'
import type { ChatMessage, Event, Turn } from '../../../../web/src/rpc/cloud/v1/conversations_pb'
import { accountDate, clockTime, formatAccountTime } from '../../../../web/src/shared/lib/account-time'
import { ContextOperationStatus } from './scroll/timeline-controls'
import { PlanCompletion } from './plan/plan-prompt'
import { ModelChangeDivider, TimelineDivider } from './timeline-divider'
import { TurnProcess } from './agent-timeline'
import { isActiveTurn, modelRetryLabels } from './process/agent-execution'
import type { MessageSpeechAction } from '../messages/speech/message-speech-button'
import { type buildAgentTurnGroups, messageDisplayText } from './process/agent-turn-groups'
import { collectTurnFiles, type TurnFile } from './agent-turn-files'
import { usePreferences } from '../../../../web/src/shared/preferences/preferences-context'
import type { useChatScroll } from './scroll/chat-scroll'
import { readParts, textParts } from '../composer/editor/composer-content'
import { conversationHash } from '../messages/inline-reference'
import { RegenerateIcon } from '../../../../web/src/shared/ui/openai-icons'
import type { ReplyReveal } from '../messages/reply-playback'
import type { useTimeline } from './use-timeline'
import { Message } from '../messages/message'
import type { ContextRow, useChatCommands } from '../use-chat-commands'
import type { useChatMenu } from '../use-chat-menu'
import type { useMessageInteractions } from '../messages/use-message-interactions'
import type { ChatProps } from '../chat-props'

export function TimelineRows({chat, timeline, actions, options, interactions, scrollState, messages,
  processes, turnGroups, turnTarget, pendingQuestionSequences, focusComposer}: {
  chat: ChatProps
  timeline: ReturnType<typeof useTimeline>
  actions: ReturnType<typeof useChatCommands>
  options: ReturnType<typeof useChatMenu>
  interactions: ReturnType<typeof useMessageInteractions>
  scrollState: ReturnType<typeof useChatScroll>
  messages: ChatMessage[]
  processes: Map<string, Event[]>
  turnGroups?: ReturnType<typeof buildAgentTurnGroups>
  turnTarget?: string
  pendingQuestionSequences: Set<bigint>
  focusComposer: () => void
}) {
  const {conversation, viewPlans, branchSource, openConversation, draft: composerDraft, report} = chat
  const {turns, contextOperations, online, hasOlder, turnFiles, timelineRevision, retryTurnId, retryMessageId, editableInput,
    refreshTimeline, setFeedback, liveTurns, liveMessages, playbackEpoch, reactions, plan: approvedPlan,
    branchAfterMessageSequence = conversation.branchAfterMessageSequence} = timeline
  const {running, optimisticContextOperation, activeContextOperation, forceQueue, planCandidate, controlPlan,
    retryDisabled, retryRevision, regenerate, canRecover, continuingTurn, continueTurn,
    canEditChat, canEditInput, editTurnId, editingInput, setEditingInput, submitEdit, submittingEdit,
    supportsBranch, branchDisabled, branch} = actions
  const {requestConfirmation, retryDelivery} = options
  const {receipts, reactionMenu, setReactionMenu, pendingReactions, selectReaction, speechEnabled, activeSpeech, toggleSpeech} = interactions
  const {awayFromLatest, followReveal} = scrollState
  const {timezone} = usePreferences()
  const latestResidentResult = conversation.clara ? turns.find(turn => !isActiveTurn(turn)) : undefined

  function process(turn: Turn, final?: ChatMessage, renderFinal?: (draft?: string, reveals?: ReplyReveal[], live?: boolean) => React.ReactNode) {
    const group = processes.get(turn.id) ?? []
    const latestDelivery = group.findLast(item => item.kind === 'channel.interrupted' || item.kind === 'channel.retry' || item.kind === 'channel.confirmed')
    const delivery = !conversation.clara && latestDelivery?.kind === 'channel.interrupted' ? latestDelivery : undefined
    const error = !conversation.clara || turn.id === latestResidentResult?.id || turn.requiresConfirmation
      ? storedErrorMessage(turn.errorDetail, turn.error, conversation.clara ? t('chat.run.retry') : t('chat.run.incomplete'), turn.state === 'failed' ? turn.id : undefined)
      : ''
    const continueAction = !viewPlans && turn.continueSequence > 0n && (conversation.clara || canRecover) ? <button type="button" className="chip turn-retry"
      disabled={retryDisabled || !canEditChat || conversation.paused || !!running || forceQueue} onClick={() => void continueTurn(turn)}>
      <Play aria-hidden="true" />{continuingTurn === turn.id ? t('chat.run.continuing') : t('common.resume')}</button> : undefined
    const notices = <>
      {error && <p className="error turn-error">{error}</p>}
      {!viewPlans && turn.requiresConfirmation && <button data-review-turn={turn.id} className="chip" disabled={conversation.locked} onClick={event => requestConfirmation({
        title: t('chat.run.check'),
        description: conversation.clara ? t('chat.run.confirm') : t('chat.run.verify'),
        label: conversation.clara ? t('chat.run.allow') : t('common.confirm'),
        run: async () => {
          try {
            await api.confirmInterruptedTurn({id: conversation.id, turnId: turn.id, confirmationSequence: turn.confirmationSequence})
          } finally {
            void refreshTimeline()
          }
        },
      }, event.currentTarget)}>{conversation.clara ? t('chat.run.reviewedAllow') : t('chat.run.reviewed')}</button>}
      {delivery && <div><p className="error">{t('chat.run.checkChannel')}</p><button className="chip" disabled={conversation.locked}
        onClick={event => retryDelivery(turn.id, event.currentTarget)}>{t('chat.run.resendReply')}</button></div>}
    </>
    if (!conversation.clara) {
      const files = filesByGroup.get(turn.id)
      const steeringMessages = new Map<string, React.ReactNode>()
      for (const [key, batch] of turnGroups?.steering.get(turn.id) ?? []) {
        if (batch.length) steeringMessages.set(key, batch.map(message => renderTimelineMessage(message)))
      }
      const prompt = !final && turn.state === 'completed' ? group.findLast(event => event.questionMessage)?.questionMessage : undefined
      const retryTurn = canRecover && turn.id === retryTurnId ? () => void regenerate({case: 'turnId', value: turn.id}) : undefined
      const canRegenerate = retryTurn && (turn.state === 'stopped' || turn.state === 'failed' ||
        (!final && !prompt && turn.state === 'completed' && !!files?.length))
      const action = continueAction ?? (canRegenerate && <button type="button" className="chip turn-retry" disabled={retryDisabled || !!editingInput}
        onClick={retryTurn}>
        <RegenerateIcon />{retryRevision === timelineRevision ? t('chat.run.regenerating') : t('chat.message.regenerate')}</button>)
      return <TurnProcess key={turn.id} turn={turn} events={group} finalText={final?.text} structured={!!final?.proposal} away={awayFromLatest}
        renderQuestion={(message, question) => renderTimelineMessage(message, {question, retry: message === prompt ? retryTurn : undefined})}
        renderFinal={renderFinal} conversation={conversation.id} notices={notices} report={report}
        epoch={playbackEpoch} animateInitial={liveTurns.has(turn.id)} onReveal={followReveal}
        contextOperationRunning={activeContextOperation?.turnId === turn.id} pendingQuestions={pendingQuestionSequences}
        files={files} steeringMessages={steeringMessages} outputs={outputMessagesByTurn.get(turn.id)?.map(message => renderTimelineMessage(message))}
        action={action} />
    }
    if (!error && !turn.requiresConfirmation && !continueAction) return null
    return <div className="resident-notice" key={turn.id}>{notices}{continueAction}</div>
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
  const planCompletions = new Map<string, React.ReactNode>()
  for (const turn of turns) {
    const current = approvedPlan?.state === 'completed' && approvedPlan.turnId === turn.id
    if (!current && turn.planDurationMs === undefined) continue
    const id = finalMessages.get(turn.id) ?? outputMessagesByTurn.get(turn.id)?.at(-1)?.id
    if (id) planCompletions.set(id, <PlanCompletion durationMs={turn.planDurationMs ?? approvedPlan?.durationMs} />)
  }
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
        ? t('chat.run.today', { time: formatAccountTime(timestamp, timezone, clockTime) })
        : formatAccountTime(timestamp, timezone, { month: 'long', day: 'numeric', ...clockTime })}
    </time>
  }
  const contextRows: ContextRow[] = optimisticContextOperation ? [...contextOperations, optimisticContextOperation] : contextOperations
  const branchSequence = branchAfterMessageSequence
  const firstSequence = messages[0]?.sequence
  const showBranchOrigin = !!conversation.branchSourceId && (hasOlder
    ? firstSequence !== undefined && firstSequence <= branchSequence
    : firstSequence !== undefined || branchSequence === 0n)
  const markers = [
    ...(showBranchOrigin ? [{after: branchSequence, at: 0n, inherited: false, branch: true}] : []),
    ...contextRows.map(operation => ({after: operation.afterMessageSequence, at: operation.startedAt, inherited: false, operation})),
    ...(processes.get('') ?? []).flatMap(({sequence, modelChange}) => modelChange
      ? [{after: modelChange.afterMessageSequence, at: modelChange.createdAt, inherited: modelChange.inherited, sequence, modelChange}] : []),
  ].sort((a, b) => Number(a.after - b.after) || Number(b.inherited) - Number(a.inherited) || Number(a.at - b.at))
  let nextMarker = 0
  function timelineMarkersBefore(messageSequence?: bigint) {
    const rows: React.ReactNode[] = []
    while (nextMarker < markers.length) {
      const marker = markers[nextMarker]
      if (messageSequence !== undefined && marker.after >= messageSequence) break
      nextMarker++
      if ('modelChange' in marker) {
        rows.push(<ModelChangeDivider key={'model:' + marker.sequence} change={marker.modelChange} catalog={chat.catalog} />)
        continue
      }
      previousDate = undefined
      if ('branch' in marker) {
        rows.push(<TimelineDivider icon={GitBranch} key="branch-origin">
          {rich('chat.run.branch', { source: branchSource ? <a href={conversationHash(branchSource.id)} onClick={event => {
            if (event.button !== 0 || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return
            event.preventDefault()
            openConversation(branchSource.id)
          }}>{branchSource.title}</a> : conversation.branchSourceTitle })}
        </TimelineDivider>)
        continue
      }
      const {operation} = marker
      const retry = operation.state === 'running' ? modelRetryLabels(processes.get(operation.id) ?? [], 'compaction').get(operation.id) : undefined
      rows.push(<ContextOperationStatus key={'context:' + operation.id} operation={operation} retry={retry} />)
    }
    return rows
  }
  function renderTimelineMessage(message: ChatMessage, {draft, reveals, retry, live, question}: {
    question?: React.ReactNode; draft?: string; reveals?: ReplyReveal[]; retry?: () => void; live?: boolean
  } = {}) {
    const groupId = question ? message.turnId : turnGroups?.byMessage.get(message.id)
    const files = groupId ? filesByGroup.get(groupId) : undefined
    const reaction = conversation.clara && message.channelId === 'web' && (message.role === 'user' || message.role === 'assistant') ? {
      userEmoji: reactions.get(message.id)?.userEmoji, claraEmoji: reactions.get(message.id)?.claraEmoji,
      recentKey: conversation.id,
      onSelect: (emoji: string) => void selectReaction(message.id, emoji),
      disabled: !!viewPlans || !online || conversation.locked || pendingReactions.has(message.id),
      open: reactionMenu === message.id,
      onOpenChange: (open: boolean) => setReactionMenu(current => open ? message.id : current === message.id ? undefined : current),
    } : undefined
    const speech: MessageSpeechAction | undefined = speechEnabled && !message.attachment && message.speechEligible ? {
      phase: activeSpeech?.messageId === message.id ? activeSpeech.phase : 'idle',
      onClick: () => toggleSpeech(message.id, message.proposal?.markdown ?? message.text),
    } : undefined
    const canRate = !question && !conversation.locked && !conversation.temporary && message.role === 'assistant' &&
      !message.attachment && draft === undefined && (!conversation.clara || !!message.turnId)
    const edit = editableInput?.messageId === message.id && editTurnId ? {
      initialParts: editableInput.composerContent ? readParts(editableInput.composerContent) : textParts(editableInput.draft),
      hasAttachments: editableInput.hasAttachments,
      correction: editableInput.correction,
      active: editingInput?.messageId === message.id && editingInput.turnId === editTurnId,
      start: canEditInput ? () => setEditingInput({messageId: message.id, turnId: editTurnId}) : undefined,
      cancel: () => setEditingInput(undefined),
      submit: submitEdit,
      busy: submittingEdit,
      blocked: !canEditInput,
    } : undefined
    return <Message key={message.id} message={message} draft={draft} retryDelivery={conversation.locked || viewPlans ? undefined : retryDelivery} clara={conversation.clara}
      receipt={receipts.get(message.id)}
      submitFeedback={canRate ? async feedback => {
        const result = await api.setMessageFeedback({id: conversation.id, messageId: message.id, feedback})
        setFeedback(message.id, result)
      } : undefined}
      reaction={reaction}
      timelineTurn={groupId} turnTarget={turnTarget === message.id} turnFiles={files}
      reveals={reveals} live={live ?? liveMessages.has(message.id)} quote={byMessage.get(message.replyTo)} onReply={conversation.locked || viewPlans ? undefined : () => {
      composerDraft.edit({quote: {id: message.id, preview: messageDisplayText(message).slice(0, 120), revision: String(timelineRevision)}})
      if (!conversation.clara) focusComposer()
    }} report={report} speech={speech} ordinary={!conversation.clara ? {
      question, planCompletion: planCompletions.get(message.id),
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
    const steering = turn && turnGroups?.steering.get(turn.id)?.get(message.sendKey)?.includes(message)
    const rows = timelineMarkersBefore(message.sequence)
    if (!steering && (!output || endOfUnfinished)) rows.push(timelineDate(message.id, message.createdAt))
    if (final && !conversation.clara) {
      rows.push(process(turn, message, (draft, reveals, live) => renderTimelineMessage(message, {draft, reveals, retry, live})))
    } else if (!output && !steering) {
      rows.push(renderTimelineMessage(message, {retry}))
    }
    if (endOfUnfinished) rows.push(process(turn))
    return rows
  })
  timelineRows.push(...timelineMarkersBefore())

  return <>
    {timelineRows}
    {[...turns].reverse().filter(turn => conversation.clara || (!finalMessages.has(turn.id) && (!lastMessages.has(turn.id) || isActiveTurn(turn) && messages.at(-1)?.turnId !== turn.id))).map(turn => process(turn))}
  </>
}
