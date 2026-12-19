import { useEffect, useState } from 'react'
import { api } from '../../../../shared/api/api'
import { chatExcerpt } from '../../sidebar/chat-results'
import type { ChatReference, DeviceReference } from '../editor/composer-content'
import { searchComposerFiles } from '../attachments/composer-library'
import { pageSize, previewSize, sourceMode, type ComposerSearchPriority, type ComposerSource, type SourceMode } from './composer-menu'
import type { ComposerAttachment } from '../home-composer-draft'
import { knowledgeApi, type KnowledgeSelection } from '../../../knowledge/knowledge-api'
import type { Skill } from '../../../../rpc/cloud/v1/workspace_pb'

export type Suggestion = {id: string; name: string; description?: string} & (
  | {kind: 'skill'; skill: Skill}
  | {kind: 'file'; fileKind: string; file: ComposerAttachment}
  | {kind: 'chat'; reference: ChatReference}
  | {kind: 'device'; reference: DeviceReference}
  | {kind: 'wiki'; reference: KnowledgeSelection}
)

type Page = {items: Suggestion[]; cursor: string; busy: boolean; failed: boolean}
type Load = (cursor: string, limit: number, signal: AbortSignal, append: (batch: Suggestion[]) => void) => Promise<string>

function useSource(key: string, mode: SourceMode, delay: number, load: Load) {
  const [page, setPage] = useState<Page & {key: string}>()
  const current = page?.key === key ? page : undefined
  const cursor = current?.cursor ?? ''
  const items = current?.items ?? []
  // Returning to a preview pauses any unfinished continuation until the group reopens.
  const paused = mode === 'off' || (mode === 'preview' && !!cursor)
  const busy = !paused && (!current || current.busy)

  useEffect(() => {
    if (!busy) return
    const controller = new AbortController()
    const {signal} = controller
    const found = new Map(items.map(item => [item.id, item]))
    function publish(busy: boolean, next = cursor, failed = false) {
      if (!signal.aborted) setPage({key, items: [...found.values()], cursor: next, busy, failed})
    }
    async function run() {
      try {
        const next = await load(cursor, mode === 'preview' ? previewSize : pageSize, signal, batch => {
          if (!batch.length || signal.aborted) return
          for (const item of batch) found.set(item.id, item)
          publish(true)
        })
        publish(false, next)
      } catch {
        publish(false, cursor, true)
      }
    }
    const timer = window.setTimeout(run, cursor || current ? 0 : delay)
    return () => {
      window.clearTimeout(timer)
      controller.abort()
    }
  }, [key, busy, mode])

  function request() {
    if (current && !busy) setPage({...current, busy: true, failed: false})
  }
  if (mode === 'off') return {items: [], cursor: '', busy: false, failed: false, request}
  return {items, cursor, busy, failed: !!current?.failed, request}
}

export function useComposerResults(priority: ComposerSearchPriority, expanded: ComposerSource | undefined, term: string,
  {files, chats, knowledge, projectFolder, excludeConversationId}: {
    files: boolean; chats?: 'insert' | 'open'; knowledge: boolean; projectFolder?: string; excludeConversationId?: string
  }) {
  function mode(source: ComposerSource, enabled = true) {
    return enabled ? sourceMode(priority, expanded, term, source) : 'off'
  }
  const delay = term ? 180 : 0
  const needle = term.toLocaleLowerCase()
  const fileResults = useSource(JSON.stringify([projectFolder, term]), mode('files', files), delay, async (cursor, limit, signal, append) => {
    const result = await searchComposerFiles(term, projectFolder, cursor, limit, signal)
    append(result.items.map(file => ({
      kind: 'file', id: 'file:' + file.attachment.path, name: file.title, description: file.description,
      fileKind: file.kind, file: file.attachment,
    })))
    return result.cursor
  })
  const chatKey = JSON.stringify([term, chats, excludeConversationId])
  const chatResults = useSource(chatKey, mode('chats', !!chats), delay, async (cursor, limit, signal, append) => {
    const result = await api.searchMessages({term, groupByConversation: true, limit, cursor, excludeConversationId}, {signal})
    append(result.hits.map(hit => {
      const {conversationId, title} = hit
      const snippet = chatExcerpt(hit, needle)
      return {
        kind: 'chat', id: 'chat:' + conversationId, name: title, reference: {conversationId, title},
        description: chats === 'open' ? ['打开聊天', snippet].filter(Boolean).join(' · ') : snippet,
      }
    }))
    return result.nextCursor
  })
  const pages = useSource(term, mode('pages', knowledge), delay, async (cursor, limit, signal, append) => {
    const result = await knowledgeApi.searchPages({query: term, cursor, limit}, {signal})
    append(result.hits.flatMap(({page, spaceName}) => page ? [{
      kind: 'wiki' as const, id: 'page:' + page.id, name: page.title, description: spaceName,
      reference: {spaceId: page.spaceId, pageId: page.id, title: page.title, description: page.description, spaceName},
    }] : []))
    return result.nextCursor
  })
  const spaces = useSource(term, mode('spaces', knowledge), delay, async (cursor, limit, signal, append) => {
    const result = await knowledgeApi.listSpaces({query: term, cursor, limit}, {signal})
    append(result.spaces.filter(space => !space.deletedAt && !space.invited).map(space => ({
      kind: 'wiki', id: 'space:' + space.id, name: space.name, description: space.description,
      reference: {spaceId: space.id, pageId: '', title: space.name, description: space.description},
    })))
    return result.nextCursor
  })
  const devices = useSource(term, mode('devices'), delay, async (cursor, limit, signal, append) => {
    const result = await api.searchDevices({query: term, cursor, limit}, {signal})
    append(result.devices.map(({kind, id, name}) => ({
      kind: 'device', id: 'device:' + kind + ':' + id, name, reference: {kind, id, name},
    })))
    return result.nextCursor
  })
  const skillQuery = priority === 'commands' && 'skills'.startsWith(needle) ? '' : term
  const skills = useSource(skillQuery, mode('skills'), delay, async (cursor, limit, signal, append) => {
    let next = ''
    for await (const batch of api.listSkills({query: skillQuery, cursor, limit}, {signal})) {
      if (signal.aborted) break
      append(batch.skills.map(skill => ({
        kind: 'skill', id: 'skill:' + (skill.entryId || skill.path), name: skill.name, skill,
        description: [skill.packName, skill.description].filter(Boolean).join(' · '),
      })))
      if (batch.nextCursor) next = batch.nextCursor
    }
    return next
  })
  return {files: fileResults, chats: chatResults, pages, spaces, devices, skills}
}
