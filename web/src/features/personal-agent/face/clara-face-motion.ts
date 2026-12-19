import { type Gaze, type FaceSymbol, type FacePose, type FaceCue, faceFrame, type FaceFrame, noSymbol } from './face-poses'
import { cueDuration, cueMorph, cueHold, type CueTransition, ease, mix, samplePose, blink, blinkAmount, blendFrame, defaultLead } from './face-transitions'

const randomBetween = (min: number, max: number) => min + Math.random() * (max - min)
export function pointerGaze(dx: number, dy: number): Gaze {
  const distance = Math.max(160, Math.hypot(dx, dy))
  return {x: 9 * (dx / distance), y: 7 * (dy / distance)}
}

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
