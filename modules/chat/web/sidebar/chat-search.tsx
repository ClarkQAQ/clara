import { t, useLocale } from '../../../../web/src/shared/i18n'
import { useId, useLayoutEffect, useMemo, useRef, useState, type KeyboardEvent } from 'react'
import { MessageCircle, X } from 'lucide-react'
import { LibraryThumbnail, useThumbnails } from '@clara/storage/web/browser/library-thumbnail'
import { accountDate, formatAccountTime } from '../../../../web/src/shared/lib/account-time'
import { compareResults, titleRank, useChatResults, type ChatResult, type SearchResult } from './chat-results'
import { useErrorDialogTarget } from '../../../../web/src/shared/errors/error-provider'
import { NodeIcon } from '@clara/storage/web/browser/library-node-icon'
import { useCursor } from '../../../../web/src/shared/lib/use-cursor'
import type { KnowledgeRoute } from '@clara/knowledge/web/knowledge-route'
import { libraryJSON, libraryNodeTitle, librarySearchDescription, openLibraryFile, type LibraryNode } from '@clara/storage/web/library-nodes'
import { ProjectIcon } from './project-settings'
import { usePreferences } from '../../../../web/src/shared/preferences/preferences-context'
import type { Conversation } from '../../../../web/src/rpc/cloud/v1/conversations_pb'
import type { SidebarGroup } from '../../../../web/src/rpc/cloud/v1/preferences_pb'
import './chat-search.css'

const filters = [
  ['all', 'common.all'],
  ['chat', 'chat.composer.chats'],
  ['image', 'chat.search.images'],
  ['file', 'chat.composer.files'],
  ['project', 'chat.search.projects'],
] as const
type Filter = typeof filters[number][0]

type Result = ChatResult | SearchResult & (
  { kind: 'project'; project: SidebarGroup } |
  { kind: 'file' | 'image'; node: LibraryNode }
)

function resultDate(timestamp: bigint, timezone: string, today: ReturnType<typeof accountDate>) {
  const date = accountDate(timestamp, timezone)
  if (date.equals(today)) return t('common.today')
  if (date.equals(today.subtract({ days: 1 }))) return t('chat.search.yesterday')
  return formatAccountTime(timestamp, timezone, { year: 'numeric', month: 'numeric', day: 'numeric' })
}

