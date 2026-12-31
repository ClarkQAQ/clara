import { t } from '../../../../../web/src/shared/i18n'
import { createContext, useContext, useId, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { ChevronLeft, ChevronRight, HelpCircle, Pencil, X } from 'lucide-react'
import { useLimits } from '../../../../../web/src/shared/api/limits'
import { api } from '../../../../../web/src/shared/api/api'
import { RoundedTextarea } from '../../../../../web/src/shared/ui/form-controls'
import { usePwaUpdateGuard } from '../../../../../web/src/app/pwa/pwa-context'
import type { readQuestionResolution } from './question-events'
import type { Event } from '../../../../../web/src/rpc/cloud/v1/conversations_pb'
import { TooltipButton } from '../../../../../web/src/shared/ui/tooltip'
import './agent-questions.css'

export function useQuestionCards(pending: Event[], activeTurn?: string) {
  const [visibility, setVisibility] = useState(() => new Map<bigint, boolean>())
  const missed = (event: Event) => event.kind === 'question.async' && event.turnId !== activeTurn
  const cards = pending.filter(event => !missed(event) || visibility.has(event.sequence))
  const open = new Set(cards.filter(event => visibility.get(event.sequence) !== false).map(event => event.sequence))
  function setOpen(sequence: bigint, value: boolean) {
    setVisibility(current => current.get(sequence) === value ? current : new Map(current).set(sequence, value))
  }
  return {cards, open, missed, setOpen}
}

export const QuestionControls = createContext<ReturnType<typeof useQuestionCards> | undefined>(undefined)

type Question = {
  questionItemId?: string
  id: string
  text: string
  options?: string[]
  option_descriptions?: string[]
  recommended?: string
}

function readQuestions(event: Event): Question[] {
  try {
    const value = JSON.parse(event.text)
    return Array.isArray(value) ? value.filter(item => typeof item?.id === 'string' && typeof item?.text === 'string') : []
  } catch {
    return []
  }
}

type Response = { answer: string; choice?: boolean; skipped?: boolean }
type Responses = Map<string, Response>

function responseReady(response?: Response) {
  return !!(response?.skipped || response?.answer.trim())
}

export function QuestionCard({ event, conversation, disabled, hidden, reopened, report, onOpenChange, onSubmit }: {
  event: Event; conversation: string; disabled?: boolean; hidden: boolean; reopened: boolean; onOpenChange: (open: boolean) => void
  report: (error: unknown) => void; onSubmit: (itemID?: string) => void
}) {
  const {answer_bytes} = useLimits()
  const questions = useMemo(() => readQuestions(event), [event])
  const [index, setIndex] = useState(0)
  const [responses, setResponses] = useState<Responses>(() => new Map())
  const [sending, setSending] = useState(false)
  const lock = useRef(false)
  const heading = useRef<HTMLHeadingElement>(null)
  const answerField = useRef<HTMLTextAreaElement>(null)
  const headingID = useId()
  const question = questions[index]
  usePwaUpdateGuard({dirty: Array.from(responses.values()).some(responseReady), busy: sending})

  const previous = useRef({hidden: hidden || reopened, index})
  useLayoutEffect(() => {
    const changed = previous.current.index !== index
    if (!hidden && (changed || previous.current.hidden)) {
      if (changed) heading.current?.parentElement?.scrollTo({top: 0})
      const target = changed && !question?.options?.length ? answerField.current : heading.current
      target?.focus({preventScroll: true})
      if (previous.current.hidden) heading.current?.closest('form')?.scrollIntoView({block: 'nearest'})
    }
    previous.current = {hidden, index}
  }, [hidden, index, question])

  if (!question) return null
  const response = responses.get(question.id)
  const options = question.options ?? []
  const blocked = disabled || sending
  const tooLong = (value?: Response) => !!value && new TextEncoder().encode(value.answer).length > answer_bytes
  const ready = (value?: Response) => responseReady(value) && !tooLong(value)
  const nextIndex = nextUnanswered()
  const freeform = response && !response.choice ? response.answer : ''

  function nextUnanswered() {
    for (let offset = 1; offset < questions.length; offset++) {
      const candidate = (index + offset) % questions.length
      if (!ready(responses.get(questions[candidate].id))) return candidate
    }
  }

  function update(value: Response) {
    if (!responses.size) onOpenChange(true)
    const next = new Map(responses).set(question.id, value)
    setResponses(next)
    return next
  }

  async function submit(values: Responses) {
    if (blocked || lock.current) return
    lock.current = true
    setSending(true)
    const answers = Object.fromEntries([...values].filter(([, value]) => !value.skipped && value.answer.trim())
      .map(([id, value]) => [id, value.answer]))
    const skippedQuestionIds = questions.filter(item => values.get(item.id)?.skipped).map(item => item.id)
    try {
      await api.answerQuestion({id: conversation, turnId: event.turnId, questionSequence: event.sequence, answers, skippedQuestionIds})
      onSubmit(questions.find(item => Object.hasOwn(answers, item.id))?.questionItemId)
    } catch (reason) {
      lock.current = false
      setSending(false)
      report(reason)
    }
  }

  function advance(values: Responses, sendWhenComplete: boolean) {
    if (!ready(values.get(question.id))) return
    if (nextIndex !== undefined) setIndex(nextIndex)
    else if (sendWhenComplete) void submit(values)
  }

  return <form className="question-card" data-question-id={event.sequence.toString()} hidden={hidden} aria-labelledby={headingID} aria-busy={sending}
    onSubmit={submission => {
      submission.preventDefault()
      if (!blocked) advance(responses, true)
    }}>
    <header className="question-header">
      <span className="question-label"><HelpCircle aria-hidden="true" />{t('chat.question.label')}</span>
      {questions.length > 1 && <nav className="question-pagination" aria-label={t('chat.question.navigation')}>
        <TooltipButton className="icon" label={t('chat.question.previous')} disabled={index === 0 || sending} onClick={() => setIndex(index - 1)}><ChevronLeft /></TooltipButton>
        <span aria-live="polite">{index + 1} / {questions.length}</span>
        <TooltipButton className="icon" label={t('chat.question.next')} disabled={index === questions.length - 1 || sending} onClick={() => setIndex(index + 1)}><ChevronRight /></TooltipButton>
      </nav>}
      <TooltipButton className="icon question-dismiss" label={t('chat.question.hide')} disabled={blocked} onClick={() => onOpenChange(false)}><X /></TooltipButton>
    </header>
    <div className="question-body">
      <h2 id={headingID} ref={heading} tabIndex={-1}>{question.text}</h2>
      {!!options.length && <ol className="question-options">
        {options.map((option, i) => <li key={`${i}:${option}`}>
          <button type="button" aria-pressed={response?.choice === true && response.answer === option} disabled={blocked} onClick={() => advance(update({answer: option, choice: true}), false)}>
            <span className="question-number" aria-hidden="true">{i + 1}</span>
            <span className="question-option-content"><span>{option}{question.recommended === option && <small>{t('common.recommended')}</small>}</span>
              {question.option_descriptions?.[i] && <span className="question-description">{question.option_descriptions[i]}</span>}
            </span>
          </button>
        </li>)}
      </ol>}
    </div>
    {tooLong(response) && <p className="error" role="status">{t('chat.question.limit', { limit: answer_bytes })}</p>}
    <div className="question-actions">
      <label className="question-freeform"><Pencil aria-hidden="true" />
        <RoundedTextarea key={question.id} ref={answerField} rows={1} aria-invalid={tooLong(response)} aria-label={t('chat.question.input')} aria-describedby={headingID} placeholder={options.length ? t('chat.question.write') : t('chat.question.placeholder')}
          value={freeform} readOnly={sending} onFocus={() => onOpenChange(true)} onChange={input => update({answer: input.target.value})}
          onKeyDown={input => {
            if (input.key === 'Enter' && !input.shiftKey && !input.nativeEvent.isComposing) {
              input.preventDefault()
              input.currentTarget.form?.requestSubmit()
            }
          }} />
      </label>
      <button type="button" className="chip question-skip" disabled={blocked} onClick={() => {
        const next = update({answer: '', skipped: true})
        const onlySkipped = [...next.values()].every(value => value.skipped || !value.answer.trim())
        advance(next, onlySkipped)
      }}>{t('chat.question.skip')}</button>
      <button type="submit" className="chip question-send" disabled={blocked || !ready(response)}>
        {nextIndex === undefined ? t('chat.message.send') : t('chat.question.nextAction')}
      </button>
    </div>
  </form>
}

export function QuestionHistory({ event, resolution, pending }: {event: Event; resolution?: ReturnType<typeof readQuestionResolution>; pending?: boolean}) {
  const controls = useContext(QuestionControls)
  const questions = readQuestions(event)
  if (!questions.length) return null
  const synchronous = event.kind === 'question'
  const available = pending && !!controls
  const open = controls?.open.has(event.sequence)
  const missed = available && controls.missed(event)
  const reopen = () => controls?.setOpen(event.sequence, true)
  return <div className={synchronous ? 'question-history' : 'question-history turn-progress'}
    data-pending={synchronous && available ? (open ? 'open' : 'collapsed') : undefined}>
    {questions.map((question, index) => <div key={question.id}>
      {synchronous && <strong>{questions.length > 1 && (index + 1) + '. '}{question.text}</strong>}
      {synchronous && !!question.options?.length && <ol>{question.options.map((option, i) => <li key={i}>{option}</li>)}</ol>}
      {!synchronous && (missed && !open
        ? <button type="button" className="missed-question" title={t('chat.questions.answer')} onClick={reopen}>{question.text}</button>
        : question.text)}
      {resolution && !Object.hasOwn(resolution.answers, question.id) && <small>{resolution.canceled ? t('chat.question.closed') : t('chat.question.skipped')}</small>}
      {resolution && synchronous && !question.questionItemId && resolution.answers[question.id] && <div>{resolution.answers[question.id]}</div>}
    </div>)}
    {available && !missed && <button type="button" className="chip" aria-hidden={open || undefined} onClick={reopen}><HelpCircle />{t('chat.questions.answer')}</button>}
  </div>
}
