import { expect, test } from 'bun:test'
import { createMessageSpeechCache, createMessageSpeechPlayer, messageSpeechCacheByteLimit } from './src/message-speech-audio'

test('speech cache matches the message text and voice revision and evicts the least recently used entry', () => {
  const cache = createMessageSpeechCache()
  const audio = {sampleRate: 24000, chunks: [new ArrayBuffer(2)]}
  for (let index = 0; index < 64; index++) cache.set('chat one', String(index), 'message text', 'voice one', audio)

  expect(cache.get('chat one', '0', 'message text', 'voice one')).toBe(audio)
  expect(cache.get('chat two', '0', 'message text', 'voice one')).toBeUndefined()
  expect(cache.get('chat one', '0', 'edited text', 'voice one')).toBeUndefined()
  expect(cache.get('chat one', '0', 'message text', 'voice two')).toBeUndefined()
  expect(createMessageSpeechCache().get('chat one', '0', 'message text', 'voice one')).toBeUndefined()

  cache.set('chat one', 'new message', 'message text', 'voice one', audio)
  expect(cache.get('chat one', '0', 'message text', 'voice one')).toBe(audio)
  expect(cache.get('chat one', '1', 'message text', 'voice one')).toBeUndefined()
  expect(cache.get('chat one', 'new message', 'message text', 'voice one')).toBe(audio)
})

test('speech cache limits total bytes and skips oversized clips', () => {
  const cache = createMessageSpeechCache()
  const clip = {sampleRate: 24000, chunks: [new ArrayBuffer(messageSpeechCacheByteLimit / 2)]}
  cache.set('chat', 'one', 'message text', 'revision', clip)
  cache.set('chat', 'two', 'message text', 'revision', clip)
  cache.set('chat', 'three', 'message text', 'revision', clip)
  expect(cache.get('chat', 'one', 'message text', 'revision')).toBeUndefined()
  expect(cache.get('chat', 'two', 'message text', 'revision')).toBe(clip)
  expect(cache.get('chat', 'three', 'message text', 'revision')).toBe(clip)

  cache.set('chat', 'oversized', 'message text', 'revision', {...clip, chunks: [...clip.chunks, ...clip.chunks, new ArrayBuffer(2)]})
  expect(cache.get('chat', 'oversized', 'message text', 'revision')).toBeUndefined()
  expect(cache.get('chat', 'two', 'message text', 'revision')).toBe(clip)
})

class TestSource {
  buffer?: {duration: number; samples: Float32Array}
  startsAt = 0
  stopped = false
  onended: (() => void) | null = null
  connect() {}
  disconnect() {}
  start(at: number) { this.startsAt = at }
  stop() { this.stopped = true }
}

function playbackFixture() {
  const sources: TestSource[] = []
  const audio = {
    currentTime: 0,
    destination: {},
    createBuffer(_channels: number, length: number, sampleRate: number) {
      const samples = new Float32Array(length)
      return {duration: length / sampleRate, samples, getChannelData: () => samples}
    },
    createBufferSource() {
      const source = new TestSource()
      sources.push(source)
      return source
    },
  }
  const status: string[] = []
  const player = createMessageSpeechPlayer(audio as unknown as AudioContext, 8000, {
    started: () => status.push('playing'),
    ended: () => status.push('ended'),
    failed: reason => { throw reason },
  })
  return {player, audio, sources, status}
}

test('playback starts with enough samples and finishes the tail after the stream ends', () => {
  const {player, audio, sources, status} = playbackFixture()
  const half = new ArrayBuffer(960)
  new DataView(half).setInt16(0, -16384, true)

  player.append(half)
  expect(status).toEqual([])
  player.append(half)
  expect(status).toEqual(['playing'])
  expect(sources[0].buffer?.samples[0]).toBe(-.5)
  expect(sources[0].buffer?.samples[480]).toBe(-.5)

  player.append(half)
  player.finish()
  expect(sources).toHaveLength(2)
  expect(sources[1].startsAt).toBeCloseTo(sources[0].startsAt + .12)
  expect(sources[1].buffer?.duration).toBeCloseTo(.06)
  audio.currentTime = .14
  sources[0].onended?.()
  expect(status).toEqual(['playing'])
  audio.currentTime = .20
  sources[1].onended?.()
  expect(status).toEqual(['playing', 'ended'])
})

test('schedules about half a second of audio and clears scheduled and queued samples when stopped', () => {
  const {player, audio, sources, status} = playbackFixture()
  player.append(new ArrayBuffer(8000 * 2))
  expect(sources).toHaveLength(4)
  const endFirst = sources[0].onended

  audio.currentTime = .14
  endFirst?.()
  expect(sources).toHaveLength(6)
  const endNext = sources[1].onended
  player.stop()
  endNext?.()
  player.finish()

  expect(sources.slice(1).every(source => source.stopped && source.onended === null)).toBe(true)
  expect(sources).toHaveLength(6)
  expect(status).toEqual(['playing'])
})
