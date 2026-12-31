import { t } from '../../../web/src/shared/i18n'
import { GripVertical } from 'lucide-react'
import { useEffect, useRef, type PointerEvent } from 'react'
import { TooltipButton } from '../../../web/src/shared/ui/tooltip'

function sortItems(button: HTMLElement) {
  const item = button.closest<HTMLElement>('.subscription-card, .billing-sort-row')!
  return Array.from(item.parentElement!.children).filter((node): node is HTMLElement =>
    node instanceof HTMLElement && node.matches('.subscription-card, .billing-sort-row'))
}

export function SortHandle({label, disabled, move}: {
  label: string; disabled?: boolean; move: (from: number, to: number) => void
}) {
  const cancel = useRef<() => void>(undefined)
  useEffect(() => () => cancel.current?.(), [])

  function start(event: PointerEvent<HTMLButtonElement>) {
    if (disabled || !event.isPrimary || event.button !== 0) return
    const button = event.currentTarget
    const items = sortItems(button)
    const from = items.findIndex(item => item.contains(button))
    const scroller = button.closest<HTMLElement>('.page-content')
    let x = event.clientX, y = event.clientY, to = from, frame = 0
    button.setPointerCapture(event.pointerId)
    items[from].dataset.dragging = ''

    function locate() {
      let distance = Infinity, target = from
      items.forEach((item, i) => {
        const {left, top, right, bottom} = item.getBoundingClientRect()
        const gap = Math.hypot(Math.max(left - x, 0, x - right), Math.max(top - y, 0, y - bottom))
        if (gap < distance) {
          target = i
          distance = gap
        }
      })
      delete items[to].dataset.drop
      to = target
      if (to !== from) items[to].dataset.drop = to < from ? 'before' : 'after'
    }

    function scroll() {
      if (!scroller) return
      const {top, bottom} = scroller.getBoundingClientRect()
      const step = y < top + 48 ? -12 : y > bottom - 48 ? 12 : 0
      if (!step) return
      const previous = scroller.scrollTop
      scroller.scrollTop += step
      if (scroller.scrollTop !== previous) {
        locate()
        frame = requestAnimationFrame(scroll)
      }
    }

    function drag(e: globalThis.PointerEvent) {
      x = e.clientX
      y = e.clientY
      locate()
      cancelAnimationFrame(frame)
      frame = requestAnimationFrame(scroll)
    }
    function key(e: KeyboardEvent) {
      if (e.key === 'Escape') finish()
    }
    function finish(e?: globalThis.PointerEvent) {
      cancel.current = undefined
      cancelAnimationFrame(frame)
      delete items[from].dataset.dragging
      delete items[to].dataset.drop
      document.removeEventListener('keydown', key)
      button.removeEventListener('pointermove', drag)
      button.removeEventListener('pointerup', finish)
      button.removeEventListener('lostpointercapture', finish)
      if (button.hasPointerCapture(event.pointerId)) button.releasePointerCapture(event.pointerId)
      if (e?.type === 'pointerup' && to !== from) move(from, to)
    }
    cancel.current = finish
    document.addEventListener('keydown', key)
    button.addEventListener('pointermove', drag)
    button.addEventListener('pointerup', finish)
    button.addEventListener('lostpointercapture', finish)
  }

  return <TooltipButton className="icon billing-sort" label={t('admin.sortItem', {label})} tooltip={t('admin.sort.drag')} shortcut={t('admin.sort.arrows')}
    aria-disabled={disabled} onPointerDown={start} onKeyDown={event => {
      if (disabled || cancel.current) return
      const items = sortItems(event.currentTarget)
      const from = items.findIndex(item => item.contains(event.currentTarget))
      const columns = items.filter(item => item.offsetTop === items[0].offsetTop).length
      const targets = {ArrowUp: from - columns, ArrowDown: from + columns, ArrowLeft: from - 1, ArrowRight: from + 1,
        Home: 0, End: items.length - 1}
      const to = targets[event.key as keyof typeof targets]
      if (to === undefined) return
      event.preventDefault()
      if (items[to] && to !== from) {
        const parent = items[from].parentElement!
        move(from, to)
        requestAnimationFrame(() => parent.querySelectorAll<HTMLButtonElement>('.billing-sort')[to]?.focus())
      }
    }}><GripVertical /></TooltipButton>
}
