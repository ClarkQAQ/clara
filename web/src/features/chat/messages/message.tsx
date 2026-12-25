import { t } from '../../../shared/i18n'
import { lazy, Suspense, useEffect, useLayoutEffect, useRef, useState } from 'react'
import { type ChatMessage, MessageFeedback } from '../../../rpc/cloud/v1/conversations_pb'
import { clockTime, formatAccountTime } from '../../../shared/lib/account-time'
import { Markdown } from './content/markdown-view'
import { MessageActions, type FeedbackActionProps } from './message-actions'
import { PlanCompletion } from '../timeline/plan/plan-prompt'
import type { MessageSpeechAction } from './speech/message-speech-button'
import { messageDisplayText } from '../timeline/process/agent-turn-groups'
import { attachmentCanvasId, type TurnFile } from '../timeline/agent-turn-files'
import { FileAttachment } from '../../documents/file-preview'
import { usePreferences } from '../../../shared/preferences/preferences-context'
import { usePersonalAgentName } from '../../personal-agent/personal-agent-name'
import { legacyParts, readParts } from '../composer/editor/composer-content'
import { InlineContent } from './inline-reference'
import { ClaraReactionBadges, type ClaraReactionProps } from '../../personal-agent/reactions/clara-reactions'
import { ClaraReceipt } from '../../personal-agent/clara-chat-status'
import type { ReceiptText } from '../../personal-agent/clara-receipts'
import type { ReplyReveal } from './reply-playback'
import { type MessageEdit, MessageEditor } from './message-editor'
import type { ErrorHandler } from '../../../shared/errors/error-handler'

const ProposalCard = lazy(() => import('../proposal-card'))

