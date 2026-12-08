import { faceGeometry } from './clara-face-geometry'

export const faceExpressions = [
  'gentle', 'happy', 'shy', 'surprised', 'wink', 'concerned', 'love', 'affirm', 'curious', 'refuse',
  'laugh', 'skeptical', 'relieved', 'sad',
] as const
export type FaceExpression = typeof faceExpressions[number]
export type FacePose = FaceExpression | 'sleepy' | 'thinking' | 'focused' | 'attentive' | 'queued' | 'organizing' | 'paused' | 'connecting' | 'input' | 'error'

export type Eye = {
  x: number
  y: number
  angle: number
  radius: number
  length: number
  arc: number
  arcWidth: number
  arcBend: number
  arcRadius: number
  heart: number
}

type FaceSymbol = {blend: number; alert: number; phase: number}
type FaceCue = {kind: 'dots' | 'alert'; key: number}
type Gaze = {x: number; y: number}

export type FaceFrame = {
  left: Eye
  right: Eye
  lookX: number
  lookY: number
  x: number
  y: number
  roll: number
  scaleX: number
  scaleY: number
  taper: number
  symbol: FaceSymbol
}

const noSymbol: FaceSymbol = {blend: 0, alert: 0, phase: 0}
const cueMorph = 320
const cueHold = 420
const cueDuration = 2 * cueMorph + cueHold

const clamp = (value: number) => Math.max(0, Math.min(1, value))
const ease = (value: number) => {
  const t = clamp(value)
  return t * t * (3 - 2 * t)
}
const quick = (value: number) => 1 - (1 - clamp(value)) ** 3
const mix = (a: number, b: number, t: number) => a + (b - a) * t
const randomBetween = (min: number, max: number) => min + Math.random() * (max - min)

export function pointerGaze(dx: number, dy: number): Gaze {
  const distance = Math.max(160, Math.hypot(dx, dy))
  return {x: 9 * (dx / distance), y: 7 * (dy / distance)}
}

function neutralEye({x, y, width, height}: typeof faceGeometry.left | typeof faceGeometry.right): Eye {
  return {x, y, angle: faceGeometry.eyeAngle, radius: width, length: height - width,
    arc: 0, arcWidth: 6.5, arcBend: 0, arcRadius: faceGeometry.closedEyeRadius, heart: 0}
}

function arc(eye: Eye, width: number, bend: number, radius: number) {
  eye.arc = 1
  eye.arcWidth = width
  eye.arcBend = bend
  eye.arcRadius = radius
}

