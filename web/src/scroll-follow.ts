const followDuration = 220
const scrollEpsilon = 1
type Viewport = Pick<HTMLElement, 'scrollHeight' | 'clientHeight' | 'scrollTop'>

function scrollLimit(node: Viewport) {
  return Math.max(0, node.scrollHeight - node.clientHeight)
}

export class ScrollFollower {
  pinned = true
  top = 0
  private frame = 0
  private target = 0
  private lastFrame = 0
  private deadline = 0

  constructor(private readonly setAway?: (away: boolean) => void) {}

  cancel() {
    if (this.frame) cancelAnimationFrame(this.frame)
    this.frame = 0
  }

  private setPinned(pinned: boolean) {
    this.cancel()
    if (this.pinned === pinned) return
    this.pinned = pinned
    this.setAway?.(!pinned)
  }

  reset(node: Viewport, pinned = true) {
    this.top = node.scrollTop
    this.setPinned(pinned)
  }

  // A resize can clamp scrollTop. Only an upward move within the new range pauses following.
  private checkPosition(node: Viewport, limit: number) {
    if (Math.max(0, node.scrollTop) < Math.min(this.top, limit)) this.setPinned(false)
    return this.pinned
  }

  onScroll(node: Viewport) {
    const limit = scrollLimit(node)
    if (limit - node.scrollTop < scrollEpsilon) this.setPinned(true)
    else this.checkPosition(node, limit)
    this.top = Math.max(0, Math.min(node.scrollTop, limit))
  }

  follow(node: Viewport, immediate: boolean, options: {settledLimit?: number; maxLag?: number} = {}) {
    if (!node.clientHeight) return
    const limit = scrollLimit(node)
    if (!this.pinned && limit < scrollEpsilon) this.reset(node)
    if (!this.checkPosition(node, limit)) return
    const target = Math.min(options.settledLimit ?? limit, limit)
    if (immediate || Math.abs(target - node.scrollTop) < scrollEpsilon) {
      node.scrollTop = target
      this.reset(node)
      return
    }
    if (options.maxLag && target - node.scrollTop > options.maxLag) {
      node.scrollTop = target - options.maxLag
      this.top = node.scrollTop
    }
    const now = performance.now()
    if (!this.frame || this.target !== target) {
      this.target = target
      this.deadline = now + followDuration
    }
    if (this.frame) return
    this.lastFrame = now
    const tick = (now: number) => {
      this.frame = 0
      if (!node.clientHeight) return
      const limit = scrollLimit(node)
      if (!this.checkPosition(node, limit)) return
      // Ease the remaining distance so new chunks can move the target without restarting the frame.
      const progress = now >= this.deadline ? 1 : Math.max(0, (now - this.lastFrame) / (this.deadline - this.lastFrame))
      const target = Math.min(this.target, limit)
      node.scrollTop += (target - node.scrollTop) * (1 - (1 - progress) ** 3)
      this.top = node.scrollTop
      this.lastFrame = now
      if (progress < 1) this.frame = requestAnimationFrame(tick)
    }
    this.frame = requestAnimationFrame(tick)
  }
}
