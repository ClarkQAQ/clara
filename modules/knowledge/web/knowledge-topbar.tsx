import { useLayoutEffect, useState, type ReactNode } from 'react'
import { createPortal } from 'react-dom'

export function KnowledgeTopbar({children}: {children: ReactNode}) {
  const [target,setTarget] = useState<HTMLElement | null>(null)
  useLayoutEffect(() => {
    setTarget(document.getElementById('knowledge-topbar'))
  }, [])
  return target ? createPortal(<div className="wiki-topbar">{children}</div>, target) : null
}