export function faceFrame(pose: FacePose): FaceFrame {
  const frame: FaceFrame = {
    left: neutralEye(faceGeometry.left), right: neutralEye(faceGeometry.right), lookX: 0, lookY: 0,
    x: 0, y: 0, roll: 0, scaleX: 1, scaleY: 1, taper: 0, symbol: noSymbol,
  }
  const {left, right} = frame
  switch (pose) {
    case 'happy':
      arc(left, 7.4, -3.2, 2.7)
      arc(right, 7.4, -3.2, 2.7)
      frame.lookY = -1.5
      break
    case 'shy':
      left.radius = right.radius = 4.7
      left.length = right.length = 3.8
      frame.lookX = -4.2
      frame.lookY = 4.6
      frame.y = 1.1
      frame.roll = -3
      break
    case 'surprised':
      Object.assign(left, {x: faceGeometry.center - 23, y: 51, angle: -6, radius: 16.5, length: 1.7})
      Object.assign(right, {x: faceGeometry.center + 23, y: 49, angle: -6, radius: 16.5, length: 1.7})
      break
    case 'wink':
      arc(right, 5.6, -1.7, 1.9)
      break
    case 'concerned':
    case 'error':
      Object.assign(left, {radius: 5.3, length: 3.9, angle: -26})
      Object.assign(right, {radius: 4.25, length: 3.1, angle: 9})
      frame.lookX = -.65
      frame.lookY = pose === 'error' ? 4 : 2.2
      frame.y = pose === 'error' ? 2 : 0
      break
    case 'love':
      Object.assign(left, {heart: 1, radius: 7.8, length: .5, angle: -8})
      Object.assign(right, {heart: 1, radius: 7.8, length: .5, angle: -8})
      break
    case 'affirm':
      left.length = right.length = 3.7
      frame.lookY = 1
      break
    case 'curious':
      left.length = 6.7
      right.length = 4.2
      frame.lookX = 3.6
      frame.lookY = -1.8
      frame.x = 1.8
      frame.roll = 3.5
      break
    case 'refuse':
      Object.assign(left, {radius: 2.5, length: 4.9, angle: 88})
      Object.assign(right, {radius: 2.5, length: 4.9, angle: -88})
      frame.lookY = 1
      break
    case 'laugh':
      arc(left, 8.8, -5.4, 3.2)
      arc(right, 8.8, -5.4, 3.2)
      frame.lookY = -1
      break
    case 'skeptical':
      Object.assign(left, {radius: 5.6, length: 6.8, angle: -8})
      Object.assign(right, {radius: 2.45, length: 6.5, angle: -86, y: right.y - 1.5})
      frame.lookX = -3.2
      frame.x = 1.5
      frame.roll = -4
      break
    case 'relieved':
      arc(left, 6.8, 2.7, 1.8)
      arc(right, 6.8, 2.7, 1.8)
      frame.lookY = 3.4
      break
    case 'sad':
      Object.assign(left, {radius: 4.8, length: 4.7, angle: 24})
      Object.assign(right, {radius: 4.8, length: 4.7, angle: -28})
      frame.lookY = 4.5
      frame.y = 3.2
      break
    case 'sleepy':
      arc(left, 5.7, 1.1, 1.65)
      arc(right, 5.7, 1.1, 1.65)
      frame.lookY = 3
      frame.y = 2
      break
    case 'thinking':
      left.length = right.length = 4.5
      frame.lookX = -1
      frame.lookY = -3
      break
    case 'focused':
      left.length = right.length = 2
      left.angle += 9
      right.angle -= 9
      break
    case 'attentive':
    case 'input':
      left.length = right.length = 7.05
      frame.lookY = -2
      break
    case 'queued':
      left.length = right.length = 5
      left.y -= 1.5
      right.y += 1.5
      break
    case 'organizing':
      left.length = right.length = 3.4
      frame.lookY = 1
      break
    case 'paused':
      Object.assign(left, {radius: 3, length: 3.5, angle: 88})
      Object.assign(right, {radius: 3, length: 3.5, angle: -88})
      break
    case 'connecting':
      left.length = right.length = 3.9
      break
  }
  return frame
}

function blendEye(a: Eye, b: Eye, t: number): Eye {
  return {
    x: mix(a.x, b.x, t), y: mix(a.y, b.y, t), angle: mix(a.angle, b.angle, t),
    radius: mix(a.radius, b.radius, t), length: mix(a.length, b.length, t), heart: mix(a.heart, b.heart, t),
    arc: mix(a.arc, b.arc, t), arcWidth: mix(a.arcWidth, b.arcWidth, t),
    arcBend: mix(a.arcBend, b.arcBend, t), arcRadius: mix(a.arcRadius, b.arcRadius, t),
  }
}

function blendFrame(a: FaceFrame, b: FaceFrame, eyes: number, head = eyes): FaceFrame {
  return {
    left: blendEye(a.left, b.left, eyes), right: blendEye(a.right, b.right, eyes),
    lookX: mix(a.lookX, b.lookX, eyes), lookY: mix(a.lookY, b.lookY, eyes),
    x: mix(a.x, b.x, head), y: mix(a.y, b.y, head), roll: mix(a.roll, b.roll, head),
    scaleX: mix(a.scaleX, b.scaleX, head), scaleY: mix(a.scaleY, b.scaleY, head),
    taper: mix(a.taper, b.taper, head), symbol: noSymbol,
  }
}

function pulse(time: number, start: number, peak: number, end: number): number {
  return time < peak ? quick((time - start) / (peak - start)) : 1 - ease((time - peak) / (end - peak))
}

function squash(frame: FaceFrame, height: number, taper: number) {
  frame.scaleY *= height
  frame.scaleX /= Math.sqrt(height)
  frame.taper += taper
}

function blinkAmount(time: number): number {
  return ease(time / 65) * (1 - ease((time - 90) / 130))
}

function blink(frame: FaceFrame, amount: number) {
  if (amount === 0) return
  for (const eye of [frame.left, frame.right]) {
    if (eye.arc > 0 || eye.heart > .05) continue
    eye.radius = mix(eye.radius, 1.45, amount)
    eye.length = mix(eye.length, .28, amount)
  }
}

