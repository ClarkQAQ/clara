import { usePageChange, type Topic } from '../../api/page-events'
import { t } from '../../i18n'
import { useEffect, useRef, useState } from 'react'
import { useScrollContinuation } from '../../lib/use-scroll-continuation'

type Cursor = string | bigint
type MergeMode = 'append' | 'refresh'

type ListOptions<T, C extends Cursor> = {
  key: string
  first: C
  changes?: Topic | Topic[]
  load: (cursor: C, signal: AbortSignal, current?: NoInfer<T>) => Promise<T>
  next: (page: T) => C
  merge: (current: T, page: T, mode: MergeMode) => T
}

export function mergeListRows<T>(current: T[], page: T[], mode: MergeMode, keyOf: (row: T) => Cursor) {
  const [first, rest] = mode === 'append' ? [current, page] : [page, current]
  const known = new Set(first.map(keyOf))
  return [...first, ...rest.filter(row => !known.has(keyOf(row)))]
}

type ListState<T, C extends Cursor> = {
  key: string
  data?: T
  cursor?: C
  busy: boolean
  failed: boolean
  loadingMore: boolean
  moreFailed: boolean
}

function initialList<T, C extends Cursor>(key: string): ListState<T, C> {
  return {key, busy: true, failed: false, loadingMore: false, moreFailed: false}
}

export function createPagedList<T, C extends Cursor>(read: () => ListOptions<T, C>, publish: (state: ListState<T, C>) => void) {
  let state = initialList<T, C>(read().key)
  let loadedPages = 1
  let controller = new AbortController()
  let active: Promise<void> | undefined
  let queuedRefresh: Promise<void> | undefined

  function update(patch: Partial<ListState<T, C>>) {
    state = {...state, ...patch}
    publish(state)
  }

  function cancel() {
    controller.abort()
    controller = new AbortController()
    active = queuedRefresh = undefined
  }

  // Each read uses the cursor and rows produced by the preceding read.
  function enqueue(load: (signal: AbortSignal) => Promise<void>) {
    const {signal} = controller
    const run = () => signal.aborted ? undefined : load(signal)
    const task = active ? active.then(run) : load(signal)
    active = task
    void task.then(() => {
      if (active === task) active = undefined
    })
    return task
  }

  function refresh(quiet = false): Promise<void> {
    const options = read()
    if (!quiet || state.key !== options.key) {
      cancel()
      loadedPages = 1
      state = initialList<T, C>(options.key)
      publish(state)
    }
    if (queuedRefresh) return queuedRefresh
    const queued = !!active
    const task = enqueue(async signal => {
      queuedRefresh = undefined
      const current = quiet ? state.data : undefined
      try {
        let page: T = await options.load(options.first, signal, current)
        // Rebuild visible pages so deletions and rows leaving a filter disappear.
        if (options.changes) {
          let depth = 1
          while (!signal.aborted && depth < loadedPages) {
            const cursor = options.next(page)
            if (!cursor) break
            const batch = await options.load(cursor, signal)
            page = options.merge(page, batch, 'append')
            depth++
            if (options.next(batch) === cursor) break
          }
          if (!signal.aborted) loadedPages = depth
        }
        if (signal.aborted || options.key !== read().key) return
        const data = current === undefined || options.changes ? page : options.merge(current, page, 'refresh')
        update({data, cursor: options.next(data), busy: false, failed: false})
      } catch {
        if (!signal.aborted) update({busy: false, failed: true})
      }
    })
    if (queued) queuedRefresh = task
    return task
  }

  function more(): Promise<void> {
    const options = read()
    if (!state.cursor || state.loadingMore || state.busy || state.key !== options.key) return Promise.resolve()
    update({loadingMore: true, moreFailed: false})
    return enqueue(async signal => {
      const {cursor, data} = state
      if (!cursor || data === undefined) {
        update({loadingMore: false})
        return
      }
      try {
        const page = await options.load(cursor, signal)
        if (signal.aborted || options.key !== read().key) return
        loadedPages++
        const next = options.next(page)
        update({data: options.merge(data, page, 'append'), cursor: next === cursor ? undefined : next, loadingMore: false})
      } catch {
        if (!signal.aborted) update({loadingMore: false, moreFailed: true})
      }
    })
  }

  return {refresh, more, cancel}
}

type CursorValue<C extends Cursor> = C extends string ? string : bigint

export function usePagedList<T, C extends Cursor>(options: ListOptions<T, CursorValue<C>> & {first: C}) {
  const latest = useRef(options)
  latest.current = options
  const [snapshot, setSnapshot] = useState(() => initialList<T, CursorValue<C>>(options.key))
  const [list] = useState(() => createPagedList(() => latest.current, setSnapshot))
  useEffect(() => {
    void list.refresh()
    return list.cancel
  }, [list, options.key])
  usePageChange(options.changes ?? [], () => void list.refresh(true), !!options.changes)
  const {data, cursor, busy, failed, loadingMore, moreFailed} = snapshot.key === options.key ? snapshot : initialList<T, CursorValue<C>>(options.key)
  return {data, busy, cursor, loadingMore, hasMore: !!cursor, refresh: list.refresh, more: list.more,
    error: failed ? t('common.loadFailed') : '', moreError: moreFailed ? t('shared.loadMoreError') : ''}
}

function LoadingRows({columns, more}: {columns?: number; more?: boolean}) {
  return <div className="list-skeleton" role="status" aria-label={more ? t('shared.loadingMore') : t('shared.loadingList')}>
    {Array.from({length: more ? 2 : 5}, (_, row) => <div key={row} aria-hidden="true">
      {Array.from({length: columns ?? 2}, (_, cell) => <i key={cell} />)}
    </div>)}
  </div>
}

function ListError({error, retry}: {error: string; retry: () => void}) {
  return <div role="status" className="panel-error">
    <span>{error}</span><button type="button" className="chip" onClick={() => retry()}>{t('common.retry')}</button>
  </div>
}

export function ListStatus({busy, error, refresh, columns, data}: {
  busy: boolean; error: string; refresh: (quiet?: boolean) => void; columns?: number; data?: unknown
}) {
  if (error) return <ListError error={error} retry={() => refresh(data !== undefined)} />
  return busy ? <LoadingRows columns={columns} /> : null
}

export function ListContinuation({hasMore, cursor, loadingMore, moreError, more, columns}: {
  hasMore: boolean; cursor?: Cursor; loadingMore: boolean; moreError: string; more: () => void; columns?: number
}) {
  const sentinel = useScrollContinuation(hasMore && !loadingMore && !moreError, more)
  if (!hasMore) return null
  if (moreError) return <ListError error={moreError} retry={more} />
  if (loadingMore) return <LoadingRows more columns={columns} />
  if (typeof IntersectionObserver === 'undefined') return <button type="button" className="chip" onClick={more}>{t('knowledge.loadMore')}</button>
  return <div key={String(cursor)} className="list-sentinel" ref={sentinel} aria-hidden="true" />
}
