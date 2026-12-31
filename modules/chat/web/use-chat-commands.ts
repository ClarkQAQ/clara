import { t } from '../../../web/src/shared/i18n'
import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { Code, ConnectError } from '@connectrpc/connect'
import { api } from '../../../web/src/shared/api/api'
import { errorMessage, errorReason } from '../../../web/src/shared/errors/errors'
import type { ChatMessage, ContextOperation, Turn, RegenerateReplyRequest } from '../../../web/src/rpc/cloud/v1/conversations_pb'
import { planCandidateId } from './timeline/plan/plan-prompt'
import { isActiveContextOperation, isActiveTurn } from './timeline/process/agent-execution'
import type { ModelChoice } from './composer/models/reasoning'
import { composerContent, inlineText, type InlinePart } from './composer/editor/composer-content'
import type { useTimeline } from './timeline/use-timeline'
import type { ChatProps } from './chat-props'

function uncertainMutation(reason: unknown) {
  return [Code.Canceled, Code.Unknown, Code.DeadlineExceeded, Code.Internal, Code.Unavailable, Code.DataLoss]
    .includes(ConnectError.from(reason).code)
}

type ContextAction = 'compress' | 'fold'
export type ContextRow = Pick<ContextOperation, 'id' | 'action' | 'state' | 'afterMessageSequence' | 'startedAt' | 'finishedAt'>
type ContextRequest = {
  optimistic: ContextRow
  matches: (operation: ContextOperation) => boolean
  observed: boolean
  started: Promise<ContextOperation | undefined>
  resolve: (operation?: ContextOperation) => void
}
type StopRequest = {turnId: string} | {contextOperationId: string} | {startingContext: ContextRequest}

export function useChatCommands(props: ChatProps, timeline: ReturnType<typeof useTimeline>,
  messages: ChatMessage[], jumpToLatest: () => void, setMenu: (open: boolean) => void) {
  const {conversation, choice, modelSave, report, draft: composerDraft, openConversation} = props
  const {messages: timelineMessages, turns, contextOperations, timelineRevision, retryTurnId, online, editableInput,
    recoveryPending, refreshTimeline, planMode: timelineMode, plan: approvedPlan, pendingPlan, queue} = timeline

  const [changingPlan, setChangingPlan] = useState(false)
  const planChange = useRef(false)
  const [branching, setBranching] = useState(false)
  const branchRequest = useRef(false)
  const [retryRevision, setRetryRevision] = useState<bigint>()
  const [continuingTurn, setContinuingTurn] = useState<string>()
  const [editingInput, setEditingInput] = useState<{messageId: string; turnId: string}>()
  const [submittingEdit, setSubmittingEdit] = useState(false)
  const editRequest = useRef<{messageId: string; turnId: string; key: string; requestId: string; selection: ModelChoice}>(undefined)
  const retryInFlight = useRef(false)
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
  const stopTurnId = activeContextOperation?.turnId || running?.id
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

  const retrying = retryRevision === timelineRevision || !!continuingTurn || submittingEdit
  const savingModel = !!modelSave
  const retryDisabled = retrying || !online || savingModel || stopping
  const planMode = !conversation.clara && (timelineMode ?? conversation.planMode)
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
      composerDraft.clearQuote()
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

  async function submitEdit(parts: InlinePart[]) {
    if (!editingInput || !canEditInput || retryInFlight.current || editingInput.messageId !== editableInput?.messageId ||
      editingInput.turnId !== editTurnId) return
    const {messageId, turnId} = editingInput
    const key = JSON.stringify(parts)
    let request = editRequest.current
    if (!request || request.messageId !== messageId || request.turnId !== turnId || request.key !== key) {
      request = {messageId, turnId, key, requestId: crypto.randomUUID(), selection: choice}
      editRequest.current = request
    }
    retryInFlight.current = true
    setSubmittingEdit(true)
    try {
      await api.regenerateReply({id: conversation.id, target: {case: 'turnId', value: turnId}, modelSelection: request.selection,
        edit: {messageId, text: inlineText(parts), composerContent: composerContent(parts), requestId: request.requestId}})
      editRequest.current = undefined
      setEditingInput(undefined)
      void refreshTimeline()
    } catch (reason) {
      const uncertain = uncertainMutation(reason)
      if (!uncertain) editRequest.current = undefined
      if (uncertain || errorReason(reason) === 'retry_stale') void refreshTimeline()
      if (errorReason(reason) === 'device_reference_unavailable') return errorMessage(reason)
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
      const value = await api.branchConversation({id: conversation.id, messageId, titlePrefix:t('chat.commands.branch')})
      if (value.conversation) openConversation(value.conversation.id, value.conversation)
    } catch (reason) {report(reason)}
    finally {branchRequest.current = false;setBranching(false)}
  }

  return {
    running, stopping, stopChat, stopTurnId, contextRequest, contextRequestRef, optimisticContextOperation,
    activeContextOperation, manualContextAction, forceQueue, rewriteContext, rewriteDisabled, planMode, changingPlan,
    planActionsDisabled, planModeDisabled, canPausePlan, planCandidate, togglePlanMode, approvePlan, controlPlan,
    retrying, retryDisabled, retryRevision, regenerate, canRecover, continuingTurn, continueTurn,
    canEditChat, canEditInput, editTurnId, editingInput, setEditingInput, submitEdit, submittingEdit,
    supportsBranch, branchDisabled, branch, branching,
  }
}
