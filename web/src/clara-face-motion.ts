export const faceExpressions = ['gentle', 'happy', 'shy', 'surprised', 'wink', 'concerned', 'love', 'affirm', 'curious', 'refuse'] as const
export type FaceExpression = typeof faceExpressions[number]
export type FacePose = FaceExpression | 'sleepy' | 'thinking' | 'focused' | 'attentive' | 'queued' | 'organizing' | 'paused' | 'connecting' | 'error' | 'input'

type Eye = {
  x: number
  y: number
  width: number
  height: number
  bend: number
  tilt: number
  heart: number
  closed: number
}

export type FaceFrame = {
  left: Eye
  right: Eye
  mouth: Eye
  mouthOpacity: number
  cheeks: number
  lookX: number
  lookY: number
  x: number
  y: number
  roll: number
  side: number
  scaleX: number
  scaleY: number
}

const clamp = (value: number) => Math.max(0, Math.min(1, value))
const ease = (value: number) => {
  const t = clamp(value)
  return t * t * (3 - 2 * t)
}
const mix = (a: number, b: number, t: number) => a + (b - a) * t
const randomBetween = (min: number, max: number) => min + Math.random() * (max - min)

function eye(x: number, y = 73): Eye {
  return {x, y, width: 9.6, height: 15, bend: 0, tilt: 0, heart: 0, closed: 0}
}

export function faceFrame(pose: FacePose): FaceFrame {
  const frame: FaceFrame = {
    left: eye(32), right: eye(96), mouth: {...eye(64, 98), width: 5.2, height: 1.6, bend: 3.3, closed: 1},
    mouthOpacity: 0, cheeks: .7, lookX: 0, lookY: 0, x: 0, y: 0, roll: 0, side: 0, scaleX: 1, scaleY: 1,
  }
  const {left, right, mouth} = frame
  switch (pose) {
    case 'happy':
      left.height = right.height = 12.8
      left.bend = right.bend = -1.2
      left.width = right.width = 10.2
      frame.cheeks = frame.mouthOpacity = 1
      break
    case 'shy':
      left.height = right.height = 10
      frame.lookX = -1
      frame.lookY = 3
      frame.cheeks = 1
      frame.mouthOpacity = .8
      mouth.width = 3.6
      mouth.bend = 2
      break
    case 'surprised':
      left.width = right.width = 10.8
      left.height = right.height = 17.5
      left.y = right.y = 75
      frame.lookY = -1
      frame.mouthOpacity = 1
      mouth.width = 3.7
      mouth.height = 4.8
      mouth.bend = 0
      mouth.closed = 0
      break
    case 'wink':
      closeEye(right, 1, -3.5)
      frame.mouthOpacity = .8
      frame.cheeks = .9
      break
    case 'concerned':
    case 'error':
      left.height = right.height = 10.5
      left.tilt = -3.6
      right.tilt = 3.6
      frame.lookY = pose === 'error' ? 4 : 2
      frame.y = pose === 'error' ? 2 : 0
      frame.mouthOpacity = .85
      mouth.width = 3.6
      mouth.bend = -2.5
      break
    case 'love':
      left.heart = right.heart = 1
      left.width = right.width = 11.5
      left.height = right.height = 12
      left.y = right.y = 75
      frame.cheeks = frame.mouthOpacity = 1
      break
    case 'affirm':
      left.height = right.height = 12
      frame.mouthOpacity = .9
      break
    case 'curious':
      left.height = 13.5
      right.height = 12.5
      frame.mouthOpacity = .7
      mouth.width = 2.4
      mouth.height = 2.6
      mouth.bend = 0
      mouth.closed = 0
      break
    case 'refuse':
      left.height = right.height = 7
      left.tilt = 1
      right.tilt = -1
      frame.lookY = 1
      frame.mouthOpacity = .9
      mouth.width = 3.8
      mouth.height = .9
      mouth.bend = 0
      break
    case 'sleepy':
      closeEye(left, 1, 3.5)
      closeEye(right, 1, 3.5)
      frame.lookY = 3
      frame.y = 2
      break
    case 'thinking':
      left.height = right.height = 13
      break
    case 'focused':
      left.height = right.height = 9
      left.tilt = 1
      right.tilt = -1
      break
    case 'attentive':
    case 'input':
      left.height = right.height = 17
      frame.lookY = -2
      break
    case 'queued':
      left.height = right.height = 14
      break
    case 'organizing':
      left.height = right.height = 11
      frame.lookY = 1
      break
    case 'paused':
      left.height = right.height = 6
      left.bend = right.bend = 1
      break
    case 'connecting':
      left.height = right.height = 12
      break
  }
  return frame
}

