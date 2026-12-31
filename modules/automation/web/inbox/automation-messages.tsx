import { t } from '../../../../web/src/shared/i18n'
import { useRef, useState } from 'react'
import type { Automation, AutomationMessage } from '../../../../web/src/rpc/cloud/v1/integrations_pb'
import { getLimits } from '../../../../web/src/shared/api/limits'
import { api } from '../../../../web/src/shared/api/api'
import { useErrorReporter } from '../../../../web/src/shared/errors/error-provider'
import { DisplayError } from '../../../../web/src/shared/errors/errors'
import { formatAccountTime } from '../../../../web/src/shared/lib/account-time'
import { usePreferences } from '../../../../web/src/shared/preferences/preferences-context'
import { ConfirmAction, type ConfirmActionOptions } from '../../../../web/src/shared/ui/dialog'
import { RoundedTextarea } from '../../../../web/src/shared/ui/form-controls'
import { EditDialog } from '../../../../web/src/shared/ui/forms/edit-dialog'
import { field } from '../../../../web/src/shared/ui/forms/form-data'
import { Pager, usePagination } from '../../../../web/src/shared/ui/forms/table'
import { PanelStatus } from '../../../../web/src/shared/ui/forms/panels'
import { ChevronDownIcon, PlusIcon, RefreshIcon, TrashIcon } from '../../../../web/src/shared/ui/openai-icons'
import { TooltipButton } from '../../../../web/src/shared/ui/tooltip'
import { usePersonalAgentName } from '@clara/personal-agent/web/personal-agent-name'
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
    added: t('automations.inbox.added', { name: personalAgentName }),
    removed: t('automations.inbox.deleted'),
    canceled: t('automations.inbox.canceled'),
  }
  const messages = panel.data?.messages.filter(message => !removed.has(message.id)) ?? []

  function refresh(checkRule = false) {
    if (pagination.cursor) pagination.reset()
    else void panel.refresh()
    if (checkRule && refreshAutomation) void refreshAutomation().catch(report)
  }

  function remove(message: AutomationMessage) {
    setConfirmation({
      title: t('automations.inbox.delete'),
      description: t('automations.inbox.deleteWarning', { title: messageSubject(message), name: personalAgentName }),
      label: t('automations.inbox.delete'),
      danger: true,
      run: async () => {
        const result = await api.deleteAutomationMessage({ automationId: item.id, messageId: message.id })
        setRemoved(previous => new Set(previous).add(message.id))
        setOpen(previous => previous === message.id ? '' : previous)
        setNotice(result.deliveryCancelled ? 'canceled' : 'removed')
      },
    })
  }

  return <section className="automation-inbox" aria-label={t('automations.inbox.title')}>
    <header className="automation-message-heading">
      <h2>{t('automations.inbox.title')}</h2>
      <div className="automation-inbox-actions">
        <button type="button" className="chip" aria-label={t('automations.inbox.refresh')} disabled={panel.busy}
          onClick={() => refresh(true)}><RefreshIcon />{t('common.refresh')}</button>
        {!readOnly && <button type="button" className="primary inline" disabled={!item.enabled}
          onClick={() => setAdd(true)}><PlusIcon />{t('automations.inbox.add')}</button>}
      </div>
    </header>
    {notice && <p role="status" className="automation-notice">{noticeText[notice]}</p>}
    {(panel.error || !panel.data) && <PanelStatus {...panel} />}
    {panel.data && <>
      {messages.length ? <>
        <div className="automation-message-columns" aria-hidden="true">
          <span>{t('automations.inbox.subject')}</span><span>{t('automations.inbox.topic')}</span><span>{t('automations.inbox.received')}</span><span>{t('common.status')}</span><span />
        </div>
        <ul className="automation-messages">{messages.map(message => <AutomationMessageRow key={message.id} message={message}
          open={open === message.id} toggle={() => setOpen(current => current === message.id ? '' : message.id)}
          remove={readOnly ? undefined : () => remove(message)} />)}</ul>
      </> : !panel.error && <p className="automation-message-empty subtle">{t('automations.inbox.empty')}</p>}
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
  return <EditDialog title={t('automations.inbox.add')} close={close} submit={t('common.add')} save={data => {
    const input = { subject: field(data, 'subject'), topic: field(data, 'topic'), body: field(data, 'body') }
    if (!input.body) throw new DisplayError(() => t('automations.inbox.required'))
    const {inbox_bytes} = getLimits()
    const size = new TextEncoder().encode(input.subject + input.topic + input.body).length
    if (size > inbox_bytes) throw new DisplayError(() => t('common.messageTooLong', { limit: inbox_bytes }))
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
    <label>{t('automations.inbox.subject')}<input name="subject" /></label>
    <label>{t('automations.inbox.topic')}<input name="topic" /></label>
    <label>{t('automations.inbox.body')}<RoundedTextarea name="body" required rows={5} /></label>
  </EditDialog>
}

const messageDateFormat: Intl.DateTimeFormatOptions = {
  year: 'numeric', month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', second: '2-digit', hourCycle: 'h23',
}

function messageSubject(message: AutomationMessage) {
  return message.subject || t('automations.inbox.untitled')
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
        <span className="automation-message-topic-label">{t('automations.inbox.topicPrefix')}</span><span>{message.topic || '—'}</span>
      </span>
      <time dateTime={received.toISOString()}>{formatAccountTime(received, timezone, messageDateFormat)}</time>
      <span className="automation-message-status">{message.readByClara ? t('automations.inbox.read') : t('automations.inbox.unread')}</span>
      <div className="automation-message-actions">
        {remove && <TooltipButton className="icon" label={t('automations.inbox.deleteLabel', { subject })} tooltip={t('automations.inbox.delete')} onClick={remove}><TrashIcon /></TooltipButton>}
        <TooltipButton className="icon" label={t(open ? 'automations.inbox.collapseLabel' : 'automations.inbox.expandLabel', { subject })} tooltip={open ? t('automations.inbox.collapse') : t('automations.inbox.expand')}
          aria-expanded={open} aria-controls={detailsId} onClick={toggle}>
          <ChevronDownIcon className={open ? 'automation-chevron-up' : undefined} />
        </TooltipButton>
      </div>
    </div>
    <div id={detailsId} className="automation-message-body" hidden={!open}>
      {!!message.body && <pre aria-label={t('automations.inbox.body')}>{message.body}</pre>}
      {message.bodyStatus === 'truncated' && <p className="subtle">{t('automations.inbox.truncated')}</p>}
      {message.bodyStatus === 'unavailable' && <p className="subtle">{t('automations.inbox.unavailable')}</p>}
      {message.rawJson && <Disclosure title={t('automations.inbox.json')}><pre>{message.rawJson}</pre></Disclosure>}
      {!message.body && !message.bodyStatus && !message.rawJson && <p className="subtle">{t('automations.inbox.emptyBody')}</p>}
    </div>
  </li>
}
