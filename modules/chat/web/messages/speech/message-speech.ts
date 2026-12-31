import { usePageRevision } from '../../../../../web/src/shared/api/page-events'
import { t } from '../../../../../web/src/shared/i18n'
import { useCallback, useEffect, useLayoutEffect, useRef, useState } from 'react'
import { api, streamMessageSpeechRPC } from '../../../../../web/src/shared/api/api'
import { DisplayError } from '../../../../../web/src/shared/errors/errors'
import { createMessageSpeechPlayer, type MessageSpeechCache, type MessageSpeechPlayer } from './message-speech-audio'
import { streamMessageSpeech } from './message-speech-stream'

export type MessageSpeechPhase = 'idle' | 'loading' | 'playing'

type ActiveMessageSpeech = {messageId: string; phase: Exclude<MessageSpeechPhase, 'idle'>}
type SpeechRequest = {
  messageId: string
  controller: AbortController
  player?: MessageSpeechPlayer
}

export function useMessageSpeech(conversationId: string, cache: MessageSpeechCache, report: (reason: unknown) => void, chatOpen: boolean) {
  const revision = usePageRevision(['voice', 'models'], chatOpen)
  const [enabled, setEnabled] = useState(false)
  const [active, setActive] = useState<ActiveMessageSpeech>()
  const current = useRef<SpeechRequest | undefined>(undefined)
  const audioContext = useRef<AudioContext | undefined>(undefined)

  useEffect(() => {
    if (!chatOpen) return
    let latest: AbortController | undefined
    function refresh() {
      latest?.abort()
      latest = new AbortController()
      const {signal} = latest
      void api.getSpeech({}, {signal}).then(value => {
        if (!signal.aborted) setEnabled(value.voices.length > 0)
      }).catch(() => {})
    }
    refresh()
    window.addEventListener('billing-changed', refresh)
    return () => {
      latest?.abort()
      window.removeEventListener('billing-changed', refresh)
    }
  }, [chatOpen, conversationId, revision])

  const release = useCallback(() => {
    const request = current.current
    if (!request) return
    current.current = undefined
    request.controller.abort()
    request.player?.stop()
  }, [])

  const stop = useCallback(() => {
    release()
    setActive(undefined)
  }, [release])

  useLayoutEffect(() => () => {
    release()
    const context = audioContext.current
    audioContext.current = undefined
    if (context && context.state !== 'closed') void context.close().catch(() => {})
  }, [release])

  async function play(request: SpeechRequest, text: string) {
    const {messageId, controller: {signal}} = request
    function fail(reason: unknown) {
      if (current.current !== request) return
      stop()
      report(reason)
    }

    try {
      const existing = audioContext.current
      const context = existing && existing.state !== 'closed' ? existing : new AudioContext()
      audioContext.current = context
      // Resume before awaiting the network to use the click's activation.
      if (context.state !== 'running') await context.resume()
      if (current.current !== request) return
      const {cacheRevision} = await api.getSpeech({}, {signal})
      if (current.current !== request) return
      if (!cacheRevision) {
        setEnabled(false)
        throw new DisplayError(() => t('error.reason.speech_not_configured'))
      }

      function preparePlayer(rate: number) {
        const player = createMessageSpeechPlayer(context, rate, {
          started() {
            if (current.current !== request) return
            setActive({messageId, phase: 'playing'})
          },
          ended() {
            if (current.current === request) stop()
          },
          failed: fail,
        })
        request.player = player
        return player
      }

      const cached = cache.get(conversationId, messageId, text, cacheRevision)
      if (cached) {
        preparePlayer(cached.sampleRate).finish(cached.chunks)
        return
      }

      const frames = streamMessageSpeechRPC({conversationId, messageId}, {signal})
      const completed = await streamMessageSpeech(frames, signal, preparePlayer)
      if (current.current !== request) return
      if (completed) cache.set(conversationId, messageId, text, completed.revision, completed.audio)
    } catch (reason) {
      fail(reason)
    }
  }

  function toggle(messageId: string, text: string) {
    if (current.current?.messageId === messageId) return stop()
    release()
    const next = {messageId, controller: new AbortController()}
    current.current = next
    setActive({messageId, phase: 'loading'})
    void play(next, text)
  }

  return {enabled: enabled || !!active, active, toggle, stop}
}
