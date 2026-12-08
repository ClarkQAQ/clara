import { useCallback, useEffect, useId, useLayoutEffect, useMemo, useRef, useState, type KeyboardEvent } from 'react'
import { File, Image, MessageCircle, X } from 'lucide-react'
import { checkHttpResponse } from './errors'
import { api, downloadResource, workspaceFileRequest } from './api'
import { accountDate, formatAccountTime } from './account-time'
import { messageDisplayText } from './agent-turn-groups'
import { useErrorDialogTarget, useErrorReporter } from './error-provider'
import { BlobMediaPreview } from './file-preview'
import { ProjectIcon } from './project-settings'
import { usePreferences } from './preferences'
import type { Conversation, SearchHit } from './rpc/cloud/v1/conversations_pb'
import type { SidebarGroup } from './rpc/cloud/v1/preferences_pb'
import type { File as CloudFile } from './rpc/cloud/v1/workspace_pb'
import './chat-search.css'

const filters = [
  ['all', '全部'],
  ['chat', '聊天'],
  ['image', '图像'],
  ['file', '文件'],
  ['project', '项目'],
] as const
type Filter = typeof filters[number][0]

const imageTypes: Readonly<Record<string, string>> = {
  avif: 'image/avif', bmp: 'image/bmp', gif: 'image/gif', heic: 'image/heic',
  jpeg: 'image/jpeg', jpg: 'image/jpeg', png: 'image/png', svg: 'image/svg+xml', webp: 'image/webp',
}

type Result = {
  id: string
  title: string
  subtitle?: string
  date?: bigint
  rank: number
} & (
  { kind: 'chat'; conversationId: string } |
  { kind: 'project'; project: SidebarGroup } |
  { kind: 'file'; path: string } |
  { kind: 'image'; path: string; mime: string }
)

type ImageResult = Extract<Result, { kind: 'image' }>
type Remote<T> = { term: string; values: T[]; failed?: boolean }

function compareResults(a: Result, b: Result) {
  const dateA = a.date ?? 0n
  const dateB = b.date ?? 0n
  return a.rank - b.rank || (dateA > dateB ? -1 : dateA < dateB ? 1 : a.title.localeCompare(b.title))
}