function blendEye(a: Eye, b: Eye, t: number): Eye {
  return {
    x: mix(a.x, b.x, t), y: mix(a.y, b.y, t), width: mix(a.width, b.width, t),
    height: mix(a.height, b.height, t), bend: mix(a.bend, b.bend, t),
    tilt: mix(a.tilt, b.tilt, t), heart: mix(a.heart, b.heart, t), closed: mix(a.closed, b.closed, t),
  }
}

function blendFrame(a: FaceFrame, b: FaceFrame, t: number): FaceFrame {
  return {
    left: blendEye(a.left, b.left, t), right: blendEye(a.right, b.right, t), mouth: blendEye(a.mouth, b.mouth, t),
    mouthOpacity: mix(a.mouthOpacity, b.mouthOpacity, t), cheeks: mix(a.cheeks, b.cheeks, t),
    lookX: mix(a.lookX, b.lookX, t), lookY: mix(a.lookY, b.lookY, t), y: mix(a.y, b.y, t),
    x: mix(a.x, b.x, t), roll: mix(a.roll, b.roll, t), side: mix(a.side, b.side, t),
    scaleX: mix(a.scaleX, b.scaleX, t), scaleY: mix(a.scaleY, b.scaleY, t),
  }
}

// Split each cubic in half so the eyes can morph to the same eight-segment outline as a rounded lid.
function splitCubics(points: number[]): number[] {
  const result = points.slice(0, 2)
  for (let i = 0; i < points.length - 2; i += 6) {
    const halves = [[], []] as [number[], number[]]
    for (let axis = 0; axis < 2; axis++) {
      const [a, b, c, d] = [0, 2, 4, 6].map(offset => points[i + offset + axis])
      const ab = (a + b) / 2
      const bc = (b + c) / 2
      const cd = (c + d) / 2
      const left = (ab + bc) / 2
      const right = (bc + cd) / 2
      halves[axis] = [ab, left, (left + right) / 2, right, cd, d]
    }
    for (let j = 0; j < 6; j++) result.push(halves[0][j], halves[1][j])
  }
  return result
}

const oval = splitCubics([0, -1, .552, -1, 1, -.552, 1, 0, 1, .552, .552, 1, 0, 1, -.552, 1, -1, .552, -1, 0, -1, -.552, -.552, -1, 0, -1])
const heart = splitCubics([0, -.45, .7, -1.5, 1.3, -.55, 1, -.05, .7, .45, .25, .72, 0, 1, -.25, .72, -.7, .45, -1, -.05, -1.3, -.55, -.7, -1.5, 0, -.45])

function lidPoints(shape: Eye) {
  const r = Math.min(shape.height, 2)
  const cap = r * .552
  const w = shape.width - r
  const third = w / 3
  const bend = shape.bend
  return [
    0, bend - r,
    third, bend - r, 2 * third, -r, w, -r,
    w + cap, -r, w + r, -cap, w + r, 0,
    w + r, cap, w + cap, r, w, r,
    2 * third, r, third, bend + r, 0, bend + r,
    -third, bend + r, -2 * third, r, -w, r,
    -w - cap, r, -w - r, cap, -w - r, 0,
    -w - r, -cap, -w - cap, -r, -w, -r,
    -2 * third, -r, -third, bend - r, 0, bend - r,
  ]
}

export function eyePath(shape: Eye): string {
  const lid = shape.closed > 0 ? lidPoints(shape) : undefined
  let path = 'M'
  for (let i = 0; i < oval.length; i += 2) {
    const x = mix(oval[i], heart[i], shape.heart)
    const y = mix(oval[i + 1], heart[i + 1], shape.heart)
    const dx = lid ? mix(x * shape.width, lid[i], shape.closed) : x * shape.width
    const dy = y * shape.height + shape.bend * (1 - x * x)
    const curvedY = lid ? mix(dy, lid[i + 1], shape.closed) : dy
    if (i > 0) path += i % 6 === 2 ? 'C' : ' '
    path += `${(shape.x + dx).toFixed(2)} ${(shape.y + curvedY + shape.tilt * dx / shape.width).toFixed(2)}`
  }
  return path + 'Z'
}

function track(time: number, stops: readonly (readonly [number, number])[]): number {
  for (let i = 1; i < stops.length; i++) {
    if (time <= stops[i][0]) {
      const [start, a] = stops[i - 1]
      const [end, b] = stops[i]
      return mix(a, b, ease((time - start) / (end - start)))
    }
  }
  return stops.at(-1)![1]
}

function blinkAmount(time: number): number {
  return track(time, [[0, 0], [70, 1], [110, 1], [240, 0]])
}

function closeEye(shape: Eye, amount: number, bend: number) {
  shape.height = mix(shape.height, 1.8, amount)
  shape.bend = mix(shape.bend, bend, amount)
  shape.closed = amount
}

