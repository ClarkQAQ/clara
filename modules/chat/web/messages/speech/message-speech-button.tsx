import { t } from '../../../../../web/src/shared/i18n'
import { LoaderCircle } from 'lucide-react'
import type { MessageSpeechPhase } from './message-speech'
import { SpeakerIcon, StopIcon } from '../../../../../web/src/shared/ui/openai-icons'
import { TooltipButton } from '../../../../../web/src/shared/ui/tooltip'
import './message-speech.css'

export type MessageSpeechAction = {phase: MessageSpeechPhase; onClick: () => void}

export function MessageSpeechButton({ phase, onClick, inMenu }: MessageSpeechAction & {inMenu?: boolean}) {
  const loading = phase === 'loading'
  const playing = phase === 'playing'
  const label = loading ? t('chat.speech.cancel') : playing ? t('chat.speech.stop') : t('chat.speech.start')

  if (inMenu) return <button type="button" className="nav-row message-speech" data-speech-phase={phase}
    aria-busy={loading || undefined} onClick={onClick}>
    {loading ? <LoaderCircle aria-hidden="true" /> : playing ? <StopIcon /> : <SpeakerIcon />}
    {label}
  </button>

  return <TooltipButton className="icon message-speech" label={label} side="above"
    data-speech-phase={phase} aria-busy={loading || undefined} onClick={onClick}>
    {loading ? <LoaderCircle aria-hidden="true" /> : <SpeakerIcon className="message-speech-speaker" />}
    {playing && <StopIcon className="message-speech-stop" />}
  </TooltipButton>
}
