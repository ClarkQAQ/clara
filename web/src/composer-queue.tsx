import { useEffect, useRef, useState } from 'react'
import { CornerDownRight, ListEnd, MoreHorizontal, Pause, Pencil, Play, Trash2 } from 'lucide-react'
import type { MessageQueue, QueuedMessage } from './rpc/cloud/v1/conversations_pb'
import { queueParts } from './composer-content'
import { InlineContent } from './inline-reference'
import { ClaraReceipt } from './clara-chat-status'
import type { ReceiptText } from './clara-receipts'
import { Switch } from './form-controls'
import { usePersonalAgentName } from './personal-agent-name'
import { usePreferences } from './preferences'
import { SettingRow, SettingsGroup } from './settings-components'
import { TooltipButton } from './tooltip'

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
        {item.questionQuote && <small>{item.questionQuote}</small>}
        <span>{item.composerContent || item.skills.length || item.knowledgeReferences.length
          ? <InlineContent parts={queueParts(item)} /> : item.draft || item.text || item.attachments.map(file => file.name).join('、')}</span>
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

const composerSwitches = [
  ['showContextUsage', '显示上下文用量'],
  ['defaultPlanMode', '新聊天默认启用计划模式'],
  ['disablePlanModeOnApproval', '开始执行计划时关闭计划模式'],
  ['showUltraMode', '显示 Ultra 模式'],
  ['showPersistentMode', '显示持续模式'],
] as const

export function ComposerSettings({report}: {report: (reason: unknown) => void}) {
  const {composer, setComposer, composerSaving, ready} = usePreferences()
  return <SettingsGroup title="编辑器">
    <SettingRow label="后续消息处理方式" description="按 Alt+Enter 或按住 Alt 点击发送，可切换本条消息的处理方式。">
      <div className="segments" role="group" aria-label="后续消息处理方式">
        {([['queue', '排队'], ['steer', '引导']] as const).map(([mode, label]) => <button type="button" key={mode}
          aria-pressed={composer.followupMode === mode} disabled={!ready || composerSaving}
          onClick={() => void setComposer({followupMode: mode}).catch(report)}>{label}</button>)}
      </div>
    </SettingRow>
    {composerSwitches.map(([field, label]) => <SettingRow key={field} label={label}>
      <Switch label={label} visuallyHiddenLabel checked={composer[field] !== false}
        disabled={!ready || composerSaving} onChange={event => void setComposer({[field]: event.currentTarget.checked}).catch(report)} />
    </SettingRow>)}
  </SettingsGroup>
}
