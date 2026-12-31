import { faceGeometry } from './clara-face-geometry'
import { type Eye, type FaceFrame, noSymbol, type FacePose, faceFrame, neutralEye, type FaceSymbol, type FaceCue } from './face-poses'

export const cueMorph = 320
export const cueHold = 420
export const cueDuration = 2 * cueMorph + cueHold

const clamp = (value: number) => Math.max(0, Math.min(1, value))
export const ease = (value: number) => {
  const t = clamp(value)
  return t * t * (3 - 2 * t)
}

const quick = (value: number) => 1 - (1 - clamp(value)) ** 3
export const mix = (a: number, b: number, t: number) => a + (b - a) * t
function blendEye(a: Eye, b: Eye, t: number): Eye {
  return {
    x: mix(a.x, b.x, t), y: mix(a.y, b.y, t), angle: mix(a.angle, b.angle, t),
    radius: mix(a.radius, b.radius, t), length: mix(a.length, b.length, t), heart: mix(a.heart, b.heart, t),
    arc: mix(a.arc, b.arc, t), arcWidth: mix(a.arcWidth, b.arcWidth, t),
    arcBend: mix(a.arcBend, b.arcBend, t), arcRadius: mix(a.arcRadius, b.arcRadius, t),
  }
}

export function blendFrame(a: FaceFrame, b: FaceFrame, eyes: number, head = eyes): FaceFrame {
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

export function blinkAmount(time: number): number {
  return ease(time / 65) * (1 - ease((time - 90) / 130))
}

export function blink(frame: FaceFrame, amount: number) {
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

export const defaultLead = {eyes: 175, headDelay: 0, head: 240}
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

export function samplePose(pose: FacePose, from: FaceFrame, time: number, react: boolean, waking: boolean, resume: boolean): FaceFrame {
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

export type CueTransition = {from: FaceSymbol; started: number; kind?: FaceCue['kind']}
