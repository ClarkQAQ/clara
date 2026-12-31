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

export type FaceSymbol = {blend: number; alert: number; phase: number}
export type FaceCue = {kind: 'dots' | 'alert'; key: number}
export type Gaze = {x: number; y: number}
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

export const noSymbol: FaceSymbol = {blend: 0, alert: 0, phase: 0}
export function neutralEye({x, y, width, height}: typeof faceGeometry.left | typeof faceGeometry.right): Eye {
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
