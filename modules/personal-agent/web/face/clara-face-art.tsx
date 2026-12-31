import { useId, useLayoutEffect, useRef } from 'react'
import type { ClaraFaceState } from './clara-face'
import { faceGeometry } from './clara-face-geometry'
import { faceFrame, type Eye, type FaceFrame, type FacePose } from './face-poses'
import { FaceMotion, type FaceMotionTarget } from './clara-face-motion'
import { createFaceRenderer } from './clara-face-shader'

export type CanvasTarget = Omit<FaceMotionTarget, 'animated' | 'cue'> & {state: ClaraFaceState}

export function createFacePlayback(
  paint: (frame: FaceFrame) => void,
  setRunning: (running: boolean) => void,
  pointerTarget?: () => {x: number; y: number} | undefined,
) {
  const motion = new FaceMotion(paint, setRunning, pointerTarget)
  let previous: CanvasTarget | undefined
  let running = false
  let cue: FaceMotionTarget['cue']
  let sequence = 0

  return {
    update(target: CanvasTarget, animated: boolean) {
      if (!animated || !running) {
        cue = undefined
        motion.update({...target, animated: false})
      } else if (previous?.state !== target.state) {
        const kind = target.state === 'error' ? 'alert'
          : target.state === 'queued' || target.state === 'connecting' ? 'dots' : undefined
        cue = kind && !target.key ? {kind, key: ++sequence} : undefined
      } else if (target.key) {
        cue = undefined
      }
      previous = target
      running = animated
      if (animated) motion.update({...target, cue, animated: true})
    },
    stop: () => motion.stop(),
  }
}

export function ClaraFaceCanvas({state, pose, fallback, expiresAt, reactionKey}: Omit<CanvasTarget, 'key'> & {reactionKey?: string}) {
  const canvas = useRef<HTMLCanvasElement>(null)
  const update = useRef<(target: CanvasTarget) => void>(null)

  useLayoutEffect(() => {
    const node = canvas.current
    const root = node?.parentElement
    if (!node || !root) return
    const element = node
    root.dataset.animation = 'idle'

    let renderer = createFaceRenderer(element)
    let frame: FaceFrame | undefined
    let target: CanvasTarget | undefined
    function paint(next: FaceFrame) {
      frame = next
      element.toggleAttribute('data-ready', renderer?.paint(next) === true)
    }

    const controller = createFacePlayback(paint, running => {
      root.dataset.animation = running ? 'running' : 'idle'
    })

    update.current = next => {
      target = next
      controller.update(next, !!renderer)
    }

    function resize() {
      if (frame && renderer) paint(frame)
    }

    let resolution: MediaQueryList | undefined
    function watchResolution() {
      resolution?.removeEventListener('change', watchResolution)
      resolution = matchMedia(`(resolution: ${window.devicePixelRatio}dppx)`)
      resolution.addEventListener('change', watchResolution)
      resize()
    }

    function lost(event: Event) {
      event.preventDefault()
      renderer?.dispose()
      renderer = undefined
      if (target) controller.update(target, false)
      element.removeAttribute('data-ready')
    }

    function restored() {
      renderer = createFaceRenderer(element)
      if (!renderer || !target) return
      controller.update(target, true)
    }

    const observer = new ResizeObserver(resize)
    observer.observe(element)
    watchResolution()
    element.addEventListener('webglcontextlost', lost)
    element.addEventListener('webglcontextrestored', restored)
    return () => {
      update.current = null
      controller.stop()
      observer.disconnect()
      resolution?.removeEventListener('change', watchResolution)
      element.removeEventListener('webglcontextlost', lost)
      element.removeEventListener('webglcontextrestored', restored)
      element.removeAttribute('data-ready')
      renderer?.dispose()
    }
  }, [])

  useLayoutEffect(() => {
    update.current?.({state, pose, fallback, key: reactionKey, expiresAt})
  }, [state, pose, fallback, reactionKey, expiresAt])

  return <canvas ref={canvas} aria-hidden="true" />
}

function StillEye({eye}: {eye: Eye}) {
  const {x, y, length, radius, angle, arc, arcWidth, arcBend, arcRadius, heart} = eye
  const {featureFill, heartHalfWidth, heartHalfHeight} = faceGeometry
  const height = length + radius
  const transform = `translate(${x} ${y}) rotate(${angle})`
  if (arc) {
    const sagitta = Math.max(-arcWidth, Math.min(arcWidth, arcBend))
    let end = `H${arcWidth}`
    if (Math.abs(sagitta) >= .05) {
      const curveRadius = (arcWidth ** 2 + sagitta ** 2) / (2 * Math.abs(sagitta))
      end = `A${curveRadius} ${curveRadius} 0 0 ${sagitta < 0 ? 1 : 0} ${arcWidth} 0`
    }
    return <path transform={transform} d={`M${-arcWidth} 0${end}`} fill="none" stroke={featureFill}
      strokeWidth={2 * arcRadius} strokeLinecap="round" />
  }
  if (heart) {
    return <g transform={transform}>
      <path d="M0 0L.5 -.5A.353553 .353553 0 0 0 0 -1A.353553 .353553 0 0 0 -.5 -.5Z"
        transform={`scale(${radius / heartHalfWidth} ${height / heartHalfHeight}) translate(0 ${heartHalfHeight})`} />
    </g>
  }
  return <rect transform={transform} x={-radius} y={-height} width={2 * radius} height={2 * height} rx={radius} />
}

export function ClaraFaceStill({pose}: {pose: FacePose}) {
  const id = useId()
  const frame = faceFrame(pose)
  const {size, center, radiusX, radiusY, fill, featureFill, eyeFollow, eyeInset} = faceGeometry
  const body = `translate(${center + frame.x} ${center + frame.y}) rotate(${frame.roll})`
  const head = `scale(${frame.scaleX} ${frame.scaleY})`
  const eyeScaleX = 1 + (frame.scaleX - 1) * eyeFollow
  const eyeScaleY = 1 + (frame.scaleY - 1) * eyeFollow
  const eyes = `scale(${eyeScaleX} ${eyeScaleY}) translate(${frame.lookX - center} ${frame.lookY - center})`

  return <svg viewBox={`0 0 ${size} ${size}`} aria-hidden="true" focusable="false">
    <defs><clipPath id={id}>
      <ellipse rx={radiusX * frame.scaleX - eyeInset} ry={radiusY * frame.scaleY - eyeInset} />
    </clipPath></defs>
    <g transform={body}>
      <ellipse rx={radiusX} ry={radiusY} fill={fill} transform={head} />
      <g clipPath={`url(#${id})`} fill={featureFill}>
        <g transform={eyes}>
          <StillEye eye={frame.left} /><StillEye eye={frame.right} />
        </g>
      </g>
    </g>
  </svg>
}
