import { DisplayError } from '../../../../shared/errors/errors'

const sampleRate = 16000
const maxSeconds = 120
export const waveformRate = 12

function encodeDictationWav(samples: Float32Array) {
  if (!samples.length) throw new DisplayError('未录到声音，请重试')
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
  for (let i = 0; i < samples.length; i++) {
    const value = Math.max(-1, Math.min(1, samples[i]))
    wav.setInt16(44 + i * 2, Math.round(value * (value < 0 ? 32768 : 32767)), true)
  }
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

function microphoneError(error: unknown) {
  switch (error instanceof Error && error.name) {
    case 'NotAllowedError':
    case 'SecurityError':
      return new DisplayError('请允许浏览器使用麦克风')
    case 'NotFoundError':
      return new DisplayError('未找到麦克风')
    case 'NotReadableError':
      return new DisplayError('无法使用麦克风，请检查设备是否被占用')
    default:
      return new DisplayError('无法启动听写，请重试')
  }
}

type CaptureEvents = {
  level: (volume: number) => void
  limit: () => void
  failed: (error: unknown) => void
}

export async function startDictationAudio(signal: AbortSignal, events: CaptureEvents) {
  if (!navigator.mediaDevices?.getUserMedia || typeof AudioContext === 'undefined' ||
    typeof AudioWorkletNode === 'undefined' || typeof OfflineAudioContext === 'undefined') {
    throw new DisplayError('当前浏览器环境不支持听写')
  }
  let context: AudioContext | undefined
  let source: MediaStreamAudioSourceNode | undefined
  let processor: AudioWorkletNode | undefined
  let stream: MediaStream | undefined
  let timer: ReturnType<typeof setTimeout> | undefined
  let closed = false

  function release() {
    closed = true
    signal.removeEventListener('abort', release)
    clearTimeout(timer)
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
    events.failed(new DisplayError('录音中断，请重试'))
  }

  signal.throwIfAborted()
  signal.addEventListener('abort', release, {once: true})
  try {
    context = new AudioContext()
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
    const samples = new Float32Array(rate * maxSeconds)
    const interval = Math.round(rate / waveformRate)
    let length = 0
    let peak = 0
    processor.port.onmessage = ({data}: MessageEvent<Float32Array>) => {
      if (closed) return
      const count = Math.min(data.length, samples.length - length)
      samples.set(data.subarray(0, count), length)
      for (let i = 0; i < count; i++) {
        peak = Math.max(peak, Math.abs(data[i]))
        if (++length % interval === 0) {
          events.level(peak)
          peak = 0
        }
      }
      if (length === samples.length) events.limit()
    }
    source.connect(processor)
    timer = setTimeout(events.limit, maxSeconds * 1000)
    return async () => {
      release()
      const audio = await resample(samples.subarray(0, length), rate)
      signal.throwIfAborted()
      return encodeDictationWav(audio)
    }
  } catch (error) {
    if (!closed) release()
    throw microphoneError(error)
  }
}
