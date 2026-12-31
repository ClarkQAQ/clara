import { createFacePlayback, type CanvasTarget } from './clara-face-art'
import { pointerGaze } from './clara-face-motion'
import { type FaceFrame } from './face-poses'
import { createFaceRenderer, type FaceRenderer } from './clara-face-shader'

export function bindFaceMirrors(source: HTMLCanvasElement, setRunning: (running: boolean) => void) {
  const outputs = new Map<HTMLCanvasElement, CanvasRenderingContext2D>()
  let renderer: FaceRenderer | undefined
  let attempted = false
  let frame: FaceFrame | undefined
  let target: CanvasTarget | undefined
  let anchor: HTMLCanvasElement | undefined
  let pointer: {x: number; y: number} | undefined
  let sourceSize = 0
  let tracking = false

  function move(event: PointerEvent) {
    if (event.pointerType === 'mouse') pointer = {x: event.clientX, y: event.clientY}
  }

  function clearPointer() {
    pointer = undefined
  }

  function leave(event: PointerEvent) {
    if (event.pointerType === 'mouse' && !event.relatedTarget) clearPointer()
  }

  function press(event: PointerEvent) {
    if (event.pointerType !== 'mouse') clearPointer()
  }

  function track(enabled: boolean) {
    if (tracking === enabled) return
    tracking = enabled
    if (enabled) {
      document.addEventListener('pointermove', move, {capture: true, passive: true})
      document.addEventListener('pointerout', leave, {capture: true, passive: true})
      document.addEventListener('pointerdown', press, {capture: true, passive: true})
      window.addEventListener('blur', clearPointer)
    } else {
      clearPointer()
      document.removeEventListener('pointermove', move, true)
      document.removeEventListener('pointerout', leave, true)
      document.removeEventListener('pointerdown', press, true)
      window.removeEventListener('blur', clearPointer)
    }
  }

  function paint(next: FaceFrame) {
    frame = next
    if (!sourceSize || !renderer?.paint(next, {width: sourceSize, height: sourceSize})) {
      for (const output of outputs.keys()) output.removeAttribute('data-ready')
      return
    }
    // The WebGL buffer can be cleared after compositing. Copy it in this draw.
    for (const [output, context] of outputs) {
      const size = Math.min(output.width, output.height)
      if (!size) continue
      context.drawImage(source, (output.width - size) / 2, (output.height - size) / 2, size, size)
      output.toggleAttribute('data-ready', true)
    }
  }

  const playback = createFacePlayback(paint, setRunning, () => {
    if (!anchor || !pointer) return
    const {left, top, width, height} = anchor.getBoundingClientRect()
    if (width > 0 && height > 0) return pointerGaze(pointer.x - left - width / 2, pointer.y - top - height / 2)
  })

  function measure() {
    const ratio = Math.min(window.devicePixelRatio, 2)
    sourceSize = 0
    for (const [output, context] of outputs) {
      const width = Math.round(output.clientWidth * ratio)
      const height = Math.round(output.clientHeight * ratio)
      if (output.width !== width) output.width = width
      if (output.height !== height) output.height = height
      context.globalCompositeOperation = 'copy'
      sourceSize = Math.max(sourceSize, Math.min(width, height))
      if (!width || !height) output.removeAttribute('data-ready')
    }
  }

  function resize() {
    measure()
    if (frame) paint(frame)
  }

  const observer = new ResizeObserver(resize)
  let resolution: MediaQueryList | undefined
  function watchResolution() {
    resolution?.removeEventListener('change', watchResolution)
    resolution = matchMedia(`(resolution: ${window.devicePixelRatio}dppx)`)
    resolution.addEventListener('change', watchResolution)
    resize()
  }

  function lost(event: Event) {
    event.preventDefault()
    renderer?.dispose()
    renderer = undefined
    track(false)
    if (target) playback.update(target, false)
  }

  function restored() {
    renderer = createFaceRenderer(source)
    if (target && renderer && outputs.size) {
      track(true)
      playback.update(target, true)
    }
  }

  watchResolution()
  source.addEventListener('webglcontextlost', lost)
  source.addEventListener('webglcontextrestored', restored)

  return {
    update(next: CanvasTarget, visible: HTMLCanvasElement[], primary?: HTMLCanvasElement) {
      target = next
      anchor = primary
      if (visible.length && !attempted) {
        attempted = true
        renderer = createFaceRenderer(source)
      }
      for (const output of outputs.keys()) {
        if (visible.includes(output)) continue
        observer.unobserve(output)
        output.removeAttribute('data-ready')
        outputs.delete(output)
      }
      for (const output of visible) {
        if (outputs.has(output)) continue
        const context = output.getContext('2d')
        if (!context) continue
        outputs.set(output, context)
        observer.observe(output)
      }
      measure()
      const enabled = !!renderer && outputs.size > 0
      track(enabled)
      playback.update(next, enabled)
      if (enabled && frame) paint(frame)
    },
    dispose() {
      playback.stop()
      track(false)
      observer.disconnect()
      resolution?.removeEventListener('change', watchResolution)
      source.removeEventListener('webglcontextlost', lost)
      source.removeEventListener('webglcontextrestored', restored)
      renderer?.dispose()
      for (const output of outputs.keys()) output.removeAttribute('data-ready')
    },
  }
}
