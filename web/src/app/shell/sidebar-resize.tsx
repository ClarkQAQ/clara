import { t } from '../../shared/i18n'
import { useLayoutEffect, useRef, useState } from 'react'
import { usePanelResize } from '../../shared/ui/panel-resize'

const mobileBreakpoint = 760
export const mobileNavigation = `(max-width: ${mobileBreakpoint}px)`

export function SidebarResize() {
  const separator = useRef<HTMLDivElement>(null)
  const [viewport, setViewport] = useState(() => window.innerWidth)
  const mobile = viewport <= mobileBreakpoint
  const max = Math.max(0, Math.min(480, viewport - (mobile ? 80 : 400)))
  const {width, handle} = usePanelResize({
    side: 'left', min: Math.min(180, max), max,
    defaultSize: mobile ? 224 : 288, storageKey: 'clara.sidebar.width',
  })

  useLayoutEffect(() => {
    function measure() {
      setViewport(window.innerWidth)
    }
    window.addEventListener('resize', measure)
    return () => window.removeEventListener('resize', measure)
  }, [])

  useLayoutEffect(() => {
    separator.current?.closest<HTMLElement>('.shell')?.style.setProperty('--side', width + 'px')
  }, [width])

  return <div ref={separator} className="panel-resize sidebar-resize" aria-label={t('app.resizeSidebar')}
    aria-controls="workspace-sidebar" {...handle} />
}
