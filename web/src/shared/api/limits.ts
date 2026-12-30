import { useSyncExternalStore } from 'react'
import { applyWebTimeouts } from './timeouts'
import { api } from './api'

const defaults = {
  pdf_bytes: 128 << 20,
  image_bytes: 128 << 20,
  office_bytes: 128 << 20,
  text_bytes: 128 << 20,
  audio_bytes: 128 << 20,
  video_bytes: 128 << 20,
  message_bytes: 512 << 10,
  inbox_bytes: 512 << 10,
  answer_bytes: 32 << 10,
  search_bytes: 8192,
  image_pixels: 32000000,
  asr_bytes: 32 << 20,
  asr_seconds: 600,
  tick_retention: 7 * 24 * 3600000,
  temporary_ttl: 24 * 3600000,
}

const listeners = new Set<() => void>()
let current = defaults
let generation = 0

export function getLimits() {
  return current
}

function subscribe(listener: () => void) {
  listeners.add(listener)
  return () => { listeners.delete(listener) }
}

export function useLimits() {
  return useSyncExternalStore(subscribe, getLimits)
}

export async function refreshLimits(signal?: AbortSignal) {
  const request = ++generation
  const {limits, liveDictation} = await api.getClientLimits({}, {signal})
  if (signal?.aborted || request !== generation) return liveDictation
  const next = {...defaults}
  for (const name of Object.keys(defaults) as Array<keyof typeof defaults>) {
    if (limits[name] !== undefined) next[name] = Number(limits[name])
  }
  applyWebTimeouts(limits)
  current = next
  for (const notify of listeners) notify()
  return liveDictation
}
