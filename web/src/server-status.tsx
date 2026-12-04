import { CloudOff, WifiOff } from 'lucide-react'
import { createContext, useCallback, useContext, useEffect, useRef, useState, type ReactNode } from 'react'
import './server-status.css'

type Reachability = 'checking' | 'reachable' | 'offline' | 'unreachable'
type ServerStatus = {
  status: Reachability
  checking: boolean
  retry: () => void
}

const ServerStatusContext = createContext<ServerStatus | null>(null)
const probeTimeout = 5000
const retryInterval = 5000
const healthyInterval = 30000

export async function probeServer(signal: AbortSignal, request = fetch, credentials: RequestCredentials = 'omit') {
  const response = await request('/api/health', {cache:'no-store', credentials, redirect:'error', signal})
  return response.status === 204 && response.headers.get('X-Clara-Status') === 'ok'
}

export function ServerStatusProvider({children, credentials = 'omit'}: {children: ReactNode; credentials?: RequestCredentials}) {
  const [status, setStatus] = useState<Reachability>(() => navigator.onLine ? 'checking' : 'offline')
  const [checking, setChecking] = useState(false)
  const runProbe = useRef<() => void>(() => {})
  const retry = useCallback(() => runProbe.current(), [])

  useEffect(() => {
    let timer: number | undefined
    let active: AbortController | undefined

    function stop() {
      window.clearTimeout(timer)
      active?.abort()
      active = undefined
    }

    function offline() {
      stop()
      setChecking(false)
      setStatus('offline')
    }

    async function check() {
      if (!navigator.onLine) {
        offline()
        return
      }
      if (active || document.hidden) return
      window.clearTimeout(timer)

      const controller = new AbortController()
      active = controller
      setChecking(true)
      setStatus(current => current === 'offline' ? 'checking' : current)
      const timeout = window.setTimeout(() => controller.abort(), probeTimeout)
      let reachable = false
      try {
        reachable = await probeServer(controller.signal, fetch, credentials)
      } catch {
        // A network failure or timeout marks the server as unreachable.
      } finally {
        window.clearTimeout(timeout)
      }
      if (active !== controller) return
      active = undefined
      if (!navigator.onLine) {
        offline()
        return
      }
      setChecking(false)
      setStatus(reachable ? 'reachable' : 'unreachable')
      timer = window.setTimeout(refresh, reachable ? healthyInterval : retryInterval)
    }

    function refresh() {
      void check()
    }

    function visibilityChanged() {
      if (document.hidden) {
        stop()
        setChecking(false)
      } else {
        refresh()
      }
    }

    runProbe.current = refresh
    window.addEventListener('offline', offline)
    window.addEventListener('online', refresh)
    window.addEventListener('focus', refresh)
    document.addEventListener('visibilitychange', visibilityChanged)
    refresh()
    return () => {
      stop()
      window.removeEventListener('offline', offline)
      window.removeEventListener('online', refresh)
      window.removeEventListener('focus', refresh)
      document.removeEventListener('visibilitychange', visibilityChanged)
    }
  }, [credentials])

  return <ServerStatusContext value={{status, checking, retry}}>{children}</ServerStatusContext>
}

export function useServerStatus() {
  const state = useContext(ServerStatusContext)
  if (!state) throw new Error('ServerStatusProvider is missing')
  return state
}

export function ServerStatusNotice({action}: {action?: ReactNode}) {
  const {status, checking, retry} = useServerStatus()
  const offline = status === 'offline'
  const unreachable = status === 'unreachable'

  return <div className="server-status" data-empty={!offline && !unreachable || undefined}>
    <span role="status" aria-atomic="true">
      {offline ? <><WifiOff aria-hidden="true" />网络已断开</> :
        unreachable ? <><CloudOff aria-hidden="true" />服务器暂不可达</> : null}
    </span>
    {(unreachable || offline && action) && <div className="server-status-actions">
      {unreachable && <button type="button" className="chip" onClick={retry} disabled={checking}>
        {checking ? '正在连接…' : '重试连接'}
      </button>}
      {action}
    </div>}
  </div>
}
