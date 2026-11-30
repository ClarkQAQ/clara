import { useLayoutEffect, type RefObject } from 'react'

export function useComposerLayout(form: RefObject<HTMLFormElement | null>, input: RefObject<HTMLTextAreaElement | null>, text: string, compact: boolean, suspended: boolean) {
  useLayoutEffect(() => {
    if (suspended) return
    const container = form.current
    const textarea = input.current
    if (!container || !textarea) return
    const controls = Array.from(container.querySelectorAll<HTMLElement>('.composer-start-tools, .composer-model-tools, .send'))
    let frame = 0

    function resize() {
      if (!container!.clientWidth) return
      if (compact) {
        const layout = getComputedStyle(container!)
        const width = container!.clientWidth - parseFloat(layout.paddingLeft) - parseFloat(layout.paddingRight)
          - controls.reduce((sum, control) => sum + control.getBoundingClientRect().width, 0)
          - parseFloat(layout.columnGap) * controls.length
        const probe = textarea!.cloneNode(false) as HTMLTextAreaElement
        probe.removeAttribute('id')
        probe.removeAttribute('name')
        probe.setAttribute('aria-hidden', 'true')
        probe.tabIndex = -1
        Object.assign(probe.style, {
          position: 'fixed', visibility: 'hidden', pointerEvents: 'none',
          width: Math.max(1, width) + 'px', height: '0', minHeight: '0', maxHeight: 'none',
        })
        probe.value = text
        container!.append(probe)
        const typography = getComputedStyle(probe)
        const line = parseFloat(typography.lineHeight) + parseFloat(typography.paddingTop) + parseFloat(typography.paddingBottom)
        const expanded = probe.scrollHeight > line + 1
        probe.remove()
        container!.dataset.expanded = String(expanded)
      } else {
        delete container!.dataset.expanded
      }
      textarea!.style.height = '0'
      textarea!.style.height = textarea!.scrollHeight + 'px'
    }

    function schedule() {
      cancelAnimationFrame(frame)
      frame = requestAnimationFrame(resize)
    }
    resize()
    const observer = new ResizeObserver(schedule)
    observer.observe(container)
    for (const control of controls) observer.observe(control)
    window.addEventListener('resize', schedule)
    window.visualViewport?.addEventListener('resize', schedule)
    return () => {
      observer.disconnect()
      cancelAnimationFrame(frame)
      window.removeEventListener('resize', schedule)
      window.visualViewport?.removeEventListener('resize', schedule)
    }
  }, [form, input, text, compact, suspended])
}
