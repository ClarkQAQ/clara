import { rich, t } from '../../../../web/src/shared/i18n'
import { nameOf, dateTime } from './asset-format'
import { Empty } from './asset-list-state'
import { nodeLabels } from '../library-nodes'
import { LibraryGrid } from '../browser/library-grid'
import { useLayoutEffect, useRef, useState, type ReactNode } from 'react'
import { Code, ConnectError } from '@connectrpc/connect'
import { Grid2X2, List, RotateCcw } from 'lucide-react'
import { DisplayError } from '../../../../web/src/shared/errors/errors'
import { api } from '../../../../web/src/shared/api/api'
import { formatAccountTime, relativeAccountTime, shortDateTime } from '../../../../web/src/shared/lib/account-time'
import { ConfirmAction, type ConfirmActionOptions } from '../../../../web/src/shared/ui/dialog'
import { useErrorReporter } from '../../../../web/src/shared/errors/error-provider'
import { refreshKnowledgeDirectory } from '@clara/knowledge/web/knowledge-data'
import { useCursor } from '../../../../web/src/shared/lib/use-cursor'
import { NodeIcon } from '../browser/library-node-icon'
import { TrashIcon } from '../../../../web/src/shared/ui/openai-icons'
import { usePreferences } from '../../../../web/src/shared/preferences/preferences-context'
import { TooltipButton } from '../../../../web/src/shared/ui/tooltip'
import { useScrollContinuation } from '../../../../web/src/shared/lib/use-scroll-continuation'
import { formatBytes } from '../../../../web/src/shared/lib/format-bytes'
import { WorkspaceBreadcrumbs, WorkspacePageHeader, WorkspacePageSearch } from '../../../../web/src/shared/ui/workspace-page'
import './library-assets.css'

function retentionText(ms: bigint) {
  const day = 86_400_000n
  const hour = 3_600_000n
  const minute = 60_000n
  if (ms % day === 0n) return t('library.days', { count: ms / day })
  if (ms % hour === 0n) return t('app.hours', { count: ms / hour })
  if (ms % minute === 0n) return t('app.minutes', { count: ms / minute })
  return t('app.seconds', { count: Number(ms) / 1000 })
}

type RecycledEntry = {
  id: string
  name: string
  kind: string
  detail: string
  deletedAt: bigint
  expiresAt?: bigint
  restore: () => Promise<unknown>
  purge?: () => Promise<unknown>
}

