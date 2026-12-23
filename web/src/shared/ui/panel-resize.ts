import { t } from '../i18n'
import { useRef, useState, type HTMLAttributes, type PointerEvent } from 'react'

type PanelSize = {
  min: number
  max: number
  defaultSize: number
  storageKey: string
  relativeTo?: number
  side: 'left' | 'right'
}

export function canvasPanel(available: number): PanelSize {
  return {
    side: 'right', min: 360, max: available - 360,
    relativeTo: available, defaultSize: .55, storageKey: 'clara.html-panel.ratio',
  }
}

export function panelLayout({min, max, side, defaultSize, relativeTo = 1}: PanelSize, preferred?: number, preview?: number) {
  const clamp = (value: number) => Math.round(Math.max(min, Math.min(max, value)))
  const width = clamp(preview ?? (preferred ?? defaultSize) * relativeTo)
  function move(start: number, delta: number) {
    return clamp(side === 'left' ? start + delta : start - delta)
  }
  return {width, move}
}

export function usePanelResize(panel: PanelSize) {
  const {min, max, storageKey, relativeTo = 1} = panel
  const [preferred, setPreferred] = useState(() => {
    const saved = Number(localStorage.getItem(storageKey))
    return Number.isFinite(saved) && saved > 0 ? saved : undefined
  })
  const [preview, setPreview] = useState<number>()
  const drag = useRef<{id: number; x: number; width: number}>(null)
  const {width, move} = panelLayout(panel, preferred, preview)

  function save(next: number) {
    const value = next / relativeTo
    setPreferred(value)
    localStorage.setItem(storageKey, String(value))
  }

  function reset() {
    setPreferred(undefined)
    localStorage.removeItem(storageKey)
  }

  function update(event: PointerEvent<HTMLDivElement>, phase: 'move' | 'commit' | 'cancel') {
    const start = drag.current
    if (start?.id !== event.pointerId) return
    const next = move(start.width, event.clientX - start.x)
    if (phase === 'move' && event.buttons) {
      setPreview(next)
      return
    }
    drag.current = null
    setPreview(undefined)
    // A release outside the browser may arrive only as a move with no buttons.
    if (phase === 'move') event.currentTarget.releasePointerCapture(event.pointerId)
    if (phase === 'commit' && next !== start.width) save(next)
  }

  const handle = {
    role: 'separator',
    'aria-orientation': 'vertical',
    'aria-valuemin': min,
    'aria-valuemax': max,
    'aria-valuenow': width,
    'aria-description': t('shared.resetWidth'),
    title: t('shared.resetWidthMouse'),
    tabIndex: 0,
    onDoubleClick: reset,
    onPointerDown(event) {
      if (event.button !== 0 || drag.current || min === max) return
      event.preventDefault()
      event.currentTarget.setPointerCapture(event.pointerId)
      drag.current = {id: event.pointerId, x: event.clientX, width}
      setPreview(width)
    },
    onPointerMove: event => update(event, 'move'),
    onPointerUp: event => update(event, 'commit'),
    onPointerCancel: event => update(event, 'cancel'),
    onLostPointerCapture: event => update(event, 'cancel'),
    onKeyDown(event) {
      if (drag.current) return
      if (event.key === 'Enter') {
        event.preventDefault()
        reset()
        return
      }
      const next = {ArrowLeft: move(width, -12), ArrowRight: move(width, 12), Home: min, End: max}[event.key]
      if (next === undefined) return
      event.preventDefault()
      if (next !== width) save(next)
    },
  } satisfies HTMLAttributes<HTMLDivElement>

  return {width, handle: {...handle, 'data-resizing': preview !== undefined}}
}
