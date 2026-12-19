import { nameOf, dateTime } from './asset-format'
import { Empty } from './asset-list-state'
import { nodeLabels } from '../library-nodes'
import { useLayoutEffect, useRef, useState } from 'react'
import { Code, ConnectError } from '@connectrpc/connect'
import { Grid2X2, List, ListFilter, RotateCcw } from 'lucide-react'
import { DisplayError, errorMessage } from '../../../shared/errors/errors'
import { api } from '../../../shared/api/api'
import { formatAccountTime, relativeAccountTime, shortDateTime } from '../../../shared/lib/account-time'
import { ConfirmAction, type ConfirmActionOptions } from '../../../shared/ui/dialog'
import { useErrorReporter } from '../../../shared/errors/error-provider'
import { knowledgeApi } from '../../knowledge/knowledge-api'
import { refreshKnowledgeDirectory } from '../../knowledge/knowledge-data'
import { useCursor } from '../../../shared/lib/use-cursor'
import { NodeIcon } from '../browser/library-node-icon'
import { mergeTrashPages } from './library-trash-pages'
import { TrashIcon } from '../../../shared/ui/openai-icons'
import { usePreferences } from '../../../shared/preferences/preferences-context'
import { SidebarMenu } from '../../../shared/ui/sidebar-menu'
import { TooltipButton } from '../../../shared/ui/tooltip'
import { useScrollContinuation } from '../../../shared/lib/use-scroll-continuation'
import { formatBytes } from '../../../shared/lib/format-bytes'
import { WorkspaceBreadcrumbs, WorkspacePageHeader, WorkspacePageSearch } from '../../../shared/ui/workspace-page'
import './library-assets.css'

function retentionText(ms: bigint) {
  const day = 86_400_000n
  const hour = 3_600_000n
  const minute = 60_000n
  if (ms % day === 0n) return `${ms / day} 天`
  if (ms % hour === 0n) return `${ms / hour} 小时`
  if (ms % minute === 0n) return `${ms / minute} 分钟`
  return `${Number(ms) / 1000} 秒`
}

type RecycledEntry = {
  key: string
  name: string
  kind: string
  detail: string
  deletedAt: bigint
  expiresAt?: bigint
  restore: () => Promise<unknown>
  purge?: () => Promise<unknown>
}

const trashFilters = {all: '全部', files: '文件', knowledge: '页面和资料空间'} as const
type TrashFilter = keyof typeof trashFilters

