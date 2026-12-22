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
    <summary><Icon /><span>{categories.map(category => toolCategories[category].label).join('、')}</span><ChevronRightIcon className="disclosure-chevron" /></summary>
    <div className="timeline-fold-clip"><div className="tool-rows" tabIndex={0} aria-label="工具调用列表">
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
      <Icon /><span title={label}>{item} {label}</span>
      {status === 'failed' && <small>失败</small>}
      {status === 'running' && <small>{active ? '进行中' : '结果未记录'}</small>}
      <ChevronRightIcon className="disclosure-chevron" />
    </button>
    <FoldContent open={open}><div className="tool-detail">
      <strong>{event.tool?.category === 'shell' ? 'Shell' : event.tool?.category === 'mcp' ? label : event.tool?.name}</strong>
      {failed ? <button type="button" className="chip" onClick={() => setRetry(retry + 1)}>重新加载详情</button> :
        details ? <>
          {details.input && <pre aria-label="工具参数">{prettyInput(details.input, event.tool?.category === 'shell')}{details.inputTruncated && '\n… 参数已截断'}</pre>}
          {details.output && <ToolOutput text={details.output} truncated={details.outputTruncated} />}
          {!details.output && <small>{details.status === 'running' && active ? '正在等待输出…' : '暂无输出'}</small>}
        </> : <small role="status">正在加载详情…</small>}
    </div></FoldContent>
  </div>
}

function prettyInput(input: string, shell: boolean) {
  try {
    const value = JSON.parse(input)
    if (shell && typeof value?.cmd === 'string') {
      const workdir = value.workdir ? '工作目录 ' + value.workdir + '\n' : ''
      return workdir + '$ ' + value.cmd
    }
    return JSON.stringify(value, null, 2)
  } catch {
    return input
  }
}
