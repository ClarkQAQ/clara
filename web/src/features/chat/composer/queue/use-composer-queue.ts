import React, { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { Code, ConnectError } from '@connectrpc/connect'
import { api } from '../../../../shared/api/api'
import type { QueuedMessage } from '../../../../rpc/cloud/v1/conversations_pb'
import type { ComposerEditorHandle } from '../editor/composer-editor'
import { queueParts } from '../editor/composer-content'
import type { ComposerDraft } from '../home-composer-draft'
import type { ComposerUploadRequest } from '../attachments/use-composer-uploads'
import type { ComposerProps } from '../composer-props'

type QueueAction = 'resume' | 'steer' | 'remove' | 'withdraw'

export function useComposerQueue(props: ComposerProps, input: React.RefObject<ComposerEditorHandle | null>,
  hideComposer: boolean, content: ReturnType<ComposerDraft['getSnapshot']>,
  sendLock: React.RefObject<boolean>, uploadRequest: React.RefObject<ComposerUploadRequest | null>) {
  const {conversationId, queue, setQueue, draft: composerDraft, timelineRevision, report,
    pageActive = true, suspended, questionOpen, forceQueue = false, stopping = false} = props
  const [acting, setActing] = useState(false)
  const actionLock = useRef(false)
  const queueRequest = useRef<{key:string;id:string;version:bigint} | undefined>(undefined)
  const observedTimelineRevision = useRef(timelineRevision)
  const [confirmation, setConfirmation] = useState<{version: bigint; count: number}>()
  const [pendingWithdrawal, setPendingWithdrawal] = useState<string>()
  const focusAfterWithdrawal = useRef(false)
  const queueSchedulingBlocked = forceQueue || stopping

  useLayoutEffect(() => {
    if (pendingWithdrawal || acting || !focusAfterWithdrawal.current) return
    focusAfterWithdrawal.current = false
    if (pageActive && !hideComposer && !suspended) input.current?.focus()
  }, [pendingWithdrawal, acting, pageActive, hideComposer, suspended])
  useEffect(() => {
    if (suspended || questionOpen) setConfirmation(undefined)
  }, [suspended, questionOpen])
  useLayoutEffect(() => {
    observedTimelineRevision.current = timelineRevision
    if (timelineRevision !== undefined) composerDraft.clearQuote(timelineRevision)
  }, [composerDraft, timelineRevision])
  useEffect(() => {
    if (forceQueue || stopping) setConfirmation(undefined)
  }, [forceQueue, stopping])
  useEffect(() => {
    if (!pageActive || suspended || hideComposer) setPendingWithdrawal(undefined)
  }, [pageActive, suspended, hideComposer])

  function queueAction(action: QueueAction, item?: QueuedMessage) {
    if (action === 'withdraw' && uploadRequest.current) return
    if (action === 'withdraw' && item && !composerDraft.empty) {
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
      if (result.withdrawn && composerDraft.getSnapshot() === content) {
        const item = result.withdrawn
        const currentRevision = revision !== undefined && observedTimelineRevision.current === revision
        input.current?.closeMenu(false)
        composerDraft.selection.current = undefined
        composerDraft.edit({
          parts: queueParts(item),
          attachments: item.attachments.map(({path, name, directory}) => ({path, name, directory})),
          knowledgeContext: item.knowledgeContext,
          quote: !currentRevision ? undefined
            : item.replyTo ? {id: item.replyTo, preview: '引用原消息', revision: String(revision)}
            : item.questionQuote ? {id: item.id, preview: item.questionQuote, revision: String(revision), question: true} : undefined,
        })
        if (pendingWithdrawal) focusAfterWithdrawal.current = true
        else input.current?.focus()
      }
    } catch (reason) {
      if ([Code.Aborted,Code.InvalidArgument,Code.FailedPrecondition,Code.NotFound].includes(ConnectError.from(reason).code)) queueRequest.current=undefined
      void api.getMessageQueue({id:conversationId}).then(result => {if(result.queue)setQueue?.(result.queue)}).catch(() => {})
      throw reason
    } finally {actionLock.current=false;setActing(false)}
  }

  return {
    acting, actionLock, pendingWithdrawal, setPendingWithdrawal, confirmation, setConfirmation,
    queueAction, updateQueue, queueSchedulingBlocked,
  }
}
