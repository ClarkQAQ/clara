import {expect, spyOn, test} from 'bun:test'
import {faceGeometry} from './src/clara-face-geometry'
import {FaceMotion, faceExpressions, faceFrame, pointerGaze, type FaceFrame, type FaceMotionTarget} from './src/clara-face-motion'

const idle: FaceMotionTarget = {pose: 'gentle', fallback: 'gentle', animated: true}
const queued: FaceMotionTarget = {pose: 'queued', fallback: 'queued', animated: true, cue: {kind: 'dots', key: 1}}
const error: FaceMotionTarget = {pose: 'error', fallback: 'error', animated: true, cue: {kind: 'alert', key: 2}}

function withAnimation(check: (clock: {
  motion: FaceMotion
  advance: (time: number) => FaceFrame
  pending: () => number
}) => void, pointerTarget?: () => ReturnType<typeof pointerGaze> | undefined) {
  const callbacks = new Map<number, FrameRequestCallback>()
  const request = globalThis.requestAnimationFrame
  const cancel = globalThis.cancelAnimationFrame
  let time = 0
  let sequence = 0
  let current = faceFrame('gentle')
  const monotonicNow = spyOn(performance, 'now').mockImplementation(() => time)
  const wallNow = spyOn(Date, 'now').mockImplementation(() => 1000 + time)
  globalThis.requestAnimationFrame = callback => {
    callbacks.set(++sequence, callback)
    return sequence
  }
  globalThis.cancelAnimationFrame = handle => { callbacks.delete(handle) }
  const motion = new FaceMotion(frame => { current = frame }, undefined, pointerTarget)
  try {
    check({motion, pending: () => callbacks.size, advance(next) {
      time = next
      const frames = [...callbacks.values()]
      callbacks.clear()
      for (const callback of frames) callback(time)
      return current
    }})
  } finally {
    motion.stop()
    globalThis.requestAnimationFrame = request
    globalThis.cancelAnimationFrame = cancel
    monotonicNow.mockRestore()
    wallNow.mockRestore()
  }
}

test('a visible state cue enters, holds and returns to the face without repeating', () => {
  withAnimation(({motion, advance}) => {
    motion.update(idle)
    advance(100)
    motion.update(queued)
    expect(advance(260).symbol).toMatchObject({blend: .5, alert: 0})
    expect(advance(420).symbol.blend).toBe(1)
    expect(advance(840).symbol.blend).toBe(1)
    expect(advance(1000).symbol.blend).toBe(.5)
    expect(advance(1160).symbol.blend).toBe(0)
    motion.update(queued)
    expect(advance(2000).symbol.blend).toBe(0)
  })
})

test('a changed state starts from the current symbol and paused settles without frames', () => {
  withAnimation(({motion, advance, pending}) => {
    motion.update(idle)
    motion.update(queued)
    expect(advance(320).symbol).toMatchObject({blend: 1, alert: 0})
    motion.update(error)
    expect(advance(320).symbol).toMatchObject({blend: 1, alert: 0})
    expect(advance(480).symbol).toMatchObject({blend: 1, alert: .5})
    motion.update({pose: 'paused', fallback: 'paused', animated: true})
    expect(advance(640).symbol).toMatchObject({blend: .5, alert: .5})
    expect(advance(800)).toEqual(faceFrame('paused'))
    expect(pending()).toBe(0)
  })
})

test('a reaction interrupts a queue cue and expires without replaying it', () => {
  withAnimation(({motion, advance}) => {
    motion.update(idle)
    motion.update(queued)
    expect(advance(320).symbol.blend).toBe(1)
    motion.update({pose: 'happy', fallback: 'queued', key: 'greeting', expiresAt: 1800, animated: true})
    expect(advance(480).symbol.blend).toBe(.5)
    expect(advance(640).symbol.blend).toBe(0)
    expect(advance(800)).toEqual(faceFrame('queued'))
    motion.update(queued)
    expect(advance(1060).symbol.blend).toBe(0)
  })
})

test('an initial or hidden cue stays static and is not replayed on resume', () => {
  withAnimation(({motion, advance, pending}) => {
    motion.update(queued)
    expect(advance(320).symbol.blend).toBe(0)
    motion.update({...error, animated: false})
    expect(pending()).toBe(0)
    expect(advance(420)).toEqual(faceFrame('error'))
    motion.update(error)
    expect(advance(740).symbol.blend).toBe(0)
  })
})

test('the resting eyes use the avatar geometry and every static expression is mouthless', () => {
  const neutral = faceFrame('gentle')
  for (const side of ['left', 'right'] as const) {
    const {x, y, width, height} = faceGeometry[side]
    expect(neutral[side]).toMatchObject({x, y, angle: faceGeometry.eyeAngle, radius: width, length: height - width})
  }
  for (const pose of faceExpressions) {
    const frame = faceFrame(pose)
    expect(frame).not.toHaveProperty('mouth')
    expect(frame.taper).toBe(0)
  }
  expect(faceFrame('love').right.heart).toBe(1)
})

