type KnowledgeDirectory = 'search' | 'trash'
export type KnowledgeRoute = {spaceId?: string; pageId?: string; view?: KnowledgeDirectory}
export type LibrarySection = 'files' | 'conversations' | 'skills' | 'stickers' | 'memory' | 'shared'

const directoryPaths = {search:'search', trash:'trash'} as const

export function knowledgeRoute(path: string): KnowledgeRoute | undefined {
  const match = /^\/spaces(?:\/(\w[\w.-]*)(?:\/pages\/(\w[\w.-]*))?)?\/?$/.exec(path)
  if (!match) return undefined
  const view = (Object.keys(directoryPaths) as KnowledgeDirectory[]).find(view => directoryPaths[view] === match[1])
  if (view && !match[2]) return {view}
  return {spaceId: match[1], pageId: match[2]}
}

export function knowledgePath({spaceId, pageId, view}: KnowledgeRoute = {}) {
  if (view) return '/spaces/' + directoryPaths[view]
  if (!spaceId) return '/spaces'
  const root = '/spaces/' + encodeURIComponent(spaceId)
  return pageId ? root + '/pages/' + encodeURIComponent(pageId) : root
}

let pendingEditor = false

export function setPendingKnowledgeEdits(pending: boolean) {
  pendingEditor = pending
}

export function confirmKnowledgeNavigation() {
  return !pendingEditor || window.confirm('此页面仍有尚未同步的编辑。要离开页面吗？')
}
