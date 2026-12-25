import { t } from '../../../shared/i18n'
import { useId, useLayoutEffect, useRef, useState, type ReactNode, type RefObject } from 'react'
import { FaceSlightlySmilingPlus, Lightbulb, Workflow } from 'lucide-react'
import { WorkflowDraft, type WorkflowSource } from './workflow-draft'
import { CopyAction } from './message-action'
import { formatAccountDateTime } from '../../../shared/lib/account-time'
import { attachmentCanvasId } from '../timeline/agent-turn-files'
import { TooltipButton } from '../../../shared/ui/tooltip'
import { usePreferences } from '../../../shared/preferences/preferences-context'
import { DownloadFileButton } from '../../documents/file-preview'
import { ClaraReactionPicker, type ClaraReactionProps } from '../../personal-agent/reactions/clara-reactions'
import { MessageSpeechButton, type MessageSpeechAction } from './speech/message-speech-button'
import { BranchIcon, CheckIcon, DotsIcon, EditIcon, RegenerateIcon, ReplyIcon, ThumbDownFilledIcon, ThumbDownIcon, ThumbUpFilledIcon, ThumbUpIcon } from '../../../shared/ui/openai-icons'
import { MessageFeedback, type ChatMessage } from '../../../rpc/cloud/v1/conversations_pb'
import { type Report } from '../timeline/agent-timeline'

function MessageActionMenu({ label, tooltip, menuLabel, icon, alignEnd, pressed, busy, focusFirst, triggerRef, onOpen, className, children }: {
  label: string; tooltip?: string; menuLabel: string; icon: ReactNode; alignEnd?: boolean
  pressed?: boolean; busy?: boolean; focusFirst?: boolean; className?: string
  triggerRef?: RefObject<HTMLButtonElement | null>; onOpen?: () => void
  children: (close: (restoreFocus?: boolean) => void) => ReactNode
}) {
  const [menu, setMenu] = useState(false)
  const id = useId()
  const anchor = useRef<HTMLDivElement>(null)
  const defaultTrigger = useRef<HTMLButtonElement>(null)
  const trigger = triggerRef ?? defaultTrigger
  const popup = useRef<HTMLDivElement>(null)
  function close(restoreFocus = false) {
    setMenu(false)
    if (restoreFocus) trigger.current?.focus({preventScroll: true})
  }
  useLayoutEffect(() => {
    const panel = popup.current
    const button = trigger.current
    if (!menu || !panel || !button) return
    panel.showPopover()
    const viewport = window.visualViewport
    const position = () => {
      const left = (viewport?.offsetLeft ?? 0) + 8
      const top = (viewport?.offsetTop ?? 0) + 8
      const right = left + (viewport?.width ?? window.innerWidth) - 16
      const bottom = top + (viewport?.height ?? window.innerHeight) - 16
      const box = button.getBoundingClientRect()
      const height = panel.offsetHeight
      const above = box.top - height - 5
      const below = box.bottom + 5
      panel.style.left = Math.max(left, Math.min(alignEnd ? box.right - panel.offsetWidth : box.left, right - panel.offsetWidth)) + 'px'
      panel.style.top = Math.max(top, Math.min(above >= top ? above : below, bottom - height)) + 'px'
    }
    const outside = (event: PointerEvent | FocusEvent) => {
      if (event.target instanceof Node && !anchor.current?.contains(event.target)) setMenu(false)
    }
    const escape = (event: KeyboardEvent) => {
      if (event.key === 'Escape') {
        setMenu(false)
        button.focus({preventScroll: true})
      }
    }
    position()
    if (focusFirst) {
      const buttons = panel.querySelectorAll<HTMLButtonElement>('button:enabled')
      Array.from(buttons).find(item => item.getClientRects().length)?.focus({preventScroll: true})
    }
    const observer = new IntersectionObserver(([entry]) => { if (!entry.isIntersecting) setMenu(false) })
    observer.observe(button)
    document.addEventListener('pointerdown', outside)
    document.addEventListener('focusin', outside)
    document.addEventListener('keydown', escape)
    window.addEventListener('scroll', position, true)
    window.addEventListener('resize', position)
    viewport?.addEventListener('resize', position)
    viewport?.addEventListener('scroll', position)
    return () => {
      panel.hidePopover()
      observer.disconnect()
      document.removeEventListener('pointerdown', outside)
      document.removeEventListener('focusin', outside)
      document.removeEventListener('keydown', escape)
      window.removeEventListener('scroll', position, true)
      window.removeEventListener('resize', position)
      viewport?.removeEventListener('resize', position)
      viewport?.removeEventListener('scroll', position)
    }
  }, [menu, alignEnd, focusFirst, trigger])
  // WebKit focuses the nearest focusable ancestor on a button tap, before click.
  return <div ref={anchor} tabIndex={-1} data-menu-open={menu || undefined}>
    <TooltipButton ref={trigger} className="icon" label={label} tooltip={tooltip} side="above" aria-expanded={menu}
      aria-controls={menu ? id : undefined} aria-pressed={pressed} aria-disabled={busy || undefined}
      onClick={() => {
        if (busy) return
        if (!menu) onOpen?.()
        setMenu(!menu)
      }}>{icon}</TooltipButton>
    {menu && <div id={id} className={className ? `message-menu ${className}` : 'message-menu'} ref={popup} popover="manual" role="group" aria-label={menuLabel}>
      <div className="message-menu-scroll">{children(close)}</div>
    </div>}
  </div>
}

