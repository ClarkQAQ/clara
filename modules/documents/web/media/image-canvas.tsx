import { t } from '../../../../web/src/shared/i18n'
import { useCallback, useLayoutEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { ChevronDown } from 'lucide-react'
import type { ImagePreview } from '../../../../web/src/shared/api/transfers'
import { ImagePlaceholder } from '../../../../web/src/shared/ui/preview-image'
import { SidebarMenu } from '../../../../web/src/shared/ui/sidebar-menu'

const zoomLevels = [0.25, 0.5, 1, 1.5, 2]
const minZoom = 0.05
const maxZoom = 16

type ImageView = { zoom?: number; x: number; y: number }

function zoomLabel(scale: number) {
  return `${scale < minZoom ? Number((scale * 100).toFixed(2)) : Math.round(scale * 100)}%`
}

export function ImageCanvas({ src, name, actions, onError, preview }: {
  src: string; name: string; preview?: ImagePreview; actions: HTMLElement | null; onError: () => void
}) {
  const [view, setView] = useState<ImageView>({ x: 0, y: 0 })
  const [fit, setFit] = useState<number>()
  const [menu, setMenu] = useState<HTMLButtonElement>()
  const canvas = useRef<HTMLDivElement>(null)
  const image = useRef<HTMLImageElement>(null)
  const drag = useRef<{ x: number; y: number; id: number } | undefined>(undefined)

  const fittedScale = useCallback(() => {
    const area = canvas.current
    const img = image.current
    if (!area?.clientWidth || !area.clientHeight || !img?.complete || !img.naturalWidth || !img.naturalHeight) return
    return Math.min(1, area.clientWidth / img.naturalWidth, area.clientHeight / img.naturalHeight)
  }, [])

  useLayoutEffect(() => {
    const area = canvas.current
    if (!area) return
    const measure = () => setFit(fittedScale())
    const observer = new ResizeObserver(measure)
    observer.observe(area)
    measure()

    function wheel(event: WheelEvent) {
      const { deltaMode, deltaY } = event
      if (!area || !deltaY || event.defaultPrevented) return
      const fitted = fittedScale()
      if (!fitted) return
      event.preventDefault()
      const box = area.getBoundingClientRect()
      const x = event.clientX - (box.left + box.width / 2)
      const y = event.clientY - (box.top + box.height / 2)
      const unit = deltaMode === WheelEvent.DOM_DELTA_LINE ? 16 : deltaMode === WheelEvent.DOM_DELTA_PAGE ? area.clientHeight : 1
      const factor = 1.25 ** (-deltaY * unit / 100)
      setView(current => {
        const before = current.zoom ?? fitted
        const lower = Math.min(minZoom, fitted, before)
        const zoom = Math.min(maxZoom, Math.max(lower, before * factor))
        if (zoom === before) return current
        const ratio = zoom / before
        return { zoom, x: x + (current.x - x) * ratio, y: y + (current.y - y) * ratio }
      })
    }

    area.addEventListener('wheel', wheel, { passive: false })
    return () => {
      observer.disconnect()
      area.removeEventListener('wheel', wheel)
    }
  }, [fittedScale])

  function chooseZoom(zoom?: number) {
    setView({ zoom, x: 0, y: 0 })
    setMenu(undefined)
    menu?.focus({ preventScroll: true })
  }

  const scale = view.zoom ?? fit ?? 1
  const percent = zoomLabel(scale)
  return <>
    {actions && fit !== undefined && createPortal(
      <>
        <button type="button" className="chip image-zoom" aria-label={t('documents.zoomLevel', { percent })} aria-haspopup="menu"
          aria-expanded={!!menu} onClick={event => setMenu(menu ? undefined : event.currentTarget)}>
          {percent}<ChevronDown aria-hidden="true" />
        </button>
        {menu && <SidebarMenu anchor={menu} portal={menu.closest('dialog') ?? undefined} label={t('documents.zoom')} align="end" compact close={() => setMenu(undefined)} items={[
          ...zoomLevels.map(zoom => ({ id: String(zoom), label: zoomLabel(zoom), checked: view.zoom === zoom, action: () => chooseZoom(zoom) })),
          { id: 'fit', label: t('documents.fit'), checked: view.zoom === undefined, separated: true, action: () => chooseZoom() },
        ]} />}
      </>,
      actions,
    )}
    <div className="image-canvas" ref={canvas}
      onPointerDown={event => {
        if (fit === undefined || drag.current || event.button !== 0) return
        event.currentTarget.setPointerCapture(event.pointerId)
        drag.current = { x: event.clientX, y: event.clientY, id: event.pointerId }
      }}
      onPointerMove={event => {
        const last = drag.current
        if (last?.id !== event.pointerId) return
        const x = event.clientX - last.x
        const y = event.clientY - last.y
        drag.current = { x: event.clientX, y: event.clientY, id: event.pointerId }
        setView(current => ({ ...current, x: current.x + x, y: current.y + y }))
      }}
      onLostPointerCapture={() => { drag.current = undefined }}>
      {fit === undefined && preview?.blurhash && <ImagePlaceholder preview={preview} />}
      <img ref={image} src={src} alt={name} draggable={false} onError={onError} onLoad={() => setFit(fittedScale())}
        style={{
          visibility: fit === undefined ? 'hidden' : undefined,
          transform: `translate(${view.x}px, ${view.y}px) scale(${scale})`,
        }} />
    </div>
  </>
}
