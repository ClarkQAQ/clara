import { useEffect, useRef } from 'react'
import { Code, ConnectError } from '@connectrpc/connect'
import { useServerStatus } from '../../../web/src/shared/api/server-status'

export function isConnectionFailure(reason: unknown) {
  const {code, cause} = ConnectError.from(reason)
  return code === Code.Unavailable || code === Code.DeadlineExceeded || cause instanceof TypeError
}

export function useRetryOnReconnect(enabled: boolean, retry: () => void) {
  const {status} = useServerStatus()
  const sawDisconnect = useRef(false)
  useEffect(() => {
    if (status === 'offline' || status === 'unreachable') sawDisconnect.current = true
    if (status === 'reachable' && enabled && sawDisconnect.current) {
      sawDisconnect.current = false
      retry()
    }
  }, [status, enabled, retry])
}
