export type KnowledgeRoute = {spaceId?: string; pageId?: string}

export function knowledgeRoute(path: string): KnowledgeRoute | undefined {
  const match = /^\/spaces(?:\/(\w[\w.-]*)(?:\/pages\/(\w[\w.-]*))?)?\/?$/.exec(path)
  if (!match) return undefined
  return {spaceId: match[1], pageId: match[2]}
}

export function knowledgePath({spaceId, pageId}: KnowledgeRoute = {}) {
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