export type FeedbackActionProps = {value: MessageFeedback; busy: boolean; select: (value: MessageFeedback) => void}
const feedbackOptions = [
  {value: MessageFeedback.POSITIVE, get label() { return t('chat.message.good') }, icon: ThumbUpIcon, selectedIcon: ThumbUpFilledIcon},
  {value: MessageFeedback.NEGATIVE, get label() { return t('chat.message.bad') }, icon: ThumbDownIcon, selectedIcon: ThumbDownFilledIcon},
]

function FeedbackOptions({value, busy, select, close}: FeedbackActionProps & {close: () => void}) {
  return feedbackOptions.map(({value: option, label, icon: Icon}) => {
    const selected = value === option
    return <button key={option} type="button" className="nav-row feedback-option" aria-pressed={selected} disabled={busy} onClick={() => {
      close()
      select(selected ? MessageFeedback.UNSPECIFIED : option)
    }}><Icon />{label}{selected && <CheckIcon className="feedback-menu-check" />}</button>
  })
}

export function FeedbackAction({ value, busy, select }: FeedbackActionProps) {
  const SelectedIcon = feedbackOptions.find(option => option.value === value)?.selectedIcon
  const icon = SelectedIcon ? <SelectedIcon /> : <span className="feedback-action-icons" aria-hidden="true"><ThumbUpIcon /><ThumbDownIcon /></span>
  return <MessageActionMenu label={t('chat.message.rate')} menuLabel={t('chat.message.rating')} className="feedback-menu" icon={icon} pressed={!!SelectedIcon} busy={busy} focusFirst>
    {close => <FeedbackOptions value={value} busy={busy} select={select} close={() => close(true)} />}
  </MessageActionMenu>
}

