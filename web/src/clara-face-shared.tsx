import { createContext, useCallback, useContext, useLayoutEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { FaceSurface, useFaceDocumentVisibility, useFacePose, type ClaraFaceProps, type ClaraFaceState } from './clara-face'
import { bindFaceMirrors } from './clara-face-mirror'
import type { FacePose } from './clara-face-motion'

type View = Pick<ClaraFaceProps, 'interactive' | 'reducedMotion' | 'state' | 'expression' | 'inputActive'> & {
  canvas: HTMLCanvasElement
  visible: boolean
  primary: boolean
}

const SharedFaceContext = createContext<{
  register: (view: View) => void
  remove: (canvas: HTMLCanvasElement) => void
  greet: () => void
  state: ClaraFaceState
  pose: FacePose
  sleeping: boolean
  available: boolean
  enabled: boolean
  reduced: boolean
  running: boolean
} | null>(null)

export function SharedClaraFaceProvider({children}: {children: ReactNode}) {
  const [views, setViews] = useState(() => new Map<HTMLCanvasElement, View>())
  const [running, setRunning] = useState(false)
  const source = useRef<HTMLCanvasElement>(null)
  const mirrors = useRef<ReturnType<typeof bindFaceMirrors>>(null)
  const documentVisible = useFaceDocumentVisibility()

  const register = useCallback((view: View) => {
    setViews(previous => new Map(previous).set(view.canvas, view))
  }, [])

  const remove = useCallback((canvas: HTMLCanvasElement) => {
    setViews(previous => {
      if (!previous.has(canvas)) return previous
      const next = new Map(previous)
      next.delete(canvas)
      return next
    })
  }, [])

  const {primary, visible, anchor} = useMemo(() => {
    const registered = Array.from(views.values())
    const primary = registered.find(view => view.primary)
    const visible = registered.filter(view => view.visible)
    const anchor = primary?.visible ? primary : visible[0]
    return {primary, visible, anchor}
  }, [views])
  const available = documentVisible && visible.length > 0
  const enabled = primary?.interactive ?? true
  const reduced = primary?.reducedMotion ?? anchor?.reducedMotion ?? false
  const state = primary?.state ?? 'idle'
  const {fallback, pose, sleeping, activeReaction, greet} = useFacePose({
    state,
    expression: primary?.expression,
    inputActive: primary?.inputActive ?? false,
    available,
    interactive: enabled,
    owner: primary ? 'conversation' : 'sidebar',
  })

  useLayoutEffect(() => {
    if (!source.current) return
    const binding = bindFaceMirrors(source.current, setRunning)
    mirrors.current = binding
    return () => {
      mirrors.current = null
      binding.dispose()
    }
  }, [])

  useLayoutEffect(() => {
    const animated = available && enabled && !reduced
    mirrors.current?.update({
      state, pose, fallback, key: activeReaction?.key, expiresAt: activeReaction?.expiresAt,
    }, animated ? visible.map(view => view.canvas) : [], animated ? anchor?.canvas : undefined)
  }, [available, enabled, reduced, visible, anchor, state, pose, fallback, activeReaction])

  return <SharedFaceContext value={{register, remove, greet, state, pose, sleeping, available, enabled, reduced, running}}>
    {children}
    <canvas ref={source} data-clara-face-source hidden aria-hidden="true" />
  </SharedFaceContext>
}

export function SharedClaraFace({
  primary = false, state, expression, inputActive, reducedMotion, interactive = false, visible = true,
  className, size, label, statusLabel,
}: ClaraFaceProps & {primary?: boolean}) {
  const scene = useContext(SharedFaceContext)!
  const {register, remove} = scene
  const [canvas, setCanvas] = useState<HTMLCanvasElement | null>(null)
  const [inView, setInView] = useState(false)

  useLayoutEffect(() => {
    if (!canvas) return
    const observer = new IntersectionObserver(([entry]) => {
      setInView(entry.isIntersecting && entry.boundingClientRect.width > 0 && entry.boundingClientRect.height > 0)
    })
    observer.observe(canvas)
    return () => {
      observer.disconnect()
      remove(canvas)
    }
  }, [canvas, remove])

  const displayed = visible && inView
  useLayoutEffect(() => {
    if (canvas) register({canvas, primary, state, expression, inputActive, reducedMotion, interactive, visible: displayed})
  }, [register, canvas, primary, state, expression, inputActive, reducedMotion, interactive, displayed])

  const active = displayed && scene.available && scene.enabled
  return <FaceSurface className={className} size={size} label={label} statusLabel={statusLabel}
    state={scene.state} pose={scene.pose} sleeping={scene.sleeping}
    motion={!active ? 'paused' : scene.reduced ? 'reduced' : 'full'}
    animation={active && scene.running ? 'running' : 'idle'} greet={interactive ? scene.greet : undefined}>
    <canvas ref={setCanvas} aria-hidden="true" />
  </FaceSurface>
}