const lead: Partial<Record<FacePose, {eyes: number; headDelay: number; head: number}>> = {
  happy: {eyes: 185, headDelay: 45, head: 210},
  shy: {eyes: 155, headDelay: 115, head: 300},
  wink: {eyes: 105, headDelay: 45, head: 170},
  concerned: {eyes: 235, headDelay: 90, head: 280},
  love: {eyes: 255, headDelay: 55, head: 220},
  curious: {eyes: 145, headDelay: 105, head: 295},
  laugh: {eyes: 160, headDelay: 45, head: 210},
  skeptical: {eyes: 220, headDelay: 70, head: 330},
  relieved: {eyes: 495, headDelay: 70, head: 460},
  sad: {eyes: 430, headDelay: 65, head: 590},
  sleepy: {eyes: 420, headDelay: 20, head: 400},
}
const defaultLead = {eyes: 175, headDelay: 0, head: 240}

function surprise(from: FaceFrame, stable: FaceFrame, time: number): FaceFrame {
  if (time >= 750) return stable
  const compressed = faceFrame('gentle')
  for (const eye of [compressed.left, compressed.right]) {
    eye.radius = 3
    eye.length = .35
    eye.y += 2.5
  }
  compressed.y = 4
  squash(compressed, .89, .12)
  if (time <= 130) return blendFrame(from, compressed, quick(time / 130))

  const lifted = blendFrame(stable, stable, 1)
  lifted.left.radius = lifted.right.radius = 17
  lifted.left.length = lifted.right.length = 2
  lifted.y = -3.7
  squash(lifted, 1.075, -.09)
  if (time <= 280) return blendFrame(compressed, lifted, quick((time - 130) / 150))

  const phase = (time - 280) / 470
  const rebound = Math.cos(phase * 2.4 * Math.PI) * Math.exp(-4.6 * phase) * (1 - ease((phase - .72) / .28))
  return blendFrame(stable, lifted, rebound)
}

function samplePose(pose: FacePose, from: FaceFrame, time: number, react: boolean, waking: boolean, resume: boolean): FaceFrame {
  const stable = faceFrame(pose)
  if (time === 0) return {...from, symbol: noSymbol}
  if (!resume && pose === 'surprised') return surprise(from, stable, time)
  const timing = lead[pose] ?? defaultLead
  const slow = pose === 'relieved' || pose === 'sad' || pose === 'sleepy'
  const head = (time - timing.headDelay) / timing.head
  const frame = resume ? stable : blendFrame(from, stable, (slow ? ease : quick)(time / timing.eyes), (slow ? ease : quick)(head))

  // Returning to the same pose resumes its ambient motion from the visible still.
  const entry = resume ? Infinity : time
  switch (pose) {
    case 'gentle':
      if (react) {
        frame.lookY -= 3.4 * pulse(entry, 25, 165, 700)
        blink(frame, blinkAmount(entry - 225))
      } else {
        frame.y += 1.05 * Math.sin(time / 820)
      }
      break
    case 'happy': {
      const press = pulse(entry, 55, 145, 250)
      const lift = pulse(entry, 160, 305, 690)
      frame.y += 3.2 * press - 5 * lift
      squash(frame, 1 - .085 * press + .065 * lift, .13 * press - .1 * lift)
      break
    }
    case 'shy': {
      const tuck = pulse(entry, 130, 370, 940)
      frame.x -= 2.4 * tuck
      frame.roll -= 2.5 * tuck
      frame.y += 2.2 * tuck
      squash(frame, 1 - .06 * tuck, .08 * tuck)
      break
    }
    case 'wink': {
      if (entry > 165 && !resume) frame.right = blendEye(stable.right, neutralEye(faceGeometry.right), ease((entry - 165) / 190))
      const lean = pulse(entry, 50, 155, 430)
      frame.x += 1.9 * lean
      frame.roll += 3 * lean
      break
    }
    case 'concerned': {
      const lean = pulse(entry, 110, 360, 780)
      frame.x += 1.6 * lean
      frame.y += 1.4 * lean
      frame.roll += 2.2 * lean
      frame.scaleX *= 1 + .037 * lean
      frame.scaleY *= 1 + .037 * lean
      break
    }
    case 'love': {
      const lift = pulse(entry, 90, 290, 690)
      frame.y -= 4.5 * lift
      frame.roll += 1.9 * lift
      squash(frame, 1 + .065 * lift, -.095 * lift)
      break
    }
    case 'affirm': {
      const nod = pulse(entry, 70, 230, 610)
      frame.y += 5.2 * nod
      frame.lookY += 1.9 * nod
      squash(frame, 1 - .075 * nod, .07 * nod)
      break
    }
    case 'curious': {
      const lean = pulse(entry, 115, 375, 900)
      frame.x += 2.1 * lean
      frame.roll += 2.5 * lean
      break
    }
    case 'refuse': {
      const shake = pulse(entry, 45, 190, 330) - .87 * pulse(entry, 260, 430, 690)
      frame.x -= 5.7 * shake
      frame.lookX += 2.5 * shake
      frame.roll -= 5.2 * shake
      break
    }
    case 'laugh': {
      const first = pulse(entry, 45, 155, 255)
      const second = .83 * pulse(entry, 240, 345, 510)
      const lift = pulse(entry, 480, 565, 730)
      frame.x += 1.4 * (first - second)
      frame.roll += 2.4 * (first - second)
      frame.y += 3.6 * (first + second) - 1.6 * lift
      squash(frame, 1 - .11 * (first + second) + .04 * lift, .115 * (first + second) - .05 * lift)
      break
    }
    case 'skeptical': {
      const lean = pulse(entry, 115, 300, 835)
      frame.x += 1.9 * lean
      frame.roll -= 2.2 * lean
      squash(frame, 1 - .035 * lean, .045 * lean)
      break
    }
    case 'relieved': {
      const easeDown = pulse(entry, 105, 455, 1070)
      frame.y += 4.2 * easeDown
      squash(frame, 1 - .082 * easeDown, .1 * easeDown)
      break
    }
    case 'error':
      frame.y += 1.9 * pulse(entry, 60, 315, 690)
      break
    case 'sleepy':
      frame.y += 1.55 * Math.sin(time / 950)
      break
    case 'attentive':
      frame.y += Math.sin(time / 800)
      break
    case 'queued':
    case 'input': {
      const wave = 3.25 * Math.sin(time / (pose === 'input' ? 330 : 520))
      frame.left.y += wave
      frame.right.y -= wave
      break
    }
    case 'thinking': {
      const glance = pulse(time % 3800, 75, 575, 1550)
      frame.lookX -= 2.1 * glance
      frame.lookY -= 2.7 * glance
      break
    }
    case 'organizing': {
      const gather = (1 - Math.cos(time / 480)) * 2
      frame.left.x += gather
      frame.right.x -= gather
      break
    }
    case 'connecting': {
      const timeInCycle = (time + 3600 - cueDuration) % 3600
      blink(frame, Math.max(blinkAmount(timeInCycle), blinkAmount(timeInCycle - 330)))
      break
    }
  }
  if (waking) {
    const lift = pulse(entry, 15, 260, 640)
    frame.y -= 3.8 * lift
    squash(frame, 1 + .044 * lift, -.055 * lift)
  }
  return frame
}

