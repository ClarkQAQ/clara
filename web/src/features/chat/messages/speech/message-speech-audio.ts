export type MessageSpeechAudio = {
  sampleRate: number
  chunks: readonly ArrayBuffer[]
}

export type MessageSpeechCache = {
  get(conversationId: string, messageId: string, text: string, revision: string): MessageSpeechAudio | undefined
  set(conversationId: string, messageId: string, text: string, revision: string, audio: MessageSpeechAudio): void
}

export const messageSpeechCacheByteLimit = 64 * 1024 * 1024

export function createMessageSpeechCache(): MessageSpeechCache {
  const entries = new Map<string, {audio: MessageSpeechAudio; bytes: number}>()
  let totalBytes = 0

  return {
    get(conversationId, messageId, text, revision) {
      const key = JSON.stringify([conversationId, messageId, text, revision])
      const entry = entries.get(key)
      if (!entry) return undefined
      entries.delete(key)
      entries.set(key, entry)
      return entry.audio
    },
    set(conversationId, messageId, text, revision, audio) {
      const bytes = audio.chunks.reduce((size, chunk) => size + chunk.byteLength, 0)
      if (!revision || !bytes || bytes > messageSpeechCacheByteLimit) return
      const key = JSON.stringify([conversationId, messageId, text, revision])
      const previous = entries.get(key)
      if (previous) {
        totalBytes -= previous.bytes
        entries.delete(key)
      }
      entries.set(key, {audio, bytes})
      totalBytes += bytes
      for (const [oldest, entry] of entries) {
        if (entries.size <= 64 && totalBytes <= messageSpeechCacheByteLimit) break
        entries.delete(oldest)
        totalBytes -= entry.bytes
      }
    },
  }
}

export type MessageSpeechPlayer = {
  append(chunk: ArrayBuffer): Promise<void>
  finish(chunks?: readonly ArrayBuffer[]): void
  stop(): void
}

type PlaybackEvents = {started(): void; ended(): void; failed(reason: unknown): void}
const blockSeconds = .12
const lookaheadSeconds = .6
const startDelaySeconds = .02
const maxPlaybackQueueBytes = 64 * 1024 * 1024

export function createMessageSpeechPlayer(context: AudioContext, sampleRate: number, events: PlaybackEvents): MessageSpeechPlayer {
  const blockBytes = Math.ceil(sampleRate * blockSeconds) * 2
  const pending: {view: DataView; offset: number}[] = []
  const sources = new Set<AudioBufferSourceNode>()
  let recording: Iterator<ArrayBuffer> | undefined
  let queuedBytes = 0
  let resume: (() => void) | undefined
  let scheduledUntil = 0
  let playing = false
  let finished = false
  let stopped = false

  function readSamples(output: Float32Array) {
    let position = 0
    while (position < output.length) {
      const head = pending[0]
      const count = Math.min((head.view.byteLength - head.offset) / 2, output.length - position)
      for (let index = 0; index < count; index++) {
        output[position + index] = head.view.getInt16(head.offset + index * 2, true) / 32768
      }
      position += count
      head.offset += count * 2
      if (head.offset === head.view.byteLength) pending.shift()
    }
    queuedBytes -= output.length * 2
    if (resume && queuedBytes <= maxPlaybackQueueBytes / 2) {
      resume()
      resume = undefined
    }
  }

  function enqueue(chunk: ArrayBuffer) {
    pending.push({view: new DataView(chunk), offset: 0})
    queuedBytes += chunk.byteLength
  }

  function blockReady() {
    while (recording && queuedBytes < blockBytes) {
      const chunk = recording.next()
      if (chunk.done) recording = undefined
      else enqueue(chunk.value)
    }
    return queuedBytes >= blockBytes || (finished && queuedBytes > 0)
  }

  function schedule() {
    if (stopped) return
    while (blockReady()) {
      const sampleCount = Math.min(blockBytes, queuedBytes) / 2
      const now = context.currentTime
      const startsAt = scheduledUntil > now ? scheduledUntil : now + startDelaySeconds
      if (sources.size && startsAt + sampleCount / sampleRate > now + lookaheadSeconds) break

      const buffer = context.createBuffer(1, sampleCount, sampleRate)
      readSamples(buffer.getChannelData(0))
      const source = context.createBufferSource()
      source.buffer = buffer
      source.onended = () => {
        if (!sources.delete(source)) return
        source.disconnect()
        try {
          schedule()
        } catch (reason) {
          events.failed(reason)
        }
      }
      try {
        source.connect(context.destination)
        source.start(startsAt)
      } catch (reason) {
        source.onended = null
        source.disconnect()
        throw reason
      }
      sources.add(source)
      scheduledUntil = startsAt + buffer.duration
      if (!playing) {
        playing = true
        events.started()
      }
    }
    if (finished && queuedBytes === 0 && sources.size === 0) events.ended()
  }

  return {
    async append(chunk) {
      if (queuedBytes + chunk.byteLength > maxPlaybackQueueBytes) await new Promise<void>(resolve => { resume = resolve })
      if (stopped) return
      enqueue(chunk)
      schedule()
    },
    finish(chunks) {
      if (stopped) return
      recording = chunks?.values()
      finished = true
      schedule()
    },
    stop() {
      stopped = true
      resume?.()
      resume = undefined
      recording = undefined
      pending.length = 0
      queuedBytes = 0
      for (const source of sources) {
        source.onended = null
        source.stop()
        source.disconnect()
      }
      sources.clear()
    },
  }
}
