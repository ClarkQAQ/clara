import { useLayoutEffect, useRef, useState } from 'react'

type ActionPlacement = { above: boolean; maxHeight: number; width?: number; left?: number; top?: number }

export function useActionPlacement(docked: boolean) {
  const popup = useRef<HTMLDivElement>(null)
  const scroller = useRef<HTMLDivElement>(null)
  const [height, setHeight] = useState(360)
  const [rowHeight, setRowHeight] = useState(40)
  const [{above: placedAbove, ...placement}, setPlacement] = useState<ActionPlacement>({above: false, maxHeight: 360})

  useLayoutEffect(() => {
    const panel = popup.current
    const element = scroller.current
    const composer = element?.closest('form')
    if (!panel || !element || !composer) return
    const dock = docked ? composer.closest('.knowledge-chat-window') : null
    const viewport = window.visualViewport
    let frame = 0
    if (dock) panel.showPopover()
    const measure = () => {
      const bounds = composer.getBoundingClientRect()
      const top = viewport?.offsetTop ?? 0
      const bottom = top + (viewport?.height ?? window.innerHeight)
      const above = Math.max(0, Math.min(bounds.top, bottom) - top - 12)
      const below = Math.max(0, bottom - Math.max(bounds.bottom, top) - 12)
      const showAbove = above > below && (docked || below < 380)
      const maxHeight = Math.min(380, showAbove ? above : below)
      if (dock) {
        const rect = dock.getBoundingClientRect()
        const left = viewport?.offsetLeft ?? 0
        const right = left + (viewport?.width ?? window.innerWidth)
        const width = Math.max(0, Math.min(rect.width, right - left - 16))
        setPlacement({above: showAbove, maxHeight, width,
          left: Math.min(Math.max(left + 8, rect.left), right - width - 8),
          top: showAbove ? Math.min(bounds.top, bottom) - 5 : Math.max(bounds.bottom, top) + 5})
      } else {
        setPlacement({above: showAbove, maxHeight})
      }
      const touch = window.matchMedia('(any-pointer: coarse)').matches
      setRowHeight(Math.max(touch ? 40 : 30, Math.ceil(parseFloat(getComputedStyle(element).fontSize) * 2.1)))
      setHeight(element.clientHeight)
    }
    const update = dock ? () => {
      cancelAnimationFrame(frame)
      frame = requestAnimationFrame(measure)
    } : measure
    const observer = new ResizeObserver(update)
    observer.observe(composer)
    observer.observe(element)
    if (dock) {
      observer.observe(dock)
      if (dock.parentElement) observer.observe(dock.parentElement)
    }
    window.addEventListener('resize', update)
    viewport?.addEventListener('resize', update)
    viewport?.addEventListener('scroll', update)
    measure()
    return () => {
      observer.disconnect()
      cancelAnimationFrame(frame)
      if (dock && panel.matches(':popover-open')) panel.hidePopover()
      window.removeEventListener('resize', update)
      viewport?.removeEventListener('resize', update)
      viewport?.removeEventListener('scroll', update)
    }
  }, [docked])

  return {popup, scroller, height, rowHeight, placedAbove, placement}
}
