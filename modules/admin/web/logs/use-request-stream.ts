import { watchPage } from '../../../../web/src/shared/api/page-events'
import { t } from '../../../../web/src/shared/i18n'
import { Code, ConnectError } from '@connectrpc/connect'
import { useEffect, useRef, useState } from 'react'
import type { ListRequestLogsResponse, RequestLog } from '../../../../web/src/rpc/cloud/v1/observability_pb'

export const streamLabels = {
  get connecting() { return t('admin.logs.connecting') },
  get live() { return t('admin.logs.live') },
  get reconnecting() { return t('admin.logs.reconnecting') },
  get denied() { return t('admin.logs.denied') },
} as const

export function useRequestStream(
  data: ListRequestLogsResponse | undefined,
  refresh: (quiet?: boolean) => Promise<void>
) {
  const [selection, setDetail] = useState<RequestLog>()
  const [speeds, setSpeeds] = useState(new Map<bigint, number>())
  const [now, setNow] = useState(Date.now)
  const running = !!data?.running.length
  useEffect(() => {
    if (!running) return
    setNow(Date.now())
    const timer = window.setInterval(() => setNow(Date.now()), 1000)
    return () => window.clearInterval(timer)
  }, [running])
  const [streamState, setStreamState] = useState<keyof typeof streamLabels>('connecting')
  const snapshot = useRef(data)
  snapshot.current = data
  const ready = data !== undefined
  useEffect(() => {
    if (!ready) return
    const controller = new AbortController()
    let cursor = snapshot.current?.cursor ?? 0n
    let refreshTimer: number | undefined
    let retryTimer: number | undefined
    let retryDelay = 500
    const scheduleRefresh = () => {
      if (refreshTimer !== undefined) return
      refreshTimer = window.setTimeout(() => {
        refreshTimer = undefined
        void refresh(true)
      }, 400)
    }
    async function watch() {
      while (!controller.signal.aborted) {
        try {
          for await (const event of watchPage('logs', { after: cursor }, controller.signal)) {
            setStreamState('live')
            retryDelay = 500
            cursor = event.cursor
            if (event.reset) {
              await refresh()
              if (snapshot.current && snapshot.current.cursor > cursor) cursor = snapshot.current.cursor
              break
            }
            if (event.entry) {
              const updated = event.entry
              setDetail((previous) => (previous?.sequence === updated.sequence ? updated : previous))
              scheduleRefresh()
            }
            if (event.speedSample) setSpeeds(new Map(event.speeds.map((speed) => [speed.sequence, speed.cps])))
          }
        } catch (reason) {
          if (controller.signal.aborted) break
          setSpeeds(new Map())
          const code = ConnectError.from(reason).code
          if (code === Code.Unauthenticated || code === Code.PermissionDenied) {
            setStreamState('denied')
            break
          }
        }
        if (controller.signal.aborted) break
        setSpeeds(new Map())
        setStreamState('reconnecting')
        await new Promise<void>((resolve) => {
          retryTimer = window.setTimeout(resolve, retryDelay)
        })
        retryDelay = Math.min(retryDelay * 2, 8000)
      }
    }
    void watch()
    return () => {
      controller.abort()
      window.clearTimeout(refreshTimer)
      window.clearTimeout(retryTimer)
    }
  }, [ready, refresh])

  const detail =
    selection &&
    (selection.finishedAt
      ? selection
      : (data?.running.find((item) => item.sequence === selection.sequence) ??
        data?.entries.find((item) => item.sequence === selection.sequence) ??
        selection))
  return { now, speeds, detail, setDetail, streamState }
}
