import { useEffect, useRef, useState } from 'react'
import { storedErrorMessage } from './errors'
import { AccountInfo, AccountLink } from './admin-account-ref'
import { api } from './api'
import { useErrorReporter } from './error-provider'
import { DataTable, dateLabel, field, Filters, Pager, PanelStatus, TextPreview, TimeRange, timeValue, usePagination, usePanel } from './panels'
import { MessageFeedback } from './rpc/clara/v1/conversations_pb'
import type { FeedbackSnapshotItem, FeedbackSnapshotMessage, ListAdminMessageFeedbackRequest } from './rpc/clara/v1/feedback_pb'
import type { AccountReference } from './rpc/clara/v1/observability_pb'
import { Dialog } from './workspace'
import './admin-feedback.css'

const feedbackStates = [
  [MessageFeedback.POSITIVE, '回复优秀'],
  [MessageFeedback.NEGATIVE, '回复不佳'],
  [MessageFeedback.EXECUTION_ERROR, '执行错误'],
  [MessageFeedback.UNSPECIFIED, '已撤回'],
] as const

const feedbackLabels = new Map<MessageFeedback, string>(feedbackStates)
const roles: Record<string, string> = {
  user: '用户', assistant: '助手', automation: '自动化', attachment: '附件', channel: '外部渠道', clara: '个人 Agent 委派',
}
const toolStatuses: Record<string, string> = { running: '运行中', completed: '已完成', failed: '失败' }
type FeedbackFilter = Pick<ListAdminMessageFeedbackRequest, 'accountId' | 'status' | 'from' | 'until'>

export function AdminFeedback() {
  const [filter, setFilter] = useState<FeedbackFilter>({accountId: '', from: 0n, until: 0n})
  const [version, setVersion] = useState(0)
  const [selection, setSelection] = useState<{id: bigint; executionError: boolean}>()
  const [account, setAccount] = useState<AccountReference>()
  const page = usePagination('')
  const panel = usePanel(signal => api.listAdminMessageFeedback({...filter, cursor: page.cursor}, {signal}), version + ':' + page.cursor)
  const data = panel.data

  function apply(form: FormData) {
    const status = field(form, 'status')
    setFilter({
      accountId: field(form, 'account'),
      status: feedbackStates.find(([value]) => String(value) === status)?.[0],
      from: timeValue(form, 'from'),
      until: timeValue(form, 'until'),
    })
    page.reset()
    setVersion(value => value + 1)
  }

  return <>
    <div className="panel-actions"><button className="chip" onClick={() => void panel.refresh()}>刷新</button></div>
    <Filters apply={apply}>
      <label>账号 ID<input name="account" /></label>
      <label>评价<select name="status">
        <option value="">全部</option>
        {feedbackStates.map(([value, label]) => <option key={value} value={value}>{label}</option>)}
      </select></label>
      <TimeRange labelPrefix="最近变更" />
    </Filters>
    <PanelStatus {...panel} />
    {data && <DataTable empty="没有符合条件的评价" columns={['反馈时间', '账号', '评价', '对话', '最近变更', '操作']} rows={data.entries.map(entry => ({
      id: String(entry.id),
      cells: [
        dateLabel(entry.createdAt),
        <AccountLink account={entry.account} open={setAccount} />,
        feedbackLabels.get(entry.feedback),
        entry.conversationTitle || entry.conversationId,
        dateLabel(entry.updatedAt),
        <button className="chip" onClick={() => setSelection({id: entry.id, executionError: entry.feedback === MessageFeedback.EXECUTION_ERROR})}>
          {entry.feedback === MessageFeedback.EXECUTION_ERROR ? '查看详情' : '查看快照'}
        </button>,
      ],
    }))} />}
    <Pager previous={page.previous} next={data?.nextCursor ? () => page.next(data.nextCursor) : undefined} />
    {selection && <FeedbackDetail key={selection.id.toString()} {...selection} account={setAccount} close={() => setSelection(undefined)} />}
    {account && <AccountInfo account={account} close={() => setAccount(undefined)} />}
  </>
}

function FeedbackDetail({id, executionError, account, close}: {
  id: bigint; executionError: boolean; account: (value: AccountReference) => void; close: () => void
}) {
  const panel = usePanel(signal => api.getAdminMessageFeedback({id}, {signal}))
  const data = panel.data
  const entry = data?.entry
  const failure = data && storedErrorMessage(data.errorDetail, data.executionError, '运行未完成，请重试。', entry?.turnId)

  return <Dialog title={executionError ? '执行错误详情' : '对话快照'} className="feedback-detail" close={close}>
    <PanelStatus {...panel} />
    {entry && data && <div className="work-form">
      <dl className="log-fields">
        <dt>账号</dt><dd><AccountLink account={entry.account} open={account} /></dd>
        <dt>评价</dt><dd>{feedbackLabels.get(entry.feedback)}</dd>
        <dt>反馈时间</dt><dd>{dateLabel(entry.createdAt)}</dd>
        <dt>最近变更</dt><dd>{dateLabel(entry.updatedAt)}</dd>
        {!executionError && <><dt>对话</dt><dd>{entry.conversationTitle || '未命名对话'}</dd></>}
        <dt>对话 ID</dt><dd>{entry.conversationId}</dd>
        {executionError ? <><dt>执行轮次 ID</dt><dd>{entry.turnId}</dd></> : <><dt>消息 ID</dt><dd>{entry.messageId}</dd></>}
      </dl>
      {executionError ? <section className="log-detail-section" aria-label="错误详情">
        <h3>错误详情</h3>
        {failure ? <TextPreview value={failure} /> : <p className="subtle">未记录错误详情</p>}
      </section> : <SnapshotItems id={id} target={entry.messageId} items={data.items} nextBefore={data.nextBefore} />}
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
    {(context.length > 0 || before > 0n) && <section className="log-detail-section" aria-label="此前对话">
      <h3>此前对话</h3>
      {before > 0n && <div className="panel-actions">
        <button className="chip" disabled={busy} onClick={() => void loadOlder()}>{busy ? '正在读取…' : '加载更早记录'}</button>
      </div>}
      <ol className="feedback-snapshot" role="list">
        {context.map(item => <SnapshotItem key={item.position.toString()} item={item} />)}
      </ol>
    </section>}
  </>
}

function SnapshotMessage({message, createdAt, selected}: {message: FeedbackSnapshotMessage; createdAt: bigint; selected?: boolean}) {
  return <div className="feedback-snapshot-item" data-target={selected || undefined}>
    <div className="feedback-snapshot-heading">
      <strong>{roles[message.role] ?? message.role}</strong>
      {selected && <strong>被评回复</strong>}
      <small>{dateLabel(createdAt)}</small>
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
          <strong>{tool.name || '工具调用'}</strong> <small>{status && `${status} · `}{dateLabel(item.createdAt)}</small>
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
