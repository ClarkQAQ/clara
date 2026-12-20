import { appPages, canonicalPagePath, matchPageRoute } from '../../app/routing/app-routes'

type KnowledgeDirectory = 'search' | 'trash'
export type KnowledgeRoute = {pageId?: string; view?: KnowledgeDirectory}
export type NavigateKnowledge = (route: KnowledgeRoute) => void
export type LibrarySection = 'files' | 'conversations' | 'skills' | 'memory' | 'shared'

export function knowledgeRoute(path: string): KnowledgeRoute | undefined {
  const key = canonicalPagePath(path)
  if (key === appPages.spaces) return {}
  if (key === appPages.spaceSearch) return {view: 'search'}
  if (key === appPages.spaceTrash) return {view: 'trash'}
  const pageId = matchPageRoute(path, appPages.spacePage)?.pageId
  if (pageId && /^\w[\w.-]*$/.test(pageId)) return {pageId}
}

export function knowledgePath({pageId, view}: KnowledgeRoute = {}) {
  if (view === 'trash') return appPages.spaceTrash
  if (view === 'search') return appPages.spaceSearch
  return pageId ? appPages.spacePage.replace(':pageId', encodeURIComponent(pageId)) : appPages.spaces
}

let pendingEditor = false

export function setPendingKnowledgeEdits(pending: boolean) {
  pendingEditor = pending
}

export function confirmKnowledgeNavigation() {
  return !pendingEditor || window.confirm('此页面仍有尚未同步的编辑。要离开页面吗？')
}
