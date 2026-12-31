import { useLayoutEffect, useState, type ReactNode } from 'react'
import { usePreferences } from '../../../../web/src/shared/preferences/preferences-context'

export function useFoldContent(open: boolean) {
  const {reducedMotion} = usePreferences()
  const [retained, setRetained] = useState(open)
  useLayoutEffect(() => {
    if (open || reducedMotion) {
      setRetained(open)
      return
    }
    if (!retained) return
    const timer = window.setTimeout(() => setRetained(false), 190)
    return () => window.clearTimeout(timer)
  }, [open, reducedMotion, retained])
  return open || (retained && !reducedMotion)
}

export function FoldContent({open, children}: {open: boolean; children: ReactNode}) {
  const show = useFoldContent(open)
  return <div className="timeline-fold" data-open={open} inert={!open}>
    <div className="timeline-fold-clip">{show && children}</div>
  </div>
}
