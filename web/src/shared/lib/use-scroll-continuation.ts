import { useEffect, useRef, useState } from 'react'

function scrollContainer(element: HTMLElement) {
  for (let parent = element.parentElement; parent && parent !== document.body; parent = parent.parentElement) {
    const overflow = getComputedStyle(parent).overflowY
    if (overflow === 'auto' || overflow === 'scroll') return parent
  }
  return null
}

export function useScrollContinuation(enabled: boolean, loadNext: () => void) {
  const [sentinel, setSentinel] = useState<HTMLElement | null>(null)
  const next = useRef(loadNext)
  next.current = loadNext

  useEffect(() => {
    if (!enabled || !sentinel || typeof IntersectionObserver === 'undefined') return

    let observing = true
    const observer = new IntersectionObserver(entries => {
      if (!observing || !entries.some(entry => entry.isIntersecting)) return
      observing = false
      observer.disconnect()
      next.current()
    }, { root: scrollContainer(sentinel), rootMargin: '0px 0px 200px' })
    observer.observe(sentinel)

    return () => {
      observing = false
      observer.disconnect()
    }
  }, [enabled, sentinel])

  return setSentinel
}
