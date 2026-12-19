import { useCallback, useLayoutEffect, useRef, useState } from 'react'
import { recognizeSpeechRPC } from '../../../../shared/api/api'
import { startDictationAudio } from './dictation-audio'
import { DisplayError } from '../../../../shared/errors/errors'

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
  const current = useRef<Request>(undefined)
  const callbacks = useRef(options)
  const waveform = useRef<(volume: number) => void>(undefined)

  const cancel = useCallback(() => {
    const request = current.current
    if (!request) return
    current.current = undefined
    request.controller.abort()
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
    void stop().then(async audio => {
      if (signal.aborted) return
      const result = await recognizeSpeechRPC({audio}, {signal})
      if (signal.aborted) return
      const text = result.text.trim()
      if (!text) throw new DisplayError('未识别到语音，请重试')
      current.current = undefined
      setPhase('idle')
      callbacks.current.onResult(text, send)
    }).catch(error => fail(request, error))
  }

  function start() {
    if (!options.active || current.current) return
    const request: Request = {controller: new AbortController()}
    current.current = request
    setPhase('starting')
    const {signal} = request.controller
    void startDictationAudio(signal, {
      level: volume => waveform.current?.(volume),
      limit: () => finish(false),
      failed: error => fail(request, error),
    }).then(stop => {
      if (signal.aborted) return
      request.stop = stop
      setPhase('recording')
    }).catch(error => fail(request, error))
  }

  return {phase, start, finish, cancel, waveform}
}