test('surprise compresses first, opens two very large eyes in the center, and keeps them open after settling', () => {
  withAnimation(({motion, advance}) => {
    motion.update(idle)
    const neutral = advance(0)
    motion.update({...idle, pose: 'surprised', key: 'surprise'})
    expect(advance(0)).toEqual(neutral)
    const loaded = advance(130)
    expect(loaded.scaleY).toBeLessThan(.92)
    expect(loaded.left.radius).toBeLessThan(neutral.left.radius)
    expect(loaded.right.length).toBeLessThan(1)
    const peak = advance(280)
    expect(peak.scaleY).toBeGreaterThan(1)
    expect(peak.left).toMatchObject({radius: 17, length: 2})
    expect(peak.right.x - peak.left.x).toBeCloseTo(46)
    expect((peak.right.x + peak.left.x) / 2).toBe(faceGeometry.center)
    expect(advance(750)).toEqual(faceFrame('surprised'))
    expect(advance(1200)).toEqual(faceFrame('surprised'))
    for (const eye of [peak.left, peak.right]) {
      const reach = eye.radius + eye.length
      const x = (Math.abs(eye.x - faceGeometry.center) + reach) / faceGeometry.radiusX
      const y = (Math.abs(eye.y - faceGeometry.center) + reach) / faceGeometry.radiusY
      expect(Math.hypot(x, y)).toBeLessThan(1)
    }
  })
})

test('skepticism changes the eyes 70 ms before the head follows', () => {
  withAnimation(({motion, advance}) => {
    motion.update(idle)
    advance(0)
    motion.update({...idle, pose: 'skeptical'})
    const leading = advance(70)
    expect(leading.right.radius).toBeLessThan(faceFrame('gentle').right.radius)
    expect(leading.right.angle).toBeLessThan(-45)
    expect(leading.roll).toBe(0)
    expect(leading.x).toBe(0)
    expect(advance(185).roll).toBeLessThan(0)
    const settled = advance(920)
    expect(settled.left.angle).toBeCloseTo(-8)
    expect(settled.right.angle).toBeCloseTo(-86)
    expect(settled.right.radius).toBeLessThan(settled.left.radius)
  })
})

test('smile and laughter use upward arcs with one rebound and two beats respectively', () => {
  withAnimation(({motion, advance}) => {
    motion.update({...idle, pose: 'happy'})
    expect(advance(145).scaleY).toBeLessThan(1)
    const lift = advance(305)
    expect(lift.scaleY).toBeGreaterThan(1)
    expect(lift.left.arc).toBe(1)
    expect(lift.right.arcBend).toBeLessThan(0)
    expect(advance(690)).toEqual(faceFrame('happy'))
    motion.update({...idle, pose: 'laugh'})
    const first = advance(845)
    const between = advance(930)
    const second = advance(1035)
    expect(first.scaleY).toBeLessThan(between.scaleY)
    expect(second.scaleY).toBeLessThan(between.scaleY)
    expect(second.right.arcBend).toBeLessThan(lift.right.arcBend)
    expect(advance(1420)).toEqual(faceFrame('laugh'))
  })
})

test('relief closes downward while settling and the wink closes only the right eye', () => {
  withAnimation(({motion, advance}) => {
    motion.update({...idle, pose: 'relieved'})
    const closing = advance(310)
    expect(closing.left.arc).toBeGreaterThan(0)
    expect(closing.right.arc).toBeLessThan(1)
    expect(closing.left.arcBend).toBeGreaterThan(0)
    expect(closing.scaleY).toBeLessThan(1)
    expect(advance(1070)).toEqual(faceFrame('relieved'))
    motion.update({...idle, pose: 'wink'})
    const closed = advance(1210)
    expect(closed.left.arc).toBe(0)
    expect(closed.right.arc).toBe(1)
    expect(advance(1430).right).toEqual(faceFrame('gentle').right)
  })
})

test('a reaction interruption starts on the painted frame and expiry eases to the current fallback', () => {
  withAnimation(({motion, advance}) => {
    motion.update(idle)
    motion.update({...idle, pose: 'surprised', key: 'surprise'})
    const interrupted = advance(160)
    motion.update({...idle, pose: 'happy', key: 'smile', expiresAt: 1600, fallback: 'thinking'})
    expect(advance(160)).toEqual(interrupted)
    const held = advance(420)
    expect(held.left.arc).toBe(1)
    const expiring = advance(510)
    expect(expiring.left.arc).toBeGreaterThan(0)
    expect(expiring.left.arc).toBeLessThan(held.left.arc)
    expect(advance(600)).toEqual(faceFrame('thinking'))
  })
})

