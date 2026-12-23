import { locale, t } from '../../../../shared/i18n'
import { useEffect, useState } from 'react'
import { api } from '../../../../shared/api/api'
import { ToolOutput } from '../../messages/content/diff-code'
import { ChevronRightIcon } from '../../../../shared/ui/openai-icons'
import { type Event, type GetToolCallDetailsResponse } from '../../../../rpc/cloud/v1/conversations_pb'
import { type InlineTools, type Report } from '../agent-timeline'
import { toolCategory, toolCategories } from './process-items'
import { FoldContent } from '../fold-content'

export function ToolGroup({ events, results, inlineTools, conversation, active, report }: {
  events: Event[]; results: Map<bigint, Event>; inlineTools?: InlineTools; conversation: string; active: boolean; report: Report
}) {
  const categories = [...new Set(events.map(toolCategory))]
  const Icon = toolCategories[categories[0]].icon
  return <details className="tool-group">
    <summary><Icon /><span>{categories.map(category => t(toolCategories[category].label)).join(locale() === 'en' ? ', ' : '、')}</span><ChevronRightIcon className="disclosure-chevron" /></summary>
    <div className="timeline-fold-clip"><div className="tool-rows" tabIndex={0} aria-label={t('chat.tool.list')}>
      {events.map(event => <ToolRow key={String(event.sequence)} event={event} result={results.get(event.sequence)} inlineTools={inlineTools} conversation={conversation} active={active} report={report} />)}
    </div></div>
  </details>
}

function ToolRow({ event, result, inlineTools, conversation, active, report }: {
  event: Event; result?: Event; inlineTools?: InlineTools; conversation: string; active: boolean; report: Report
}) {
  const [open, setOpen] = useState(false)
  const [remote, setDetails] = useState<GetToolCallDetailsResponse>()
  const details = inlineTools ? inlineTools.get(event.sequence) : remote
  const [failed, setFailed] = useState(false)
  const [retry, setRetry] = useState(0)
  const {icon: Icon, item} = toolCategories[toolCategory(event)]
  const sequence = event.tool?.callSequence
  const status = result?.tool?.status || event.tool?.status
  const label = event.tool?.label || event.tool?.name || event.text
  useEffect(() => {
    if (!open || !sequence || inlineTools) return
    const controller = new AbortController()
    setFailed(false)
    void api.getToolCallDetails({id: conversation, callSequence: sequence}, {signal: controller.signal})
      .then(value => {if (!controller.signal.aborted) setDetails(value)})
      .catch(reason => {
        if (!controller.signal.aborted) {
          setFailed(true)
          report(reason)
        }
      })
    return () => controller.abort()
  }, [open, sequence, result?.sequence, conversation, retry, inlineTools])
  if (!sequence) return <div className="tool-row"><Icon /><span title={label}>{label}</span></div>
  return <div>
    <button type="button" className="tool-row" aria-expanded={open} onClick={() => setOpen(!open)}>
      <Icon /><span title={label}>{t(item)} {label}</span>
      {status === 'failed' && <small>{t('common.state.failed')}</small>}
      {status === 'running' && <small>{active ? t('chat.step.active') : t('chat.tool.noResult')}</small>}
      <ChevronRightIcon className="disclosure-chevron" />
    </button>
    <FoldContent open={open}><div className="tool-detail">
      <strong>{event.tool?.category === 'shell' ? 'Shell' : event.tool?.category === 'mcp' ? label : event.tool?.name}</strong>
      {failed ? <button type="button" className="chip" onClick={() => setRetry(retry + 1)}>{t('chat.tool.reload')}</button> :
        details ? <>
          {details.input && <pre aria-label={t('chat.tool.arguments')}>{prettyInput(details.input, event.tool?.category === 'shell')}{details.inputTruncated && t('chat.tool.truncated')}</pre>}
          {details.output && <ToolOutput text={details.output} truncated={details.outputTruncated} />}
          {!details.output && <small>{details.status === 'running' && active ? t('chat.tool.waiting') : t('chat.tool.noOutput')}</small>}
        </> : <small role="status">{t('chat.tool.loading')}</small>}
    </div></FoldContent>
  </div>
}

function prettyInput(input: string, shell: boolean) {
  try {
    const value = JSON.parse(input)
    if (shell && typeof value?.cmd === 'string') {
      const workdir = value.workdir ? t('chat.tool.cwd', { path: value.workdir }) : ''
      return workdir + '$ ' + value.cmd
    }
    return JSON.stringify(value, null, 2)
  } catch {
    return input
  }
}
