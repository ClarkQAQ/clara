import { useCallback, useEffect, useLayoutEffect, useRef, useState, type UIEvent } from 'react'
import { flushSync } from 'react-dom'
import { usePreferences } from './preferences'

const followDuration = 220
const scrollEpsilon = 1

export function getTimelineViewport(node: HTMLElement) {
  const style = getComputedStyle(node)
  const top = node.getBoundingClientRect().top + node.clientTop
  return {
    top: top + (parseFloat(style.scrollPaddingBlockStart) || 0),
    bottom: top + node.clientHeight - (parseFloat(style.scrollPaddingBlockEnd) || 0),
  }
}

function findMessage(node: HTMLElement, id: string) {
  return node.querySelector<HTMLElement>(`[data-timeline-message="${CSS.escape(id)}"]`)
}

export function useChatScroll(clara: boolean, contextOperationRunning: boolean, revision: unknown[],
  history?: { before: bigint; load: () => void }, historyReady = false) {
  const {reducedMotion} = usePreferences()
  const upwardTolerance = clara ? 0 : scrollEpsilon
  const scroll = useRef<HTMLDivElement>(null)
  const pinned = useRef(true)
  const scrollPosition = useRef(0)
  const anchoredScroll = useRef(false)
  const pageAnchor = useRef<{ id: string; offset: number }>(null)
  const historyTopReached = useRef(false)
  const loadHistory = useRef(history?.load)
  loadHistory.current = history?.load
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
    setAwayFromLatest(true)
  }, [cancelFollow])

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

    if (initial && (clara ? historyReady : body.querySelector('[data-timeline-message]'))) measured.current = true
    pageAnchor.current = null
    const anchoredMessage = anchor && findMessage(node, anchor.id)
    if (anchoredMessage) {
      cancelFollow()
      const offset = anchoredMessage.getBoundingClientRect().top - getTimelineViewport(node).top
      node.scrollTop += offset - anchor.offset
      scrollPosition.current = node.scrollTop
      anchoredScroll.current = true
      pinned.current = node.scrollHeight - node.clientHeight - node.scrollTop < scrollEpsilon
      setAwayFromLatest(!pinned.current)
      return
    }

    const limit = Math.max(0, node.scrollHeight - node.clientHeight)
    if (!pinned.current) {
      if (clara && limit < scrollEpsilon) {
        pinned.current = true
        scrollPosition.current = node.scrollTop
        setAwayFromLatest(false)
      } else return
    }
    const target = Math.min(settledLimit ?? limit, limit)
    if (node.scrollTop < Math.min(scrollPosition.current, limit) - upwardTolerance) {
      stopFollowing()
      return
    }
    if (reducedMotion || initial || Math.abs(target - node.scrollTop) < scrollEpsilon) {
      cancelFollow()
      node.scrollTop = target
      scrollPosition.current = node.scrollTop
      return
    }
    const state = animation.current
    if (!state.frame || Math.abs(state.target - target) >= scrollEpsilon) {
      state.from = node.scrollTop
      state.target = target
      state.start = performance.now()
    }
    function tick(now: number) {
      state.frame = 0
      if (!node || !pinned.current || !node.clientHeight) return
      const limit = Math.max(0, node.scrollHeight - node.clientHeight)
      if (node.scrollTop < Math.min(scrollPosition.current, limit) - upwardTolerance) {
        stopFollowing()
        return
      }
      const progress = Math.min(1, Math.max(0, (now - state.start) / followDuration))
      const next = state.from + (Math.min(state.target, limit) - state.from) * (1 - (1 - progress) ** 3)
      node.scrollTop = clara ? Math.max(node.scrollTop, next) : next
      scrollPosition.current = node.scrollTop
      if (progress < 1) state.frame = requestAnimationFrame(tick)
    }
    if (!state.frame) state.frame = requestAnimationFrame(tick)
  }, [cancelFollow, clara, contextOperationRunning, historyReady, reducedMotion, stopFollowing, upwardTolerance])

  const checkHistory = useCallback(() => {
    const node = scroll.current
    if (!loadHistory.current || !node?.clientHeight || node.scrollTop > 1) return
    if (historyTopReached.current || node.scrollHeight - node.clientHeight <= 1) loadHistory.current()
  }, [])

  const followReveal = useCallback(() => {
    if (layoutFrame.current) return
    layoutFrame.current = requestAnimationFrame(() => {
      layoutFrame.current = 0
      position()
      checkHistory()
    })
  }, [position, checkHistory])

  useLayoutEffect(position, [position, ...revision])
  useEffect(checkHistory, [checkHistory, history?.before])
  useLayoutEffect(() => {
    const node = scroll.current
    if (!node) return
    const observer = new ResizeObserver(followReveal)
    observer.observe(node)
    const body = node.querySelector('.timeline-body')
    if (body) observer.observe(body)
    const wheel = (event: WheelEvent) => {
      if (!clara && event.deltaY < 0 && node.scrollTop > 0) stopFollowing()
    }
    node.addEventListener('wheel', wheel, {passive: true})
    return () => {
      observer.disconnect()
      cancelAnimationFrame(layoutFrame.current)
      layoutFrame.current = 0
      cancelFollow()
      node.removeEventListener('wheel', wheel)
    }
  }, [cancelFollow, clara, followReveal, stopFollowing])

  function preservePagePosition(applyPage: () => void) {
    const node = scroll.current
    if (!node?.clientHeight) {
      applyPage()
      return
    }
    const {top} = getTimelineViewport(node)
    const rows = Array.from(node.querySelectorAll<HTMLElement>('[data-timeline-message]'))
    const message = rows.find(row => row.getBoundingClientRect().bottom > top) ?? rows.at(-1)
    const id = message?.dataset.timelineMessage
    if (!message || !id) {
      applyPage()
      return
    }

    pageAnchor.current = {id, offset: message.getBoundingClientRect().top - top}
    node.setAttribute('data-prepending-history', '')
    try {
      flushSync(applyPage)
    } finally {
      pageAnchor.current = null
      node.removeAttribute('data-prepending-history')
    }
  }

  function jumpToLatest() {
    const node = scroll.current
    if (node) scrollPosition.current = node.scrollTop
    historyTopReached.current = false
    pageAnchor.current = null
    anchoredScroll.current = false
    pinned.current = true
    setAwayFromLatest(false)
    position()
  }

  function jumpToMessage(messageId: string) {
    const node = scroll.current
    const message = node && findMessage(node, messageId)
    if (!node || !message) return false
    stopFollowing()
    historyTopReached.current = false
    pageAnchor.current = null
    node.scrollTop += message.getBoundingClientRect().top - getTimelineViewport(node).top
    scrollPosition.current = node.scrollTop
    anchoredScroll.current = true
    return true
  }

  function onScroll(event: UIEvent<HTMLDivElement>) {
    const node = event.currentTarget
    const atTop = node.scrollTop <= 1
    if (!atTop) historyTopReached.current = false
    const adjusted = anchoredScroll.current && node.scrollTop === scrollPosition.current
    anchoredScroll.current = false
    if (adjusted) return
    const reachedTop = atTop && scrollPosition.current > 1
    const target = Math.max(0, node.scrollHeight - node.clientHeight)
    if (target - node.scrollTop < scrollEpsilon) pinned.current = true
    else if (node.scrollTop < Math.min(scrollPosition.current, target) - upwardTolerance) stopFollowing()
    setAwayFromLatest(!pinned.current)
    scrollPosition.current = node.scrollTop
    if (reachedTop) {
      historyTopReached.current = true
      checkHistory()
    }
  }
  return { scroll, preservePagePosition, followReveal, jumpToLatest, jumpToMessage, onScroll, awayFromLatest }
}
