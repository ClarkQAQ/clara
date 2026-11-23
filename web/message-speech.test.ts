import { expect, test } from 'bun:test'
import { createMessageSpeechCache, createMessageSpeechPlayer, messageSpeechCacheByteLimit } from './src/message-speech-audio'

test('朗读缓存按消息正文和音色版本命中，并淘汰最久未使用的条目', () => {
  const cache = createMessageSpeechCache()
  const audio = {sampleRate: 24000, chunks: [new ArrayBuffer(2)]}
  for (let index = 0; index < 64; index++) cache.set('聊天一', String(index), '正文', '音色一', audio)

  expect(cache.get('聊天一', '0', '正文', '音色一')).toBe(audio)
  expect(cache.get('聊天二', '0', '正文', '音色一')).toBeUndefined()
  expect(cache.get('聊天一', '0', '改后的正文', '音色一')).toBeUndefined()
  expect(cache.get('聊天一', '0', '正文', '音色二')).toBeUndefined()
  expect(createMessageSpeechCache().get('聊天一', '0', '正文', '音色一')).toBeUndefined()

  cache.set('聊天一', '新消息', '正文', '音色一', audio)
  expect(cache.get('聊天一', '0', '正文', '音色一')).toBe(audio)
  expect(cache.get('聊天一', '1', '正文', '音色一')).toBeUndefined()
  expect(cache.get('聊天一', '新消息', '正文', '音色一')).toBe(audio)
})

test('朗读缓存限制总字节数并跳过超大录音', () => {
  const cache = createMessageSpeechCache()
  const clip = {sampleRate: 24000, chunks: [new ArrayBuffer(messageSpeechCacheByteLimit / 2)]}
  cache.set('聊天', '一', '正文', '版本', clip)
  cache.set('聊天', '二', '正文', '版本', clip)
  cache.set('聊天', '三', '正文', '版本', clip)
  expect(cache.get('聊天', '一', '正文', '版本')).toBeUndefined()
  expect(cache.get('聊天', '二', '正文', '版本')).toBe(clip)
  expect(cache.get('聊天', '三', '正文', '版本')).toBe(clip)

  cache.set('聊天', '过大', '正文', '版本', {...clip, chunks: [...clip.chunks, ...clip.chunks, new ArrayBuffer(2)]})
  expect(cache.get('聊天', '过大', '正文', '版本')).toBeUndefined()
  expect(cache.get('聊天', '二', '正文', '版本')).toBe(clip)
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
    started: () => status.push('播放'),
    ended: () => status.push('结束'),
    failed: reason => { throw reason },
  })
  return {player, audio, sources, status}
}

test('收到足够采样即播放，音频流结束后播完尾段', () => {
  const {player, audio, sources, status} = playbackFixture()
  const half = new ArrayBuffer(960)
  new DataView(half).setInt16(0, -16384, true)

  player.append(half)
  expect(status).toEqual([])
  player.append(half)
  expect(status).toEqual(['播放'])
  expect(sources[0].buffer?.samples[0]).toBe(-.5)
  expect(sources[0].buffer?.samples[480]).toBe(-.5)

  player.append(half)
  player.finish()
  expect(sources).toHaveLength(2)
  expect(sources[1].startsAt).toBeCloseTo(sources[0].startsAt + .12)
  expect(sources[1].buffer?.duration).toBeCloseTo(.06)
  audio.currentTime = .14
  sources[0].onended?.()
  expect(status).toEqual(['播放'])
  audio.currentTime = .20
  sources[1].onended?.()
  expect(status).toEqual(['播放', '结束'])
})

test('只排程接下来约半秒的采样，停止时清除已排程和等候中的音频', () => {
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
  expect(status).toEqual(['播放'])
})
