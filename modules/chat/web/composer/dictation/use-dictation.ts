import { t } from '../../../../../web/src/shared/i18n'
import { useCallback, useLayoutEffect, useRef, useState } from 'react'
import { recognizeSpeechRPC } from '../../../../../web/src/shared/api/api'
import { startDictationAudio } from './dictation-audio'
import { DisplayError } from '../../../../../web/src/shared/errors/errors'

type DictationPhase = 'idle' | 'starting' | 'recording' | 'recognizing'
type Request = {
  controller: AbortController
  stop?: Awaited<ReturnType<typeof startDictationAudio>>
}

type DictationOptions = {
  active: boolean
  onResult: (text: string, send: boolean) => void
  report: (error: unknown) => void
}

export function useDictation(options: DictationOptions) {
  const [phase, setPhase] = useState<DictationPhase>('idle')
  const [preview, setPreview] = useState('')
  const current = useRef<Request>(undefined)
  const callbacks = useRef(options)
  const waveform = useRef<(volume: number) => void>(undefined)

  const cancel = useCallback(() => {
    const request = current.current
    if (!request) return
    current.current = undefined
    request.controller.abort()
    setPreview('')
    setPhase('idle')
  }, [])

  useLayoutEffect(() => {
    callbacks.current = options
    if (!options.active) cancel()
  })
  useLayoutEffect(() => () => current.current?.controller.abort(), [])

  function fail(request: Request, error: unknown) {
    if (request.controller.signal.aborted) return
    cancel()
    callbacks.current.report(error)
  }

  function finish(send: boolean) {
    const request = current.current
    if (!request?.stop) return
    const {stop, controller: {signal}} = request
    request.stop = undefined
    setPhase('recognizing')
    const recordings = stop()
    async function transcribe(request: Request) {
      let text = ''
      try {
        for await (const audio of recordings) {
          text += typeof audio === 'string' ? audio : (await recognizeSpeechRPC({audio}, {signal})).text
          signal.throwIfAborted()
        }
        if (!text.trim()) throw new DisplayError(() => t('chat.dictation.empty'))
      } catch (error) {
        if (!signal.aborted && text.trim()) callbacks.current.onResult(text.trim(), false)
        fail(request, error)
        return
      }
      current.current = undefined
      setPreview('')
      setPhase('idle')
      callbacks.current.onResult(text.trim(), send)
    }
    void transcribe(request)
  }

  function start() {
    if (!options.active || current.current) return
    const request: Request = {controller: new AbortController()}
    current.current = request
    setPhase('starting')
    const {signal} = request.controller
    void startDictationAudio(signal, {
      level: volume => waveform.current?.(volume),
      preview: setPreview,
      failed: (error, completed) => {
        if (!signal.aborted && completed?.trim()) callbacks.current.onResult(completed.trim(), false)
        fail(request, error)
      },
    }).then(stop => {
      if (signal.aborted) return
      request.stop = stop
      setPhase('recording')
    }).catch(error => fail(request, error))
  }

  return {phase, start, finish, cancel, waveform, preview}
}
