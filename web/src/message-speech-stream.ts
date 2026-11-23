import { DisplayError } from './errors'
import { streamMessageSpeechRPC } from './api'
import { messageSpeechCacheByteLimit, type MessageSpeechAudio } from './message-speech-audio'

type SpeechStreamEvents = {start(sampleRate: number): void; audio(chunk: ArrayBuffer): void}
type CompletedSpeech = {revision: string; audio: MessageSpeechAudio}
const maxPCMFrameBytes = 32 * 1024

export async function streamMessageSpeech(conversationId: string, messageId: string, signal: AbortSignal, events: SpeechStreamEvents): Promise<CompletedSpeech | undefined> {
  signal.throwIfAborted()
  let metadata: {sampleRate: number; revision: string} | undefined
  let receivedBytes = 0
  let chunks: ArrayBuffer[] | undefined = []

  for await (const {pcm, sampleRate, cacheRevision} of streamMessageSpeechRPC({conversationId, messageId}, {signal})) {
    signal.throwIfAborted()
    if (!pcm.byteLength || pcm.byteLength % 2 !== 0 || pcm.byteLength > maxPCMFrameBytes) {
      throw new DisplayError('收到无效的语音数据')
    }
    if (!metadata) {
      if (!Number.isSafeInteger(sampleRate) || sampleRate <= 0 || !cacheRevision) throw new DisplayError('收到无效的语音格式')
      metadata = {sampleRate, revision: cacheRevision}
      events.start(sampleRate)
    } else if (sampleRate !== 0 || cacheRevision !== '') {
      throw new DisplayError('收到重复的语音格式')
    }
    const chunk = Uint8Array.from(pcm).buffer
    receivedBytes += chunk.byteLength
    if (receivedBytes > messageSpeechCacheByteLimit) chunks = undefined
    chunks?.push(chunk)
    events.audio(chunk)
  }

  signal.throwIfAborted()
  if (!metadata) throw new DisplayError('语音服务未返回音频')
  return chunks ? {revision: metadata.revision, audio: {sampleRate: metadata.sampleRate, chunks}} : undefined
}
