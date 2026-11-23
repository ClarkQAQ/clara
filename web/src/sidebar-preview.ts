import { useCallback, useEffect, useRef, useState, type PointerEvent as ReactPointerEvent } from 'react'
import { mobileNavigation } from './sidebar-resize'

export type NavigationArea = 'chat' | 'spaces' | 'schedule' | 'calendar'

const previewArea = '#workspace-sidebar, .rail'
const previewPopups = '.sidebar-popup-panel, dialog[open]'

function belongsToPreview(target: EventTarget | null) {
  return target instanceof Element && target.closest(`${previewArea}, ${previewPopups}`)
}

export function useSidebarPreview(collapsed: boolean) {
  const [preview, setPreview] = useState<{area: NavigationArea; open: boolean}>()
  const open = preview?.open === true
  const opening = useRef<number>(undefined)
  const closing = useRef<number>(undefined)
  const cancelOpening = useCallback(() => {
    window.clearTimeout(opening.current)
    opening.current = undefined
  }, [])
  const cancelClosing = useCallback(() => {
    window.clearTimeout(closing.current)
    closing.current = undefined
  }, [])
  const close = useCallback(() => {
    cancelOpening()
    cancelClosing()
    setPreview(value => value?.open ? {...value, open: false} : value)
  }, [cancelOpening, cancelClosing])
  const show = useCallback((area: NavigationArea) => {
    cancelOpening()
    cancelClosing()
    setPreview({area, open: true})
  }, [cancelOpening, cancelClosing])

  useEffect(() => cancelOpening, [cancelOpening])
  useEffect(() => {
    if (!open) return

    function scheduleClose() {
      if (closing.current !== undefined) return
      closing.current = window.setTimeout(() => {
        closing.current = undefined
        if (document.querySelector(previewPopups) || document.querySelector(`:is(${previewArea}):hover`)) return
        if (document.activeElement?.matches('#workspace-sidebar :focus-visible')) return
        close()
      }, 180)
    }

    function move(event: PointerEvent) {
      if (event.pointerType !== 'mouse') return
      if (belongsToPreview(event.target)) cancelClosing()
      else scheduleClose()
    }

    function leave(event: PointerEvent) {
      if (event.pointerType === 'mouse' && !event.relatedTarget) scheduleClose()
    }

    function pointerDown(event: PointerEvent) {
      if (!belongsToPreview(event.target)) close()
    }

    function focusIn(event: FocusEvent) {
      if (!belongsToPreview(event.target)) scheduleClose()
    }

    document.addEventListener('pointermove', move)
    document.addEventListener('pointerout', leave)
    document.addEventListener('pointerdown', pointerDown)
    document.addEventListener('focusin', focusIn)
    return () => {
      cancelClosing()
      document.removeEventListener('pointermove', move)
      document.removeEventListener('pointerout', leave)
      document.removeEventListener('pointerdown', pointerDown)
      document.removeEventListener('focusin', focusIn)
    }
  }, [open, cancelClosing, close])

  function canPreview(event: ReactPointerEvent<HTMLButtonElement>) {
    return collapsed && event.pointerType === 'mouse' && !matchMedia(mobileNavigation).matches
  }

  function trigger(area: NavigationArea) {
    return {
      'data-sidebar-preview-trigger': area,
      'aria-controls': 'workspace-sidebar',
      'aria-expanded': collapsed ? open && preview?.area === area : undefined,
      onPointerEnter(event: ReactPointerEvent<HTMLButtonElement>) {
        if (!canPreview(event)) return
        event.preventDefault()
        if (open && preview?.area !== area) show(area)
      },
      onPointerMove(event: ReactPointerEvent<HTMLButtonElement>) {
        if (open || opening.current !== undefined || !canPreview(event)) return
        const button = event.currentTarget
        opening.current = window.setTimeout(() => {
          opening.current = undefined
          if (button.matches(':hover')) show(area)
        }, 150)
      },
      onPointerLeave: cancelOpening,
    }
  }

  return { preview, close, show, trigger }
}
