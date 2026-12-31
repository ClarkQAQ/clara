import { useState } from 'react'
import { CornerDownRight, ListEnd, MoreHorizontal, Pause, Pencil, Play, Trash2 } from 'lucide-react'
import { locale, t } from '../../../../../web/src/shared/i18n'
import { usePreferences } from '../../../../../web/src/shared/preferences/preferences-context'
import type { MessageQueue, QueuedMessage } from '../../../../../web/src/rpc/cloud/v1/conversations_pb'
import { SidebarMenu, type SidebarMenuItem } from '../../../../../web/src/shared/ui/sidebar-menu'
import { TooltipButton } from '../../../../../web/src/shared/ui/tooltip'
import { queueParts } from '../editor/composer-content'
import { InlineContent } from '../../messages/inline-reference'
import { usePersonalAgentName } from '@clara/personal-agent/web/personal-agent-name'

type QueueProps = {
  queue: MessageQueue
  busy: boolean
  schedulingBlocked: boolean
  withdrawalBlocked: boolean
  action: (action: 'resume' | 'steer' | 'remove' | 'withdraw', item?: QueuedMessage) => void
  report: (reason: unknown) => void
}

export function ComposerQueue(props: QueueProps) {
  const {queue, busy, schedulingBlocked, action} = props
  return <div className="composer-queue" role="region" aria-label={t('chat.queue.pending')}>
    <div className="queue-panel">
      {queue.paused && <div className="queue-paused" role="status">
        <Pause aria-hidden="true" /><span>{t('chat.queue.paused')}</span>
        <button type="button" disabled={busy || schedulingBlocked} onClick={() => action('resume')}><Play />{t('common.resume')}</button>
      </div>}
      <div className="queue-items">
        {queue.messages.map(item => <QueueRow key={item.id} item={item} {...props} />)}
      </div>
    </div>
  </div>
}

function QueueRow({item, queue, busy, schedulingBlocked, withdrawalBlocked, action, report}: QueueProps & {item: QueuedMessage}) {
  const [expanded, setExpanded] = useState(false)
  const [anchor, setAnchor] = useState<HTMLButtonElement>()
  const personalAgentName = usePersonalAgentName()
  const {composer, setComposer, composerSaving, ready} = usePreferences()
  const steering = item.mode === 'steer'
  const ModeIcon = steering ? CornerDownRight : ListEnd
  const queuedByDefault = composer.followupMode === 'queue'
  const attachments = item.attachments.map(file => file.name).join(locale() === 'en' ? ', ' : '、')
  const text = item.draft || item.text || attachments
  const options: SidebarMenuItem[] = []
  function closeMenu() {
    anchor?.focus({preventScroll: true})
    setAnchor(undefined)
  }
  if (item.role === 'user') options.push({
    id: 'edit', label: t('chat.queue.withdraw'), icon: <Pencil />, disabled: busy || withdrawalBlocked,
    action: () => { closeMenu(); action('withdraw', item) },
  })
  options.push({
    id: 'mode', label: queuedByDefault ? t('chat.queue.disable') : t('chat.queue.enable'),
    icon: queuedByDefault ? <CornerDownRight /> : <ListEnd />, disabled: !ready || composerSaving,
    action: () => {
      closeMenu()
      void setComposer({followupMode: queuedByDefault ? 'steer' : 'queue'}).catch(report)
    },
  })
  return <div className={'queue-item' + (item.role === 'clara' ? ' manager-queue-item' : '')} data-expanded={expanded || undefined}>
    <ModeIcon className="queue-symbol" aria-label={steering ? t('chat.queue.steer') : t('chat.queue.followup')} />
    <div className="queue-text">
      <button type="button" aria-expanded={expanded} aria-label={text || t('chat.composer.attachments')} onClick={() => setExpanded(!expanded)} />
      {item.role === 'clara' && <small className="manager-label">{t('chat.queue.from', { name: personalAgentName })}</small>}
      {item.questionReplies.length ? item.questionReplies.map(reply => <div className="question-pair" key={reply.questionItemId}>
        <small>{reply.question}</small><span>{reply.answer}</span>
      </div>) : <>
        {item.questionQuote && <small>{item.questionQuote}</small>}
        <span>{item.composerContent ? <InlineContent parts={queueParts(item)} /> : text}</span>
      </>}
      {attachments && (item.draft || item.text) && <small>{attachments}</small>}
    </div>
    {steering && !queue.paused ? <small className="queue-note">{t('chat.queue.steer')}</small>
      : <button type="button" className="queue-steer" disabled={busy || schedulingBlocked} onClick={() => action('steer', item)}>
        <CornerDownRight />{t('chat.composer.steer')}
      </button>}
    <TooltipButton className="icon" label={t('chat.queue.delete')} disabled={busy} onClick={() => action('remove', item)}><Trash2 /></TooltipButton>
    <TooltipButton className="icon" label={t('chat.queue.options')} aria-haspopup="menu" aria-expanded={!!anchor}
      disabled={busy} onClick={event => setAnchor(anchor ? undefined : event.currentTarget)}><MoreHorizontal /></TooltipButton>
    {anchor && <SidebarMenu anchor={anchor} close={() => setAnchor(undefined)} label={t('chat.queue.options')}
      items={options} align="end" preferAbove compact clipWithin=".queue-items" />}
  </div>
}
