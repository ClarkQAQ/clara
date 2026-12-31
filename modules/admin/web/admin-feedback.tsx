import { usePageChange } from '../../../web/src/shared/api/page-events'
import { t } from '../../../web/src/shared/i18n'
import { useState } from 'react'
import { MessageFeedback } from '../../../web/src/rpc/cloud/v1/conversations_pb'
import type { ListAdminMessageFeedbackRequest } from '../../../web/src/rpc/cloud/v1/feedback_pb'
import type { AccountReference } from '../../../web/src/rpc/cloud/v1/observability_pb'
import { api } from '../../../web/src/shared/api/api'
import { storedErrorMessage } from '../../../web/src/shared/errors/errors'
import { formatAccountTime } from '../../../web/src/shared/lib/account-time'
import { usePreferences } from '../../../web/src/shared/preferences/preferences-context'
import { DataTable, TextPreview } from '../../../web/src/shared/ui/forms/table'
import { field, timeValue } from '../../../web/src/shared/ui/forms/form-data'
import { Filters, TimeRange } from '../../../web/src/shared/ui/forms/filters'
import { ListContinuation, ListStatus, mergeListRows, usePagedList } from '../../../web/src/shared/ui/forms/paged-list'
import { PanelStatus, usePanel } from '../../../web/src/shared/ui/forms/panels'
import { SettingsGroup, StatusLabel } from '../../../web/src/shared/ui/forms/settings-components'
import { Dialog } from '../../../web/src/shared/ui/dialog'
import { AccountInfo, AccountLink } from './admin-account-ref'
import { AdminRefreshButton, type AdminHeading } from './admin-components'
import { SnapshotItems } from './feedback-snapshot'
import './admin-feedback.css'

const feedbackStates = [
  {value: MessageFeedback.POSITIVE, get label() { return t('admin.feedback.good') }, tone: 'success'},
  {value: MessageFeedback.NEGATIVE, get label() { return t('admin.feedback.bad') }, tone: 'warning'},
  {value: MessageFeedback.EXECUTION_ERROR, get label() { return t('admin.feedback.error') }, tone: 'danger'},
  {value: MessageFeedback.UNSPECIFIED, get label() { return t('admin.feedback.withdrawn') }, tone: 'neutral'},
] as const

type FeedbackFilter = Pick<ListAdminMessageFeedbackRequest, 'accountId' | 'status' | 'from' | 'until'>

function FeedbackStatus({value}: {value: MessageFeedback}) {
  const status = feedbackStates.find(item => item.value === value)
  return <StatusLabel tone={status?.tone}>{status?.label ?? '—'}</StatusLabel>
}

