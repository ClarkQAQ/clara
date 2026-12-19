import { useCursor } from '../../shared/lib/use-cursor'
import { knowledgeApi } from './knowledge-api'

export const knowledgeDirectoryChanged = 'clara:knowledge-directory'

export function refreshKnowledgeDirectory() {
  window.dispatchEvent(new Event(knowledgeDirectoryChanged))
}

export function useKnowledgeSpaces(enabled = true) {
  return useCursor(enabled ? 'spaces' : '', async (cursor, signal) => {
    if (!enabled) return {items:[],cursor:''}
    const result = await knowledgeApi.listSpaces({cursor}, {signal})
    return {items:result.spaces, cursor:result.nextCursor}
  })
}

export function useKnowledgeSearch(query: string, spaceIds: string[]) {
  const term = query.trim()
  return useCursor(JSON.stringify([term,spaceIds]), async (cursor, signal) => {
    if (!term) return {items: [], cursor: ''}
    const result = await knowledgeApi.searchPages({query:term, spaceIds, cursor, limit:30}, {signal})
    return {items:result.hits, cursor:result.nextCursor}
  })
}
