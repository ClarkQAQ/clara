import { useCallback, useEffect, useId, useLayoutEffect, useRef, useState, type CSSProperties } from 'react'
import { TooltipButton } from './tooltip'
import { eyePath, faceFrame, FaceMotion, type FaceExpression, type FacePose } from './clara-face-motion'
import './clara-face.css'

export type ClaraFaceState = 'idle' | 'queued' | 'thinking' | 'working' | 'organizing' | 'waiting' | 'paused' | 'connecting' | 'error'
export type { FaceExpression } from './clara-face-motion'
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
const neutral = faceFrame('gentle')

export function ClaraFace({
  state = 'idle', expression, size, interactive = false, visible = true,
  reducedMotion = false, inputActive = false, label = 'Agent 头像', statusLabel, className = '',
}: ClaraFaceProps) {
  const id = useId().replace(/:/g, '')
  const root = useRef<HTMLElement | null>(null)
  const attach = useCallback((node: HTMLButtonElement | HTMLSpanElement | null) => { root.current = node }, [])
  const [inView, setInView] = useState(true)
  const [documentVisible, setDocumentVisible] = useState(() => !document.hidden)
  const [reaction, setReaction] = useState<FaceReaction>()
  const [sleeping, setSleeping] = useState(false)
  const lastReaction = useRef<string>(undefined)
  const lastActivity = useRef(Date.now())
  const clickSequence = useRef(0)
  const motion = useRef<FaceMotion | null>(null)
  const available = visible && documentVisible && inView
  const animated = interactive && available && !reducedMotion

  useEffect(() => {
    const update = () => setDocumentVisible(!document.hidden)
    document.addEventListener('visibilitychange', update)
    update()
    return () => document.removeEventListener('visibilitychange', update)
  }, [])

  useEffect(() => {
    const element = root.current
    if (!element) return
    const observer = new IntersectionObserver(([entry]) => {
      setInView(entry.isIntersecting && entry.boundingClientRect.width > 0 && entry.boundingClientRect.height > 0)
    })
    observer.observe(element)
    return () => observer.disconnect()
  }, [interactive])

  useEffect(() => {
    if (!expression) {
      setReaction(current => current?.key === lastReaction.current ? undefined : current)
      return
    }
    if (expression.key === lastReaction.current) return
    lastReaction.current = expression.key
    if (available && expression.expiresAt > Date.now()) setReaction(expression)
  }, [expression, available])

  useEffect(() => {
    if (!available) {
      setReaction(undefined)
      setSleeping(false)
      return
    }
    if (!reaction) return
    const timer = window.setTimeout(() => {
      setReaction(current => current?.key === reaction.key ? undefined : current)
    }, Math.max(0, reaction.expiresAt - Date.now()))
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
  }, [interactive, available, state])

  function greet() {
    if (!available) return
    setSleeping(false)
    setReaction({ expression: 'happy', expiresAt: Date.now() + 1800, key: 'touch-' + ++clickSequence.current })
  }

  const fallback = state === 'idle' && inputActive ? 'input'
    : sleeping && state === 'idle' ? 'sleepy' : statePoses[state]
  const activeReaction = !protectedStates.has(state) && available ? reaction : undefined
  const pose = activeReaction?.expression ?? fallback

  useLayoutEffect(() => {
    if (!root.current) return
    const controller = new FaceMotion(root.current)
    motion.current = controller
    return () => {
      controller.stop()
      motion.current = null
    }
  }, [interactive])

  useLayoutEffect(() => {
    motion.current?.update({pose, fallback, key: activeReaction?.key, expiresAt: activeReaction?.expiresAt, animated})
  }, [pose, fallback, activeReaction?.key, activeReaction?.expiresAt, animated, interactive])
  const props = {
    ref: attach,
    className: 'clara-face ' + className,
    style: size === undefined ? undefined : { width: size, height: size } as CSSProperties,
    'data-state': state,
    'data-expression': pose,
    'data-sleeping': sleeping,
    'data-motion': !available || !interactive ? 'paused' : reducedMotion ? 'reduced' : 'full',
  }
  const art = <svg viewBox="0 0 128 128" aria-hidden="true" focusable="false" fill="none" strokeLinecap="round" strokeLinejoin="round">
    <defs>
      <clipPath id={id + '-crop'}>
        <circle cx="64" cy="64" r="64" />
      </clipPath>
    </defs>
    <g clipPath={`url(#${id}-crop)`}>
      <path d="M0 0H128V128H0Z" fill="#fff3eb" />
      <g className="clara-face-body">
        <g className="clara-face-cheeks" fill="#f8c0d9" opacity={neutral.cheeks}>
          <ellipse cx="21" cy="94" rx="10" ry="6.5" />
          <ellipse cx="109" cy="94" rx="10" ry="6.5" />
        </g>
        <g className="clara-face-gaze">
          <path className="clara-face-eye-left" d={eyePath(neutral.left)} fill="#bd61a8" />
          <path className="clara-face-eye-right" d={eyePath(neutral.right)} fill="#bd61a8" />
        </g>
        <path className="clara-face-mouth" d={eyePath(neutral.mouth)} fill="#b9558a" opacity="0" />
        <path d="M-40-40H168V92C145 85 131 61 122 29C127 54 129 76 122 89C111 73 104 43 96 16L79-8C83 23 84 46 79 62Q77 71 73 68C62 60 53 46 48 33C44 44 43 54 47 60C38 56 32 47 34 33C17 46-11 55-40 56Z"
          fill="#f8bedd" />
        <path d="M79-8C83 23 84 46 79 62Q77 71 73 68C74 64 76 58 77 51C80 32 78 6 73-8Z" fill="#eaa4ce" />
      </g>
    </g>
  </svg>

  return interactive
    ? <TooltipButton {...props} label={label} tooltip={statusLabel ?? label} onClick={greet}>{art}</TooltipButton>
    : <span {...props} role="img" aria-label={label}>{art}</span>
}
