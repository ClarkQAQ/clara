import { useLayoutEffect, useRef, useState } from 'react'
import { usePreferences } from '../../../../web/src/shared/preferences/preferences-context'

const segmenter = new Intl.Segmenter(undefined, {granularity: 'grapheme'})
const frameInterval = 33
const prebuffer = 110
const finishWindow = 480
export const replyFadeDuration = 150

export type ReplyReveal = {from: number; to: number; at: number}
const noReveals: ReplyReveal[] = []

export function useReplyPlayback(text: string, step: bigint, epoch: number, enabled: boolean, animateInitial: boolean, terminal: boolean, revision = 0) {
  const {reducedMotion}=usePreferences()
  enabled=enabled&&!reducedMotion
  const [display, setDisplay] = useState(() => ({
    text: enabled ? (animateInitial ? '' : settledText(text, terminal)) : text,
    reveals: noReveals,
  }))
  const playback = useRef({
    text: '', shown: display.text, reveals: noReveals, step, epoch, revision, terminal: false, deadline: 0, end: 0,
    timer: undefined as number | undefined, fadeTimer: undefined as number | undefined,
    segments: undefined as Intl.Segments | undefined,
  })

  useLayoutEffect(() => {
    const state = playback.current
    return () => {
      window.clearTimeout(state.timer)
      window.clearTimeout(state.fadeTimer)
      state.timer = undefined
    }
  }, [])
  useLayoutEffect(() => {
    const state = playback.current
    function paint(value: string, animate = false) {
      window.clearTimeout(state.fadeTimer)
      if (animate && value.length > state.shown.length) {
        const at = performance.now()
        state.reveals = [
          ...state.reveals.filter(batch => at - batch.at < replyFadeDuration),
          {from: state.shown.length, to: value.length, at},
        ]
        state.fadeTimer = window.setTimeout(() => {
          state.reveals = noReveals
          setDisplay({text: state.shown, reveals: noReveals})
        }, replyFadeDuration)
      } else state.reveals = noReveals
      state.shown = value
      const reveals = state.reveals
      setDisplay(current => current.text === value && current.reveals === reveals
        ? current : {text: value, reveals})
    }
    function reset(value: string) {
      window.clearTimeout(state.timer)
      state.timer = undefined
      state.deadline = 0
      state.text = ''
      state.terminal = false
      state.segments = undefined
      state.end = 0
      state.step = step
      state.epoch = epoch
      state.revision = revision
      paint(value)
    }
    if (!enabled || state.epoch !== epoch || state.revision !== revision) {
      reset(enabled ? settledText(text, terminal) : text)
      return
    }
    if (state.step !== step) reset('')
    if (!text || !text.startsWith(state.shown)) {
      reset(settledText(text, terminal))
      return
    }
    if (text === state.shown) {
      window.clearTimeout(state.timer)
      state.timer = undefined
      return
    }

    const first = state.text === '' && state.shown === ''
    if (terminal && !state.terminal) state.deadline = performance.now() + finishWindow
    if (text !== state.text || terminal !== state.terminal) {
      state.segments = segmenter.segment(text)
      // The next chunk can extend the final grapheme, for example a ZWJ emoji.
      state.end = terminal ? text.length : state.segments.containing(text.length - 1)?.index ?? 0
      state.text = text
      state.terminal = terminal
    }
    function reveal() {
      state.timer = undefined
      const remaining = state.end - state.shown.length
      if (!remaining) return
      const frames = state.terminal ? Math.max(1, Math.ceil((state.deadline - performance.now()) / frameInterval)) : 12
      const index = state.shown.length + Math.ceil(remaining / frames) - 1
      const segment = state.segments?.containing(index)
      const end = segment ? segment.index + segment.segment.length : state.end
      paint(state.text.slice(0, end), true)
      if (end < state.end) state.timer = window.setTimeout(reveal, frameInterval)
    }
    if (state.timer === undefined && (state.shown.length < state.end || first)) {
      state.timer = window.setTimeout(reveal, first ? prebuffer : frameInterval)
    }
  }, [text, step, epoch, enabled, terminal, revision])

  return enabled ? display : {text, reveals: noReveals}
}

function settledText(text: string, terminal: boolean) {
  return terminal ? text : text.slice(0, segmenter.segment(text).containing(text.length - 1)?.index ?? 0)
}
