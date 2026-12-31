import { createContext, useContext, useLayoutEffect, type Dispatch, type RefObject, type SetStateAction } from 'react'
import type { JsonObject } from '@bufbuild/protobuf'
import type { Conversation } from '../../../../web/src/rpc/cloud/v1/conversations_pb'
import type { KnowledgeReference } from '../../../../web/src/rpc/cloud/v1/pages_pb'

export type KnowledgeChatTarget = {
  pageId?: string
  record?: KnowledgeChatReference
  allowOtherChats?: boolean
  placeholder?: string
  dirty?: boolean
  editorRoot?: RefObject<HTMLDivElement | null>
}

export type KnowledgeChatReference = Partial<Omit<KnowledgeReference, '$typeName' | '$unknown'>>

export function recordKey(reference?: KnowledgeChatReference) {
  if (!reference || reference.pageId) return ''
  const fields = Object.entries(reference).filter(([key, value]) => key !== 'pageId' && !key.startsWith('$') && typeof value === 'string' && value)
  return fields.length ? JSON.stringify(Object.fromEntries(fields.sort(([a], [b]) => a < b ? -1 : a > b ? 1 : 0))) : ''
}

export function useRecordChat(reference?: KnowledgeChatReference, options: Pick<KnowledgeChatTarget, 'allowOtherChats' | 'placeholder' | 'dirty'> = {}) {
  const setTarget = useContext(KnowledgeChatTargetContext)
  const key = recordKey(reference)
  const {allowOtherChats, placeholder, dirty} = options
  useLayoutEffect(() => {
    if (!key || !setTarget) return
    const target = {record: JSON.parse(key), allowOtherChats, placeholder, dirty}
    setTarget(target)
    return () => setTarget(current => current === target ? undefined : current)
  }, [setTarget, key, allowOtherChats, placeholder, dirty])
}

export const KnowledgeChatTargetContext = createContext<Dispatch<SetStateAction<KnowledgeChatTarget | undefined>> | undefined>(undefined)

export function useKnowledgeChatTarget(target?: KnowledgeChatTarget) {
  const setTarget = useContext(KnowledgeChatTargetContext)
  const {pageId, dirty, editorRoot} = target ?? {}
  useLayoutEffect(() => {
    setTarget?.(pageId ? {pageId, dirty, editorRoot} : undefined)
    return () => setTarget?.(undefined)
  }, [setTarget, pageId, dirty, editorRoot])
}

export function conversationKnowledgeContext(conversation?: Conversation): KnowledgeChatReference | undefined {
  const context = conversation?.meta?.context
  if (!context || typeof context !== 'object' || Array.isArray(context) || context.kind !== 'knowledge' || typeof context.pageId !== 'string' || !context.pageId) return
  return {pageId: context.pageId}
}

export function knowledgeChatMeta(target: KnowledgeChatReference): JsonObject {
  const key = recordKey(target)
  if (key) return {context: {kind: 'record', reference: JSON.parse(key)}}
  return {context: {kind: 'knowledge', pageId: target.pageId ?? ''}}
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

export function knowledgeChatChoices(conversations: readonly Conversation[], pageId: string) {
  if (!pageId) return {related: [], recent: []}
  return groupChatChoices(conversations, item => conversationKnowledgeContext(item)?.pageId === pageId)
}

export function recordChatChoices(conversations: readonly Conversation[], ids: ReadonlySet<string>, allowOtherChats?: boolean) {
  const {related, recent} = groupChatChoices(conversations, item => ids.has(item.id))
  return {related, recent: allowOtherChats ? recent : []}
}

export function fileChatChoices(conversations: readonly Conversation[], refs?: readonly {id: string}[]) {
  const referenced = new Set(refs?.map(item => item.id))
  return groupChatChoices(conversations, item => referenced.has(item.id))
}
