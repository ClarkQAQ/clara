import { useEffect, useRef, useState } from 'react'
import { storedErrorMessage } from './errors'
import { AccountInfo, AccountLink } from './admin-account-ref'
import { AdminRefreshButton, type AdminHeading } from './admin-components'
import { api } from './api'
import { formatAccountTime } from './account-time'
import { useErrorReporter } from './error-provider'
import {
  DataTable, field, Filters, ListContinuation, ListStatus, mergeListRows, PanelStatus,
  TextPreview, TimeRange, timeValue, usePagedList, usePanel,
} from './panels'
import { usePreferences } from './preferences'
import { MessageFeedback } from './rpc/cloud/v1/conversations_pb'
import type { FeedbackSnapshotItem, FeedbackSnapshotMessage, ListAdminMessageFeedbackRequest } from './rpc/cloud/v1/feedback_pb'
import type { AccountReference } from './rpc/cloud/v1/observability_pb'
import { SettingsGroup, StatusLabel } from './settings-components'
import { Dialog } from './workspace'
import './admin-feedback.css'

const feedbackStates = [
  {value: MessageFeedback.POSITIVE, label: '回复优秀', tone: 'success'},
  {value: MessageFeedback.NEGATIVE, label: '回复不佳', tone: 'warning'},
  {value: MessageFeedback.EXECUTION_ERROR, label: '执行错误', tone: 'danger'},
  {value: MessageFeedback.UNSPECIFIED, label: '已撤回', tone: 'neutral'},
] as const

