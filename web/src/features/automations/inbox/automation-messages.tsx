import { useRef, useState } from 'react'
import type { Automation, AutomationMessage } from '../../../rpc/cloud/v1/integrations_pb'
import { getLimits } from '../../../shared/api/limits'
import { api } from '../../../shared/api/api'
import { useErrorReporter } from '../../../shared/errors/error-provider'
import { DisplayError } from '../../../shared/errors/errors'
import { formatAccountTime } from '../../../shared/lib/account-time'
import { usePreferences } from '../../../shared/preferences/preferences-context'
import { ConfirmAction, type ConfirmActionOptions } from '../../../shared/ui/dialog'
import { RoundedTextarea } from '../../../shared/ui/form-controls'
import { EditDialog } from '../../../shared/ui/forms/edit-dialog'
import { field } from '../../../shared/ui/forms/form-data'
import { Pager, usePagination } from '../../../shared/ui/forms/table'
import { PanelStatus } from '../../../shared/ui/forms/panels'
import { ChevronDownIcon, PlusIcon, RefreshIcon, TrashIcon } from '../../../shared/ui/openai-icons'
import { TooltipButton } from '../../../shared/ui/tooltip'
import { usePersonalAgentName } from '../../personal-agent/personal-agent-name'
import { Disclosure } from '../disclosure'
import { useAutomationInbox } from './use-automation-inbox'

export function AutomationMessages({ item, readOnly, refreshAutomation }: {
  item: Automation; readOnly: boolean; refreshAutomation?: () => Promise<void>;
}) {
  const report = useErrorReporter()
  const personalAgentName = usePersonalAgentName()
  const pagination = usePagination(0n)
  const panel = useAutomationInbox(item.id, pagination.cursor)
  const [open, setOpen] = useState('')
  const [add, setAdd] = useState(false)
  const [removed, setRemoved] = useState<ReadonlySet<string>>(() => new Set())
  const [confirmation, setConfirmation] = useState<ConfirmActionOptions>()
  const [notice, setNotice] = useState<'added' | 'removed' | 'canceled'>()
  const noticeText = {
    added: `消息已添加，并加入 ${personalAgentName} 的执行队列。`,
    removed: '消息已删除。',
    canceled: '消息已删除，待执行任务已取消。',
  }
  const messages = panel.data?.messages.filter(message => !removed.has(message.id)) ?? []

  function refresh(checkRule = false) {
    if (pagination.cursor) pagination.reset()
    else void panel.refresh()
    if (checkRule && refreshAutomation) void refreshAutomation().catch(report)
  }

  function remove(message: AutomationMessage) {
    setConfirmation({
      title: '删除消息',
      description: `删除「${messageSubject(message)}」后，${personalAgentName} 将无法再从收件箱读取这条消息。尚未投递的通知将取消。`,
      label: '删除消息',
      danger: true,
      run: async () => {
        const result = await api.deleteAutomationMessage({ automationId: item.id, messageId: message.id })
        setRemoved(previous => new Set(previous).add(message.id))
        setOpen(previous => previous === message.id ? '' : previous)
        setNotice(result.deliveryCancelled ? 'canceled' : 'removed')
      },
    })
  }

  return <section className="automation-inbox" aria-label="收件箱">
    <header className="automation-message-heading">
      <h2>收件箱</h2>
      <div className="automation-inbox-actions">
        <button type="button" className="chip" aria-label="刷新收件箱" disabled={panel.busy}
          onClick={() => refresh(true)}><RefreshIcon />刷新</button>
        {!readOnly && <button type="button" className="primary inline" disabled={!item.enabled}
          onClick={() => setAdd(true)}><PlusIcon />添加消息</button>}
      </div>
    </header>
    {notice && <p role="status" className="automation-notice">{noticeText[notice]}</p>}
    {(panel.error || !panel.data) && <PanelStatus {...panel} />}
    {panel.data && <>
      {messages.length ? <>
        <div className="automation-message-columns" aria-hidden="true">
          <span>标题</span><span>主题</span><span>接收时间</span><span>状态</span><span />
        </div>
        <ul className="automation-messages">{messages.map(message => <AutomationMessageRow key={message.id} message={message}
          open={open === message.id} toggle={() => setOpen(current => current === message.id ? '' : message.id)}
          remove={readOnly ? undefined : () => remove(message)} />)}</ul>
      </> : !panel.error && <p className="automation-message-empty subtle">还没有收到消息。</p>}
      <Pager previous={pagination.previous} next={panel.data.nextBefore ? () => pagination.next(panel.data!.nextBefore) : undefined} />
    </>}
    {!readOnly && add && <AddMessageDialog automationId={item.id} close={() => setAdd(false)} added={() => {
      setNotice('added')
      refresh()
    }} />}
    {confirmation && <ConfirmAction action={confirmation} close={() => setConfirmation(undefined)} />}
  </section>
}