export function MessageActions({ message, report, reply, branch, speech, reaction, feedback, regenerate, proposePlan, workflow, edit, editTrigger, retrying, placement }: {
  message: ChatMessage; report: Report; reply?: () => void; branch?: () => void; speech?: MessageSpeechAction
  reaction?: ClaraReactionProps; feedback?: FeedbackActionProps; regenerate?: () => void; retrying?: boolean; placement: 'below' | 'side'
  workflow?: WorkflowSource; proposePlan?: () => void; edit?: () => void; editTrigger?: RefObject<HTMLButtonElement | null>
}) {
  const {timezone} = usePreferences()
  const sent = new Date(Number(message.createdAt))
  const mine = message.role === 'user' || message.role === 'channel' || message.role === 'clara'
  const assistant = message.role === 'assistant'
  const attachment = message.attachment
  const side = placement === 'side'
  const [draft, setDraft] = useState<WorkflowSource>()
  const moreFirst = side && mine
  const moreTrigger = useRef<HTMLButtonElement>(null)
  const text = message.proposal ? [message.proposal.before, message.proposal.markdown, message.proposal.after].filter(Boolean).join('\n\n') : message.text
  function shortcuts(closeMenu?: () => void) {
    return <>
      {attachment && !attachmentCanvasId(message) && <DownloadFileButton file={attachment} report={report} closeMenu={closeMenu} />}
      {text && (!attachment || (!side && message.role === 'user')) && <CopyAction text={text} label={t('chat.message.copy')}
        tooltip={assistant ? t('chat.message.copyReply') : undefined} report={report} closeMenu={closeMenu} />}
    </>
  }
  const more = <MessageActionMenu label={t('chat.message.more')} tooltip={t('chat.message.moreLabel')} menuLabel={t('chat.message.actions')} icon={<DotsIcon />} alignEnd={mine}
    triggerRef={moreTrigger} onOpen={() => {if (reaction?.open) reaction.onOpenChange(false)}} focusFirst={side || !!attachment}>
    {close => <>
      <time dateTime={sent.toISOString()}>{formatAccountDateTime(sent, timezone)}</time>
      {side && <div className="message-menu-shortcuts">{shortcuts(() => close(true))}</div>}
      {!attachment && regenerate && <button type="button" className="nav-row" disabled={retrying} onClick={() => {close(); regenerate()}}><RegenerateIcon />{t('chat.message.regenerate')}</button>}
      {workflow && <button type="button" className="nav-row" onClick={() => {close(true); setDraft(workflow)}}><Workflow />{t('chat.workflow.save')}</button>}
      {proposePlan && <button type="button" className="nav-row" onClick={() => {close(true); proposePlan()}}><Lightbulb />{t('chat.message.plan')}</button>}
      {reply && <button type="button" className="nav-row" onClick={() => {close(side || !!attachment); reply()}}><ReplyIcon />{t('chat.message.quote')}</button>}
      {side && speech && !attachment && <MessageSpeechButton inMenu phase={speech.phase} onClick={() => {close(true); speech.onClick()}} />}
      {side && reaction && <button type="button" className="nav-row" aria-haspopup="dialog" disabled={reaction.disabled} onClick={() => {
        close()
        reaction.onOpenChange(true)
      }}><FaceSlightlySmilingPlus aria-hidden="true" />{t('chat.message.react')}</button>}
      {side && feedback && <FeedbackOptions {...feedback} close={() => close(true)} />}
      {!attachment && branch && <button type="button" className="nav-row" onClick={() => {close(); branch()}}><BranchIcon />{t('chat.message.branch')}</button>}
    </>}
  </MessageActionMenu>

  return <div className="message-footer" data-placement={placement}
    data-reaction-open={reaction?.open || undefined}
    data-speech-active={side && !!speech && speech.phase !== 'idle' || undefined}>
    {draft && <WorkflowDraft source={draft} close={() => setDraft(undefined)} />}
    {moreFirst && more}
    {edit && <TooltipButton ref={editTrigger} className="icon" side="above" label={t('chat.queue.edit')} onClick={edit}><EditIcon /></TooltipButton>}
    {shortcuts()}
    {!side && !attachment && assistant && !message.proposal && feedback && <FeedbackAction {...feedback} />}
    {!side && !attachment && speech && <MessageSpeechButton {...speech} />}
    {!moreFirst && more}
    {side && reaction?.open && <ClaraReactionPicker messageId={message.id} anchor={moreTrigger} {...reaction} />}
  </div>
}
