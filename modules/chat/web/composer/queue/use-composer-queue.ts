import { t } from '../../../../../web/src/shared/i18n'
import React, { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { Code, ConnectError } from '@connectrpc/connect'
import { api } from '../../../../../web/src/shared/api/api'
import type { QueuedMessage } from '../../../../../web/src/rpc/cloud/v1/conversations_pb'
import type { ComposerEditorHandle } from '../editor/composer-editor'
import { queueParts } from '../editor/composer-content'
import type { ComposerUploadRequest } from '../attachments/use-composer-uploads'
import type { ComposerProps } from '../composer-props'

type QueueAction = 'resume' | 'steer' | 'remove' | 'withdraw' | 'take_all'

export function useComposerQueue(props: ComposerProps, input: React.RefObject<ComposerEditorHandle | null>,
  sendLock: React.RefObject<boolean>, uploadRequest: React.RefObject<ComposerUploadRequest | null>) {
  const {conversationId, queue, setQueue, draft: composerDraft, timelineRevision, report,
    pageActive = true, suspended, forceQueue = false, stopping = false} = props
  const [acting, setActing] = useState(false)
  const actionLock = useRef(false)
  const queueRequest = useRef<{key:string;id:string;version:bigint} | undefined>(undefined)
  const observedTimelineRevision = useRef(timelineRevision)
  const [confirmation, setConfirmation] = useState<{version: bigint; count: number}>()
  const focusAfterWithdrawal = useRef(false)
  const queueSchedulingBlocked = forceQueue || stopping

  useLayoutEffect(() => {
    if (acting || !focusAfterWithdrawal.current) return
    focusAfterWithdrawal.current = false
    if (pageActive && !suspended) input.current?.focus()
  }, [acting, pageActive, suspended])
  useLayoutEffect(() => {
    observedTimelineRevision.current = timelineRevision
    if (timelineRevision !== undefined) composerDraft.clearQuote(timelineRevision)
  }, [composerDraft, timelineRevision])
  useEffect(() => {
    if (suspended || forceQueue || stopping) setConfirmation(undefined)
  }, [suspended, forceQueue, stopping])

  function queueAction(action: QueueAction, item?: QueuedMessage) {
    void updateQueue(action, item?.id).catch(report)
  }

  // A Stop returns its whole batch to a single active composer. Reconnects
  // first replay any claim whose response did not reach this tab.
  function reclaimDrafts() {
    const pending = composerDraft.pendingClaim
    if (pending?.messageId) void updateQueue('withdraw', pending.messageId).catch(report)
    else if (pending || queue?.returned.length) queueAction('take_all')
  }

  async function updateQueue(action: QueueAction, messageId?: string) {
    if (!conversationId || !queue || actionLock.current || sendLock.current) return
    const claiming = action === 'withdraw' || action === 'take_all'
    if (claiming && uploadRequest.current) return
    if (queueSchedulingBlocked && (action === 'resume' || action === 'steer')) return
    const key = action + ':' + (messageId ?? '')
    const pending = composerDraft.pendingClaim
    if (claiming && pending && pending.messageId !== messageId) {
      reclaimDrafts()
      return
    }
    const revision = pending?.revision ?? timelineRevision?.toString()
    if (claiming && pending) queueRequest.current = {key, id: pending.requestId, version: BigInt(pending.version)}
    if (queueRequest.current?.key !== key) queueRequest.current = {key, id: crypto.randomUUID(), version: queue.version}
    const {id: requestId, version} = queueRequest.current
    if (claiming) composerDraft.pendingClaim = {requestId, messageId, version: String(version), revision}
    actionLock.current = true
    setActing(true)
    try {
      const result = await api.updateMessageQueue({id: conversationId, messageId, action, version, requestId})
      queueRequest.current = undefined
      if (result.queue) setQueue?.(result.queue)
      if (!claiming || composerDraft.pendingClaim?.requestId !== requestId) return
      const currentRevision = revision !== undefined && observedTimelineRevision.current?.toString() === revision
      input.current?.closeMenu(false)
      composerDraft.selection.current = undefined
      const claimed = result.withdrawn ? [result.withdrawn] : result.returned
      for (const item of claimed.toReversed()) {
        composerDraft.prepend({
          parts: queueParts(item),
          attachments: item.attachments.map(({path, name, directory}) => ({path, name, directory})),
          knowledgeContext: item.knowledgeContext,
          quote: !currentRevision ? undefined
            : item.replyTo ? {id: item.replyTo, preview: t('chat.queue.quote'), revision}
            : item.questionQuote ? {id: item.id, preview: item.questionQuote, revision, question: true} : undefined,
        })
      }
      composerDraft.pendingClaim = undefined
      focusAfterWithdrawal.current = action === 'withdraw'
    } catch (reason) {
      const code = ConnectError.from(reason).code
      if ([Code.Aborted, Code.InvalidArgument, Code.FailedPrecondition, Code.NotFound].includes(code)) {
        queueRequest.current = undefined
        if (composerDraft.pendingClaim?.requestId === requestId) composerDraft.pendingClaim = undefined
      }
      void api.getMessageQueue({id: conversationId}).then(result => {if (result.queue) setQueue?.(result.queue)}).catch(() => {})
      if (action !== 'take_all' || code !== Code.Aborted) throw reason
    } finally {
      actionLock.current = false
      setActing(false)
    }
  }

  return {acting, actionLock, confirmation, setConfirmation, queueAction, queueSchedulingBlocked, reclaimDrafts}
}
