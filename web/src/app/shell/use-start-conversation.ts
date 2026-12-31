import { t } from '../../shared/i18n'
import React, { useState } from 'react'
import { api } from '../../shared/api/api'
import { DisplayError } from '../../shared/errors/errors'
import { isKnowledgeChatCandidate, knowledgeChatMeta, recordKey } from '@clara/knowledge/web/dock/knowledge-chat-context'
import type { ModelChoice } from '@clara/chat/web/composer/models/reasoning'
import type { ComposerSubmission } from '@clara/chat/web/composer/composer-submission'
import { discardTemporary, type useTemporaryChat } from '@clara/chat/web/use-temporary-chat'
import type { useWorkspaceDock } from './use-workspace-dock'
import type { useWorkspaceNavigation } from './use-workspace-navigation'

export function useStartConversation({navigationVersion, dockState, temporarySession, homeDraft, draftProject, modelChoice, choose}: {
  navigationVersion: React.RefObject<number>
  dockState: ReturnType<typeof useWorkspaceDock>
  temporarySession: ReturnType<typeof useTemporaryChat>
  homeDraft: number
  draftProject: string
  modelChoice: ModelChoice
  choose: ReturnType<typeof useWorkspaceNavigation>['choose']
}) {
  const {home, dock, dockChat, updateDock, selectDock} = dockState
  const {temporary, setTemporaryChat, setTemporaryPersonalization} = temporarySession
  const [sendingDraft, setSendingDraft] = useState<number>()
  const [plannedHomeDraft, setPlannedHomeDraft] = useState<{draft: number; enabled: boolean}>()
  const homePlanMode = plannedHomeDraft?.draft === homeDraft ? plannedHomeDraft.enabled : undefined

  async function start(text: string, paths: string[], requestId: string, options: ComposerSubmission) {
    const origin = navigationVersion.current
    const session = dock ? undefined : temporary.current
    const planMode = dock ? dockChat.plan : homePlanMode
    const projectId = !session && !dock ? draftProject : ''
    if (home.cloudCreation?.projectId !== projectId) {
      home.cloudCreation = {projectId, fallbackTitle: t('app.newChat'), requestId: crypto.randomUUID(), planMode, temporaryPersonalization: session?.personalization.enabled}
    }
    const submission = home.cloudCreation
    if (session && !session.personalization.locked) {
      session.personalization = {...session.personalization, locked: true}
      setTemporaryPersonalization(session.personalization)
    }
    if (dock) updateDock(value => ({...value, sending: true}))
    else setSendingDraft(homeDraft)
    try {
      if (!submission.conversation) {
        const result = await api.createConversation({ projectId, requestId: submission.requestId, temporary: !!session, fallbackTitle: submission.fallbackTitle, planMode: submission.planMode,
          temporaryPersonalization: submission.temporaryPersonalization,
          meta: options.knowledgeContext && (options.knowledgeContext.pageId || recordKey(options.knowledgeContext)) ? knowledgeChatMeta(options.knowledgeContext) : undefined })
        if (!result.conversation) throw new DisplayError(() => t('app.createFailed'))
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
      if (dock && !isKnowledgeChatCandidate(submission.conversation)) throw new DisplayError(() => t('app.dockFailed'))
      if (planMode !== undefined && submission.conversation.planMode !== planMode) {
        await api.setPlanMode({id, enabled: planMode})
        submission.conversation = {...submission.conversation, planMode}
      }
      if (session && temporary.current !== session) return
      await api.sendMessage({id, text:options.composerContent ? '' : text, requestId, attachmentPaths:paths, ...options, modelSelection:modelChoice})
      const firstLine = text.trim().split('\n', 1)[0] || paths[0]?.split('/').at(-1)
      const opened = {...submission.conversation, modelAlias: modelChoice.alias, reasoningEffort: modelChoice.effort, runtimeMode: modelChoice.runtimeMode ?? '',
        title: firstLine ? Array.from(firstLine).slice(0, 36).join('') : submission.conversation.title}
      if (session) {
        if (temporary.current !== session) return
        setTemporaryChat(opened)
        return
      }
      if (home.cloudCreation === submission) home.cloudCreation = undefined
      if (origin === navigationVersion.current) {
        if (dock) selectDock(id, opened)
        else choose('chat', id, opened)
      }
    } catch (reason) {
      if (!session || temporary.current === session) throw reason
    }
    finally {
      if (dock) updateDock(value => ({...value, sending: false}))
      else setSendingDraft(current => current === homeDraft ? undefined : current)
    }
  }

  return {start, sendingDraft, homePlanMode, setPlannedHomeDraft}
}
