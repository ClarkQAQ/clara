import { useContext, useEffect, useEffectEvent, useMemo, useState, type ReactNode } from 'react'
import { File, Pencil } from 'lucide-react'
import { OpenTerminal } from '../../terminals/terminal-context'
import { t } from '../../../../../web/src/shared/i18n'
import { api } from '../../../../../web/src/shared/api/api'
import { ToolOutput } from '../../messages/content/diff-code'
import { HighlightedCode } from '../../messages/content/highlighted-code'
import { CopyAction } from '../../messages/message-action'
import { ChevronRightIcon } from '../../../../../web/src/shared/ui/openai-icons'
import { type Event, type GetToolCallDetailsResponse } from '../../../../../web/src/rpc/cloud/v1/conversations_pb'
import { type InlineTools, type Report } from '../agent-timeline'
import { type processItems, toolCategory, toolCategories } from './process-items'
import { actionName, isTerminalTool, prettyInput, terminalFrame } from './tool-format'
import { useElapsedTime } from '../scroll/timeline-controls'
import { useStreamingScroll } from '../scroll/chat-scroll'
import { FollowedCall, failedCall } from './execution-section'
import { ExecutionStep } from './execution-step'

type ToolProps = Pick<ReturnType<typeof processItems>, 'results' | 'nested' | 'streams' | 'pendingTools'> & {
  inlineTools?: InlineTools
  conversation: string
  report: Report
}

export function ToolGroup({events, ...props}: ToolProps & {events: Event[]}) {
  return events.map(event => <ToolRow key={String(event.sequence)} event={event} {...props} />)
}

function OutputBlock({title, text, report, children}: {title: string; text: string; report: Report; children: ReactNode}) {
  return <div className="step-block">
    <div className="step-caption">{title}<CopyAction text={text} report={report} label={t('common.copy')} /></div>
    {children}
  </div>
}

function Command({input, text, running, report}: {input: string; text: string; running: boolean; report: Report}) {
  const [full, setFull] = useState(false)
  const scroll = useStreamingScroll<HTMLPreElement>(true, running)
  const lines = useMemo(() => text.replace(/\n$/, '').split('\n'), [text])
  const long = lines.length > 10
  return <OutputBlock title={t('chat.terminal.title')} text={text || input} report={report}>
    <pre ref={scroll} tabIndex={0}><span className="command-body">
      <HighlightedCode source={input} language="shell" />
      {text && <span className="command-output" data-tail={long && !full}>{long && !full ? lines.slice(-10).join('\n') : text}</span>}
    </span></pre>
    {long && <button className="step-lines" type="button" aria-expanded={full} onClick={() => setFull(!full)}>
      {full ? t('chat.tool.tail') : t('chat.tool.full', {count: lines.length})}<ChevronRightIcon className="disclosure-chevron" />
    </button>}
  </OutputBlock>
}