export function AdminFeedback({heading}: {heading: AdminHeading}) {
  const {timezone} = usePreferences()
  const [filter, setFilter] = useState<FeedbackFilter>({accountId: '', from: 0n, until: 0n})
  const [version, setVersion] = useState(0)
  const [selection, setSelection] = useState<{id: bigint; executionError: boolean}>()
  const [account, setAccount] = useState<AccountReference>()
  const panel = usePagedList({
    changes: 'admin-feedback',
    key: String(version), first: '',
    load: (cursor, signal) => api.listAdminMessageFeedback({...filter, cursor}, {signal}),
    next: page => page.nextCursor,
    merge: (current, page, mode) => ({...page, entries: mergeListRows(current.entries, page.entries, mode, entry => entry.id)}),
  })
  const data = panel.data

  function apply(form: FormData) {
    const status = field(form, 'status')
    setFilter({
      accountId: field(form, 'account'),
      status: feedbackStates.find(({value}) => String(value) === status)?.value,
      from: timeValue(form, 'from', timezone, filter.from),
      until: timeValue(form, 'until', timezone, filter.until),
    })
    setVersion(value => value + 1)
  }

  return <>
    {heading(<AdminRefreshButton refresh={() => void panel.refresh()} />)}
    <Filters variant="workspace" advanced={<TimeRange from={filter.from} until={filter.until}
      startLabel={t('admin.feedback.updatedFrom')} endLabel={t('admin.feedback.updatedUntil')} />} apply={apply}>
      <label>{t('admin.account.id')}<input name="account" /></label>
      <label>{t('admin.feedback.rating')}<select name="status">
        <option value="">{t('common.all')}</option>
        {feedbackStates.map(({value, label}) => <option key={value} value={value}>{label}</option>)}
      </select></label>
    </Filters>
    <ListStatus {...panel} columns={6} />
    {data && <DataTable variant="workspace" label={t('admin.feedback.list')} empty={t('admin.feedback.empty')}
      columns={['column.submitted', 'column.account', 'column.rating', 'column.conversation', 'column.modified', 'column.actions']} rows={data.entries.map(entry => ({
      id: String(entry.id),
      cells: [
        formatAccountTime(entry.createdAt, timezone),
        <AccountLink account={entry.account} open={setAccount} />,
        <FeedbackStatus value={entry.feedback} />,
        entry.conversationTitle || entry.conversationId,
        formatAccountTime(entry.updatedAt, timezone),
        <button type="button" className="workspace-row-detail" onClick={() => setSelection({id: entry.id, executionError: entry.feedback === MessageFeedback.EXECUTION_ERROR})}>
          {entry.feedback === MessageFeedback.EXECUTION_ERROR ? t('admin.feedback.detail') : t('admin.feedback.viewSnapshot')}
        </button>,
      ],
    }))} />}
    <ListContinuation {...panel} columns={6} />
    {selection && <FeedbackDetail key={selection.id.toString()} {...selection} account={setAccount} close={() => setSelection(undefined)} />}
    {account && <AccountInfo account={account} close={() => setAccount(undefined)} />}
  </>
}

function FeedbackDetail({id, executionError, account, close}: {
  id: bigint; executionError: boolean; account: (value: AccountReference) => void; close: () => void
}) {
  const {timezone} = usePreferences()
  const panel = usePanel(signal => api.getAdminMessageFeedback({id}, {signal}))
  usePageChange('admin-feedback', () => void panel.refresh(true))
  const data = panel.data
  const entry = data?.entry
  const failure = data && storedErrorMessage(data.errorDetail, data.executionError, t('admin.feedback.incomplete'), entry?.turnId)

  return <Dialog title={executionError ? t('admin.feedback.errorDetail') : t('admin.feedback.snapshot')} className="feedback-detail" close={close}>
    <PanelStatus {...panel} />
    {entry && data && <div className="work-form admin-detail">
      <SettingsGroup title={t('admin.feedback.info')} headingLevel="h3">
        <dl className="log-fields">
          <dt>{t('admin.account')}</dt><dd><AccountLink account={entry.account} open={account} /></dd>
          <dt>{t('admin.feedback.rating')}</dt><dd><FeedbackStatus value={entry.feedback} /></dd>
          <dt>{t('admin.feedback.time')}</dt><dd>{formatAccountTime(entry.createdAt, timezone)}</dd>
          <dt>{t('admin.feedback.updated')}</dt><dd>{formatAccountTime(entry.updatedAt, timezone)}</dd>
          {!executionError && <><dt>{t('admin.feedback.chat')}</dt><dd>{entry.conversationTitle || t('admin.feedback.untitled')}</dd></>}
          <dt>{t('admin.feedback.chatId')}</dt><dd>{entry.conversationId}</dd>
          {executionError ? <><dt>{t('admin.feedback.turnId')}</dt><dd>{entry.turnId}</dd></> : <><dt>{t('admin.feedback.messageId')}</dt><dd>{entry.messageId}</dd></>}
        </dl>
      </SettingsGroup>
      {executionError ? <SettingsGroup title={t('admin.feedback.errorInfo')} headingLevel="h3" className="log-detail-section">
        {failure ? <TextPreview value={failure} /> : <p className="subtle">{t('admin.feedback.noError')}</p>}
      </SettingsGroup> : <SnapshotItems id={id} target={entry.messageId} items={data.items} nextBefore={data.nextBefore} />}
    </div>}
  </Dialog>
}
