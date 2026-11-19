import { useLayoutEffect, useRef, useState, type CSSProperties, type PointerEvent } from 'react'

export type KnowledgeDockAnchor =
  'top-left' | 'top-right' | 'bottom-left' | 'bottom-center' | 'bottom-right' | 'top-center'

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
const defaultAnchor = 'bottom-right'
const widePositions: DockPosition[] = [
  {id:'top-left', label:'左上角'},
  {id:'top-right', label:'右上角'},
  {id:'bottom-left', label:'左下角'},
  {id:'bottom-center', label:'底部居中'},
  {id:'bottom-right', label:'右下角'},
]
const compactPositions: DockPosition[] = [
  {id:'top-center', label:'顶部居中'},
  {id:'bottom-center', label:'底部居中'},
]
const anchors = new Set<string>([...widePositions, ...compactPositions].map(position => position.id))

function storageKey(accountId: string) {
  return 'clara.knowledge-dock.anchor.' + accountId
}

function readAnchor(accountId: string): KnowledgeDockAnchor {
  try {
    const stored = localStorage.getItem(storageKey(accountId))
    if (stored && anchors.has(stored)) return stored as KnowledgeDockAnchor
  } catch {
    return defaultAnchor
  }
  return defaultAnchor
}

function visibleAnchor(preferred: KnowledgeDockAnchor, compact: boolean): KnowledgeDockAnchor {
  if (compact) return preferred.startsWith('top-') ? 'top-center' : 'bottom-center'
  return preferred === 'top-center' ? 'top-right' : preferred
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

function nearestAnchor(geometry: Geometry, position: Point, positions: DockPosition[]): KnowledgeDockAnchor {
  const {left, top, width, height, dockWidth, dockHeight} = geometry
  const spareX = Math.max(0, width - dockWidth)
  const spareY = Math.max(0, height - dockHeight)
  let nearest = positions[0].id
  let shortest = Infinity
  for (const {id} of positions) {
    const x = left + spareX * (id.endsWith('center') ? 0.5 : id.endsWith('right') ? 1 : 0)
    const y = top + (id.startsWith('bottom-') ? spareY : 0)
    const distance = Math.hypot(position.x - x, position.y - y)
    if (distance < shortest) {
      nearest = id
      shortest = distance
    }
  }
  return nearest
}

function positionAtAnchor(geometry: Geometry | undefined, anchor: KnowledgeDockAnchor): CSSProperties {
  const left = geometry?.left ?? 0
  const right = geometry?.right ?? 0
  const top = geometry?.top ?? 0
  const bottom = geometry?.bottom ?? 0
  const horizontal = anchor.endsWith('center') ? {
    left:geometry ? left + geometry.width / 2 : '50%',
    transform:'translateX(-50%)',
  } : anchor.endsWith('right') ? {right} : {left}
  return {...horizontal, ...(anchor.startsWith('top-') ? {top} : {bottom})}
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
  const anchor = visibleAnchor(preferred, compact)
  const positions = compact ? compactPositions : widePositions
  const position = pointer && geometry && drag.current ? draggedPosition(geometry, drag.current.offset, pointer) : undefined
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
    if (!event.isPrimary || event.button !== 0 || drag.current || !dockRef.current) return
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
      const finalPosition = draggedPosition(latest, current.offset, {x:event.clientX, y:event.clientY})
      selectPosition(nearestAnchor(latest, finalPosition, latest.width < compactWidth ? compactPositions : widePositions))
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
    workspaceRef, dockRef, anchor, positions, selectPosition, dragging:!!pointer, positionStyle, consumeDragClick,
    handleProps:{onPointerDown, onPointerMove, onPointerUp, onPointerCancel:cancelPointer, onLostPointerCapture:cancelPointer},
  }
}