test('returning from a static fallback does not replay a still active surprise', () => {
  withAnimation(({motion, advance, pending}) => {
    const target = {...idle, pose: 'surprised' as const, key: 'surprise'}
    motion.update(target)
    expect(advance(130).scaleY).toBeLessThan(1)
    motion.update({...target, animated: false})
    expect(pending()).toBe(0)
    expect(advance(300)).toEqual(faceFrame('surprised'))
    motion.update(target)
    expect(advance(430)).toEqual(faceFrame('surprised'))
  })
})

test('pointer gaze preserves direction and bounds the combined axes', () => {
  expect(pointerGaze(0, 0)).toEqual({x: 0, y: 0})
  expect(pointerGaze(80, 0)).toEqual({x: 4.5, y: 0})
  expect(pointerGaze(0, -500)).toEqual({x: 0, y: -7})
  const diagonal = pointerGaze(-320, 240)
  expect(diagonal.x / 9).toBeCloseTo(-.8)
  expect(diagonal.y / 7).toBeCloseTo(.6)
  expect(Math.hypot(diagonal.x / 9, diagonal.y / 7)).toBeCloseTo(1)
})

test('idle gaze follows with time-based easing and returns to center without accumulating', () => {
  const target = pointerGaze(320, -240)
  let pointer: typeof target | undefined = target
  withAnimation(({motion, advance}) => {
    motion.update(idle)
    const initial = advance(0)
    expect(initial.lookX).toBe(0)
    expect(initial.lookY).toBe(0)
    const early = advance(90)
    expect(early.lookX).toBeCloseTo(target.x * (1 - Math.exp(-1)))
    expect(early.lookY).toBeCloseTo(target.y * (1 - Math.exp(-1)))
    const near = advance(180)
    expect(near.lookX).toBeCloseTo(target.x * (1 - Math.exp(-2)))
    const settled = advance(900)
    expect(settled.lookX).toBeCloseTo(target.x)
    expect(settled.lookY).toBeCloseTo(target.y)
    pointer = undefined
    expect(advance(900).lookX).toBe(settled.lookX)
    expect(advance(990).lookX).toBeCloseTo(settled.lookX * Math.exp(-1))
    expect(advance(1890).lookX).toBe(0)
    expect(advance(1890).lookY).toBe(0)
  }, () => pointer)
})

test('posed, reacting and static faces never sample the pointer target', () => {
  let reads = 0
  withAnimation(({motion, advance, pending}) => {
    motion.update({...idle, animated: false})
    expect(pending()).toBe(0)
    expect(reads).toBe(0)
    motion.update(idle)
    const following = advance(90)
    expect(following.lookX).toBeGreaterThan(0)
    expect(reads).toBe(1)

    motion.update({...idle, key: 'gentle-reaction'})
    expect(advance(90)).toEqual(following)
    expect(advance(300).lookX).toBe(0)
    motion.update({...idle, pose: 'thinking'})
    expect(advance(600).lookX).toBeLessThan(0)
    expect(reads).toBe(1)

    motion.update({...idle, animated: false})
    expect(advance(650).lookX).toBe(0)
    expect(reads).toBe(1)
    motion.update(idle)
    expect(advance(650).lookX).toBe(0)
    expect(advance(740).lookX).toBeCloseTo(following.lookX)
  }, () => { reads++; return pointerGaze(320, 0) })
})

test('pointer gaze preserves blinks and takes over an idle glance from its painted position', () => {
  let pointer: ReturnType<typeof pointerGaze> | undefined
  const random = spyOn(Math, 'random').mockReturnValue(0)
  try {
    withAnimation(({motion, advance}) => {
      motion.update(idle)
      advance(8000)
      const glance = advance(8190)
      expect(glance.lookX).toBeCloseTo(-4.5)
      pointer = pointerGaze(320, 0)
      expect(advance(8190).lookX).toBe(glance.lookX)
      expect(advance(8280).lookX).toBeGreaterThan(glance.lookX)
      advance(11000)
      const blinking = advance(11065)
      expect(blinking.left.radius).toBeLessThan(faceFrame('gentle').left.radius)
      expect(blinking.lookX).toBeCloseTo(pointer.x)
      pointer = undefined
      expect(advance(11155).lookX).toBeGreaterThan(0)
      expect(advance(11785).lookX).toBe(0)
      expect(advance(16190).lookX).toBe(0)
      advance(19785)
      expect(advance(19975).lookX).toBeCloseTo(-4.5)
    }, () => pointer)
  } finally {
    random.mockRestore()
  }
})