function blink(frame: FaceFrame, amount: number) {
  if (amount === 0) return
  for (const shape of [frame.left, frame.right]) {
    if (shape.closed === 0 && shape.heart < .05) closeEye(shape, amount, 2.6)
  }
}

function motionFrame(pose: FacePose, elapsed: number): FaceFrame {
  const frame = faceFrame(pose)
  if (pose === 'love' && elapsed > 900) {
    const smile = faceFrame('happy')
    frame.left = blendEye(frame.left, smile.left, ease((elapsed - 900) / 350))
    frame.right = blendEye(frame.right, smile.right, ease((elapsed - 900) / 350))
  }
  if (pose === 'wink' && elapsed > 320) {
    frame.right = blendEye(frame.right, eye(96), ease((elapsed - 320) / 220))
  }
  if (['happy', 'love', 'wink'].includes(pose)) {
    frame.y += track(elapsed, [[0, 0], [150, 2], [340, -5], [550, .8], [700, 0]])
    frame.scaleX = track(elapsed, [[0, 1], [150, 1.045], [340, .98], [550, 1.01], [700, 1]])
    frame.scaleY = track(elapsed, [[0, 1], [150, .94], [340, 1.04], [550, .99], [700, 1]])
  }
  if (pose === 'happy') {
    const lift = track(elapsed, [[0, 0], [120, 0], [340, 1], [700, 0]])
    frame.x = 2 * lift
    frame.roll = 4 * lift
  }
  if (pose === 'curious') {
    frame.lookX = track(elapsed, [[0, 0], [150, 3.5], [570, 3.5], [900, 0]])
    const peek = track(elapsed, [[0, 0], [135, 0], [370, 1], [575, 1], [1000, 0]])
    frame.x = 4.8 * peek
    frame.roll = 6 * peek
    frame.side = peek
  }
  if (pose === 'shy') {
    const tuck = track(elapsed, [[0, 0], [320, 1], [515, 1], [900, 0]])
    frame.x = -3.5 * tuck
    frame.y = 1.5 * tuck
    frame.roll = -4 * tuck
    frame.side = -.55 * tuck
  }
  if (pose === 'wink') {
    const tilt = track(elapsed, [[0, 0], [250, 1], [640, 0]])
    frame.x = 1.6 * tilt
    frame.roll = 3 * tilt
  }
  if (pose === 'surprised') {
    const scale = track(elapsed, [[0, 1], [220, 1.085], [520, 1]])
    frame.left.height *= scale
    frame.right.height *= scale
    frame.y = track(elapsed, [[0, 0], [220, -3], [520, 0]])
  }
  if (pose === 'affirm') {
    frame.y = track(elapsed, [[0, 0], [220, 5], [460, -2], [700, 0]])
    frame.scaleY = track(elapsed, [[0, 1], [220, .94], [460, 1.02], [700, 1]])
  }
  if (pose === 'refuse') {
    frame.lookX = track(elapsed, [[0, 0], [145, -3.5], [455, 3.5], [710, 0]])
    const shake = track(elapsed, [[0, 0], [60, 0], [230, -1], [540, 1], [800, 0]])
    frame.x = 6 * shake
    frame.roll = 3 * shake
    frame.side = .65 * shake
  }
  if (pose === 'error') frame.y += track(elapsed, [[0, -2], [320, 3], [700, 0]])
  if (['gentle', 'attentive', 'queued', 'sleepy'].includes(pose)) {
    frame.y += Math.sin(elapsed / (pose === 'sleepy' ? 950 : 800)) * (pose === 'sleepy' ? 1.6 : 1.2)
  }
  if (pose === 'queued' || pose === 'input') {
    const wave = Math.sin(elapsed / (pose === 'input' ? 330 : 520)) * 3.5
    frame.left.y += wave
    frame.right.y -= wave
  }
  if (pose === 'thinking') {
    const glance = track(elapsed % 3800, [[0, 0], [550, 1], [1100, 1], [1550, 0], [3800, 0]])
    frame.lookX = -3 * glance
    frame.lookY = -5 * glance
  }
  if (pose === 'organizing') {
    const gather = (1 - Math.cos(elapsed / 480)) * 2
    frame.left.x += gather
    frame.right.x -= gather
  }
  if (pose === 'connecting') {
    const t = elapsed % 3600
    blink(frame, t <= 240 ? blinkAmount(t) : t >= 330 && t <= 570 ? blinkAmount(t - 330) : 0)
  }
  return frame
}

export type FaceMotionTarget = {
  pose: FacePose
  fallback: FacePose
  key?: string
  expiresAt?: number
  animated: boolean
}

