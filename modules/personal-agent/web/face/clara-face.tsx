import { t } from '../../../../web/src/shared/i18n'
import { useCallback, useEffect, useRef, useState, type ReactNode } from 'react'
import { TooltipButton } from '../../../../web/src/shared/ui/tooltip'
import { ClaraFaceCanvas, ClaraFaceStill } from './clara-face-art'
import type { FaceExpression, FacePose } from './face-poses'
import './clara-face.css'

export type ClaraFaceState = 'idle' | 'queued' | 'thinking' | 'working' | 'organizing' | 'waiting' | 'paused' | 'connecting' | 'error'
export type { FaceExpression } from './face-poses'
export type FaceReaction = { expression: FaceExpression; expiresAt: number; key: string }

export type ClaraFaceProps = {
  state?: ClaraFaceState
  expression?: FaceReaction
  size?: number
  interactive?: boolean
  visible?: boolean
  reducedMotion?: boolean
  inputActive?: boolean
  label?: string
  statusLabel?: string
  className?: string
}

const statePoses: Record<ClaraFaceState, FacePose> = {
  idle: 'gentle', queued: 'queued', thinking: 'thinking', working: 'focused',
  organizing: 'organizing', waiting: 'attentive', paused: 'paused', connecting: 'connecting', error: 'error',
}

const protectedStates = new Set<ClaraFaceState>(['waiting', 'paused', 'connecting', 'error'])

export function ClaraFace({
  state = 'idle', expression, size, interactive = false, visible = true,
  reducedMotion = false, inputActive = false, label = t('personal.avatar.default'), statusLabel, className = '',
}: ClaraFaceProps) {
  const root = useRef<HTMLElement | null>(null)
  const attach = useCallback((node: HTMLButtonElement | HTMLSpanElement | null) => { root.current = node }, [])
  const [inView, setInView] = useState<boolean>()
  const documentVisible = useFaceDocumentVisibility()
  const available = visible && documentVisible && inView !== false
  const animated = interactive && available && inView === true && !reducedMotion

  useEffect(() => {
    const element = root.current
    if (!element) return
    const observer = new IntersectionObserver(([entry]) => {
      setInView(entry.isIntersecting && entry.boundingClientRect.width > 0 && entry.boundingClientRect.height > 0)
    })
    observer.observe(element)
    return () => observer.disconnect()
  }, [interactive])

  const {fallback, activeReaction, pose, sleeping, greet} = useFacePose({state, expression, inputActive, available, interactive})
  return <FaceSurface attach={attach} size={size} className={className} label={label} statusLabel={statusLabel}
    state={state} pose={pose} sleeping={sleeping} motion={!available || !interactive ? 'paused' : reducedMotion ? 'reduced' : 'full'}
    animation={animated ? undefined : 'idle'} greet={interactive ? greet : undefined}>
    {animated && <ClaraFaceCanvas state={state} pose={pose} fallback={fallback} reactionKey={activeReaction?.key} expiresAt={activeReaction?.expiresAt} />}
  </FaceSurface>
}

export function useFaceDocumentVisibility() {
  const [visible, setVisible] = useState(() => !document.hidden)
  useEffect(() => {
    const update = () => setVisible(!document.hidden)
    document.addEventListener('visibilitychange', update)
    update()
    return () => document.removeEventListener('visibilitychange', update)
  }, [])
  return visible
}

export function useFacePose({state, expression, inputActive, available, interactive, owner}: {
  state: ClaraFaceState; expression?: FaceReaction; inputActive: boolean; available: boolean; interactive: boolean; owner?: string
}) {
  const [reaction, setReaction] = useState<{value: FaceReaction; owner?: string}>()
  const [sleeping, setSleeping] = useState(false)
  const lastReaction = useRef<{key: string; owner?: string}>(undefined)
  const lastActivity = useRef(Date.now())
  const clickSequence = useRef(0)

  useEffect(() => {
    if (!expression) {
      setReaction(current => current?.value.key === lastReaction.current?.key ? undefined : current)
      return
    }
    if (expression.key === lastReaction.current?.key && owner === lastReaction.current.owner) return
    lastReaction.current = {key: expression.key, owner}
    if (available && expression.expiresAt > Date.now()) setReaction({value: expression, owner})
  }, [expression, available, owner])

  useEffect(() => {
    if (!available) {
      setReaction(undefined)
      setSleeping(false)
      return
    }
    if (!reaction) return
    const timer = window.setTimeout(() => {
      setReaction(current => current === reaction ? undefined : current)
    }, Math.max(0, reaction.value.expiresAt - Date.now()))
    return () => window.clearTimeout(timer)
  }, [reaction, available])

  useEffect(() => {
    setSleeping(false)
    lastActivity.current = Date.now()
    if (!interactive || !available || state !== 'idle') return
    let timer: number
    function awake() {
      lastActivity.current = Date.now()
      setSleeping(false)
      window.clearTimeout(timer)
      timer = window.setTimeout(() => setSleeping(true), 60_000)
    }
    function pointerActivity() {
      if (Date.now() - lastActivity.current > 200) awake()
    }
    awake()
    document.addEventListener('pointermove', pointerActivity, { passive: true })
    document.addEventListener('pointerdown', awake, { passive: true })
    document.addEventListener('keydown', awake)
    document.addEventListener('input', awake)
    document.addEventListener('compositionupdate', awake)
    return () => {
      window.clearTimeout(timer)
      document.removeEventListener('pointermove', pointerActivity)
      document.removeEventListener('pointerdown', awake)
      document.removeEventListener('keydown', awake)
      document.removeEventListener('input', awake)
      document.removeEventListener('compositionupdate', awake)
    }
  }, [interactive, available, state, owner])

  function greet() {
    if (!available) return
    setSleeping(false)
    setReaction({owner, value: {expression: 'happy', expiresAt: Date.now() + 1800, key: 'touch-' + ++clickSequence.current}})
  }

  const fallback = state === 'idle' && inputActive ? 'input'
    : sleeping && state === 'idle' ? 'sleepy' : statePoses[state]
  const activeReaction = !protectedStates.has(state) && available && reaction?.owner === owner ? reaction?.value : undefined
  const pose = activeReaction?.expression ?? fallback
  return {fallback, activeReaction, pose, sleeping, greet}
}

export function FaceSurface({attach, size, className = '', label = t('personal.avatar.default'), statusLabel, state, pose, sleeping, motion, animation, greet, children}: {
  attach?: (node: HTMLButtonElement | HTMLSpanElement | null) => void
  size?: number; className?: string; label?: string; statusLabel?: string
  state: ClaraFaceState; pose: FacePose; sleeping: boolean
  motion: 'paused' | 'reduced' | 'full'; animation: 'running' | 'idle' | undefined
  greet?: () => void; children?: ReactNode
}) {
  const props = {
    ref: attach,
    className: 'clara-face ' + className,
    style: size === undefined ? undefined : {width: size, height: size},
    'data-state': state,
    'data-expression': pose,
    'data-sleeping': sleeping,
    'data-motion': motion,
    'data-animation': animation,
  }
  const art = <>
    {children}
    <ClaraFaceStill pose={pose} />
  </>

  return greet
    ? <TooltipButton {...props} label={label} tooltip={statusLabel ?? label} onClick={greet}>{art}</TooltipButton>
    : <span {...props} role="img" aria-label={label}>{art}</span>
}