function AddMessageDialog({ automationId, close, added }: { automationId: string; close: () => void; added: () => void }) {
  const attempt = useRef<{ data: string; id: string; promise?: Promise<void> }>(undefined)
  return <EditDialog title="添加消息" close={close} submit="添加" save={data => {
    const input = { subject: field(data, 'subject'), topic: field(data, 'topic'), body: field(data, 'body') }
    if (!input.body) throw new DisplayError('请输入正文')
    const {inbox_bytes} = getLimits()
    const size = new TextEncoder().encode(input.subject + input.topic + input.body).length
    if (size > inbox_bytes) throw new DisplayError(`消息超过 ${inbox_bytes} 字节`)
    const content = JSON.stringify(input)
    if (attempt.current?.data === content && attempt.current.promise) return attempt.current.promise
    const requestId = attempt.current?.data === content ? attempt.current.id : crypto.randomUUID()
    const current: NonNullable<typeof attempt.current> = { data: content, id: requestId }
    const promise = api.addAutomationMessage({ automationId, requestId, ...input }).then(() => added()).finally(() => {
      if (attempt.current === current) attempt.current.promise = undefined
    })
    current.promise = promise
    attempt.current = current
    return promise
  }}>
    <label>标题<input name="subject" /></label>
    <label>主题<input name="topic" /></label>
    <label>正文<RoundedTextarea name="body" required rows={5} /></label>
  </EditDialog>
}

const messageDateFormat: Intl.DateTimeFormatOptions = {
  year: 'numeric', month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', second: '2-digit', hourCycle: 'h23',
}

function messageSubject(message: AutomationMessage) {
  return message.subject || '（无标题）'
}

function AutomationMessageRow({ message, open, toggle, remove }: {
  message: AutomationMessage; open: boolean; toggle: () => void; remove?: () => void;
}) {
  const {timezone} = usePreferences()
  const detailsId = 'automation-message-' + message.id
  const subject = messageSubject(message)
  const received = new Date(Number(message.receivedAt))

  return <li className="automation-message-entry">
    <div className="automation-message" data-unread={!message.readByClara}>
      <button type="button" className="automation-message-subject" aria-label={subject} aria-expanded={open}
        aria-controls={detailsId} onClick={toggle}>{subject}</button>
      <span className="automation-message-topic" title={message.topic || undefined}>
        <span className="automation-message-topic-label">主题 </span><span>{message.topic || '—'}</span>
      </span>
      <time dateTime={received.toISOString()}>{formatAccountTime(received, timezone, messageDateFormat)}</time>
      <span className="automation-message-status">{message.readByClara ? '已读' : '未读'}</span>
      <div className="automation-message-actions">
        {remove && <TooltipButton className="icon" label={'删除消息 ' + subject} tooltip="删除消息" onClick={remove}><TrashIcon /></TooltipButton>}
        <TooltipButton className="icon" label={(open ? '收起消息 ' : '展开消息 ') + subject} tooltip={open ? '收起' : '展开'}
          aria-expanded={open} aria-controls={detailsId} onClick={toggle}>
          <ChevronDownIcon className={open ? 'automation-chevron-up' : undefined} />
        </TooltipButton>
      </div>
    </div>
    <div id={detailsId} className="automation-message-body" hidden={!open}>
      {!!message.body && <pre aria-label="正文">{message.body}</pre>}
      {message.bodyStatus === 'truncated' && <p className="subtle">正文已截断。</p>}
      {message.bodyStatus === 'unavailable' && <p className="subtle">无法读取正文。</p>}
      {message.rawJson && <Disclosure title="原始 JSON"><pre>{message.rawJson}</pre></Disclosure>}
      {!message.body && !message.bodyStatus && !message.rawJson && <p className="subtle">正文为空。</p>}
    </div>
  </li>
}
