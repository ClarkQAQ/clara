import { t } from '../../../../web/src/shared/i18n'
import { useEffect, useEffectEvent, useLayoutEffect, useRef, useState, type ReactNode, type RefObject } from 'react'
import { useThumbnails } from './library-thumbnail'
import { GridPreview, useGridPreviews, type GridFile } from './grid-preview'
import type { GridPosition, LibraryPages, UnloadedEntry } from './library-pages'
import './library-grid.css'

function geometry(width: number) {
  const compact = width < 600
  const columns = compact ? (width < 300 ? 1 : 2) : Math.max(3, Math.round((width + 24) / 274))
  const gap = compact ? 12 : 24
  const cell = (width - gap * (columns - 1)) / columns
  const row = cell * 5 / 7 + (compact ? 54 : 72)
  return {columns, gap, cell, row, width}
}

export function LibraryGrid<T extends GridFile>({items, viewport, pages, restorePage, trash = false, menuId, selected, render}: {
  items: (T | UnloadedEntry)[]
  viewport: RefObject<HTMLElement | null>
  pages?: LibraryPages
  restorePage?: (index: number, signal: AbortSignal) => Promise<void>
  trash?: boolean
  menuId?: string
  selected?: ReadonlySet<string>
  render: (item: T, preview: ReactNode) => ReactNode
}) {
  const grid = useRef<HTMLUListElement>(null)
  const images = useThumbnails()
  const [focus, setFocus] = useState('')
  const [failed, setFailed] = useState<number>()
  const [retry, setRetry] = useState(0)
  const [view, setView] = useState({ ...geometry(0), start: 0, end: 0 })
  const saved = useRef<GridPosition>({id:'', index:0, offset:0})
  const anchor = pages?.position ?? saved.current

  useLayoutEffect(() => {
    const host = viewport.current
    const list = grid.current
    if (!host || !list) return
    let layout = geometry(0)
    let origin = 0
    let start = -1
    let end = -1

    function scroll() {
      if (!host || !layout.width) return
      const {columns, row} = layout
      const top = host.scrollTop - origin
      const first = Math.max(0, Math.floor(top / row))
      const index = Math.min(first * columns, items.length - 1)
      if (items[index]) {
        anchor.index = index
        anchor.id = items[index].id
        anchor.offset = top - first * row
      }
      const from = Math.max(0, first - 1) * columns
      const visibleEnd = Math.ceil((top + host.clientHeight) / row) * columns
      if (pages) pages.visibleEnd = Math.min(items.length, visibleEnd)
      const to = Math.min(items.length, visibleEnd + columns)
      if (from === start && to === end) return
      start = from
      end = to
      setView({...layout, start, end})
    }

    function measure() {
      if (!host || !list || !list.clientWidth) return
      const width = list.clientWidth
      const changed = layout.width !== width
      layout = geometry(width)
      const {columns, row} = layout
      origin = list.getBoundingClientRect().top - host.getBoundingClientRect().top + host.scrollTop
      list.style.height = Math.ceil(items.length / columns) * row + 'px'
      if (changed && anchor.id) {
        let index = anchor.index
        if (items[index]?.id !== anchor.id) {
          const found = pages?.indices.get(anchor.id) ?? items.findIndex(item => item.id === anchor.id)
          index = found < 0 ? Math.min(index, items.length - 1) : found
        }
        host.scrollTop = Math.max(0, origin + Math.floor(index / columns) * row + Math.min(anchor.offset, row - 1))
      }
      start = -1
      scroll()
    }

    measure()
    const observer = new ResizeObserver(measure)
    observer.observe(host)
    observer.observe(list)
    host.addEventListener('scroll', scroll, {passive:true})
    return () => {
      observer.disconnect()
      host.removeEventListener('scroll', scroll)
    }
  }, [viewport, items, anchor, items.length, pages])

  const {columns, gap, cell, row, start, end} = view
  const visible = items.slice(start, end)
  const previews = useGridPreviews(visible.filter((item): item is T => 'kind' in item), trash)
  const missing = visible.find((item, i) => start + i >= anchor.index && 'page' in item)
    ?? visible.find(item => 'page' in item)
  const page = missing && 'page' in missing ? missing.page : undefined
  const load = useEffectEvent((index: number, signal: AbortSignal) => restorePage?.(index, signal))
  useEffect(() => {
    if (page === undefined) return
    const controller = new AbortController()
    void load(page, controller.signal)?.catch(() => {
      if (!controller.signal.aborted) setFailed(page)
    })
    return () => controller.abort()
  }, [page, retry])
  useEffect(() => {
    if (!pages || end <= start) return
    const pinned = new Set(selected)
    if (menuId) pinned.add(menuId)
    if (focus) pinned.add(focus)
    pages.trim(start, end, pinned)
  }, [pages, items.length, start, end, menuId, focus, selected, page])

  const indices = visible.map((_, i) => start + i)
  for (const id of new Set([menuId, focus])) {
    if (!id || visible.some(file => file.id === id)) continue
    const i = pages?.indices.get(id) ?? items.findIndex(file => file.id === id)
    if (i >= 0) indices.push(i)
  }
  function retryPage() {
    grid.current?.focus({preventScroll: true})
    setFailed(undefined)
    setRetry(n => n + 1)
  }

  return <ul className="library-grid" tabIndex={-1} data-selecting={!!selected?.size || undefined}
    aria-label={trash ? t('library.trashItems') : t('library.assets')} ref={grid}>
    {indices.sort((a, b) => a - b).map(index => {
      const file = items[index]
      if (!file) return null
      return <li key={file.id} data-selected={selected?.has(file.id) || undefined}
        onFocusCapture={() => setFocus(file.id)} onBlurCapture={() => setFocus('')}
        style={{width: cell, insetInlineStart: (index % columns) * (cell + gap), top: Math.floor(index / columns) * row}}>
        {'kind' in file
          ? render(file, <GridPreview file={file} images={images} preview={previews[file.id]} trashId={trash ? file.id : ''} />)
          : <span className="grid-surface" aria-busy={failed !== file.page} />}
      </li>
    })}
    {missing && failed === page && <li className="grid-retry">
      <button type="button" className="chip" onClick={retryPage}>{t('common.retry')}</button>
    </li>}
  </ul>
}
