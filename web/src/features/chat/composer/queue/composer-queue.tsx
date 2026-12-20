import { useEffect, useRef, useState } from 'react'
import { CornerDownRight, ListEnd, MoreHorizontal, Pause, Pencil, Play, Trash2 } from 'lucide-react'
import type { MessageQueue, QueuedMessage } from '../../../../rpc/cloud/v1/conversations_pb'
import { queueParts } from '../editor/composer-content'
import { InlineContent } from '../../messages/inline-reference'
import { ClaraReceipt } from '../../../personal-agent/clara-chat-status'
import type { ReceiptText } from '../../../personal-agent/clara-receipts'
import { usePersonalAgentName } from '../../../personal-agent/personal-agent-name'
import { usePreferences } from '../../../../shared/preferences/preferences-context'
import { TooltipButton } from '../../../../shared/ui/tooltip'

export function ComposerQueue({queue, busy, schedulingBlocked, withdrawalBlocked, action, report, receipt}: {
  queue: MessageQueue; busy: boolean; schedulingBlocked: boolean; withdrawalBlocked: boolean
  action: (action: 'resume' | 'steer' | 'remove' | 'withdraw', item?: QueuedMessage) => void
  report: (reason: unknown) => void
  receipt?: (id: string) => ReceiptText | undefined
}) {
  const personalAgentName = usePersonalAgentName()
  const [expanded, setExpanded] = useState<string[]>([])
  const [menu, setMenu] = useState('')
  const root = useRef<HTMLDivElement>(null)
  const menuTrigger = useRef<HTMLButtonElement>(null)
  const {composer, setComposer, composerSaving} = usePreferences()
  useEffect(() => {
    if (!menu) return
    const outside = (event: PointerEvent) => {
      if (!(event.target instanceof Element) || !event.target.closest('[data-queue-menu="' + CSS.escape(menu) + '"]')) setMenu('')
    }
    const key = (event: KeyboardEvent) => {if (event.key === 'Escape') setMenu('')}
    document.addEventListener('pointerdown', outside)
    document.addEventListener('keydown', key)
    return () => {document.removeEventListener('pointerdown', outside);document.removeEventListener('keydown', key)}
  }, [menu])
  if (!queue.messages.length) return null
  return <div className="composer-queue" ref={root} aria-label="待处理消息">
    {queue.paused && <div className="queue-paused" role="status">
      <Pause aria-hidden="true" /><span>队列已暂停</span>
      <button type="button" disabled={busy || schedulingBlocked} onClick={() => action('resume')}><Play />继续</button>
    </div>}
    <div className="queue-items">{queue.messages.map(item => <div className={'queue-item' + (item.role === 'clara' ? ' manager-queue-item' : '')} key={item.id}>
      <ListEnd className="queue-symbol" aria-hidden="true" />
      <div className="queue-text">
        <button type="button" aria-label={item.draft || item.text || '附件'} aria-expanded={expanded.includes(item.id)} onClick={() => setExpanded(items => items.includes(item.id) ? items.filter(id => id !== item.id) : [...items,item.id])} />
        {item.role === 'clara' && <small className="manager-label">来自 {personalAgentName}</small>}
        {item.questionReplies.length ? item.questionReplies.map(reply => <div className="question-pair" key={reply.questionItemId}>
          <small>{reply.question}</small><span>{reply.answer}</span>
        </div>) : <>{item.questionQuote && <small>{item.questionQuote}</small>}
        <span>{item.composerContent || item.skills.length || item.knowledgeReferences.length
          ? <InlineContent parts={queueParts(item)} /> : item.draft || item.text || item.attachments.map(file => file.name).join('、')}</span></>}
        {!!item.attachments.length && !!(item.draft || item.text) && <small>{item.attachments.map(file => file.name).join(' · ')}</small>}
      </div>
      {receipt && <ClaraReceipt text={receipt(item.id)} placement="queue" />}
      <button type="button" className="queue-steer" disabled={busy || schedulingBlocked} onClick={() => action('steer',item)}><CornerDownRight />引导</button>
      <TooltipButton className="icon" label="删除排队消息" disabled={busy} onClick={() => action('remove',item)}><Trash2 /></TooltipButton>
      <div className="queue-menu-anchor" data-queue-menu={item.id}>
        <TooltipButton className="icon" label="排队消息选项" aria-expanded={menu === item.id} aria-haspopup="menu" disabled={busy} onClick={event => {
          menuTrigger.current = event.currentTarget
          setMenu(menu === item.id ? '' : item.id)
        }}><MoreHorizontal /></TooltipButton>
        {menu === item.id && <div className="popup queue-menu" role="menu">
          {item.role !== 'clara' && <button type="button" role="menuitem" disabled={busy || withdrawalBlocked} onClick={() => {
            menuTrigger.current?.focus({preventScroll: true})
            setMenu('')
            action('withdraw', item)
          }}><Pencil />编辑消息</button>}
          <button type="button" role="menuitem" disabled={composerSaving} onClick={() => {setMenu('');void setComposer({followupMode: composer.followupMode === 'queue' ? 'steer' : 'queue'}).catch(report)}}><ListEnd />{composer.followupMode === 'queue' ? '停用队列模式' : '启用队列模式'}</button>
        </div>}
      </div>
    </div>)}</div>
  </div>
}
