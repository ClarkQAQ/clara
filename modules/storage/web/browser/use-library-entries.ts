import { useErrorMessage } from '../../../../web/src/shared/errors/use-error-message'
import { useEffect, useEffectEvent, useRef, useState } from 'react'
import { errorReason } from '../../../../web/src/shared/errors/errors'
import { useErrorReporter } from '../../../../web/src/shared/errors/error-provider'
import { useScrollContinuation } from '../../../../web/src/shared/lib/use-scroll-continuation'
import { changeFavorite, libraryJSON, type LibraryNode } from '../library-nodes'
import { useFileDeletion } from './library-file-selection'
import { LibraryPages, type NodeList } from './library-pages'
export type { NodeList } from './library-pages'

export function selectable(node: LibraryNode) {
  return !node.hidden
}

function readPage(key: string, signal: AbortSignal, cursor = '') {
  const params = new URLSearchParams(key)
  if (cursor) params.set('cursor', cursor)
  return libraryJSON<NodeList>('entries', Object.fromEntries(params), { signal })
}

async function resumePages(key: string, signal: AbortSignal, saved?: LibraryPages) {
  const index = saved?.pages.findLastIndex(page => page.offset <= saved.position.index) ?? -1
  if (saved && index >= 0) {
    // A viewport crossing a page boundary can include edits on either side.
    let cursor = saved.pages[index].cursor
    try {
      for (let i = index; i < saved.pages.length; i++) {
        const boundary = saved.pages[i]
        if (i > index && boundary.offset >= saved.visibleEnd) break
        cursor = boundary.cursor
        const page = await readPage(key, signal, cursor)
        signal.throwIfAborted()
        saved.replaceFrom(i, page)
      }
      return saved
    } catch (reason) {
      if (!cursor || errorReason(reason) !== 'resource_invalid') throw reason
    }
  }
  const list = new LibraryPages(key)
  // Only a rejected cursor requires walking the new boundaries back to the anchor.
  if (saved) Object.assign(list.position, saved.position)
  do {
    list.append(await readPage(key, signal, list.nextCursor))
  } while (list.nextCursor && list.entries.length <= list.position.index && !list.indices.has(list.position.id))
  return list
}