export function Message({ message, draft, reveals, live, quote, onReply, report, speech, clara, ordinary, timelineTurn, turnTarget, turnFiles, reaction, receipt, retryDelivery, workflow, submitFeedback }: {
  message: ChatMessage; draft?: string; reveals?: ReplyReveal[]; live?: boolean; quote?: ChatMessage; onReply?: () => void; report: ErrorHandler; speech?: MessageSpeechAction; clara?: boolean
  ordinary?: {branch?: () => void; proposePlan?: () => void; planCompleted?: boolean; regenerate?: () => void; retrying?: boolean; edit?: MessageEdit}
  submitFeedback?: (value: MessageFeedback) => Promise<void>
  timelineTurn?: string; turnTarget?: boolean; turnFiles?: TurnFile[]; receipt?: ReceiptText
  workflow?: import('./workflow-draft').WorkflowSource
  reaction?: ClaraReactionProps
  retryDelivery?: (turnId: string, trigger: HTMLButtonElement, message: ChatMessage, confirm?: boolean) => void
}) {
  const {timezone} = usePreferences()
  const personalAgentName = usePersonalAgentName()
  const [feedbackBusy, setFeedbackBusy] = useState(false)
  const [fading, setFading] = useState(live ?? false)
  const edit = ordinary?.edit
  const editTrigger = useRef<HTMLButtonElement>(null)
  const restoreEditFocus = useRef(false)
  useLayoutEffect(() => {
    if (edit?.active || !restoreEditFocus.current) return
    restoreEditFocus.current = false
    editTrigger.current?.focus({preventScroll: true})
  }, [edit?.active])
  useEffect(() => {
    if (!fading) return
    const timer = window.setTimeout(() => setFading(false), 200)
    return () => window.clearTimeout(timer)
  }, [fading])
  const feedback: FeedbackActionProps | undefined = submitFeedback && {
    value: message.feedback,
    busy: feedbackBusy,
    select: async value => {
      if (feedbackBusy) return
      setFeedbackBusy(true)
      try {await submitFeedback(value)} catch (reason) {report(reason)} finally {setFeedbackBusy(false)}
    },
  }
  const manager = message.role === 'clara'
  const mine = message.role === 'user' || message.role === 'channel' || manager
  const attachment = message.attachment
  const attachmentWithText = !!(ordinary && mine && attachment && message.text)
  const text = draft ?? message.text
  const quoteMarkup = message.questionQuote ? <blockquote className="question-quote">{message.questionQuote}</blockquote> :
    quote && <blockquote>{messageDisplayText(quote).slice(0,140)}</blockquote>
  const reactionBadges = reaction && <ClaraReactionBadges userEmoji={reaction.userEmoji} claraEmoji={reaction.claraEmoji}
    onRemove={() => reaction.onSelect('')} disabled={reaction.disabled} />
  const fileBubble = attachment && <div className="message-file-bubble" data-message-bubble>
    <FileAttachment key={attachment.path} file={attachment} canvasId={attachmentCanvasId(message)} report={report} />
    {reactionBadges}
  </div>
  const textBubble = (!mine || message.text || quoteMarkup || !!message.composerContent?.parts.length) && <div className="bubble" data-message-bubble>
    {!message.questionReplies.length && quoteMarkup}
    {manager && <div className="message-label">{t('chat.queue.from', { name: personalAgentName })}</div>}
    {message.questionReplies.length ? message.questionReplies.map(item => <div className="question-pair" key={item.questionItemId}>
      <blockquote className="question-quote">{item.question}</blockquote>
      <span>{item.answer}</span>
    </div>) : mine || clara ? <span>{message.composerContent ? <InlineContent parts={readParts(message.composerContent)} />
      : message.knowledgeReferences.length ? <InlineContent parts={legacyParts(message.text, [],
        message.knowledgeReferences.map(({pageId}) => ({pageId, title: ''})))} /> : message.text}</span> :
      ordinary && message.proposal ? <Suspense fallback={<div className="proposal-card"><div className="proposal-preview" /></div>}>
        <ProposalCard proposal={message.proposal} report={report} files={turnFiles} feedback={feedback} />
      </Suspense> :
      <Markdown text={text} reveals={reveals} files={turnFiles} report={report}
        reply={ordinary && message.role === 'assistant' ? draft !== undefined ? 'streaming' : live ? 'live' : 'history' : undefined} />}
    {reactionBadges}
  </div>
  const actions = draft === undefined && <MessageActions message={message} workflow={workflow} report={report} reply={onReply} branch={ordinary?.branch}
    speech={speech} reaction={reaction} feedback={feedback} regenerate={ordinary?.regenerate} proposePlan={ordinary?.proposePlan}
    edit={edit?.start} editTrigger={editTrigger} retrying={ordinary?.retrying} placement={clara ? 'side' : 'below'} />
  return <article className={'message ' + (mine ? 'mine' : 'theirs') + (ordinary ? ' ordinary-message' : '') + (manager ? ' manager-message' : '')} data-timeline-message={message.id}
    data-timeline-turn={timelineTurn} data-turn-target={turnTarget ? '' : undefined}
    data-streaming-reply={draft !== undefined ? '' : undefined} data-live-message={fading ? '' : undefined}>
    <div className="message-content">
      {attachment && !attachmentWithText && !edit?.active && message.id === message.sendKey && quoteMarkup && <div className="bubble">{quoteMarkup}</div>}
      {clara ? <div className="clara-message-row">{fileBubble || textBubble}{actions}</div> :
        edit?.active ? <><MessageEditor edit={edit} quote={quoteMarkup} cancel={() => {
          restoreEditFocus.current = true
          edit.cancel()
        }} />{fileBubble}</> : <>
          {(!attachment || attachmentWithText) && textBubble}
          {fileBubble}
          {ordinary?.planCompleted && draft === undefined && <PlanCompletion />}
          {actions}
        </>}
      {clara && mine && message.channelId === 'web' && message.id === message.sendKey && <ClaraReceipt text={receipt} placement="message" />}
      {!ordinary && message.channelId !== 'web' && <div className="message-channel" data-channel={message.channelId}>
        <span className="channel-name" title={message.channelLabel || t('chat.delivery.unknownChannel')}>{message.channelLabel || t('chat.delivery.unknownChannel')}</span>
        <span className="message-receipt">{({read:t('chat.delivery.read'),pending:t('chat.delivery.pending'),sending:t('chat.delivery.sending'),delivered:t('chat.delivery.delivered'),confirmed:t('chat.delivery.confirmed'),interrupted:t('chat.delivery.check'),quote_unavailable:t('chat.delivery.quoteFailed'),attachment_unavailable:t('chat.delivery.attachmentFailed'),canceled:t('chat.state.canceled')} as Record<string,string>)[message.deliveryState] ?? (mine?t('chat.delivery.sent'):message.deliveryState)}</span>
        {mine && !attachment && <time dateTime={new Date(Number(message.createdAt)).toISOString()}>{formatAccountTime(message.createdAt, timezone, {...clockTime, hourCycle: 'h23'})}</time>}
        {retryDelivery && message.deliveryState === 'interrupted' && message.id === message.sendKey && <>
          {message.interruption?.bodySent && <span>{t('chat.delivery.bodySent')}</span>}
          {message.interruption && message.interruption.filesTotal > 0n && <span>{t('chat.delivery.filesSent', {
            sent: String(message.interruption.filesSent), total: String(message.interruption.filesTotal),
          })}</span>}
          {message.interruption && <button className="chip" onClick={event => retryDelivery(message.turnId, event.currentTarget, message, true)}>
            {t('chat.delivery.received')}
          </button>}
          <button className="chip" onClick={event => retryDelivery(message.turnId, event.currentTarget, message)}>
            {message.interruption?.bodySent || message.interruption?.filesSent ? t('chat.delivery.remaining') : t('chat.delivery.retry')}
          </button>
        </>}
      </div>}
    </div>
  </article>
}
