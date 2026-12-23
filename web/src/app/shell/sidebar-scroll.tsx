import { t } from '../../shared/i18n'
import { useLayoutEffect, useRef, type PointerEvent, type ReactNode } from 'react'

const scrollbarIdleDelay = 750

export function SidebarScroll({ busy, children }: { busy: boolean; children: ReactNode }) {
  const scroll = useRef<HTMLDivElement>(null)
  const body = useRef<HTMLDivElement>(null)
  const track = useRef<HTMLDivElement>(null)
  const thumb = useRef<HTMLDivElement>(null)
  const drag = useRef<{ id: number; start: number; scroll: number } | null>(null)

  useLayoutEffect(() => {
    const viewport = scroll.current
    const content = body.current
    const rail = track.current
    const handle = thumb.current
    if (!viewport || !content || !rail || !handle) return
    let hideTimer: number | undefined

    const sync = () => {
      const { clientHeight, scrollHeight, scrollTop } = viewport
      const range = scrollHeight - clientHeight
      rail.hidden = range < 1 || clientHeight < 2
      if (rail.hidden) {
        window.clearTimeout(hideTimer)
        rail.removeAttribute('data-scrolling')
        return
      }
      const height = rail.clientHeight
      const size = Math.min(height, Math.max(24, height * clientHeight / scrollHeight))
      const offset = (height - size) * scrollTop / range
      handle.style.height = size + 'px'
      handle.style.transform = 'translateY(' + offset + 'px)'
    }
    const showOnScroll = () => {
      sync()
      if (rail.hidden) return
      rail.setAttribute('data-scrolling', '')
      window.clearTimeout(hideTimer)
      hideTimer = window.setTimeout(() => rail.removeAttribute('data-scrolling'), scrollbarIdleDelay)
    }
    const resize = new ResizeObserver(sync)
    resize.observe(viewport)
    resize.observe(content)
    viewport.addEventListener('scroll', showOnScroll, { passive: true })
    sync()
    return () => {
      resize.disconnect()
      viewport.removeEventListener('scroll', showOnScroll)
      window.clearTimeout(hideTimer)
      rail.removeAttribute('data-scrolling')
    }
  }, [])

  function scrollRange() {
    const viewport = scroll.current
    const height = track.current?.clientHeight ?? 0
    const travel = height - (thumb.current?.getBoundingClientRect().height ?? 0)
    if (!viewport || travel <= 0) return
    return { viewport, ratio: (viewport.scrollHeight - viewport.clientHeight) / travel }
  }

  function pointerDown(event: PointerEvent<HTMLDivElement>) {
    if (!event.isPrimary || event.pointerType === 'touch' || event.button !== 0) return
    const range = scrollRange()
    const handle = thumb.current
    if (!range || !handle) return
    event.preventDefault()
    if (event.target !== handle) {
      const rail = event.currentTarget.getBoundingClientRect()
      range.viewport.scrollTop = (event.clientY - rail.top - handle.offsetHeight / 2) * range.ratio
    }
    drag.current = { id: event.pointerId, start: event.clientY, scroll: range.viewport.scrollTop }
    event.currentTarget.setPointerCapture(event.pointerId)
    event.currentTarget.dataset.dragging = 'true'
  }

  return <div className="conversation-scroll-area">
    <div className="nav-content conversation-navigation" ref={scroll} tabIndex={0} role="region" aria-label={t('app.sidebar')} aria-busy={busy}>
      <div className="conversation-scroll-content" ref={body}>{children}</div>
    </div>
    <div className="conversation-scrollbar" ref={track} hidden aria-hidden="true" onPointerDown={pointerDown}
      onPointerMove={event => {
        const previous = drag.current
        if (!previous || previous.id !== event.pointerId) return
        const range = scrollRange()
        if (range) range.viewport.scrollTop = previous.scroll + (event.clientY - previous.start) * range.ratio
      }}
      onLostPointerCapture={event => {
        drag.current = null
        delete event.currentTarget.dataset.dragging
      }}
      onWheel={event => {
        const viewport = scroll.current
        if (viewport) viewport.scrollTop += event.deltaY * (event.deltaMode === 1 ? 16 : event.deltaMode === 2 ? viewport.clientHeight : 1)
      }}>
      <div className="conversation-scrollbar-thumb" ref={thumb} />
    </div>
  </div>
}
