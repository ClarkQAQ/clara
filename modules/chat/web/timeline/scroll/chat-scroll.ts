import { useCallback, useEffect, useEffectEvent, useLayoutEffect, useRef, useState, type UIEvent } from 'react'
import { flushSync } from 'react-dom'
import { usePreferences } from '../../../../../web/src/shared/preferences/preferences-context'
import { ScrollFollower } from './scroll-follow'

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

export function useStreamingScroll<T extends HTMLElement = HTMLDivElement>(open: boolean, streaming: boolean) {
  const {reducedMotion} = usePreferences()
  const scroll = useRef<T>(null)
  const follow = useEffectEvent((node: T, follower: ScrollFollower) => {
    const maxLag = parseFloat(getComputedStyle(node).lineHeight)
    follower.follow(node, reducedMotion, {maxLag})
  })
  useLayoutEffect(() => {
    const node = scroll.current
    if (!node || !open) return
    if (!streaming) return
    const follower = new ScrollFollower()
    const onScroll = () => follower.onScroll(node)
    const observer = new ResizeObserver(() => follow(node, follower))
    observer.observe(node)
    // The viewport stops growing at its height cap, but the Markdown keeps growing.
    if (node.firstElementChild) observer.observe(node.firstElementChild)
    node.addEventListener('scroll', onScroll)
    follower.follow(node, true)
    return () => {
      observer.disconnect()
      node.removeEventListener('scroll', onScroll)
      follower.cancel()
    }
  }, [open, streaming])
  return scroll
}

export function useChatScroll(clara: boolean, contextOperationRunning: boolean, revision: unknown[],
  history?: { before: bigint; load: () => void }, historyReady = false) {
  const {reducedMotion} = usePreferences()
  const scroll = useRef<HTMLDivElement>(null)
  const anchoredScroll = useRef(false)
  const openingStep = useRef<Element | null>(null)
  const pageAnchor = useRef<{ id: string; offset: number }>(null)
  const historyTopReached = useRef(false)
  const loadHistory = useRef(history?.load)
  loadHistory.current = history?.load
  const [awayFromLatest, setAwayFromLatest] = useState(false)
  const [questionStack, setQuestionStack] = useState<HTMLElement | null>(null)
  const [follower] = useState(() => new ScrollFollower(away => {
    if (away) scroll.current?.removeAttribute('data-follow-motion')
    setAwayFromLatest(away)
  }))
  const measured = useRef(false)
  const layoutFrame = useRef(0)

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
      const covered = questionStack && !questionStack.hidden
        ? node.getBoundingClientRect().bottom - bottom - questionStack.getBoundingClientRect().top : 0
      const tail = Math.max(covered, contextOperationRunning ? 48 : Math.max(64, Math.min(height * 0.22, 180)))
      const bodyHeight = body.getBoundingClientRect().height
      const lead = Math.max(24, height - tail - bodyHeight)
      const animatePadding = !initial && follower.pinned && !reducedMotion && !anchor
      node.toggleAttribute('data-follow-motion', animatePadding)
      content.style.setProperty('--history-leading-space', lead + 'px')
      content.style.setProperty('--history-trailing-space', tail + 'px')
      settledLimit = Math.max(0, Math.round(lead + bodyHeight + tail - height))
    }

    if (initial && (clara ? historyReady : body.querySelector('[data-timeline-message]'))) measured.current = true
    pageAnchor.current = null
    const anchoredMessage = anchor && findMessage(node, anchor.id)
    if (anchoredMessage) {
      const offset = anchoredMessage.getBoundingClientRect().top - getTimelineViewport(node).top
      node.scrollTop += offset - anchor.offset
      follower.reset(node, node.scrollHeight - node.clientHeight - node.scrollTop < 1)
      anchoredScroll.current = true
      return
    }

    // A manual disclosure grows below its heading. Leave the reader there
    // once the extra height no longer fits in the conversation viewport.
    const step = openingStep.current
    if (step) {
      if (!follower.pinned || !node.contains(step) || step.getAttribute('aria-expanded') !== 'true') {
        openingStep.current = null
      } else if ((settledLimit ?? node.scrollHeight - node.clientHeight) > node.scrollTop + 1) {
        openingStep.current = null
        follower.reset(node, false)
        return
      }
    }
    follower.follow(node, reducedMotion || initial, {settledLimit})
  }, [clara, contextOperationRunning, follower, historyReady, questionStack, reducedMotion])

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
    function inspectStep(event: MouseEvent) {
      if (!(event.target instanceof Element)) return
      const button = event.target.closest('.step-title, .step-summary, .step-lines')
      if (button) openingStep.current = button.getAttribute('aria-expanded') === 'false' ? button : null
    }
    node.addEventListener('click', inspectStep, true)
    if (questionStack) observer.observe(questionStack)
    const body = node.querySelector('.timeline-body')
    if (body) observer.observe(body)
    return () => {
      node.removeEventListener('click', inspectStep, true)
      observer.disconnect()
      cancelAnimationFrame(layoutFrame.current)
      layoutFrame.current = 0
      follower.cancel()
    }
  }, [followReveal, follower, questionStack])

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
    openingStep.current = null
    if (node) follower.reset(node)
    historyTopReached.current = false
    pageAnchor.current = null
    anchoredScroll.current = false
    position()
  }

  function jumpToMessage(messageId: string) {
    const node = scroll.current
    const message = node && findMessage(node, messageId)
    if (!node || !message) return false
    historyTopReached.current = false
    pageAnchor.current = null
    node.scrollTop += message.getBoundingClientRect().top - getTimelineViewport(node).top
    follower.reset(node, false)
    anchoredScroll.current = true
    return true
  }

  function onScroll(event: UIEvent<HTMLDivElement>) {
    const node = event.currentTarget
    const atTop = node.scrollTop <= 1
    if (!atTop) historyTopReached.current = false
    const adjusted = anchoredScroll.current && node.scrollTop === follower.top
    anchoredScroll.current = false
    if (adjusted) return
    const reachedTop = atTop && follower.top > 1
    follower.onScroll(node)
    if (reachedTop) {
      historyTopReached.current = true
      checkHistory()
    }
  }
  return { scroll, setQuestionStack, preservePagePosition, followReveal, jumpToLatest, jumpToMessage, onScroll, awayFromLatest }
}
