import { useCallback, useLayoutEffect, useRef, useState } from 'react'
import { LoaderCircle } from 'lucide-react'
import { recognizeSpeechRPC } from './api'
import { startDictationAudio, waveformRate } from './dictation-audio'
import { DisplayError } from './errors'
import { ArrowUpIcon, CloseIcon, StopIcon } from './openai-icons'
import { usePreferences } from './preferences'
import { TooltipButton } from './tooltip'
import './composer-dictation.css'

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

type Dictation = ReturnType<typeof useDictation>

function Waveform({waveform}: Pick<Dictation, 'waveform'>) {
  const path = useRef<SVGPathElement>(null)
  const {reducedMotion} = usePreferences()
  useLayoutEffect(() => {
    const line = path.current!
    const svg = line.ownerSVGElement!
    const levels: number[] = []
    const spacing = 5
    function draw() {
      const width = svg.clientWidth
      let bars = ''
      for (let x = width - 3, i = levels.length - 1; x > -spacing; x -= spacing, i--) {
        const height = levels[i] ?? 0
        bars += `M${x} ${16 - height}v${height * 2 || .01}`
      }
      line.setAttribute('d', bars)
    }
    waveform.current = volume => {
      const level = Math.round(Math.min(1, Math.sqrt(volume) * 1.7) * 14)
      if (reducedMotion) levels[0] = level
      else levels.push(level)
      draw()
      if (!reducedMotion) line.animate({transform: [`translateX(${spacing}px)`, 'translateX(0)']}, 1000 / waveformRate)
    }
    draw()
    const observer = new ResizeObserver(draw)
    observer.observe(svg)
    return () => {
      waveform.current = undefined
      observer.disconnect()
    }
  }, [waveform, reducedMotion])
  return <svg className="dictation-wave" aria-hidden="true">
    <path ref={path} stroke="currentColor" strokeWidth="2" strokeLinecap="round" />
  </svg>
}

export function DictationBar({dictation, canSend}: {dictation: Dictation; canSend: boolean}) {
  const {phase, cancel, finish, waveform} = dictation
  const recording = phase === 'recording'
  const status = recording ? '正在听写' : phase === 'starting' ? '正在启动麦克风' : '正在识别语音'
  return <div className="dictation-bar">
    <span role="status" className="composer-stop-status">{status}</span>
    <TooltipButton className="icon" label="取消听写" side="above" onClick={cancel}><CloseIcon /></TooltipButton>
    <Waveform waveform={waveform} />
    <TooltipButton className="icon" label={recording ? '停止听写' : status} shortcut={recording ? 'Esc' : undefined}
      side="above" onClick={() => finish(false)} disabled={!recording}>
      {recording ? <StopIcon /> : <LoaderCircle aria-hidden="true" />}
    </TooltipButton>
    <TooltipButton className="send" label="识别并发送" side="above" disabled={!recording || !canSend}
      onClick={() => finish(true)}><ArrowUpIcon /></TooltipButton>
  </div>
}
