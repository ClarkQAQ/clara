import { LibraryHistory, LibraryPages } from './library-pages'
import { useLibraryEntries } from './use-library-entries'
import { useContext, useEffect, useEffectEvent, useRef, useState } from 'react'
import { useErrorReporter } from '../../../../web/src/shared/errors/error-provider'
import { libraryEntriesQuery, useLibraryPreferences, type LibraryCategory } from './library-filters'
import { libraryFileID } from '../library-id'
import { useStorageWatch } from '@clara/sharing/web/storage-sharing-data'
import { libraryTrail, notifyLibraryChanged, openLibraryFile, type LibraryNode } from '../library-nodes'
import type { KnowledgeRoute } from '@clara/knowledge/web/knowledge-route'

export function useLibraryNavigation({
  accountId, initialCategory, initialFolder, navigate,
}: {
  accountId?: string
  initialCategory?: LibraryCategory
  initialFolder: string
  navigate: (route: KnowledgeRoute) => void
}) {
  const report = useErrorReporter()
  const [trail, setTrail] = useState<LibraryNode[]>([])
  const parent = trail.at(-1)
  useStorageWatch(parent?.shareId, notifyLibraryChanged, !!parent?.shareId)
  const [view, setView] = useState<'all' | 'favorites'>('all')
  const favorites = !parent && view === 'favorites'
  const { category, setCategory, sort, setSort, layout, changeLayout } = useLibraryPreferences(accountId, initialCategory)
  const [q, setQ] = useState('')
  const [owner, setOwner] = useState('')
  const [source, setSource] = useState('')
  const snapshots = useContext(LibraryHistory)
  const [restored, setRestored] = useState<LibraryPages>()
  const navigation = useRef<AbortController | undefined>(undefined)
  const originKey = accountId ? 'clara-library-wiki-origin:' + accountId : ''
  const [restoringFolder, setRestoringFolder] = useState(() => Boolean(libraryFileID(
    new URLSearchParams(location.search).get('folder') || initialFolder || (!initialCategory && originKey && sessionStorage.getItem(originKey)) || ''
  )))
  const query = libraryEntriesQuery({ parent, category, sort, favorites, q, owner, source })
  const entries = useLibraryEntries(query, restoringFolder, favorites, layout === 'grid', restored)
  const locationKey = (id = '') => initialFolder + '/' + id

  function returnTo(id = '') {
    const saved = snapshots?.get(locationKey(id))
    setRestored(saved)
    if (!saved) return
    snapshots?.delete(locationKey(id))
    const filters = new URLSearchParams(saved.key)
    setQ(filters.get('q') || '')
    setOwner(filters.get('owner') || '')
    setSource(filters.get('source') || '')
    setView(filters.has('view') ? 'favorites' : 'all')
    setSort(filters.get('sort') === 'natural' ? 'natural' : 'modified')
    if (filters.has('category')) setCategory(filters.get('category') as LibraryCategory)
  }

  function folderURL(nodes: LibraryNode[], replace = false) {
    const url = new URL(location.href)
    const id = nodes.at(-1)?.id
    if (id) url.searchParams.set('folder', id)
    else url.searchParams.delete('folder')
    if (url.href !== location.href) history[replace ? 'replaceState' : 'pushState'](history.state, '', url.href)
  }

  function enterFolder(nodes: LibraryNode[], restore = true) {
    navigation.current?.abort()
    setRestoringFolder(false)
    setTrail(nodes)
    clearFilters()
    if (restore && nodes.length < trail.length) returnTo(nodes.at(-1)?.id)
    folderURL(nodes)
  }

  function clearFilters() {
    setRestored(undefined)
    setQ('')
    setOwner('')
    setSource('')
  }

  function rootView(next: 'all' | 'favorites') {
    setView(next)
    enterFolder([], next === 'all')
  }

  function selectTab(id: LibraryCategory) {
    setView('all')
    setCategory(id)
  }

  async function restoreFolder(id: string, replace = false, known?: LibraryNode) {
    navigation.current?.abort()
    const controller = new AbortController()
    navigation.current = controller
    clearFilters()
    setRestoringFolder(Boolean(id))
    try {
      const chain = await libraryTrail(id, controller.signal, known)
      if (!chain.every((node) => node.kind === 'folder')) return
      if (!controller.signal.aborted) {
        setTrail(chain)
        if (replace) returnTo(id)
        folderURL(chain, replace)
      }
    } catch (e) {
      if (!controller.signal.aborted) {
        setTrail([])
        folderURL([], true)
        report(e)
      }
    } finally {
      if (!controller.signal.aborted) setRestoringFolder(false)
    }
  }
  useEffect(() => {
    if (!parent || !entries.revision || restoringFolder) return
    const controller = new AbortController()
    void libraryTrail(parent.id, controller.signal).then(chain => {
      if (!controller.signal.aborted) setTrail(chain)
    }, reason => {
      if (controller.signal.aborted) return
      if (reason?.status === 403 || reason?.status === 404) enterFolder([], false)
      else report(reason)
    })
    return () => controller.abort()
  }, [parent?.id, entries.revision, restoringFolder])
  const pop = useEffectEvent(() => {
    const id = libraryFileID(new URLSearchParams(location.search).get('folder')) || initialFolder
    if (id === (parent?.id ?? '')) return
    remember()
    if (id && category === 'folders') setCategory('all')
    void restoreFolder(id, true)
  })
  useEffect(() => {
    const wikiOrigin = originKey ? sessionStorage.getItem(originKey) : ''
    if (originKey) sessionStorage.removeItem(originKey)
    const folder = libraryFileID(new URLSearchParams(location.search).get('folder') || initialFolder || (!initialCategory && wikiOrigin) || '')
    if (folder) void restoreFolder(folder, true)
    else returnTo()
    window.addEventListener('popstate', pop)
    return () => {
      window.removeEventListener('popstate', pop)
      navigation.current?.abort()
    }
  }, [initialFolder, initialCategory, originKey])
  function openSpace(route: KnowledgeRoute) {
    if (originKey && parent) sessionStorage.setItem(originKey, parent.id)
    navigate(route)
  }

  function remember() {
    if (!entries.list) return
    if (layout === 'grid') snapshots?.set(locationKey(parent?.id), entries.list)
    else if (category === 'folders') snapshots?.set(locationKey(parent?.id), new LibraryPages(entries.key))
  }

  function open(node: LibraryNode) {
    if (node.kind === 'folder' || node.kind === 'page') remember()
    if (node.kind === 'page') {
      openSpace({ pageId: node.id })
    } else if (node.kind === 'folder') {
      if (category === 'folders') setCategory('all')
      if (node.parentId === (parent?.id || 'root') || node.shareId === node.id) enterFolder([...trail, node])
      else void restoreFolder(node.id, false, node)
    } else openLibraryFile(node.id)
  }

  return {
    entries,
    parent, trail, restoringFolder, rootView, enterFolder, open, query,
    q, setQ, owner, setOwner, source, setSource, favorites, category, selectTab, layout, changeLayout, sort, setSort,
  }
}
