import { useCallback, useId, useLayoutEffect, useRef, useState, type ComponentPropsWithRef, type PointerEvent } from 'react'
import { createPortal } from 'react-dom'
import './tooltip.css'

const hoverDelay = 340
const hoverSkipDelay = 300
let skipHoverDelayUntil = 0

type ControlTooltipProps = {
  tooltip: string
  tooltipDetail?: string
  shortcut?: string
  side?: 'above' | 'below' | 'right'
}

function canShowTooltip(anchor: HTMLElement) {
  return anchor.isConnected && !anchor.closest('[inert], button:disabled')
}

export function useControlTooltip({ tooltip, tooltipDetail, shortcut, side = 'below', scrollable }: ControlTooltipProps & {scrollable?: boolean}) {
  const id = useId()
  const timer = useRef<number>(undefined)
  const openedByHover = useRef(false)
  const bubble = useRef<HTMLDivElement>(null)
  const [anchor, setAnchor] = useState<HTMLElement>()

  const hide = useCallback(() => {
    window.clearTimeout(timer.current)
    openedByHover.current = false
    setAnchor(undefined)
  }, [])

  function show(target: HTMLElement) {
    if (!canShowTooltip(target)) return
    window.clearTimeout(timer.current)
    openedByHover.current = false
    setAnchor(target)
  }

  function enter(event: PointerEvent<HTMLElement>) {
    const target = event.currentTarget
    if (event.pointerType === 'touch' || event.defaultPrevented || !canShowTooltip(target)) return
    window.clearTimeout(timer.current)
    function showOnHover() {
      if (!canShowTooltip(target)) return
      skipHoverDelayUntil = 0
      openedByHover.current = true
      setAnchor(target)
    }
    if (performance.now() < skipHoverDelayUntil) showOnHover()
    else timer.current = window.setTimeout(showOnHover, hoverDelay)
  }

  function leave(event: PointerEvent<HTMLElement>) {
    if (bubble.current?.hasAttribute('data-scrollable')) {
      if (event.pointerType === 'touch') return
      window.clearTimeout(timer.current)
      timer.current = window.setTimeout(hide, 120)
      return
    }
    if (event.pointerType !== 'touch' && openedByHover.current) {
      skipHoverDelayUntil = performance.now() + hoverSkipDelay
    }
    hide()
  }

  useLayoutEffect(() => () => window.clearTimeout(timer.current), [])
  useLayoutEffect(() => {
    const panel = bubble.current
    if (!anchor || !panel) return
    panel.showPopover()

    const position = () => {
      if (!canShowTooltip(anchor) || !anchor.getClientRects().length) {
        hide()
        return
      }
      const viewport = window.visualViewport
      const left = (viewport?.offsetLeft ?? 0) + 8
      const top = (viewport?.offsetTop ?? 0) + 8
      const right = left + (viewport?.width ?? innerWidth) - 16
      const bottom = top + (viewport?.height ?? innerHeight) - 16
      const rect = anchor.getBoundingClientRect()
      const gap = 6
      if (scrollable) {
        panel.style.maxHeight = Math.floor(Math.max(rect.top - top, bottom - rect.bottom) - gap) + 'px'
        panel.toggleAttribute('data-scrollable', panel.scrollHeight > panel.clientHeight)
      }
      const { width, height } = panel.getBoundingClientRect()
      let x = rect.left + (rect.width - width) / 2
      let y = rect.bottom + gap
      const above = rect.top - height - gap
      if (side === 'right') {
        x = rect.right + gap + width <= right ? rect.right + gap : rect.left - gap - width
        y = rect.top + (rect.height - height) / 2
      } else if ((side === 'above' && above >= top) || (y + height > bottom && above >= top)) {
        y = above
      }
      panel.style.left = Math.max(left, Math.min(x, right - width)) + 'px'
      panel.style.top = Math.max(top, Math.min(y, bottom - height)) + 'px'
    }

    const observer = new IntersectionObserver(([entry]) => { if (!entry.isIntersecting) hide() })
    observer.observe(anchor)
    const key = (event: KeyboardEvent) => {
      if (event.key === 'Escape') hide()
      if (event.target !== anchor || !panel.hasAttribute('data-scrollable')) return
      const distance = {ArrowDown: 40, ArrowUp: -40, PageDown: panel.clientHeight, PageUp: -panel.clientHeight}[event.key]
      if (distance) {
        event.preventDefault()
        panel.scrollTop += distance
      }
    }
    position()
    window.addEventListener('keydown', key)
    window.addEventListener('scroll', position, true)
    window.addEventListener('resize', position)
    window.visualViewport?.addEventListener('resize', position)
    window.visualViewport?.addEventListener('scroll', position)
    return () => {
      panel.hidePopover()
      observer.disconnect()
      window.removeEventListener('keydown', key)
      window.removeEventListener('scroll', position, true)
      window.removeEventListener('resize', position)
      window.visualViewport?.removeEventListener('resize', position)
      window.visualViewport?.removeEventListener('scroll', position)
    }
  }, [anchor, side, tooltip, tooltipDetail, shortcut, scrollable, hide])

  const popover = anchor ? createPortal(<div className="control-tooltip" data-detail={tooltipDetail !== undefined ? '' : undefined} popover="manual" ref={bubble} role="tooltip" id={id}
    onPointerEnter={scrollable ? () => window.clearTimeout(timer.current) : undefined}
    onPointerLeave={scrollable ? leave : undefined}
    onPointerDown={scrollable ? event => event.preventDefault() : undefined}>
    <span className="control-tooltip-title">{tooltip}</span>
    {shortcut && <kbd>{shortcut}</kbd>}
    {tooltipDetail && <span className="control-tooltip-detail">{tooltipDetail}</span>}
  </div>, anchor.closest('dialog') ?? document.body) : null

  return { id, open: Boolean(anchor), enter, leave, show, hide, popover }
}

type TooltipButtonProps = ComponentPropsWithRef<'button'> & Partial<ControlTooltipProps> & { label: string }

export function TooltipButton({ label, tooltip = label, tooltipDetail, shortcut, side, ref,
  onPointerEnter, onPointerLeave, onPointerDown, onFocus, onBlur, onClick, children,
  'aria-describedby': describedBy, ...props }: TooltipButtonProps) {
  const tip = useControlTooltip({ tooltip, tooltipDetail, shortcut, side })

  return <><button ref={ref} type="button" aria-label={label} {...props}
    aria-describedby={[describedBy, tip.open && (shortcut || tooltip !== label || tooltipDetail) ? tip.id : undefined].filter(Boolean).join(' ') || undefined}
    onPointerEnter={event => {
      onPointerEnter?.(event)
      tip.enter(event)
    }}
    onPointerLeave={event => {
      tip.leave(event)
      onPointerLeave?.(event)
    }}
    onPointerDown={event => { tip.hide(); onPointerDown?.(event) }}
    onFocus={event => {
      onFocus?.(event)
      if (!event.defaultPrevented && event.currentTarget.matches(':focus-visible')) tip.show(event.currentTarget)
    }}
    onBlur={event => { tip.hide(); onBlur?.(event) }}
    onClick={event => { tip.hide(); onClick?.(event) }}>{children}</button>
    {tip.popover}
  </>
}
