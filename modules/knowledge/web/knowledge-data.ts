import { useCursor } from '../../../web/src/shared/lib/use-cursor'
import { knowledgeApi } from './knowledge-api'

export const knowledgeDirectoryChanged = 'clara:knowledge-directory'

export function refreshKnowledgeDirectory() {
  window.dispatchEvent(new Event(knowledgeDirectoryChanged))
}

export function useKnowledgeSearch(query: string) {
  const term = query.trim()
  return useCursor(JSON.stringify([term]), async (cursor, signal) => {
    if (!term) return {items: [], cursor: ''}
    const result = await knowledgeApi.searchPages({query:term, cursor, limit:30}, {signal})
    return {items:result.hits, cursor:result.nextCursor}
  }, 0, term ? knowledgeDirectoryChanged : undefined)
}
