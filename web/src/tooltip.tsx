import { useId, useLayoutEffect, useRef, useState, type ComponentPropsWithRef } from 'react'
import { createPortal } from 'react-dom'
import './tooltip.css'

const hoverDelay = 340
const hoverSkipDelay = 300
let skipHoverDelayUntil = 0

type TooltipButtonProps = ComponentPropsWithRef<'button'> & {
  label: string
  tooltip?: string
  tooltipDetail?: string
  shortcut?: string
  side?: 'above' | 'below' | 'right'
}

export function TooltipButton({ label, tooltip = label, tooltipDetail, shortcut, side = 'below', ref,
  onPointerEnter, onPointerLeave, onPointerDown, onFocus, onBlur, onClick, children,
  'aria-describedby': describedBy, ...props }: TooltipButtonProps) {
  const id = useId()
  const timer = useRef<number>(undefined)
  const openedByHover = useRef(false)
  const bubble = useRef<HTMLDivElement>(null)
  const [anchor, setAnchor] = useState<HTMLButtonElement>()

  function hide() {
    window.clearTimeout(timer.current)
    openedByHover.current = false
    setAnchor(undefined)
  }

  useLayoutEffect(() => () => window.clearTimeout(timer.current), [])
  useLayoutEffect(() => {
    const panel = bubble.current
    if (!anchor || !panel) return
    panel.showPopover()

    function position() {
      if (!anchor?.isConnected || !anchor.getClientRects().length || anchor.disabled) {
        hide()
        return
      }
      const viewport = window.visualViewport
      const left = (viewport?.offsetLeft ?? 0) + 8
      const top = (viewport?.offsetTop ?? 0) + 8
      const right = left + (viewport?.width ?? innerWidth) - 16
      const bottom = top + (viewport?.height ?? innerHeight) - 16
      const rect = anchor.getBoundingClientRect()
      const { width, height } = panel!.getBoundingClientRect()
      const gap = 6
      let x = rect.left + (rect.width - width) / 2
      let y = rect.bottom + gap
      const above = rect.top - height - gap
      if (side === 'right') {
        x = rect.right + gap + width <= right ? rect.right + gap : rect.left - gap - width
        y = rect.top + (rect.height - height) / 2
      } else if ((side === 'above' && above >= top) || (y + height > bottom && above >= top)) {
        y = above
      }
      panel!.style.left = Math.max(left, Math.min(x, right - width)) + 'px'
      panel!.style.top = Math.max(top, Math.min(y, bottom - height)) + 'px'
    }

    const observer = new IntersectionObserver(([entry]) => { if (!entry.isIntersecting) hide() })
    observer.observe(anchor)
    const key = (event: KeyboardEvent) => { if (event.key === 'Escape') hide() }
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
  }, [anchor, side, tooltip, tooltipDetail, shortcut])

  return <><button ref={ref} type="button" aria-label={label} {...props}
    aria-describedby={[describedBy, anchor && (shortcut || tooltip !== label || tooltipDetail) ? id : undefined].filter(Boolean).join(' ') || undefined}
    onPointerEnter={event => {
      onPointerEnter?.(event)
      if (event.pointerType === 'touch' || event.currentTarget.disabled || event.defaultPrevented) return
      const button = event.currentTarget
      window.clearTimeout(timer.current)
      function showOnHover() {
        if (!button.isConnected || button.disabled) return
        skipHoverDelayUntil = 0
        openedByHover.current = true
        setAnchor(button)
      }
      if (performance.now() < skipHoverDelayUntil) showOnHover()
      else timer.current = window.setTimeout(showOnHover, hoverDelay)
    }}
    onPointerLeave={event => {
      if (event.pointerType !== 'touch' && openedByHover.current) {
        skipHoverDelayUntil = performance.now() + hoverSkipDelay
      }
      hide()
      onPointerLeave?.(event)
    }}
    onPointerDown={event => { hide(); onPointerDown?.(event) }}
    onFocus={event => {
      onFocus?.(event)
      if (event.defaultPrevented || !event.currentTarget.matches(':focus-visible')) return
      window.clearTimeout(timer.current)
      openedByHover.current = false
      setAnchor(event.currentTarget)
    }}
    onBlur={event => { hide(); onBlur?.(event) }}
    onClick={event => { hide(); onClick?.(event) }}>{children}</button>
    {anchor && createPortal(<div className="control-tooltip" data-detail={tooltipDetail !== undefined ? '' : undefined} popover="manual" ref={bubble} role="tooltip" id={id}>
      <span className="control-tooltip-title">{tooltip}</span>
      {shortcut && <kbd>{shortcut}</kbd>}
      {tooltipDetail && <span className="control-tooltip-detail">{tooltipDetail}</span>}
    </div>, anchor.closest('dialog') ?? document.body)}
  </>
}
