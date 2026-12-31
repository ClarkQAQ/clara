import { useCallback, useEffect, useRef, useState } from 'react'
import { errorMessage } from '../errors/errors'

type Batch<T> = {items: T[]; cursor: string}
type PageState<T> = Batch<T> & {key: string; failure?: unknown; busy: boolean}

function pending<T>(key: string): PageState<T> {
  return {key, items: [], cursor: '', failure: undefined, busy: true}
}

export function useCursor<T>(key: string, load: (cursor: string, signal: AbortSignal) => Promise<Batch<T>>, delay = 0, changeEvent?: string) {
  const latest = useRef({key, load})
  latest.current = {key, load}
  const depth = useRef(1)
  const active = useRef<AbortController>(null)
  const [state, setState] = useState(() => pending<T>(key))

  const request = useCallback(async (cursor = '', {keepItems = false}: {keepItems?: boolean} = {}) => {
    if (latest.current.key !== key) return
    active.current?.abort()
    const controller = new AbortController()
    active.current = controller
    setState(current => (cursor || keepItems) && current.key === key ? {...current, failure: undefined, busy: true} : pending<T>(key))
    try {
      const result = await latest.current.load(cursor, controller.signal)
      let pages = cursor ? depth.current + 1 : 1
      while (keepItems && pages < depth.current && result.cursor && !controller.signal.aborted) {
        const next = await latest.current.load(result.cursor, controller.signal)
        result.items.push(...next.items)
        pages++
        if (next.cursor === result.cursor) break
        result.cursor = next.cursor
      }
      if (controller.signal.aborted) return
      depth.current = pages
      setState(current => ({key, items: cursor ? [...current.items, ...result.items] : result.items,
        cursor: result.cursor, failure: undefined, busy: false}))
    } catch (reason) {
      if (!controller.signal.aborted) setState(current => ({...current, failure: reason, busy: false}))
    }
  }, [key])

  useEffect(() => {
    depth.current = 1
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

  useEffect(() => {
    if (!changeEvent) return
    const reload = () => void request('', {keepItems: true})
    window.addEventListener(changeEvent, reload)
    return () => window.removeEventListener(changeEvent, reload)
  }, [request, changeEvent])

  const {failure, ...page} = state.key === key ? state : pending<T>(key)
  return {...page, error: failure ? errorMessage(failure) : '', refresh: request,
    more: () => { if (state.key === key && state.cursor && !state.busy) void request(state.cursor) }}
}
