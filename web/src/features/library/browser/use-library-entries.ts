import { useEffect, useRef, useState } from 'react'
import { errorMessage } from '../../../shared/errors/errors'
import { isChatReference } from '../../chat/composer/attachments/composer-library'
import { useErrorReporter } from '../../../shared/errors/error-provider'
import { useFileDeletion } from './library-file-selection'
import { changeFavorite, libraryJSON, type LibraryNode } from '../library-nodes'
import { useScrollContinuation } from '../../../shared/lib/use-scroll-continuation'

export type NodeList = { entries: LibraryNode[]; nextCursor: string }

export function selectable(node: LibraryNode) {
  return !node.hidden && (isChatReference(node) || (node.role === 'owner' && !node.scope))
}

export function useLibraryEntries(query: URLSearchParams, restoringFolder: boolean, favorites: boolean) {
  const report = useErrorReporter()
  const [loaded, setLoaded] = useState<NodeList & { key: string }>()
  const [issue, setIssue] = useState<{key: string; message: string}>()
  const [moreIssue, setMoreIssue] = useState<{key: string; message: string}>()
  const [revision, setRevision] = useState(0)
  const [more, setMore] = useState(false)
  const results = useRef<HTMLDivElement>(null)
  const moreButton = useRef<HTMLButtonElement>(null)
  const refresh = () => setRevision((n) => n + 1)
  const key = query.toString()
  const list = !restoringFolder && loaded?.key === key ? loaded : undefined
  const firstError = !restoringFolder && issue?.key === key ? issue.message : ''
  const nextError = moreIssue?.key === key ? moreIssue.message : ''
  const sentinel = useScrollContinuation(!!list?.nextCursor && !more && !nextError, next)
  const targets = (list?.entries || []).filter(selectable).map((node) => ({
    id: node.id,
    recursive: node.kind === 'folder',
  }))
  const selection = useFileDeletion(targets, refresh)
  const selecting = selection.selected.length > 0
  const selectedById = new Map(list?.entries.filter(node => selection.ids.has(node.id)).map(node => [node.id, node]))
  const selectedNodes = [...selection.ids].flatMap(id => selectedById.get(id) ?? [])
  const focusID = selection.selected[0]?.id || targets[0]?.id
  useEffect(() => selection.clear(), [key])
  const request = useRef<{ key: string; controller: AbortController; paging: boolean }>(undefined)
  useEffect(() => { if (results.current) results.current.scrollTop = 0 }, [key])
  useEffect(() => {
    if (restoringFolder) return
    const controller = new AbortController()
    request.current = { key, controller, paging: false }
    setLoaded(undefined)
    setIssue(undefined)
    setMoreIssue(undefined)
    setMore(false)
    const params = new URLSearchParams(key)
    function load() {
      void libraryJSON<NodeList>('entries', Object.fromEntries(params), { signal: controller.signal })
        .then((value) => {
          if (controller.signal.aborted) return
          selection.retain(new Set(value.entries?.filter(selectable).map(node => node.id)))
          setLoaded({ ...value, key })
        })
        .catch((reason) => {
          if (!controller.signal.aborted) setIssue({key, message: errorMessage(reason)})
        })
    }
    const timer = params.has('q') ? window.setTimeout(load, 200) : undefined
    if (timer === undefined) load()
    return () => {
      window.clearTimeout(timer)
      controller.abort()
    }
  }, [key, revision, restoringFolder])
  useEffect(() => {
    const changed = () => refresh()
    window.addEventListener('clara:library-changed', changed)
    return () => window.removeEventListener('clara:library-changed', changed)
  }, [])
  function clearSelection() {
    selection.clear()
    selection.focusCheckbox.current?.focus({preventScroll: true})
  }

  async function next() {
    const active = request.current
    if (!list?.nextCursor || !active || active.key !== key || active.controller.signal.aborted || active.paging) return
    if (moreButton.current && document.activeElement === moreButton.current) {
      results.current?.querySelector<HTMLButtonElement>('.node-list > li:last-child > .node-item')?.focus({preventScroll: true})
    }
    const { signal } = active.controller
    active.paging = true
    setMoreIssue(undefined)
    setMore(true)
    try {
      const page = await libraryJSON<NodeList>(
        'entries',
        { ...Object.fromEntries(query), cursor: list.nextCursor },
        { signal }
      )
      if (!signal.aborted) setLoaded((current) => {
        if (current?.key !== key) return current
        const ids = new Set(current.entries.map(entry => entry.id))
        return { key, entries: [...current.entries, ...page.entries.filter(entry => !ids.has(entry.id))],
          nextCursor: list.nextCursor === page.nextCursor ? '' : page.nextCursor }
      })
    } catch (reason) {
      if (!signal.aborted) setMoreIssue({key, message: errorMessage(reason)})
    } finally {
      active.paging = false
      if (!signal.aborted) setMore(false)
    }
  }

  function toggleFavorite(node: LibraryNode) {
    void changeFavorite(node).then(() => {
      if (favorites) refresh()
      else setLoaded((current) => current?.key === key ? {
        ...current,
        entries: current.entries.map((entry) => entry.id === node.id ? { ...entry, favorite: !node.favorite } : entry),
      } : current)
    }).catch(report)
  }

  return {
    key, list, firstError, nextError, more, next, refresh, revision, results, moreButton, sentinel,
    selection, selecting, selectedNodes, focusID, clearSelection, toggleFavorite,
  }
}
