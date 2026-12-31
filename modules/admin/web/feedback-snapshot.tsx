import { t } from '../../../web/src/shared/i18n'
import { useEffect, useRef, useState } from 'react'
import type { FeedbackSnapshotItem, FeedbackSnapshotMessage } from '../../../web/src/rpc/cloud/v1/feedback_pb'
import { api } from '../../../web/src/shared/api/api'
import { useErrorReporter } from '../../../web/src/shared/errors/error-provider'
import { formatAccountTime } from '../../../web/src/shared/lib/account-time'
import { usePreferences } from '../../../web/src/shared/preferences/preferences-context'
import { TextPreview } from '../../../web/src/shared/ui/forms/table'
import { SettingsGroup } from '../../../web/src/shared/ui/forms/settings-components'

const roles: Record<string, string> = {
  get user() { return t('admin.feedback.user') },
  get assistant() { return t('admin.feedback.assistant') },
  get automation() { return t('admin.feedback.automation') },
  get attachment() { return t('admin.feedback.attachment') },
  get channel() { return t('admin.feedback.external') },
  get clara() { return t('admin.feedback.delegation') },
}
const toolStatuses: Record<string, string> = {
  get running() { return t('admin.status.running') },
  get completed() { return t('admin.status.complete') },
  get failed() { return t('admin.status.failed') },
}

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
    {(context.length > 0 || before > 0n) && <SettingsGroup title={t('admin.feedback.prior')} headingLevel="h3" className="log-detail-section"
      actions={before > 0n && <button type="button" className="chip" disabled={busy} onClick={() => void loadOlder()}>
        {busy ? t('common.loading') : t('admin.feedback.loadEarlier')}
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
      {selected && <strong>{t('admin.feedback.ratedResponse')}</strong>}
      <small>{formatAccountTime(createdAt, timezone)}</small>
    </div>
    {message.questionQuote && <blockquote>{message.questionQuote}</blockquote>}
    {!message.questionQuote && message.replyTo && <small>{t('admin.feedback.reply')} {message.replyTo}</small>}
    {message.text && <p className="feedback-snapshot-text">{message.text}</p>}
    {message.attachmentNames.length > 0 && <ul className="feedback-snapshot-attachments" aria-label={t('admin.feedback.attachment')}>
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
          <strong>{tool.name || t('admin.feedback.toolCall')}</strong> <small>{status && `${status} · `}{formatAccountTime(item.createdAt, timezone)}</small>
        </summary>
        {tool.label && <p className="feedback-snapshot-text">{tool.label}</p>}
        <SnapshotToolBody label={t('admin.feedback.toolInput')} value={tool.input} truncated={tool.inputTruncated} />
        <SnapshotToolBody label={t('admin.feedback.toolOutput')} value={tool.output} truncated={tool.outputTruncated} />
        {!tool.label && !tool.input && !tool.output && !tool.inputTruncated && !tool.outputTruncated && <small>{t('admin.feedback.noTool')}</small>}
      </details>
    </li>
  }

  return null
}

function SnapshotToolBody({label, value, truncated}: {label: string; value: string; truncated: boolean}) {
  if (!value && !truncated) return null
  return <section className="log-detail-section feedback-tool-body" aria-label={label}>
    <h3>{label}{truncated && <small>{t('admin.feedback.truncated')}</small>}</h3>
    {value && <TextPreview value={value} bounded />}
  </section>
}
