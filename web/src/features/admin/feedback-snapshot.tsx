import { useEffect, useRef, useState } from 'react'
import type { FeedbackSnapshotItem, FeedbackSnapshotMessage } from '../../rpc/cloud/v1/feedback_pb'
import { api } from '../../shared/api/api'
import { useErrorReporter } from '../../shared/errors/error-provider'
import { formatAccountTime } from '../../shared/lib/account-time'
import { usePreferences } from '../../shared/preferences/preferences-context'
import { TextPreview } from '../../shared/ui/forms/table'
import { SettingsGroup } from '../../shared/ui/forms/settings-components'

const roles: Record<string, string> = {
  user: '用户', assistant: '助手', automation: '自动化', attachment: '附件', channel: '外部渠道', clara: '个人 Agent 委派',
}
const toolStatuses: Record<string, string> = { running: '运行中', completed: '已完成', failed: '失败' }

export function SnapshotItems({id, target, items, nextBefore}: {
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