type CueTransition = {from: FaceSymbol; started: number; kind?: FaceCue['kind']}

function sampleCue({from, started, kind}: CueTransition, now: number): FaceSymbol {
  const elapsed = now - started
  const phase = from.phase + elapsed
  if (!kind) return {blend: from.blend * (1 - ease(elapsed / cueMorph)), alert: from.alert, phase}
  const alert = kind === 'alert' ? 1 : 0
  const enter = ease(elapsed / cueMorph)
  if (elapsed < cueMorph) {
    return {blend: mix(from.blend, 1, enter), alert: from.blend > 0 ? mix(from.alert, alert, enter) : alert, phase}
  }
  return {blend: 1 - ease((elapsed - cueMorph - cueHold) / cueMorph), alert, phase}
}

export type FaceMotionTarget = {
  pose: FacePose
  fallback: FacePose
  key?: string
  expiresAt?: number
  animated: boolean
  cue?: FaceCue
}

export class FaceMotion {
  private target?: FaceMotionTarget
  private current = faceFrame('gentle')
  private from = this.current
  private started = 0
  private frame = 0
  private blinkAt = Infinity
  private blinkStarted = -Infinity
  private doubleBlink = false
  private glanceAt = Infinity
  private glanceStarted = -Infinity
  private glanceDirection = 1
  private gazeX = 0
  private gazeY = 0
  private gazeAt = 0
  private followingPointer = false
  private waking = false
  private resuming = false
  private cue?: CueTransition
  private latestCueKey = -Infinity

  constructor(
    private paint: (frame: FaceFrame) => void,
    private setRunning?: (running: boolean) => void,
    private pointerTarget?: () => Gaze | undefined,
  ) {}

