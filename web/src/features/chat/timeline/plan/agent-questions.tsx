import { createContext, useContext, useId, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { ChevronLeft, ChevronRight, HelpCircle, Pencil, X } from 'lucide-react'
import { useLimits } from '../../../../shared/api/limits'
import { api } from '../../../../shared/api/api'
import { RoundedTextarea } from '../../../../shared/ui/form-controls'
import { usePwaUpdateGuard } from '../../../../app/pwa/pwa-context'
import type { readQuestionResolution } from './question-events'
import type { Event } from '../../../../rpc/cloud/v1/conversations_pb'
import { TooltipButton } from '../../../../shared/ui/tooltip'
import './agent-questions.css'

export const QuestionControls = createContext<{hidden: Set<bigint>; reopen: (sequence: bigint) => void} | undefined>(undefined)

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

export function QuestionCard({ event, conversation, disabled, hidden, report, onHide, onSubmit }: {
  event: Event; conversation: string; disabled?: boolean; hidden: boolean; onHide: () => void
  report: (error: unknown) => void; onSubmit: (itemID?: string) => void
}) {
  const {answer_bytes} = useLimits()
  const questions = useMemo(() => readQuestions(event), [event])
  const [index, setIndex] = useState(0)
  const [responses, setResponses] = useState<Responses>(() => new Map())
  const [sending, setSending] = useState(false)
  const lock = useRef(false)
  const heading = useRef<HTMLHeadingElement>(null)
  const headingID = useId()
  const question = questions[index]
  usePwaUpdateGuard({dirty: Array.from(responses.values()).some(responseReady), busy: sending})

  const wasHidden = useRef(hidden)
  useLayoutEffect(() => {
    if (wasHidden.current && !hidden) {
      heading.current?.focus({preventScroll: true})
      heading.current?.closest('form')?.scrollIntoView({block: 'nearest'})
    }
    wasHidden.current = hidden
  }, [hidden])

  if (!question) return null
  const response = responses.get(question.id)
  const options = question.options ?? []
  const blocked = disabled || sending
  const tooLong = (value?: Response) => !!value && new TextEncoder().encode(value.answer).length > answer_bytes
  const complete = (values: Responses) => questions.every(item => responseReady(values.get(item.id)) && !tooLong(values.get(item.id)))
  const freeform = response && !response.choice ? response.answer : ''

  function view(next: number) {
    setIndex(next)
    heading.current?.focus({preventScroll: true})
  }

  function update(value: Response) {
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
    if (complete(values)) {
      if (sendWhenComplete) void submit(values)
      return
    }
    const next = questions.findIndex((item, i) => i > index && (!responseReady(values.get(item.id)) || tooLong(values.get(item.id))))
    view(next < 0 ? questions.findIndex(item => !responseReady(values.get(item.id)) || tooLong(values.get(item.id))) : next)
  }

  return <form className="question-card" hidden={hidden} aria-labelledby={headingID} aria-busy={sending}
    onSubmit={submission => {
      submission.preventDefault()
      if (!blocked && responseReady(response) && !tooLong(response)) advance(responses, true)
    }}>
    <div className="question-card-content">
      <header className="question-header">
        <span className="question-label"><HelpCircle aria-hidden="true" />问题</span>
        <h2 id={headingID} ref={heading} tabIndex={-1}>{question.text}</h2>
        {questions.length > 1 && <nav className="question-pagination" aria-label="问题导航">
          <TooltipButton className="icon" label="上一个问题" disabled={index === 0 || sending} onClick={() => view(index - 1)}><ChevronLeft /></TooltipButton>
          <span aria-live="polite">{index + 1} / {questions.length}</span>
          <TooltipButton className="icon" label="下一个问题" disabled={index === questions.length - 1 || sending} onClick={() => view(index + 1)}><ChevronRight /></TooltipButton>
        </nav>}
        <TooltipButton className="icon question-dismiss" label="收起问题" disabled={blocked} onClick={onHide}><X /></TooltipButton>
      </header>
      {!!options.length && <ol className="question-options">
        {options.map((option, i) => <li key={`${i}:${option}`}>
          <button type="button" aria-pressed={response?.choice === true && response.answer === option} disabled={blocked} onClick={() => update({answer: option, choice: true})}>
            <span className="question-number" aria-hidden="true">{i + 1}</span>
            <span className="question-option-content"><span>{option}{question.recommended === option && <small>推荐</small>}</span>
              {question.option_descriptions?.[i] && <span className="question-description">{question.option_descriptions[i]}</span>}
            </span>
          </button>
        </li>)}
      </ol>}
      {tooLong(response) && <p className="error" role="status">回答超过 {answer_bytes} 字节</p>}
      <div className="question-actions">
        <label className="question-freeform"><Pencil aria-hidden="true" />
          <RoundedTextarea key={question.id} rows={1} aria-invalid={tooLong(response)} aria-label="输入问题答案" aria-describedby={headingID} placeholder={options.length ? '或自行撰写回复' : '输入你的回答'}
            value={freeform} readOnly={sending} onChange={input => update({answer: input.target.value})}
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
        }}>跳过</button>
        <button type="submit" className="chip question-send" disabled={blocked || !responseReady(response) || tooLong(response)}>
          {complete(responses) || questions.length === 1 ? '发送' : '下一题'}
        </button>
      </div>
    </div>
  </form>
}

export function QuestionHistory({ event, resolution, pending }: {event: Event; resolution?: ReturnType<typeof readQuestionResolution>; pending?: boolean}) {
  const controls = useContext(QuestionControls)
  const questions = readQuestions(event)
  if (!questions.length) return null
  const collapsed = pending && controls?.hidden.has(event.sequence)
  return <div className="question-history" data-pending={collapsed || undefined}>
    {questions.map((question, index) => <div key={question.id}>
      <strong>{questions.length > 1 && (index + 1) + '. '}{question.text}</strong>
      {!!question.options?.length && <ol>{question.options.map((option, i) => <li key={i}>{option}</li>)}</ol>}
      {resolution && !Object.hasOwn(resolution.answers, question.id) && <small>{resolution.canceled ? '已关闭' : '已跳过'}</small>}
      {resolution && event.kind === 'question' && !question.questionItemId && resolution.answers[question.id] && <div>{resolution.answers[question.id]}</div>}
    </div>)}
    {collapsed && <button type="button" className="chip" onClick={() => controls?.reopen(event.sequence)}><HelpCircle />回答问题</button>}
  </div>
}
