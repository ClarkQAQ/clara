import { createContext, useContext, useLayoutEffect, type Dispatch, type RefObject, type SetStateAction } from 'react'
import type { Conversation } from '../../../rpc/cloud/v1/conversations_pb'

export type KnowledgeChatTarget = {
  spaceId: string
  pageId?: string
  dirty?: boolean
  editorRoot?: RefObject<HTMLDivElement | null>
}

export type KnowledgeChatReference = {spaceId: string; pageId: string}

export const KnowledgeChatTargetContext = createContext<Dispatch<SetStateAction<KnowledgeChatTarget | undefined>> | undefined>(undefined)

export function useKnowledgeChatTarget(target?: KnowledgeChatTarget) {
  const setTarget = useContext(KnowledgeChatTargetContext)
  const {spaceId, pageId, dirty, editorRoot} = target ?? {}
  useLayoutEffect(() => {
    setTarget?.(spaceId ? {spaceId, pageId, dirty, editorRoot} : undefined)
    return () => setTarget?.(undefined)
  }, [setTarget, spaceId, pageId, dirty, editorRoot])
}

export function conversationKnowledgeContext(conversation?: Conversation): KnowledgeChatReference | undefined {
  const context = conversation?.meta?.context
  if (!context || typeof context !== 'object' || Array.isArray(context) || context.kind !== 'knowledge' || typeof context.spaceId !== 'string' || !context.spaceId) return
  return {spaceId: context.spaceId, pageId: typeof context.pageId === 'string' ? context.pageId : ''}
}

export function knowledgeChatMeta(target: KnowledgeChatReference) {
  return {context: {kind: 'knowledge', spaceId: target.spaceId, ...(target.pageId ? {pageId: target.pageId} : {})}}
}

export function isKnowledgeChatCandidate(conversation: Conversation) {
  return !conversation.clara && !conversation.temporary && !conversation.archived
}

function groupChatChoices(conversations: readonly Conversation[], isRelated: (conversation: Conversation) => boolean) {
  const related: Conversation[] = []
  const recent: Conversation[] = []
  const ordered = conversations.filter(isKnowledgeChatCandidate)
    .sort((a, b) => a.updatedAt === b.updatedAt ? a.id.localeCompare(b.id) : a.updatedAt > b.updatedAt ? -1 : 1)
  for (const item of ordered) {
    const group = isRelated(item) ? related : recent
    group.push(item)
  }
  return {related, recent}
}

export function knowledgeChatChoices(conversations: readonly Conversation[], spaceId: string) {
  if (!spaceId) return {related: [], recent: []}
  return groupChatChoices(conversations, item => conversationKnowledgeContext(item)?.spaceId === spaceId)
}

export function fileChatChoices(conversations: readonly Conversation[], refs?: readonly {id: string}[]) {
  const referenced = new Set(refs?.map(item => item.id))
  return groupChatChoices(conversations, item => referenced.has(item.id))
}
