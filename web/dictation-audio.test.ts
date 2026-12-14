import { expect, test } from 'bun:test'
import { startDictationAudio } from './src/dictation-audio'

function microphone() {
  const request = new AbortController()
  const track = Object.assign(new EventTarget(), {stop() { stopped++ }})
  const stream = {getTracks: () => [track], getAudioTracks: () => [track]}
  const mediaDevices = {getUserMedia: async () => stream}
  const port = {close() { closed++ }, onmessage: (_: {data: Float32Array}) => {}}
  const levels: number[] = []
  const errors: unknown[] = []
  let stopped = 0, closed = 0, released = 0
  const globals = {
    navigator: {mediaDevices},
    AudioWorkletNode: class {port = port},
    OfflineAudioContext: class {},
    AudioContext: class {
      sampleRate = 16000
      audioWorklet = {addModule: async () => {}}
      async resume() {}
      async close() { released++ }
      createMediaStreamSource() { return {connect() {}, disconnect() {}} }
    },
  }
  const originals = Object.keys(globals).map(name => [name, Object.getOwnPropertyDescriptor(globalThis, name)] as const)
  for (const [name, value] of Object.entries(globals)) Object.defineProperty(globalThis, name, {value, configurable: true})
  return {
    mediaDevices, request, stream, track, levels, errors,
    start(limit = () => {}) {
      return startDictationAudio(request.signal, {limit, level: value => levels.push(value), failed: error => errors.push(error)})
    },
    capture(data: Float32Array) { port.onmessage?.({data}) },
    resources: () => ({stopped, closed, released}),
    [Symbol.dispose]() {
      request.abort()
      for (const [name, descriptor] of originals) {
        if (descriptor) Object.defineProperty(globalThis, name, descriptor)
        else Reflect.deleteProperty(globalThis, name)
      }
    },
  }
}

test('dictation writes signed little-endian PCM16 mono WAV and releases the input before encoding', async () => {
  using mic = microphone()
  const stop = await mic.start()
  mic.capture(Float32Array.of(-2, -.5, 0))
  mic.capture(Float32Array.of(.5, 2))
  const pending = stop()
  expect(mic.resources()).toEqual({stopped: 1, closed: 1, released: 1})
  const bytes = await pending
  const wav = new DataView(bytes.buffer)
  const tag = (start: number, size: number) => new TextDecoder().decode(bytes.subarray(start, start + size))
  expect(tag(0, 4)).toBe('RIFF')
  expect(wav.getUint32(4, true)).toBe(bytes.length - 8)
  expect(tag(8, 8)).toBe('WAVEfmt ')
  expect(wav.getUint16(20, true)).toBe(1)
  expect(wav.getUint16(22, true)).toBe(1)
  expect(wav.getUint32(24, true)).toBe(16000)
  expect(wav.getUint32(28, true)).toBe(32000)
  expect(wav.getUint16(32, true)).toBe(2)
  expect(wav.getUint16(34, true)).toBe(16)
  expect(tag(36, 4)).toBe('data')
  expect(wav.getUint32(40, true)).toBe(10)
  expect([44, 46, 48, 50, 52].map(offset => wav.getInt16(offset, true))).toEqual([-32768, -16384, 0, 16384, 32767])
})

test('the 120-second cap stops on the last sample and ignores trailing blocks', async () => {
  using mic = microphone()
  let recording: Promise<Uint8Array> | undefined
  const stop = await mic.start(() => { recording = stop() })
  mic.capture(Float32Array.of(-.25))
  mic.capture(new Float32Array(16000 * 120 - 2))
  expect(recording).toBeUndefined()
  expect(mic.levels.slice(0, 2)).toEqual([.25, 0])
  mic.capture(Float32Array.of(.5, 1))
  mic.capture(Float32Array.of(-1))
  const bytes = await recording!
  expect(bytes.length).toBe(44 + 16000 * 120 * 2)
  expect(new DataView(bytes.buffer).getInt16(bytes.length - 2, true)).toBe(16384)
  expect(mic.resources()).toEqual({stopped: 1, closed: 1, released: 1})
})

test('canceling while microphone permission is pending stops the late stream', async () => {
  using mic = microphone()
  const {promise, resolve} = Promise.withResolvers<typeof mic.stream>()
  mic.mediaDevices.getUserMedia = () => promise
  const pending = mic.start()
  mic.request.abort()
  resolve(mic.stream)
  await expect(pending).rejects.toThrow()
  expect(mic.resources()).toEqual({stopped: 1, closed: 0, released: 1})
})

test('canceling a recording releases the microphone and ignores late events', async () => {
  using mic = microphone()
  await mic.start()
  mic.request.abort()
  mic.capture(new Float32Array(16000))
  mic.track.dispatchEvent(new Event('ended'))
  expect(mic.levels).toEqual([])
  expect(mic.errors).toEqual([])
  expect(mic.resources()).toEqual({stopped: 1, closed: 1, released: 1})
})

test('permission failures, lost input and empty captures produce actionable errors', async () => {
  using mic = microphone()
  mic.mediaDevices.getUserMedia = async () => { throw new DOMException('', 'NotAllowedError') }
  await expect(mic.start()).rejects.toThrow('请允许浏览器使用麦克风')
  mic.mediaDevices.getUserMedia = async () => mic.stream
  const stop = await mic.start()
  await expect(stop()).rejects.toThrow('未录到声音')
  await mic.start()
  mic.track.dispatchEvent(new Event('ended'))
  expect(mic.errors).toEqual([new Error('录音中断，请重试')])
  expect(mic.resources()).toEqual({stopped: 2, closed: 2, released: 3})
})
