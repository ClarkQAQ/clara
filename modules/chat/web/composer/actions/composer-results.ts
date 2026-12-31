import { usePageRevision } from '../../../../../web/src/shared/api/page-events'
import { t, useLocale } from '../../../../../web/src/shared/i18n'
import { useEffect, useState } from 'react'
import { api } from '../../../../../web/src/shared/api/api'
import { chatExcerpt } from '../../sidebar/chat-results'
import type { ChatReference, DeviceReference } from '../editor/composer-content'
import { searchComposerFiles } from '../attachments/composer-library'
import { pageSize, previewSize, sourceMode, type ComposerSearchPriority, type ComposerSource, type SourceMode } from './composer-menu'
import type { ComposerAttachment } from '../home-composer-draft'
import { knowledgeApi, type KnowledgeSelection } from '@clara/knowledge/web/knowledge-api'
import type { Skill } from '../../../../../web/src/rpc/cloud/v1/workspace_pb'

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
  const language = useLocale()
  const needle = term.toLocaleLowerCase(language)
  const library = usePageRevision(['library', 'sharing'])
  const deviceRevision = usePageRevision('devices')
  const [conversationRevision, changed] = useState(0)
  useEffect(() => {
    const refresh = () => changed(n => n + 1)
    window.addEventListener('clara:conversations-changed', refresh)
    return () => window.removeEventListener('clara:conversations-changed', refresh)
  }, [])
  const fileResults = useSource(JSON.stringify([projectFolder, term, language, library]), mode('files', files), delay, async (cursor, limit, signal, append) => {
    const result = await searchComposerFiles(term, projectFolder, cursor, limit, signal)
    append(result.items.map(file => ({
      kind: 'file', id: 'file:' + file.attachment.path, name: file.title, description: file.description,
      fileKind: file.kind, file: file.attachment,
    })))
    return result.cursor
  })
  const chatKey = JSON.stringify([term, chats, excludeConversationId, language, conversationRevision])
  const chatResults = useSource(chatKey, mode('chats', !!chats), delay, async (cursor, limit, signal, append) => {
    const result = await api.searchMessages({term, groupByConversation: true, limit, cursor, excludeConversationId}, {signal})
    append(result.hits.map(hit => {
      const {conversationId, title} = hit
      const snippet = chatExcerpt(hit, needle)
      return {
        kind: 'chat', id: 'chat:' + conversationId, name: title, reference: {conversationId, title},
        description: chats === 'open' ? [t('chat.composer.openChat'), snippet].filter(Boolean).join(' · ') : snippet,
      }
    }))
    return result.nextCursor
  })
  const pages = useSource(JSON.stringify([term, library]), mode('pages', knowledge), delay, async (cursor, limit, signal, append) => {
    const result = await knowledgeApi.searchPages({query: term, cursor, limit}, {signal})
    append(result.hits.flatMap(({page}) => page ? [{
      kind: 'wiki' as const, id: 'page:' + page.id, name: page.title, description: page.description,
      reference: {pageId: page.id, title: page.title, description: page.description},
    }] : []))
    return result.nextCursor
  })
  const devices = useSource(JSON.stringify([term, deviceRevision]), mode('devices'), delay, async (cursor, limit, signal, append) => {
    const result = await api.searchDevices({query: term, cursor, limit}, {signal})
    append(result.devices.map(({kind, id, name}) => ({
      kind: 'device', id: 'device:' + kind + ':' + id, name, reference: {kind, id, name},
    })))
    return result.nextCursor
  })
  const skillQuery = priority === 'commands' && 'skills'.startsWith(needle) ? '' : term
  const skills = useSource(JSON.stringify([skillQuery, library]), mode('skills'), delay, async (cursor, limit, signal, append) => {
    let next = ''
    for await (const batch of api.listSkills({query: skillQuery, cursor, limit}, {signal})) {
      if (signal.aborted) break
      append(batch.skills.map(skill => ({
        kind: 'skill', id: 'skill:' + (skill.entryId || skill.path), name: skill.name, skill,
        description: skill.description,
      })))
      if (batch.nextCursor) next = batch.nextCursor
    }
    return next
  })
  return {files: fileResults, chats: chatResults, pages, devices, skills: {...skills, items: distinguishSkills(skills.items)}}
}

function distinguishSkills(items: Suggestion[]) {
  const names = new Map<string, number>()
  for (const {name} of items) names.set(name, (names.get(name) ?? 0) + 1)
  return items.map(item => {
    if (item.kind !== 'skill' || names.get(item.name) === 1) return item
    const directory = item.skill.path.replace(/\/SKILL\.md$/, '')
    if (directory === '/' + item.name) return item
    return {...item, description: [directory, item.description].filter(Boolean).join(' · ')}
  })
}
