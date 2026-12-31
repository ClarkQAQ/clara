import { locale, useLocale } from '../../../../web/src/shared/i18n'
import { useMemo } from 'react'
import { messageDisplayText } from '../timeline/process/agent-turn-groups'
import { useLimits } from '../../../../web/src/shared/api/limits'
import { api } from '../../../../web/src/shared/api/api'
import { useCursor } from '../../../../web/src/shared/lib/use-cursor'
import type { Conversation, SearchHit } from '../../../../web/src/rpc/cloud/v1/conversations_pb'

export type SearchResult = {
  id: string
  title: string
  subtitle?: string
  date?: bigint
  rank: number
}

export type ChatResult = SearchResult & { kind: 'chat'; conversationId: string }

export function compareResults(a: SearchResult, b: SearchResult) {
  const dateA = a.date ?? 0n
  const dateB = b.date ?? 0n
  return a.rank - b.rank || (dateA > dateB ? -1 : dateA < dateB ? 1 : a.title.localeCompare(b.title, locale()))
}

export function titleRank(title: string, needle: string) {
  const lower = title.toLowerCase()
  if (lower === needle) return 0
  if (lower.startsWith(needle)) return 1
  if (lower.includes(needle)) return 2
  return 3
}

function excerpt(text: string, needle: string) {
  const line = text.replace(/\s+/gu, ' ').trim()
  const match = line.toLowerCase().indexOf(needle)
  const start = Math.max(0, match - 12)
  const end = start + Math.max(120, needle.length + 40)
  return (start > 0 ? '…' : '') + line.slice(start, end).trim() + (line.length > end ? '…' : '')
}

export function chatExcerpt(hit: SearchHit, needle: string) {
  const text = messageDisplayText(hit.message)
  return text && excerpt(text, needle)
}

function chatResult(item: Conversation, rank: number): ChatResult {
  return {
    id: 'chat:' + item.id, kind: 'chat', conversationId: item.id, title: item.title,
    date: item.updatedAt, rank,
  }
}

export function matchChats(conversations: readonly Conversation[], term: string, hits: readonly SearchHit[] = []) {
  const needle = term.toLowerCase()
  if (!needle) {
    return conversations.filter(item => !item.temporary && !item.archived && !item.clara)
      .map(item => chatResult(item, 0)).sort(compareResults).slice(0, 6)
  }

  const byConversation = new Map<string, ChatResult>()
  const byId = new Map(conversations.map(item => [item.id, item]))
  for (const item of conversations) {
    if (item.temporary) continue
    const rank = titleRank(item.title, needle)
    if (rank < 3) byConversation.set(item.id, chatResult(item, rank))
  }
  for (const hit of hits) {
    const item = byId.get(hit.conversationId)
    const existing = byConversation.get(hit.conversationId)
    if (item?.temporary || existing?.subtitle) continue
    const title = item?.title ?? hit.title
    byConversation.set(hit.conversationId, {
      id: 'chat:' + hit.conversationId, kind: 'chat', conversationId: hit.conversationId, title,
      subtitle: chatExcerpt(hit, needle),
      date: hit.message?.createdAt || item?.updatedAt, rank: existing?.rank ?? titleRank(title, needle),
    })
  }
  return [...byConversation.values()].sort(compareResults)
}

export function useChatResults(conversations: readonly Conversation[] | undefined, query: string) {
  const language = useLocale()
  const term = query.trim()
  const valid = new TextEncoder().encode(term).length <= useLimits().search_bytes
  const enabled = !!conversations && !!term && valid
  const messages = useCursor<SearchHit>(enabled ? term : '', async (cursor, signal) => {
    if (!enabled) return {items: [], cursor: ''}
    const {hits, nextCursor} = await api.searchMessages({term, cursor, groupByConversation: true}, {signal})
    return {items: hits, cursor: nextCursor}
  }, enabled ? 180 : 0, enabled ? 'clara:conversations-changed' : undefined)
  const items = useMemo(() => valid && conversations ? matchChats(conversations, term, messages.items) : [],
    [conversations, term, valid, messages.items, language])
  return {items, busy: enabled && messages.busy, error: !!messages.error, retry: messages.refresh, cursor: messages.cursor, more: messages.more, valid}
}
