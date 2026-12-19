import { appPages, canonicalPagePath, matchPageRoute } from '../../app/routing/app-routes'

type KnowledgeDirectory = 'search' | 'trash'
export type KnowledgeRoute = {spaceId?: string; pageId?: string; view?: KnowledgeDirectory}
export type NavigateKnowledge = (route: KnowledgeRoute) => void
export type LibrarySection = 'files' | 'conversations' | 'skills' | 'stickers' | 'memory' | 'shared'

const directoryPaths = {search:'search', trash:'trash'} as const
const knowledgeId = /^\w[\w.-]*$/

export function knowledgeRoute(path: string): KnowledgeRoute | undefined {
  if (canonicalPagePath(path) === appPages.spaces) return {}
  const route = matchPageRoute(path, appPages.spacePage) ?? matchPageRoute(path, appPages.space)
  const {spaceId, pageId} = route ?? {}
  if (!spaceId || !knowledgeId.test(spaceId) || (pageId && !knowledgeId.test(pageId))) return undefined
  const view = (Object.keys(directoryPaths) as KnowledgeDirectory[]).find(view => directoryPaths[view] === spaceId)
  return view && !pageId ? {view} : {spaceId, pageId}
}

export function knowledgePath({spaceId, pageId, view}: KnowledgeRoute = {}) {
  if (view) return appPages.space.replace(':spaceId', directoryPaths[view])
  if (!spaceId) return appPages.spaces
  const path = pageId ? appPages.spacePage.replace(':pageId', encodeURIComponent(pageId)) : appPages.space
  return path.replace(':spaceId', encodeURIComponent(spaceId))
}

let pendingEditor = false

export function setPendingKnowledgeEdits(pending: boolean) {
  pendingEditor = pending
}

export function confirmKnowledgeNavigation() {
  return !pendingEditor || window.confirm('此页面仍有尚未同步的编辑。要离开页面吗？')
}