function ToolRow({event, ...props}: ToolProps & {event: Event}) {
  const {results, streams, nested, inlineTools, conversation, pendingTools, report} = props
  const active = pendingTools.has(event.sequence)
  const onError = useEffectEvent(report)
  const result = results.get(event.sequence)
  const calls = nested.get(event.sequence)
  const stream = streams.get(event.sequence)
  const category = toolCategory(event)
  const script = category === 'script'
  const name = event.tool?.name
  const terminal = isTerminalTool(name)
  const command = category === 'shell' && !terminal
  const status = result?.tool?.status || event.tool?.status
  const interrupted = status === 'interrupted' || status === 'cancelled'
  const running = status === 'running' && active
  const followed = useContext(FollowedCall)
  const [override, setOverride] = useState<boolean>()
  const open = override ?? (running && followed === event.sequence)
  const latest = calls?.findLast(call => pendingTools.has(call.sequence) && toolCategory(call) === 'shell')
  const failures = calls?.filter(call => failedCall(results.get(call.sequence) ?? call)).length ?? 0
  const [remote, setDetails] = useState<GetToolCallDetailsResponse>()
  const details = inlineTools ? inlineTools.get(event.sequence) : remote
  const [failed, setFailed] = useState(false)
  const [retry, setRetry] = useState(0)
  const openTerminal = useContext(OpenTerminal)
  const {icon, item} = toolCategories[category]
  const Icon = name === 'write' || name === 'edit' ? Pencil : name === 'read' ? File : icon
  const sequence = result?.tool?.callSequence || event.tool?.callSequence
  const label = event.tool?.label || event.tool?.name || event.text
  const frame = terminal && details ? terminalFrame(details.output) : undefined
  const input = details?.input ? prettyInput(details.input, category === 'shell') : ''
  const missing = stream?.offset ?? 0n
  const prefix = useMemo(() => {
    if (!missing || !remote || remote.nextOffset < missing) return ''
    return new TextDecoder().decode(new TextEncoder().encode(remote.output).subarray(0, Number(missing)))
  }, [remote, missing])
  const useStream = stream && details?.status === 'running' && stream.next > (remote?.nextOffset ?? 0n)
  const output = frame?.output ?? (useStream ? prefix + stream.text : details?.output ?? '')
  const elapsed = useElapsedTime(event.createdAt, result?.createdAt ?? 0n, running)
  const duration = Number((result?.createdAt ?? 0n) - event.createdAt)
  const tail = command ? (stream?.text || output).trimEnd() : ''
  const preview = result?.tool?.preview || event.tool?.preview || (command ? tail.slice(tail.lastIndexOf('\n') + 1) : script ? label.replace(/^\/\/\s*/, '') : '')
  const exitCode = result?.tool?.exitCode ?? event.tool?.exitCode
  useEffect(() => {
    if (!open || !sequence || inlineTools) return
    const controller = new AbortController()
    const {signal} = controller
    setFailed(false)
    async function load(callSequence: bigint) {
      const page = await api.getToolCallDetails({id: conversation, callSequence}, {signal})
      let next = page
      const chunks = [page.output]
      while (next.hasMore && !signal.aborted) {
        const offset = next.nextOffset
        next = await api.getToolCallDetails({id: conversation, callSequence, offset}, {signal})
        if (next.nextOffset <= offset) throw new Error('Invalid output offset')
        chunks.push(next.output)
      }
      if (!signal.aborted) setDetails({...page, output: chunks.join(''), nextOffset: next.nextOffset, incomplete: page.incomplete || next.incomplete})
    }
    void load(sequence).catch(reason => {
      if (!signal.aborted) {
        setFailed(true)
        onError(reason)
      }
    })
    return () => controller.abort()
  }, [open, sequence, result?.sequence, conversation, retry, inlineTools, missing])
  if (!sequence) return <div className="tool-row"><Icon /><span title={label}>{label}</span></div>
  const action = status === 'completed' && event.tool && actionName(event.tool.name)
  const subject = action ? terminal ? '' : event.tool?.label : label
  const title = script ? t(running ? 'chat.tool.runningScript' : 'chat.tool.script')
    : action || t(running ? 'chat.tool.running' : item)
  return <ExecutionStep icon={<Icon />} running={running} failed={status === 'failed' || interrupted}
    open={open} onToggle={() => setOverride(!open)} preview={event.tool?.parentCallId ? undefined : preview}
    title={<span title={label}>{title}{!script && subject && <span className={command ? 'step-command' : ''}> {subject}</span>}</span>}
    meta={<>
      {interrupted && <span className="step-failure">{t('chat.state.interrupted')}</span>}
      {status === 'failed' && <span className="step-failure">{exitCode ? t('chat.tool.exitCode', {code: exitCode}) : t('common.state.failed')}</span>}
      {status === 'running' && !active && <small>{t('chat.tool.noResult')}</small>}
      {elapsed && <small>{result?.createdAt && duration >= 0 && duration < 1000 ? t('chat.time.milliseconds', {amount: duration}) : elapsed}</small>}
    </>}>
    <div className="tool-detail">
      {failed ? <button type="button" className="chip" onClick={() => setRetry(retry + 1)}>{t('chat.tool.reload')}</button> :
        details ? <>
          {openTerminal && terminal && <button className="chip" onClick={() => openTerminal(frame?.terminal)}>{t('chat.terminal.title')}</button>}
          {command ? <Command input={input} text={output} running={running} report={report} /> : <>
            {input && <OutputBlock title={t('chat.tool.input')} text={input} report={report}>
              <pre tabIndex={0}><HighlightedCode source={input} language={script ? 'javascript' : 'json'} />{details.inputTruncated && t('chat.tool.truncated')}</pre>
            </OutputBlock>}
            {calls?.length && <div className="step-calls">
              <div className="step-caption"><span>{t('chat.tool.calls', {count: calls.length})}
                {failures > 0 && <span className="step-failure"> · {t('chat.tool.failures', {count: failures})}</span>}
              </span></div>
              <FollowedCall value={latest?.sequence}><ToolGroup {...props} events={calls} /></FollowedCall>
            </div>}
            {output && <OutputBlock title={t(status === 'failed' ? 'chat.tool.error' : 'chat.tool.output')} text={output} report={report}>
              <ToolOutput text={output} truncated={details.outputTruncated || !!frame?.skipped} />
            </OutputBlock>}
            {!output && !running && <small>{t('chat.tool.noOutput')}</small>}
          </>}
          {(result?.tool?.incomplete || remote?.incomplete || (command && details.outputTruncated) || (missing > (remote?.nextOffset ?? 0n) && !result) || (!active && status === 'running')) && <small>{t('chat.tool.incomplete')}</small>}
        </> : <small role="status">{t('chat.tool.loading')}</small>}
    </div>
  </ExecutionStep>
}