  update(target: FaceMotionTarget) {
    const previous = this.target
    this.target = target
    const freshCue = target.cue && target.cue.key > this.latestCueKey ? target.cue : undefined
    if (freshCue) this.latestCueKey = freshCue.key
    if (!target.animated) {
      this.stop()
      this.cue = undefined
      this.render(faceFrame(target.expiresAt !== undefined && target.expiresAt <= Date.now() ? target.fallback : target.pose))
      return
    }
    const now = performance.now()
    const poseChanged = !previous?.animated || previous.pose !== target.pose || previous.key !== target.key
    if (poseChanged) {
      this.from = this.current
      this.started = now
      this.waking = previous?.pose === 'sleepy'
      this.resuming = !!previous && !previous.animated && previous.pose === target.pose && previous.key === target.key
      this.blinkAt = this.started + randomBetween(3000, 6000)
      this.blinkStarted = -Infinity
      this.glanceAt = this.started + randomBetween(8000, 14000)
      this.resetGaze(now)
    }
    if (previous?.animated && freshCue) {
      const from = this.current.symbol.blend > 0 ? this.current.symbol : noSymbol
      this.cue = {from, started: now, kind: freshCue.kind}
    } else if (previous?.cue && !target.cue) {
      const from = this.current.symbol
      this.cue = from.blend > 0 ? {from, started: now} : undefined
    }
    if (target.pose === 'paused' && !poseChanged && !this.cue && !this.frame) return
    if (!this.frame) {
      this.setRunning?.(true)
      this.frame = requestAnimationFrame(this.draw)
    }
  }

  stop() {
    if (this.frame) cancelAnimationFrame(this.frame)
    this.frame = 0
    this.resetGaze(performance.now())
    this.setRunning?.(false)
  }

  private draw = () => {
    const target = this.target
    if (!target?.animated) return
    const now = performance.now()
    const elapsed = now - this.started
    const reaction = target.key !== undefined
    let frame = samplePose(target.pose, this.from, elapsed, reaction, this.waking, this.resuming)
    const canBlink = !reaction && !['sleepy', 'paused', 'connecting', 'wink'].includes(target.pose) && elapsed > 800
    if (canBlink && now >= this.blinkAt) {
      this.blinkStarted = now
      this.doubleBlink = Math.random() < .15
      this.blinkAt = now + (target.pose === 'focused' ? randomBetween(5000, 8000) : randomBetween(3000, 6000))
    }
    if (canBlink) {
      const t = now - this.blinkStarted
      blink(frame, Math.max(blinkAmount(t), this.doubleBlink ? blinkAmount(t - 330) : 0))
    }
    if (target.pose === 'gentle' && !reaction) this.updateGaze(frame, now)
    if (target.expiresAt !== undefined) {
      const remaining = target.expiresAt - Date.now()
      if (remaining < 180) frame = blendFrame(frame, faceFrame(target.fallback), ease(1 - remaining / 180))
    }
    if (this.cue) {
      const duration = this.cue.kind ? cueDuration : cueMorph
      if (now - this.cue.started < duration) frame.symbol = sampleCue(this.cue, now)
      else this.cue = undefined
    }
    this.render(frame)
    if (target.pose === 'paused' && (this.resuming || elapsed >= defaultLead.head) && !this.cue) {
      this.stop()
      return
    }
    this.frame = requestAnimationFrame(this.draw)
  }

  private resetGaze(now: number) {
    this.gazeX = this.gazeY = 0
    this.gazeAt = now
    this.followingPointer = false
    this.glanceStarted = -Infinity
  }

  private updateGaze(frame: FaceFrame, now: number) {
    const pointer = this.pointerTarget?.()
    if (pointer || this.followingPointer) {
      const amount = 1 - Math.exp(-Math.max(0, now - this.gazeAt) / 90)
      this.gazeX = mix(this.gazeX, pointer?.x ?? 0, amount)
      this.gazeY = mix(this.gazeY, pointer?.y ?? 0, amount)
      this.followingPointer = true
      if (!pointer && Math.hypot(this.gazeX, this.gazeY) < .025) {
        this.resetGaze(now)
        this.glanceAt = now + randomBetween(8000, 14000)
      }
    } else {
      if (now >= this.glanceAt) {
        this.glanceStarted = now
        this.glanceDirection = Math.random() < .5 ? -1 : 1
        this.glanceAt = now + randomBetween(8000, 14000)
      }
      const t = now - this.glanceStarted
      this.gazeX = 4.5 * this.glanceDirection * ease(t / 190) * (1 - ease((t - 400) / 250))
    }
    this.gazeAt = now
    frame.lookX += this.gazeX
    frame.lookY += this.gazeY
  }

  private render(frame: FaceFrame) {
    this.current = frame
    this.paint(frame)
  }
}