export function TrashPage({returnToLibrary}: {returnToLibrary: () => void}) {
  const {timezone} = usePreferences()
  const report = useErrorReporter()
  const viewport = useRef<HTMLElement>(null)
  const [retention, setRetention] = useState<bigint>()
  const [action, setAction] = useState<ConfirmActionOptions>()
  const [restoring, setRestoring] = useState('')
  const [status, setStatus] = useState<{ tag: 'library.deleted' | 'library.restored'; name: string } | {tag: 'library.emptied'}>()
  const [search, setSearch] = useState('')
  const [layout, setLayout] = useState<'list' | 'grid'>('list')
  const query = search.trim()
  const files = useCursor<RecycledEntry>(query, async (pageToken, signal) => {
    const result = await api.listTrash({pageToken, query}, {signal})
    if (!signal.aborted) setRetention(result.retentionMillis)
    return {
      items: result.items.map(item => ({
        id: item.id,
        name: nameOf(item.path),
        kind: item.libraryKind || (item.directory ? 'folder' : 'file'),
        detail: item.path + ' · ' + formatBytes(item.size),
        deletedAt: item.deletedAt,
        expiresAt: item.expiresAt,
        restore: () => api.restoreTrash({id: item.id}),
        purge: () => api.purgeTrash({id: item.id}),
      })),
      cursor: result.nextPageToken,
    }
  }, query ? 200 : 0, 'clara:library-changed')
  const entries = files.items
  const nextSource = files
  const hasError = !!files.error
  const loading = files.busy
  const canLoadMore = !!(nextSource?.cursor && !nextSource.busy && !nextSource.error && !restoring)
  const continuation = useScrollContinuation(canLoadMore, () => nextSource?.more())
  const canClear = !!(query || files.items.length)

  useLayoutEffect(() => {
    if (viewport.current) viewport.current.scrollTop = 0
  }, [query])

  async function refresh() {
    await files.refresh()
    refreshKnowledgeDirectory()
  }

  async function restore(item: RecycledEntry) {
    setRestoring(item.id)
    setStatus(undefined)
    try {
      await item.restore()
      await refresh()
      setStatus({ tag: 'library.restored', name: item.name })
    } catch (reason) {
      if (ConnectError.from(reason).code === Code.AlreadyExists) report(new DisplayError(() => t('library.restoreConflict')))
      else report(reason)
    } finally {
      setRestoring('')
    }
  }

  function purge(item: RecycledEntry) {
    if (!item.purge) return
    const remove = item.purge
    setAction({title:t('library.deleteForever'), description:t('library.deleteWarning', { name: item.name }), label:t('library.deleteForever'), danger:true, run:async () => {
      await remove()
      await refresh()
      setStatus({ tag: 'library.deleted', name: item.name })
    }})
  }

  function clear() {
    setAction({title:t('library.emptyTrash'), description:t('library.emptyWarning'),
      label:t('library.emptyTrash'), danger:true, run:async () => {
        setStatus(undefined)
        await api.clearTrash({})
        await refresh()
        setStatus({ tag: 'library.emptied' })
      }})
  }

  function renderTrash(item: RecycledEntry, preview?: ReactNode) {
    const expiry = item.expiresAt ?? (retention === undefined ? undefined : item.deletedAt + retention)
    const deletedAt = formatAccountTime(item.deletedAt, timezone, shortDateTime)
    const stamp = <time dateTime={dateTime(item.deletedAt)}
      title={expiry === undefined ? deletedAt : t('library.expires', { deleted: deletedAt, expiry: formatAccountTime(expiry, timezone, shortDateTime) })}>{t('library.deletedAt', { time: relativeAccountTime(Number(item.deletedAt)) })}</time>
    return <>
      {preview
        ? <div className="grid-trash-card" title={item.detail}>{preview}<small>{stamp}</small></div>
        : <>
          <span className="node-thumbnail"><NodeIcon kind={item.kind} /></span>
          <div className="library-managed-name">
            <span title={item.detail || undefined}>{item.name}</span>
            <small>{nodeLabels[item.kind] || t('documents.file')} · {stamp}</small>
          </div>
        </>}
      <div className={preview ? 'grid-trash-actions' : 'library-row-actions'}>
        <TooltipButton type="button" className="icon" label={t('library.restore', { name: item.name })} disabled={!!restoring} onClick={() => void restore(item)}><RotateCcw /></TooltipButton>
        {item.purge && <TooltipButton type="button" className="icon danger" label={t('library.deleteNamed', { name: item.name })} disabled={!!restoring} onClick={() => purge(item)}><TrashIcon /></TooltipButton>}
      </div>
    </>
  }

  return <section className="library-page library-managed library-trash workspace-page" aria-label={t('library.trash')} ref={viewport}>
    <WorkspaceBreadcrumbs items={[
      {id:'root', label:t('app.library'), renderLink:label => <button type="button" onClick={returnToLibrary}>{label}</button>},
      {id:'trash', label:t('library.trash')},
    ]} />
    <WorkspacePageHeader heading={<h1>{t('library.trash')}</h1>} actions={<>
      <WorkspacePageSearch aria-label={t('library.searchTrash')} value={search} disabled={!!restoring} onChange={event => setSearch(event.target.value)} />
      <button type="button" className="chip danger library-trash-clear" disabled={!canClear || !!restoring} onClick={clear}>{t('library.emptyTrash')}</button>
    </>} />
    <div className="node-controls library-trash-toolbar">
      {retention !== undefined && <p>{t('library.retention', { duration: retentionText(retention) })}</p>}
      <div className="node-view-tools">
        <div className="node-layout-switch" role="group" aria-label={t('library.view')}>
          <TooltipButton className="icon" label={t('library.grid')} aria-pressed={layout === 'grid'} onClick={() => setLayout('grid')}><Grid2X2 /></TooltipButton>
          <TooltipButton className="icon" label={t('library.list')} aria-pressed={layout === 'list'} onClick={() => setLayout('list')}><List /></TooltipButton>
        </div>
      </div>
    </div>
    {status && <p className="subtle library-managed-toolbar" role="status">{status.tag === 'library.emptied' ? t(status.tag) : t(status.tag, { name: status.name })}</p>}
    {files.error && !files.cursor && <div className="library-trash-error" role="status">{rich('library.trashFailed', { retry: <button type="button" className="chip" onClick={() => void files.refresh()}>{t('common.retry')}</button> })}</div>}
    {entries.length > 0 && (layout === 'grid'
      ? <LibraryGrid key={query} items={entries} viewport={viewport} trash render={renderTrash} />
      : <ul className="library-managed-list library-trash-entries" data-layout="list" aria-label={t('library.trashItems')}>
        {entries.map(item => <li key={item.id} className="library-managed-row" data-kind={item.kind}>
          {renderTrash(item)}
        </li>)}
      </ul>)}
    {!entries.length && loading && <div role="status" aria-label={t('library.loadingTrash')} className="library-trash-placeholder" data-layout={layout}>
      {[0, 1, 2, 3].map(row => <div key={row} aria-hidden="true"><span /><span /></div>)}
    </div>}
    {!entries.length && !loading && !hasError && <Empty icon={TrashIcon} title={query ? t('library.noTrashMatches') : t('library.trashEmpty')} />}
    {nextSource?.cursor && <div className="library-trash-continuation" ref={continuation}>
      {nextSource.error ? <div className="library-trash-error" role="status">{rich('library.trashFailed', { retry: <button type="button" className="chip" onClick={() => nextSource.more()}>{t('common.retry')}</button> })}</div> : nextSource.busy ? <p className="subtle" role="status">{t('library.loading')}</p> :
        <button type="button" className="chip" disabled={!canLoadMore} onClick={() => nextSource.more()}>{t('knowledge.loadMore')}</button>}
    </div>}
    {action && <ConfirmAction action={action} close={() => setAction(undefined)} />}
  </section>
}
