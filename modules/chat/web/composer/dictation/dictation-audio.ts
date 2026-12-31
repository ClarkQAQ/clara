import { t } from '../../../../../web/src/shared/i18n'
import { getLimits, refreshLimits } from '../../../../../web/src/shared/api/limits'
import { liveDictation, writePCM } from './live-dictation'
import { DisplayError } from '../../../../../web/src/shared/errors/errors'

const sampleRate = 16000
export const waveformRate = 12

function encodeDictationWav(samples: Float32Array) {
  if (!samples.length) throw new DisplayError(() => t('chat.dictation.silent'))
  const bytes = new Uint8Array(44 + samples.length * 2)
  const wav = new DataView(bytes.buffer)
  const encoder = new TextEncoder()
  bytes.set(encoder.encode('RIFF'))
  wav.setUint32(4, bytes.length - 8, true)
  bytes.set(encoder.encode('WAVEfmt '), 8)
  wav.setUint32(16, 16, true)
  wav.setUint16(20, 1, true)
  wav.setUint16(22, 1, true)
  wav.setUint32(24, sampleRate, true)
  wav.setUint32(28, sampleRate * 2, true)
  wav.setUint16(32, 2, true)
  wav.setUint16(34, 16, true)
  bytes.set(encoder.encode('data'), 36)
  wav.setUint32(40, bytes.length - 44, true)
  writePCM(new DataView(bytes.buffer, 44), samples)
  return bytes
}

async function resample(samples: Float32Array, rate: number) {
  if (rate === sampleRate || !samples.length) return samples
  const length = Math.max(1, Math.round(samples.length * sampleRate / rate))
  const context = new OfflineAudioContext(1, length, sampleRate)
  const buffer = context.createBuffer(1, samples.length, rate)
  buffer.getChannelData(0).set(samples)
  const source = context.createBufferSource()
  source.buffer = buffer
  source.connect(context.destination)
  source.start()
  return (await context.startRendering()).getChannelData(0)
}

function captureContext() {
  try {
    return new AudioContext({sampleRate})
  } catch {
    return new AudioContext()
  }
}

function microphoneError(error: unknown) {
  switch (error instanceof Error && error.name) {
    case 'NotAllowedError':
    case 'SecurityError':
      return new DisplayError(() => t('chat.dictation.permission'))
    case 'NotFoundError':
      return new DisplayError(() => t('chat.dictation.notFound'))
    case 'NotReadableError':
      return new DisplayError(() => t('chat.dictation.busy'))
    default:
      return new DisplayError(() => t('chat.dictation.startFailed'))
  }
}

type CaptureEvents = {
  level: (volume: number) => void
  preview: (text: string) => void
  failed: (error: unknown, completed?: string) => void
}

export async function startDictationAudio(signal: AbortSignal, events: CaptureEvents) {
  if (!navigator.mediaDevices?.getUserMedia || typeof AudioContext === 'undefined' ||
    typeof AudioWorkletNode === 'undefined' || typeof OfflineAudioContext === 'undefined') {
    throw new DisplayError(() => t('chat.dictation.unsupported'))
  }
  let context: AudioContext | undefined
  let source: MediaStreamAudioSourceNode | undefined
  let processor: AudioWorkletNode | undefined
  let stream: MediaStream | undefined
  let closed = false

  function release() {
    closed = true
    signal.removeEventListener('abort', release)
    if (processor) {
      processor.onprocessorerror = null
      processor.port.onmessage = null
      processor.port.close()
    }
    source?.disconnect()
    stream?.getTracks().forEach(track => {
      track.removeEventListener('ended', interrupted)
      track.stop()
    })
    void context?.close().catch(() => {})
  }

  function interrupted() {
    if (closed) return
    release()
    events.failed(new DisplayError(() => t('chat.dictation.interrupted')))
  }

  signal.throwIfAborted()
  signal.addEventListener('abort', release, {once: true})
  try {
    context = captureContext()
    const worklet = new URL('./dictation-worklet.js?no-inline', import.meta.url)
    await Promise.all([
      context.resume(),
      context.audioWorklet.addModule(worklet),
      navigator.mediaDevices.getUserMedia({audio: {channelCount: 1}}).then(input => {
        if (closed) input.getTracks().forEach(track => track.stop())
        else stream = input
      }),
    ])
    signal.throwIfAborted()
    const track = stream?.getAudioTracks()[0]
    if (!stream || !track || track.readyState === 'ended') throw new DOMException('', 'NotFoundError')
    track.addEventListener('ended', interrupted, {once: true})
    source = context.createMediaStreamSource(stream)
    processor = new AudioWorkletNode(context, 'clara-dictation', {
      channelCount: 1, channelCountMode: 'explicit', numberOfOutputs: 0,
    })
    processor.onprocessorerror = interrupted
    const rate = context.sampleRate
    const blocks: Float32Array[] = []
    const live = rate === sampleRate ? liveDictation(signal, events, blocks) : undefined
    const interval = Math.round(rate / waveformRate)
    let samples = new Float32Array(interval)
    let position = 0
    function push(block: Float32Array) {
      if (live) live.push(block)
      else blocks.push(block)
    }
    let length = 0
    let peak = 0
    processor.port.onmessage = ({data}: MessageEvent<Float32Array>) => {
      if (closed) return
      for (let i = 0; i < data.length; i++) {
        samples[position++] = data[i]
        length++
        peak = Math.max(peak, Math.abs(data[i]))
        if (position === interval) {
          push(samples)
          samples = new Float32Array(interval)
          position = 0
          events.level(peak)
          peak = 0
        }
      }
    }
    source.connect(processor)
    return async function* recordings() {
      release()
      if (!length) throw new DisplayError(() => t('chat.dictation.silent'))
      if (position) push(samples.subarray(0, position))
      const transcript = await live?.finish()
      signal.throwIfAborted()
      if (transcript !== undefined) {
        yield transcript
        return
      }
      await refreshLimits(signal)
      signal.throwIfAborted()
      const limits = getLimits()
      const maxSamples = Math.min(sampleRate * limits.asr_seconds, Math.floor((limits.asr_bytes - 44) / 2))
      if (maxSamples < 1) throw new DisplayError(() => t('chat.dictation.capacity'))
      const segmentSize = Math.max(1, Math.floor(maxSamples * rate / sampleRate))
      let block = 0
      let offset = 0
      while (length > 0) {
        signal.throwIfAborted()
        const part = new Float32Array(Math.min(length, segmentSize))
        for (let i = 0; i < part.length;) {
          const data = blocks[block]
          const count = Math.min(part.length - i, data.length - offset)
          part.set(data.subarray(offset, offset + count), i)
          i += count
          offset += count
          if (offset === data.length) {
            delete blocks[block++]
            offset = 0
          }
        }
        length -= part.length
        const audio = await resample(part, rate)
        signal.throwIfAborted()
        yield encodeDictationWav(audio)
      }
    }
  } catch (error) {
    if (!closed) release()
    throw microphoneError(error)
  }
}
