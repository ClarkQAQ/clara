import { useCallback, useEffect, useRef, useState } from 'react'
import { errorMessage } from './errors'
import { knowledgeApi } from './knowledge-api'

export const knowledgeDirectoryChanged = 'clara:knowledge-directory'

export function refreshKnowledgeDirectory() {
  window.dispatchEvent(new Event(knowledgeDirectoryChanged))
}

type Batch<T> = {items: T[]; cursor: string}
type PageState<T> = Batch<T> & {key: string; error: string; busy: boolean}

function pending<T>(key: string): PageState<T> {
  return {key, items: [], cursor: '', error: '', busy: true}
}

export function useKnowledgeCursor<T>(key: string, load: (cursor: string, signal: AbortSignal) => Promise<Batch<T>>, delay = 0) {
  const latest = useRef({key, load})
  latest.current = {key, load}
  const active = useRef<AbortController>(null)
  const [state, setState] = useState(() => pending<T>(key))

  const request = useCallback(async (cursor = '', {keepItems = false}: {keepItems?: boolean} = {}) => {
    if (latest.current.key !== key) return
    active.current?.abort()
    const controller = new AbortController()
    active.current = controller
    setState(current => (cursor || keepItems) && current.key === key ? {...current, error: '', busy: true} : pending<T>(key))
    try {
      const result = await latest.current.load(cursor, controller.signal)
      if (controller.signal.aborted) return
      setState(current => ({key, items: cursor ? [...current.items, ...result.items] : result.items,
        cursor: result.cursor, error: '', busy: false}))
    } catch (reason) {
      if (!controller.signal.aborted) setState(current => ({...current, error: errorMessage(reason), busy: false}))
    }
  }, [key])

  useEffect(() => {
    if (!delay) {
      void request()
      return () => active.current?.abort()
    }
    const timer = window.setTimeout(request, delay)
    return () => {
      window.clearTimeout(timer)
      active.current?.abort()
    }
  }, [request, delay])

  return {...(state.key === key ? state : pending<T>(key)), refresh: request,
    more: () => { if (state.key === key && state.cursor && !state.busy) void request(state.cursor) }}
}

export function useKnowledgeSpaces(enabled = true) {
  return useKnowledgeCursor(enabled ? 'spaces' : '', async (cursor, signal) => {
    if (!enabled) return {items:[],cursor:''}
    const result = await knowledgeApi.listSpaces({cursor}, {signal})
    return {items:result.spaces, cursor:result.nextCursor}
  })
}

export function useKnowledgeSearch(query: string, spaceIds: string[]) {
  const term = query.trim()
  return useKnowledgeCursor(JSON.stringify([term,spaceIds]), async (cursor, signal) => {
    if (!term) return {items: [], cursor: ''}
    const result = await knowledgeApi.searchPages({query:term, spaceIds, cursor, limit:30}, {signal})
    return {items:result.hits, cursor:result.nextCursor}
  })
}
