import { useLayoutEffect, type RefObject } from 'react'
import type { ComposerEditorHandle } from './editor/composer-editor'

export function useComposerLayout(form: RefObject<HTMLFormElement | null>, input: RefObject<ComposerEditorHandle | null>, compact: boolean, suspended: boolean) {
  useLayoutEffect(() => {
    if (suspended) return
    const container = form.current
    const field = input.current?.dom.parentElement
    if (!container || !field) return
    if (!compact) {
      delete container.dataset.expanded
      return
    }
    const controls = Array.from(container.querySelectorAll<HTMLElement>('.composer-start-tools, .composer-model-tools, .send'))
    let frame = 0

    function resize() {
      if (!container!.clientWidth) return
      const layout = getComputedStyle(container!)
      const width = container!.clientWidth - parseFloat(layout.paddingLeft) - parseFloat(layout.paddingRight)
        - controls.reduce((sum, control) => sum + control.getBoundingClientRect().width, 0)
        - parseFloat(layout.columnGap) * controls.length
      const probe = field!.cloneNode(true) as HTMLElement
      probe.setAttribute('aria-hidden', 'true')
      probe.inert = true
      Object.assign(probe.style, {
        position: 'fixed', visibility: 'hidden', pointerEvents: 'none',
        width: Math.max(1, width) + 'px', height: '0', minHeight: '0', maxHeight: 'none',
      })
      container!.append(probe)
      const typography = getComputedStyle(probe)
      const line = parseFloat(typography.lineHeight) + parseFloat(typography.paddingTop) + parseFloat(typography.paddingBottom)
      const expanded = probe.scrollHeight > line + 1
      probe.remove()
      container!.dataset.expanded = String(expanded)
    }

    function schedule() {
      cancelAnimationFrame(frame)
      frame = requestAnimationFrame(resize)
    }
    resize()
    const observer = new ResizeObserver(schedule)
    observer.observe(container)
    for (const control of controls) observer.observe(control)
    const edits = new MutationObserver(schedule)
    edits.observe(field, {childList: true, characterData: true, subtree: true})
    window.addEventListener('resize', schedule)
    window.visualViewport?.addEventListener('resize', schedule)
    return () => {
      observer.disconnect()
      edits.disconnect()
      cancelAnimationFrame(frame)
      window.removeEventListener('resize', schedule)
      window.visualViewport?.removeEventListener('resize', schedule)
    }
  }, [form, input, compact, suspended])
}
