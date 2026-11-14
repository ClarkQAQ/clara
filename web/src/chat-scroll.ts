import { useCallback, useLayoutEffect, useRef, useState, type UIEvent } from 'react'
import { usePreferences } from './preferences'

const followDuration = 220

export function getTimelineViewport(node: HTMLElement) {
  const style = getComputedStyle(node)
  const top = node.getBoundingClientRect().top + node.clientTop
  return {
    top: top + (parseFloat(style.scrollPaddingBlockStart) || 0),
    bottom: top + node.clientHeight - (parseFloat(style.scrollPaddingBlockEnd) || 0),
  }
}

export function useChatScroll(clara: boolean, contextOperationRunning: boolean, revision: unknown[]) {
  const {reducedMotion} = usePreferences()
  const scroll = useRef<HTMLDivElement>(null)
  const pinned = useRef(true)
  const scrollPosition = useRef(0)
  const messageJump = useRef(false)
  const pageAnchor = useRef<{ node: HTMLElement; offset: number }>(null)
  const [awayFromLatest, setAwayFromLatest] = useState(false)
  const measured = useRef(false)
  const layoutFrame = useRef(0)
  const animation = useRef({ frame: 0, start: 0, from: 0, target: 0 })

  const cancelFollow = useCallback(() => {
    cancelAnimationFrame(animation.current.frame)
    animation.current.frame = 0
  }, [])

  const stopFollowing = useCallback(() => {
    cancelFollow()
    pinned.current = false
    scroll.current?.removeAttribute('data-follow-motion')
    if (!clara) setAwayFromLatest(true)
  }, [cancelFollow, clara])

  const position = useCallback(() => {
    const node = scroll.current
    if (!node || !node.clientHeight) return
    const content = node.querySelector<HTMLElement>('.chat-content')
    const body = node.querySelector<HTMLElement>('.timeline-body')
    if (!content || !body) return
    const initial = !measured.current
    const anchor = pageAnchor.current
    let settledLimit: number | undefined

    if (!clara) {
      const style = getComputedStyle(node)
      const top = parseFloat(style.getPropertyValue('--timeline-top-overlap')) || 0
      const bottom = parseFloat(style.getPropertyValue('--timeline-bottom-overlap')) || 0
      const height = Math.max(0, node.clientHeight - top - bottom)
      const tail = contextOperationRunning ? 48 : Math.max(64, Math.min(height * 0.22, 180))
      const bodyHeight = body.getBoundingClientRect().height
      const lead = Math.max(24, height - tail - bodyHeight)
      const animatePadding = !initial && pinned.current && !reducedMotion && !anchor
      node.toggleAttribute('data-follow-motion', animatePadding)
      content.style.setProperty('--history-leading-space', lead + 'px')
      content.style.setProperty('--history-trailing-space', tail + 'px')
      settledLimit = Math.max(0, Math.round(lead + bodyHeight + tail - height))
    }

    if (initial && body.querySelector('[data-timeline-message]')) measured.current = true
    pageAnchor.current = null
    if (anchor?.node.isConnected) {
      cancelFollow()
      node.scrollTop += anchor.node.getBoundingClientRect().top - anchor.offset
      scrollPosition.current = node.scrollTop
      return
    }
    if (!pinned.current) return

    const limit = Math.max(0, node.scrollHeight - node.clientHeight)
    const target = Math.min(settledLimit ?? limit, limit)
    if (node.scrollTop < Math.min(scrollPosition.current, limit) - 1) {
      stopFollowing()
      return
    }
    if (clara || reducedMotion || initial || Math.abs(target - node.scrollTop) < 1) {
      cancelFollow()
      node.scrollTop = target
      scrollPosition.current = node.scrollTop
      return
    }
    const state = animation.current
    if (!state.frame || Math.abs(state.target - target) >= 1) {
      state.from = node.scrollTop
      state.target = target
      state.start = performance.now()
    }
    function tick(now: number) {
      state.frame = 0
      if (!node || !pinned.current || !node.clientHeight) return
      const limit = Math.max(0, node.scrollHeight - node.clientHeight)
      if (node.scrollTop < Math.min(scrollPosition.current, limit) - 1) {
        stopFollowing()
        return
      }
      const progress = Math.min(1, Math.max(0, (now - state.start) / followDuration))
      node.scrollTop = state.from + (Math.min(state.target, limit) - state.from) * (1 - (1 - progress) ** 3)
      scrollPosition.current = node.scrollTop
      if (progress < 1) state.frame = requestAnimationFrame(tick)
    }
    if (!state.frame) state.frame = requestAnimationFrame(tick)
  }, [cancelFollow, clara, contextOperationRunning, reducedMotion, stopFollowing])

  const followReveal = useCallback(() => {
    if (layoutFrame.current) return
    layoutFrame.current = requestAnimationFrame(() => {
      layoutFrame.current = 0
      position()
    })
  }, [position])

  useLayoutEffect(position, [position, ...revision])
  useLayoutEffect(() => {
    const node = scroll.current
    if (!node) return
    const observer = new ResizeObserver(followReveal)
    observer.observe(node)
    const body = node.querySelector('.timeline-body')
    if (body) observer.observe(body)
    const wheel = (event: WheelEvent) => {
      if (event.deltaY < 0 && node.scrollTop > 0) stopFollowing()
    }
    node.addEventListener('wheel', wheel, {passive: true})
    return () => {
      observer.disconnect()
      cancelAnimationFrame(layoutFrame.current)
      layoutFrame.current = 0
      cancelFollow()
      node.removeEventListener('wheel', wheel)
    }
  }, [cancelFollow, followReveal, stopFollowing])

  function jumpToLatest() {
    const node = scroll.current
    if (node) scrollPosition.current = node.scrollTop
    messageJump.current = false
    pinned.current = true
    setAwayFromLatest(false)
    position()
  }

  function jumpToMessage(messageId: string) {
    const node = scroll.current
    const message = node?.querySelector<HTMLElement>(`[data-timeline-message="${CSS.escape(messageId)}"]`)
    if (!node || !message) return false
    stopFollowing()
    pageAnchor.current = null
    node.scrollTop += message.getBoundingClientRect().top - getTimelineViewport(node).top
    scrollPosition.current = node.scrollTop
    messageJump.current = true
    return true
  }

  function onScroll(event: UIEvent<HTMLDivElement>) {
    const node = event.currentTarget
    const jumped = messageJump.current && node.scrollTop === scrollPosition.current
    messageJump.current = false
    if (jumped) return
    const target = Math.max(0, node.scrollHeight - node.clientHeight)
    const gap = target - node.scrollTop
    if (clara) pinned.current = gap < 80
    else {
      if (gap < 1) pinned.current = true
      else if (node.scrollTop < Math.min(scrollPosition.current, target) - 1) stopFollowing()
      setAwayFromLatest(!pinned.current)
    }
    scrollPosition.current = node.scrollTop
  }
  return { scroll, pageAnchor, followReveal, jumpToLatest, jumpToMessage, onScroll, awayFromLatest }
}
