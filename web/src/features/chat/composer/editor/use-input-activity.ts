import { useCallback, useEffect, useRef } from 'react'

export function useInputActivity(onActivity: ((active: boolean) => void) | undefined, enabled: boolean) {
  const notify = useRef(onActivity)
  const available = useRef(enabled)
  const active = useRef(false)
  const timer = useRef<number>(undefined)
  notify.current = onActivity
  available.current = enabled

  const clear = useCallback(() => {
    window.clearTimeout(timer.current)
    timer.current = undefined
    if (!active.current) return
    active.current = false
    notify.current?.(false)
  }, [])

  const pulse = useCallback(() => {
    if (!available.current || !notify.current || document.hidden) return
    window.clearTimeout(timer.current)
    if (!active.current) {
      active.current = true
      notify.current(true)
    }
    timer.current = window.setTimeout(clear, 1200)
  }, [clear])

  useEffect(() => {
    if (!enabled) clear()
  }, [enabled, clear])

  useEffect(() => {
    const hide = () => {
      if (document.hidden) clear()
    }
    document.addEventListener('visibilitychange', hide)
    window.addEventListener('blur', clear)
    return () => {
      document.removeEventListener('visibilitychange', hide)
      window.removeEventListener('blur', clear)
      clear()
    }
  }, [clear])

  return { pulse, clear }
}