export function ChatSearch({ conversations, projects, close, openConversation, openProject, openSpace, openFolder }: {
  conversations: Conversation[]
  projects: SidebarGroup[]
  close: () => void
  openConversation: (id: string) => void
  openProject: (project: SidebarGroup) => void
  openSpace: (route: KnowledgeRoute) => void
  openFolder: (id: string) => void
}) {
  const language = useLocale()
  const images = useThumbnails()
  const {timezone} = usePreferences()
  const today = accountDate(Date.now(), timezone)
  const [query, setQuery] = useState('')
  const [filter, setFilter] = useState<Filter>('all')
  const [selected, setSelected] = useState('')
  const dialog = useRef<HTMLDialogElement>(null)
  const input = useRef<HTMLInputElement>(null)
  const pane = useRef<HTMLDivElement>(null)
  const listId = useId()
  const registerErrors = useErrorDialogTarget()
  const term = query.trim()
  const needle = term.toLowerCase()
  const chats = useChatResults(conversations, term)
  const {valid} = chats
  const searchChats = filter === 'all' || filter === 'chat'
  const searchFiles = !!term && valid && (filter === 'all' || filter === 'image' || filter === 'file')
  const imagesOnly = filter === 'image'
  const files = useCursor<LibraryNode>(JSON.stringify([searchFiles, term, imagesOnly]), async (cursor, signal) => {
    if (!searchFiles) return {items: [], cursor: ''}
    const query: Record<string, string> = {q: term}
    if (imagesOnly) query.kind = 'image'
    if (cursor) query.cursor = cursor
    const page = await libraryJSON<{entries: LibraryNode[]; nextCursor: string}>('entries', query, {signal})
    return {items: page.entries, cursor: page.nextCursor}
  }, searchFiles ? 180 : 0, 'clara:library-changed')
  const pending = (searchChats && chats.busy) || (searchFiles && files.busy)
  const failed = (searchChats && chats.error) || (searchFiles && !!files.error)

  useLayoutEffect(() => {
    const element = dialog.current
    if (!element) return
    element.showModal()
    const unregister = registerErrors(element)
    return () => {
      unregister()
      element.close()
    }
  }, [registerErrors])

  useLayoutEffect(() => {
    input.current?.focus({preventScroll: true})
  }, [])

  const matches = useMemo(() => {
    if (!needle || !valid) return chats.items
    const results: Result[] = [...chats.items]
    for (const project of projects) {
      const rank = titleRank(project.title, needle)
      if (rank < 3) results.push({
        id: 'project:' + project.id, kind: 'project', project, title: project.title, subtitle: t('chat.search.projects'), rank,
      })
    }
    for (const node of files.items) {
      const image = node.kind === 'image' || node.mime.startsWith('image/')
      const title = libraryNodeTitle(node)
      results.push({
        id: 'file:' + node.id, kind: image ? 'image' : 'file', node, title,
        subtitle: librarySearchDescription(node),
        date: BigInt(node.modifiedAt), rank: titleRank(title, needle),
      })
    }
    return results.sort(compareResults)
  }, [chats.items, projects, needle, valid, files.items, language])

  const results = !term || filter === 'all' ? matches : matches.filter(item => item.kind === filter)
  const current = results.findIndex(item => item.id === selected)
  const optionId = (index: number) => listId + '-result-' + index

  function activate(item: Result) {
    if (item.kind === 'chat') openConversation(item.conversationId)
    else if (item.kind === 'project') openProject(item.project)
    else if (item.node.kind === 'page') {
      openSpace({pageId: item.node.pageId})
    } else if (item.node.kind === 'folder') {
      openFolder(item.node.id)
    } else {
      close()
      openLibraryFile(item.node.id)
    }
  }

  function updateQuery(value: string) {
    setQuery(value)
    setSelected('')
    if (!value.trim()) setFilter('all')
    if (pane.current) pane.current.scrollTop = 0
  }

  function handleSearchKey(event: KeyboardEvent<HTMLInputElement>) {
    if (event.nativeEvent.isComposing || !results.length) return
    if (event.key === 'Enter') {
      event.preventDefault()
      activate(results[Math.max(current, 0)])
      return
    }
    if (event.key !== 'ArrowDown' && event.key !== 'ArrowUp') return
    event.preventDefault()
    const index = current < 0 ? (event.key === 'ArrowDown' ? 0 : results.length - 1)
      : Math.max(0, Math.min(results.length - 1, current + (event.key === 'ArrowDown' ? 1 : -1)))
    setSelected(results[index].id)
    document.getElementById(optionId(index))?.scrollIntoView({ block: 'nearest' })
  }

  return <>
    <dialog className="chat-search-dialog" aria-label={t('common.search')} ref={dialog}
      onCancel={event => {
        event.preventDefault()
        close()
      }}
      onClick={event => { if (event.target === event.currentTarget) close() }}>
      <div className="chat-search-content">
        <header className="chat-search-toolbar">
          <input ref={input} type="text" role="combobox" aria-label={t('chat.search.query')} aria-autocomplete="list"
            aria-expanded={!!results.length} aria-controls={listId}
            aria-activedescendant={current >= 0 ? optionId(current) : undefined}
            placeholder={t('chat.search.placeholder')} value={query} onChange={event => updateQuery(event.target.value)}
            onKeyDown={handleSearchKey} autoComplete="off" />
          {!!query && <button type="button" className="chat-search-clear" onClick={() => { updateQuery(''); input.current?.focus() }}>{t('chat.search.clear')}</button>}
          <button type="button" className="icon" aria-label={t('chat.search.close')} onClick={close}><X /></button>
        </header>
        {term ? <div className="chat-search-filters" role="group" aria-label={t('chat.search.categories')}>
          {filters.map(([value, title]) => <button type="button" key={value} aria-pressed={filter === value} onClick={() => {
            setFilter(value)
            setSelected('')
            if (pane.current) pane.current.scrollTop = 0
            input.current?.focus()
          }}>{t(title)}</button>)}
        </div> : <h2 className="chat-search-caption">{t('chat.search.recent')}</h2>}
        <div className="chat-search-scroll" ref={pane}>
          <div id={listId} role="listbox" aria-label={term ? t('common.searchResults') : t('chat.search.recent')}
            className={'chat-search-results' + (term && filter === 'image' ? ' chat-search-grid' : '')}>
            {results.map((item, index) => <div id={optionId(index)} role="option" aria-selected={current === index}
              aria-label={term && filter === 'image' ? item.title : undefined}
              key={item.id} className="chat-search-result" onClick={() => activate(item)}>
              {term && filter === 'image' && item.kind === 'image' ? <>
                <LibraryThumbnail file={item.node} images={images} className="chat-search-image" />
                <span className="chat-search-image-name">{item.title}</span>
              </> : <>
                {item.kind === 'project' ? <ProjectIcon project={item.project} /> :
                  item.kind === 'chat' ? <MessageCircle aria-hidden="true" /> :
                  <NodeIcon kind={item.node.kind} />}
                <span className="chat-search-result-text">
                  <strong>{item.title}</strong>
                  {item.subtitle && <small>{item.subtitle}</small>}
                </span>
                {term && !!item.date && <small className="chat-search-date">{resultDate(item.date, timezone, today)}</small>}
              </>}
            </div>)}
          </div>
          {searchChats && chats.cursor && <button type="button" className="chip" disabled={chats.busy} onClick={chats.more}>{t('chat.search.moreChats')}</button>}
          {searchFiles && files.cursor && <button type="button" className="chip" disabled={files.busy} onClick={files.more}>{t('chat.search.moreFiles')}</button>}
          {(!results.length || failed) && <p className="chat-search-status" role="status">
            {!term ? t('chat.search.empty') : !valid ? t('chat.search.tooLong') : pending ? t('chat.composer.searching')
              : failed ? (results.length ? t('chat.search.partial') : t('chat.search.failed')) : t('chat.search.noMatch')}
          </p>}
        </div>
      </div>
    </dialog>
  </>
}
