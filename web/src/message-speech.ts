import { useCallback, useEffect, useLayoutEffect, useRef, useState } from 'react'
import { api } from './api'
import { DisplayError, reasonMessage } from './errors'
import { createMessageSpeechPlayer, type MessageSpeechCache, type MessageSpeechPlayer } from './message-speech-audio'
import { streamMessageSpeech } from './message-speech-stream'

export { createMessageSpeechCache, type MessageSpeechCache } from './message-speech-audio'

export type MessageSpeechPhase = 'idle' | 'loading' | 'playing'

type ActiveMessageSpeech = {messageId: string; phase: Exclude<MessageSpeechPhase, 'idle'>}
type SpeechRequest = {
  messageId: string
  controller: AbortController
  player?: MessageSpeechPlayer
  playing: boolean
}

export function useMessageSpeech(conversationId: string, cache: MessageSpeechCache, report: (reason: unknown) => void, chatOpen: boolean) {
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
    window.addEventListener('focus', refresh)
    return () => {
      latest?.abort()
      window.removeEventListener('billing-changed', refresh)
      window.removeEventListener('focus', refresh)
    }
  }, [chatOpen, conversationId])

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
        throw new DisplayError(reasonMessage('speech_not_configured'))
      }

      function preparePlayer(rate: number) {
        const player = createMessageSpeechPlayer(context, rate, {
          started() {
            if (current.current !== request) return
            request.playing = true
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
        const player = preparePlayer(cached.sampleRate)
        for (const chunk of cached.chunks) player.append(chunk)
        player.finish()
        return
      }

      const completed = await streamMessageSpeech(conversationId, messageId, signal, {
        start: preparePlayer,
        audio: chunk => request.player?.append(chunk),
      })
      if (current.current !== request) return
      request.player?.finish()
      if (completed) cache.set(conversationId, messageId, text, completed.revision, completed.audio)
    } catch (reason) {
      fail(reason)
    }
  }

  function toggle(messageId: string, text: string) {
    const request = current.current
    if (request?.messageId === messageId) {
      if (request.playing) stop()
      return
    }
    release()
    const next = {messageId, controller: new AbortController(), playing: false}
    current.current = next
    setActive({messageId, phase: 'loading'})
    void play(next, text)
  }

  return {enabled: enabled || !!active, active, toggle, stop}
}