function titleRank(title: string, needle: string) {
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

function resultDate(timestamp: bigint, timezone: string, today: ReturnType<typeof accountDate>) {
  const date = accountDate(timestamp, timezone)
  if (date.equals(today)) return '今天'
  if (date.equals(today.subtract({ days: 1 }))) return '昨天'
  return formatAccountTime(timestamp, timezone, { year: 'numeric', month: 'numeric', day: 'numeric' })
}

async function readSearchImage(path: string, mime: string, signal: AbortSignal) {
  const response = await workspaceFileRequest(path, {signal})
  checkHttpResponse(response)
  const body = await response.blob()
  return body.slice(0, body.size, mime)
}

function SearchImage({ path, mime }: { path: string; mime: string }) {
  const container = useRef<HTMLSpanElement>(null)
  const [url, setUrl] = useState('')
  const [failed, setFailed] = useState(false)
  useEffect(() => {
    const element = container.current
    if (!element) return
    const request = new AbortController()
    let preview = ''
    const load = async () => {
      try {
        const body = await readSearchImage(path, mime, request.signal)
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
  }, [path, mime])

  return <span className="chat-search-image" ref={container}>
    {url && !failed ? <img src={url} alt="" onError={() => setFailed(true)} /> : <Image aria-hidden="true" />}
  </span>
}

function SearchImagePreview({file, close, report}: {file: ImageResult; close: () => void; report: (error: unknown) => void}) {
  const {path, mime, title} = file
  const load = useCallback((signal: AbortSignal) => readSearchImage(path, mime, signal), [path, mime])
  return <BlobMediaPreview name={title} kind="image" load={load} close={close} report={report}
    download={() => downloadResource({kind: 'file', path, name: title})} />
}

export function ChatSearch({ conversations, projects, close, openConversation, openProject }: {
  conversations: Conversation[]
  projects: SidebarGroup[]
  close: () => void
  openConversation: (id: string) => void
  openProject: (project: SidebarGroup) => void
}) {
  const {timezone} = usePreferences()
  const today = accountDate(Date.now(), timezone)
  const [query, setQuery] = useState('')
  const [filter, setFilter] = useState<Filter>('all')
  const [selected, setSelected] = useState('')
  const [preview, setPreview] = useState<ImageResult>()
  const [messages, setMessages] = useState<Remote<SearchHit>>()
  const [files, setFiles] = useState<Remote<CloudFile>>()
  const dialog = useRef<HTMLDialogElement>(null)
  const input = useRef<HTMLInputElement>(null)
  const pane = useRef<HTMLDivElement>(null)
  const listId = useId()
  const report = useErrorReporter()
  const registerErrors = useErrorDialogTarget()
  const term = query.trim()
  const needle = term.toLowerCase()
  const valid = new TextEncoder().encode(term).length <= 512
  const chatResults = messages?.term === term ? messages : undefined
  const fileResults = files?.term === term ? files : undefined
  const pending = !!term && valid && (
    ((filter === 'all' || filter === 'chat') && !chatResults) ||
    ((filter === 'all' || filter === 'image' || filter === 'file') && !fileResults)
  )
  const failed =
    ((filter === 'all' || filter === 'chat') && chatResults?.failed) ||
    ((filter === 'all' || filter === 'image' || filter === 'file') && fileResults?.failed)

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
    if (!preview) input.current?.focus({preventScroll: true})
  }, [preview])

  useEffect(() => {
    if (!term || !valid) return
    const request = new AbortController()
    const { signal } = request
    const timer = window.setTimeout(() => {
      void api.searchMessages({ term }, { signal }).then(value => {
        if (!signal.aborted) setMessages({ term, values: value.hits })
      }).catch(() => {
        if (!signal.aborted) setMessages({ term, values: [], failed: true })
      })
      void api.listFiles({ path: '/', term }, { signal }).then(value => {
        if (!signal.aborted) setFiles({ term, values: value.files })
      }).catch(() => {
        if (!signal.aborted) setFiles({ term, values: [], failed: true })
      })
    }, 180)
    return () => {
      window.clearTimeout(timer)
      request.abort()
    }
  }, [term, valid])

  const matches = useMemo(() => {
    const available = conversations.filter(item => !item.temporary)
    if (!needle) {
      return available.filter(item => !item.archived && !item.clara)
        .map<Result>(item => ({
          id: 'chat:' + item.id, kind: 'chat', conversationId: item.id, title: item.title,
          date: item.updatedAt, rank: 0,
        }))
        .sort(compareResults).slice(0, 6)
    }
    if (!valid) return []

    const byConversation = new Map<string, Result>()
    const availableById = new Map(available.map(item => [item.id, item]))
    const temporary = new Set(conversations.filter(item => item.temporary).map(item => item.id))
    for (const item of available) {
      const rank = titleRank(item.title, needle)
      if (rank === 3) continue
      byConversation.set(item.id, {
        id: 'chat:' + item.id, kind: 'chat', conversationId: item.id, title: item.title,
        date: item.updatedAt, rank,
      })
    }
    for (const hit of chatResults?.values ?? []) {
      if (temporary.has(hit.conversationId)) continue
      const item = availableById.get(hit.conversationId)
      const existing = byConversation.get(hit.conversationId)
      if (existing?.subtitle) continue
      const title = item?.title ?? hit.title
      const text = messageDisplayText(hit.message)
      byConversation.set(hit.conversationId, {
        id: 'chat:' + hit.conversationId, kind: 'chat', conversationId: hit.conversationId, title,
        subtitle: text && excerpt(text, needle),
        date: hit.message?.createdAt || item?.updatedAt, rank: existing?.rank ?? titleRank(title, needle),
      })
    }

    const results = [...byConversation.values()]
    for (const project of projects) {
      const rank = titleRank(project.title, needle)
      if (rank < 3) results.push({
        id: 'project:' + project.id, kind: 'project', project, title: project.title, subtitle: '项目', rank,
      })
    }
    for (const file of fileResults?.values ?? []) {
      if (file.directory) continue
      const title = file.path.split('/').at(-1) || file.path
      const extension = title.match(/\.([^.]+)$/)?.[1].toLowerCase() ?? ''
      const mime = Object.hasOwn(imageTypes, extension) ? imageTypes[extension] : undefined
      const details = {
        id: 'file:' + file.path, title, path: file.path, subtitle: file.path,
        date: file.modifiedAt, rank: titleRank(title, needle),
      }
      results.push(mime ? { ...details, kind: 'image', mime } : { ...details, kind: 'file' })
    }
    return results.sort(compareResults)
  }, [conversations, projects, needle, valid, chatResults, fileResults])

  const results = !term || filter === 'all' ? matches : matches.filter(item => item.kind === filter)
  const current = results.findIndex(item => item.id === selected)
  const optionId = (index: number) => listId + '-result-' + index

  function activate(item: Result) {
    if (item.kind === 'chat') openConversation(item.conversationId)
    else if (item.kind === 'project') openProject(item.project)
    else if (item.kind === 'image') {
      setSelected(item.id)
      setPreview(item)
    } else void downloadResource({kind: 'file', path: item.path, name: item.title}).catch(report)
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
    <dialog className="chat-search-dialog" aria-label="搜索" ref={dialog} data-previewing={preview ? '' : undefined}
      onCancel={event => {
        event.preventDefault()
        if (!preview) close()
      }}
      onClick={event => { if (!preview && event.target === event.currentTarget) close() }}>
      <div className="chat-search-content">
        <header className="chat-search-toolbar">
          <input ref={input} type="text" role="combobox" aria-label="搜索词" aria-autocomplete="list"
            aria-expanded={!!results.length} aria-controls={listId}
            aria-activedescendant={current >= 0 ? optionId(current) : undefined}
            placeholder="搜索..." value={query} onChange={event => updateQuery(event.target.value)}
            onKeyDown={handleSearchKey} autoComplete="off" maxLength={512} />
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
                <SearchImage path={item.path} mime={item.mime} />
                <span className="chat-search-image-name">{item.title}</span>
              </> : <>
                {item.kind === 'project' ? <ProjectIcon project={item.project} /> :
                  item.kind === 'chat' ? <MessageCircle aria-hidden="true" /> :
                  item.kind === 'image' ? <Image aria-hidden="true" /> : <File aria-hidden="true" />}
                <span className="chat-search-result-text">
                  <strong>{item.title}</strong>
                  {item.subtitle && <small>{item.subtitle}</small>}
                </span>
                {term && !!item.date && <small className="chat-search-date">{resultDate(item.date, timezone, today)}</small>}
              </>}
            </div>)}
          </div>
          {(!results.length || failed) && <p className="chat-search-status" role="status">
            {!term ? '还没有聊天' : !valid ? '搜索词过长' : pending ? '正在搜索…'
              : failed ? (results.length ? '部分结果加载失败' : '搜索结果加载失败') : '没有匹配结果'}
          </p>}
        </div>
      </div>
    </dialog>
    {preview && <SearchImagePreview key={preview.path} file={preview} close={() => setPreview(undefined)} report={report} />}
  </>
}