export function useLibraryEntries(query: URLSearchParams, restoringFolder: boolean, favorites: boolean, grid: boolean, restored?: LibraryPages) {
  const report = useErrorReporter()
  const [state, setState] = useState<{list: LibraryPages}>()
  const resume = useRef<LibraryPages | undefined>(undefined)
  const lastRestore = useRef<LibraryPages | undefined>(undefined)
  const [issue, setIssue] = useErrorMessage()
  const [moreIssue, setMoreIssue] = useErrorMessage()
  const [revision, setRevision] = useState(0)
  const [more, setMore] = useState(false)
  const results = useRef<HTMLDivElement>(null)
  const moreButton = useRef<HTMLButtonElement>(null)
  const request = useRef<{ key: string; controller: AbortController; paging: boolean }>(undefined)
  const key = query.toString()
  const list = !restoringFolder && state?.list.key === key ? state.list : undefined
  const firstGap = !grid && list ? list.entries.findIndex(node => 'page' in node) : -1
  const missing = firstGap < 0 ? undefined : list?.entries[firstGap]
  const hasMore = !!list?.nextCursor || !!missing
  const sentinel = useScrollContinuation(hasMore && !more && !moreIssue, next)
  const selection = useFileDeletion(id => {
    const node = list?.get(id)
    if (node && selectable(node)) return {id, recursive: ['folder', 'page', 'skill'].includes(node.kind)}
  }, refresh)
  const selecting = selection.selected.length > 0
  const selectedNodes = selection.selected.map(target => list!.get(target.id)!)
  const focusID = selection.selected[0]?.id || list?.entries.find(node => 'kind' in node && selectable(node))?.id

  function refresh() {
    if (list) resume.current = list
    setRevision(n => n + 1)
  }

  useEffect(() => {
    selection.clear()
    if (results.current) results.current.scrollTop = 0
  }, [key])
  useEffect(() => {
    if (restoringFolder) return
    const controller = new AbortController()
    request.current = { key, controller, paging: false }
    const previous = restored !== lastRestore.current ? restored : resume.current
    lastRestore.current = restored
    const saved = previous?.key === key ? previous : undefined
    resume.current = saved
    if (!saved) setState(undefined)
    setIssue(undefined)
    setMoreIssue(undefined)
    setMore(false)
    async function load() {
      const { signal } = controller
      try {
        let data: LibraryPages
        if (!grid && saved) {
          data = new LibraryPages(key)
          do {
            data.append(await readPage(key, signal, data.nextCursor))
          } while (!signal.aborted && data.nextCursor && data.pages.length < saved.pages.length)
        } else data = await resumePages(key, signal, saved)
        if (signal.aborted) return
        resume.current = undefined
        selection.retain(data.indices)
        setState({list: data})
      } catch (reason) {
        if (!signal.aborted) setIssue(reason)
      }
    }
    const timer = !saved && query.has('q') ? window.setTimeout(load, 200) : undefined
    if (timer === undefined) void load()
    return () => {
      window.clearTimeout(timer)
      controller.abort()
    }
  }, [key, revision, restoringFolder, restored])
  const changed = useEffectEvent(refresh)
  useEffect(() => {
    window.addEventListener('clara:library-changed', changed)
    return () => window.removeEventListener('clara:library-changed', changed)
  }, [])

  function clearSelection() {
    selection.clear()
    selection.focusCheckbox.current?.focus({preventScroll: true})
  }

  async function restorePage(index: number, signal: AbortSignal) {
    const boundary = list?.pages[index]
    if (!list || !boundary) return
    try {
      const page = await readPage(key, signal, boundary.cursor)
      if (signal.aborted || list.pages[index] !== boundary) return
      list.replaceFrom(index, page)
      selection.retain(list.indices)
      setState({list})
    } catch (reason) {
      if (signal.aborted) return
      if (errorReason(reason) === 'resource_invalid') refresh()
      else throw reason
    }
  }

  async function next() {
    const active = request.current
    if (!list || !hasMore || !active || active.key !== key || active.controller.signal.aborted || active.paging) return
    if (moreButton.current && document.activeElement === moreButton.current) {
      results.current?.querySelector<HTMLButtonElement>(':is(.node-list, .library-grid) > li:last-child > .node-item')?.focus({preventScroll: true})
    }
    const { signal } = active.controller
    active.paging = true
    setMoreIssue(undefined)
    setMore(true)
    try {
      if (missing && 'page' in missing) {
        await restorePage(missing.page, signal)
        return
      }
      const cursor = list.nextCursor
      const page = await readPage(key, signal, cursor)
      if (!signal.aborted && list.nextCursor === cursor) {
        list.append(page)
        setState({list})
      }
    } catch (reason) {
      if (signal.aborted) return
      if (errorReason(reason) === 'resource_invalid') refresh()
      else setMoreIssue(reason)
    } finally {
      active.paging = false
      if (!signal.aborted) setMore(false)
    }
  }

  function toggleFavorite(node: LibraryNode) {
    const active = request.current
    const favorite = !node.favorite
    void changeFavorite(node).then(() => {
      if (!list || active !== request.current || active?.controller.signal.aborted) return
      if (favorites) return refresh()
      const index = list.indices.get(node.id)
      const updated = list.get(node.id)
      if (index === undefined || !updated) return
      list.entries[index] = {...updated, favorite}
      setState({list})
    }).catch(report)
  }

  return {
    key, list, hasMore, firstGap, restorePage, firstError: issue, nextError: moreIssue, more, next, refresh, revision, results, moreButton, sentinel,
    selection, selecting, selectedNodes, focusID, clearSelection, toggleFavorite,
  }
}
