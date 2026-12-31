import { t } from '../../../../../web/src/shared/i18n'
import { DisplayError } from '../../../../../web/src/shared/errors/errors'
import { messageSpeechCacheByteLimit, type MessageSpeechAudio, type MessageSpeechPlayer } from './message-speech-audio'
import type { StreamMessageSpeechResponse } from '../../../../../web/src/rpc/cloud/v1/workspace_pb'

type CompletedSpeech = {revision: string; audio: MessageSpeechAudio}
const maxPCMFrameBytes = 32 * 1024

export async function streamMessageSpeech(
  frames: AsyncIterable<StreamMessageSpeechResponse>, signal: AbortSignal, preparePlayer: (rate: number) => MessageSpeechPlayer,
): Promise<CompletedSpeech | undefined> {
  signal.throwIfAborted()
  let metadata: {sampleRate: number; revision: string} | undefined
  let player: MessageSpeechPlayer | undefined
  let receivedBytes = 0
  const chunks: ArrayBuffer[] = []

  for await (const {pcm, sampleRate, cacheRevision, waitForCompletion} of frames) {
    signal.throwIfAborted()
    if (!pcm.byteLength || pcm.byteLength % 2 !== 0 || pcm.byteLength > maxPCMFrameBytes) {
      throw new DisplayError(() => t('chat.speech.invalid'))
    }
    if (!metadata) {
      if (!Number.isSafeInteger(sampleRate) || sampleRate <= 0 || !cacheRevision) throw new DisplayError(() => t('chat.speech.format'))
      metadata = {sampleRate, revision: cacheRevision}
      if (!waitForCompletion) player = preparePlayer(sampleRate)
    } else if (sampleRate !== 0 || cacheRevision !== '' || waitForCompletion) {
      throw new DisplayError(() => t('chat.speech.duplicate'))
    }
    const chunk = Uint8Array.from(pcm).buffer
    receivedBytes += chunk.byteLength
    if (!player || receivedBytes <= messageSpeechCacheByteLimit) chunks.push(chunk)
    else chunks.length = 0
    await player?.append(chunk)
  }

  signal.throwIfAborted()
  if (!metadata) throw new DisplayError(() => t('chat.speech.noAudio'))
  if (player) player.finish()
  else preparePlayer(metadata.sampleRate).finish(chunks)
  if (receivedBytes > messageSpeechCacheByteLimit) return
  return {revision: metadata.revision, audio: {sampleRate: metadata.sampleRate, chunks}}
}
