import { useLayoutEffect, useRef, useState, type CSSProperties, type PointerEvent } from 'react'

type KnowledgeDockAnchor = 'bottom-left' | 'bottom-center' | 'bottom-right'

type DockPosition = {id: KnowledgeDockAnchor; label: string}
type Point = {x: number; y: number}
type Geometry = {
  origin: Point
  left: number
  top: number
  right: number
  bottom: number
  width: number
  height: number
  dockWidth: number
  dockHeight: number
}
type Drag = {pointerId: number; handle: HTMLButtonElement; start: Point; offset: Point; moved: boolean}

const compactWidth = 640
const dragThreshold = 6
const centerPosition = {id:'bottom-center', label:'底部居中'} as const
const widePositions: DockPosition[] = [
  {id:'bottom-left', label:'左下角'},
  centerPosition,
  {id:'bottom-right', label:'右下角'},
]
const compactPositions = [centerPosition]

function storageKey(accountId: string) {
  return 'clara.knowledge-dock.anchor.' + accountId
}

function readAnchor(accountId: string): KnowledgeDockAnchor {
  try {
    const stored = localStorage.getItem(storageKey(accountId))
    return widePositions.find(position => position.id === stored)?.id ?? centerPosition.id
  } catch {
    return centerPosition.id
  }
}

function clamp(value: number, min: number, max: number) {
  return Math.max(min, Math.min(max, value))
}

function measure(workspace: HTMLElement, dock: HTMLElement): Geometry {
  const frame = workspace.getBoundingClientRect()
  const panel = dock.getBoundingClientRect()
  const viewport = window.visualViewport
  const viewportLeft = viewport?.offsetLeft ?? 0
  const viewportTop = viewport?.offsetTop ?? 0
  const left = clamp(viewportLeft - frame.left, 0, frame.width)
  const top = clamp(viewportTop - frame.top, 0, frame.height)
  const farX = clamp(viewportLeft + (viewport?.width ?? window.innerWidth) - frame.left, left, frame.width)
  const farY = clamp(viewportTop + (viewport?.height ?? window.innerHeight) - frame.top, top, frame.height)
  return {
    origin:{x:frame.left, y:frame.top},
    left, top, right:frame.width - farX, bottom:frame.height - farY,
    width:farX - left, height:farY - top, dockWidth:panel.width, dockHeight:panel.height,
  }
}

function sameGeometry(a: Geometry | undefined, b: Geometry) {
  return a && a.origin.x === b.origin.x && a.origin.y === b.origin.y &&
    a.left === b.left && a.top === b.top && a.right === b.right && a.bottom === b.bottom &&
    a.width === b.width && a.height === b.height && a.dockWidth === b.dockWidth && a.dockHeight === b.dockHeight
}

function draggedPosition(geometry: Geometry, offset: Point, pointer: Point): Point {
  const {origin, left, top, width, height, dockWidth, dockHeight} = geometry
  return {
    x:clamp(pointer.x - origin.x - offset.x, left, left + width - dockWidth),
    y:clamp(pointer.y - origin.y - offset.y, top, top + height - dockHeight),
  }
}

function nearestAnchor({left, width, dockWidth}: Geometry, x: number): KnowledgeDockAnchor {
  const travel = width - dockWidth
  if (travel <= 0) return centerPosition.id
  const nearestIndex = Math.round(((x - left) / travel) * (widePositions.length - 1))
  return widePositions[nearestIndex].id
}

function positionAtAnchor(geometry: Geometry | undefined, anchor: KnowledgeDockAnchor): CSSProperties {
  const left = geometry?.left ?? 0
  const right = geometry?.right ?? 0
  const bottom = geometry?.bottom ?? 0
  if (anchor === 'bottom-left') return {left,bottom}
  if (anchor === 'bottom-right') return {right,bottom}
  return {left:geometry ? left + geometry.width / 2 : '50%', bottom, transform:'translateX(-50%)'}
}