export class FaceMotion {
  private body: SVGGElement
  private gaze: SVGGElement
  private left: SVGPathElement
  private right: SVGPathElement
  private mouth: SVGPathElement
  private cheeks: SVGGElement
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
  private waking = false

  constructor(private root: HTMLElement) {
    this.body = root.querySelector('.clara-face-body')!
    this.gaze = root.querySelector('.clara-face-gaze')!
    this.left = root.querySelector('.clara-face-eye-left')!
    this.right = root.querySelector('.clara-face-eye-right')!
    this.mouth = root.querySelector('.clara-face-mouth')!
    this.cheeks = root.querySelector('.clara-face-cheeks')!
  }

  update(target: FaceMotionTarget) {
    const previous = this.target
    this.target = target
    if (!target.animated) {
      this.stop()
      this.paint(faceFrame(target.pose))
      return
    }
    if (!previous?.animated || previous.pose !== target.pose || previous.key !== target.key) {
      this.from = this.current
      this.started = Date.now()
      this.waking = previous?.pose === 'sleepy'
      this.blinkAt = this.started + randomBetween(3000, 6000)
      this.blinkStarted = -Infinity
      this.glanceAt = this.started + randomBetween(8000, 14000)
      this.glanceStarted = -Infinity
    }
    if (!this.frame) {
      this.root.dataset.animation = 'running'
      this.frame = requestAnimationFrame(this.draw)
    }
  }

  stop() {
    cancelAnimationFrame(this.frame)
    this.frame = 0
    this.root.dataset.animation = 'idle'
  }

  private draw = () => {
    const target = this.target
    if (!target?.animated) return
    const now = Date.now()
    const elapsed = now - this.started
    const transition = target.pose === 'sleepy' || this.waking ? 420 : 200
    let frame = blendFrame(this.from, motionFrame(target.pose, elapsed), ease(elapsed / transition))
    if (this.waking && elapsed < 700) {
      frame.y += track(elapsed, [[0, 0], [340, -4], [700, 0]])
      frame.scaleY *= track(elapsed, [[0, 1], [340, 1.04], [700, 1]])
    }
    const canBlink = !['sleepy', 'paused', 'connecting'].includes(target.pose) && elapsed > 800
    if (canBlink && now >= this.blinkAt) {
      this.blinkStarted = now
      this.doubleBlink = Math.random() < .15
      this.blinkAt = now + (target.pose === 'focused' ? randomBetween(5000, 8000) : randomBetween(3000, 6000))
    }
    if (canBlink) {
      const t = now - this.blinkStarted
      blink(frame, t <= 240 ? blinkAmount(t) : this.doubleBlink && t >= 330 && t <= 570 ? blinkAmount(t - 330) : 0)
    }
    if (target.pose === 'gentle' && !target.key) {
      if (now >= this.glanceAt) {
        this.glanceStarted = now
        this.glanceDirection = Math.random() < .5 ? -1 : 1
        this.glanceAt = now + randomBetween(8000, 14000)
      }
      frame.lookX += this.glanceDirection * track(now - this.glanceStarted, [[0, 0], [190, 4.5], [400, 4.5], [650, 0]])
    }
    if (target.expiresAt !== undefined && now >= target.expiresAt - 180) {
      frame = blendFrame(frame, faceFrame(target.fallback), ease((now - target.expiresAt + 180) / 180))
    }
    this.paint(frame)
    if (target.pose === 'paused' && elapsed >= transition) {
      this.stop()
      return
    }
    this.frame = requestAnimationFrame(this.draw)
  }

  private paint(frame: FaceFrame) {
    this.current = frame
    this.body.setAttribute('transform', `translate(${(64 + frame.x).toFixed(3)} ${(78 + frame.y).toFixed(3)}) rotate(${frame.roll.toFixed(3)}) scale(${frame.scaleX.toFixed(4)} ${frame.scaleY.toFixed(4)}) translate(-64 -78)`)
    this.gaze.setAttribute('transform', `translate(${frame.lookX.toFixed(3)} ${frame.lookY.toFixed(3)})`)
    const left = frame.side > 0 ? {...frame.left, x: frame.left.x + 2.5 * frame.side, width: frame.left.width * (1 - .14 * frame.side)} : frame.left
    const right = frame.side < 0 ? {...frame.right, x: frame.right.x + 2.5 * frame.side, width: frame.right.width * (1 + .14 * frame.side)} : frame.right
    this.left.setAttribute('d', eyePath(left))
    this.right.setAttribute('d', eyePath(right))
    this.mouth.setAttribute('d', eyePath(frame.mouth))
    this.mouth.setAttribute('opacity', frame.mouthOpacity.toFixed(3))
    this.cheeks.setAttribute('opacity', frame.cheeks.toFixed(3))
  }
}
