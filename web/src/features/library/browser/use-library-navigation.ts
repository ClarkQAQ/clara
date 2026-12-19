import { useEffect, useRef, useState } from 'react'
import { useErrorReporter } from '../../../shared/errors/error-provider'
import { isPackKind } from '../library-api'
import { libraryEntriesQuery, useLibraryPreferences, type LibraryCategory } from './library-filters'
import { libraryFileID } from '../library-id'
import { libraryTrail, openLibraryFile, type LibraryNode } from '../library-nodes'
import type { KnowledgeRoute } from '../../knowledge/knowledge-route'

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
  const [view, setView] = useState<'all' | 'favorites'>('all')
  const favorites = !parent && view === 'favorites'
  const { category, setCategory, sort, setSort, layout, changeLayout } = useLibraryPreferences(accountId, initialCategory)
  const [q, setQ] = useState('')
  const [owner, setOwner] = useState('')
  const [source, setSource] = useState('')
  const navigation = useRef<AbortController | undefined>(undefined)
  const originKey = accountId ? 'clara-library-wiki-origin:' + accountId : ''
  const [restoringFolder, setRestoringFolder] = useState(() => Boolean(libraryFileID(
    initialFolder || new URLSearchParams(location.search).get('folder') || (!initialCategory && originKey && sessionStorage.getItem(originKey)) || ''
  )))
  function folderURL(nodes: LibraryNode[], replace = false) {
    const url = new URL(location.href)
    const id = nodes.at(-1)?.id
    if (id) url.searchParams.set('folder', id)
    else url.searchParams.delete('folder')
    if (url.href !== location.href) history[replace ? 'replaceState' : 'pushState'](history.state, '', url.href)
  }

  function enterFolder(nodes: LibraryNode[]) {
    navigation.current?.abort()
    setRestoringFolder(false)
    setTrail(nodes)
    clearFilters()
    folderURL(nodes)
  }

  function clearFilters() {
    setQ('')
    setOwner('')
    setSource('')
  }

  function rootView(next: 'all' | 'favorites') {
    enterFolder([])
    setView(next)
  }

  function selectTab(id: LibraryCategory) {
    setView('all')
    setCategory(id)
  }

  async function restoreFolder(id: string, replace = false, known?: LibraryNode) {
    navigation.current?.abort()
    const controller = new AbortController()
    navigation.current = controller
    setRestoringFolder(Boolean(id))
    try {
      const chain = await libraryTrail(id, controller.signal, known)
      if (!chain.every((node) => node.kind === 'folder' || isPackKind(node.kind))) return
      if (!controller.signal.aborted) {
        setTrail(chain)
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
    const wikiOrigin = originKey ? sessionStorage.getItem(originKey) : ''
    if (originKey) sessionStorage.removeItem(originKey)
    const folder = libraryFileID(initialFolder || new URLSearchParams(location.search).get('folder') || (!initialCategory && wikiOrigin) || '')
    if (folder) void restoreFolder(folder, true)
    const pop = () => void restoreFolder(libraryFileID(new URLSearchParams(location.search).get('folder')) || '', true)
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

  function open(node: LibraryNode) {
    if (node.kind === 'space' || node.kind === 'page') {
      openSpace({ spaceId: node.spaceId || node.id, pageId: node.pageId })
    } else if (node.kind === 'folder' || isPackKind(node.kind)) {
      if (node.parentId === (parent?.id || 'root') || node.shareId === node.id) enterFolder([...trail, node])
      else void restoreFolder(node.id, false, node)
      clearFilters()
    } else openLibraryFile(node.id)
  }

  const query = libraryEntriesQuery({ parent, category, sort, favorites, q, owner, source })
  return {
    parent, trail, restoringFolder, rootView, enterFolder, open, query,
    q, setQ, owner, setOwner, source, setSource, favorites, category, selectTab, layout, changeLayout, sort, setSort,
  }
}