export function useKnowledgeDockPosition(accountId: string) {
  const workspaceRef = useRef<HTMLDivElement>(null)
  const dockRef = useRef<HTMLElement>(null)
  const drag = useRef<Drag>(null)
  const draggedClick = useRef(false)
  const [geometry,setGeometry] = useState<Geometry>()
  const [pointer,setPointer] = useState<Point>()
  const [preference,setPreference] = useState(() => ({accountId, anchor:readAnchor(accountId)}))
  const preferred = preference.accountId === accountId ? preference.anchor : readAnchor(accountId)
  const compact = (geometry?.width ?? window.innerWidth) < compactWidth
  const anchor = compact ? centerPosition.id : preferred
  const positions = compact ? compactPositions : widePositions
  const position = !compact && pointer && geometry && drag.current ? draggedPosition(geometry, drag.current.offset, pointer) : undefined
  const positionStyle: CSSProperties = {
    maxWidth:geometry?.width ?? '100%',
    maxHeight:geometry?.height ?? '100%',
    ...(position ? {left:position.x, top:position.y} : positionAtAnchor(geometry, anchor)),
  }

  function selectPosition(next: KnowledgeDockAnchor) {
    setPreference({accountId, anchor:next})
    try {
      localStorage.setItem(storageKey(accountId), next)
    } catch {
      // Retain the selection in memory when storage is unavailable.
    }
  }

  function stopDrag() {
    const current = drag.current
    if (!current) return
    drag.current = null
    setPointer(undefined)
    draggedClick.current = current.moved
    if (current.handle.hasPointerCapture(current.pointerId)) current.handle.releasePointerCapture(current.pointerId)
  }

  useLayoutEffect(() => {
    const workspace = workspaceRef.current
    const dock = dockRef.current
    if (!workspace || !dock) return
    function update() {
      if (!workspace || !dock) return
      const next = measure(workspace, dock)
      if (next.width < compactWidth) stopDrag()
      setGeometry(previous => sameGeometry(previous, next) ? previous : next)
    }
    function cancel(event: KeyboardEvent) {
      if (event.key !== 'Escape' || !drag.current) return
      event.preventDefault()
      event.stopPropagation()
      stopDrag()
    }
    const observer = new ResizeObserver(update)
    const viewport = window.visualViewport
    observer.observe(workspace)
    observer.observe(dock)
    window.addEventListener('resize', update)
    window.addEventListener('scroll', update)
    window.addEventListener('keydown', cancel, true)
    viewport?.addEventListener('resize', update)
    viewport?.addEventListener('scroll', update)
    update()
    return () => {
      observer.disconnect()
      window.removeEventListener('resize', update)
      window.removeEventListener('scroll', update)
      window.removeEventListener('keydown', cancel, true)
      viewport?.removeEventListener('resize', update)
      viewport?.removeEventListener('scroll', update)
    }
  }, [])

  function onPointerDown(event: PointerEvent<HTMLButtonElement>) {
    if (compact || !event.isPrimary || event.button !== 0 || drag.current || !dockRef.current) return
    const panel = dockRef.current.getBoundingClientRect()
    const handle = event.currentTarget
    draggedClick.current = false
    handle.setPointerCapture(event.pointerId)
    drag.current = {
      pointerId:event.pointerId, handle,
      start:{x:event.clientX, y:event.clientY},
      offset:{x:event.clientX - panel.left, y:event.clientY - panel.top},
      moved:false,
    }
  }

  function onPointerMove(event: PointerEvent<HTMLButtonElement>) {
    const current = drag.current
    if (!current || current.pointerId !== event.pointerId) return
    if (!current.moved && Math.hypot(event.clientX - current.start.x, event.clientY - current.start.y) < dragThreshold) return
    current.moved = true
    setPointer({x:event.clientX, y:event.clientY})
  }

  function onPointerUp(event: PointerEvent<HTMLButtonElement>) {
    const current = drag.current
    if (!current || current.pointerId !== event.pointerId) return
    const workspace = workspaceRef.current
    const dock = dockRef.current
    if (current.moved && workspace && dock) {
      const latest = measure(workspace, dock)
      if (latest.width >= compactWidth) {
        const finalPosition = draggedPosition(latest, current.offset, {x:event.clientX, y:event.clientY})
        selectPosition(nearestAnchor(latest, finalPosition.x))
      }
    }
    stopDrag()
  }

  function cancelPointer(event: PointerEvent<HTMLButtonElement>) {
    if (drag.current?.pointerId === event.pointerId) stopDrag()
  }

  function consumeDragClick(detail: number) {
    const consumed = detail !== 0 && draggedClick.current
    draggedClick.current = false
    return consumed
  }

  return {
    workspaceRef, dockRef, anchor, positions, selectPosition, dragging:!!position, positionStyle, consumeDragClick,
    bottomSpace: (geometry?.dockHeight ?? 0) + (geometry?.bottom ?? 0),
    handleProps:{onPointerDown, onPointerMove, onPointerUp, onPointerCancel:cancelPointer, onLostPointerCapture:cancelPointer},
  }
}
