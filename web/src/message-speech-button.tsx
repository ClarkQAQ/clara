import { LoaderCircle } from 'lucide-react'
import type { MessageSpeechPhase } from './message-speech'
import { SpeakerIcon, StopIcon } from './openai-icons'
import { TooltipButton } from './tooltip'
import './message-speech.css'

export type MessageSpeechAction = {phase: MessageSpeechPhase; onClick: () => void}

export function MessageSpeechButton({ phase, onClick, inMenu }: MessageSpeechAction & {inMenu?: boolean}) {
  const loading = phase === 'loading'
  const playing = phase === 'playing'
  const label = loading ? '正在加载语音' : playing ? '停止朗读' : '朗读'

  if (inMenu) return <button type="button" className="nav-row message-speech" data-speech-phase={phase}
    aria-busy={loading || undefined} aria-disabled={loading || undefined} onClick={() => {
      if (!loading) onClick()
    }}>
    {loading ? <LoaderCircle aria-hidden="true" /> : playing ? <StopIcon /> : <SpeakerIcon />}
    {label}
  </button>

  return <TooltipButton className="icon message-speech" label={label} side="above"
    data-speech-phase={phase} aria-busy={loading || undefined} aria-disabled={loading || undefined}
    onClick={() => {
      if (!loading) onClick()
    }}>
    {loading ? <LoaderCircle aria-hidden="true" /> : <SpeakerIcon className="message-speech-speaker" />}
    {playing && <StopIcon className="message-speech-stop" />}
  </TooltipButton>
}