export function TrashPage({returnToLibrary}: {returnToLibrary: () => void}) {
  const {timezone} = usePreferences()
  const report = useErrorReporter()
  const viewport = useRef<HTMLElement>(null)
  const [retention, setRetention] = useState<bigint>()
  const [action, setAction] = useState<ConfirmActionOptions>()
  const [restoring, setRestoring] = useState('')
  const [status, setStatus] = useState('')
  const [search, setSearch] = useState('')
  const [filter, setFilter] = useState<TrashFilter>('all')
  const [filterAnchor, setFilterAnchor] = useState<HTMLButtonElement>()
  const [layout, setLayout] = useState<'list' | 'grid'>('list')
  const query = search.trim()
  const files = useCursor<RecycledEntry>(query, async (pageToken, signal) => {
    const result = await api.listTrash({pageToken, query}, {signal})
    if (!signal.aborted) setRetention(result.retentionMillis)
    return {
      items: result.items.map(item => ({
        key: 'file:' + item.id,
        name: nameOf(item.path),
        kind: item.libraryKind || (item.directory ? 'folder' : 'file'),
        detail: (item.conversationFile ? '/对话/' + nameOf(item.path) : item.path) + ' · ' + formatBytes(item.size),
        deletedAt: item.deletedAt,
        expiresAt: item.expiresAt,
        restore: () => api.restoreTrash({id: item.id}),
        purge: () => api.purgeTrash({id: item.id}),
      })),
      cursor: result.nextPageToken,
    }
  }, query ? 200 : 0)
  const knowledge = useCursor<RecycledEntry>(query, async (cursor, signal) => {
    const result = await knowledgeApi.listKnowledgeTrash({cursor, query}, {signal})
    return {
      items: result.items.map(item => {
        const key = {spaceId: item.spaceId, pageId: item.pageId}
        return {
          key: 'wiki:' + item.spaceId + '/' + item.pageId,
          name: item.name,
          kind: item.pageId ? 'page' : 'space',
          detail: item.spaceName,
          deletedAt: item.deletedAt,
          restore: () => item.pageId ? knowledgeApi.restorePage(key) : knowledgeApi.restoreSpace(key),
          purge: item.canPurge ? () => knowledgeApi.purgeKnowledgeTrash(key) : undefined,
        }
      }),
      cursor: result.nextCursor,
    }
  }, query ? 200 : 0)

  const showFiles = filter !== 'knowledge'
  const showKnowledge = filter !== 'files'
  const moreToRead = (source: typeof files) => !!(source.cursor || !source.items.length && (source.busy || source.error))
  const {items: entries, next} = mergeTrashPages(
    showFiles ? {items: files.items, hasMore: moreToRead(files)} : undefined,
    showKnowledge ? {items: knowledge.items, hasMore: moreToRead(knowledge)} : undefined,
  )
  const nextSource = next === 'files' ? files : next === 'knowledge' ? knowledge : undefined
  const hasError = (showFiles && !!files.error) || (showKnowledge && !!knowledge.error)
  const loading = (showFiles && files.busy) || (showKnowledge && knowledge.busy)
  const canLoadMore = !!(nextSource?.cursor && !nextSource.busy && !nextSource.error && !restoring)
  const continuation = useScrollContinuation(canLoadMore, () => nextSource?.more())
  const canClear = !!(query || files.items.length || knowledge.items.some(item => item.purge) || knowledge.cursor)

  useLayoutEffect(() => {
    if (viewport.current) viewport.current.scrollTop = 0
  }, [query, filter])

  async function refresh() {
    await Promise.all([files.refresh(), knowledge.refresh()])
    refreshKnowledgeDirectory()
  }

  async function restore(item: RecycledEntry) {
    setRestoring(item.key)
    setStatus('')
    try {
      await item.restore()
      await refresh()
      setStatus('已恢复 ' + item.name)
    } catch (reason) {
      if (ConnectError.from(reason).code === Code.AlreadyExists) report(new DisplayError('原位置已有同名项目。请先移动或重命名现有项目。'))
      else report(reason)
    } finally {
      setRestoring('')
    }
  }

  function purge(item: RecycledEntry) {
    if (!item.purge) return
    const remove = item.purge
    setAction({title:'永久删除', description:`永久删除「${item.name}」？此操作无法撤销。`, label:'永久删除', danger:true, run:async () => {
      await remove()
      await refresh()
      setStatus('已永久删除 ' + item.name)
    }})
  }

  function clear() {
    setAction({title:'清空回收站', description:'永久删除个人回收站中的文件，以及你有权永久删除的页面和资料空间？此操作无法撤销。',
      label:'清空回收站', danger:true, run:async () => {
        setStatus('')
        const [fileResult, knowledgeResult] = await Promise.allSettled([api.clearTrash({}), knowledgeApi.clearKnowledgeTrash({})])
        await refresh()
        if (fileResult.status === 'rejected') {
          if (knowledgeResult.status === 'fulfilled') throw new DisplayError('已清空可永久删除的页面和资料空间。个人文件清空失败。' + errorMessage(fileResult.reason))
          throw fileResult.reason
        }
        if (knowledgeResult.status === 'rejected') {
          throw new DisplayError('已清空个人文件。页面和资料空间清空失败。' + errorMessage(knowledgeResult.reason))
        }
        setStatus('已清空可永久删除的项目')
      }})
  }

  return <section className="library-page library-managed library-trash workspace-page" aria-label="回收站" ref={viewport}>
    <WorkspaceBreadcrumbs items={[
      {id:'root', label:'资料空间', renderLink:label => <button type="button" onClick={returnToLibrary}>{label}</button>},
      {id:'trash', label:'回收站'},
    ]} />
    <WorkspacePageHeader heading={<h1>回收站</h1>} actions={<>
      <WorkspacePageSearch aria-label="搜索回收站" value={search} disabled={!!restoring} onChange={event => setSearch(event.target.value)} />
      <button type="button" className="chip danger library-trash-clear" disabled={!canClear || !!restoring} onClick={clear}>清空回收站</button>
    </>} />
    <div className="node-controls library-trash-toolbar">
      {retention !== undefined && <p>已删除项目保留 {retentionText(retention)}，到期后永久删除。</p>}
      <div className="node-view-tools">
        <TooltipButton className="icon" label="筛选回收站" aria-haspopup="menu" aria-expanded={!!filterAnchor}
          data-filtered={filter !== 'all' || undefined} onClick={event => setFilterAnchor(filterAnchor ? undefined : event.currentTarget)}><ListFilter /></TooltipButton>
        <div className="node-layout-switch" role="group" aria-label="显示方式">
          <TooltipButton className="icon" label="网格视图" aria-pressed={layout === 'grid'} onClick={() => setLayout('grid')}><Grid2X2 /></TooltipButton>
          <TooltipButton className="icon" label="列表视图" aria-pressed={layout === 'list'} onClick={() => setLayout('list')}><List /></TooltipButton>
        </div>
      </div>
    </div>
    {filterAnchor && <SidebarMenu label="筛选回收站" anchor={filterAnchor} align="end" close={() => setFilterAnchor(undefined)}
      items={(Object.keys(trashFilters) as TrashFilter[]).map(id => ({id, label: trashFilters[id], checked: id === filter,
        action: () => { setFilter(id); setFilterAnchor(undefined) }}))} />}
    {status && <p className="subtle library-managed-toolbar" role="status">{status}</p>}
    {(showFiles || retention === undefined) && files.error && !files.cursor && <div className="library-trash-error" role="status">
      {showFiles ? '个人文件读取失败' : '保留期限读取失败'}
      <button type="button" className="chip" onClick={() => void files.refresh()}>重试</button></div>}
    {showKnowledge && knowledge.error && !knowledge.cursor && <div className="library-trash-error" role="status">空间和页面读取失败
      <button type="button" className="chip" onClick={() => void knowledge.refresh()}>重试</button></div>}
    {entries.length > 0 && <ul className="library-managed-list library-trash-entries" data-layout={layout} aria-label="回收站项目">
      {entries.map(item => {
        const expiry = item.expiresAt ?? (retention === undefined ? undefined : item.deletedAt + retention)
        const deletedAt = formatAccountTime(item.deletedAt, timezone, shortDateTime)
        return <li key={item.key} className="library-managed-row" data-kind={item.kind}>
          <span className="node-thumbnail"><NodeIcon kind={item.kind} /></span>
          <div className="library-managed-name">
            <span title={item.detail || undefined}>{item.name}</span>
            <small>{item.kind === 'space' ? '资料空间' : nodeLabels[item.kind] || '文件'} · <time dateTime={dateTime(item.deletedAt)}
              title={expiry === undefined ? deletedAt : `${deletedAt} · 到期于 ${formatAccountTime(expiry, timezone, shortDateTime)}`}>{relativeAccountTime(Number(item.deletedAt))}删除</time></small>
          </div>
          <div className="library-row-actions">
            <TooltipButton type="button" className="icon" label={'恢复 ' + item.name} disabled={!!restoring} onClick={() => void restore(item)}><RotateCcw /></TooltipButton>
            {item.purge && <TooltipButton type="button" className="icon danger" label={'永久删除 ' + item.name} disabled={!!restoring} onClick={() => purge(item)}><TrashIcon /></TooltipButton>}
          </div>
        </li>
      })}
    </ul>}
    {!entries.length && loading && <div role="status" aria-label="正在读取回收站" className="library-trash-placeholder" data-layout={layout}>
      {[0, 1, 2, 3].map(row => <div key={row} aria-hidden="true"><span /><span /></div>)}
    </div>}
    {!entries.length && !loading && !hasError && <Empty icon={TrashIcon} title={query || filter !== 'all' ? '没有匹配的项目' : '回收站为空'} />}
    {nextSource?.cursor && <div className="library-trash-continuation" ref={continuation}>
      {nextSource.error ? <div className="library-trash-error" role="status">
        {next === 'files' ? '个人文件读取失败' : '空间和页面读取失败'}
        <button type="button" className="chip" onClick={() => nextSource.more()}>重试</button>
      </div> : nextSource.busy ? <p className="subtle" role="status">正在加载…</p> :
        <button type="button" className="chip" disabled={!canLoadMore} onClick={() => nextSource.more()}>加载更多</button>}
    </div>}
    {action && <ConfirmAction action={action} close={() => setAction(undefined)} />}
  </section>
}
