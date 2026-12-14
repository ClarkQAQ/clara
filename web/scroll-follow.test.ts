import { expect, spyOn, test } from 'bun:test'
import { ScrollFollower } from './src/scroll-follow'

function viewport(height: number) {
  return {scrollTop: 0, clientHeight: 230, scrollHeight: height}
}

test('a growing reasoning panel pauses independently and resumes at its own bottom', () => {
  const inner = viewport(180)
  const outer = viewport(800)
  const panel = new ScrollFollower()
  const chat = new ScrollFollower()
  panel.follow(inner, true)
  expect(inner.scrollTop).toBe(0)
  inner.scrollHeight = 530
  panel.follow(inner, true)
  expect(inner.scrollTop).toBe(300)
  inner.scrollTop -= 60
  panel.onScroll(inner)
  inner.scrollHeight += 200
  panel.follow(inner, true)
  chat.follow(outer, true)
  expect(inner.scrollTop).toBe(240)
  expect(outer.scrollTop).toBe(570)
  inner.scrollTop = 500
  panel.onScroll(inner)
  inner.scrollHeight += 20
  panel.follow(inner, true)
  expect(inner.scrollTop).toBe(520)
})

test('layout shrinkage and an explicit jump keep following without overriding a manual scroll', () => {
  const node = viewport(700)
  const changes: boolean[] = []
  const follower = new ScrollFollower(away => changes.push(away))
  follower.follow(node, true)
  node.scrollHeight = 320
  node.scrollTop = 90
  follower.follow(node, true)
  node.scrollHeight = 520
  follower.follow(node, true)
  expect(node.scrollTop).toBe(290)
  node.scrollTop = 100
  follower.follow(node, true)
  expect(node.scrollTop).toBe(100)
  follower.reset(node)
  follower.follow(node, true)
  expect(node.scrollTop).toBe(290)
  expect(changes).toEqual([true, false])
})

test('successive chunks retarget the current animation and manual scrolling cancels it', () => {
  const request = globalThis.requestAnimationFrame
  const cancel = globalThis.cancelAnimationFrame
  let time = 0
  const clock = spyOn(performance, 'now').mockImplementation(() => time)
  let frame: FrameRequestCallback | undefined
  globalThis.requestAnimationFrame = callback => {
    expect(frame).toBeUndefined()
    frame = callback
    return 1
  }
  globalThis.cancelAnimationFrame = () => { frame = undefined }
  function tick() {
    const callback = frame!
    frame = undefined
    callback(time)
  }
  try {
    const node = viewport(330)
    const follower = new ScrollFollower()
    follower.follow(node, false)
    time = 55
    tick()
    expect(node.scrollTop).toBeCloseTo(57.8125)
    const previous = node.scrollTop
    time = 110
    node.scrollHeight += 100
    follower.follow(node, false)
    tick()
    expect(node.scrollTop).toBeGreaterThan(previous)
    time = 330
    tick()
    expect(node.scrollTop).toBe(200)
    expect(frame).toBeUndefined()
    node.scrollHeight += 600
    follower.follow(node, false, {maxLag: 24})
    expect(node.scrollTop).toBe(776)
    node.scrollTop = 650
    follower.onScroll(node)
    expect(frame).toBeUndefined()
    follower.follow(node, false, {maxLag: 24})
    expect(frame).toBeUndefined()
    expect(node.scrollTop).toBe(650)
  } finally {
    globalThis.requestAnimationFrame = request
    globalThis.cancelAnimationFrame = cancel
    clock.mockRestore()
  }
})