const roles: Record<string, string> = {
  user: '用户', assistant: '助手', automation: '自动化', attachment: '附件', channel: '外部渠道', clara: '个人 Agent 委派',
}
const toolStatuses: Record<string, string> = { running: '运行中', completed: '已完成', failed: '失败' }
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
    <Filters variant="workspace" advanced={<TimeRange from={filter.from} until={filter.until} labelPrefix="最近变更" />} apply={apply}>
      <label>账号 ID<input name="account" /></label>
      <label>评价<select name="status">
        <option value="">全部</option>
        {feedbackStates.map(({value, label}) => <option key={value} value={value}>{label}</option>)}
      </select></label>
    </Filters>
    <ListStatus {...panel} columns={6} />
    {data && <DataTable variant="workspace" label="回复评价列表" empty="没有符合条件的评价"
      columns={['反馈时间', '账号', '评价', '对话', '最近变更', '操作']} rows={data.entries.map(entry => ({
      id: String(entry.id),
      cells: [
        formatAccountTime(entry.createdAt, timezone),
        <AccountLink account={entry.account} open={setAccount} />,
        <FeedbackStatus value={entry.feedback} />,
        entry.conversationTitle || entry.conversationId,
        formatAccountTime(entry.updatedAt, timezone),
        <button type="button" className="workspace-row-detail" onClick={() => setSelection({id: entry.id, executionError: entry.feedback === MessageFeedback.EXECUTION_ERROR})}>
          {entry.feedback === MessageFeedback.EXECUTION_ERROR ? '查看详情' : '查看快照'}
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
  const data = panel.data
  const entry = data?.entry
  const failure = data && storedErrorMessage(data.errorDetail, data.executionError, '运行未完成，请重试。', entry?.turnId)

  return <Dialog title={executionError ? '执行错误详情' : '对话快照'} className="feedback-detail" close={close}>
    <PanelStatus {...panel} />
    {entry && data && <div className="work-form admin-detail">
      <SettingsGroup title="评价信息" headingLevel="h3">
        <dl className="log-fields">
          <dt>账号</dt><dd><AccountLink account={entry.account} open={account} /></dd>
          <dt>评价</dt><dd><FeedbackStatus value={entry.feedback} /></dd>
          <dt>反馈时间</dt><dd>{formatAccountTime(entry.createdAt, timezone)}</dd>
          <dt>最近变更</dt><dd>{formatAccountTime(entry.updatedAt, timezone)}</dd>
          {!executionError && <><dt>对话</dt><dd>{entry.conversationTitle || '未命名对话'}</dd></>}
          <dt>对话 ID</dt><dd>{entry.conversationId}</dd>
          {executionError ? <><dt>执行轮次 ID</dt><dd>{entry.turnId}</dd></> : <><dt>消息 ID</dt><dd>{entry.messageId}</dd></>}
        </dl>
      </SettingsGroup>
      {executionError ? <SettingsGroup title="错误详情" headingLevel="h3" className="log-detail-section">
        {failure ? <TextPreview value={failure} /> : <p className="subtle">未记录错误详情</p>}
      </SettingsGroup> : <SnapshotItems id={id} target={entry.messageId} items={data.items} nextBefore={data.nextBefore} />}
    </div>}
  </Dialog>
}

function SnapshotItems({id, target, items, nextBefore}: {
  id: bigint; target: string; items: FeedbackSnapshotItem[]; nextBefore: bigint
}) {
  const report = useErrorReporter()
  const [older, setOlder] = useState<FeedbackSnapshotItem[]>([])
  const [before, setBefore] = useState(nextBefore)
  const [busy, setBusy] = useState(false)
  const active = useRef<AbortController | null>(null)
  useEffect(() => () => active.current?.abort(), [])
  const entries = [...older, ...items]
  const selected = entries.find(item => item.content.case === 'message' && item.content.value.id === target)
  const context = entries.filter(item => item !== selected)

  async function loadOlder() {
    if (!before || active.current) return
    const request = new AbortController()
    active.current = request
    setBusy(true)
    try {
      const page = await api.getAdminMessageFeedback({id, before}, {signal: request.signal})
      if (request.signal.aborted) return
      setOlder(previous => [...page.items, ...previous])
      setBefore(page.nextBefore)
    } catch (reason) {
      if (!request.signal.aborted) report(reason)
    } finally {
      if (!request.signal.aborted) setBusy(false)
      active.current = null
    }
  }

  return <>
    {selected?.content.case === 'message' && <SnapshotMessage message={selected.content.value} createdAt={selected.createdAt} selected />}
    {(context.length > 0 || before > 0n) && <SettingsGroup title="此前对话" headingLevel="h3" className="log-detail-section"
      actions={before > 0n && <button type="button" className="chip" disabled={busy} onClick={() => void loadOlder()}>
        {busy ? '正在读取…' : '加载更早记录'}
      </button>}>
      <ol className="feedback-snapshot" role="list">
        {context.map(item => <SnapshotItem key={item.position.toString()} item={item} />)}
      </ol>
    </SettingsGroup>}
  </>
}

function SnapshotMessage({message, createdAt, selected}: {message: FeedbackSnapshotMessage; createdAt: bigint; selected?: boolean}) {
  const {timezone} = usePreferences()
  return <div className="feedback-snapshot-item" data-target={selected || undefined}>
    <div className="feedback-snapshot-heading">
      <strong>{roles[message.role] ?? message.role}</strong>
      {selected && <strong>被评回复</strong>}
      <small>{formatAccountTime(createdAt, timezone)}</small>
    </div>
    {message.questionQuote && <blockquote>{message.questionQuote}</blockquote>}
    {!message.questionQuote && message.replyTo && <small>回复消息 {message.replyTo}</small>}
    {message.text && <p className="feedback-snapshot-text">{message.text}</p>}
    {message.attachmentNames.length > 0 && <ul className="feedback-snapshot-attachments" aria-label="附件">
      {message.attachmentNames.map((name, index) => <li key={index}>{name}</li>)}
    </ul>}
  </div>
}

function SnapshotItem({item}: {item: FeedbackSnapshotItem}) {
  const {timezone} = usePreferences()
  const {content} = item
  if (content.case === 'message') {
    return <li><SnapshotMessage message={content.value} createdAt={item.createdAt} /></li>
  }

  if (content.case === 'tool') {
    const tool = content.value
    const status = toolStatuses[tool.status] ?? tool.status
    return <li className="feedback-snapshot-item">
      <details>
        <summary>
          <strong>{tool.name || '工具调用'}</strong> <small>{status && `${status} · `}{formatAccountTime(item.createdAt, timezone)}</small>
        </summary>
        {tool.label && <p className="feedback-snapshot-text">{tool.label}</p>}
        <SnapshotToolBody label="工具输入" value={tool.input} truncated={tool.inputTruncated} />
        <SnapshotToolBody label="工具输出" value={tool.output} truncated={tool.outputTruncated} />
        {!tool.label && !tool.input && !tool.output && !tool.inputTruncated && !tool.outputTruncated && <small>工具详情未记录</small>}
      </details>
    </li>
  }

  return null
}

function SnapshotToolBody({label, value, truncated}: {label: string; value: string; truncated: boolean}) {
  if (!value && !truncated) return null
  return <section className="log-detail-section feedback-tool-body" aria-label={label}>
    <h3>{label}{truncated && <small>（已截断）</small>}</h3>
    {value && <TextPreview value={value} bounded />}
  </section>
}
