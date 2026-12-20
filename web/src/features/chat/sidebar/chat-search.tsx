import { useEffect, useId, useLayoutEffect, useMemo, useRef, useState, type KeyboardEvent } from 'react'
import { Image, MessageCircle, X } from 'lucide-react'
import { checkHttpResponse } from '../../../shared/errors/errors'
import { libraryRequest } from '../../../shared/api/transfers'
import { accountDate, formatAccountTime } from '../../../shared/lib/account-time'
import { compareResults, titleRank, useChatResults, type ChatResult, type SearchResult } from './chat-results'
import { useErrorDialogTarget } from '../../../shared/errors/error-provider'
import { isPackKind } from '../../library/library-api'
import { NodeIcon } from '../../library/browser/library-node-icon'
import { useCursor } from '../../../shared/lib/use-cursor'
import type { KnowledgeRoute } from '../../knowledge/knowledge-route'
import { libraryJSON, libraryNodeTitle, librarySearchDescription, openLibraryFile, type LibraryNode } from '../../library/library-nodes'
import { ProjectIcon } from './project-settings'
import { usePreferences } from '../../../shared/preferences/preferences-context'
import type { Conversation } from '../../../rpc/cloud/v1/conversations_pb'
import type { SidebarGroup } from '../../../rpc/cloud/v1/preferences_pb'
import './chat-search.css'

const filters = [
  ['all', '全部'],
  ['chat', '聊天'],
  ['image', '图像'],
  ['file', '文件'],
  ['project', '项目'],
] as const
type Filter = typeof filters[number][0]

type Result = ChatResult | SearchResult & (
  { kind: 'project'; project: SidebarGroup } |
  { kind: 'file' | 'image'; node: LibraryNode }
)

function resultDate(timestamp: bigint, timezone: string, today: ReturnType<typeof accountDate>) {
  const date = accountDate(timestamp, timezone)
  if (date.equals(today)) return '今天'
  if (date.equals(today.subtract({ days: 1 }))) return '昨天'
  return formatAccountTime(timestamp, timezone, { year: 'numeric', month: 'numeric', day: 'numeric' })
}

function SearchImage({ node }: { node: LibraryNode }) {
  const container = useRef<HTMLSpanElement>(null)
  const [url, setUrl] = useState('')
  const [failed, setFailed] = useState(false)
  useEffect(() => {
    const element = container.current
    if (!element) return
    const request = new AbortController()
    let preview = ''
    setUrl('')
    setFailed(false)
    const load = async () => {
      try {
        const response = checkHttpResponse(await libraryRequest('content', { id: node.id }, { signal: request.signal }))
        const body = await response.blob()
        if (request.signal.aborted) return
        preview = URL.createObjectURL(body)
        setUrl(preview)
      } catch {
        if (!request.signal.aborted) setFailed(true)
      }
    }
    const observer = new IntersectionObserver(entries => {
      if (!entries.some(entry => entry.isIntersecting)) return
      observer.disconnect()
      void load()
    }, { rootMargin: '96px' })
    observer.observe(element)
    return () => {
      observer.disconnect()
      request.abort()
      if (preview) URL.revokeObjectURL(preview)
    }
  }, [node.id, node.modifiedAt])

  return <span className="chat-search-image" ref={container}>
    {url && !failed ? <img src={url} alt="" onError={() => setFailed(true)} /> : <Image aria-hidden="true" />}
  </span>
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
  }, searchFiles ? 180 : 0)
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
        id: 'project:' + project.id, kind: 'project', project, title: project.title, subtitle: '项目', rank,
      })
    }
    for (const node of files.items) {
      const image = node.kind === 'image' || node.kind === 'sticker' || node.mime.startsWith('image/')
      const title = libraryNodeTitle(node)
      results.push({
        id: 'file:' + node.id, kind: image ? 'image' : 'file', node, title,
        subtitle: librarySearchDescription(node),
        date: BigInt(node.modifiedAt), rank: titleRank(title, needle),
      })
    }
    return results.sort(compareResults)
  }, [chats.items, projects, needle, valid, files.items])

  const results = !term || filter === 'all' ? matches : matches.filter(item => item.kind === filter)
  const current = results.findIndex(item => item.id === selected)
  const optionId = (index: number) => listId + '-result-' + index

  function activate(item: Result) {
    if (item.kind === 'chat') openConversation(item.conversationId)
    else if (item.kind === 'project') openProject(item.project)
    else if (item.node.kind === 'space' || item.node.kind === 'page') {
      openSpace({spaceId: item.node.spaceId, pageId: item.node.pageId})
    } else if (item.node.kind === 'folder' || isPackKind(item.node.kind)) {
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
    <dialog className="chat-search-dialog" aria-label="搜索" ref={dialog}
      onCancel={event => {
        event.preventDefault()
        close()
      }}
      onClick={event => { if (event.target === event.currentTarget) close() }}>
      <div className="chat-search-content">
        <header className="chat-search-toolbar">
          <input ref={input} type="text" role="combobox" aria-label="搜索词" aria-autocomplete="list"
            aria-expanded={!!results.length} aria-controls={listId}
            aria-activedescendant={current >= 0 ? optionId(current) : undefined}
            placeholder="搜索..." value={query} onChange={event => updateQuery(event.target.value)}
            onKeyDown={handleSearchKey} autoComplete="off" />
          {!!query && <button type="button" className="chat-search-clear" onClick={() => { updateQuery(''); input.current?.focus() }}>清除</button>}
          <button type="button" className="icon" aria-label="关闭搜索" onClick={close}><X /></button>
        </header>
        {term ? <div className="chat-search-filters" role="group" aria-label="搜索类别">
          {filters.map(([value, title]) => <button type="button" key={value} aria-pressed={filter === value} onClick={() => {
            setFilter(value)
            setSelected('')
            if (pane.current) pane.current.scrollTop = 0
            input.current?.focus()
          }}>{title}</button>)}
        </div> : <h2 className="chat-search-caption">最近聊天</h2>}
        <div className="chat-search-scroll" ref={pane}>
          <div id={listId} role="listbox" aria-label={term ? '搜索结果' : '最近聊天'}
            className={'chat-search-results' + (term && filter === 'image' ? ' chat-search-grid' : '')}>
            {results.map((item, index) => <div id={optionId(index)} role="option" aria-selected={current === index}
              aria-label={term && filter === 'image' ? item.title : undefined}
              key={item.id} className="chat-search-result" onClick={() => activate(item)}>
              {term && filter === 'image' && item.kind === 'image' ? <>
                <SearchImage node={item.node} />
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
          {searchChats && chats.cursor && <button type="button" className="chip" disabled={chats.busy} onClick={chats.more}>加载更多聊天</button>}
          {searchFiles && files.cursor && <button type="button" className="chip" disabled={files.busy} onClick={files.more}>加载更多文件</button>}
          {(!results.length || failed) && <p className="chat-search-status" role="status">
            {!term ? '还没有聊天' : !valid ? '搜索词过长' : pending ? '正在搜索…'
              : failed ? (results.length ? '部分结果加载失败' : '搜索结果加载失败') : '没有匹配结果'}
          </p>}
        </div>
      </div>
    </dialog>
  </>
}
