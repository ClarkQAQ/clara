import { t } from '../../../../../web/src/shared/i18n'
import { useLayoutEffect, useRef } from 'react'
import { LoaderCircle } from 'lucide-react'
import { waveformRate } from './dictation-audio'
import { ArrowUpIcon, CloseIcon, StopIcon } from '../../../../../web/src/shared/ui/openai-icons'
import { usePreferences } from '../../../../../web/src/shared/preferences/preferences-context'
import { TooltipButton } from '../../../../../web/src/shared/ui/tooltip'
import './composer-dictation.css'
import { useDictation } from './use-dictation'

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
  const {phase, cancel, finish, waveform, preview} = dictation
  const transcript = useRef<HTMLDivElement>(null)
  useLayoutEffect(() => {
    if (transcript.current) transcript.current.scrollTop = transcript.current.scrollHeight
  }, [preview])
  const recording = phase === 'recording'
  const status = recording ? t('chat.dictation.active') : phase === 'starting' ? t('chat.dictation.starting') : t('chat.dictation.recognizing')
  return <div className="dictation-bar">
    <span role="status" className="composer-stop-status">{status}</span>
    <TooltipButton className="icon" label={t('chat.dictation.cancel')} side="above" onClick={cancel}><CloseIcon /></TooltipButton>
    {preview ? <div ref={transcript} className="dictation-preview" aria-label={t('chat.dictation.preview')}>{preview}</div>
      : <Waveform waveform={waveform} />}
    <TooltipButton className="icon" label={recording ? t('chat.dictation.stop') : status} shortcut={recording ? 'Esc' : undefined}
      side="above" onClick={() => finish(false)} disabled={!recording}>
      {recording ? <StopIcon /> : <LoaderCircle aria-hidden="true" />}
    </TooltipButton>
    <TooltipButton className="send" label={t('chat.dictation.send')} side="above" disabled={!recording || !canSend}
      onClick={() => finish(true)}><ArrowUpIcon /></TooltipButton>
  </div>
}
