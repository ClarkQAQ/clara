import { createContext, useContext, useLayoutEffect } from 'react'
import { type PwaUpdateGuard } from './pwa-update'
import { type PwaUnregisterStatus } from './pwa-unregister'

export type CheckStatus = 'idle' | 'checking' | 'finished' | 'failed'
export type ApplyStatus = 'idle' | 'applying' | 'busy' | 'failed'
export type PwaContextValue = {
  build?: string; supported: boolean; serverAvailable: boolean; paused: boolean
  automatic: boolean; setAutomatic: (value: boolean) => void
  checkStatus: CheckStatus; applyStatus: ApplyStatus; downloading: boolean; downloadFailed: boolean; available: boolean
  updateWorker: ServiceWorker | null; confirming: boolean; clearFeedback: () => void
  check: () => void; apply: () => void
  installed: boolean; installable: boolean; install: () => void
  registerGuard: (guard: PwaUpdateGuard) => () => void
  canUnregister: boolean; unregisterStatus: PwaUnregisterStatus; unregister: () => Promise<void>
}

export const PwaContext = createContext<PwaContextValue | null>(null)
export function usePwa() {
  const context = useContext(PwaContext)
  if (!context) throw new Error('PwaProvider is missing')
  return context
}

export function usePwaUpdateGuard({dirty, busy, autoBlocked, autoAllowed}: PwaUpdateGuard) {
  const {registerGuard} = usePwa()
  useLayoutEffect(() => registerGuard({dirty, busy, autoBlocked, autoAllowed}), [registerGuard, dirty, busy, autoBlocked, autoAllowed])
}
