import { LoaderCircle } from 'lucide-react'
import type { MessageSpeechPhase } from './message-speech'
import { SpeakerIcon, StopIcon } from './openai-icons'
import { TooltipButton } from './tooltip'
import './message-speech.css'

export function MessageSpeechButton({ phase, onClick }: { phase: MessageSpeechPhase; onClick: () => void }) {
  const loading = phase === 'loading'
  const playing = phase === 'playing'
  const label = loading ? '正在加载语音' : playing ? '停止朗读' : '朗读'

  return <TooltipButton className="icon message-speech" label={label} side="above"
    data-speech-phase={phase} aria-busy={loading || undefined} aria-disabled={loading || undefined}
    onClick={() => {
      if (!loading) onClick()
    }}>
    {loading ? <LoaderCircle aria-hidden="true" /> : <SpeakerIcon className="message-speech-speaker" />}
    {playing && <StopIcon className="message-speech-stop" />}
  </TooltipButton>
}
